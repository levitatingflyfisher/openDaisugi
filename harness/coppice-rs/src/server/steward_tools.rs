//! The pane steward's seven tools are served on a standing socket
//! (steward_standing.rs). The harness starts an MCP server (coppice steward
//! tools --sock S) that relays each call to S, and nothing else. The
//! listener lives in the steward's log dir (0700), takes only the seven
//! verbs, and checks SO_PEERCRED: the peer must descend from the pane
//! steward's process, so a worker of the same user cannot call them. The
//! public socket and its role rule are not involved. The twin of Go's
//! steward_tools.go.

use std::io::{BufRead, BufReader, Read, Write};
use std::os::unix::fs::{FileTypeExt, PermissionsExt};
use std::os::unix::net::{UnixListener, UnixStream};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
#[cfg(test)]
use std::sync::Mutex;
use std::sync::{Arc, Weak};
use std::thread;
use std::time::Duration;

use serde_json::{Map, Value};

use super::steward_table::{StewardTable, WaitGroup};
use super::Server;
use crate::steward::tools::{ToolRequest, ToolResponse, MAX_TOOL_LINE, TOOL_NAMES};

/// The refusal a peer outside the pane steward's process tree gets.
pub const TOOLS_REFUSAL: &str =
    "refused: this socket serves the tools of the pane steward, to that steward's own process only.";

/// The refusal of a spawn that asks for background: the pools that ran
/// such jobs were cut with chat mode.
pub const BACKGROUND_REFUSAL: &str = "a background job ran on a worker pool, and the pools were cut with the steward's chat mode. Spawn it without background";

/// The pane steward's tool socket.
pub struct ToolSocket {
    s: Weak<Server>,
    fc: Arc<StewardTable>,
    path: PathBuf,
    /// Names the root pid at each call: the pane steward, which can
    /// change.
    root_fn: Box<dyn Fn() -> i32 + Send + Sync>,
    closed: AtomicBool,
    /// The listener, shut down by close to end the accept loop.
    ln: Arc<UnixListener>,
    /// Set when the accept loop has returned.
    accepting_done: crate::pane::Flag,
    /// The calls in flight.
    wg: Arc<WaitGroup>,
    /// When set, runs a tool in place of `call`. A test uses it to hold a
    /// call open.
    #[cfg(test)]
    #[allow(clippy::type_complexity)]
    pub call_fn: Mutex<Option<Arc<dyn Fn(&ToolRequest) -> Result<String, String> + Send + Sync>>>,
}

/// How long close waits for a call in flight: the 30 s read deadline of a
/// call, and a little more.
const CLOSE_WAIT: Duration = Duration::from_secs(32);

impl ToolSocket {
    /// The socket the tool relay dials.
    pub fn path(&self) -> &Path {
        &self.path
    }

    /// Stops serving and removes the socket. A call in flight finishes.
    pub fn close(&self) {
        if self.closed.swap(true, Ordering::SeqCst) {
            return;
        }
        // Shutting the listener down wakes the accept loop at once: it sees
        // closed and returns. No connection is needed, so close never
        // waits on a peer.
        use std::os::unix::io::AsRawFd;
        // SAFETY: the listener is alive while self holds it.
        unsafe { libc::shutdown(self.ln.as_raw_fd(), libc::SHUT_RDWR) };
        self.accepting_done.wait(Some(Duration::from_secs(2)));
        self.wg.wait(CLOSE_WAIT);
        let _ = std::fs::remove_file(&self.path);
    }

    /// Whether the peer may call: the same uid as this process, and a pid
    /// that is the pane steward's or lies below it. The steward is running
    /// or is not. Anything that cannot be read is refused.
    fn allowed(&self, conn: &UnixStream) -> bool {
        peer_ok(crate::sys::peer_cred(conn), (self.root_fn)(), crate::sys::getuid())
    }

