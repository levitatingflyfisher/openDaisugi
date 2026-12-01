//! End-to-end Calm TUI `run` tests against an in-process Rust coppice server.

use std::io::Write;
use std::path::PathBuf;
use std::sync::mpsc;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use serde_json::{json, Map, Value};

use super::keys::table;
use super::model::stop_question;
use super::render::strip_sgr;
use super::run::{call, params, run, FloorErr, Options, SYNC_BEGIN};
use crate::server::{self, Server};

struct TestServer {
    srv: Arc<Server>,
    sock: PathBuf,
    dir: PathBuf,
}

impl Drop for TestServer {
    fn drop(&mut self) {
        self.srv.close();
        let _ = std::fs::remove_dir_all(&self.dir);
    }
}

fn scratch(tag: &str) -> PathBuf {
    let base = std::env::var("TMPDIR").unwrap_or_else(|_| "/tmp".into());
    static NEXT: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);
    let n = NEXT.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
    let d = PathBuf::from(base).join(format!("cop-tui-{tag}-{}-{n}", std::process::id()));
    std::fs::create_dir_all(&d).unwrap();
    d
}

fn new_test_server(tag: &str) -> TestServer {
    let dir = scratch(tag);
    let sock = dir.join("s.sock");
    let srv = Server::new(server::Config {
        socket_path: sock.clone(),
        data_dir: dir.join("data"),
        start_dir: dir.clone(),
        voice: server::voice::VoiceConfig {
            off: true,
            ..Default::default()
        },
        steward: Default::default(),
    });
    srv.acquire_start_lock().unwrap();
    let ln = srv.listen().unwrap();
    let s2 = srv.clone();
    std::thread::spawn(move || s2.serve(ln));
    TestServer { srv, sock, dir }
}

fn raw_call(
    sock: &std::path::Path,
    cmd: &str,
    p: Option<Map<String, Value>>,
) -> Map<String, Value> {
    call(sock, cmd, p).unwrap_or_else(|e| panic!("{cmd}: {}", e.text()))
}

fn create_shell_pane(s: &TestServer, argv: &[&str]) -> String {
    let res = raw_call(
        &s.sock,
        "pane.create",
        params(vec![
            ("cwd", json!(s.dir.display().to_string())),
            ("kind", json!("pty")),
            ("cmd_argv", json!(argv)),
            ("cols", json!(80)),
            ("rows", json!(24)),
        ]),
    );
    let id = res["pane"].as_str().unwrap().to_string();
    let deadline = Instant::now() + Duration::from_secs(5);
    while Instant::now() < deadline {
        let r = raw_call(
            &s.sock,
            "pane.read",
            params(vec![("pane", json!(id)), ("source", json!("visible"))]),
        );
        if !r["text"].as_str().unwrap_or("").trim().is_empty() {
            return id;
        }
        std::thread::sleep(Duration::from_millis(20));
    }
    panic!("pane {id} never drew anything");
}

#[derive(Clone, Default)]
struct Out(Arc<Mutex<Vec<u8>>>);

impl Write for Out {
    fn write(&mut self, b: &[u8]) -> std::io::Result<usize> {
        self.0.lock().unwrap().extend_from_slice(b);
        Ok(b.len())
    }
    fn flush(&mut self) -> std::io::Result<()> {
        Ok(())
    }
}

impl Out {
    fn text(&self) -> String {
        String::from_utf8_lossy(&self.0.lock().unwrap()).into_owned()
    }
}

fn run_floor(
    sock: &std::path::Path,
    keys: &[&str],
    cols: i64,
    rows: i64,
    data_dir: &str,
) -> (String, Result<(), FloorErr>) {
    let (tx, rx) = mpsc::channel();
    for k in keys {
        for b in k.bytes() {
            tx.send(Some(b)).unwrap();
        }
    }
    drop(tx);
    let out = Out::default();
    let res = run(
        Options {
            socket: sock.to_path_buf(),
            size: Box::new(move || (cols, rows)),
            cwd: std::env::var("TMPDIR").unwrap_or_else(|_| "/tmp".into()),
            default: "claude".into(),
            data_dir: data_dir.into(),
            leave: 0,
            views: vec![],
            web_url: String::new(),
            talk: 0,
            out: Box::new(out.clone()),
            tty: false,
        },
        &rx,
    );
    (out.text(), res)
}

fn split_frames(s: &str) -> Vec<String> {
    let mut parts: Vec<String> = s.split(SYNC_BEGIN).map(String::from).collect();
    if !parts.is_empty() && parts[0].is_empty() {
        parts.remove(0);
    }
    parts
}

