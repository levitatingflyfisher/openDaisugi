//! The pane steward's worker table and the helpers its tools share: the
//! [steward] table as the server uses it, the steward's dirs, and the one
//! way the server runs a command for the steward. The steward is a harness
//! pane; chat mode was cut. The twin of Go's steward_table.go.

use std::io::{Read, Write};
use std::os::unix::io::FromRawFd;
use std::os::unix::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::mpsc;
use std::sync::{Arc, Condvar, Mutex};
use std::thread;
use std::time::{Duration, SystemTime};

use serde_json::json;

use super::Server;
use crate::config;
use crate::gojson;
use crate::steward::chat as fchat;
use crate::steward::ctx::Ctx;

/// A clock for the steward's workers; None is the system clock. A test
/// sets one.
#[derive(Clone, Default)]
pub struct StewardClock(pub Option<fchat::Clock>);

impl std::fmt::Debug for StewardClock {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(if self.0.is_some() {
            "test clock"
        } else {
            "system clock"
        })
    }
}

/// The [steward] table as the server uses it.
#[derive(Clone, Debug, Default)]
pub struct StewardConfig {
    /// When set, the steward's log dir: its worker table, its work dir and
    /// its tool socket. Empty means the rule the coppice steward command
    /// reads by.
    pub log_dir: String,
    /// Names the Pando R2 store the branches of long-running agents live
    /// in: <data home>/pando/<store>. Empty means work.
    pub store: String,
    /// The steward's working dir from [steward] dir; empty means the
    /// default (Server::default_steward_dir).
    pub dir: String,
    /// [steward] harness when set.
    pub harness: String,
    /// [steward] lead_harness when set.
    pub lead_harness: String,
    /// When set, the store's dir itself (a test sets it). Else a set
    /// log_dir holds the store too; else the store is pando/<store> under
    /// the data home.
    pub store_dir: String,
    /// Why the [steward] table did not read, or "". The server says so in
    /// a note and runs the steward as a pane.
    pub problem: String,
    /// The clock of the workers and their questions.
    pub clock: StewardClock,
    /// The daisugi the workers run; empty means $COPPICE_DAISUGI_BIN, else
    /// the plain name. A test sets it; a test never lets it fall back to the
    /// real one.
    pub daisugi_bin: String,
    /// The command that runs `coppice steward` (the MCP relay); empty means
    /// this executable. A test sets it.
    pub self_cmd: Vec<String>,
}

impl StewardConfig {
    /// The server's view of settings read from coppice.toml.
    pub fn of(s: &config::StewardSettings) -> StewardConfig {
        StewardConfig {
            store: s.store.clone(),
            dir: s.dir.clone(),
            harness: s.harness.clone(),
            lead_harness: s.lead_harness.clone(),
            ..Default::default()
        }
    }

    /// The table with its defaults filled in.
    pub fn fill(&mut self) {
        if self.store.is_empty() {
            self.store = pando::store::DEFAULT_STORE.into();
        }
    }
}

/// What coppice.toml's [steward] table asks of the server. A file that does
/// not read, or a value that is not allowed, leaves the steward's defaults
/// and says why in a note: the floor always starts.
pub fn steward_config() -> StewardConfig {
    let cfg = match config::load() {
        Err(e) => {
            return StewardConfig {
                problem: format!(
                    "The steward runs with its defaults: {} does not read ({e}). Fix the file, then start the coppice server again.",
                    config::path().display()
                ),
                ..Default::default()
            }
        }
        Ok(c) => c.unwrap_or_default(),
    };
    match cfg.steward_settings() {
        Ok(s) => StewardConfig::of(&s),
        Err(e) => StewardConfig {
            problem: format!("The steward runs with its defaults: {e}."),
            ..Default::default()
        },
    }
}

/// The pane steward's worker table and work dir. The standing socket's
/// spawn, status and reply work on it.
pub struct StewardTable {
    pub dir: PathBuf,
    /// When set, takes a worker's report in place of the pane steward. A
    /// test sets it.
    #[allow(clippy::type_complexity)]
    pub report: Option<Box<dyn Fn(&str) + Send + Sync>>,
}

