//! One run of the Calm TUI: the connections, the double-buffered diffing
//! frame writer, the background snapshot worker, the key decoder, and the
//! event loop that drives them.

use std::collections::{BTreeMap, BTreeSet, HashMap, VecDeque};
use std::io::{self, BufReader, Write};
use std::os::unix::net::UnixStream;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::{self, Receiver, RecvTimeoutError, Sender, TryRecvError};
use std::sync::Arc;
use std::thread;
use std::time::{Duration, Instant};

use serde_json::{json, Map, Value};

use crate::attach::{self, KeyReader};
use crate::textwidth;
use crate::tiles::{Layout, Tiles};

use super::chat::{decode_chat, ChatMsg};
use super::facts::{decode_facts, hint_min_cols, Facts, FACTS_MIN_COLS};
use super::keys::{parse_sgr, read_key_from, GetByte, ESC_WAIT};
use super::model::{s, Model, Obj, Size};
use super::prompt::{
    parse_layout, read_floor_state, tiles_message, write_floor_state, FLOOR_FILE,
    LAYOUT_NEEDS_MESSAGE, LOCKED_MESSAGE,
};
use super::render::{render, strip_sgr, viewport_count, window_count};
use super::speak::Speaker;
use super::tree::decode_tasks;
use super::voice::{Clip, VoiceTarget};
use super::voicekey::{VoiceCheck, VoiceResult};

/// What a Calm TUI run needs.
pub struct Options {
    pub socket: PathBuf,
    /// The terminal's columns and rows, read before every render.
    pub size: Box<dyn Fn() -> (i64, i64)>,
    pub cwd: String,
    pub default: String,
    pub data_dir: String,
    /// The key that leaves opt-in Raw Terminal mode. Zero means ctrl-] (0x1d).
    pub leave: u8,
    #[allow(dead_code)]
    pub views: Vec<String>,
    #[allow(dead_code)]
    pub web_url: String,
    pub talk: u8,
    /// Where frames go.
    pub out: Box<dyn Write>,
    /// True when stdin is a terminal: raw mode, alt screen, bracketed paste,
    /// mouse and SIGWINCH.
    pub tty: bool,
}

pub const ALT_SCREEN_ON: &str = "\x1b[?1049h";
pub const ALT_SCREEN_OFF: &str = "\x1b[?1049l";
pub const BRACKET_PASTE_ON: &str = "\x1b[?2004h";
pub const BRACKET_PASTE_OFF: &str = "\x1b[?2004l";
pub const SYNC_BEGIN: &str = "\x1b[?2026h";
pub const SYNC_END: &str = "\x1b[?2026l";
pub const MOUSE_ON: &str = "\x1b[?1000h\x1b[?1006h";
pub const MOUSE_OFF: &str = "\x1b[?1000l\x1b[?1006l";
pub const CURSOR_SHOW: &str = "\x1b[?25h";
pub const CURSOR_HIDE: &str = "\x1b[?25l";

pub const PASTE_WAIT: Duration = ESC_WAIT;
pub const FRAME_COALESCE: Duration = Duration::from_millis(33);
pub const POLL_EVERY: Duration = Duration::from_secs(10);
pub const RPC_TIMEOUT: Duration = Duration::from_secs(3);
pub const CALL_DEADLINE: Duration = Duration::from_secs(10);
#[allow(dead_code)]
pub const DOUBLE_CLICK: Duration = Duration::from_millis(400);
pub const KEY_PAUSE: Duration = Duration::from_millis(750);
pub const ENDED_EVERY: Duration = Duration::from_secs(10);

/// The words a server that is gone starts with.
pub const SERVER_GONE: &str = "the server went away";

/// Why a run or a call stopped.
#[derive(Clone, Debug, PartialEq)]
pub enum FloorErr {
    /// The server is gone: the floor ends with exit 3.
    Gone(String),
    Other(String),
}

impl FloorErr {
    pub fn text(&self) -> String {
        match self {
            FloorErr::Gone(s) | FloorErr::Other(s) => s.clone(),
        }
    }
}

fn gone_dial(socket: &Path) -> FloorErr {
    FloorErr::Gone(format!(
        "{SERVER_GONE}: cannot reach the server at {}. Run: coppice server start",
        socket.display()
    ))
}

fn io_text(e: &io::Error) -> String {
    if e.kind() == io::ErrorKind::UnexpectedEof {
        return "EOF".into();
    }
    if e.kind() == io::ErrorKind::WouldBlock || e.kind() == io::ErrorKind::TimedOut {
        return "i/o timeout".into();
    }
    e.to_string()
}

/// Go's encoding of one request: the keys sorted, as json.Marshal of a map sorts them.
pub fn encode(req: &Map<String, Value>) -> String {
    let sorted: BTreeMap<&String, &Value> = req.iter().collect();
    let mut m = Map::new();
    for (k, v) in sorted {
        m.insert(k.clone(), v.clone());
    }
    let mut line = crate::cli::gofmt::marshal(&Value::Object(m));
    line.push('\n');
    line
}

/// Sends one request over a fresh connection and returns its result.
pub fn call(socket: &Path, cmd: &str, params: Option<Obj>) -> Result<Obj, FloorErr> {
    call_within(socket, cmd, params, CALL_DEADLINE)
}

/// call with its own deadline.
pub fn call_within(
    socket: &Path,
    cmd: &str,
    params: Option<Obj>,
    deadline: Duration,
) -> Result<Obj, FloorErr> {
    let Ok(conn) = UnixStream::connect(socket) else {
        return Err(gone_dial(socket));
    };
    let _ = conn.set_read_timeout(Some(deadline));
    let _ = conn.set_write_timeout(Some(deadline));
    let mut req = Map::new();
    req.insert("id".into(), json!("1"));
    req.insert("cmd".into(), json!(cmd));
    for (k, v) in params.unwrap_or_default() {
        req.insert(k, v);
    }
    if let Err(e) = (&conn).write_all(encode(&req).as_bytes()) {
        return Err(FloorErr::Other(io_text(&e)));
    }
    let mut dec = crate::proto::Decoder::new(BufReader::new(&conn));
    let line = dec.next_line().map_err(|e| FloorErr::Other(io_text(&e)))?;
    let v: Value = serde_json::from_slice(&line).map_err(|e| FloorErr::Other(e.to_string()))?;
    let r = v.as_object().cloned().unwrap_or_default();
    if r.get("ok").and_then(Value::as_bool) != Some(true) {
        if let Some(Value::Object(e)) = r.get("error") {
            return Err(FloorErr::Other(s(e, "message")));
        }
        return Err(FloorErr::Other(format!(
            "{cmd} failed with no error message"
        )));
    }
    Ok(match r.get("result") {
        Some(Value::Object(m)) => m.clone(),
        _ => Map::new(),
    })
}

