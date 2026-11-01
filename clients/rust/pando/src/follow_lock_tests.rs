//! The follow lock and the hook counts: the Rust twin of Go's
//! follow_lock_test.go.

use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};
use std::time::SystemTime;

use super::chat::*;
use super::chat_tests::temp_dir;
use super::ctx::Ctx;
use super::fsutil::clip;
use super::hookusage::*;
use super::live::*;
use super::live_tests::{cli_run, line, write_tr};
use super::order::NodeId;

/// A summarizer that, inside each model call, tries to take the store the
/// way a hook does. A model call can wait minutes for the shared graphics
/// card; a hook waits 3 s. So follow must hold no lock while the model runs
/// (96 hooks on 13 Nov were turned away with "another process
/// has this pando store open").
struct LockProbe {
    dir: PathBuf,
    calls: AtomicUsize,
    blocked: AtomicUsize,
    /// Runs inside the call, once.
    during: Mutex<Option<Box<dyn FnOnce() + Send>>>,
}

impl LockProbe {
    fn new(dir: &Path) -> Arc<LockProbe> {
        Arc::new(LockProbe {
            dir: dir.to_path_buf(),
            calls: AtomicUsize::new(0),
            blocked: AtomicUsize::new(0),
            during: Mutex::new(None),
        })
    }

    fn probe(&self) {
        match Chat::open(Config { dir: self.dir.clone(), ..Default::default() }) {
            Err(e) if e == ERR_LOCKED => {
                self.blocked.fetch_add(1, Ordering::SeqCst);
            }
            Ok(mut c) => c.close(),
            Err(_) => {}
        }
    }
}

impl Summarizer for Arc<LockProbe> {
    fn compress(&self, _: &Ctx, m: &Message, _: usize) -> Result<String, String> {
        self.calls.fetch_add(1, Ordering::SeqCst);
        self.probe();
        let f = self.during.lock().unwrap().take();
        if let Some(f) = f {
            f();
        }
        Ok(format!("c {}", clip(&m.text, 60)))
    }
    fn merge(&self, _: &Ctx, _: NodeId, l: &str, r: &str, _: usize) -> Result<String, String> {
        self.calls.fetch_add(1, Ordering::SeqCst);
        self.probe();
        Ok(format!("m {} | {}", clip(l, 40), clip(r, 40)))
    }
}

/// The store dir and the Claude Code project dir of a fresh root.
fn follow_fixture() -> (PathBuf, PathBuf) {
    let root = temp_dir();
    let proj = root.join("projects").join("-work-proj");
    std::fs::create_dir_all(&proj).unwrap();
    (root.join("pando").join("work"), proj)
}

fn big_text(n: usize) -> String {
    "word ".repeat(n)
}

fn ts() -> String {
    date_text(SystemTime::now())
}

fn ev(event: &str, tr: &Path) -> HookEvent {
    HookEvent { event: event.into(), transcript_path: tr.to_string_lossy().into_owned(), ..Default::default() }
}

fn follow_cycles(dir: &Path, proj: &Path, p: &Arc<LockProbe>, log: &mut Vec<u8>) {
    let mut o = FollowOpts::new(dir.to_path_buf(), log);
    o.summarizer = Some(Box::new(p.clone()));
    o.sources.push(Box::new(ClaudeSource::new(proj.parent().unwrap().to_path_buf())));
    let ctx = Ctx::background();
    for _ in 0..6 {
        follow_once(&ctx, &mut o).unwrap();
    }
}

#[test]
fn follow_holds_no_lock_while_the_model_runs() {
    let (dir, proj) = follow_fixture();
    let ts = ts();
    write_tr(&proj.join("s.jsonl"), &[line("user", "u1", &ts, &big_text(300)), line("assistant", "a1", &ts, &big_text(300))]);
    let p = LockProbe::new(&dir);
    let mut log = Vec::new();
    follow_cycles(&dir, &proj, &p, &mut log);
    let calls = p.calls.load(Ordering::SeqCst);
    assert!(calls > 0, "the model was never called");
    let blocked = p.blocked.load(Ordering::SeqCst);
    assert_eq!(blocked, 0, "a hook was locked out during {blocked} of {calls} model calls");
    let c = Chat::open_read_only(&dir).unwrap();
    assert_eq!(c.pending(), 0, "log {}", String::from_utf8_lossy(&log));
}

/// A hook that saves while the model works must keep its messages, and the
/// node the model was asked for must still be written once, with the line
/// the model gave.
#[test]
fn a_hook_saves_during_a_model_call_and_the_node_is_still_written() {
    let (dir, proj) = follow_fixture();
    let ts = ts();
    let tr = proj.join("s.jsonl");
    write_tr(&tr, &[line("user", "u1", &ts, &big_text(300))]);
    let p = LockProbe::new(&dir);
    {
        let (dir, tr, ts) = (dir.clone(), tr.clone(), ts.clone());
        *p.during.lock().unwrap() = Some(Box::new(move || {
            write_tr(&tr, &[line("user", "u1", &ts, &big_text(300)), line("assistant", "a1", &ts, "said during the call")]);
            run_hook(&dir, &ev("Stop", &tr), &[], None);
        }));
    }
    let mut log = Vec::new();
    follow_cycles(&dir, &proj, &p, &mut log);
    if let Ok(b) = std::fs::read_to_string(dir.join(HOOK_LOG_NAME)) {
        panic!("the hook logged an error: {b}");
    }
    let c = Chat::open_read_only(&dir).unwrap();
    assert_eq!((c.count(), c.pending()), (2, 0));
    let n = c.node(NodeId { l: 0, i: 0 }).expect("the first node");
    assert!(n.text.starts_with("c "), "the first node is not the model's line: {:?}", n.text);
}

