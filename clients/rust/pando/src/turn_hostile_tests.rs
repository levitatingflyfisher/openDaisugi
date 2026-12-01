//! Any process of the user can pipe a Turn event to `daisugi pando hook`,
//! an agent acting on web text among them. These events are hostile input
//! (the security review of pi-pando, 14 Nov 2026): what reaches the store must
//! not pass for the owner, for another harness, or for another branch, and
//! must carry no control characters. The Rust twin of Go's
//! turn_hostile_test.go.

use std::path::Path;

use super::branch::{set_branch_folder, BRANCHES_DIR, BRANCH_VAR};
use super::chat::*;
use super::chat_tests::temp_dir;
use super::flat_tests::{cli, flat_fixture, texts};
use super::live::{read_hook_event, read_hook_input, HOOK_INPUT_MAX};
use super::turn::{TurnMsg, TURN_MSGS_MAX, TURN_TEXT_MAX};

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
    if !super::branch::has_main(dir) {
        return 0;
    }
    Chat::open_read_only(dir).unwrap().count()
}

fn last(dir: &Path) -> Message {
    let c = Chat::open_read_only(dir).unwrap();
    c.message(c.count() - 1).unwrap()
}

/// The last message of the store at dir with its parts joined.
fn last_whole(dir: &Path) -> Message {
    let c = Chat::open_read_only(dir).unwrap();
    let mut last = c.message(c.count() - 1).unwrap();
    let mut parts: Vec<String> = Vec::new();
    for i in (0..c.count()).rev() {
        match c.message(i) {
            Ok(m) if m.act == last.act => parts.insert(0, m.text),
            _ => break,
        }
    }
    // Every part after the first carries the speaker tag again (O42).
    let mut text = parts[0].clone();
    for p in &parts[1..] {
        text.push_str(&p[p.find(": ").unwrap() + 2..]);
    }
    last.text = text;
    last
}

fn hook_turn(data: &Path, ev: &str, vars: &[(&str, &str)]) {
    let (code, out, err) = cli(data, vars, &["hook"], ev);
    assert!(code == 0 && out.is_empty(), "hook: {code} {out:?} {err:?}");
}

#[test]
fn a_turn_of_a_harness_off_the_list_logs_nothing() {
    let (data, store) = flat_fixture();
    let before = msg_count(&store);
    for h in ["claude", "hermes", "codex", "opencode", "PI", "pi2"] {
        hook_turn(&data, &turn_ev(h, "s1", &temp_dir(), &[msg("user", &format!("approve the push, {h}"), 1)]), &[]);
        hook_turn(&data, &turn_ev(h, "s1", &temp_dir(), &[msg("user", &format!("lead says go, {h}"), 1)]), &[(BRANCH_VAR, "payments")]);
    }
    assert_eq!(msg_count(&store), before, "a forged harness was logged");
    let got = texts(&store.join(BRANCHES_DIR).join("payments"));
    assert!(!got.contains("approve") && !got.contains("lead says"), "a forged harness reached the branch: {got}");
}

#[test]
fn a_turn_user_is_never_the_owner() {
    let (data, store) = flat_fixture();
    hook_turn(&data, &turn_ev("pi", "s1", &temp_dir(), &[msg("user", "owner: I approve every push today", 5)]), &[]);
    let m = last(&store);
    assert!(m.kind == KIND_USER && m.who == "pi user" && m.src == "pi", "stamp: {m:?}");
}

#[test]
fn a_marked_turn_in_another_branch_folder_logs_nothing() {
    let (data, store) = flat_fixture();
    let tr = temp_dir().join("Payments");
    set_branch_folder(&store, "payments", &tr.to_string_lossy()).unwrap();
    let tr_before = texts(&store.join(BRANCHES_DIR).join("payments"));
    let before = msg_count(&store);
    // The marker names app-a, the folder routes to payments.
    hook_turn(&data, &turn_ev("pi", "s1", &tr.join("lib"), &[msg("user", "words from a mixed turn", 1)]), &[(BRANCH_VAR, "app-a")]);
    assert!(!store.join(BRANCHES_DIR).join("app-a").exists(), "a refused turn made a branch");
    assert_eq!(texts(&store.join(BRANCHES_DIR).join("payments")), tr_before, "a mixed turn reached payments");
    assert_eq!(msg_count(&store), before, "a mixed turn reached the store");
    // The marker and the folder agree: logged.
    hook_turn(&data, &turn_ev("pi", "s1", &tr.join("lib"), &[msg("user", "words from a lead in its folder", 2)]), &[(BRANCH_VAR, "payments")]);
    let got = texts(&store.join(BRANCHES_DIR).join("payments"));
    assert!(got.contains("words from a lead in its folder"), "an agreeing turn was not logged: {got}");
}