/// A list of objects under key of a result.
pub fn list_of(res: &Obj, key: &str) -> Vec<Obj> {
    match res.get(key) {
        Some(Value::Array(a)) => a.iter().filter_map(|v| v.as_object().cloned()).collect(),
        _ => Vec::new(),
    }
}

/// Builds request params from pairs.
pub fn params(pairs: Vec<(&str, Value)>) -> Option<Obj> {
    let mut m = Map::new();
    for (k, v) in pairs {
        m.insert(k.to_string(), v);
    }
    Some(m)
}

pub fn floor_note(res: &Obj) -> String {
    let mut parts = Vec::new();
    for k in ["unconfined", "unsandboxed"] {
        let v = s(res, k);
        if !v.is_empty() {
            parts.push(v);
        }
    }
    parts.join(" ")
}

pub fn now_seconds() -> f64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs_f64())
        .unwrap_or(0.0)
}

/// Printable cell width of a potentially SGR-styled line.
pub fn visible_width(line: &str) -> i64 {
    textwidth::width(&strip_sgr(line)) as i64
}

/// Per-row double-buffered diffing frame writer wrapped in DEC Synchronized
/// Output (\x1b[?2026h ... \x1b[?2026l), flushed in one write.
pub struct FrameWriter {
    pub last: Vec<String>,
    pub last_widths: Vec<i64>,
    pub cols: i64,
    pub last_x: i64,
    pub last_y: i64,
    pub last_hidden: bool,
    pub clear: bool,
}

impl FrameWriter {
    pub fn new() -> FrameWriter {
        FrameWriter {
            last: Vec::new(),
            last_widths: Vec::new(),
            cols: 0,
            last_x: 0,
            last_y: 0,
            last_hidden: false,
            clear: false,
        }
    }

    /// The bytes of one diffed frame, or None when nothing changed.
    pub fn frame(
        &mut self,
        lines: Vec<String>,
        cols: i64,
        x: i64,
        y: i64,
        hidden: bool,
    ) -> Option<String> {
        if !self.clear
            && self.cols == cols
            && lines == self.last
            && self.last_x == x
            && self.last_y == y
            && self.last_hidden == hidden
        {
            return None;
        }
        let full_clear = self.clear || self.cols != cols || lines.len() != self.last.len();
        let mut next_widths = Vec::with_capacity(lines.len());
        let mut b = String::with_capacity(512);

        b.push_str(SYNC_BEGIN);
        b.push_str(CURSOR_HIDE);
        if full_clear {
            b.push_str("\x1b[2J");
        }

        for (i, l) in lines.iter().enumerate() {
            let w = visible_width(l);
            next_widths.push(w);
            if !full_clear && i < self.last.len() && self.last[i] == *l {
                continue;
            }
            b.push_str(&format!("\x1b[{};1H", i + 1));
            b.push_str(l);
            if !full_clear && i < self.last_widths.len() && w < self.last_widths[i] {
                b.push_str("\x1b[K");
            }
        }

        b.push_str(&format!("\x1b[{};{}H", y + 1, x + 1));
        if !hidden {
            b.push_str(CURSOR_SHOW);
        }
        b.push_str(SYNC_END);

        self.last = lines;
        self.last_widths = next_widths;
        self.cols = cols;
        self.clear = false;
        self.last_x = x;
        self.last_y = y;
        self.last_hidden = hidden;
        Some(b)
    }
}

impl Default for FrameWriter {
    fn default() -> Self {
        Self::new()
    }
}

/// One line from the event connection, or the end of it.
pub enum LineRes {
    Line(Vec<u8>),
    Err,
}

/// Immutable snapshot produced off the main keystroke loop by the background
/// snapshot worker thread.
pub struct StateSnapshot {
    pub panes: Vec<Obj>,
    pub note: String,
    pub panes_err: Option<FloorErr>,
    pub tasks: Vec<Obj>,
    pub tasks_err: bool,
    pub ended: Vec<Obj>,
    pub has_ended: bool,
    pub facts: Option<Facts>,
    pub steward_pane: String,
    pub has_facts: bool,
    pub chat: Vec<ChatMsg>,
    pub chat_err: String,
    pub has_chat: bool,
    pub now: f64,
}

/// What comes back from work done on the side.
pub enum Async {
    Snapshot(Box<StateSnapshot>),
    #[allow(dead_code)]
    Promoted(String),
    VoiceDone(VoiceResult),
    VoiceChecked(VoiceCheck),
    /// A line the watch on a starting voice found, and whether it is over.
    VoiceLine(String, bool),
}

/// Text for one pane.
pub struct Typed {
    pub pane: String,
    pub b: Vec<u8>,
}

/// The state of one run.
pub struct Floor<'k> {
    pub o: Options,
    pub m: Model,
    pub fw: FrameWriter,
    pub keys: &'k Receiver<Option<u8>>,
    pub lines: Receiver<LineRes>,
    pub conn: UnixStream,
    pub detaching: BTreeSet<String>,
    pub sizes: HashMap<String, Size>,
    pub sizing: BTreeSet<String>,
    pub kr: Option<KeyReader>,
    pub hold_at: Option<Instant>,
    pub text_q: Vec<Typed>,
    pub text_busy: bool,
    pub async_tx: Sender<Async>,
    pub async_rx: Receiver<Async>,
    pub refresh_tx: Option<Sender<()>>,
    pub ended_due: bool,
    pub ended_read: Option<Instant>,
    pub replay: VecDeque<u8>,
    pub pause_until: Option<Instant>,
    pub pause_at: Option<Instant>,
    /// Coalesced PTY rendering flag (flushed at 33ms / 30fps).
    pub dirty: bool,
    pub sp: Speaker,
    pub rec: Option<Clip>,
    pub rec_for: String,
    pub rec_to: Option<VoiceTarget>,
    pub checking: bool,
    pub watching: bool,
    pub keys_to_talk: Option<Instant>,
    pub await_device: bool,
    pub hearing: i64,
    pub utf8_pending: Vec<u8>,
    /// The act id of the sentence last sent to the steward (act.rs).
    pub act: (String, String),
}

