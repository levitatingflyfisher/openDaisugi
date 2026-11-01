//! Every counted message is accounted for: the Rust twin of Go's
//! import_pop_test.go. Fake transcripts only, in a scratch home.

use std::path::Path;
use std::sync::{Arc, Mutex};

use super::chat::*;
use super::chat_tests::temp_dir;
use super::ctx::Ctx;
use super::import::*;
use super::live::skip_list_path;

fn write_lines(path: &Path, lines: &[String]) {
    std::fs::create_dir_all(path.parent().unwrap()).unwrap();
    std::fs::write(path, lines.join("\n") + "\n").unwrap();
}

/// A Claude line of session sess.
fn line(sess: &str, uuid: &str, ts: &str, content: &str) -> String {
    format!(
        r#"{{"type":"user","uuid":"{uuid}","sessionId":"{sess}","timestamp":"{ts}","cwd":"/work/proj","message":{{"role":"user","content":{content}}}}}"#
    )
}

/// Imports ss into the store at dir at once.
fn import(dir: &Path, o: &ImportOpts, ss: &[ImportSession]) {
    let cfg = Config { dir: dir.to_path_buf(), ..Default::default() };
    let (_, err) = import_now(&Ctx::background(), cfg, o, ss, &[]);
    assert!(err.is_none(), "{err:?}");
}

// "done, 55 of 55" after 1,501 were queued. A session whose
// messages the store already held was popped with nothing logged, and
// the total shrank, so the status said nothing of where they were. The
// status must account for every queued message: logged now, already in the
// store, or left out (and why).
#[test]
fn a_popped_session_is_accounted_for_not_dropped_from_the_total() {
    let home = temp_dir();
    let big = home.join(".claude/projects/p/big.jsonl");
    write_lines(
        &big,
        &[
            line("bigsess", "b1", "2026-11-04T10:00:00.000Z", r#""one""#),
            line("bigsess", "b2", "2026-11-04T10:00:01.000Z", r#""two""#),
            line("bigsess", "b3", "2026-11-04T10:00:02.000Z", r#""three""#),
        ],
    );
    write_lines(
        &home.join(".claude/projects/q/small.jsonl"),
        &[line("smallsess", "s1m", "2026-11-04T09:00:00.000Z", r#""small""#)],
    );
    let dir = temp_dir().join("pando").join("work");
    std::fs::create_dir_all(&dir).unwrap();
    let o = ImportOpts { from: "claude".into(), ..Default::default() };
    let ss = scan(&Ctx::background(), &home, &o, &ImportState::default(), None);
    // After the scan, before the import logs it, another writer logs the
    // big session.
    {
        let mut c = Chat::open(Config { dir: dir.clone(), ..Default::default() }).unwrap();
        let r = read_session(&big, "claude", &o).unwrap();
        for m in &r.msgs {
            let (_, err) = c.append_imported(
                &m.text,
                std::time::UNIX_EPOCH + std::time::Duration::from_secs(m.ts as u64),
                &m.act,
            );
            assert!(err.is_none(), "{err:?}");
        }
        c.close();
    }
    import(&dir, &o, &ss);
    let st = read_import_state(&dir).unwrap();
    assert_eq!(
        (st.total, st.done, st.had, st.left),
        (4, 1, 3, 0),
        "every queued message must be accounted for"
    );
    assert_eq!(st.progress(), "4 of 4 messages: 1 logged, 3 already in the store");
}

// A session left out when it is fed (here: on the skip list by then) is
// counted as left out, never as done.
#[test]
fn a_session_left_out_at_feed_time_is_counted_as_left_out() {
    let home = temp_dir();
    write_lines(
        &home.join(".claude/projects/p/big.jsonl"),
        &[
            line("bigsess", "b1", "2026-11-04T10:00:00.000Z", r#""one""#),
            line("bigsess", "b2", "2026-11-04T10:00:01.000Z", r#""two""#),
        ],
    );
    let dir = temp_dir().join("pando").join("work");
    std::fs::create_dir_all(&dir).unwrap();
    let o = ImportOpts { from: "claude".into(), ..Default::default() };
    let ss = scan(&Ctx::background(), &home, &o, &ImportState::default(), None);
    std::fs::write(skip_list_path(&dir), "bigsess\n").unwrap();
    import(&dir, &o, &ss);
    let st = read_import_state(&dir).unwrap();
    assert_eq!((st.total, st.done, st.left), (2, 0, 2));
    assert_eq!(
        st.progress(),
        "0 of 2 messages: 2 left out (skipped or unreadable when their turn came)"
    );
}

// The scan names a transcript it could not read, never drops it in silence.
#[test]
fn the_scan_names_a_transcript_it_could_not_read() {
    use std::os::unix::fs::PermissionsExt;
    let home = temp_dir();
    let p = home.join(".claude/projects/p/locked.jsonl");
    write_lines(&p, &[line("s1", "x1", "2026-11-04T10:00:00.000Z", r#""x""#)]);
    std::fs::set_permissions(&p, std::fs::Permissions::from_mode(0)).unwrap();
    struct Restore<'a>(&'a Path);
    impl Drop for Restore<'_> {
        fn drop(&mut self) {
            let _ = std::fs::set_permissions(self.0, std::fs::Permissions::from_mode(0o600));
        }
    }
    let _restore = Restore(&p);
    if std::fs::File::open(&p).is_ok() {
        eprintln!("skipped: running as a user who reads mode-0 files");
        return;
    }
    let lo = Arc::new(Mutex::new(LeftOut::default()));
    let o = ImportOpts { from: "claude".into(), left_out: Some(lo.clone()), ..Default::default() };
    scan(&Ctx::background(), &home, &o, &ImportState::default(), None);
    let lo = *lo.lock().unwrap();
    assert!(
        lo.unread == 1 && lo.describe().contains("left out: 1 chat that could not be read"),
        "{lo:?} {:?}",
        lo.describe()
    );
}
