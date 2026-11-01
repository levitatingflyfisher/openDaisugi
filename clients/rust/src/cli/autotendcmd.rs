//! `daisugi hook auto-tend`: captured sessions turned into journal traces,
//! then the staged tend, with the flags, output, exit codes
//! and files of the Python CLI. Every conversion is read and checked
//! before the first write.
//!
//! The stages, after the conversions and unless --skip-distill: the model
//! rule (a local model only, unless the person said yes to paid Claude),
//! the stop after a run that kept nothing, a dry pass that calls no model,
//! and the tend with the local model's environment pinned for that call
//! only. --force lifts the consent check and the stop, never the paid rule.

use std::cell::RefCell;
use std::rc::Rc;

use super::autotend::{self, Outcome, TendModel};
use super::gardencmd::{now_seconds, read_stamp};
use super::wardenroot::{join, path_str};
use super::journalparse::journal_result;
use super::tendcmd::{tend_failure, CheckStop, TendReport};
use super::{exit, parse_args, Env, Opt, Res, Stop};
use crate::capture::{infer_envelope, list_sessions_in, plan, records, CapErr, Session};
use crate::distill::token_hex;
use crate::warden::pyjson::{float_repr, Object};
use crate::pathways::PwErr;
use crate::shell_decompose::ShellParser;
use crate::tracejournal::{iso_seconds, Journal};

/// One session this run converts, checked before anything is written.
pub(super) struct Conversion {
    pub(super) task: String,
    pub(super) env: Object,
    pub(super) plan: Object,
    pub(super) result: Object,
}

/// What a session comes to: a conversion, or a skip with its text.
enum Prepared {
    Convert(Session, Box<Conversion>),
    Skip(Session, String),
}

/// `captures_to_trace` up to the journal write: the records read, the
/// envelope inferred, the plan built and verified. An exception Python
/// raises is `CapErr::Raised` (a plan that does not validate is
/// `CapErr::InvalidPlan`); input this binary does not read the Python way
/// is unreadable. A trace whose verify fails is converted with its
/// violations, worded as journal ingest words them.
pub(super) fn convert_capture(
    parser: &mut ShellParser,
    path: &str,
    id: &str,
    task: &str,
    decompose: bool,
) -> Result<Conversion, CapErr> {
    let recs = records(path)?;
    if recs.is_empty() {
        return Err(CapErr::Raised("ValueError".into(), format!("no records in {path}")));
    }
    let env = infer_envelope(parser, &recs, task, decompose)?;
    let plan = plan(&recs, task)?;
    let v = journal_result(&env, &plan, task, &format!("session {id}")).map_err(|e| match e {
        PwErr::Invalid(why) => PwErr::Unreadable(format!("session {id}: the verifier raised ({why})")),
        other => other,
    })?;
    Ok(Conversion { task: task.to_string(), env, plan, result: v.result? })
}

/// `captures_to_trace` under the default task, as auto-tend runs it: a
/// session it raises ValueError on is skipped with its text; an exception
/// of another kind, or a capture this binary does not read the Python way,
/// is an error.
fn prepare_conversion(parser: &mut ShellParser, s: &Session, root: &str, decompose: bool) -> Result<Prepared, CapErr> {
    let path = join(&path_str(root), &format!("{}.jsonl", s.id));
    match convert_capture(parser, &path, &s.id, &format!("captured session {}", s.id), decompose) {
        Ok(c) => Ok(Prepared::Convert(s.clone(), Box::new(c))),
        Err(CapErr::Raised(typ, msg)) if typ == "ValueError" || typ == "UnicodeDecodeError" => {
            Ok(Prepared::Skip(s.clone(), msg))
        }
        Err(CapErr::InvalidPlan(text)) => Ok(Prepared::Skip(s.clone(), text)),
        Err(e) => Err(e),
    }
}