/// Reads key bytes: the replayed ones first, then the keys.
impl GetByte for Floor<'_> {
    fn get(&mut self, wait: Duration) -> Option<Option<u8>> {
        if let Some(b) = self.replay.pop_front() {
            return Some(Some(b));
        }
        match self.keys.recv_timeout(wait) {
            Ok(Some(b)) => Some(Some(b)),
            Ok(None) | Err(RecvTimeoutError::Disconnected) => Some(None),
            Err(RecvTimeoutError::Timeout) => None,
        }
    }
}

/// Set by the SIGWINCH handler while a floor runs on a terminal.
static RESIZED: AtomicBool = AtomicBool::new(false);

extern "C" fn on_winch(_: libc::c_int) {
    RESIZED.store(true, Ordering::SeqCst);
}

/// Runs the Calm TUI until the operator detaches, the keys close, or the server
/// goes away.
pub fn run(o: Options, keys: &Receiver<Option<u8>>) -> Result<(), FloorErr> {
    let mut o = o;
    if o.default.is_empty() {
        o.default = "claude".into();
    }
    if o.leave == 0 {
        o.leave = 0x1d; // ctrl-]
    }
    let _raw = if o.tty {
        let r = attach::Raw::on();
        let _ = o
            .out
            .write_all(format!("{ALT_SCREEN_ON}{BRACKET_PASTE_ON}{MOUSE_ON}").as_bytes());
        let _ = o.out.flush();
        // SAFETY: installs a handler that only stores to an atomic.
        unsafe {
            libc::signal(libc::SIGWINCH, on_winch as *const () as libc::sighandler_t);
        }
        Some(r)
    } else {
        None
    };
    let res = run_inner(o, keys);
    if _raw.is_some() {
        // SAFETY: restores the default action.
        unsafe {
            libc::signal(libc::SIGWINCH, libc::SIG_DFL);
        }
    }
    res
}

fn run_inner(mut o: Options, keys: &Receiver<Option<u8>>) -> Result<(), FloorErr> {
    let tty = o.tty;
    let restore = |out: &mut Box<dyn Write>| {
        if tty {
            let _ = out.write_all(
                format!("{BRACKET_PASTE_OFF}{MOUSE_OFF}{ALT_SCREEN_OFF}{CURSOR_SHOW}").as_bytes(),
            );
            let _ = out.flush();
        }
    };
    let conn = match UnixStream::connect(&o.socket) {
        Ok(c) => c,
        Err(_) => {
            restore(&mut o.out);
            return Err(gone_dial(&o.socket));
        }
    };
    let _ = conn.set_read_timeout(Some(CALL_DEADLINE));
    let _ = conn.set_write_timeout(Some(CALL_DEADLINE));
    let gone = |e: &str| FloorErr::Gone(format!("{SERVER_GONE}: {e}"));
    let sub = encode(
        json!({"id": "sub", "cmd": "events.subscribe", "kinds": ["state"], "panes": "*"})
            .as_object()
            .expect("an object"),
    );
    if let Err(e) = (&conn).write_all(sub.as_bytes()) {
        restore(&mut o.out);
        return Err(gone(&io_text(&e)));
    }
    let reader = match conn.try_clone() {
        Ok(r) => r,
        Err(e) => {
            restore(&mut o.out);
            return Err(FloorErr::Other(e.to_string()));
        }
    };
    let mut dec = crate::proto::Decoder::new(BufReader::new(reader));
    loop {
        let line = match dec.next_line() {
            Ok(l) => l,
            Err(e) => {
                restore(&mut o.out);
                return Err(gone(&io_text(&e)));
            }
        };
        let Ok(v) = serde_json::from_slice::<Value>(&line) else {
            continue;
        };
        let Some(r) = v.as_object() else { continue };
        if r.get("id").and_then(Value::as_str) != Some("sub") {
            continue;
        }
        if r.get("ok").and_then(Value::as_bool) != Some(true) {
            let mut msg = "no error message".to_string();
            if let Some(Value::Object(e)) = r.get("error") {
                msg = s(e, "message");
            }
            restore(&mut o.out);
            return Err(FloorErr::Other(format!("events.subscribe: {msg}")));
        }
        break;
    }
    let more = encode(
        json!({"id": "sub-more", "cmd": "events.subscribe", "kinds": ["note", "child"], "panes": "*"})
            .as_object()
            .expect("an object"),
    );
    if let Err(e) = (&conn).write_all(more.as_bytes()) {
        restore(&mut o.out);
        return Err(gone(&io_text(&e)));
    }
    let _ = conn.set_read_timeout(None);
    let _ = conn.set_write_timeout(None);

    let (ltx, lrx) = mpsc::channel();
    thread::spawn(move || loop {
        match dec.next_line() {
            Ok(l) => {
                if ltx.send(LineRes::Line(l)).is_err() {
                    return;
                }
            }
            Err(_) => {
                let _ = ltx.send(LineRes::Err);
                return;
            }
        }
    });

    let (cols, _) = (o.size)();
    let (layout, locked) = read_floor_state(&o.data_dir);
    let mut ts = Tiles::new(layout, window_count(cols).max(1));
    ts.locked = locked;
    let (atx, arx) = mpsc::channel();
    let m = Model {
        default: o.default.clone(),
        tiles: Some(ts),
        leave: o.leave,
        talk: o.talk,
        header_y: -1,
        ended_y: -1,
        body_cur: -1,
        ..Default::default()
    };
    let mut f = Floor {
        o,
        m,
        fw: FrameWriter::new(),
        keys,
        lines: lrx,
        conn,
        detaching: BTreeSet::new(),
        sizes: HashMap::new(),
        sizing: BTreeSet::new(),
        kr: None,
        hold_at: None,
        text_q: Vec::new(),
        text_busy: false,
        async_tx: atx,
        async_rx: arx,
        refresh_tx: None,
        ended_due: false,
        ended_read: None,
        replay: VecDeque::new(),
        pause_until: None,
        pause_at: None,
        dirty: false,
        sp: Speaker::default(),
        rec: None,
        rec_for: String::new(),
        rec_to: None,
        checking: false,
        watching: false,
        keys_to_talk: None,
        await_device: false,
        hearing: 0,
        utf8_pending: Vec::new(),
        act: Default::default(),
    };
    let stop_snap = Arc::new(AtomicBool::new(false));
    let res = f.drive(stop_snap.clone());
    stop_snap.store(true, Ordering::SeqCst);
    f.refresh_tx = None;
    f.stop_voice();
    f.detach_all();
    restore(&mut f.o.out);
    let _ = f.conn.shutdown(std::net::Shutdown::Both);
    res
}

