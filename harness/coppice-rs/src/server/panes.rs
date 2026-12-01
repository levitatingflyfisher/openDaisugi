//! The pane, tab and workspace verbs, and the life of a pty pane: its
//! start, its process tick, its exit, and its close.

use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{json, Value};

use super::role::{self, clean_label, is_steward_label, role_or_operator, valid_harness};
use super::{Client, Server};
use crate::adapters;
use crate::config;
use crate::gojson;
use crate::layout::{self, LayoutError};
use crate::pane::{self, Flag, Grid, Pty, SpawnOpts, GRID_CLOSED};
use crate::proto::{self, Request, Response};
use crate::state::{self, Event};
use crate::sys;

/// How long a pty pane may go without output and still count as working.
/// It is also the gap that ends a burst in the grid (BURST_GAP_NS in
/// pane.rs, 5 s); change the two together.
pub(super) const PROCESS_QUIET: f64 = 5.0;
/// How long a burst of output must go on, from its first write (the grid
/// marks it: the first write after a gap of PROCESS_QUIET), before a
/// process working fact outranks a warden idle that stands (CP-R-56).
pub(super) const PROCESS_SUSTAIN: f64 = 1.0;
/// The process source's last fact for one pane.
#[derive(Default)]
pub(super) struct ProcFact {
    pub(super) state: String,
}
/// How often the process tick looks at a pty pane's grid.
const PROCESS_TICK_EVERY: Duration = Duration::from_secs(1);
/// How long one teardown pass waits for every pane it found to stop.
const CLOSE_TEARDOWN_DEADLINE: Duration = Duration::from_secs(2);
/// How long a process exit waits for the reader to drain the last bytes.
const DRAIN_WAIT: Duration = Duration::from_millis(500);
/// How many recent directories the server remembers.
const MAX_RECENT_DIRS: usize = 10;
/// How long an ended record stays before the sweep removes it.
pub(super) const ENDED_TTL_SECS: i64 = 7 * 24 * 3600;

/// How long the pump waits, after an end event, for an adapter's stream
/// to close once told to stop. One deadline for the whole drain.
const STOP_DRAIN_WAIT: Duration = Duration::from_secs(1);

/// A record in the tree joined to what only exists while the server runs.
pub struct LivePane {
    pub info: Mutex<layout::Pane>,
    pub grid: Arc<Grid>,
    pub pty: Option<Arc<Pty>>,
    /// The headless harness behind a headless pane.
    pub adapter: Option<Arc<dyn adapters::Proc>>,
    started: SystemTime,
    /// The pty child's start time when it spawned. A process with the same
    /// pid and another start time is not this pane's.
    pty_start: u64,
    harness: String,
    /// Sees every write to the pane. A Hermes pane uses it to learn its
    /// first prompt. Set once before the pane is put live.
    input: Option<Box<dyn Fn(&[u8]) + Send + Sync>>,
    tick_stop: Arc<Flag>,
    pub(super) proc_state: Mutex<ProcFact>,
    /// The server clock, in unix nanoseconds, of the first hook idle (warden
    /// or headless source) of a run; zero when none stands. A non-idle hook
    /// fact, or input that submits a line, clears it. The merged state
    /// forgets a hook idle when a process idle replaces it, so the pane
    /// keeps its own stamp (CP-R-56, CP-R-57).
    pub(super) warden_idle_since: std::sync::atomic::AtomicI64,
    /// Orders the merge and the stamp of one pane's hook events.
    pub(super) stamp_mu: Mutex<()>,
    /// Set when the thread that reports this pane's end (watch_exit for a
    /// pty pane, pump_adapter for a headless one) has returned. Both write
    /// into the data dir, so a teardown waits for it.
    gone: Arc<Flag>,
    /// True when the pane's process runs under daisugi fence; ws_hash is
    /// the watched workspace files at its start (FN-R-13).
    pub(super) fenced: bool,
    pub(super) ws_hash: std::collections::BTreeMap<String, String>,
    /// The watched files as the last hold check saw them: a change past it
    /// is held at once, while the pane still runs (R2-4).
    pub(super) ws_seen: Mutex<std::collections::BTreeMap<String, String>>,
    /// This run's private temp dir, removed at its end.
    pub(super) fence_tmp: String,
    /// Set once the fenced pane's end ran: at its own end, or at an
    /// operator close, whichever comes first.
    pub(super) ended_once: std::sync::atomic::AtomicBool,
}

/// Sets a pane's gone flag when its end thread returns, by any path.
struct SetOnDrop(Arc<Flag>);

impl Drop for SetOnDrop {
    fn drop(&mut self) {
        self.0.set();
    }
}

impl LivePane {
    /// For tests: a live fenced pane record with no process, its watch
    /// taken now.
    #[cfg(test)]
    pub(super) fn fenced_for_test(rec: &layout::Pane) -> LivePane {
        let ws_hash = super::fence::workspace_watched(&rec.cwd);
        LivePane {
            info: Mutex::new(rec.clone()),
            grid: Arc::new(Grid::new(80, 24).unwrap()),
            pty: None,
            adapter: None,
            started: SystemTime::now(),
            pty_start: 0,
            harness: "shell".into(),
            input: None,
            tick_stop: Arc::new(Flag::default()),
            proc_state: Mutex::new(ProcFact::default()),
            warden_idle_since: std::sync::atomic::AtomicI64::new(0),
            stamp_mu: Mutex::new(()),
            gone: Arc::new(Flag::default()),
            fenced: true,
            ended_once: std::sync::atomic::AtomicBool::new(false),
            ws_hash: ws_hash.clone(),
            ws_seen: Mutex::new(ws_hash),
            fence_tmp: String::new(),
        }
    }

    /// When the server started this pane.
    pub(super) fn started_at(&self) -> SystemTime {
        self.started
    }

    /// Whether the pane's process ended: its end watch has returned.
    pub(super) fn pty_gone(&self) -> bool {
        self.gone.is_set()
    }

    /// Whether pid is still this pane's pty child: the pane did not end,
    /// and the pid's start time is the one it spawned with.
    pub(super) fn pty_pid_ok(&self, pid: i32) -> bool {
        if self.gone.is_set() {
            return false;
        }
        self.pty_start == 0 || sys::proc_start_time(pid) == Some(self.pty_start)
    }

    /// Waits up to d for the thread that reports this pane's end to
    /// return. True when it has.
    pub(super) fn wait_gone(&self, d: std::time::Duration) -> bool {
        self.gone.wait(Some(d))
    }

    pub fn write(&self, b: &[u8]) -> Result<(), String> {
        if let Some(f) = &self.input {
            f(b);
        }
        match (&self.pty, &self.adapter) {
            (Some(p), _) => p.write(b).map(|_| ()),
            (None, Some(a)) => a.write_stdin(b),
            _ => Err("this pane has nothing to write to".into()),
        }
    }
}

pub(super) fn unix_millis() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

pub(super) fn unix_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

/// The closed set pane.send_keys accepts.
pub(super) fn named_key(k: &str) -> Option<String> {
    let s = match k {
        "enter" | "return" => "\r",
        "tab" => "\t",
        "esc" | "escape" => "\x1b",
        "space" => " ",
        "backspace" => "\x7f",
        "up" => "\x1b[A",
        "down" => "\x1b[B",
        "right" => "\x1b[C",
        "left" => "\x1b[D",
        "ctrl+space" => "\x00",
        "shift+tab" => "\x1b[Z",
        "home" => "\x1b[H",
        "end" => "\x1b[F",
        "pgup" => "\x1b[5~",
        "pgdn" => "\x1b[6~",
        "delete" => "\x1b[3~",
        "insert" => "\x1b[2~",
        "f1" => "\x1bOP",
        "f2" => "\x1bOQ",
        "f3" => "\x1bOR",
        "f4" => "\x1bOS",
        "f5" => "\x1b[15~",
        "f6" => "\x1b[17~",
        "f7" => "\x1b[18~",
        "f8" => "\x1b[19~",
        "f9" => "\x1b[20~",
        "f10" => "\x1b[21~",
        "f11" => "\x1b[23~",
        "f12" => "\x1b[24~",
        _ => {
            let c = k.strip_prefix("ctrl+")?;
            let mut it = c.chars();
            let ch = it.next()?;
            if it.next().is_some() || !ch.is_ascii_lowercase() {
                return None;
            }
            return Some(((ch as u8 - b'a' + 1) as char).to_string());
        }
    };
    Some(s.to_string())
}

pub(super) fn key_names() -> String {
    let mut out: Vec<String> = [
        "enter",
        "return",
        "tab",
        "esc",
        "escape",
        "space",
        "backspace",
        "up",
        "down",
        "right",
        "left",
        "ctrl+space",
        "shift+tab",
        "home",
        "end",
        "pgup",
        "pgdn",
        "delete",
        "insert",
        "f1",
        "f2",
        "f3",
        "f4",
        "f5",
        "f6",
        "f7",
        "f8",
        "f9",
        "f10",
        "f11",
        "f12",
    ]
    .iter()
    .map(|s| s.to_string())
    .collect();
    for c in 'a'..='z' {
        out.push(format!("ctrl+{c}"));
    }
    out.sort();
    out.join(", ")
}

fn no_pane(r: &Request, id: &str) -> Response {
    proto::err_resp(
        &r.id,
        proto::ERR_NO_SUCH_PANE,
        &format!("no pane {}. Run: coppice pane list", sys::go_quote(id)),
    )
}

fn pane_closed(r: &Request, id: &str) -> Response {
    proto::err_resp(
        &r.id,
        proto::ERR_PANE_CLOSED,
        &format!("pane {id} has closed. Create a new one with: coppice pane create"),
    )
}

macro_rules! h {
    ($s:expr, $name:expr, $f:ident) => {
        let _ = $s.handle($name, Arc::new(|s, c, r| s.$f(c, r)));
    };
}

