//! Branches: the Rust twin of Go's branch_test.go.

use std::path::{Path, PathBuf};

use super::branch::*;
use super::chat::*;
use super::chat_tests::temp_dir;
use super::cli::{run, CliEnv};
use super::live::{follow_once, ClaudeSource, FollowOpts, SKIP_VAR};

fn put(store: &Path, path: &str, text: &str) {
    let d = if path.is_empty() { store.to_path_buf() } else { ensure_branch(store, path, &None).unwrap() };
    let mut c = Chat::open(Config { dir: d, ..Default::default() }).unwrap();
    assert!(c.append(KIND_USER, text).1.is_none());
    c.close();
}

/// work, payments, payments.ui and other, one message each: flat branches.
fn fixture() -> (PathBuf, PathBuf) {
    let data = temp_dir();
    let store = data.join("pando").join("work");
    put(&store, "", "the household budget sheet lives in the attic");
    put(&store, "payments", "payments reader uses the epub parser");
    put(&store, "payments.ui", "the ui pane uses a lattice icon");
    put(&store, "other", "the other project keeps a secret ledger");
    (data, store)
}

fn cli(data: &Path, vars: &[(&str, &str)], argv: &[&str], stdin: &str) -> (i32, String, String) {
    super::o42::use_gate_home(&data.join("nohome")); // the gate takes its home from the password database
    let argv: Vec<String> = argv.iter().map(|s| s.to_string()).chain(["--data-dir".to_string(), data.to_string_lossy().into_owned()]).collect();
    let (mut out, mut err) = (Vec::new(), Vec::new());
    let mut inp = std::io::Cursor::new(stdin.as_bytes().to_vec());
    let vars: Vec<(String, String)> = vars.iter().map(|(a, b)| (a.to_string(), b.to_string())).collect();
    let g = move |k: &str| vars.iter().find(|(a, _)| a == k).map(|(_, b)| b.clone()).unwrap_or_default();
    let code = run(
        &argv,
        &mut CliEnv {
            stdin: &mut inp,
            out: &mut out,
            err: &mut err,
            data_home: data.to_path_buf(),
            home: data.join("nohome"),
            new_summarizer: None,
            progress: None,
            now: None,
            embed: super::lexical::vector,
            hermes_source: None,
            getenv: Some(&g),
        },
    );
    (code, String::from_utf8(out).unwrap(), String::from_utf8(err).unwrap())
}

fn call(name: &str, args: serde_json::Value) -> String {
    serde_json::json!({"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":name,"arguments":args}}).to_string()
}

#[test]
fn parse_branch_refuses_escapes() {
    for bad in ["", "/abs", "/", "..", "a/..", "a/../b", ".", "a/./b", "a//b", "a/", "a b", "a\\b", "a/b/c/d/e/f/g/h/i", "payments/ui"] {
        assert!(parse_branch(bad).is_err(), "{bad:?} was taken");
    }
    for good in ["payments", "payments.ui", "a.b-c_d"] {
        assert!(parse_branch(good).is_ok(), "{good}");
    }
}

#[test]
fn a_link_at_any_level_is_refused() {
    let (_, store) = fixture();
    std::os::unix::fs::symlink(&store, store.join(BRANCHES_DIR).join("evil")).unwrap();
    assert!(branch_dir(&store, "evil").is_err());
    std::fs::rename(store.join(BRANCHES_DIR), store.join("moved")).unwrap();
    std::os::unix::fs::symlink(store.join("moved"), store.join(BRANCHES_DIR)).unwrap();
    assert!(branch_dir(&store, "payments").is_err());
    assert!(list_branches(&store).is_empty(), "branches listed through a link");
}

