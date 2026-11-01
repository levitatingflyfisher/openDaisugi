//! Short-lock writes: the Rust twin of Go's shortlock_test.go.
//! An open writable chat holds no lock; each write takes the store's lock,
//! catches up with other writers and lets go.

use std::collections::HashMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::atomic::Ordering;
use std::time::Duration;

use super::chat::*;
use super::chat_tests::temp_dir;
use super::fsutil;
use super::order::NodeId;

fn open_w(dir: &Path) -> Result<Chat, String> {
    fsutil::NO_SYNC.store(true, Ordering::Relaxed);
    Chat::open(Config { dir: dir.to_path_buf(), ..Default::default() })
}

fn add(c: &mut Chat, name: &str, i: usize) -> Result<(), String> {
    let (_, err) = c.append_act(KIND_USER, &format!("{name} says {i}"), None, &format!("{name}-{i}"));
    match err {
        Some(e) => Err(format!("{name} {i}: {e}")),
        None => Ok(()),
    }
}

/// The owner's test: two writers add at once, and every line lands once.
/// Two chats on one store are two open file descriptions, so flock contends
/// between them as it does between two processes.
#[test]
fn two_writers_add_at_once_and_every_line_lands_once() {
    let dir = temp_dir().join("work");
    let mut a = open_w(&dir).unwrap();
    let mut b = open_w(&dir).unwrap_or_else(|e| panic!("a second writer could not open the store: {e}"));
    const EACH: usize = 200;
    let ta = std::thread::spawn(move || {
        for i in 0..EACH {
            add(&mut a, "a", i)?;
        }
        Ok::<Chat, String>(a)
    });
    let tb = std::thread::spawn(move || {
        for i in 0..EACH {
            add(&mut b, "b", i)?;
        }
        Ok::<Chat, String>(b)
    });
    let mut a = ta.join().unwrap().unwrap();
    let _b = tb.join().unwrap().unwrap();
    every_line_once(&dir, &[("a", EACH), ("b", EACH)]);
    // a's view is as of its last write; a write brings it up to date.
    if a.count() != 2 * EACH as i64 {
        let (_, err) = a.append(KIND_NOTE, "sync");
        assert!(err.is_none(), "{err:?}");
        assert_eq!(a.count(), 2 * EACH as i64 + 1, "writer a after its write");
    }
}

/// The same between two processes: the test binary runs twice as a writer.
#[test]
fn two_processes_add_at_once_and_every_line_lands_once() {
    if std::env::var("PANDO_WRITER").is_ok() {
        return;
    }
    let dir = temp_dir().join("work");
    open_w(&dir).unwrap().close();
    const EACH: usize = 150;
    let exe = std::env::current_exe().unwrap();
    let kids: Vec<_> = ["p", "q"]
        .iter()
        .map(|name| {
            std::process::Command::new(&exe)
                .args(["shortlock_tests::pando_writer_process", "--exact", "--nocapture", "--test-threads=1"])
                .env("PANDO_WRITER", name)
                .env("PANDO_DIR", &dir)
                .env("PANDO_EACH", EACH.to_string())
                .spawn()
                .unwrap()
        })
        .collect();
    for mut k in kids {
        let st = k.wait().unwrap();
        assert!(st.success(), "a writer process failed: {st}");
    }
    every_line_once(&dir, &[("p", EACH), ("q", EACH)]);
}

/// The writer the test above starts.
#[test]
fn pando_writer_process() {
    let Ok(name) = std::env::var("PANDO_WRITER") else {
        return; // started by two_processes_add_at_once_and_every_line_lands_once
    };
    let each: usize = std::env::var("PANDO_EACH").unwrap().parse().unwrap();
    let dir = PathBuf::from(std::env::var("PANDO_DIR").unwrap());
    let mut c = open_w(&dir).unwrap();
    for i in 0..each {
        add(&mut c, &name, i).unwrap();
    }
    c.close();
}