pub fn register(s: &Arc<Server>) {
    h!(s, "workspace.create", handle_workspace_create);
    h!(s, "workspace.list", handle_workspace_list);
    h!(s, "tab.create", handle_tab_create);
    h!(s, "tab.list", handle_tab_list);
    h!(s, "pane.create", handle_pane_create);
    h!(s, "pane.split", handle_pane_create);
    h!(s, "pane.list", handle_pane_list);
    let _ = s.handle(
        "pane.send_text",
        Server::holdable(Arc::new(|s, c, r| s.handle_send_text(c, r))),
    );
    let _ = s.handle(
        "pane.send_keys",
        Server::holdable(Arc::new(|s, c, r| s.handle_send_keys(c, r))),
    );
    let _ = s.handle(
        "pane.run",
        Server::holdable(Arc::new(|s, c, r| s.handle_run(c, r))),
    );
    h!(s, "pane.read", handle_read);
    h!(s, "pane.resize", handle_resize);
    h!(s, "pane.close", handle_close);
    h!(s, "pane.wait_output", handle_wait_output);
    h!(s, "pane.fork", handle_pane_fork);
    h!(s, "pane.rename", handle_pane_rename);
    h!(s, "session.list", handle_pane_list);
    h!(s, "session.stop", handle_close);
    let sw = s.clone();
    thread::spawn(move || sw.run_ended_sweep());
}

impl Server {
    pub fn live(&self, id: &str) -> Option<Arc<LivePane>> {
        self.live
            .read()
            .unwrap_or_else(|e| e.into_inner())
            .get(id)
            .cloned()
    }

    pub(super) fn put_live(&self, id: &str, lp: Arc<LivePane>) {
        self.live
            .write()
            .unwrap_or_else(|e| e.into_inner())
            .insert(id.to_string(), lp);
    }

    pub(super) fn remove_live(&self, id: &str) {
        let lp = self
            .live
            .write()
            .unwrap_or_else(|e| e.into_inner())
            .remove(id);
        if let Some(lp) = lp {
            lp.tick_stop.set();
            if lp.fenced {
                let cwd = lp.info.lock().unwrap_or_else(|e| e.into_inner()).cwd.clone();
                self.fenced_pane_ended(id, &cwd, &lp);
            }
        }
    }

    /// Stops every live pane the snapshot finds, all at once, under one
    /// deadline.
    pub fn teardown_live_panes(&self) {
        let lps: Vec<Arc<LivePane>> = self
            .live
            .read()
            .unwrap_or_else(|e| e.into_inner())
            .values()
            .cloned()
            .collect();
        if lps.is_empty() {
            return;
        }
        let done = Arc::new(Flag::default());
        let left = Arc::new(Mutex::new(lps.len()));
        for lp in lps {
            let done = done.clone();
            let left = left.clone();
            thread::spawn(move || {
                if let Some(p) = &lp.pty {
                    p.close();
                    p.done.wait(None);
                }
                if let Some(a) = &lp.adapter {
                    a.stop();
                }
                // The pane's own end thread may be in the middle of a
                // write into the data dir. The teardown is not done before
                // it returns.
                lp.gone.wait(None);
                let mut n = left.lock().unwrap_or_else(|e| e.into_inner());
                *n -= 1;
                if *n == 0 {
                    done.set();
                }
            });
        }
        done.wait(Some(CLOSE_TEARDOWN_DEADLINE));
    }

    fn refresh_live_info(&self, id: &str) {
        let g = self.live.read().unwrap_or_else(|e| e.into_inner());
        if let (Some(rec), Some(lp)) = (self.tree.pane(id), g.get(id)) {
            *lp.info.lock().unwrap_or_else(|e| e.into_inner()) = rec;
        }
    }

    pub(super) fn pane_info(&self, id: &str) -> Option<layout::Pane> {
        self.live(id)
            .map(|lp| lp.info.lock().unwrap_or_else(|e| e.into_inner()).clone())
    }

    /// Changes a pane's record, refreshes the live copy, and saves.
    pub fn update_pane(
        &self,
        id: &str,
        f: impl FnOnce(&mut layout::Pane),
    ) -> Result<(), LayoutError> {
        self.set_record(id, f)?;
        self.mark_layout_dirty();
        Ok(())
    }

    /// update_pane with no save, for a caller that holds a lock a save
    /// must not wait under; it saves after it let go (CP-R-53).
    pub(super) fn set_record(
        &self,
        id: &str,
        f: impl FnOnce(&mut layout::Pane),
    ) -> Result<(), LayoutError> {
        self.tree.update_pane(id, f)?;
        self.refresh_live_info(id);
        Ok(())
    }

    /// Marks a pane ended on its own and keeps its record.
    pub(super) fn close_pane(&self, id: &str, exit: Option<i64>) -> Result<(), LayoutError> {
        // A Hermes pane that nobody read yet binds to its session now, while
        // the session is still the pane's own.
        if let Some(rec) = self.tree.pane(id) {
            if super::messages::is_hermes(&rec) {
                self.hermes_ref(&rec);
            }
        }
        self.tree.close_pane(id, exit, unix_secs())?;
        self.forget_children(id);
        self.forget_asks(id);
        self.tree.drop_steward(id);
        if let Some(lp) = self.live(id) {
            if lp.fenced {
                let cwd = lp.info.lock().unwrap_or_else(|e| e.into_inner()).cwd.clone();
                self.fenced_pane_ended(id, &cwd, &lp);
            }
        }
        self.refresh_live_info(id);
        // An ended agent keeps no watching marker (F11-R-4).
        let _ = self.clear_mode_marker(id);
        self.mark_layout_dirty();
        Ok(())
    }

    /// Erases a pane's record for good, and everything the server keeps
    /// about it.
    pub(super) fn drop_record(&self, id: &str) {
        if let Some(lp) = self.live(id) {
            lp.grid.close();
        }
        self.remove_live(id);
        let _ = self.tree.remove_pane(id);
        self.tree.drop_steward(id);
        self.forget_children(id);
        self.forget_asks(id);
        self.states.forget(id);
        let _ = self.clear_mode_marker(id);
        self.mark_layout_dirty();
    }

    /// Stops the pane's process and removes its record at once.
    pub fn close_record(&self, rec: &layout::Pane) {
        if let Some(lp) = self.live(&rec.id) {
            if let Some(p) = &lp.pty {
                p.close();
            }
            if let Some(a) = &lp.adapter {
                a.stop();
            }
        }
        self.drop_record(&rec.id);
    }

    /// The state a reader sees for one pane now.
    pub fn effective_state(&self, id: &str) -> Option<Event> {
        self.states
            .current(id)
            .map(|ev| state::effective_state(&ev, Server::now_seconds()))
    }

    /// How many ended records pane.resume would resume rather than start
    /// fresh.
    pub fn resumable_count(&self, only: Option<&std::collections::HashSet<String>>) -> usize {
        let cfg = config::load();
        let mut n = 0;
        for p in self.tree.panes() {
            if !p.closed || p.harness_session_id.is_empty() {
                continue;
            }
            if only.is_some_and(|ids| !ids.contains(&p.id)) {
                continue;
            }
            match p.kind.as_str() {
                layout::KIND_HEADLESS => n += 1,
                layout::KIND_PTY => {
                    if let Ok(Some(c)) = &cfg {
                        if c.harness
                            .get(&p.harness)
                            .is_some_and(|h| !h.resume_args().is_empty())
                        {
                            n += 1;
                        }
                    }
                }
                _ => {}
            }
        }
        n
    }

    /// Removes ended records older than seven days, every hour.
    fn run_ended_sweep(self: Arc<Server>) {
        loop {
            if self.sweep_stop.wait(Some(Duration::from_secs(3600))) || self.is_closed() {
                return;
            }
            self.sweep_ended();
        }
    }