#[test]
fn a_bad_marker_is_closed_never_the_store() {
    let (data, store) = fixture();
    std::os::unix::fs::symlink(&store, store.join(BRANCHES_DIR).join("loop")).unwrap();
    for bad in ["..", "/tmp", "nope", "loop", "payments/../other", "payments/ui"] {
        let list = "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}".to_string();
        let input = format!("{list}\n{}\n", call("recall", serde_json::json!({"query":"household budget sheet"})));
        let (_, out, _) = cli(&data, &[(BRANCH_VAR, bad)], &["serve"], &input);
        assert!(out.contains("\"tools\":[]") && !out.contains("budget"), "{bad}: {out}");
        let (code, text, _) = cli(&data, &[(BRANCH_VAR, bad)], &["context"], "");
        assert!(code == 0 && text.is_empty(), "{bad}: {code} {text}");
        let (code, text, _) = cli(&data, &[(BRANCH_VAR, bad)], &["recall", "budget"], "");
        assert!(code != 0 && !text.contains("budget"), "{bad}: {code} {text}");
    }
}

#[test]
fn a_branch_serves_itself_only() {
    let (data, store) = fixture();
    let calls = [
        call("recall", serde_json::json!({"query":"household budget sheet"})),
        call("recall", serde_json::json!({"query":"secret ledger"})),
        call("recall", serde_json::json!({"query":"epub parser lattice icon"})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":".."})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":"../other"})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":format!("/{}", store.join(BRANCHES_DIR).join("other").display())})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":"other"})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":"payments.ui"})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":"payments/ui"})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":"ui/../../other"})),
        call("zoom", serde_json::json!({"id":0,"n":1,"child":"../../other"})),
        call("zoom", serde_json::json!({"id":0,"n":1,"child":"w-9"})),
        call("date", serde_json::json!({"id":0,"branch":".."})),
        call("zoom", serde_json::json!({"id":0,"n":1})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":"payments"})),
        call("view", serde_json::json!({})),
    ];
    let (_, out, _) = cli(&data, &[(BRANCH_VAR, "payments")], &["serve"], &(calls.join("\n") + "\n"));
    let lines: Vec<&str> = out.trim().lines().collect();
    assert_eq!(lines.len(), 16, "{out}");
    assert!(!lines[0].contains("budget") && !lines[1].contains("ledger"), "{out}");
    assert!(lines[2].contains("0+1\\t") && !lines[2].contains("ui:0+1") && !lines[2].contains("lattice"), "{}", lines[2]);
    for l in &lines[3..13] {
        assert!(l.contains("\"isError\":true") && !l.contains("ledger") && !l.contains("budget"), "{l}");
    }
    for l in &lines[13..15] {
        assert!(l.contains("epub parser") && !l.contains("lattice icon"), "{l}");
    }
    assert!(
        lines[15].contains("epub parser") && !lines[15].contains("budget") && !lines[15].contains("- payments.ui: ") && !lines[15].contains("- other"),
        "view: {}",
        lines[15]
    );
    // A worker of the branch: no view tool, no view.
    let list = "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}";
    let (_, out, _) = cli(&data, &[(BRANCH_VAR, "payments"), (SKIP_VAR, "1")], &["serve"], &format!("{list}\n"));
    assert!(out.contains("\"recall\"") && !out.contains("\"view\""), "{out}");
    let (code, text, _) = cli(&data, &[(BRANCH_VAR, "payments"), (SKIP_VAR, "1")], &["context"], "");
    assert!(code == 0 && text.is_empty());
}

#[test]
fn a_branch_sees_itself_not_its_neighbours() {
    let (data, _) = fixture();
    let (_, out, _) = cli(&data, &[(BRANCH_VAR, "payments.ui")], &["recall", "epub parser lattice icon budget ledger"], "");
    assert!(out.contains("lattice") && !out.contains("epub") && !out.contains("budget") && !out.contains("ledger"), "{out}");
    let (_, out, _) = cli(&data, &[(BRANCH_VAR, "payments")], &["context"], "");
    assert!(out.contains("the branch payments") && !out.contains("the ui pane") && !out.contains(BRANCH_LINES_HEAD), "{out}");
}