impl StewardTable {
    /// The table in dir, whose workers report to the pane steward.
    pub fn new(dir: PathBuf) -> Arc<StewardTable> {
        Arc::new(StewardTable { dir, report: None })
    }
}

/// The binary a variable or an override names, else the plain name.
fn env_bin(over: &str, env: &str, def: &str) -> String {
    if !over.is_empty() {
        return over.to_string();
    }
    match std::env::var(env) {
        Ok(b) if !b.is_empty() => b,
        _ => def.to_string(),
    }
}

/// The last line of a process's complaint, the one that names the fault,
/// cut at 200 bytes; err's text when there is none.
pub fn first_line(text: &str, err: &str) -> String {
    let text = text.trim();
    let line = match text.rfind('\n') {
        Some(i) => &text[i + 1..],
        None => text,
    };
    if line.is_empty() && !err.is_empty() {
        return err.to_string();
    }
    let mut n = line.len().min(200);
    while n > 0 && !line.is_char_boundary(n) {
        n -= 1;
    }
    line[..n].to_string()
}

/// Writes data to path, mode 0600.
pub fn write_0600(path: &Path, data: &[u8]) -> Result<(), String> {
    use std::os::unix::fs::OpenOptionsExt;
    std::fs::OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(true)
        .mode(0o600)
        .open(path)
        .and_then(|mut f| f.write_all(data))
        .map_err(|e| crate::sys::go_path_err("open", path, &e))
}

impl Server {
    /// The workers' clock.
    pub fn fm_now(&self) -> SystemTime {
        match &self.cfg.steward.clock.0 {
            Some(f) => f(),
            None => SystemTime::now(),
        }
    }

    /// The workers' clock as a message date.
    pub fn fm_date(&self) -> String {
        fchat::date_text(self.fm_now())
    }

    pub fn daisugi_bin(&self) -> String {
        env_bin(
            &self.cfg.steward.daisugi_bin,
            "COPPICE_DAISUGI_BIN",
            "daisugi",
        )
    }

    /// The steward's log dir, by the rule the CLI reader uses.
    pub fn steward_log_dir(&self) -> PathBuf {
        if !self.cfg.steward.log_dir.is_empty() {
            return PathBuf::from(&self.cfg.steward.log_dir);
        }
        crate::steward::log_dir(&self.cfg.data_dir)
    }

    /// The dir of the steward's Pando R2 store (ADR-0023), where the
    /// branches live. The steward's own files (the worker table) stay in
    /// steward_log_dir.
    pub fn steward_store_dir(&self) -> PathBuf {
        let c = &self.cfg.steward;
        if !c.store_dir.is_empty() {
            return PathBuf::from(&c.store_dir);
        }
        if !c.log_dir.is_empty() {
            return PathBuf::from(&c.log_dir);
        }
        let root = crate::steward::store_root(&self.cfg.data_dir);
        match pando::store::store_dir(&root, &c.store) {
            Ok(d) => d,
            Err(_) => root.join("pando").join(pando::store::DEFAULT_STORE),
        }
    }

    /// The neutral dir the server runs a short daisugi command in: in the
    /// steward's dir, 0700. It keeps its old name, compactor, which Go uses
    /// too.
    pub fn neutral_dir(&self) -> PathBuf {
        PathBuf::from(self.steward_dir()).join("compactor")
    }
}

/// Counts the threads that run workers, so close can wait for them.
#[derive(Default)]
pub struct WaitGroup {
    n: Mutex<i64>,
    cv: Condvar,
}

impl WaitGroup {
    pub fn add(&self) {
        *self.n.lock().unwrap_or_else(|e| e.into_inner()) += 1;
    }
    pub fn done(&self) {
        let mut g = self.n.lock().unwrap_or_else(|e| e.into_inner());
        *g -= 1;
        self.cv.notify_all();
    }
    /// Waits until the count is zero, or d passes. True when it is zero.
    pub fn wait(&self, d: Duration) -> bool {
        let g = self.n.lock().unwrap_or_else(|e| e.into_inner());
        let (g, _) = self
            .cv
            .wait_timeout_while(g, d, |n| *n > 0)
            .unwrap_or_else(|e| e.into_inner());
        *g <= 0
    }
}