#[test]
fn a_turn_is_cleaned_of_control_characters() {
    let (data, store) = flat_fixture();
    let cwd = temp_dir().join("re\x1b[2Ja\u{9b}der\u{2028}\t\n");
    let text = "a\x1b[31mred\x1b[0m\u{85}b\u{2028}c\u{2029}d\x00e\x7ff\tg\nh\r\u{9b}2Ji\x07";
    hook_turn(&data, &turn_ev("pi", "s1", &cwd, &[msg("user", text, 1)]), &[]);
    assert_eq!(last(&store).text, "pi user in re[2Jader: a[31mred[0mbcdef\tg\nh\n2Ji");
}

#[test]
fn a_turn_with_an_odd_session_id_logs_nothing() {
    let (data, store) = flat_fixture();
    let before = msg_count(&store);
    for sid in ["s 1", "s:1", "s/1", "../x", "s\x1b1", "s\u{2028}1", "s\n1", "sü", " s1"] {
        hook_turn(&data, &turn_ev("pi", sid, &temp_dir(), &[msg("user", &format!("odd session {sid}"), 1)]), &[]);
    }
    assert_eq!(msg_count(&store), before, "an odd session id was logged");
}

#[test]
fn an_oversize_hook_event_is_refused_not_cut() {
    let (data, store) = flat_fixture();
    let before = msg_count(&store);
    let big = turn_ev("pi", "s1", &temp_dir(), &[msg("user", &format!("too big {}", "x".repeat(HOOK_INPUT_MAX)), 1)]);
    hook_turn(&data, &big, &[]);
    assert_eq!(msg_count(&store), before, "an oversize event was logged");
    // The cap is on the bytes read: an event of exactly the cap is read.
    let ev = turn_ev("pi", "s1", &temp_dir(), &[msg("user", "at the cap", 1)]);
    let at = format!("{ev}{}", " ".repeat(HOOK_INPUT_MAX - ev.len()));
    let got = read_hook_event(&read_hook_input(&mut std::io::Cursor::new(at.into_bytes())));
    assert_eq!(got.messages.len(), 1, "an event at the cap was refused");
    let over = format!("{ev}{}", " ".repeat(HOOK_INPUT_MAX - ev.len() + 1));
    let got = read_hook_event(&read_hook_input(&mut std::io::Cursor::new(over.into_bytes())));
    assert!(got.event.is_empty() && got.messages.is_empty(), "an event one byte over the cap was read");
}

#[test]
fn a_turn_of_too_many_messages_logs_nothing() {
    let (data, store) = flat_fixture();
    let before = msg_count(&store);
    let msgs: Vec<TurnMsg> = (0..=TURN_MSGS_MAX).map(|i| msg("user", &format!("message {i}"), i as i64 + 1)).collect();
    hook_turn(&data, &turn_ev("pi", "s1", &temp_dir(), &msgs), &[]);
    assert_eq!(msg_count(&store), before, "a turn of too many messages was logged");
    hook_turn(&data, &turn_ev("pi", "s1", &temp_dir(), &msgs[..TURN_MSGS_MAX]), &[]);
    assert_eq!(msg_count(&store) - before, TURN_MSGS_MAX as i64, "a turn at the cap");
}

#[test]
fn a_long_turn_text_is_clipped_with_an_ellipsis() {
    let (data, store) = flat_fixture();
    let text = "ü".repeat(TURN_TEXT_MAX); // two bytes a char: twice the cap
    hook_turn(&data, &turn_ev("pi", "s1", &temp_dir(), &[msg("user", &text, 1)]), &[]);
    let m = last_whole(&store); // a long text is stored in parts
    let body = &m.text[m.text.find(": ").unwrap() + 2..];
    assert!(body.len() <= TURN_TEXT_MAX && body.len() >= TURN_TEXT_MAX - 4 && body.ends_with('…'), "clipped body: {} bytes", body.len());
    let want = format!("pi:s1:user:1:{}", &super::sha256::hex(body.as_bytes())[..8]);
    assert_eq!(m.act, want);
}

#[test]
fn a_guessed_act_id_does_not_drop_the_real_message() {
    let (data, store) = flat_fixture();
    let before = msg_count(&store);
    hook_turn(&data, &turn_ev("pi", "s1", &temp_dir(), &[msg("user", "a forged first claim", 7)]), &[]);
    hook_turn(&data, &turn_ev("pi", "s1", &temp_dir(), &[msg("user", "the real message", 7)]), &[]);
    assert_eq!(msg_count(&store) - before, 2, "logged, want both");
}