    /// Resolves a pane id to something writable.
    pub(super) fn live_pane(&self, r: &Request) -> Result<Arc<LivePane>, Response> {
        let id = r.s("pane");
        if id.is_empty() {
            return Err(proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "this command needs pane. Run: coppice pane list",
            ));
        }
        let rec = self.tree.pane(&id).ok_or_else(|| no_pane(r, &id))?;
        if rec.closed {
            return Err(pane_closed(r, &id));
        }
        self.live(&id).ok_or_else(|| pane_closed(r, &id))
    }

    fn handle_workspace_create(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let ws = self.tree.create_workspace(&r.s("label"), &r.s("cwd"));
        let tab = match self.tree.create_tab(&ws.id, "main") {
            Ok(t) => t,
            Err(e) => return proto::err_resp(&r.id, proto::ERR_INTERNAL, &e.to_string()),
        };
        self.mark_layout_dirty();
        proto::ok_resp(
            &r.id,
            gojson::map(vec![("workspace", json!(ws.id)), ("tab", json!(tab.id))]),
        )
    }

    fn handle_workspace_list(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let out: Vec<Value> = self
            .tree
            .workspaces()
            .into_iter()
            .map(|w| {
                gojson::map(vec![
                    ("id", json!(w.id)),
                    ("label", json!(w.label)),
                    ("cwd", json!(w.cwd)),
                    ("tabs", json!(w.tab_ids.map(|t| t.len()).unwrap_or(0))),
                ])
            })
            .collect();
        proto::ok_resp(&r.id, gojson::map(vec![("workspaces", Value::Array(out))]))
    }

    fn handle_tab_create(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let ws_id = match r.str("workspace") {
            Some(w) => w,
            None => self.tree.current().0,
        };
        if ws_id.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_NO_SUCH_WORKSPACE,
                "there is no workspace yet. Run: coppice workspace create --cwd .",
            );
        }
        match self.tree.create_tab(&ws_id, &r.s("label")) {
            Ok(tab) => {
                self.mark_layout_dirty();
                proto::ok_resp(
                    &r.id,
                    gojson::map(vec![("tab", json!(tab.id)), ("workspace", json!(ws_id))]),
                )
            }
            Err(e) => proto::err_resp(&r.id, proto::ERR_NO_SUCH_WORKSPACE, &e.to_string()),
        }
    }

    fn handle_tab_list(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let ws_id = match r.str("workspace") {
            Some(w) => w,
            None => self.tree.current().0,
        };
        match self.tree.tabs(&ws_id) {
            Ok(tabs) => {
                let out: Vec<Value> = tabs
                    .into_iter()
                    .map(|t| {
                        gojson::map(vec![
                            ("id", json!(t.id)),
                            ("label", json!(t.label)),
                            ("panes", json!(t.pane_ids.map(|p| p.len()).unwrap_or(0))),
                        ])
                    })
                    .collect();
                proto::ok_resp(&r.id, gojson::map(vec![("tabs", Value::Array(out))]))
            }
            Err(e) => proto::err_resp(&r.id, proto::ERR_NO_SUCH_WORKSPACE, &e.to_string()),
        }
    }

    /// The steward's own working directory, never a project.
    ///
    /// $XDG_STATE_HOME/coppice-steward, else ~/.local/state/coppice-steward.
    /// It sits beside the coppice state dir, not in it: `daisugi fence`
    /// treats the coppice config, state and data dirs as secrets, so a
    /// steward inside one cannot start under the fence.
    pub(super) fn default_steward_dir() -> String {
        if let Some(st) = std::env::var_os("XDG_STATE_HOME").filter(|v| !v.is_empty()) {
            return format!("{}/coppice-steward", st.to_string_lossy());
        }
        match sys::home_dir() {
            Some(h) => format!("{}/.local/state/coppice-steward", h.to_string_lossy()),
            None => ".local/state/coppice-steward".into(),
        }
    }

    /// This server's steward directory: [steward] dir, else the default.
    pub(super) fn steward_dir(&self) -> String {
        if !self.cfg.steward.dir.is_empty() {
            return self.cfg.steward.dir.clone();
        }
        Server::default_steward_dir()
    }

    fn is_steward_dir(&self, dir: &str) -> bool {
        if dir.is_empty() {
            return false;
        }
        let real = |p: &str| {
            std::fs::canonicalize(p)
                .map(|x| x.to_string_lossy().into_owned())
                .unwrap_or_else(|_| p.to_string())
        };
        sys::clean(&real(dir)) == sys::clean(&real(&self.steward_dir()))
    }

    pub(super) fn recent_dirs(&self) -> Vec<String> {
        std::fs::read(self.cfg.data_dir.join("recent-dirs.json"))
            .ok()
            .and_then(|b| serde_json::from_slice::<Vec<String>>(&b).ok())
            .unwrap_or_default()
    }

    /// Puts dir at the front of the recent directory list.
    fn record_recent_dir(&self, dir: &str) {
        if dir.is_empty() || self.is_steward_dir(dir) {
            return;
        }
        let dir = std::fs::canonicalize(dir)
            .map(|x| x.to_string_lossy().into_owned())
            .unwrap_or_else(|_| dir.to_string());
        let _g = self.label_mu.lock().unwrap_or_else(|e| e.into_inner());
        let mut out = vec![dir.clone()];
        out.extend(self.recent_dirs().into_iter().filter(|d| *d != dir));
        out.truncate(MAX_RECENT_DIRS);
        self.save_recent_dirs(&out);
    }

    /// Writes the recent directory list: a temp file, then a rename, so a
    /// reader never sees half a file. The caller holds label_mu.
    pub(super) fn save_recent_dirs(&self, out: &[String]) {
        let body = gojson::marshal(&json!(out));
        let path = self.cfg.data_dir.join("recent-dirs.json");
        let tmp = self
            .cfg
            .data_dir
            .join(format!("recent-dirs.json.{}", std::process::id()));
        self.write_data(|| {
            // As Go's os.CreateTemp: the file is 0600 in a 0700 directory.
            let made = {
                use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt};
                std::fs::DirBuilder::new()
                    .recursive(true)
                    .mode(0o700)
                    .create(&self.cfg.data_dir)
                    .and_then(|_| {
                        std::fs::OpenOptions::new()
                            .write(true)
                            .create_new(true)
                            .mode(0o600)
                            .open(&tmp)
                    })
                    .and_then(|mut f| std::io::Write::write_all(&mut f, body.as_bytes()))
            };
            if made.is_err() || std::fs::rename(&tmp, &path).is_err() {
                let _ = std::fs::remove_file(&tmp);
            }
        });
    }

    /// Where a pane with no cwd of its own starts: near's directory, the
    /// newest recent one, the first pinned project, then the start dir.
    /// The second value names the step that chose it: near, recent, pinned
    /// or start. Both are empty when nothing resolves.
    fn default_cwd(&self, near_cwd: &str) -> (String, &'static str) {
        let is_dir = |p: &str| !p.is_empty() && std::fs::metadata(p).is_ok_and(|m| m.is_dir());
        if is_dir(near_cwd) && !self.is_steward_dir(near_cwd) {
            return (near_cwd.to_string(), "near");
        }
        for d in self.recent_dirs() {
            if is_dir(&d) {
                return (d, "recent");
            }
        }
        if let Ok(Some(c)) = config::load() {
            for p in c.projects {
                if is_dir(&p) {
                    return (p, "pinned");
                }
            }
        }
        let sd = self.cfg.start_dir.to_string_lossy().into_owned();
        if is_dir(&sd) {
            return (sd, "start");
        }
        (String::new(), "")
    }

    fn live_label_taken(&self, label: &str) -> bool {
        self.tree
            .panes()
            .iter()
            .any(|p| !p.closed && p.label == label)
    }

    /// The workspace and tab a new pane goes in.
    fn place_for(&self, r: &Request, cwd: &str) -> Result<(String, String), String> {
        let ws_name = r.str("workspace");
        let tab_name = r.str("tab");
        if let (Some(w), Some(t)) = (&ws_name, &tab_name) {
            return Ok((w.clone(), t.clone()));
        }
        let _g = self.place_mu.lock().unwrap_or_else(|e| e.into_inner());
        let (mut ws_id, mut tab_id) = self.tree.current();
        if let Some(w) = &ws_name {
            ws_id = w.clone();
        }
        if let Some(t) = &tab_name {
            tab_id = t.clone();
        }
        if ws_id.is_empty() || (tab_id.is_empty() && ws_name.is_none()) {
            let ws = self.tree.create_workspace("", cwd);
            let tab = self
                .tree
                .create_tab(&ws.id, "main")
                .map_err(|e| e.to_string())?;
            return Ok((ws.id, tab.id));
        }
        Ok((ws_id, tab_id))
    }

    fn handle_pane_create(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        self.pane_create(Some(c), r)
    }

    /// The name a pane gets when its request named none:
    /// harness-basename, then -2, -3 and on, the first one no live pane
    /// has. The caller holds label_mu.
    fn default_label(&self, harness: &str, cwd: &str) -> String {
        let h = if harness.is_empty() { "shell" } else { harness };
        // Go's filepath.Base, then "root" for "", "." and "/".
        let trimmed = cwd.trim_end_matches('/');
        let base = match trimmed.rsplit('/').next() {
            Some(b) if !trimmed.is_empty() && b != "." => b.to_string(),
            _ => "root".to_string(),
        };
        let mut base = crate::textwidth::printable(&format!("{h}-{base}"), role::LABEL_MAX - 4)
            .trim()
            .to_string();
        if is_steward_label(&base) {
            base.push_str("-agent");
        }
        if !self.live_label_taken(&base) {
            return base;
        }
        let mut n = 2;
        loop {
            let candidate = format!("{base}-{n}");
            if !self.live_label_taken(&candidate) {
                return candidate;
            }
            n += 1;
        }
    }

    /// pane.create for a client, or for the server itself with none.
    pub(super) fn pane_create(
        self: &Arc<Server>,
        c: Option<&Arc<Client>>,
        r: &Request,
    ) -> Response {
        if self.is_closed() {
            return proto::err_resp(
                &r.id,
                proto::ERR_SERVER_CLOSED,
                "this server has closed. It cannot start a new pane.",
            );
        }
        let mut cwd = r.s("cwd");
        let task_id = r.s("task");
        // A pane in a task with an envelope starts panes only under its own
        // task, so a child never holds more than its parent (W3K-12).
        if self.own_task_only(c.map(|c| c.role()).as_ref(), &task_id) {
            return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, super::taskenv::OWN_TASK_REFUSAL);
        }
        if !task_id.is_empty() {
            let Some(tk) = self.tree.task(&task_id) else {
                return super::tasks::no_task(&r.id, &task_id);
            };
            if !tk.worktree.is_empty() && !cwd.is_empty() && cwd != tk.worktree {
                return proto::err_resp(
                    &r.id,
                    proto::ERR_BAD_REQUEST,
                    &format!(
                        "a pane in task {} runs in its worktree {}. Drop cwd.",
                        tk.id, tk.worktree
                    ),
                );
            } else if !tk.worktree.is_empty() {
                cwd = tk.worktree.clone();
            } else if cwd.is_empty() {
                cwd = tk.cwd.clone();
            }
        }
        let mut kind = layout::KIND_PTY;
        if let Some(k) = r.str("kind") {
            kind = match k.as_str() {
                "pty" => layout::KIND_PTY,
                "headless" => layout::KIND_HEADLESS,
                _ => {
                    return proto::err_resp(
                        &r.id,
                        proto::ERR_BAD_REQUEST,
                        &format!("kind {} is not pty or headless", sys::go_quote(&k)),
                    )
                }
            };
        }
        let mut fence_word = r.s("fence");
        if !fence_word.is_empty() && fence_word != "on" && fence_word != "off" {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!("fence must be on or off, not {}.", sys::go_quote(&fence_word)),
            );
        }
        // A pane, a plugin or an unplaced peer never turns a fence off, and
        // what a caller that may be fenced starts is fenced (FN-R-15).
        let fro = role_or_operator(c);
        if fro.no_allow {
            if fence_word == "off" {
                return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, super::fence::FENCE_REFUSAL);
            }
            if self.caller_fenced(&fro) {
                fence_word = "on".to_string();
            }
        }
        let given = r.str_slice("cmd_argv");
        // Go keeps an absent, null or unreadable cmd_argv as a nil slice,
        // which a headless pane saves and lists as null.
        let argv_nil = given.is_none() || r.raw("cmd_argv") == Some("null");
        let mut argv = given.unwrap_or_default();
        let mut harness = r.s("harness");
        if !harness.is_empty() && !valid_harness(&harness) {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "harness must be a name of at most {} letters, digits, '.', '_' or '-', as in coppice.toml.",
                    role::HARNESS_MAX
                ),
            );
        }
        let mut near_cwd = String::new();
        if let Some(near) = r.str("near").filter(|n| !n.is_empty()) {
            match self.tree.pane(&near) {
                Some(p) => near_cwd = p.cwd,
                None => {
                    return proto::err_resp(
                        &r.id,
                        proto::ERR_NO_SUCH_PANE,
                        &format!(
                            "no pane {} to start near. Run: coppice pane list",
                            sys::go_quote(&near)
                        ),
                    )
                }
            }
        }
        let auto_default = cwd.is_empty() && argv.is_empty() && kind == layout::KIND_PTY;
        let mut why = "";
        if auto_default {
            let (resolved, w) = self.default_cwd(&near_cwd);
            if !resolved.is_empty() {
                cwd = resolved;
                why = w;
            }
            if harness.is_empty() {
                if let Ok(Some(cfg)) = config::load() {
                    if !cfg.default.is_empty() {
                        harness = cfg.default;
                    }
                }
            }
        }
        if cwd.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "pane.create needs cwd. Pass the directory the pane should start in.",
            );
        }
        let mut extra_args = Vec::new();
        if kind == layout::KIND_HEADLESS && harness.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "a headless pane needs harness. Known adapters: {}",
                    adapters::names().join(", ")
                ),
            );
        }
        if kind == layout::KIND_PTY && argv.is_empty() && !harness.is_empty() {
            let extra = r.str_slice("args").unwrap_or_default();
            let resolved = match config::load() {
                Ok(Some(cfg)) => cfg
                    .harness
                    .get(&harness)
                    .filter(|h| !h.command.is_empty())
                    .map(|h| {
                        let mut a = vec![h.command.clone()];
                        a.extend(h.args().iter().cloned());
                        a.extend(extra.iter().cloned());
                        a
                    }),
                _ => None,
            };
            match resolved {
                Some(a) => {
                    argv = a;
                    extra_args = extra;
                }
                None => {
                    return proto::err_resp(
                        &r.id,
                        proto::ERR_BAD_REQUEST,
                        &format!(
                            "no harness named {} in {}. Run coppice once to write it, or add [harness.{}] with command = {}.",
                            sys::go_quote(&harness),
                            config::path().display(),
                            harness,
                            sys::go_quote(&harness)
                        ),
                    )
                }
            }
        }
        if kind == layout::KIND_PTY && argv.is_empty() {
            if auto_default && harness.is_empty() {
                return proto::err_resp(
                    &r.id,
                    proto::ERR_BAD_REQUEST,
                    &format!(
                        "no default harness in {}. Run coppice open HARNESS once to set one.",
                        config::path().display()
                    ),
                );
            }
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "a pty pane needs cmd_argv. Put the command after -- on the command line.",
            );
        }
        let (ws_id, tab_id) = match self.place_for(r, &cwd) {
            Ok(x) => x,
            Err(e) => return proto::err_resp(&r.id, proto::ERR_INTERNAL, &e),
        };
        let cols = r.int("cols").unwrap_or(120);
        let rows = r.int("rows").unwrap_or(40);
        let mut env = r.str_map("env").unwrap_or_default();
        // A pane an agent starts is a worker, not the owner's chat, in the
        // caller's Pando branch; a long-running agent may start another below
        // its own branch.
        let fro = role_or_operator(c);
        if fro.no_allow {
            if let Err(e) = self.agent_pane_env(&fro, r, &mut env, &mut cwd) {
                return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, &e);
            }
        }
        let mut label = clean_label(&r.s("label"));
        let needs_label = label.is_empty() && !harness.is_empty() && !cwd.is_empty();
        let ro = role_or_operator(c);
        // A pane another pane's connection creates is agent-made. The floor
        // answers a routine prompt in it, and never in a pane the operator made.
        let made_by = if c.is_some_and(|c| c.role().pane) {
            layout::MADE_BY_AGENT.to_string()
        } else {
            String::new()
        };
        if ro.no_allow && !label.is_empty() && self.live_label_taken(&label) {
            return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, role::LABEL_TAKEN_REFUSAL);
        }
        let label_guard =
            needs_label.then(|| self.label_mu.lock().unwrap_or_else(|e| e.into_inner()));
        if needs_label {
            label = self.default_label(&harness, &cwd);
        }
        if ro.no_allow && is_steward_label(&label) {
            return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, role::STEWARD_LABEL_REFUSAL);
        }
        let created = self.tree.create_pane(
            &ws_id,
            &tab_id,
            layout::Pane {
                label,
                cwd,
                argv: if argv_nil && argv.is_empty() {
                    None
                } else {
                    Some(argv)
                },
                env,
                kind: kind.into(),
                harness,
                cols,
                rows,
                task_id,
                extra_args,
                fence: fence_word,
                started_at: unix_secs(),
                made_by,
                ..Default::default()
            },
        );
        drop(label_guard);
        let rec = match created {
            Ok(p) => p,
            Err(e @ LayoutError::NoWorkspace(_)) => {
                return proto::err_resp(&r.id, proto::ERR_NO_SUCH_WORKSPACE, &e.to_string())
            }
            Err(e) => return proto::err_resp(&r.id, proto::ERR_NO_SUCH_TAB, &e.to_string()),
        };
        if let Err(e) = self.start_pane(&rec) {
            // Nothing ran, so nothing stays. The pane number is spent.
            let _ = self.tree.remove_pane(&rec.id);
            self.remove_live(&rec.id);
            self.states.forget(&rec.id);
            self.mark_layout_dirty();
            return proto::err_resp(&r.id, e.code(), &e.msg);
        }
        self.mark_layout_dirty();
        self.record_recent_dir(&rec.cwd);
        let mut res = vec![
            ("pane", json!(rec.id)),
            ("workspace", json!(ws_id)),
            ("tab", json!(tab_id)),
            ("cwd", json!(rec.cwd)),
            ("label", json!(rec.label)),
        ];
        if !why.is_empty() {
            res.push(("why", json!(why)));
        }
        proto::ok_resp(&r.id, gojson::map(res))
    }

    /// Builds the grid and, for a pty pane, the process; for a headless
    /// pane, the adapter. A headless record with fork_pending starts as a
    /// fork of the session in harness_session_id: the adapter's fork argv
    /// is added for this start only, never saved.
    pub(super) fn start_pane(self: &Arc<Server>, rec: &layout::Pane) -> Result<(), StartError> {
        // A worker pane's claude gets a session id that is on the skip list
        // before the process runs. A long-running agent's claude gets none:
        // its folder and its marker route it.
        let listed = self.listed_claude_argv(rec);
        let mut rec_listed;
        let (rec, listed_argv) = match listed {
            Some((argv, sid)) => {
                rec_listed = rec.clone();
                rec_listed.harness_session_id = sid.clone();
                let _ = self.update_pane(&rec.id, |p| p.harness_session_id = sid);
                (&rec_listed, Some(argv))
            }
            None => (rec, None),
        };
        if !rec.cwd.is_empty() && !std::fs::metadata(&rec.cwd).is_ok_and(|m| m.is_dir()) {
            return Err(StartError::spawn(format!(
                "the directory {} does not exist. Pick another directory.",
                rec.cwd
            )));
        }
        let g = Arc::new(Grid::new(rec.cols, rec.rows).map_err(StartError::spawn)?);
        let mut env = self.stamped_env(rec);
        // A workspace a fenced run changed waits for the operator's ack
        // before any new start there (FN-R-24).
        if let Some(e) = self.hold_error(rec) {
            g.close();
            return Err(StartError::spawn(e));
        }
        let tmp = self.fence_tmp(&rec.id);
        let wrap = self.fence_wrap(rec, &tmp).map_err(StartError::spawn)?;
        // A pane in a task with an envelope is pinned to it: the warden hook
        // carries the task's session, so the pane never reads the default
        // envelope. A pane that cannot be pinned does not start (W3K-12).
        let pin = match self.pane_session(rec) {
            Ok(p) if !p.is_empty() && (wrap.is_empty() || rec.harness != "claude") => {
                g.close();
                return Err(StartError::spawn(format!(
                    "task {} has an envelope, and only a fenced claude pane can be pinned to one. Start a claude pane with the fence on, or take the envelope off the task.",
                    rec.task_id
                )));
            }
            Ok(p) => p,
            Err(e) => {
                g.close();
                return Err(StartError::spawn(e));
            }
        };
        if !wrap.is_empty() {
            // The fence reads HOME and the data dirs from the env, and the
            // pane chose its env: the server's own values stand (FN-R-15).
            env = super::fence::pin_fenced_env(&env);
        }
        let harness = if rec.harness.is_empty() {
            "shell".to_string()
        } else {
            rec.harness.clone()
        };
        let ws_hash: std::collections::BTreeMap<String, String> =
            if wrap.is_empty() { Default::default() } else { super::fence::workspace_watched(&rec.cwd) };
        let mut lp = LivePane {
            info: Mutex::new(rec.clone()),
            grid: g.clone(),
            pty: None,
            adapter: None,
            started: SystemTime::now(),
            pty_start: 0,
            harness,
            input: None,
            tick_stop: Arc::new(Flag::default()),
            proc_state: Mutex::new(ProcFact::default()),
            warden_idle_since: std::sync::atomic::AtomicI64::new(0),
            stamp_mu: Mutex::new(()),
            gone: Arc::new(Flag::default()),
            fenced: !wrap.is_empty(),
            ended_once: std::sync::atomic::AtomicBool::new(false),
            ws_hash: ws_hash.clone(),
            ws_seen: Mutex::new(ws_hash),
            fence_tmp: if wrap.is_empty() { String::new() } else { tmp },
        };
        if super::messages::is_hermes(rec) {
            let (weak, id) = (Arc::downgrade(self), rec.id.clone());
            lp.input = Some(Box::new(move |b: &[u8]| {
                if let Some(s) = weak.upgrade() {
                    s.note_input(&id, b, unix_millis());
                }
            }));
        }
        if rec.kind == layout::KIND_HEADLESS {
            let Some(a) = adapters::get(&rec.harness) else {
                g.close();
                return Err(StartError::bad(format!(
                    "no adapter registered for this harness {}. Known adapters: {}",
                    sys::go_quote(&rec.harness),
                    adapters::names().join(", ")
                )));
            };
            let mut argv = rec.argv.clone().unwrap_or_default();
            if rec.fork_pending {
                let Some(extra) = a.fork_argv(&rec.harness_session_id) else {
                    g.close();
                    return Err(StartError::spawn(format!(
                        "{} cannot fork a session, and this pane is a fork of {} that never reported its own session id",
                        rec.harness, rec.parent_pane
                    )));
                };
                match extra {
                    Ok(x) => argv.extend(x),
                    Err(e) => {
                        g.close();
                        return Err(StartError::spawn(e));
                    }
                }
            }
            let proc = match a.start(adapters::StartOpts {
                cwd: rec.cwd.clone(),
                env: env.clone(),
                argv: self.fenced_claude_argv(rec, &wrap, argv, false, &pin),
                resume: rec.harness_session_id.clone(),
                sock: self.cfg.socket_path.to_string_lossy().into_owned(),
                pane_id: rec.id.clone(),
                data_dir: self.cfg.data_dir.to_string_lossy().into_owned(),
                bin: String::new(),
                wrap: wrap.clone(),
            }) {
                Ok(p) => p,
                Err(e) => {
                    g.close();
                    return Err(StartError::spawn(e));
                }
            };
            // A model the operator chose for this pane stays with its record,
            // so a resume or a restart runs the turns on it again.
            if !rec.model.is_empty() {
                proc.set_model(&rec.model);
            }
            lp.adapter = Some(proc.clone());
            let gone = SetOnDrop(lp.gone.clone());
            let lp = Arc::new(lp);
            self.put_live(&rec.id, lp);
            let s = self.clone();
            let id = rec.id.clone();
            let h = rec.harness.clone();
            thread::spawn(move || {
                let _gone = gone;
                s.pump_adapter(&id, &h, proc, g)
            });
            return Ok(());
        }
        if rec.kind != layout::KIND_PTY {
            g.close();
            return Err(StartError::bad(format!(
                "no such pane kind {}",
                sys::go_quote(&rec.kind)
            )));
        }
        let argv = listed_argv.unwrap_or_else(|| rec.argv.clone().unwrap_or_default());
        if let Some(a0) = argv.first() {
            if !a0.contains('/') && pane::look_path(a0).is_none() {
                g.close();
                return Err(StartError::spawn(format!(
                    "{a0} is not on PATH. Install it or give a full path."
                )));
            }
        }
        let p = match Pty::start(
            SpawnOpts {
                cwd: rec.cwd.clone(),
                argv: self.fenced_claude_argv(rec, &wrap, argv, true, &pin),
                env: env.clone(),
                cols: rec.cols,
                rows: rec.rows,
                sock: self.cfg.socket_path.to_string_lossy().into_owned(),
                pane_id: rec.id.clone(),
                data_dir: self.cfg.data_dir.to_string_lossy().into_owned(),
                wrap: wrap.clone(),
            },
            g.clone(),
        ) {
            Ok(p) => Arc::new(p),
            Err(e) => {
                g.close();
                return Err(StartError::spawn(e));
            }
        };
        lp.pty_start = sys::proc_start_time(p.pid()).unwrap_or(0);
        lp.pty = Some(p.clone());
        let lp = Arc::new(lp);
        self.put_live(&rec.id, lp.clone());
        {
            let s = self.clone();
            let id = rec.id.clone();
            let gone = SetOnDrop(lp.gone.clone());
            thread::spawn(move || {
                let _gone = gone;
                s.watch_exit(&id, p)
            });
        }
        // The first process fact lands before pane.create answers.
        self.process_tick(&rec.id, &lp);
        {
            let s = self.clone();
            let id = rec.id.clone();
            thread::spawn(move || s.run_process_ticks(&id, lp));
        }
        Ok(())
    }

    /// Turns one adapter's events into transcript rows and states with
    /// source headless. The record closes before done is posted. An end
    /// event is terminal: the pump stops the adapter and drains what it
    /// still sends, under one deadline, before it closes the record.
    fn pump_adapter(
        self: Arc<Server>,
        id: &str,
        harness: &str,
        p: Arc<dyn adapters::Proc>,
        g: Arc<Grid>,
    ) {
        let Some(rx) = p.take_events() else {
            return;
        };
        let mut grid_closed = false;
        let mut write = |ev: &adapters::Ev| {
            if grid_closed {
                return;
            }
            if write_transcript(&g, ev).is_err() {
                grid_closed = true;
                eprintln!(
                    "coppice: pane {id}: its grid is closed, no longer rendering its headless transcript (state keeps flowing)"
                );
            }
        };
        let mut saw_end = false;
        let mut end_detail = String::new();
        for ev in rx.iter() {
            if ev.kind == adapters::Kind::Child {
                if !ev.child.is_empty() {
                    self.report_child(id, &ev.child, &ev.state, &ev.text);
                }
                continue;
            }
            write(&ev);
            if ev.kind == adapters::Kind::End {
                saw_end = true;
                end_detail = super::agents::cut(&ev.detail, state::DETAIL_MAX);
                break;
            }
            let st = state_of(&ev);
            let mut e = Event {
                v: 1,
                ts: Server::now_seconds(),
                session_id: id.into(),
                harness: harness.into(),
                pane: Some(id.into()),
                state: st.into(),
                source: state::SRC_HEADLESS.into(),
                detail: super::agents::cut(&ev.detail, state::DETAIL_MAX),
                ..Default::default()
            };
            if st == state::STATE_BLOCKED {
                e.ask = ev.ask.clone();
                if p.answerer() {
                    if let Some(a) = e.ask.as_mut() {
                        a.holder = "harness".into();
                    }
                }
            }
            if let Some(sid) = p.session_id() {
                e.harness_session_id = Some(sid.clone());
                if !self.is_closed() {
                    if let Some(rec) = self.tree.pane(id) {
                        if rec.harness_session_id != sid {
                            let _ = self.update_pane(id, |x| {
                                x.harness_session_id = sid.clone();
                                x.fork_pending = false;
                            });
                        }
                    }
                }
            }
            self.apply_state(id, e);
        }
        let mut detail = "adapter stream ended".to_string();
        if saw_end {
            p.stop();
            let deadline = Instant::now() + STOP_DRAIN_WAIT;
            while let Some(left) = deadline.checked_duration_since(Instant::now()) {
                match rx.recv_timeout(left) {
                    Ok(ev) => write(&ev),
                    Err(_) => break,
                }
            }
            detail = end_detail;
        }
        if self.is_closed() {
            return;
        }
        let _ = self.close_pane(id, None);
        self.apply_state(
            id,
            Event {
                v: 1,
                ts: Server::now_seconds(),
                session_id: id.into(),
                harness: harness.into(),
                pane: Some(id.into()),
                state: state::STATE_DONE.into(),
                source: state::SRC_HEADLESS.into(),
                detail,
                ..Default::default()
            },
        );
        if self.tree.pane(id).is_none() {
            self.states.forget(id);
        }
    }

    /// Applies one process fact: working when the grid took bytes within
    /// PROCESS_QUIET, else idle, and only when the fact changed. The
    /// proc_state lock is held while the fact is applied, so the tick and
    /// a read's refresh never apply two facts out of order.
    pub(super) fn process_tick(self: &Arc<Server>, id: &str, lp: &Arc<LivePane>) {
        let mut ps = lp.proc_state.lock().unwrap_or_else(|e| e.into_inner());
        let now = Server::now_seconds()
            + self.clock_skew.load(std::sync::atomic::Ordering::SeqCst) as f64 / 1e9;
        let last = lp.grid.last_write();
        let (st, detail) = match last {
            None => (state::STATE_IDLE, "no output yet"),
            Some(ns) if now - (ns as f64 / 1e9) < PROCESS_QUIET => {
                (state::STATE_WORKING, "output in the last 5 s")
            }
            Some(_) => (state::STATE_IDLE, "no output for 5 s"),
        };
        if ps.state == st {
            return;
        }
        if st == state::STATE_WORKING {
            // A short redraw of a quiet pane is no work while a warden idle
            // stands (CP-R-56): the warden reports every turn, so output that
            // no turn announced and that stops soon is a clock or a status
            // line. The fact waits until the burst has gone on for
            // PROCESS_SUSTAIN from its first write, which the grid marks.
            let last = last.unwrap_or(0);
            let first = lp.grid.burst_start().unwrap_or(last);
            let warden_idle = lp.warden_idle_since.load(std::sync::atomic::Ordering::SeqCst) != 0;
            if warden_idle && ((last - first) as f64 / 1e9) < PROCESS_SUSTAIN {
                return;
            }
        }
        if st == state::STATE_IDLE
            && ps.state.is_empty()
            && lp.warden_idle_since.load(std::sync::atomic::Ordering::SeqCst) != 0
        {
            // The process source has published nothing yet, so this idle
            // changes nothing anyone saw. A hook idle that stands says
            // more, so it is not replaced: whether the hook or the first
            // look came first, or a held draw came between, no longer
            // decides the source.
            ps.state = st.to_string();
            return;
        }
        ps.state = st.to_string();
        self.apply_state(
            id,
            Event {
                v: 1,
                ts: Server::now_seconds(),
                session_id: id.into(),
                harness: lp.harness.clone(),
                pane: Some(id.into()),
                state: st.into(),
                source: state::SRC_PROCESS.into(),
                detail: detail.into(),
                ..Default::default()
            },
        );
    }

    /// Brings the process fact of each live pty pane named, or of every one
    /// when none is named, up to date before a read reports or waits on a
    /// state (CP-R-50). The fact is then a function of the last write and
    /// the read's own clock. Without it a read saw the fact of the last 1 s
    /// tick, so "no output yet" could follow output already on the screen.
    /// A pane whose process ended is left to watch_exit's done.
    pub(super) fn refresh_process(self: &Arc<Server>, ids: &[String]) {
        if self.is_closed() {
            return;
        }
        let all: Vec<String>;
        let ids = if ids.is_empty() {
            all = self
                .tree
                .panes()
                .into_iter()
                .filter(|p| !p.closed)
                .map(|p| p.id)
                .collect();
            &all[..]
        } else {
            ids
        };
        for id in ids {
            let Some(lp) = self.live(id) else { continue };
            match &lp.pty {
                Some(p) if !p.done.is_set() => self.process_tick(id, &lp),
                _ => {}
            }
        }
    }

    fn run_process_ticks(self: Arc<Server>, id: &str, lp: Arc<LivePane>) {
        loop {
            if lp.tick_stop.wait(Some(PROCESS_TICK_EVERY)) {
                return;
            }
            if lp.pty.as_ref().is_some_and(|p| p.done.is_set()) || self.is_closed() {
                return;
            }
            self.process_tick(id, &lp);
        }
    }

    /// Turns a process exit into the done only the server can produce.
    fn watch_exit(self: Arc<Server>, id: &str, p: Arc<Pty>) {
        p.done.wait(None);
        p.drained.wait(Some(DRAIN_WAIT));
        if self.is_closed() {
            return;
        }
        let code = p.exit_code().unwrap_or(0);
        let _ = self.close_pane(id, Some(code));
        let _ = self.update_pane(id, |r| {
            r.ended_by = "exit".to_string();
        });
        let harness = match self.tree.pane(id) {
            Some(r) if !r.harness.is_empty() => r.harness,
            _ => "shell".into(),
        };
        self.apply_state(
            id,
            Event {
                v: 1,
                ts: Server::now_seconds(),
                session_id: id.into(),
                harness,
                pane: Some(id.into()),
                state: state::STATE_DONE.into(),
                source: state::SRC_PROCESS.into(),
                detail: format!("exit={code}"),
                ..Default::default()
            },
        );
        if self.tree.pane(id).is_none() {
            self.states.forget(id);
        }
    }

    fn handle_pane_list(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let (keep, path) = match self.scope_of(r) {
            Ok(x) => x,
            Err(resp) => return resp,
        };
        let want_ended = r.bool("ended").unwrap_or(false);
        // last_ask is the end of an agent's own message, so it goes only where
        // pane.messages would: not to a pane, a plugin or a named web token.
        let with_ask = !c.token_named() && !c.role().no_allow;
        self.prune_facts();
        self.refresh_process(&[]);
        let mut matched: Vec<layout::Pane> = self
            .tree
            .panes()
            .into_iter()
            .filter(|p| keep.as_ref().is_none_or(|k| k.contains(&p.task_id)))
            .filter(|p| p.closed == want_ended)
            .collect();
        if want_ended {
            sort_ended_newest_first(&mut matched);
        }
        // The live list marks the pane the server tracks as the floor's
        // steward, so a client learns the steward's label from the floor.
        let steward = if !want_ended {
            let mut t = self.talk.lock().unwrap_or_else(|e| e.into_inner());
            self.tracked_steward(&mut t)
        } else {
            String::new()
        };
        let out: Vec<Value> = matched
            .iter()
            .map(|p| {
                let mut row = self.pane_list_row(p, with_ask);
                if !steward.is_empty() && p.id == steward {
                    if let Some(m) = row.as_object_mut() {
                        m.insert("steward".into(), json!(true));
                    }
                }
                row
            })
            .collect();
        let mut res = vec![("panes", Value::Array(out)), ("path", json!(path))];
        if !want_ended {
            if let Some(line) = self.unconfined_notice() {
                res.push(("unconfined", json!(line)));
            }
            if let Some(line) = self.sandbox_notice() {
                res.push(("unsandboxed", json!(line)));
            }
            res.push(("asleep", Value::Array(vec![])));
        }
        proto::ok_resp(&r.id, gojson::map(res))
    }

    pub(super) fn pane_list_row(&self, p: &layout::Pane, with_ask: bool) -> Value {
        let mut row: Vec<(&'static str, Value)> = vec![
            ("id", json!(p.id)),
            ("label", json!(p.label)),
            ("cwd", json!(p.cwd)),
            ("cmd", p.argv_value()),
            ("kind", json!(p.kind)),
            ("harness", json!(p.harness)),
            ("workspace", json!(p.workspace)),
            ("tab", json!(p.tab)),
            ("closed", json!(p.closed)),
            ("cols", json!(p.cols)),
            ("rows", json!(p.rows)),
        ];
        // A fitted pane runs at the phone's size while its record keeps the
        // owner's, so a live pane reports the size it has.
        if !p.closed {
            if let Some(lp) = self.live(&p.id) {
                let (c, r) = lp.grid.size();
                row[9].1 = json!(c);
                row[10].1 = json!(r);
            }
        }
        // The venture names the pane on the floor beside its label, and
        // groups it, in place of its folder's name.
        if let Some((name, dir)) = self.venture_of(&p.cwd) {
            row.push(("venture", json!(name)));
            row.push(("venture_dir", json!(dir)));
        }
        let mut st = (json!(state::STATE_UNKNOWN), Value::Null, json!(""));
        if p.closed {
            row.push(("ended_at", json!(p.ended_at)));
            row.push(("exit_code", json!(p.exit_code)));
            if !p.ended_by.is_empty() {
                row.push(("ended_by", json!(p.ended_by)));
            }
        }
        if !p.parent_pane.is_empty() {
            row.push(("parent_pane", json!(p.parent_pane)));
        }
        if self.pane_fenced(&p.id) {
            row.push(("fenced", json!(true)));
        }
        let (fenced_on, fence_rule, sandbox_on, sandbox_rule) = self.pane_confinement(p);
        row.push(("fence", json!(if fenced_on { "on" } else { "off" })));
        row.push(("fence_rule", json!(fence_rule)));
        row.push(("sandbox", json!(if sandbox_on { "on" } else { "off" })));
        row.push(("sandbox_rule", json!(sandbox_rule)));
        if !p.workspace_changed.is_empty() {
            row.push(("workspace_changed", json!(p.workspace_changed)));
        }
        if !p.task_id.is_empty() {
            row.push(("task", json!(p.task_id)));
        }
        let kids = self.children_of(&p.id);
        if !kids.is_empty() && !p.closed {
            row.push(("children", Value::Array(kids)));
        }
        let names = self.looking(&p.id);
        if !names.is_empty() {
            row.push(("looking", json!(names)));
        }
        if let Some(lp) = self.live(&p.id) {
            let last = lp
                .grid
                .last_write()
                .map(|ns| ns as f64 / 1e9)
                .unwrap_or_else(|| {
                    lp.started
                        .duration_since(UNIX_EPOCH)
                        .map(|d| d.as_nanos() as f64 / 1e9)
                        .unwrap_or(0.0)
                });
            row.push(("quiet_for", gojson::float(Server::now_seconds() - last)));
        }
        if let Some(eff) = self.effective_state(&p.id) {
            st = (json!(eff.state), json!(eff.source), json!(eff.detail));
            row.push(("ts", gojson::float(eff.ts)));
            row.push(("session_id", json!(eff.session_id)));
            if let Some(a) = &eff.ask {
                row.push(("ask", a.to_value()));
            }
            if eff.state == state::STATE_BLOCKED {
                if let Some(h) = self.held_for(&p.id) {
                    row.push(("held", h));
                }
            }
            if with_ask {
                if let Some(line) = self.last_ask_line(p, &eff.state) {
                    row.push(("last_ask", json!(line)));
                }
            }
        } else if p.closed {
            let detail = match p.exit_code {
                Some(c) => format!("exit={c}"),
                None => "ended before this server started".into(),
            };
            st = (
                json!(state::STATE_DONE),
                json!(state::SRC_PROCESS),
                json!(detail),
            );
            row.push(("ts", gojson::float(p.ended_at as f64)));
            row.push(("session_id", json!(p.id)));
        }
        row.push(("state", st.0));
        row.push(("source", st.1));
        row.push(("detail", st.2));
        self.add_facts(&mut row, p);
        gojson::map(row)
    }

    fn handle_send_text(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let Some(mut text) = r.str("text") else {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "pane.send_text needs text. Pass \"\" explicitly to send a bare Enter.",
            );
        };
        let lp = match self.live_pane(r) {
            Ok(lp) => lp,
            Err(resp) => return resp,
        };
        let id = r.s("pane");
        if c.view_only_on(&id) {
            return role::refuse_view_only(r, &id);
        }
        if super::ready::is_prompt_request(r) && self.checked(&id) {
            return self.prompt_reply(c, r, &id, &text);
        }
        if r.bool("enter").unwrap_or(true) {
            text.push('\r');
        }
        if !id.is_empty() {
            self.mark_input(&id, super::escalate::ends_line(&text));
        }
        if let Err(e) = lp.write(text.as_bytes()) {
            return proto::err_resp(&r.id, proto::ERR_INTERNAL, &e);
        }
        proto::ok_resp(&r.id, gojson::map(vec![("sent", json!(text.len()))]))
    }

    fn handle_send_keys(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let lp = match self.live_pane(r) {
            Ok(lp) => lp,
            Err(resp) => return resp,
        };
        let id = r.s("pane");
        if c.view_only_on(&id) {
            return role::refuse_view_only(r, &id);
        }
        let keys = match r.str_slice("keys") {
            Some(k) if !k.is_empty() => k,
            _ => {
                return proto::err_resp(
                    &r.id,
                    proto::ERR_BAD_REQUEST,
                    &format!("pane.send_keys needs keys. Known keys: {}", key_names()),
                )
            }
        };
        let mut out = String::new();
        for k in &keys {
            if let Some(seq) = named_key(&k.to_lowercase()) {
                out.push_str(&seq);
                continue;
            }
            if k.chars().count() == 1 {
                out.push_str(k);
                continue;
            }
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "key {} is not known. Known keys: {}",
                    sys::go_quote(k),
                    key_names()
                ),
            );
        }
        if !id.is_empty() {
            self.mark_input(&id, super::escalate::ends_line(&out));
        }
        if let Err(e) = lp.write(out.as_bytes()) {
            return proto::err_resp(&r.id, proto::ERR_INTERNAL, &e);
        }
        proto::ok_resp(&r.id, gojson::map(vec![("sent", json!(keys.len()))]))
    }

    fn handle_run(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let Some(line) = r.str("line") else {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "pane.run needs line. Pass the line to type.",
            );
        };
        let lp = match self.live_pane(r) {
            Ok(lp) => lp,
            Err(resp) => return resp,
        };
        let id = r.s("pane");
        if c.view_only_on(&id) {
            return role::refuse_view_only(r, &id);
        }
        if self.checked(&id) {
            return self.prompt_reply(c, r, &id, &line);
        }
        if !id.is_empty() {
            self.mark_input(&id, true);
        }
        if let Err(e) = lp.write(format!("{line}\r").as_bytes()) {
            return proto::err_resp(&r.id, proto::ERR_INTERNAL, &e);
        }
        proto::ok_resp(&r.id, gojson::map(vec![("sent", json!(line.len() + 1))]))
    }

    fn handle_read(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let id = r.s("pane");
        if id.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "this command needs pane. Run: coppice pane list",
            );
        }
        if self.tree.pane(&id).is_none() {
            return no_pane(r, &id);
        }
        let Some(lp) = self.live(&id) else {
            return pane_closed(r, &id);
        };
        let src = r.str("source").unwrap_or_else(|| "visible".into());
        match lp.grid.read(&src) {
            Ok(text) => proto::ok_resp(
                &r.id,
                gojson::map(vec![("text", json!(text)), ("source", json!(src))]),
            ),
            Err(e) if e == GRID_CLOSED => pane_closed(r, &id),
            Err(e) => proto::err_resp(&r.id, proto::ERR_BAD_REQUEST, &e),
        }
    }

    fn handle_resize(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let lp = match self.live_pane(r) {
            Ok(lp) => lp,
            Err(resp) => return resp,
        };
        let id = r.s("pane");
        if c.view_only_on(&id) {
            return role::refuse_view_only(r, &id);
        }
        let (cols, rows) = match (r.int("cols"), r.int("rows")) {
            (Some(c), Some(rw)) if c > 0 && rw > 0 => (c, rw),
            _ => {
                return proto::err_resp(
                    &r.id,
                    proto::ERR_BAD_REQUEST,
                    "pane.resize needs positive cols and rows.",
                )
            }
        };
        // A resize from any client ends a fit: the new size wins and is not
        // undone when the fitted client leaves. The fit lock stays held
        // through the resize, as in attach.
        let ended = {
            let mut fits = self.fits.lock().unwrap_or_else(|e| e.into_inner());
            let res = match &lp.pty {
                Some(p) => p.resize(cols, rows),
                None => lp.grid.resize(cols, rows),
            };
            if let Err(e) = res {
                return proto::err_resp(&r.id, proto::ERR_INTERNAL, &e);
            }
            // The fit ends only once the resize worked: a failed resize
            // leaves the fit, and its restore, as they were.
            // The fitted client hears presence and would refit at once,
            // undoing this resize, so it is marked to refuse that refit.
            let ended = self.end_fit_for_resize(&mut fits, &id);
            if let Some(info) = self.pane_info(&id) {
                let _ = self.set_record(&info.id, |x| {
                    x.cols = cols;
                    x.rows = rows;
                });
            }
            ended
        };
        // The record goes to disk after the fit lock is let go (CP-R-53).
        self.mark_layout_dirty();
        // A phone that fitted the agent hears that the fit is over: its
        // cached answer, fitted true, is no longer true.
        if ended {
            self.tell_presence(&id);
        }
        proto::ok_resp(
            &r.id,
            gojson::map(vec![("cols", json!(cols)), ("rows", json!(rows))]),
        )
    }

    fn handle_close(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let mut id = r.s("pane");
        if id.is_empty() {
            id = r.s("session");
        }
        let Some(rec) = self.tree.pane(&id) else {
            return no_pane(r, &id);
        };
        self.close_record(&rec);
        proto::ok_resp(
            &r.id,
            gojson::map(vec![("pane", json!(rec.id)), ("closed", json!(true))]),
        )
    }

    fn handle_wait_output(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let id = r.s("pane");
        let Some(rec) = self.tree.pane(&id) else {
            return no_pane(r, &id);
        };
        let contains = r.str("contains");
        let want_state = r.str("state");
        if contains.is_none() && want_state.is_none() {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "pane.wait_output needs contains or state.",
            );
        }
        let ms = r.int("timeout_ms").filter(|m| *m > 0).unwrap_or(30000);
        let deadline = Instant::now() + Duration::from_millis(ms as u64);
        while Instant::now() < deadline {
            if c.dead() {
                return proto::err_resp(
                    &r.id,
                    proto::ERR_TIMEOUT,
                    "client disconnected while waiting",
                );
            }
            let Some(lp) = self.live(&rec.id) else {
                return pane_closed(r, &rec.id);
            };
            if let Some(ws) = &want_state {
                self.refresh_process(std::slice::from_ref(&rec.id));
                if let Some(eff) = self.effective_state(&rec.id) {
                    if &eff.state == ws {
                        let closed = self.pane_info(&rec.id).map(|i| i.closed).unwrap_or(false);
                        return proto::ok_resp(
                            &r.id,
                            gojson::map(vec![
                                ("matched", json!("state")),
                                ("state", json!(eff.state)),
                                ("closed", json!(closed)),
                            ]),
                        );
                    }
                }
            }
            if let Some(want) = &contains {
                if let Ok(text) = lp.grid.read("recent") {
                    if text.contains(want.as_str()) {
                        return proto::ok_resp(
                            &r.id,
                            gojson::map(vec![("matched", json!("text"))]),
                        );
                    }
                }
            }
            thread::sleep(Duration::from_millis(50));
        }
        proto::err_resp(
            &r.id,
            proto::ERR_TIMEOUT,
            &format!(
                "pane {} did not match within {ms} ms. Run: coppice pane read {}",
                rec.id, rec.id
            ),
        )
    }

    /// pane.fork starts a new headless pane that continues the session of
    /// a live one. The parent's adapter must be able to fork and must have
    /// reported a session id of its own. The child copies the parent's
    /// harness, cwd, kind, env, argv, size, workspace and tab, borrows the
    /// parent's session id as its resume target, and carries fork_pending
    /// until its adapter names a session id of its own.
    fn handle_pane_fork(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        if self.is_closed() {
            return proto::err_resp(
                &r.id,
                proto::ERR_SERVER_CLOSED,
                "this server has closed. It cannot start a new pane.",
            );
        }
        let lp = match self.live_pane(r) {
            Ok(lp) => lp,
            Err(resp) => return resp,
        };
        let id = r.s("pane");
        let Some(info) = self.pane_info(&id) else {
            return pane_closed(r, &id);
        };
        let Some(proc) = lp
            .adapter
            .clone()
            .filter(|_| info.kind == layout::KIND_HEADLESS)
        else {
            return proto::err_resp(
                &r.id,
                proto::ERR_ADAPTER,
                "a pty pane cannot fork a session",
            );
        };
        let cannot = || {
            proto::err_resp(
                &r.id,
                proto::ERR_ADAPTER,
                &format!("{} cannot fork a session yet", info.harness),
            )
        };
        let Some(a) = adapters::get(&info.harness) else {
            return cannot();
        };
        let mut sid = proc.session_id().unwrap_or_default();
        if sid.is_empty() {
            sid = info.harness_session_id.clone();
        }
        // A pending fork's adapter may answer with the borrowed id, so the
        // flag is the check, not the id.
        let probe = a.fork_argv(&sid);
        if probe.is_none() {
            return cannot();
        }
        if sid.is_empty() || info.fork_pending {
            return proto::err_resp(
                &r.id,
                proto::ERR_ADAPTER,
                &format!(
                    "{} has not reported a session id yet, wait for the first turn",
                    info.harness
                ),
            );
        }
        if let Some(Err(e)) = probe {
            return proto::err_resp(&r.id, proto::ERR_ADAPTER, &e);
        }
        let mut label = clean_label(&r.s("label"));
        if label.is_empty() {
            label = clean_label(&format!("{} fork", info.label));
        }
        let created = self.tree.create_pane(
            &info.workspace,
            &info.tab,
            layout::Pane {
                label,
                cwd: info.cwd.clone(),
                env: info.env.clone(),
                argv: info.argv.clone(),
                kind: info.kind.clone(),
                harness: info.harness.clone(),
                cols: info.cols,
                rows: info.rows,
                harness_session_id: sid,
                parent_pane: id.clone(),
                fork_pending: true,
                fence: super::fence::fence_or(&info.fence, self.caller_fenced(&c.role())),
                started_at: unix_secs(),
                ..Default::default()
            },
        );
        let rec = match created {
            Ok(p) => p,
            Err(e @ LayoutError::NoWorkspace(_)) => {
                return proto::err_resp(&r.id, proto::ERR_NO_SUCH_WORKSPACE, &e.to_string())
            }
            Err(e) => return proto::err_resp(&r.id, proto::ERR_NO_SUCH_TAB, &e.to_string()),
        };
        if let Err(e) = self.start_pane(&rec) {
            let _ = self.tree.remove_pane(&rec.id);
            self.remove_live(&rec.id);
            self.states.forget(&rec.id);
            self.mark_layout_dirty();
            return proto::err_resp(&r.id, proto::ERR_SPAWN_FAILED, &e.msg);
        }
        self.mark_layout_dirty();
        proto::ok_resp(
            &r.id,
            gojson::map(vec![
                ("pane", json!(rec.id)),
                ("workspace", json!(rec.workspace)),
                ("tab", json!(rec.tab)),
                ("parent_pane", json!(id)),
            ]),
        )
    }

    fn handle_pane_rename(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let id = r.s("pane");
        if id.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "pane.rename needs pane. Run: coppice pane list",
            );
        }
        let given = r.str("label");
        let label = clean_label(&given.clone().unwrap_or_default());
        if given.is_none() || label.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "pane.rename needs label, at least one character. A blank label is refused, not cleared.",
            );
        }
        let Some(cur) = self.tree.pane(&id) else {
            return no_pane(r, &id);
        };
        if role_or_operator(Some(c)).no_allow {
            if is_steward_label(&label) {
                return proto::err_resp(
                    &r.id,
                    proto::ERR_UNAUTHORIZED,
                    role::STEWARD_LABEL_REFUSAL,
                );
            }
            if label != cur.label && self.live_label_taken(&label) {
                return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, role::LABEL_TAKEN_REFUSAL);
            }
        }
        if let Err(e) = self.update_pane(&id, |p| p.label = label.clone()) {
            return proto::err_resp(&r.id, proto::ERR_NO_SUCH_PANE, &e.to_string());
        }
        proto::ok_resp(
            &r.id,
            gojson::map(vec![("pane", json!(id)), ("label", json!(label))]),
        )
    }
}