#[test]
fn the_root_sees_every_branch_with_its_label_and_names_the_live_ones() {
    let (data, store) = fixture();
    let (_, out, _) = cli(&data, &[], &["recall", "secret ledger epub lattice budget"], "");
    for want in ["0+1\t", "payments:0+1\t", "payments.ui:0+1\t", "other:0+1\t"] {
        assert!(out.contains(want), "no {want} in {out}");
    }
    close_branch(&store, "other", &None).unwrap();
    let text = super::live::view_context_of(&store).unwrap();
    assert!(text.contains(BRANCH_LINES_HEAD) && text.contains("- payments: payments reader uses the epub parser"), "{text}");
    assert!(!text.contains("- other:") && text.contains("- payments.ui: the ui pane"), "{text}");
    assert_eq!(Chat::open_read_only(&store).unwrap().view_context(), text);
    let (_, out, _) = cli(&data, &[], &["branches"], "");
    assert!(out.contains("other\tclosed\t1\t-\t") && out.contains("payments.ui\topen\t1\t-\t"), "{out}");
    let (_, out, _) = cli(&data, &[], &["zoom", "0", "1", "--branch", "payments.ui"], "");
    assert!(out.contains("lattice icon"), "{out}");
}

#[test]
fn a_branch_process_cannot_write_by_hand() {
    let (data, _) = fixture();
    for verb in [&["append", "x"][..], &["tend"], &["stores"], &["close", "payments"], &["import"], &["migrate"], &["branch", "x"], &["flatten"]] {
        let (code, _, err) = cli(&data, &[(BRANCH_VAR, "payments")], verb, "");
        assert!(code == 1 && err.contains("a branch of the memory"), "{verb:?}: {code} {err}");
    }
}

fn transcript(dir: &Path, sid: &str, lines: &[(&str, &str)]) -> PathBuf {
    std::fs::create_dir_all(dir).unwrap();
    let p = dir.join(format!("{sid}.jsonl"));
    let body: Vec<String> = lines
        .iter()
        .enumerate()
        .map(|(k, (typ, text))| {
            format!("{{\"type\":\"{typ}\",\"uuid\":\"{sid}-{k}\",\"sessionId\":\"{sid}\",\"cwd\":\"/work/proj\",\"timestamp\":\"2026-11-05T10:00:00Z\",\"message\":{{\"role\":\"{typ}\",\"content\":[{{\"type\":\"text\",\"text\":\"{text}\"}}]}}}}")
        })
        .collect();
    std::fs::write(&p, body.join("\n") + "\n").unwrap();
    p
}

fn texts(dir: &Path) -> String {
    if !has_main(dir) {
        return String::new();
    }
    let c = Chat::open_read_only(dir).unwrap();
    (0..c.count()).map(|i| c.message(i).unwrap().text + "\n").collect()
}

#[test]
fn the_branch_hook_logs_into_the_branch_never_the_store() {
    let (data, store) = fixture();
    // A hook reads a transcript only under $HOME/.claude/projects (O42); the
    // test HOME is data/nohome.
    let proj = data.join("nohome/.claude/projects/-p");
    let tr = transcript(&proj, "lead1", &[("user", "lead brief: build the reader"), ("assistant", "reader plan ready")]);
    let ev = |e: &str| serde_json::json!({"hook_event_name": e, "session_id": "lead1", "transcript_path": tr.to_string_lossy()}).to_string();
    let (code, out, _) = cli(&data, &[(BRANCH_VAR, "payments")], &["hook"], &ev("SessionStart"));
    assert!(code == 0 && out.contains("epub parser") && !out.contains("budget"), "{out}");
    cli(&data, &[(BRANCH_VAR, "payments")], &["hook"], &ev("Stop"));
    assert!(texts(&store.join(BRANCHES_DIR).join("payments")).contains("reader plan ready"));
    assert!(!texts(&store).contains("reader"));
    // The owner's own hook (no marker) in the branch's folder routes it too.
    let folder = temp_dir();
    set_branch_folder(&store, "payments", &folder.to_string_lossy()).unwrap();
    transcript(&proj, "lead1", &[("user", "lead brief: build the reader"), ("assistant", "reader plan ready"), ("user", "resumed from a plain terminal")]);
    let stop = serde_json::json!({"hook_event_name": "Stop", "session_id": "lead1", "transcript_path": tr.to_string_lossy(), "cwd": folder.to_string_lossy()}).to_string();
    cli(&data, &[], &["hook"], &stop);
    assert!(!texts(&store).contains("resumed"));
    assert!(texts(&store.join(BRANCHES_DIR).join("payments")).contains("resumed"));
}