/// A node another writer built while this one called the model is not
/// written twice: the late line is dropped.
#[test]
fn a_commit_after_another_writer_built_the_node_writes_nothing() {
    let dir = temp_dir().join("work");
    let mut a = open_w(&dir).unwrap();
    let (_, err) = a.append(KIND_USER, &"word ".repeat(300));
    assert!(err.is_none(), "{err:?}");
    let mut b = open_w(&dir).unwrap();
    let (ja, err) = a.next();
    let ja = ja.unwrap_or_else(|| panic!("a has no job: {err:?}"));
    let (jb, err) = b.next();
    let jb = jb.unwrap_or_else(|| panic!("b has no job: {err:?}"));
    assert_eq!(jb.id, ja.id, "b has another job");
    b.commit(&jb, "b's line").unwrap();
    a.commit(&ja, "a's line").unwrap();
    let r = Chat::open_read_only(&dir).unwrap();
    let n = r.node(ja.id).unwrap_or_else(|| panic!("node {:?} is not written", ja.id));
    assert_eq!(n.text, "b's line", "node {:?}", ja.id);
    assert_eq!(tree_lines_of(&dir, ja.id), 1, "node {:?} tree lines", ja.id);
}

/// How many tree lines name the node id.
fn tree_lines_of(dir: &Path, id: NodeId) -> usize {
    let mut lines = 0;
    for e in fs::read_dir(dir.join("tree")).unwrap().flatten() {
        let name = e.file_name().to_string_lossy().into_owned();
        if !name.ends_with(".jsonl") {
            continue;
        }
        for l in fs::read_to_string(e.path()).unwrap().lines() {
            let Ok(v) = serde_json::from_str::<serde_json::Value>(l) else { continue };
            if v["l"].as_i64() == Some(id.l as i64) && v["i"].as_i64() == Some(id.i) {
                lines += 1;
            }
        }
    }
    lines
}

fn every_line_once(dir: &Path, want: &[(&str, usize)]) {
    let r = Chat::open_read_only(dir).unwrap();
    let total: usize = want.iter().map(|(_, n)| n).sum();
    assert_eq!(r.count(), total as i64, "the store's messages");
    let mut seen: HashMap<String, usize> = HashMap::new();
    for i in 0..r.count() {
        let m = r.message(i).unwrap_or_else(|e| panic!("message {i}: {e}"));
        assert_eq!(m.i, i, "message {i} has id {}", m.i);
        *seen.entry(m.text).or_default() += 1;
    }
    for (name, n) in want {
        for i in 0..*n {
            let k = format!("{name} says {i}");
            assert_eq!(seen.get(&k).copied().unwrap_or(0), 1, "{k:?} landed");
        }
    }
    let mut w = open_w(dir).unwrap_or_else(|e| panic!("a writer could not open the store after: {e}"));
    w.close();
}

/// Stands for a writer stuck in the middle of a write: it holds the store's
/// lock file itself. The lock wait of this thread is cut short, so a write
/// that meets it gives up quickly. Dropping it (or `let_go`) lets it go.
pub struct HeldLock {
    f: Option<fs::File>,
}

pub fn hold_lock(dir: &Path) -> HeldLock {
    fs::create_dir_all(dir).unwrap();
    let f = lock_dir(&dir.join("lock")).unwrap();
    LOCK_WAIT_TEST.with(|w| w.set(Some(Duration::from_millis(100))));
    HeldLock { f: Some(f) }
}

impl HeldLock {
    pub fn let_go(&mut self) {
        if self.f.take().is_some() {
            LOCK_WAIT_TEST.with(|w| w.set(None));
        }
    }

    /// Lets the lock go after d, from another thread. This thread's wait is
    /// whole again at once.
    pub fn let_go_after(mut self, d: Duration) -> std::thread::JoinHandle<()> {
        let f = self.f.take();
        LOCK_WAIT_TEST.with(|w| w.set(None));
        std::thread::spawn(move || {
            std::thread::sleep(d);
            drop(f);
        })
    }
}

impl Drop for HeldLock {
    fn drop(&mut self) {
        self.let_go();
    }
}

/// A writer that keeps the store open sees other writers' lines on its next
/// write, or at once with refresh, which writes nothing.
#[test]
fn refresh_shows_another_writers_lines_and_writes_nothing() {
    let dir = temp_dir().join("work");
    let mut a = open_w(&dir).unwrap();
    let mut b = open_w(&dir).unwrap();
    let (_, err) = b.append(KIND_USER, "from b");
    assert!(err.is_none(), "{err:?}");
    assert_eq!(a.count(), 0, "a sees {} before a refresh", a.count());
    let sig = a.store_sig();
    a.refresh().unwrap();
    assert_eq!(a.count(), 1, "a sees {} after a refresh, want 1", a.count());
    assert_eq!(a.store_sig(), sig, "refresh wrote to the store");
    a.close();
    b.close();
}