/// Why a pane did not start, and whether that is the caller's mistake
/// (bad_request) or a spawn that failed (spawn_failed).
pub struct StartError {
    pub bad: bool,
    pub msg: String,
}

impl StartError {
    fn bad(msg: String) -> StartError {
        StartError { bad: true, msg }
    }
    fn spawn(msg: String) -> StartError {
        StartError { bad: false, msg }
    }
    pub fn code(&self) -> &'static str {
        if self.bad {
            proto::ERR_BAD_REQUEST
        } else {
            proto::ERR_SPAWN_FAILED
        }
    }
}

/// One adapter event as a grid row. Every row ends at column zero.
fn write_transcript(g: &Grid, ev: &adapters::Ev) -> Result<(), String> {
    use adapters::Kind;
    let mut line = match ev.kind {
        Kind::Text => ev.text.clone(),
        Kind::Tool => format!("\x1b[36m{}\x1b[0m {}", ev.tool, ev.detail),
        Kind::State => {
            let mut l = format!("\x1b[33m[{}]\x1b[0m {}", ev.state, ev.detail);
            if let Some(a) = &ev.ask {
                l.push_str(&format!(" {}: {}", a.tool, a.summary));
            }
            l
        }
        Kind::End => format!("\x1b[32m[end]\x1b[0m {}", ev.detail),
        Kind::Error => format!("\x1b[31m[error]\x1b[0m {}", ev.detail),
        Kind::Child => format!("[child] {}", ev.detail),
    };
    line = line.trim_end_matches('\n').replace('\n', "\r\n");
    line.push_str("\r\n");
    g.write(line.as_bytes()).map(|_| ())
}

