//! A grown chat, an import beside an open writer, and the chats a dry run
//! leaves out: the Rust twin of Go's import_grow_test.go.
//! Fake transcripts only, in a scratch home.

use std::path::Path;
use std::time::Duration;

use super::branch::set_branch_folder;
use super::chat::*;
use super::chat_tests::{temp_dir, TestClock};
use super::cli::{run, CliEnv};
use super::import::*;

fn write_lines(path: &Path, lines: &[String]) {
    std::fs::create_dir_all(path.parent().unwrap()).unwrap();
    std::fs::write(path, lines.join("\n") + "\n").unwrap();
}

fn claude_line(typ: &str, uuid: &str, ts: &str, content: &str, extra: &str) -> String {
    format!(
        r#"{{"type":"{typ}","uuid":"{uuid}","sessionId":"s1","timestamp":"{ts}","cwd":"/work/proj"{extra},"message":{{"role":"{typ}","content":{content}}}}}"#
    )
}

/// daisugi pando with home as $HOME.
fn pando(home: &Path, clk: &TestClock, argv: &[&str]) -> (i32, String, String) {
    let argv: Vec<String> = argv.iter().map(|s| s.to_string()).collect();
    let (mut out, mut err) = (Vec::new(), Vec::new());
    let mut inp = std::io::Cursor::new(Vec::new());
    let code = run(
        &argv,
        &mut CliEnv {
            stdin: &mut inp,
            out: &mut out,
            err: &mut err,
            data_home: home.join("nodata"),
            home: home.to_path_buf(),
            new_summarizer: None,
            progress: None,
            now: Some(clk.clock()),
            embed: |_| vec![0.0; 4],
            hermes_source: None,
            getenv: None,
        },
    );
    (code, String::from_utf8(out).unwrap(), String::from_utf8(err).unwrap())
}

