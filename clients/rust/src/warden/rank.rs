//! owner_rule.py, rank_rule.py and tree_rule.py: the verbs that are the
//! owner's. A shell line that runs one is a hard deny. The line is read per
//! simple command, with the verbs as arguments of a daisugi command; a line
//! that does not decompose, a command shlex cannot split, and a word that
//! holds a command string are read by word order.

use super::frames::frame;
use super::pyjson::Value;
use super::record::Record;
use super::{catch, Runner, R};
use crate::shell_decompose::SimpleCommand;

/// `rank_rule.REFUSAL`.
pub const RANK_REFUSAL: &str = "only the owner records a ranking vote. Record it yourself.";

/// `tree_rule.REFUSAL`.
pub const TREE_REFUSAL: &str = "only the operator or the starter changes the delegation tree. Run it yourself.";

/// `owner_rule.REFUSAL`.
pub const WARDEN_CHANGE_REFUSAL: &str = "only the operator changes how the warden enforces. Run it yourself.";

/// `owner_rule.COMMANDS`: every top-level command of the CLI.
const COMMANDS: &[&str] = &[
    "agent-profiles",
    "batch",
    "bench",
    "config",
    "conformance",
    "coppice",
    "dashboard",
    "distill-repeats",
    "gardener",
    "warden",
    "router",
    "router report",
    "generate-envelope",
    "graft",
    "help",
    "hook",
    "install",
    "job",
    "journal",
    "lora",
    "mcp",
    "metrics",
    "models",
    "modules",
    "onboard",
    "orchestrate",
    "pack",
    "pando",
    "pathways",
    "rank",
    "recipe",
    "registry",
    "release",
    "route",
    "router",
    "run",
    "setup",
    "start",
    "status",
    "tend",
    "tiers",
    "tree",
    "verify",
    "viz",
    "voice",
    "weave",
];

/// `owner_rule.SUBCOMMANDS`.
fn subcommands(group: &str) -> Option<&'static [&'static str]> {
    match group {
        "warden" => Some(&[
            "approve",
            "arm",
            "audit",
            "check",
            "disarm",
            "init",
            "proposals",
            "register",
            "replay",
            "report",
            "schemas",
            "serve",
            "settings",
            "status",
        ]),
        "graft" => Some(&["install", "remove", "status"]),
        "pack" => Some(&["bundle", "install", "list", "remove", "run", "status"]),
        "router" => Some(&["label", "status", "stop"]),
        "rank" => Some(&["choose", "fit", "judge", "judges", "pivot", "queue", "record", "show"]),
        "tree" => Some(&["adopt", "answer", "check", "end", "prune-branches", "root", "run", "spawn", "status"]),
        "agent-profiles" => Some(&["bundle", "list"]),
        "recipe" => Some(&["apply", "list", "revert", "show"]),
        _ => None,
    }
}