/// The state a headless event implies. A broken stream is unknown, never
/// idle.
fn state_of(ev: &adapters::Ev) -> &str {
    use adapters::Kind;
    match ev.kind {
        Kind::Text | Kind::Tool => state::STATE_WORKING,
        Kind::State if ev.state.is_empty() => state::STATE_UNKNOWN,
        Kind::State => &ev.state,
        Kind::End if ev.state.is_empty() => state::STATE_DONE,
        Kind::End => &ev.state,
        _ => state::STATE_UNKNOWN,
    }
}

/// Ended records newest first, by end time, then id.
fn sort_ended_newest_first(panes: &mut [layout::Pane]) {
    panes.sort_by(|a, b| b.ended_at.cmp(&a.ended_at).then_with(|| b.id.cmp(&a.id)));
}

/// Builds model and initial prompt arguments for a long-running lead pane
/// according to the target harness CLI contract.
fn lead_extra_args(
    harness: &str,
    command: &str,
    base_args: &[String],
    model: &str,
    brief: &str,
) -> Vec<String> {
    let kind = super::steward_standing::harness_kind(harness, command);
    let mut extra = Vec::new();
    match kind.as_str() {
        "hermes" => {
            if base_args.first().map(String::as_str) != Some("chat") {
                extra.push("chat".to_string());
            }
            if !model.is_empty() {
                extra.push("--model".to_string());
                extra.push(model.to_string());
            }
            extra.push("-q".to_string());
            extra.push(brief.to_string());
        }
        "opencode" => {
            if !model.is_empty() {
                extra.push("--model".to_string());
                extra.push(model.to_string());
            }
            extra.push("--prompt".to_string());
            extra.push(brief.to_string());
        }
        "agy" => {
            if !model.is_empty() {
                extra.push("--model".to_string());
                extra.push(model.to_string());
            }
            extra.push("--prompt-interactive".to_string());
            extra.push(brief.to_string());
        }
        "gemini" => {
            if !model.is_empty() {
                extra.push("--model".to_string());
                extra.push(model.to_string());
            }
            extra.push("-i".to_string());
            extra.push(brief.to_string());
        }
        _ => {
            if !model.is_empty() {
                extra.push("--model".to_string());
                extra.push(model.to_string());
            }
            extra.push(brief.to_string());
        }
    }
    extra
}