/// The three calls of the staged tend that reach the distiller. The
/// command runs `RealTend`; a test gives a fake, where the oracle's tests
/// monkeypatch `auto_tend.dry_pass` and `auto_tend.full_pass`.
pub(super) trait Tend {
    /// The tend's checks, made before the conversions are written, with
    /// `extra` conversions counted in: a tend this binary would refuse
    /// refuses with nothing changed.
    fn check(&mut self, e: &mut Env, data_dir: &str, choice: &TendModel, extra: usize) -> Res;
    /// `auto_tend.dry_pass`: how many groups a tend would distil now. It
    /// calls no model and stores nothing. Err is the exception's text.
    fn dry(&mut self, e: &mut Env, data_dir: &str, choice: &TendModel) -> Result<usize, String>;
    /// `auto_tend.full_pass`: the tend, under the environment the caller
    /// pinned. None: it failed and said so ("tend failed: ...").
    fn full(&mut self, e: &mut Env, data_dir: &str, choice: &TendModel) -> Result<Option<Outcome>, Stop>;
}

/// The distiller itself.
pub(super) struct RealTend;

impl Tend for RealTend {
    fn check(&mut self, e: &mut Env, data_dir: &str, choice: &TendModel, extra: usize) -> Res {
        let notes = Rc::new(RefCell::new(String::new()));
        match e.tend_check(data_dir, &choice.model, 3, 30, false, extra, now_seconds(), &notes) {
            // Daisugi() raising is the oracle's "tend failed", reported
            // when the stages run.
            Ok(_) | Err(CheckStop::Raised(_)) => Ok(()),
            Err(CheckStop::Stop(s)) => Err(s),
        }
    }

    fn dry(&mut self, e: &mut Env, data_dir: &str, choice: &TendModel) -> Result<usize, String> {
        e.dry_pass(data_dir, &choice.model)
    }

    fn full(&mut self, e: &mut Env, data_dir: &str, choice: &TendModel) -> Result<Option<Outcome>, Stop> {
        Ok(e.run_tend_quiet(data_dir, &choice.model)?.map(|r| Outcome {
            created: r.rep.created,
            updated: r.rep.updated,
            skipped: r.rep.skipped,
        }))
    }
}

/// `auto_tend.trace_count`: the successful traces of the last 30 days.
fn trace_count(data_dir: &str) -> Result<usize, PwErr> {
    if std::fs::metadata(format!("{data_dir}/journal/index.db")).is_err() {
        return Ok(0);
    }
    let since = now_seconds() - 30.0 * 86_400.0;
    Ok(Journal::open_read_only(data_dir)?.list_successful(Some(since))?.len())
}

impl Env {
    /// `auto_tend.pinned`: `vars` set in this run's environment for `f`
    /// only, and the environment as it was afterwards.
    fn pinned<T>(&mut self, vars: &[(String, String)], f: impl FnOnce(&mut Env) -> T) -> T {
        let before: Vec<(String, Option<String>)> = vars.iter().map(|(k, _)| (k.clone(), self.env.get(k).cloned())).collect();
        for (k, v) in vars {
            self.env.insert(k.clone(), v.clone());
        }
        let r = f(self);
        for (k, v) in before {
            match v {
                Some(v) => self.env.insert(k, v),
                None => self.env.remove(&k),
            };
        }
        r
    }

    /// `cli._auto_tend_stages`.
    fn auto_tend_stages(&mut self, data_dir: &str, cfg: &super::config::Config, force: bool, t: &mut dyn Tend) -> Res {
        const CMD: &str = "hook auto-tend";
        let Some(choice) = autotend::tend_model(cfg, data_dir) else {
            self.out(
                "tend waits: no local model is set up, and paid Claude is off. Set one up with `daisugi tiers setup`, \
                 or set auto_tend_model in config.yaml.\n",
            );
            return Ok(());
        };
        let traces = match trace_count(data_dir) {
            Ok(n) => n,
            Err(e) => {
                self.errf(&format!("{}\n", tend_failure(&e.to_string())));
                return Ok(());
            }
        };
        if !force && autotend::kept_nothing_at(data_dir) == Some(traces as i128) {
            self.out("tend skipped: no new traces since a run that kept nothing\n");
            return Ok(());
        }
        let groups = match t.dry(self, data_dir, &choice) {
            Ok(n) => n,
            Err(msg) => {
                self.errf(&format!("{}\n", tend_failure(&msg)));
                return Ok(());
            }
        };
        if groups == 0 {
            self.out("dry run: nothing to distil\n");
            return autotend::record_outcome(data_dir, traces, 0).map_err(|e| self.pw_err(CMD, PwErr::Io(e)));
        }
        self.out(&format!("dry run: {groups} group(s) to distil; tending on {}\n", choice.model));
        let Some(out) = self.pinned(&autotend::model_env(&choice), |e| t.full(e, data_dir, &choice))? else {
            return Ok(());
        };
        self.out(&format!("tend: created={} updated={} skipped={}\n", out.created, out.updated, out.skipped));
        autotend::record_outcome(data_dir, traces, out.created + out.updated).map_err(|e| self.pw_err(CMD, PwErr::Io(e)))
    }