    fn handle(&self, mut conn: UnixStream) {
        if !self.allowed(&conn) {
            let _ = write_response(&mut conn, &ToolResponse::err(TOOLS_REFUSAL));
            // The client has sent or is sending its request line. A close with
            // that line unread resets the connection, and the client can lose
            // the refusal or fail its write. Reading the line first lets the
            // refusal arrive every time.
            let _ = conn.set_read_timeout(Some(Duration::from_secs(2)));
            let mut line = Vec::new();
            let _ = BufReader::new((&conn).take(MAX_TOOL_LINE as u64 + 1)).read_until(b'\n', &mut line);
            return;
        }
        let _ = conn.set_read_timeout(Some(Duration::from_secs(30)));
        let mut line = Vec::new();
        let mut r = BufReader::with_capacity(64 * 1024, (&conn).take(MAX_TOOL_LINE as u64 + 1));
        let _ = r.read_until(b'\n', &mut line);
        if line.is_empty() {
            return;
        }
        let Ok(req) = ToolRequest::decode(line.trim_ascii()) else {
            let _ = write_response(&mut conn, &ToolResponse::err("the request is not JSON"));
            return;
        };
        // The hook is cloned out of its lock, so calls on one socket run at
        // the same time, as in Go.
        #[cfg(test)]
        let res = {
            let hook = self.call_fn.lock().unwrap_or_else(|e| e.into_inner()).clone();
            match hook {
                Some(f) => f(&req),
                None => self.call(&req),
            }
        };
        #[cfg(not(test))]
        let res = self.call(&req);
        let _ = match res {
            Err(e) => write_response(&mut conn, &ToolResponse::err(e)),
            Ok(t) => write_response(
                &mut conn,
                &ToolResponse {
                    ok: true,
                    result: t,
                    error: String::new(),
                },
            ),
        };
    }

    /// Runs one of the seven verbs. Any other tool is refused. zoom, date,
    /// recall and view read the steward's store (store_tool).
    fn call(&self, req: &ToolRequest) -> Result<String, String> {
        let Some(s) = self.s.upgrade() else {
            return Err("this server has closed".into());
        };
        let a = &req.args;
        match req.tool.as_str() {
            "zoom" | "date" | "recall" | "view" => s.store_tool(&req.tool, a),
            "spawn" => {
                let project = str_arg(a, "project", true)?;
                let brief = str_arg(a, "brief", true)?;
                let profile = str_arg(a, "profile", false)?;
                let model = str_arg(a, "model", false)?;
                match a.get("background") {
                    None | Some(Value::Bool(false)) => {}
                    Some(Value::Bool(true)) => return Err(BACKGROUND_REFUSAL.into()),
                    Some(_) => return Err("background must be true or false".into()),
                }
                let mut br = super::steward_work::BranchSpec::default();
                if a.contains_key("attempts") {
                    let n = int_arg(a, "attempts")?;
                    br.attempts = n.clamp(-(1 << 20), 1 << 20);
                }
                br.why = str_arg(a, "why", false)?;
                if br.attempts == 0 && !br.why.is_empty() {
                    return Err("why goes with attempts".into());
                }
                let mut ps = super::steward_work::PandoSpawn {
                    branch: str_arg(a, "branch", false)?,
                    long: false,
                    harness: str_arg(a, "harness", false)?,
                };
                match a.get("long_running") {
                    None => {}
                    Some(Value::Bool(b)) => ps.long = *b,
                    Some(_) => return Err("long_running must be true or false".into()),
                }
                s.tool_spawn_full(&self.fc, &project, &brief, &profile, &model, &br, &ps)
            }
            "reply" => {
                let label = str_arg(a, "label", true)?;
                let text = str_arg(a, "text", true)?;
                s.tool_reply(&self.fc, &label, &text)
            }
            "status" => {
                s.load_workers(&self.fc);
                Ok(s.tool_status_with_cards(&s.work_dir(&self.fc)))
            }
            _ => {
                let mut names = TOOL_NAMES.to_vec();
                names.sort();
                Err(format!(
                    "no tool named {}. The tools are {}",
                    crate::sys::go_quote(&req.tool),
                    names.join(", ")
                ))
            }
        }
    }
}

/// The peer rule of a tool socket: credentials that read, the uid of this
/// process, and a pid that is the root or lies below it. A root that is not
/// set, credentials that cannot be read, another uid, or a pid outside the
/// tree is refused.
pub fn peer_ok(cred: Option<(i32, u32, u32)>, root: i32, me: u32) -> bool {
    if root <= 1 {
        return false;
    }
    let Some((pid, uid, _)) = cred else {
        return false;
    };
    if uid != me || pid <= 0 {
        return false;
    }
    descends(pid, root)
}

/// Whether pid is root or lies below it in the process tree.
pub fn descends(pid: i32, root: i32) -> bool {
    let mut pid = pid;
    let mut i = 0;
    while i < 64 && pid > 1 {
        if pid == root {
            return true;
        }
        match crate::sys::proc_stat(pid) {
            Ok((ppid, _)) => pid = ppid,
            Err(_) => return false,
        }
        i += 1;
    }
    pid == root && root > 1
}