impl Server {
    /// Resolves the configured harness for a long-running lead in priority
    /// order: explicit override -> [steward] lead_harness -> server
    /// StewardConfig.lead_harness -> [steward] harness -> server
    /// StewardConfig.harness -> top-level default -> first configured harness.
    fn resolve_lead_harness(&self, override_h: &str) -> Result<(String, config::Harness), String> {
        let cfg = match config::load() {
            Ok(Some(c)) => c,
            Ok(None) => {
                return Err(format!(
                    "no harness configured in {} for a long-running agent. Run coppice open HARNESS once to set one.",
                    config::path().display()
                ));
            }
            Err(e) => {
                return Err(format!(
                    "cannot read {} to start a long-running agent: {e}",
                    config::path().display()
                ));
            }
        };
        let mut chosen = override_h.trim().to_string();
        if chosen.is_empty() {
            chosen = cfg.steward.lead_harness.trim().to_string();
        }
        if chosen.is_empty() {
            chosen = self.cfg.steward.lead_harness.trim().to_string();
        }
        if chosen.is_empty() {
            chosen = cfg.steward.harness.trim().to_string();
        }
        if chosen.is_empty() {
            chosen = self.cfg.steward.harness.trim().to_string();
        }
        if chosen.is_empty() {
            chosen = cfg.lead_harness("").unwrap_or_default();
        }
        if chosen.is_empty() {
            return Err(format!(
                "no harness configured in {} for a long-running agent. Run coppice open HARNESS once, or set [steward] lead_harness.",
                config::path().display()
            ));
        }
        let Some(h) = cfg.harness.get(&chosen).filter(|h| !h.command.is_empty()).cloned() else {
            return Err(format!(
                "long-running agent harness {} is not configured in {}. Add [harness.{chosen}] with command = {}, or pick another harness.",
                crate::sys::go_quote(&chosen),
                config::path().display(),
                crate::sys::go_quote(&chosen),
            ));
        };
        Ok((chosen, h))
    }