/// Every hook call adds one line to hook-usage.jsonl: the view given (and its
/// bytes), a save (and how many messages), or a miss (and why).
#[test]
fn the_hook_counts_views_saves_and_misses() {
    let (dir, proj) = follow_fixture();
    let ts = ts();
    let tr = proj.join("s.jsonl");
    write_tr(&tr, &[line("user", "u1", &ts, "hello"), line("assistant", "a1", &ts, "hi")]);
    run_hook(&dir, &ev("Stop", &tr), &[], None);
    let out = run_hook(&dir, &ev("SessionStart", Path::new("")), &[], None);
    assert!(!out.is_empty(), "no view");
    let mut held = super::shortlock_tests::hold_lock(&dir); // a writer stuck in a write
    run_hook(&dir, &ev("UserPromptSubmit", &tr), &[], None);
    held.let_go();

    let raw = std::fs::read_to_string(dir.join(HOOK_USAGE_NAME)).unwrap();
    let first = raw.lines().next().unwrap();
    // The same bytes as Go's json.Marshal of the struct.
    assert!(
        first.starts_with("{\"at\":\"") && first.ends_with("Z\",\"event\":\"Stop\",\"saved\":2}"),
        "{first}"
    );
    let lines = read_hook_usage(&dir, None).unwrap();
    assert_eq!(lines.len(), 3, "{lines:?}");
    assert!(lines[0].event == "Stop" && lines[0].saved == 2 && lines[0].miss.is_empty(), "save line {:?}", lines[0]);
    assert!(
        lines[1].event == "SessionStart" && lines[1].view_bytes != 0 && lines[1].miss.is_empty(),
        "view line {:?}",
        lines[1]
    );
    assert!(lines[2].event == "UserPromptSubmit" && lines[2].miss == "locked", "miss line {:?}", lines[2]);
    let s = summarize_hook_usage(&lines);
    assert!(
        s.views == 1 && s.saves == 1 && s.misses == 1 && s.miss_locked == 1 && s.view_bytes == lines[1].view_bytes,
        "summary {s:?}"
    );
}

#[test]
fn pando_usage_prints_the_counts() {
    let (dir, proj) = follow_fixture();
    let ts = ts();
    let tr = proj.join("s.jsonl");
    write_tr(&tr, &[line("user", "u1", &ts, "hello")]);
    run_hook(&dir, &ev("Stop", &tr), &[], None);
    run_hook(&dir, &ev("SessionStart", Path::new("")), &[], None);
    let data = dir.parent().unwrap().parent().unwrap().to_path_buf();
    let d = data.to_str().unwrap();
    let (code, out, err) = cli_run(&data, &["usage", "--data-dir", d, "--json"], "");
    assert_eq!(code, 0, "{err}");
    let got: serde_json::Value = serde_json::from_str(&out).unwrap_or_else(|e| panic!("{out:?}: {e}"));
    let n = |k: &str| got[k].as_i64().unwrap_or(-1);
    assert!(
        n("views") == 1 && n("saves") == 1 && n("messages_saved") == 1 && n("misses") == 0 && n("view_bytes_mean") > 0,
        "{got}"
    );
    // Go's json.Marshal of a map: the keys sorted.
    let vb = n("view_bytes");
    assert_eq!(
        out,
        format!("{{\"messages_saved\":1,\"misses\":0,\"misses_locked\":0,\"saves\":1,\"view_bytes\":{vb},\"view_bytes_mean\":{vb},\"views\":1}}\n")
    );
    let (code, out, _) = cli_run(&data, &["usage", "--data-dir", d], "");
    assert_eq!(code, 0);
    assert_eq!(out, format!("views:  1 (mean {vb} bytes)\nsaves:  1 (1 messages)\nmisses: 0 (0 with the store held)\n"));
    let (code, out, _) = cli_run(&data, &["usage", "--data-dir", d, "--since", "2999-01-01", "--json"], "");
    assert_eq!(code, 0);
    assert!(out.contains("\"saves\":0") && out.contains("\"views\":0"), "{out}");
    let (code, _, err) = cli_run(&data, &["usage", "--data-dir", d, "--since", "yesterday"], "");
    assert_eq!((code, err.lines().next().unwrap_or("")), (2, "--since needs a date like 2026-03-01, not \"yesterday\""));
    let (code, out, _) = cli_run(&data, &["usage", "--data-dir", d, "--since", "2000-01-01", "--json"], "");
    assert_eq!(code, 0);
    assert!(out.contains("\"saves\":1"), "{out}");
}