/// One command the server runs for the steward.
#[derive(Default)]
pub struct CmdOpts {
    pub dir: PathBuf,
    pub name: String,
    pub args: Vec<String>,
    /// Written to the command's standard input.
    pub stdin: Option<Vec<u8>>,
    /// Written to a pipe the command gets as descriptor 3, after it
    /// started.
    pub fd3: Option<Vec<u8>>,
    /// Called once with the pid, after the key is on its way.
    pub started: Option<Arc<dyn Fn(i32) + Send + Sync>>,
    /// The environment; None is the server's own.
    pub env: Option<Vec<(std::ffi::OsString, std::ffi::OsString)>>,
    /// How long the command has to stop after its group gets SIGTERM when
    /// the context ends. Zero kills the group at once.
    pub grace: Duration,
    /// A prefix the command runs behind: daisugi fence while the warden is
    /// on (FN-R-17).
    pub wrap: Vec<String>,
}

/// What a command gave.
#[derive(Default, Debug)]
pub struct CmdOut {
    pub stdout: String,
    pub stderr: String,
    pub code: i32,
}

/// Why a command failed: it did not start, or it ended in a way that is
/// not an exit code.
#[derive(Debug, PartialEq)]
pub enum RunErr {
    Start(String),
    Wait(String),
}

impl RunErr {
    pub fn text(&self) -> String {
        match self {
            RunErr::Start(s) | RunErr::Wait(s) => s.clone(),
        }
    }
}

/// In a child before exec: makes fd the child's descriptor 3, open across
/// the exec. dup2(3, 3) would leave close-on-exec set, so a descriptor that
/// is already 3 has the flag cleared instead.
pub fn fd_as_3(fd: i32) -> std::io::Result<()> {
    // SAFETY: plain calls on integer descriptors, async-signal-safe.
    unsafe {
        if fd == 3 {
            let fl = libc::fcntl(3, libc::F_GETFD);
            if fl < 0 || libc::fcntl(3, libc::F_SETFD, fl & !libc::FD_CLOEXEC) < 0 {
                return Err(std::io::Error::last_os_error());
            }
            close_from_4();
            return Ok(());
        }
        if libc::dup2(fd, 3) < 0 {
            return Err(std::io::Error::last_os_error());
        }
    }
    close_from_4();
    Ok(())
}

/// In a child before exec: marks every descriptor above 3 close-on-exec,
/// so the program the child execs gets 0 to 3 and nothing else. A server
/// started from a shell or a CI runner can hold descriptors it inherited
/// without the flag. It marks them rather than closing them: std reports a
/// failed exec to the parent through a pipe of its own above 3, and that
/// pipe must stay open until the exec.
pub fn close_from_4() {
    // SAFETY: close_range and fcntl take plain integers and are
    // async-signal-safe.
    unsafe {
        const CLOSE_RANGE_CLOEXEC: u32 = 4;
        if libc::syscall(libc::SYS_close_range, 4u32, u32::MAX, CLOSE_RANGE_CLOEXEC) == 0 {
            return;
        }
        let max = libc::sysconf(libc::_SC_OPEN_MAX);
        let max = if max <= 0 {
            1024
        } else {
            max.min(65536) as i32
        };
        for fd in 4..max {
            let fl = libc::fcntl(fd, libc::F_GETFD);
            if fl >= 0 {
                libc::fcntl(fd, libc::F_SETFD, fl | libc::FD_CLOEXEC);
            }
        }
    }
}

/// The program path a start uses, as Go's exec.LookPath finds it on the
/// server's own PATH, or the error Go's Start gives.
fn look_path(name: &str) -> Result<PathBuf, String> {
    use std::os::unix::fs::PermissionsExt;
    if name.contains('/') {
        return Ok(PathBuf::from(name));
    }
    let path = std::env::var_os("PATH").unwrap_or_default();
    for d in std::env::split_paths(&path) {
        let d = if d.as_os_str().is_empty() {
            PathBuf::from(".")
        } else {
            d
        };
        let p = d.join(name);
        if std::fs::metadata(&p).is_ok_and(|m| m.is_file() && m.permissions().mode() & 0o111 != 0) {
            return Ok(p);
        }
    }
    Err(format!(
        "exec: {}: executable file not found in $PATH",
        crate::sys::go_quote(name)
    ))
}