fn fetch_snapshot(socket: &Path) -> StateSnapshot {
    let mut snap = StateSnapshot {
        panes: Vec::new(),
        note: String::new(),
        panes_err: None,
        tasks: Vec::new(),
        tasks_err: false,
        ended: Vec::new(),
        has_ended: false,
        facts: None,
        steward_pane: String::new(),
        has_facts: false,
        chat: Vec::new(),
        chat_err: String::new(),
        has_chat: false,
        now: now_seconds(),
    };

    match call_within(socket, "pane.list", None, RPC_TIMEOUT) {
        Ok(res) => {
            snap.note = floor_note(&res);
            snap.panes = list_of(&res, "panes");
        }
        Err(e) => {
            snap.panes_err = Some(e);
            return snap;
        }
    }

    match call_within(socket, "task.list", None, RPC_TIMEOUT) {
        Ok(res) => {
            snap.tasks = list_of(&res, "tasks");
        }
        Err(_) => {
            snap.tasks_err = true;
        }
    }

    if let Ok(res) = call_within(
        socket,
        "pane.list",
        params(vec![("ended", json!(true))]),
        RPC_TIMEOUT,
    ) {
        snap.ended = list_of(&res, "panes");
        snap.has_ended = true;
    }

    if let Ok(res) = call_within(socket, "floor.facts", None, RPC_TIMEOUT) {
        snap.facts = decode_facts(&res);
        if let Some(sm) = res.get("steward").and_then(Value::as_object) {
            snap.steward_pane = s(sm, "pane");
        }
        snap.has_facts = true;
    }

    if !snap.steward_pane.is_empty() {
        match call_within(socket, "floor.chat", None, RPC_TIMEOUT) {
            Ok(res) => {
                snap.chat = decode_chat(&res);
                snap.has_chat = true;
            }
            Err(e) => {
                snap.chat_err = e.text();
                snap.has_chat = true;
            }
        }
    }

    snap
}