    pub(super) fn hook(&mut self, args: &[String]) -> Res {
        if args.is_empty() || args[0] == "--help" {
            self.out(
                "Usage: daisugi hook [OPTIONS] COMMAND [ARGS]...\n\n  Capture hooks. This binary carries record, report, \
                 list, to-trace and auto-tend.\n\nCommands:\n  record     Read a hook payload from stdin, record it, return \
                 the host's continue contract.\n  report     Read one PaneStateEvent JSON line from stdin and deliver \
                 it.\n  list       List captured sessions with call counts.\n  to-trace   \
                 Convert a captured session into a journal trace.\n  auto-tend  Close the captures to traces to \
                 distillation loop in one call.\n",
            );
            return Ok(());
        }
        match args[0].as_str() {
            "auto-tend" => return self.auto_tend(&args[1..], &mut RealTend),
            "record" => return self.hook_record(&args[1..]),
            "list" => return self.hook_list(&args[1..]),
            "to-trace" => return self.hook_to_trace(&args[1..]),
            "report" => return self.hook_report(&args[1..]),
            _ => {}
        }
        let what = format!("daisugi hook {}", args[0]);
        self.not_yet(&what)
    }

    fn auto_tend(&mut self, args: &[String], t: &mut dyn Tend) -> Res {
        const CMD: &str = "hook auto-tend";
        let opts = [
            super::hookcapcmd::CAPTURES_ROOT,
            Opt::val(&["--data-dir"], "PATH", "Daisugi data directory."),
            Opt::val(&["--min-interval"], "INTEGER", "Skip if last auto-tend was newer than this many seconds."),
            Opt::flag(&["--force"], "Ignore the min-interval warden."),
            Opt::flag(&["--skip-distill"], "Convert captures-to-traces but don't run tend afterwards."),
            Opt::pair(&["--allow-shell-decomposition"], "--no-allow-shell-decomposition", "Let the envelope admit compound shell (ADR-0010)."),
        ];
        let p = parse_args(args, &opts, 0).map_err(|m| self.usage_stop(CMD, m))?;
        if p.help {
            return self.cmd_help(CMD, "", "Close the captures->traces->distillation loop in one cron-friendly call.", &opts);
        }
        let min_interval = self.click_int(CMD, &p, "--min-interval", 3600)?;
        let data_dir = p.str("--data-dir", &self.data_home());
        let roots = self.capture_roots(&p, &data_dir);
        let force = p.flag("--force");
        let cfg = match super::config::load(&format!("{data_dir}/config.yaml")) {
            Ok(c) => c,
            Err(super::config::ConfigErr::Invalid | super::config::ConfigErr::Yaml(_)) => {
                self.errf(&format!("daisugi {CMD}: pydantic_core._pydantic_core.ValidationError: the config file does not validate\n"));
                return exit(1);
            }
            Err(e) => return self.refuse(CMD, &format!("the config file is not one this binary reads: {e}")),
        };
        if !force && cfg.auto_tend != Some(true) {
            self.out("skipped: background distillation is off. Run `daisugi install` to opt in, or pass --force to tend once anyway.\n");
            return Ok(());
        }
        let stamp = format!("{data_dir}/.hook-auto-tend-last-run");
        let now = now_seconds();
        let last = read_stamp(&stamp).map_err(|e| self.pw_err(CMD, e))?;
        if !force && now - last < min_interval as f64 {
            self.out(&format!(
                "skipped: last run {}s ago (< --min-interval={min_interval}); use --force to override\n",
                (now - last) as i64
            ));
            return Ok(());
        }
        let decompose =
            if p.flag_set("--allow-shell-decomposition") { p.flag("--allow-shell-decomposition") } else { cfg.shell_allow_decomposition };
        // Everything this run would convert is read and checked first, so a
        // capture this binary cannot convert changes nothing.
        let sessions = list_sessions_in(&roots).map_err(|e| self.cap_err(CMD, e))?;
        // Read only: the journal is made or migrated after every refusal.
        let jr = if std::fs::metadata(format!("{data_dir}/journal/index.db")).is_ok() {
            Some(Journal::open_read_only(&data_dir).map_err(|e| self.pw_err(CMD, e))?)
        } else {
            None
        };
        let mut parser = ShellParser::new();
        let mut todo: Vec<Prepared> = vec![];
        for s in &sessions {
            if let Some(j) = &jr {
                if j.is_converted(&s.id).map_err(|e| self.pw_err(CMD, e))? {
                    continue;
                }
            }
            let c = prepare_conversion(&mut parser, s, &s.root, decompose).map_err(|e| self.cap_err(CMD, e))?;
            todo.push(c);
        }
        drop(jr);
        let nconv = todo.iter().filter(|c| matches!(c, Prepared::Convert(..))).count();
        let skip_distill = p.flag("--skip-distill");
        if !skip_distill {
            // The tend that follows the conversions must not refuse after
            // they are written: its checks run now, on the model it would
            // use and under that model's environment, with the conversions
            // counted in.
            if let Some(choice) = autotend::tend_model(&cfg, &data_dir) {
                self.pinned(&autotend::model_env(&choice), |e| t.check(e, &data_dir, &choice, nconv))?;
            }
        }
        // The trace ids are drawn before the first write, so a failed draw
        // changes nothing.
        let mut ids: Vec<String> = vec![];
        for c in &todo {
            if matches!(c, Prepared::Convert(..)) {
                ids.push(token_hex().map_err(|e| self.pw_err(CMD, e))?);
            }
        }
        let j = Journal::open(&data_dir).map_err(|e| self.pw_err(CMD, e))?;
        let mut converted = vec![];
        let mut ids = ids.into_iter();
        for c in &todo {
            match c {
                Prepared::Skip(s, text) => self.errf(&format!("  skipped {}: {text}\n", s.id)),
                Prepared::Convert(session, c) => {
                    let created = format!("{}Z", iso_seconds(now_seconds() as i64));
                    let trace_id = format!("{}-{}", &created[..10], ids.next().unwrap_or_default());
                    j.log(&c.task, &c.env, &c.plan, &c.result, &trace_id, &created).map_err(|e| self.pw_err(CMD, e))?;
                    j.mark_converted(&session.id, &trace_id, now_seconds()).map_err(|e| self.pw_err(CMD, e))?;
                    self.out(&format!("  converted {} \u{2192} {trace_id}\n", session.id));
                    converted.push(trace_id);
                }
            }
        }
        drop(j);
        self.out(&format!("converted {} sessions\n", converted.len()));
        if !skip_distill {
            self.auto_tend_stages(&data_dir, &cfg, force, t)?;
        }
        let write = std::fs::create_dir_all(&data_dir).and_then(|_| std::fs::write(&stamp, float_repr(now)));
        if let Err(e) = write {
            return Err(self.pw_err(CMD, PwErr::Io(e)));
        }
        Ok(())
    }

