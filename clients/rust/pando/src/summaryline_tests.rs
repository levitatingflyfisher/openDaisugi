//! The owner's way: the model that is talking writes the
//! bottom line for its own reply, so no model loads to summarize it. The
//! reply ends with <pando-line>...</pando-line>; the hook keeps the line on
//! the message, and the reply's node is that line, with no model call. The
//! Rust twin of Go's summaryline_test.go.

use std::path::{Path, PathBuf};
use std::sync::atomic::Ordering;
use std::time::SystemTime;

use super::chat::*;
use super::chat_tests::{temp_dir, Fake};
use super::ctx::Ctx;
use super::live::*;
use super::live_tests::{line, write_tr};
use super::order::NodeId;
use super::tend::tend;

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

fn stop(dir: &Path, tr: &Path) {
    let ev = HookEvent { event: "Stop".into(), transcript_path: tr.to_string_lossy().into_owned(), ..Default::default() };
    run_hook(dir, &ev, &[], None);
}

#[test]
fn a_replys_own_line_is_its_node_with_no_model_call() {
    let (dir, proj) = follow_fixture();
    let ts = date_text(SystemTime::now());
    let tr = proj.join("s.jsonl");
    let want_line = "Fixed the import queue; 3 tests added.";
    // line() puts the text in JSON as written, so the two newlines go in as
    // escapes.
    let reply = format!("{}\n\n<pando-line>{want_line}</pando-line>", big_text(300));
    let json_reply = reply.replace('\n', "\\n");
    write_tr(&tr, &[line("user", "u1", &ts, "fix it"), line("assistant", "a1", &ts, &json_reply)]);
    stop(&dir, &tr);
    let c = Chat::open_read_only(&dir).unwrap();
    let m = c.message(1).unwrap();
    assert_eq!(m.text, format!("claude assistant in proj: {reply}"), "the reply was not kept word for word");
    assert_eq!(m.line, want_line);
    let mut w = Chat::open(Config { dir: dir.clone(), ..Default::default() }).unwrap();
    let fs = Fake::default();
    let (_, err) = tend(&Ctx::background(), &mut w, &fs, 0);
    assert!(err.is_none(), "{err:?}");
    assert_eq!(fs.compress.load(Ordering::SeqCst), 0, "the model was asked to compress");
    let n = w.node(NodeId { l: 0, i: 1 }).cloned();
    assert!(n.as_ref().is_some_and(|n| n.text == want_line), "node 1 = {n:?}");
    w.close();
}

#[test]
fn a_reply_with_no_line_or_a_long_one_still_goes_to_the_model() {
    let long = format!("\\n<pando-line>{}</pando-line>", "x".repeat(DEFAULT_NODE_BYTES + 1));
    for (name, tail) in [("no line", String::new()), ("a line too long", long)] {
        let (dir, proj) = follow_fixture();
        let ts = date_text(SystemTime::now());
        let tr = proj.join("s.jsonl");
        write_tr(&tr, &[line("assistant", "a1", &ts, &format!("{}{tail}", big_text(300)))]);
        stop(&dir, &tr);
        let mut w = Chat::open(Config { dir: dir.clone(), ..Default::default() }).unwrap();
        let fs = Fake::default();
        let (_, err) = tend(&Ctx::background(), &mut w, &fs, 0);
        assert!(err.is_none(), "{name}: {err:?}");
        w.close();
        assert_eq!(fs.compress.load(Ordering::SeqCst), 1, "{name}: compress calls");
    }
}

/// The hook's first context asks the agent for the line.
#[test]
fn the_session_context_asks_for_the_line() {
    let (dir, proj) = follow_fixture();
    let ts = date_text(SystemTime::now());
    let tr = proj.join("s.jsonl");
    write_tr(&tr, &[line("user", "u1", &ts, "hello")]);
    stop(&dir, &tr);
    let out = run_hook(&dir, &HookEvent { event: "SessionStart".into(), ..Default::default() }, &[], None);
    let v: serde_json::Value = serde_json::from_str(&out).unwrap_or(serde_json::Value::Null);
    let ctx = v["hookSpecificOutput"]["additionalContext"].as_str().unwrap_or("");
    assert!(ctx.contains("<pando-line>"), "SessionStart context: {out:?}");
}

/// `daisugi pando context` is how Hermes, pi and OpenCode get the memory:
/// the ask is in the view itself, once (Go 1e29e226).
#[test]
fn the_view_context_asks_for_the_line_once() {
    let dir = temp_dir();
    let mut c = Chat::open(Config { dir: dir.clone(), ..Default::default() }).unwrap();
    assert!(c.append(KIND_USER, "hello").1.is_none());
    assert_eq!(c.view_context().matches("<pando-line>").count(), 1, "{}", c.view_context());
    c.close();
    // The hook gives it once too.
    let (d2, proj) = follow_fixture();
    let ts = date_text(SystemTime::now());
    let tr = proj.join("s.jsonl");
    write_tr(&tr, &[line("user", "u1", &ts, "hello")]);
    stop(&d2, &tr);
    let out = run_hook(&d2, &HookEvent { event: "SessionStart".into(), ..Default::default() }, &[], None);
    assert_eq!(out.matches("pando-line").count(), 2, "{out}");
}