impl Floor<'_> {
    pub fn size(&self) -> (i64, i64) {
        (self.o.size)()
    }

    pub fn cols(&self) -> i64 {
        self.size().0
    }

    /// Writes to the terminal.
    pub fn write_out(&mut self, s: &str) {
        let _ = self.o.out.write_all(s.as_bytes());
        let _ = self.o.out.flush();
    }

    fn start_snapshot_worker(&mut self, stop: Arc<AtomicBool>) {
        let (rtx, rrx) = mpsc::channel::<()>();
        self.refresh_tx = Some(rtx);
        let socket = self.o.socket.clone();
        let atx = self.async_tx.clone();
        thread::spawn(move || loop {
            match rrx.recv_timeout(POLL_EVERY) {
                Ok(()) | Err(RecvTimeoutError::Timeout) => {}
                Err(RecvTimeoutError::Disconnected) => return,
            }
            if stop.load(Ordering::SeqCst) {
                return;
            }
            let snap = fetch_snapshot(&socket);
            if stop.load(Ordering::SeqCst) {
                return;
            }
            if atx.send(Async::Snapshot(Box::new(snap))).is_err() {
                return;
            }
        });
    }

    fn apply_snapshot(&mut self, snap: StateSnapshot) -> Result<(), FloorErr> {
        if let Some(err) = snap.panes_err {
            return self.fail(err);
        }
        self.m.unconfined = snap.note;
        let was: BTreeSet<String> = self
            .m
            .rows
            .iter()
            .filter(|r| r.parent.is_empty())
            .map(|r| r.id.clone())
            .collect();
        let keep = self.m.selected_key();
        if !snap.tasks_err {
            self.m.tasks = decode_tasks(&snap.tasks);
        }
        self.m.apply(&snap.panes, snap.now);
        if snap.has_ended {
            self.m.apply_ended(&snap.ended, snap.now);
            let ended = self.m.ended.clone();
            for r in &ended {
                if was.contains(&r.id) && !self.m.has(&r.id) {
                    self.m.note_ended(r);
                }
            }
        }
        if was.contains(&keep) && !self.m.has(&keep) {
            self.m.cursor_to_ended(&keep);
        }
        if snap.has_facts {
            self.m.facts = snap.facts;
            if !snap.steward_pane.is_empty() && snap.steward_pane != self.m.steward_id {
                self.set_steward(&snap.steward_pane);
            }
        }
        if snap.has_chat {
            if !snap.chat_err.is_empty() {
                self.m.chat_err = snap.chat_err;
            } else {
                self.m.chat_err.clear();
                self.m.chat = snap.chat;
            }
        }
        self.ensure_active();
        Ok(())
    }

    fn drive(&mut self, stop_snap: Arc<AtomicBool>) -> Result<(), FloorErr> {
        self.seed_notes();
        self.read_facts();
        self.read_chat();
        self.refresh()?;
        self.say_restart();
        self.select_initial();
        self.render()?;

        self.start_snapshot_worker(stop_snap);
        let mut next_frame = Instant::now() + FRAME_COALESCE;

        loop {
            if let Some(b) = self.replay.pop_front() {
                if self.key(b)? {
                    return Ok(());
                }
                continue;
            }
            let mut did = false;
            loop {
                match self.lines.try_recv() {
                    Ok(LineRes::Line(l)) => {
                        did = true;
                        self.on_line(&l)?;
                    }
                    Ok(LineRes::Err) | Err(TryRecvError::Disconnected) => {
                        return Err(FloorErr::Gone(format!(
                            "{SERVER_GONE}: the event connection closed"
                        )));
                    }
                    Err(TryRecvError::Empty) => break,
                }
            }
            while let Ok(a) = self.async_rx.try_recv() {
                did = true;
                match a {
                    Async::Snapshot(snap) => {
                        self.m.expire_ended(Instant::now());
                        self.apply_snapshot(*snap)?;
                        if self.m.journal.is_some() {
                            self.read_journal();
                        }
                        self.dirty = false;
                        self.render()?;
                    }
                    Async::Promoted(msg) => {
                        self.m.message = msg;
                        self.render()?;
                    }
                    Async::VoiceChecked(c) => {
                        self.voice_check_done(c);
                        self.render()?;
                    }
                    Async::VoiceLine(line, done) => {
                        self.voice_progressed(line, done);
                        self.render()?;
                    }
                    Async::VoiceDone(r) => {
                        self.voice_heard(r)?;
                        self.render()?;
                    }
                }
            }
            if RESIZED.swap(false, Ordering::SeqCst) {
                did = true;
                self.fw.clear = true;
                self.dirty = false;
                self.render()?;
            }
            let now = Instant::now();
            if matches!(self.pause_at, Some(t) if now >= t) {
                self.pause_at = None;
                self.m.paused.clear();
                self.render()?;
            }
            if matches!(self.hold_at, Some(t) if now >= t) {
                self.flush_hold()?;
                self.render()?;
            }
            if now >= next_frame {
                next_frame = now + FRAME_COALESCE;
                if self.dirty {
                    self.dirty = false;
                    self.render()?;
                }
            }
            if did {
                continue;
            }
            let mut wait = Duration::from_millis(20);
            if self.dirty {
                wait = wait.min(next_frame.saturating_duration_since(Instant::now()));
            }
            for t in [self.pause_at, self.hold_at].into_iter().flatten() {
                wait = wait.min(t.saturating_duration_since(Instant::now()));
            }
            match self.keys.recv_timeout(wait) {
                Ok(Some(b)) => {
                    if self.key(b)? {
                        return Ok(());
                    }
                }
                Ok(None) | Err(RecvTimeoutError::Disconnected) => return Ok(()),
                Err(RecvTimeoutError::Timeout) => {}
            }
        }
    }

    fn on_line(&mut self, line: &[u8]) -> Result<(), FloorErr> {
        let Ok(Value::Object(ev)) = serde_json::from_slice::<Value>(line) else {
            return Ok(());
        };
        let mut changed = self.detach_reply(&ev);
        let input = self.input_reply(&ev)?;
        changed = changed || input;
        match ev.get("event").and_then(Value::as_str) {
            Some("state") => {
                self.m.event(&ev);
                changed = true;
                if ended(&ev) {
                    if let Some(tx) = &self.refresh_tx {
                        let _ = tx.send(());
                    }
                }
            }
            Some("note") => {
                self.m.add_note(&s(&ev, "text"));
                changed = true;
            }
            Some("child") => {
                self.m.child(&ev);
                changed = true;
            }
            Some("frame") => {
                if self.apply_frame(&ev) {
                    self.dirty = true;
                }
            }
            _ => {}
        }
        if changed {
            self.dirty = false;
            self.render()?;
        }
        Ok(())
    }

    pub fn pause_keys(&mut self, text: &str) {
        self.exit_raw_terminal();
        loop {
            let (b, more, open) = self.next_key();
            if !more || !open {
                break;
            }
            let (_, closed) = read_key_from(self, b);
            if closed {
                break;
            }
        }
        let now = Instant::now();
        self.pause_until = Some(now + KEY_PAUSE);
        self.pause_at = Some(now + KEY_PAUSE);
        self.m.paused = text.to_string();
    }

    pub fn paused(&self) -> bool {
        matches!(self.pause_until, Some(t) if Instant::now() < t)
    }

    fn keep_typing(&mut self, n: i64) {
        if !self.m.raw_pty || self.m.typing.is_empty() {
            return;
        }
        let id = self.m.typing.clone();
        if !self.m.has(&id) {
            let name = self.m.name_of(&id);
            self.pause_keys(&format!("{name} ended. Returned to coppice."));
            self.m.cursor_to_ended(&id);
            return;
        }
        if let Some(ts) = &mut self.m.tiles {
            if n > 0 {
                let in_shown = ts.slot_of(&id).is_some_and(|slot| (slot as i64) < n);
                if !in_shown {
                    ts.fill(&id);
                }
            }
        }
    }

    /// Writes one request on the event connection.
    pub fn send(&mut self, req: Value) -> Result<(), FloorErr> {
        let _ = self.conn.set_write_timeout(Some(CALL_DEADLINE));
        let line = encode(req.as_object().expect("a request is an object"));
        let res = (&self.conn).write_all(line.as_bytes());
        let _ = self.conn.set_write_timeout(None);
        res.map_err(|e| FloorErr::Gone(format!("{SERVER_GONE}: {}", io_text(&e))))
    }

    /// Attaches every shown pane the floor does not watch yet, resizes the
    /// ones whose tile changed size, and detaches the ones no longer shown.
    fn sync_tiles(&mut self) -> Result<(), FloorErr> {
        if self.m.tiles.is_none() {
            return Ok(());
        }
        let cols = self.cols();
        let n = viewport_count(&self.m, cols);
        let mut shown: BTreeSet<String> = BTreeSet::new();
        if let Some(ts) = &self.m.tiles {
            for id in ts.shown(n) {
                if !id.is_empty() {
                    shown.insert(id);
                }
            }
        }
        if shown.is_empty() {
            let active = self.m.active_conversation();
            if !active.is_empty() {
                shown.insert(active);
            }
        }
        if self.m.raw_pty && !self.m.typing.is_empty() && !shown.contains(&self.m.typing) {
            let name = self.m.name_of(&self.m.typing.clone());
            self.pause_keys(&format!("{name} left the screen. Returned to coppice."));
        }
        for id in &shown {
            let size = self.m.tile_sizes.get(id).copied();
            if self.m.screens.contains_key(id) {
                if let Some(size) = size {
                    if self.sizes.get(id) != Some(&size) && !self.sizing.contains(id) {
                        self.send(json!({
                            "id": format!("vr-{id}"), "cmd": "pane.resize", "pane": id,
                            "cols": size.cols, "rows": size.rows,
                        }))?;
                        self.sizes.insert(id.clone(), size);
                        self.sizing.insert(id.clone());
                    }
                }
                continue;
            }
            if self.detaching.contains(id) {
                continue;
            }
            let mut req = json!({"id": format!("va-{id}"), "cmd": "pane.attach", "pane": id});
            if let Some(size) = size {
                req["cols"] = json!(size.cols);
                req["rows"] = json!(size.rows);
            }
            self.send(req)?;
            self.m.screens.insert(id.clone(), attach::Screen::new(0, 0));
            if let Some(size) = size {
                self.sizes.insert(id.clone(), size);
                self.sizing.insert(id.clone());
            }
        }
        let mut watched: Vec<String> = self.m.screens.keys().cloned().collect();
        watched.sort();
        for id in watched {
            if shown.contains(&id) {
                continue;
            }
            self.detach_tile(&id)?;
        }
        Ok(())
    }

    fn detach_tile(&mut self, id: &str) -> Result<(), FloorErr> {
        self.m.screens.remove(id);
        self.sizes.remove(id);
        self.sizing.remove(id);
        self.detaching.insert(id.to_string());
        self.send(json!({"id": format!("vd-{id}"), "cmd": "pane.detach", "pane": id}))
    }

    fn detach_reply(&mut self, ev: &Obj) -> bool {
        let id = s(ev, "id");
        match id.strip_prefix("vd-") {
            Some(p) => {
                self.detaching.remove(p);
                true
            }
            None => false,
        }
    }

    fn input_reply(&mut self, ev: &Obj) -> Result<bool, FloorErr> {
        let id = s(ev, "id");
        if let Some(pane) = id.strip_prefix("va-") {
            if self.m.screens.contains_key(pane) {
                self.sizing.remove(pane);
            }
            return Ok(true);
        }
        let is_text = id.starts_with("vt-");
        if !is_text && !id.starts_with("vr-") {
            return Ok(false);
        }
        let msg = reply_error(ev);
        if !msg.is_empty() {
            self.m.message = msg;
        }
        if !is_text {
            let pane = &id[3..];
            if self.m.screens.contains_key(pane) {
                self.sizing.remove(pane);
            }
            return Ok(true);
        }
        self.text_busy = false;
        self.pump_text()?;
        Ok(true)
    }

    pub fn set_typing(&mut self, id: &str) {
        self.hold_at = None;
        if let Some(kr) = &mut self.kr {
            self.replay.extend(kr.held());
        }
        self.kr = None;
        self.utf8_pending.clear();
        self.m.typing = id.to_string();
        if id.is_empty() || !self.m.raw_pty {
            return;
        }
        let leave = if self.o.leave == 0 { 0x1d } else { self.o.leave };
        let mut kr = KeyReader::new(leave);
        kr.report_mouse = true;
        kr.drop_reports = true;
        self.kr = Some(kr);
    }

    fn arm_hold(&mut self) {
        self.hold_at = match &self.kr {
            Some(kr) if kr.pending() => kr.hold().map(|d| Instant::now() + d),
            _ => None,
        };
    }

    fn type_keys(&mut self, b: u8) -> Result<bool, FloorErr> {
        if self.kr.is_none() {
            let typing = self.m.typing.clone();
            self.set_typing(&typing);
            if self.kr.is_none() {
                return Ok(false);
            }
        }
        let mut b = b;
        let mut closed = false;
        loop {
            if self.talk_wants(b) {
                self.replay.push_front(b);
                break;
            }
            let Some(kr) = &mut self.kr else { break };
            let (act, out) = kr.feed(b);
            self.typed_action(act, &out)?;
            if act != attach::Action::None || !self.m.raw_pty || self.m.typing.is_empty() {
                break;
            }
            let (next, more, open) = self.next_key();
            if !open {
                closed = true;
                break;
            }
            if !more {
                break;
            }
            b = next;
        }
        self.arm_hold();
        self.pump_text()?;
        Ok(closed)
    }

    /// A key byte that is already waiting, without blocking: (byte, more, open).
    pub fn next_key(&mut self) -> (u8, bool, bool) {
        if let Some(b) = self.replay.pop_front() {
            return (b, true, true);
        }
        match self.keys.try_recv() {
            Ok(Some(b)) => (b, true, true),
            Ok(None) | Err(TryRecvError::Disconnected) => (0, false, false),
            Err(TryRecvError::Empty) => (0, false, true),
        }
    }

    /// Whether another byte follows within PASTE_WAIT. A peek, not a take.
    pub fn more_waiting(&mut self) -> bool {
        match self.get(PASTE_WAIT) {
            Some(Some(b)) => {
                self.replay.push_front(b);
                true
            }
            _ => false,
        }
    }

    fn flush_hold(&mut self) -> Result<(), FloorErr> {
        self.hold_at = None;
        let Some(kr) = &mut self.kr else {
            return Ok(());
        };
        let (act, out) = kr.flush();
        self.typed_action(act, &out)?;
        self.pump_text()
    }

    fn typed_action(&mut self, act: attach::Action, out: &[u8]) -> Result<(), FloorErr> {
        match act {
            attach::Action::Detach => self.exit_raw_terminal(),
            attach::Action::Mouse => {
                if let Some(c) = parse_sgr(out) {
                    return self.click(c);
                }
            }
            attach::Action::None => {
                if self.m.raw_pty && !self.m.typing.is_empty() && !out.is_empty() {
                    let pane = self.m.typing.clone();
                    self.queue_text(&pane, out);
                }
            }
        }
        Ok(())
    }

    pub fn queue_text(&mut self, pane: &str, b: &[u8]) {
        if let Some(last) = self.text_q.last_mut() {
            if last.pane == pane {
                last.b.extend_from_slice(b);
                return;
            }
        }
        self.text_q.push(Typed {
            pane: pane.to_string(),
            b: b.to_vec(),
        });
    }

    pub fn pump_text(&mut self) -> Result<(), FloorErr> {
        while !self.text_busy && !self.text_q.is_empty() {
            let head_pane = self.text_q[0].pane.clone();
            let (text, rest) = whole_runes(&self.text_q[0].b);
            let kept = !rest.is_empty() && self.text_q.len() == 1;
            if kept {
                self.text_q[0].b = rest;
            } else {
                self.text_q.remove(0);
            }
            if text.is_empty() {
                if kept {
                    return Ok(());
                }
                continue;
            }
            self.send(json!({
                "id": format!("vt-{head_pane}"), "cmd": "pane.send_text", "pane": head_pane,
                "text": text, "enter": false,
            }))?;
            self.text_busy = true;
        }
        Ok(())
    }

    pub fn detach_all(&mut self) {
        let mut ids: Vec<String> = self.m.screens.keys().cloned().collect();
        ids.sort();
        for id in ids {
            let _ = self.detach_tile(&id);
        }
    }

    fn apply_frame(&mut self, ev: &Obj) -> bool {
        let pane = s(ev, "pane");
        let Some(sc) = self.m.screens.get_mut(&pane) else {
            return false;
        };
        let Some(fr) = attach::parse_frame(ev) else {
            return false;
        };
        sc.apply(&fr);
        true
    }

    /// Picks the first conversation needing approval (or first active
    /// conversation) into Conversation Focus without locking into Raw Terminal.
    pub fn select_initial(&mut self) {
        let mut target = String::new();
        for r in self.m.tree_rows() {
            if r.needs_you() {
                target = r.id;
                break;
            }
        }
        if target.is_empty() {
            for r in self.m.tree_rows() {
                if r.parent.is_empty() {
                    target = r.id;
                    break;
                }
            }
        }
        if !target.is_empty() {
            self.m.select_conversation(&target);
        }
    }

    pub fn ensure_active(&mut self) {
        let active = self.m.active_id.clone();
        if !active.is_empty() && self.m.has(&active) {
            if let Some(ts) = &mut self.m.tiles {
                if ts.slot_of(&active).is_none() {
                    ts.fill(&active);
                }
            }
            return;
        }
        self.select_initial();
    }

    pub fn grow_slots(&mut self, n: i64) {
        let Some(ts) = &mut self.m.tiles else { return };
        if ts.layout == Layout::One {
            return;
        }
        while (ts.slots.len() as i64) < n {
            ts.slots.push(String::new());
        }
    }

    /// Handles one keystroke byte and flushes the diff immediately.
    pub(super) fn key(&mut self, b: u8) -> Result<bool, FloorErr> {
        if self.sp.recording || self.fenced() {
            return self.speak_key(b);
        }
        if !self.paused() && b == self.m.talk_key() {
            return self.speak_key(b);
        }
        if self.hearing == 0 && !self.checking {
            self.m.voice.clear();
        }
        if self.paused() {
            let (_, closed) = read_key_from(self, b);
            return Ok(closed);
        }
        self.m.key_pressed();
        if self.m.restarted > 0 {
            let resume = b == b'R' && !self.m.raw_pty && !self.m.modal();
            self.m.restarted = 0;
            self.m.message.clear();
            if resume {
                self.resume_all_ended()?;
                self.dirty = false;
                self.render()?;
                return Ok(false);
            }
        }
        if self.m.raw_pty && !self.m.typing.is_empty() {
            let closed = self.type_keys(b)?;
            self.dirty = false;
            self.render()?;
            return Ok(closed);
        }
        let (ks, closed) = read_key_from(self, b);
        for k in ks {
            if self.handle(k)? {
                return Ok(true);
            }
            self.dirty = false;
            self.render()?;
        }
        Ok(closed)
    }

    pub fn fail(&mut self, err: FloorErr) -> Result<(), FloorErr> {
        match err {
            FloorErr::Gone(_) => Err(err),
            FloorErr::Other(msg) => {
                self.m.message = msg;
                Ok(())
            }
        }
    }

    pub fn refresh(&mut self) -> Result<(), FloorErr> {
        let list = match call(&self.o.socket, "pane.list", None) {
            Ok(r) => {
                self.m.unconfined = floor_note(&r);
                list_of(&r, "panes")
            }
            Err(e) => return self.fail(e),
        };
        let was: BTreeSet<String> = self
            .m
            .rows
            .iter()
            .filter(|r| r.parent.is_empty())
            .map(|r| r.id.clone())
            .collect();
        let tasks = match call(&self.o.socket, "task.list", None) {
            Ok(r) => list_of(&r, "tasks"),
            Err(e) => {
                self.m.tasks.clear();
                self.m.apply(&list, now_seconds());
                self.ensure_active();
                return self.fail(e);
            }
        };
        let keep = self.m.selected_key();
        self.m.tasks = decode_tasks(&tasks);
        self.m.apply(&list, now_seconds());
        if self.ended_wanted(&was, Instant::now()) {
            self.refresh_ended(&was)?;
        }
        if was.contains(&keep) && !self.m.has(&keep) {
            self.m.cursor_to_ended(&keep);
        }
        self.ensure_active();
        Ok(())
    }

    fn ended_wanted(&mut self, was: &BTreeSet<String>, now: Instant) -> bool {
        let old = match self.ended_read {
            Some(t) => now.saturating_duration_since(t) >= ENDED_EVERY,
            None => true,
        };
        let mut want = self.ended_due || self.m.recent_open || old;
        for id in was {
            if !self.m.has(id) {
                want = true;
            }
        }
        if want {
            self.ended_due = false;
            self.ended_read = Some(now);
        }
        want
    }

    fn refresh_ended(&mut self, was: &BTreeSet<String>) -> Result<(), FloorErr> {
        let res = match call(
            &self.o.socket,
            "pane.list",
            params(vec![("ended", json!(true))]),
        ) {
            Ok(r) => r,
            Err(FloorErr::Other(m)) if m.starts_with("no command ") => return Ok(()),
            Err(e) => return self.fail(e),
        };
        let list = list_of(&res, "panes");
        self.m.apply_ended(&list, now_seconds());
        let ended = self.m.ended.clone();
        for r in &ended {
            if was.contains(&r.id) && !self.m.has(&r.id) {
                self.m.note_ended(r);
            }
        }
        Ok(())
    }

    pub fn render(&mut self) -> Result<(), FloorErr> {
        let (cols, rows) = self.size();
        let n = viewport_count(&self.m, cols);
        self.grow_slots(n);
        self.keep_typing(n);
        let lines = render(&mut self.m, cols, rows);
        let (x, y, hidden) = (self.m.cursor_x, self.m.cursor_y, self.m.cursor_hidden);
        if let Some(b) = self.fw.frame(lines, cols, x, y, hidden) {
            if let Err(e) = self.o.out.write_all(b.as_bytes()) {
                return Err(FloorErr::Other(e.to_string()));
            }
            let _ = self.o.out.flush();
        }
        self.sync_tiles()
    }

    pub fn read_facts(&mut self) {
        if self.cols() < FACTS_MIN_COLS.min(hint_min_cols()) {
            return;
        }
        if let Ok(res) = call(&self.o.socket, "floor.facts", None) {
            if let Some(fa) = decode_facts(&res) {
                self.m.facts = Some(fa);
            }
            let id = super::model::obj(&res, "steward")
                .map(|f| s(f, "pane"))
                .unwrap_or_default();
            if id != self.m.steward_id {
                self.set_steward(&id);
            }
        }
    }

    fn seed_notes(&mut self) {
        if let Ok(res) = call(&self.o.socket, "floor.notes", None) {
            for n in list_of(&res, "notes") {
                self.m.add_note(&s(&n, "text"));
            }
        }
    }

    pub fn create_harness_pane(&mut self, name: &str, args: &[String]) -> Result<String, FloorErr> {
        let mut extra = vec![("harness", json!(name))];
        if !args.is_empty() {
            extra.push(("args", json!(args)));
        }
        self.create(extra)
    }

    pub fn new_size(&self) -> (i64, i64) {
        if let Some(ts) = &self.m.tiles {
            if !self.m.tile_w.is_empty() && self.m.win_rows > 0 {
                let slot = ts.focus.max(0).min(self.m.tile_w.len() as i64 - 1) as usize;
                return (self.m.tile_w[slot], self.m.win_rows);
            }
        }
        let (cols, mut rows) = self.size();
        if rows > 3 {
            rows -= 3;
        }
        (cols, rows)
    }

    fn create(&mut self, extra: Vec<(&str, Value)>) -> Result<String, FloorErr> {
        let res = self.create_reply(extra)?;
        Ok(s(&res, "pane"))
    }

    fn create_reply(&mut self, extra: Vec<(&str, Value)>) -> Result<Obj, FloorErr> {
        let (cols, rows) = self.new_size();
        let mut p = Map::new();
        p.insert("cwd".into(), json!(self.o.cwd));
        p.insert("kind".into(), json!("pty"));
        p.insert("cols".into(), json!(cols));
        p.insert("rows".into(), json!(rows));
        for (k, v) in extra {
            p.insert(k.to_string(), v);
        }
        let res = call(&self.o.socket, "pane.create", Some(p))?;
        if s(&res, "pane").is_empty() {
            return Err(FloorErr::Other(
                "the server created no pane. Run: coppice pane list".into(),
            ));
        }
        Ok(res)
    }

    #[allow(dead_code)]
    pub fn talk(&mut self, line: &str) -> Result<(), FloorErr> {
        let act = self.act_for(line);
        let res = match call(
            &self.o.socket,
            "floor.talk",
            params(vec![("text", json!(line)), ("act", json!(act))]),
        ) {
            Ok(r) => r,
            Err(e) => return self.fail(e),
        };
        self.act_done();
        let id = s(&res, "pane");
        self.m.message = talk_message(&res);
        self.refresh()?;
        if !id.is_empty() && id != self.m.steward_id {
            self.set_steward(&id);
        }
        self.read_chat();
        if !id.is_empty() {
            self.m.select_conversation(&id);
        }
        Ok(())
    }

    pub fn set_layout(&mut self, words: &[String]) -> Result<(), FloorErr> {
        if words.len() != 1 {
            self.m.message = LAYOUT_NEEDS_MESSAGE.into();
            return Ok(());
        }
        let Some(layout) = parse_layout(&words[0]) else {
            self.m.message = LAYOUT_NEEDS_MESSAGE.into();
            return Ok(());
        };
        if self.m.tiles.as_ref().is_some_and(|t| t.locked) {
            self.m.message = LOCKED_MESSAGE.into();
            return Ok(());
        }
        let mut order: Vec<String> = Vec::new();
        let mut seen: BTreeSet<String> = BTreeSet::new();
        let active = self.m.active_conversation();
        if !active.is_empty() {
            seen.insert(active.clone());
            order.push(active);
        }
        if let Some(ts) = &self.m.tiles {
            for id in &ts.slots {
                if !id.is_empty() && seen.insert(id.clone()) {
                    order.push(id.clone());
                }
            }
        }
        for id in self.m.roster_order() {
            if seen.insert(id.clone()) {
                order.push(id);
            }
        }
        let n = if layout != Layout::One { 2 } else { 1 };
        let mut ts = Tiles::new(layout, n);
        if let Err(e) = ts.reset(&order) {
            self.m.message = tiles_message(Err(e));
            return Ok(());
        }
        self.m.tiles = Some(ts);
        self.save_floor()
    }

    pub fn save_floor(&mut self) -> Result<(), FloorErr> {
        let Some(ts) = &self.m.tiles else {
            return Ok(());
        };
        if let Err(e) = write_floor_state(&self.o.data_dir, ts.layout, ts.locked) {
            self.m.message = format!(
                "cannot write {}: {e}",
                Path::new(&self.o.data_dir).join(FLOOR_FILE).display()
            );
        }
        Ok(())
    }
}