// A session that was imported, and then grew, takes its new
// messages once on the next import, with no repeats.
#[test]
fn a_session_that_grows_after_an_import_takes_its_new_messages_once() {
    let home = temp_dir();
    let tr = home.join(".claude/projects/-work-proj/s1.jsonl");
    let first = vec![
        claude_line("user", "u1", "2026-11-03T19:50:00.000Z", r#""first ask""#, ""),
        claude_line("assistant", "a1", "2026-11-03T19:54:00.000Z", r#""first answer""#, ""),
    ];
    write_lines(&tr, &first);
    let data = temp_dir();
    let d = data.to_str().unwrap();
    let clk = TestClock::new();
    let (code, out, err) = pando(&home, &clk, &["import", "--from", "claude", "--data-dir", d]);
    assert!(code == 0 && out.contains("logged: 2 messages"), "first import: {code} {out:?} {err:?}");
    // Ten days later the same session holds three more messages.
    let mut grown = first.clone();
    grown.push(claude_line("user", "u2", "2026-11-10T09:00:00.000Z", r#""second ask""#, ""));
    grown.push(claude_line("assistant", "a2", "2026-11-10T09:00:30.000Z", r#""second answer""#, ""));
    grown.push(claude_line("user", "u3", "2026-11-13T08:00:00.000Z", r#""third ask""#, ""));
    write_lines(&tr, &grown);
    let (code, out, err) = pando(&home, &clk, &["import", "--from", "claude", "--dry-run", "--data-dir", d]);
    assert!(
        code == 0 && out.starts_with("past chats: 1 (about 3 messages)\n"),
        "dry run after growth: {code} {out:?} {err:?}"
    );
    let (code, out, err) = pando(&home, &clk, &["import", "--from", "claude", "--data-dir", d]);
    assert!(code == 0 && out.contains("logged: 3 messages"), "second import: {code} {out:?} {err:?}");
    let (code, out, err) = pando(&home, &clk, &["import", "--from", "claude", "--data-dir", d]);
    assert!(code == 0 && out.contains("nothing to import"), "third import: {code} {out:?} {err:?}");
    let c = Chat::open_read_only(&data.join("pando").join("work")).unwrap();
    assert_eq!(c.count(), 5, "the log holds {} messages, want 5", c.count());
    for act in ["imp:claude:u1", "imp:claude:a1", "imp:claude:u2", "imp:claude:a2", "imp:claude:u3"] {
        let n = (0..c.count()).filter(|&i| c.message(i).map(|m| m.act == act).unwrap_or(false)).count();
        assert_eq!(n, 1, "{act} logged {n} times");
    }
}

// An import shares the store with a writer that keeps it open
// all day (coppice in chat mode, the follow service): it logs at once, and
// the writer goes on writing after it. There is no queue to wait in.
#[test]
fn an_import_shares_the_store_with_a_writer_that_keeps_it_open() {
    let home = temp_dir();
    write_lines(
        &home.join(".claude/projects/-work-proj/s1.jsonl"),
        &[
            claude_line("user", "u1", "2026-11-10T09:00:00.000Z", r#""an old ask""#, ""),
            claude_line("assistant", "a1", "2026-11-10T09:00:30.000Z", r#""an old answer""#, ""),
        ],
    );
    let data = temp_dir();
    let d = data.to_str().unwrap();
    let dir = data.join("pando").join("work");
    let mut w = Chat::open(Config { dir: dir.clone(), ..Default::default() }).unwrap();
    let (code, out, err) = pando(&home, &TestClock::new(), &["import", "--from", "claude", "--data-dir", d]);
    assert!(
        code == 0 && out.contains("logged: 2 messages"),
        "import beside an open writer: {code} {out:?} {err:?}"
    );
    let (_, aerr) = w.append(KIND_USER, "live after the import");
    assert!(aerr.is_none(), "{aerr:?}");
    w.close();
    let c = Chat::open_read_only(&dir).unwrap();
    assert_eq!(c.count(), 3, "the store holds {} messages, want 3", c.count());
    let st = read_import_state(&dir).unwrap();
    assert!(
        st.word() == "done" && st.done == 2 && st.total == 2 && !st.running,
        "state {}, {} of {}, running {}",
        st.word(),
        st.done,
        st.total,
        st.running
    );
}

// A session the scan leaves out (its project is a branch's routed dir, or
// it is on the skip list) is counted and named by reason in the dry run,
// never dropped in silence.
#[test]
fn the_dry_run_says_which_chats_it_left_out() {
    let home = temp_dir();
    write_lines(
        &home.join(".claude/projects/-work-proj/s1.jsonl"),
        &[claude_line("user", "u1", "2026-11-10T09:00:00.000Z", r#""routed ask""#, "")],
    );
    write_lines(
        &home.join(".claude/projects/-other/s2.jsonl"),
        &[claude_line("user", "v1", "2026-11-10T09:00:00.000Z", r#""kept ask""#, "")
            .replacen(r#""s1""#, r#""s2""#, 1)
            .replacen("/work/proj", "/work/other", 1)],
    );
    let data = temp_dir();
    let dir = data.join("pando").join("work");
    std::fs::create_dir_all(&dir).unwrap();
    set_branch_folder(&dir, "payments", "/work/proj").unwrap();
    // coppice steward import is run_import: it leaves out a branch's
    // folders, which daisugi pando import logs into the store.
    let mut f = ImportFlags::new();
    f.from = "claude".into();
    f.set("--dry-run");
    let (mut out, mut err) = (Vec::new(), Vec::new());
    let code = run_import_in(&dir, &f, false, Some(&home), &mut out, &mut err);
    let (out, err) = (String::from_utf8(out).unwrap(), String::from_utf8(err).unwrap());
    assert_eq!(code, 0, "{err:?}");
    let want = "past chats: 1 (about 1 message)\n  claude: 1 chat, 1 message\nleft out: 1 chat in a branch's folder (it logs into its branch)\n";
    assert!(out.starts_with(want), "got {out:?}\nwant prefix {want:?}");
}

// An import that finds the store held for a moment (a follow cycle) waits
// for it and logs at once, in place of leaving everything queued. The
// holder lets go after 300 ms, as in Go.
#[test]
fn import_waits_for_a_brief_holder() {
    let home = temp_dir();
    write_lines(
        &home.join(".claude/projects/-work-proj/s1.jsonl"),
        &[claude_line("user", "u1", "2026-11-10T09:00:00.000Z", r#""an old ask""#, "")],
    );
    let data = temp_dir();
    let d = data.to_str().unwrap();
    let dir = data.join("pando").join("work");
    std::fs::create_dir_all(&dir).unwrap();
    let t = super::shortlock_tests::hold_lock(&dir).let_go_after(Duration::from_millis(300));
    let (code, out, err) = pando(&home, &TestClock::new(), &["import", "--from", "claude", "--data-dir", d]);
    t.join().unwrap();
    assert!(code == 0 && out.contains("logged: 1 message"), "{code} {out:?} {err:?}");
}