    /// Starts a long-running agent for the steward (round 8b; the Go
    /// spawnLead): a pane on the resolved harness in the project with the
    /// brief as its first prompt and the branch in its env.
    pub(super) fn spawn_lead(
        self: &Arc<Server>,
        dir: &str,
        branch: &str,
        brief: &str,
        model: &str,
        harness: &str,
    ) -> Result<String, String> {
        if self.is_closed() {
            return Err("the server is closing".into());
        }
        let (chosen, h) = self.resolve_lead_harness(harness)?;
        let base_args = h.args();
        let extra = lead_extra_args(&chosen, &h.command, base_args, model, brief);
        let mut argv = vec![h.command.clone()];
        argv.extend(base_args.iter().cloned());
        argv.extend(extra.iter().cloned());
        self.start_lead_with_harness(dir, branch, &chosen, argv, extra)
    }

    /// spawn_lead with the argv (the program and its base args) in hand for
    /// tests: appends brief and starts the lead pane.
    #[cfg(test)]
    pub(super) fn start_lead(
        self: &Arc<Server>,
        dir: &str,
        branch: &str,
        brief: &str,
        mut argv: Vec<String>,
    ) -> Result<String, String> {
        let extra = vec![brief.to_string()];
        argv.push(brief.to_string());
        self.start_lead_with_harness(dir, branch, "claude", argv, extra)
    }