#[allow(dead_code)]
pub fn talk_message(res: &Obj) -> String {
    let mut label = s(res, "label");
    if label.is_empty() {
        label = "the agent".into();
    }
    let note = s(res, "note");
    if !note.is_empty() {
        return note;
    }
    if res.get("started").and_then(Value::as_bool) == Some(true) {
        return format!("{label} starts. Your words go once it is ready.");
    }
    if let Some(n) = super::model::num(res, "queued") {
        if n > 1.0 {
            return format!("Sent to {label}. {} messages queued.", n as i64);
        }
    }
    format!("Sent to {label}.")
}

/// The message of a reply with ok false, or "".
pub fn reply_error(ev: &Obj) -> String {
    match ev.get("ok") {
        Some(Value::Bool(false)) => {}
        _ => return String::new(),
    }
    if let Some(Value::Object(e)) = ev.get("error") {
        let msg = s(e, "message");
        if !msg.is_empty() {
            return msg;
        }
    }
    "the server refused with no message".into()
}

/// Whether a state event says a pane's process or headless session is gone.
pub fn ended(ev: &Obj) -> bool {
    if s(ev, "state") != "done" {
        return false;
    }
    let src = s(ev, "source");
    src == "process" || src == "headless"
}

/// Go's utf8.DecodeRune on bytes that FullRune called whole: the size of
/// a valid rune, or None for a bad lead byte.
pub fn decode_rune(b: &[u8]) -> Option<usize> {
    for size in 1..=4.min(b.len()) {
        if let Ok(s) = std::str::from_utf8(&b[..size]) {
            if s.chars().count() == 1 {
                return Some(size);
            }
        }
    }
    None
}

/// Splits b into the text of its whole runes and the bytes of a rune not yet
/// complete at its end. A byte that can never start a valid rune is dropped.
pub fn whole_runes(b: &[u8]) -> (String, Vec<u8>) {
    let mut out: Vec<u8> = Vec::new();
    let mut i = 0;
    while i < b.len() {
        if !attach::full_rune(&b[i..]) {
            return (String::from_utf8_lossy(&out).into_owned(), b[i..].to_vec());
        }
        match decode_rune(&b[i..]) {
            None => i += 1,
            Some(size) => {
                out.extend_from_slice(&b[i..i + size]);
                i += size;
            }
        }
    }
    (String::from_utf8_lossy(&out).into_owned(), Vec::new())
}