    /// A capture error: an exception Python raises that this command does
    /// not answer, or input it does not read the Python way, is refused
    /// before anything is written.
    pub(super) fn cap_err(&mut self, cmd: &str, e: CapErr) -> Stop {
        match e {
            CapErr::Raised(typ, msg) => self.pw_err(cmd, PwErr::Unreadable(format!("{typ}: {msg}"))),
            CapErr::InvalidPlan(text) => {
                self.pw_err(cmd, PwErr::Unreadable(format!("pydantic_core._pydantic_core.ValidationError: {text}")))
            }
            CapErr::Pw(e) => self.pw_err(cmd, e),
        }
    }

    /// `Daisugi(data_dir=..., model=...).tend()` as auto-tend runs it: the
    /// defaults, and a failure reported as "tend failed" rather than
    /// raised.
    pub(super) fn run_tend_quiet(&mut self, data_dir: &str, model: &str) -> Result<Option<TendReport>, Stop> {
        self.tend_failed = true;
        let r = self.run_tend(data_dir, model, 3, 30, false, None);
        self.tend_failed = false;
        match r {
            Ok(r) => Ok(Some(r)),
            Err(s) if self.raised => Err(s),
            // run_tend printed its reason as the command's error; auto-tend
            // catches the exception and goes on.
            Err(Stop::Exit(1)) => Ok(None),
            Err(s) => Err(s),
        }
    }
}