/// Writes one reply.
fn write_response(conn: &mut UnixStream, r: &ToolResponse) -> std::io::Result<()> {
    let _ = conn.set_write_timeout(Some(Duration::from_secs(30)));
    conn.write_all(format!("{}\n", r.encode()).as_bytes())
}

/// A whole-number argument. JSON numbers read as Go's float64: 1.0 and 1e2
/// are whole numbers, and one past 2^53 is refused.
pub fn int_arg(args: &Map<String, Value>, name: &str) -> Result<i64, String> {
    let Some(v) = args.get(name) else {
        return Err(format!("{name} is missing"));
    };
    let f = match v {
        Value::Number(n) => n.as_f64(),
        _ => None,
    };
    match f {
        Some(f) if f == f.trunc() && f.abs() <= (1u64 << 53) as f64 => Ok(f as i64),
        _ => Err(format!("{name} must be a whole number")),
    }
}

/// A text argument; missing or null is "" unless need.
pub fn str_arg(args: &Map<String, Value>, name: &str, need: bool) -> Result<String, String> {
    match args.get(name) {
        None | Some(Value::Null) => {
            if need {
                Err(format!("{name} is missing"))
            } else {
                Ok(String::new())
            }
        }
        Some(Value::String(s)) => Ok(s.clone()),
        Some(_) => Err(format!("{name} must be text")),
    }
}

/// What the memory tools answer before the steward's store has a message.
pub const STANDING_NO_STORE: &str =
    "The steward's store holds no messages yet, so there is nothing here to open.";

impl Server {
    /// Answers zoom, date, recall and view over the steward's store,
    /// read-only, the way the pando MCP server does: no lock is taken, and
    /// the pane steward's hook keeps logging. The steward is above every
    /// branch, so recall searches them all and each hit names its branch.
    /// The twin of Go's storeTool.
    pub(super) fn store_tool(&self, tool: &str, args: &Map<String, Value>) -> Result<String, String> {
        let dir = self.steward_store_dir();
        match pando::chat::Chat::open_read_only(&dir) {
            Ok(c) if c.count() > 0 => {}
            _ => return Ok(STANDING_NO_STORE.into()),
        }
        let sc = pando::branch::Scope {
            store: dir.clone(),
            dir,
            ..Default::default()
        };
        match tool {
            "zoom" => pando::mcp::tool_zoom_scope(&sc, args),
            "date" => pando::mcp::tool_date_scope(&sc, args),
            "recall" => pando::mcp::tool_recall_scope(&sc, args, pando::lexical::vector),
            _ => pando::mcp::tool_view_scope(&sc),
        }
    }

    /// Listens at path, 0600, and serves the seven verbs. A stale socket
    /// file of an earlier run is removed; anything else at that name is an
    /// error.
    pub fn listen_tools(
        self: &Arc<Server>,
        fc: &Arc<StewardTable>,
        path: &Path,
        root_fn: Box<dyn Fn() -> i32 + Send + Sync>,
    ) -> Result<Arc<ToolSocket>, String> {
        if let Ok(m) = std::fs::symlink_metadata(path) {
            if !m.file_type().is_socket() {
                return Err(format!("{} is not a socket. Move it away", path.display()));
            }
            std::fs::remove_file(path).map_err(|e| crate::sys::go_path_err("remove", path, &e))?;
        }
        let ln = UnixListener::bind(path).map_err(|e| {
            format!(
                "listen unix {}: {}",
                path.display(),
                crate::sys::go_errno_text(&e)
            )
        })?;
        if let Err(e) = std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o600)) {
            drop(ln);
            let _ = std::fs::remove_file(path);
            return Err(crate::sys::go_path_err("chmod", path, &e));
        }
        let wg = Arc::new(WaitGroup::default());
        let ln = Arc::new(ln);
        let ts = Arc::new(ToolSocket {
            s: Arc::downgrade(self),
            fc: fc.clone(),
            path: path.to_path_buf(),
            root_fn,
            closed: AtomicBool::new(false),
            ln: ln.clone(),
            accepting_done: crate::pane::Flag::default(),
            wg: wg.clone(),
            #[cfg(test)]
            call_fn: Mutex::new(None),
        });
        let t = ts.clone();
        thread::spawn(move || {
            for conn in ln.incoming() {
                if t.closed.load(Ordering::SeqCst) {
                    break;
                }
                let Ok(conn) = conn else {
                    thread::sleep(Duration::from_millis(10));
                    continue;
                };
                t.wg.add();
                let t2 = t.clone();
                thread::spawn(move || {
                    t2.handle(conn);
                    t2.wg.done();
                });
            }
            t.accepting_done.set();
        });
        Ok(ts)
    }
}
