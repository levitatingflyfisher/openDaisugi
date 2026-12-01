//! A harness with no transcript the hook can read (pi) sends its turn as a
//! Turn event: the messages themselves. The hook logs each once, the user's
//! words as the owner's and the reply as the agent's, and a reply keeps its
//! own line. The Rust twin of Go's turn_test.go.

use std::path::Path;

use super::branch::{has_main, set_branch_folder, BRANCHES_DIR, BRANCH_VAR};
use super::chat::*;
use super::chat_tests::temp_dir;
use super::flat_tests::{cli, flat_fixture, texts};
use super::live::SKIP_VAR;
use super::turn::TurnMsg;

fn msg(role: &str, text: &str, at_ms: i64) -> TurnMsg {
    TurnMsg { role: role.into(), text: text.into(), at_ms }
}

fn turn_ev(harness: &str, sid: &str, cwd: &Path, msgs: &[TurnMsg]) -> String {
    let msgs: Vec<serde_json::Value> =
        msgs.iter().map(|m| serde_json::json!({"role": m.role, "text": m.text, "at_ms": m.at_ms})).collect();
    serde_json::json!({"hook_event_name": "Turn", "harness": harness, "session_id": sid,
        "cwd": cwd.to_string_lossy(), "messages": msgs})
    .to_string()
}

fn msg_count(dir: &Path) -> i64 {
    if !has_main(dir) {
        return 0;
    }
    Chat::open_read_only(dir).unwrap().count()
}

fn last_messages(dir: &Path, n: i64) -> Vec<Message> {
    let c = Chat::open_read_only(dir).unwrap();
    (c.count() - n..c.count()).map(|i| c.message(i).unwrap()).collect()
}

#[test]
fn a_turn_is_logged_once_with_the_replys_own_line() {
    let (data, store) = flat_fixture();
    let cwd = temp_dir().join("reader");
    let before = msg_count(&store);
    let ev = turn_ev(
        "pi",
        "s1",
        &cwd,
        &[
            msg("user", "fix the reader <pando-line>not mine</pando-line>", 1000),
            msg("assistant", "Fixed it.\n<pando-line>Fixed the reader's page count.</pando-line>", 2000),
            msg("assistant", "   ", 3000),
        ],
    );
    for _ in 0..2 {
        // pi may end a run twice (a retry): logged once.
        let (code, out, err) = cli(&data, &[], &["hook"], &ev);
        assert!(code == 0 && out.is_empty(), "hook: {code} {out:?} {err:?}");
    }
    assert_eq!(msg_count(&store) - before, 2, "logged messages");
    let ms = last_messages(&store, 2);
    let (u, a) = (&ms[0], &ms[1]);
    assert!(
        u.kind == KIND_USER && u.text == "pi user in reader: fix the reader <pando-line>not mine</pando-line>" && u.line.is_empty(),
        "user: {u:?}"
    );
    assert!(
        a.kind == KIND_STEWARD
            && a.text.starts_with("pi assistant in reader: Fixed it.")
            && a.line == "Fixed the reader's page count.",
        "reply: {a:?}"
    );
    assert!(
        u.src == "pi" && u.chat == "s1" && u.who == "pi user" && a.src == "pi" && a.who == "pi",
        "meta: user {u:?} reply {a:?}"
    );
    assert_eq!((u.act.as_str(), a.act.as_str()), ("pi:s1:user:1000:498e817a", "pi:s1:assistant:2000:fde47c77"));
}

#[test]
fn a_turn_of_a_lead_goes_to_its_branch() {
    let (data, store) = flat_fixture();
    let before = msg_count(&store);
    let ev = turn_ev("pi", "s2", &temp_dir(), &[msg("user", "lead words from pi", 1)]);
    let (code, _, err) = cli(&data, &[(BRANCH_VAR, "payments")], &["hook"], &ev);
    assert_eq!(code, 0, "hook: {err}");
    let got = texts(&store.join(BRANCHES_DIR).join("payments"));
    assert!(got.contains("lead words from pi"), "branch: {got}");
    assert_eq!(msg_count(&store), before, "a lead's turn reached the store above");
    // The folder routes a turn as it routes a Claude chat.
    let tr = temp_dir().join("Payments");
    set_branch_folder(&store, "payments", &tr.to_string_lossy()).unwrap();
    cli(&data, &[], &["hook"], &turn_ev("pi", "s3", &tr.join("lib"), &[msg("user", "words in the payments folder", 1)]));
    let got = texts(&store.join(BRANCHES_DIR).join("payments"));
    assert!(got.contains("words in the payments folder"), "folder: {got}");
}

#[test]
fn a_worker_turn_writes_nothing() {
    let (data, store) = flat_fixture();
    let before = msg_count(&store);
    let ev = turn_ev("pi", "w1", &temp_dir(), &[msg("user", "worker words", 1)]);
    let (code, _, _) = cli(&data, &[(SKIP_VAR, "1")], &["hook"], &ev);
    assert_eq!(code, 0, "a worker's hook failed");
    assert_eq!(msg_count(&store), before, "a worker's turn was logged");
    assert!(!texts(&store.join(BRANCHES_DIR).join("payments")).contains("worker words"), "a worker's turn reached the branch");
}

#[test]
fn a_turn_with_no_harness_or_session_logs_nothing() {
    let (data, store) = flat_fixture();
    let before = msg_count(&store);
    for ev in [
        turn_ev("", "s1", &temp_dir(), &[msg("user", "no harness", 1)]),
        turn_ev("pi", "", &temp_dir(), &[msg("user", "no session", 1)]),
        turn_ev("pi", "s1", &temp_dir(), &[msg("tool", "a tool result", 1)]),
        turn_ev("p:i", "s1", &temp_dir(), &[msg("user", "a colon in the harness", 1)]),
    ] {
        let (code, out, _) = cli(&data, &[], &["hook"], &ev);
        assert!(code == 0 && out.is_empty(), "hook: {code} {out:?}");
    }
    assert_eq!(msg_count(&store), before, "a bad turn was logged");
}