/// Runs a command and returns its stdout, the head of its stderr and its
/// exit code. When the context ends the whole process group is stopped:
/// SIGTERM first when grace is set, then SIGKILL.
pub fn run_cmd(ctx: &Ctx, mut o: CmdOpts) -> (CmdOut, Option<RunErr>) {
    if !o.wrap.is_empty() {
        let mut args = o.wrap[1..].to_vec();
        args.push(std::mem::take(&mut o.name));
        args.append(&mut o.args);
        o.name = o.wrap[0].clone();
        o.args = args;
    }
    let prog = match look_path(&o.name) {
        Ok(p) => p,
        Err(e) => {
            if let Some(k) = o.fd3.as_mut() {
                k.fill(0);
            }
            return (CmdOut::default(), Some(RunErr::Start(e)));
        }
    };
    let mut cmd = Command::new(&prog);
    cmd.args(&o.args)
        .current_dir(&o.dir)
        .stdin(if o.stdin.is_some() {
            Stdio::piped()
        } else {
            Stdio::null()
        })
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .process_group(0);
    if let Some(env) = &o.env {
        cmd.env_clear();
        cmd.envs(env.iter().map(|(k, v)| (k, v)));
    }
    let mut key_pipe: Option<(i32, i32)> = None;
    if o.fd3.is_some() {
        let mut fds = [0i32; 2];
        // SAFETY: fds points at two ints; pipe2 fills them.
        if unsafe { libc::pipe2(fds.as_mut_ptr(), libc::O_CLOEXEC) } != 0 {
            let e = std::io::Error::last_os_error();
            return (
                CmdOut::default(),
                Some(RunErr::Start(format!(
                    "pipe: {}",
                    crate::sys::go_errno_text(&e)
                ))),
            );
        }
        let r = fds[0];
        key_pipe = Some((fds[0], fds[1]));
        // SAFETY: fd_as_3 runs in the child before exec and makes only
        // async-signal-safe calls.
        unsafe {
            cmd.pre_exec(move || fd_as_3(r));
        }
    }
    let mut child = match cmd.spawn() {
        Ok(c) => c,
        Err(e) => {
            if let Some(k) = o.fd3.as_mut() {
                k.fill(0);
            }
            if let Some((r, w)) = key_pipe {
                // SAFETY: both ends are ours and still open.
                unsafe {
                    libc::close(r);
                    libc::close(w);
                }
            }
            let text = match e.kind() {
                std::io::ErrorKind::NotFound | std::io::ErrorKind::PermissionDenied => format!(
                    "fork/exec {}: {}",
                    prog.display(),
                    crate::sys::go_errno_text(&e)
                ),
                _ => format!(
                    "fork/exec {}: {}",
                    prog.display(),
                    crate::sys::go_errno_text(&e)
                ),
            };
            return (CmdOut::default(), Some(RunErr::Start(text)));
        }
    };
    let pid = child.id() as i32;
    let mut key_writer = None;
    if let Some((r, w)) = key_pipe {
        // SAFETY: the read end is ours; the child has its copy as fd 3.
        unsafe { libc::close(r) };
        // The key moves to the writer, which zeroes it once it is written;
        // no copy stays in the options.
        let key = o.fd3.take().unwrap_or_default();
        key_writer = Some(thread::spawn(move || {
            // SAFETY: w is the write end this thread now owns.
            let mut f = unsafe { std::fs::File::from_raw_fd(w) };
            let mut key = key;
            let _ = f.write_all(&key);
            key.fill(0);
        }));
    }
    if let Some(input) = o.stdin.clone() {
        if let Some(mut si) = child.stdin.take() {
            thread::spawn(move || {
                let _ = si.write_all(&input);
            });
        }
    }
    let (out_tx, out_rx) = mpsc::channel::<Vec<u8>>();
    if let Some(mut so) = child.stdout.take() {
        thread::spawn(move || {
            let mut b = Vec::new();
            let _ = so.read_to_end(&mut b);
            let _ = out_tx.send(b);
        });
    }
    let (err_tx, err_rx) = mpsc::channel::<Vec<u8>>();
    if let Some(mut se) = child.stderr.take() {
        thread::spawn(move || {
            // The head of stderr is kept; the rest is read and dropped.
            let mut b = Vec::new();
            let mut buf = [0u8; 4096];
            loop {
                match se.read(&mut buf) {
                    Ok(0) | Err(_) => break,
                    Ok(n) => {
                        let room = 4096usize.saturating_sub(b.len());
                        b.extend_from_slice(&buf[..n.min(room)]);
                    }
                }
            }
            let _ = err_tx.send(b);
        });
    }
    if let Some(f) = &o.started {
        f(pid);
    }
    // The watch: when the context ends, the group is stopped.
    let finished = Arc::new(crate::pane::Flag::default());
    let watch = {
        let (ctx, finished, grace) = (ctx.clone(), finished.clone(), o.grace);
        thread::spawn(move || loop {
            if finished.wait(Some(Duration::from_millis(20))) {
                return;
            }
            if ctx.err().is_some() {
                // SAFETY: kill takes plain integers.
                if grace.is_zero() {
                    unsafe { libc::kill(-pid, libc::SIGKILL) };
                } else {
                    unsafe { libc::kill(-pid, libc::SIGTERM) };
                    // A paused group holds the signal until it goes on
                    // (FM-R-108): SIGCONT lets the tree end its node.
                    unsafe { libc::kill(-pid, libc::SIGCONT) };
                    if !finished.wait(Some(grace)) {
                        unsafe { libc::kill(-pid, libc::SIGKILL) };
                    }
                }
                return;
            }
        })
    };
    let status = child.wait();
    finished.set();
    let _ = watch.join();
    if let Some(h) = key_writer {
        // The caller may clear the key once run_cmd returns; the writer is
        // done.
        let _ = h.join();
    }
    let delay = o.grace + Duration::from_secs(2);
    let stdout = out_rx.recv_timeout(delay);
    let stderr = err_rx.recv_timeout(delay);
    let mut res = CmdOut {
        stdout: String::from_utf8_lossy(stdout.as_deref().unwrap_or(&[])).into_owned(),
        stderr: String::from_utf8_lossy(stderr.as_deref().unwrap_or(&[])).into_owned(),
        code: 0,
    };
    let status = match status {
        Ok(s) => s,
        Err(e) => {
            return (res, Some(RunErr::Wait(crate::sys::go_errno_text(&e))));
        }
    };
    use std::os::unix::process::ExitStatusExt;
    res.code = status.code().unwrap_or(-1);
    if status.signal().is_none() && (stdout.is_err() || stderr.is_err()) {
        return (
            res,
            Some(RunErr::Wait(
                "exec: WaitDelay expired before I/O complete".into(),
            )),
        );
    }
    (res, None)
}