    fn start_lead_with_harness(
        self: &Arc<Server>,
        dir: &str,
        branch: &str,
        harness: &str,
        argv: Vec<String>,
        extra: Vec<String>,
    ) -> Result<String, String> {
        // A lead runs in a worktree of its own, so its project session dir
        // is separate from the owner's (F1). A project that is not a git repo
        // runs the lead in the project itself, and the answer says so.
        let (cwd, where_) = self.lead_worktree(dir, branch)?;
        // The lead's folder is its branch's: every chat in it, including any
        // sub-runs started by the lead, belongs to the branch (F3). It makes
        // the branch, or opens a closed one again (H6), and it refuses a
        // folder that nests with another branch's: a chat has one branch.
        pando::branch::set_branch_folder(&self.branch_store_dir(), branch, &cwd)
            .map_err(|e| format!("the lead for branch {branch} does not start: {e}"))?;
        let g = self.label_mu.lock().unwrap_or_else(|e| e.into_inner());
        let mut label = clean_label(&format!("{branch}-lead"));
        let mut k = 2;
        while self.live_label_taken(&label) {
            label = clean_label(&format!("{branch}-lead-{k}"));
            k += 1;
        }
        let (ws_id, tab_id) = self.place_for(&Request::default(), &cwd)?;
        let mut env = std::collections::BTreeMap::new();
        super::panes_pando::lead_env(&mut env, branch);
        let created = self.tree.create_pane(
            &ws_id,
            &tab_id,
            layout::Pane {
                label,
                cwd: cwd.clone(),
                argv: Some(argv),
                env,
                kind: layout::KIND_PTY.into(),
                harness: harness.into(),
                cols: 120,
                rows: 40,
                extra_args: extra,
                started_at: unix_secs(),
                ..Default::default()
            },
        );
        drop(g);
        let rec = created.map_err(|e| e.to_string())?;
        if let Err(e) = self.start_pane(&rec) {
            let _ = self.tree.remove_pane(&rec.id);
            self.remove_live(&rec.id);
            self.states.forget(&rec.id);
            self.mark_layout_dirty();
            return Err(e.msg);
        }
        self.mark_layout_dirty();
        Ok(format!(
            "started a long-running agent ({harness}) in pane {} ({}), {where_}. Its chat is the branch {branch}: recall finds it, and zoom with branch={} reads it.",
            rec.id,
            rec.label,
            sys::go_quote(branch)
        ))
    }
}