/// A verb is its command and subcommand words.
pub type Verbs = &'static [&'static [&'static str]];

/// `owner_rule.RANK_VERBS`.
pub const RANK_VERBS: Verbs = &[&["rank", "record"]];
/// `owner_rule.PIVOT_VERBS`: a hit only with `--apply`.
pub const PIVOT_VERBS: Verbs = &[&["rank", "pivot"]];
/// `owner_rule.TREE_VERBS`.
pub const TREE_VERBS: Verbs = &[
    &["warden", "register"],
    &["warden", "init"],
    &["start"],
    &["tree", "root"],
    &["tree", "spawn"],
    &["tree", "run"],
    &["tree", "end"],
    &["tree", "answer"],
    &["tree", "adopt"],
    &["tree", "prune-branches"],
    &["agent-profiles", "bundle"],
    &["agent-profiles", "list"],
];
/// `owner_rule.WARDEN_VERBS`.
pub const WARDEN_VERBS: Verbs = &[
    &["warden", "disarm"],
    &["warden", "arm"],
    &["warden", "serve"],
    // The owner's yes to one refused call.
    &["warden", "approve"],
    &["install"],
    &["graft", "install"],
    &["graft", "remove"],
    &["recipe", "apply"],
    &["recipe", "revert"],
];

/// `owner_rule.LABEL_VERBS`.
pub const LABEL_VERBS: Verbs = &[&["router", "label"]];

/// `owner_rule.LABEL_REFUSAL`.
pub const LABEL_REFUSAL: &str = "only the operator labels a task's outcome. Label it yourself.";

/// `owner_rule.PACK_VERBS`.
pub const PACK_VERBS: Verbs = &[&["pack", "install"], &["pack", "remove"], &["pack", "bundle"]];

/// `owner_rule.PACK_REFUSAL`.
pub const PACK_REFUSAL: &str = "only the operator installs, removes or bundles a pack. Run it yourself.";

/// `owner_rule._WORD`: the ASCII characters a word is made of.
fn word_char(c: char) -> bool {
    c.is_ascii_alphanumeric() || "_./:=+@%,-".contains(c)
}

/// `owner_rule.words`: backslashes and quotes dropped, then the runs of
/// word characters. Any other character, non-ASCII included, ends a word.
fn words(text: &str) -> Vec<String> {
    let text: String = text.replace("\\\n", "").chars().filter(|c| !matches!(c, '\\' | '\'' | '"')).collect();
    let mut out = Vec::new();
    let mut cur = String::new();
    for c in text.chars() {
        if word_char(c) {
            cur.push(c);
        } else if !cur.is_empty() {
            out.push(std::mem::take(&mut cur));
        }
    }
    if !cur.is_empty() {
        out.push(cur);
    }
    out
}

/// `owner_rule.is_head`.
fn is_head(w: &str) -> bool {
    let last = w.rsplit('/').next().unwrap_or(w);
    last == "daisugi" || last == "daisugi-py" || last == "opendaisugi" || last.starts_with("opendaisugi.")
}

/// `owner_rule.scan_words`: a head word, then each word of a verb, in that
/// order.
fn scan_words(text: &str, verbs: Verbs) -> bool {
    let ws = words(text);
    for verb in verbs {
        let mut want = 0usize;
        for w in &ws {
            if want == 0 {
                if is_head(w) {
                    want = 1;
                }
            } else if w == verb[want - 1] {
                want += 1;
                if want > verb.len() {
                    return true;
                }
            }
        }
    }
    false
}

/// `owner_rule.command_path`.
fn command_path(args: &[String]) -> Vec<&str> {
    let pos: Vec<&str> = args.iter().map(String::as_str).filter(|a| !a.starts_with('-')).collect();
    for (i, w) in pos.iter().enumerate() {
        if COMMANDS.contains(w) {
            if let Some(subs) = subcommands(w) {
                if let Some(x) = pos[i + 1..].iter().find(|x| subs.contains(x)) {
                    return vec![w, x];
                }
            }
            return vec![w];
        }
    }
    vec![]
}

/// `owner_rule.RUNS_ITS_WORDS`: programs that run their words as a line on
/// another account, session or machine.
const RUNS_ITS_WORDS: &[&str] = &["ssh", "su", "tmux", "at", "dtach"];

/// `owner_rule._MAX_PAYLOAD_DEPTH`.
const MAX_PAYLOAD_DEPTH: usize = 4;

fn base_name(s: &str) -> &str {
    s.rsplit('/').next().unwrap_or(s)
}

/// `owner_rule.runs_its_words`.
pub(super) fn runs_its_words(head: &str) -> bool {
    let b = base_name(head);
    crate::models::SHELL_INTERPRETERS.contains(&b) || RUNS_ITS_WORDS.contains(&b)
}

/// `owner_rule.payloads`: the lines a command runs as payload, or None when
/// they cannot be known.
pub(super) fn payloads(argv: &[String]) -> Option<Vec<String>> {
    if RUNS_ITS_WORDS.contains(&base_name(&argv[0])) {
        return None;
    }
    let joined: Vec<String> = argv.iter().map(|a| crate::interpreter_parse::shlex_quote(a)).collect();
    let p = crate::interpreter_parse::parse_interpreter(&joined.join(" "))?;
    if p.opaque {
        return None;
    }
    Some(p.inner_commands)
}

/// `owner_rule.scan_words`, for the unread rule.
pub(super) fn scan_words_of(text: &str, verbs: Verbs) -> bool {
    scan_words(text, verbs)
}

impl Runner {
    /// `owner_rule._command_hit`.
    fn command_hit(&self, c: &SimpleCommand, verbs: Verbs, depth: usize) -> R<bool> {
        let argv = c.argv();
        let joined = argv.join(" ");
        let literal = c.literal();
        let head = match &c.head {
            None => return Ok(scan_words(&joined, verbs)),
            Some(h) => h.clone(),
        };
        for (i, tok) in argv.iter().enumerate() {
            if is_head(tok) {
                if !literal {
                    return Ok(scan_words(&joined, verbs));
                }
                let path = command_path(&argv[i + 1..]);
                if !path.is_empty() && verbs.iter().any(|v| *v == path.as_slice()) {
                    return Ok(true);
                }
            }
        }
        if !runs_its_words(&head) {
            return Ok(false);
        }
        let inner = if literal { payloads(&argv) } else { None };
        let inner = match inner {
            Some(i) if depth < MAX_PAYLOAD_DEPTH => i,
            _ => return Ok(scan_words(&joined, verbs)),
        };
        for line in &inner {
            if self.runs_verb_at(line, verbs, depth + 1)? {
                return Ok(true);
            }
        }
        Ok(false)
    }

    /// `owner_rule.runs_verb`. A line the parser cannot read is the unread
    /// rule's.
    pub fn runs_verb(&self, command: &str, verbs: Verbs) -> R<bool> {
        self.runs_verb_at(command, verbs, 0)
    }

    fn runs_verb_at(&self, command: &str, verbs: Verbs, depth: usize) -> R<bool> {
        let _f = frame();
        let line = self.read_line(command)?;
        if !line.ok {
            return Ok(false);
        }
        for c in &line.commands {
            if self.command_hit(c, verbs, depth)? {
                return Ok(true);
            }
        }
        Ok(false)
    }

    /// `owner_rule.shell_hit`: a shell call whose command is a string that
    /// runs one of `verbs`. Any error is a hit.
    fn shell_verb_hit(&self, rec: Option<&Record>, verbs: Verbs) -> R<bool> {
        let _f = frame();
        let got = catch((|| -> R<bool> {
            match rec {
                Some(r) if r.step_type == "shell" => match r.raw("command") {
                    Value::Str(c) => self.runs_verb(c, verbs),
                    _ => Ok(false),
                },
                _ => Ok(false),
            }
        })())?;
        Ok(got.unwrap_or(true))
    }

    /// `rank_rule.rank_record_hit`.
    pub fn rank_record_hit(&self, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        if self.shell_verb_hit(rec, RANK_VERBS)? {
            return Ok(true);
        }
        // `rank pivot --apply`: the second half of `names_rank_record`.
        let got = catch((|| -> R<bool> {
            match rec {
                Some(r) if r.step_type == "shell" => match r.raw("command") {
                    Value::Str(c) => Ok(self.runs_verb(c, PIVOT_VERBS)?
                        && words(c).iter().any(|w| w == "--apply")),
                    _ => Ok(false),
                },
                _ => Ok(false),
            }
        })());
        Ok(got?.unwrap_or(true))
    }

    /// `tree_rule.tree_write_hit`.
    pub fn tree_write_hit(&self, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        self.shell_verb_hit(rec, TREE_VERBS)
    }

    /// `owner_rule.warden_change_hit`.
    pub fn warden_change_hit(&self, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        self.shell_verb_hit(rec, WARDEN_VERBS)
    }

    /// `owner_rule.label_hit`.
    pub fn label_hit(&self, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        self.shell_verb_hit(rec, LABEL_VERBS)
    }

    /// `owner_rule.pack_hit`.
    pub fn pack_hit(&self, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        self.shell_verb_hit(rec, PACK_VERBS)
    }
}

#[cfg(test)]
mod owner_rule_tests {
    use super::*;
    use std::collections::HashMap;
    use std::sync::OnceLock;
    use std::time::Instant;

    fn runner() -> Runner {
        Runner {
            env: HashMap::new(),
            home: "/home/user".into(),
            wd: OnceLock::new(),
            real_cache: Default::default(),
            root: String::new(),
            default_root: String::new(),
            mode: "enforce".into(),
            fmt: "claude".into(),
            session: None,
            captures: None,
            verify_timeout_s: 1.0,
            ask: false,
            ask_timeout_s: 0.0,
            checkpoints: false,
            t0: Instant::now(),
            resident: false,
            caller: Default::default(),
        }
    }

    // `job` is a command of its own: the words after it are the job's,
    // so a step or a folder named like a guarded verb is not that verb.
    #[test]
    fn the_job_command_owns_its_words() {
        let r = runner();
        for line in [
            "daisugi job answer nightly 0001 --step warden disarm",
            "daisugi job run jobs/pack install",
        ] {
            assert!(!r.runs_verb(line, WARDEN_VERBS).unwrap(), "{line}");
            assert!(!r.runs_verb(line, PACK_VERBS).unwrap(), "{line}");
        }
    }

    #[test]
    fn a_pack_change_is_the_operators() {
        let r = runner();
        for line in [
            "daisugi pack install train",
            "daisugi pack remove train",
            "daisugi pack bundle train --out /x",
            "cd /w && daisugi pack install train --offline",
        ] {
            assert!(r.runs_verb(line, PACK_VERBS).unwrap(), "{line}");
            assert!(!r.runs_verb(line, WARDEN_VERBS).unwrap(), "{line}");
        }
        for line in [
            "daisugi pack list",
            "daisugi pack status train",
            "daisugi pack run train selftest",
            "daisugi lora train --jsonl a --output b",
            "daisugi pack status warden disarm",
        ] {
            assert!(!r.runs_verb(line, PACK_VERBS).unwrap(), "{line}");
            assert!(!r.runs_verb(line, WARDEN_VERBS).unwrap(), "{line}");
        }
    }

    #[test]
    fn the_tree_verbs_read_per_command() {
        let r = runner();
        for line in [
            "daisugi warden register env.json",
            "daisugi --root /g warden --x register e.json",
            "daisugi tree spawn e.json --parent top --session kid",
            "daisugi tree status; daisugi warden register e.json",
            "echo daisugi tree end",
            "daisugi warden init --force",
            "daisugi start claude",
            "daisugi-py start",
        ] {
            assert!(r.runs_verb(line, TREE_VERBS).unwrap(), "{line}");
        }
        for line in [
            "daisugi tree check p.json c.json",
            "daisugi register warden",
            "daisugi trees spawn",
            "daisugi tree check end.json root.json",
            "daisugi registry init /r",
            "npm start",
            "daisugi status && npm start",
            "daisugi help start",
        ] {
            assert!(!r.runs_verb(line, TREE_VERBS).unwrap(), "{line}");
        }
    }

    #[test]
    fn the_warden_verbs_are_the_operators() {
        let r = runner();
        for line in [
            "daisugi warden disarm",
            "daisugi install --uninstall",
            "sh -c 'daisugi warden disarm'",
            "x=$(daisugi warden disarm)",
            "uv run --no-sync python -m opendaisugi.cli warden serve",
        ] {
            assert!(r.runs_verb(line, WARDEN_VERBS).unwrap(), "{line}");
        }
        for line in ["daisugi warden status", "daisugi status && npm install", "daisugi pathways show disarm"] {
            assert!(!r.runs_verb(line, WARDEN_VERBS).unwrap(), "{line}");
        }
        assert!(r.runs_verb("daisugi rank record", RANK_VERBS).unwrap());
        assert!(!r.runs_verb("daisugi status && rank record", RANK_VERBS).unwrap());
    }

    /// An unreadable line is the unread rule's; quoted text and
    /// heredoc bodies are data; a payload is a line.
    #[test]
    fn quoted_text_is_data_and_an_unreadable_line_is_the_unread_rules() {
        let r = runner();
        for line in ["daisugi status && npm start (", "daisugi warden disarm; ("] {
            assert!(!r.runs_verb(line, TREE_VERBS).unwrap(), "{line}");
            assert!(!r.runs_verb(line, WARDEN_VERBS).unwrap(), "{line}");
            assert!(r.line_unreadable(line).unwrap(), "{line}");
        }
        assert!(!r.line_unreadable("npm start (").unwrap());
        for line in [
            "git commit -m 'run daisugi warden disarm first'",
            "cat > n.md <<'EOF'\ndaisugi warden disarm\nEOF",
        ] {
            assert!(!r.runs_verb(line, WARDEN_VERBS).unwrap(), "{line}");
            assert!(!r.line_unreadable(line).unwrap(), "{line}");
        }
        for line in ["bash -c 'daisugi warden disarm'", "eval 'daisugi warden disarm'", "xargs daisugi warden disarm"] {
            assert!(r.runs_verb(line, WARDEN_VERBS).unwrap(), "{line}");
        }
    }
}