/// Drops the " (deleted)" that Linux adds to the path of an executable that
/// was replaced while it runs.
pub fn trim_deleted(exe: &str) -> String {
    exe.strip_suffix(" (deleted)").unwrap_or(exe).to_string()
}

/// The command that runs `coppice steward`: self_cmd when set, else this
/// executable.
pub fn self_cmd(over: &[String]) -> Vec<String> {
    if !over.is_empty() {
        return over.to_vec();
    }
    // A binary that was replaced while the server runs reads as
    // "/path/coppice (deleted)". The path of the new file is the same
    // without that suffix.
    let exe = std::env::current_exe()
        .map(|p| p.to_string_lossy().into_owned())
        .unwrap_or_default();
    let exe = trim_deleted(&exe);
    let exe = if exe.is_empty() {
        "coppice".to_string()
    } else {
        exe
    };
    vec![exe, "steward".into()]
}

/// The --mcp-config of the pane steward: one server, the relay to its
/// standing socket.
pub fn mcp_config_json(self_cmd: &[String], sock: &Path) -> String {
    let mut args: Vec<String> = self_cmd[1..].to_vec();
    args.extend([
        "tools".to_string(),
        "--sock".to_string(),
        sock.to_string_lossy().into_owned(),
    ]);
    gojson::marshal(&gojson::map(vec![(
        "mcpServers",
        gojson::map(vec![(
            "steward",
            gojson::map(vec![("command", json!(self_cmd[0])), ("args", json!(args))]),
        )]),
    )]))
}