#[test]
fn follow_routes_a_folder_session_from_its_first_line() {
    let (_, store) = fixture();
    let proj = temp_dir().join("projects").join("-p");
    // coppice sets the folder before the lead starts.
    let folder = temp_dir().join("ui-clone");
    set_branch_folder(&store, "payments.ui", &folder.to_string_lossy()).unwrap();
    super::flat_tests::transcript_in(&proj, "uilead", &folder, &["first words of the ui lead"]);
    transcript(&proj, "owner1", &[("user", "the owner speaks at the root")]);
    let mut log = Vec::new();
    let mut o = FollowOpts::new(store.clone(), &mut log);
    o.sources = vec![Box::new(ClaudeSource::new(proj.parent().unwrap().to_path_buf()))];
    follow_once(&super::ctx::Ctx::default(), &mut o).unwrap();
    let root = texts(&store);
    assert!(!root.contains("ui lead") && root.contains("owner speaks"), "{root}");
    assert!(texts(&store.join(BRANCHES_DIR).join("payments.ui")).contains("first words of the ui lead"));
}

#[test]
fn tend_covers_every_branch() {
    let (data, store) = fixture();
    let long = "word ".repeat(300);
    for p in ["", "payments", "payments.ui", "other"] {
        put(&store, p, &long);
    }
    let (_, out, _) = cli(&data, &[], &["tend", "--dry-run"], "");
    for want in ["branches/payments/1+1", "branches/payments.ui/1+1", "branches/other/1+1"] {
        assert!(out.contains(want), "no {want} in {out}");
    }
    assert!(!out.contains("children"), "{out}");
}

// F3: a folder sends every session whose cwd is under the lead's worktree
// to its branch, a `claude -p` of the lead's included.
#[test]
fn a_folder_sends_the_worktrees_sessions_to_the_branch() {
    let (_, store) = fixture();
    let wt = temp_dir().join("payments-worktrees").join("lead-payments");
    set_branch_folder(&store, "payments", &wt.to_string_lossy()).unwrap();
    let proj = temp_dir().join("projects").join("-wt");
    super::flat_tests::transcript_in(&proj, "cp1", &wt.join("sub"), &["draft the release notes"]);
    transcript(&proj, "owner2", &[("user", "the owner elsewhere")]);
    let mut log = Vec::new();
    let mut o = FollowOpts::new(store.clone(), &mut log);
    o.sources = vec![Box::new(ClaudeSource::new(proj.parent().unwrap().to_path_buf()))];
    follow_once(&super::ctx::Ctx::default(), &mut o).unwrap();
    let root = texts(&store);
    assert!(!root.contains("release notes") && root.contains("owner elsewhere"), "{root}");
    assert!(texts(&store.join(BRANCHES_DIR).join("payments")).contains("release notes"));
    assert_eq!(branch_for_cwd(&store, &format!("{}-other", wt.display())), "", "a sibling dir matched the folder");
}

#[test]
fn a_closed_branch_stays_closed_and_view_names_branches() {
    let (data, store) = fixture();
    close_branch(&store, "payments", &None).unwrap();
    ensure_branch(&store, "payments", &None).unwrap();
    let d = existing_branch(&store, "payments").unwrap();
    assert_eq!(read_branch(&d).unwrap().state, BRANCH_CLOSED);
    reopen_branch(&store, "payments", &None).unwrap();
    assert_eq!(read_branch(&d).unwrap().state, BRANCH_OPEN);
    let (_, _, err) = cli(&data, &[(SKIP_VAR, "1")], &["stores"], "");
    assert!(err.contains("this process is a worker of the memory; stores"), "{err}");
    let (_, out, _) = cli(&data, &[], &["view"], "");
    assert!(out.contains(BRANCH_LINES_HEAD) && out.contains("- payments: "), "{out}");
}