// The oracle's tests/test_auto_tend_default.py: the stages
// with a fake tend in place of the distiller.
#[cfg(test)]
mod stage_tests {
    use super::*;
    use std::collections::HashMap;

    /// Records each call of the dry pass and the tend, and the backend the
    /// tend ran under.
    #[derive(Default)]
    struct Fake {
        calls: Vec<String>,
        backend: Option<String>,
        groups: usize,
        kept: usize,
    }

    impl Tend for Fake {
        fn check(&mut self, _: &mut Env, _: &str, _: &TendModel, _: usize) -> Res {
            Ok(())
        }
        fn dry(&mut self, _: &mut Env, _: &str, choice: &TendModel) -> Result<usize, String> {
            self.calls.push(format!("dry {}", choice.model));
            Ok(self.groups)
        }
        fn full(&mut self, e: &mut Env, _: &str, choice: &TendModel) -> Result<Option<Outcome>, Stop> {
            self.calls.push(format!("tend {}", choice.model));
            self.backend = e.env.get("OPENDAISUGI_LLM_BACKEND").cloned();
            Ok(Some(Outcome { created: self.kept, updated: 0, skipped: 0 }))
        }
    }

    fn home(tag: &str, cfg: &str) -> (std::path::PathBuf, String) {
        let h = std::env::temp_dir().join(format!("autotend-stages-{tag}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&h);
        let dd = h.join(".opendaisugi");
        std::fs::create_dir_all(&dd).unwrap();
        std::fs::write(dd.join("config.yaml"), cfg).unwrap();
        (h, dd.to_string_lossy().into_owned())
    }

    fn cap(dd: &str, sid: &str) {
        let root = format!("{dd}/captures");
        std::fs::create_dir_all(&root).unwrap();
        let line = |t: f64, c: &str| {
            format!("{{\"captured_at\": {t:?}, \"session_id\": \"{sid}\", \"tool_name\": \"Bash\", \"step_type\": \"shell\", \"command\": \"{c}\"}}\n")
        };
        std::fs::write(format!("{root}/{sid}.jsonl"), line(1.0, "ls") + &line(2.0, "pwd")).unwrap();
    }

    fn run(h: &std::path::Path, f: &mut Fake, args: &[&str]) -> (Res, String) {
        let mut env = HashMap::new();
        env.insert("HOME".to_string(), h.to_string_lossy().into_owned());
        env.insert("PATH".to_string(), "/nonexistent".to_string());
        env.insert("OPENDAISUGI_LLM_BACKEND".to_string(), "claude-code".to_string());
        let mut e = Env { args: vec![], env, home: h.to_string_lossy().into_owned(), out: vec![], err: vec![],
            tend_failed: false, raised: false, quiet: false, plain: false };
        let args: Vec<String> = args.iter().map(|s| s.to_string()).collect();
        let r = e.auto_tend(&args, f);
        let after = e.env.get("OPENDAISUGI_LLM_BACKEND").cloned();
        assert_eq!(after.as_deref(), Some("claude-code"), "the pin outlived the tend");
        (r, String::from_utf8_lossy(&e.out).into_owned())
    }

    const LOCAL: &str = "auto_tend: true\nauto_tend_model: ollama/q\n";

    #[test]
    fn with_no_local_model_captures_become_traces_and_tend_waits() {
        let (h, dd) = home("waits", "auto_tend: true\n");
        cap(&dd, "s1");
        let mut f = Fake { groups: 1, kept: 1, ..Default::default() };
        let (r, out) = run(&h, &mut f, &["--data-dir", &dd]);
        assert!(r.is_ok(), "{out}");
        assert!(out.contains("converted 1 sessions") && out.contains("tend waits: no local model is set up"), "{out}");
        assert!(f.calls.is_empty(), "{:?}", f.calls);
    }

    #[test]
    fn a_local_run_is_a_dry_pass_then_a_tend_pinned_to_the_local_model() {
        let (h, dd) = home("local", LOCAL);
        cap(&dd, "s1");
        let mut f = Fake { groups: 1, kept: 1, ..Default::default() };
        let (r, out) = run(&h, &mut f, &["--data-dir", &dd]);
        assert!(r.is_ok(), "{out}");
        assert_eq!(f.calls, ["dry ollama/q", "tend ollama/q"]);
        assert_eq!(f.backend.as_deref(), Some("api"));
        assert!(out.contains("dry run: 1 group(s) to distil; tending on ollama/q"), "{out}");
        assert!(out.contains("tend: created=1 updated=0 skipped=0"), "{out}");
    }

    #[test]
    fn a_dry_pass_with_nothing_to_distil_calls_no_model() {
        let (h, dd) = home("nothing", LOCAL);
        cap(&dd, "s1");
        let mut f = Fake { groups: 0, kept: 1, ..Default::default() };
        let (_, out) = run(&h, &mut f, &["--data-dir", &dd]);
        assert_eq!(f.calls, ["dry ollama/q"]);
        assert!(out.contains("dry run: nothing to distil"), "{out}");
    }

    #[test]
    fn force_never_spends_paid_claude_without_the_yes() {
        let (h, dd) = home("force", "");
        cap(&dd, "s1");
        let mut f = Fake { groups: 1, kept: 1, ..Default::default() };
        let (_, out) = run(&h, &mut f, &["--data-dir", &dd, "--force"]);
        assert!(out.contains("tend waits: no local model is set up"), "{out}");
        assert!(f.calls.is_empty(), "{:?}", f.calls);
    }

    #[test]
    fn skip_distill_converts_only() {
        let (h, dd) = home("skip", LOCAL);
        cap(&dd, "s1");
        let mut f = Fake { groups: 1, kept: 1, ..Default::default() };
        let (r, out) = run(&h, &mut f, &["--data-dir", &dd, "--skip-distill"]);
        assert!(r.is_ok(), "{out}");
        assert!(f.calls.is_empty(), "{:?}", f.calls);
    }

    #[test]
    fn a_run_that_kept_nothing_stops_the_next_until_new_traces() {
        let (h, dd) = home("stop", LOCAL);
        cap(&dd, "s1");
        let mut f = Fake { groups: 1, kept: 0, ..Default::default() };
        run(&h, &mut f, &["--data-dir", &dd]);
        assert_eq!(f.calls.len(), 2, "{:?}", f.calls);
        f.calls.clear();
        let (_, out) = run(&h, &mut f, &["--data-dir", &dd, "--min-interval", "0"]);
        assert!(f.calls.is_empty(), "{:?}", f.calls);
        assert!(out.contains("tend skipped: no new traces since a run that kept nothing"), "{out}");
        cap(&dd, "s2");
        run(&h, &mut f, &["--data-dir", &dd, "--min-interval", "0"]);
        assert_eq!(f.calls.len(), 2, "{:?}", f.calls);
    }

    #[test]
    fn a_run_that_kept_something_does_not_stop_the_next() {
        let (h, dd) = home("kept", LOCAL);
        cap(&dd, "s1");
        let mut f = Fake { groups: 1, kept: 1, ..Default::default() };
        run(&h, &mut f, &["--data-dir", &dd]);
        f.calls.clear();
        run(&h, &mut f, &["--data-dir", &dd, "--min-interval", "0"]);
        assert_eq!(f.calls.len(), 2, "{:?}", f.calls);
    }
}