#[test]
fn the_first_frame_renders_calm_bar_conversation_and_footer() {
    let s = new_test_server("first");
    let id = create_shell_pane(&s, &["sh", "-c", "echo hello; sleep 30"]);
    let (out, res) = run_floor(&s.sock, &["\x11"], 120, 24, "");
    res.unwrap();
    let frames = split_frames(&out);
    assert!(!frames.is_empty());
    let first = strip_sgr(&frames[0]);
    assert!(
        first.contains("coppice ·") && first.contains(" · all clear"),
        "{first}"
    );
    assert!(first.contains(&id), "{first}");
    for b in table() {
        assert!(
            first.contains(&format!("{} {}", b.keys, b.help)),
            "missing {} {}: {first}",
            b.keys,
            b.help
        );
    }
}

#[test]
fn typing_in_conversation_focus_goes_to_composer_and_backspace_deletes() {
    let s = new_test_server("composer");
    create_shell_pane(&s, &["sh", "-c", "echo ready; sleep 30"]);
    let (out, res) = run_floor(&s.sock, &["ab", "\x7f", "\x11"], 120, 24, "");
    res.unwrap();
    let stripped = strip_sgr(&out);
    assert!(stripped.contains("› ab"), "{stripped}");
    assert!(stripped.contains("› a "), "{stripped}");
}

#[test]
fn ctrl_k_opens_palette_and_esc_closes_it() {
    let s = new_test_server("palette");
    create_shell_pane(&s, &["sh", "-c", "echo ready; sleep 30"]);
    let (out, res) = run_floor(&s.sock, &["\x0b", "\x1b", "\x11"], 120, 24, "");
    res.unwrap();
    assert!(strip_sgr(&out).contains("Switch conversation or run command"));
}

#[test]
fn ctrl_w_asks_esc_keeps_and_enter_stops() {
    let s = new_test_server("stop");
    let id = create_shell_pane(&s, &["sh", "-c", "echo hello; sleep 30"]);
    run_floor(&s.sock, &["\x17", "\x1b", "\x11"], 80, 24, "")
        .1
        .unwrap();
    let list = raw_call(&s.sock, "pane.list", None);
    assert!(list["panes"]
        .as_array()
        .unwrap()
        .iter()
        .any(|p| p["id"] == json!(id)));

    let (out, res) = run_floor(&s.sock, &["\x17", "\r", "\x11"], 80, 24, "");
    res.unwrap();
    let stripped = strip_sgr(&out);
    assert!(
        stripped.contains(&format!("› {}", stop_question(&id))),
        "{stripped}"
    );
    assert!(stripped.contains("No active conversation."), "{stripped}");
}

#[test]
fn server_gone_and_missing_socket_return_gone() {
    let dir = scratch("none");
    let (_, res) = run_floor(&dir.join("none.sock"), &["\x11"], 80, 24, "");
    assert!(matches!(res, Err(FloorErr::Gone(_))), "{res:?}");
    let _ = std::fs::remove_dir_all(&dir);

    let s = new_test_server("gone");
    let (tx, rx) = mpsc::channel::<Option<u8>>();
    let sock = s.sock.clone();
    let done = std::thread::spawn(move || {
        let out = Out::default();
        run(
            Options {
                socket: sock,
                size: Box::new(|| (80, 24)),
                cwd: String::new(),
                default: "claude".into(),
                data_dir: String::new(),
                leave: 0,
                views: vec![],
                web_url: String::new(),
                talk: 0,
                out: Box::new(out),
                tty: false,
            },
            &rx,
        )
    });
    std::thread::sleep(Duration::from_millis(500));
    s.srv.close();
    let res = done.join().unwrap();
    drop(tx);
    assert!(matches!(res, Err(FloorErr::Gone(_))), "{res:?}");
}

#[test]
fn wide_floor_opens_on_needs_you_with_inline_approval_and_no_raw_lock() {
    let s = new_test_server("needs");
    let _a = create_shell_pane(&s, &["sh", "-c", "echo one; sleep 30"]);
    let b = create_shell_pane(&s, &["sh", "-c", "echo two; sleep 30"]);
    raw_call(
        &s.sock,
        "pane.report_state",
        params(vec![
            ("pane", json!(b)),
            (
                "event",
                json!({"v":1,"ts":1,"session_id":"s","harness":"claude-code","pane":b,"state":"blocked",
                       "source":"warden","ask":{"id":"t1","tool":"Bash","summary":"ls","deadline":4102444800u64,"tier":"undoable"},
                       "detail":"verdict=ask"}),
            ),
        ]),
    );
    let (out, res) = run_floor(&s.sock, &["\x11"], 140, 30, "");
    res.unwrap();
    let first = strip_sgr(&split_frames(&out)[0]);
    assert!(first.contains("CONVERSATIONS"), "{first}");
    assert!(first.contains("APPROVAL NEEDED"), "{first}");
    assert!(first.contains("Bash: ls"), "{first}");
    assert!(first.contains("^Y allow once"), "{first}");
    assert!(!first.contains("RAW TERMINAL"), "{first}");
}
