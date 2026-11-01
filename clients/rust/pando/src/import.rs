//! Import of old Claude Code and Codex chats (FM-R-71 to FM-R-77). The twin
//! of Go's pando import.go, importnow.go and importcli.go.
//!
//! Import is the owner's choice and never automatic. Two passes: `scan`
//! counts what a transcript tree holds, with no model call and no write;
//! `import_now` then logs the messages at once as kind past, each in its
//! own short-lock write (there is no queue). The choice and the
//! progress live in import.json, apart from the chat. Every imported
//! message carries an act id built from its transcript, so a message is
//! never logged twice, and a run made again goes on where one stopped.

use std::collections::BTreeMap;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::time::{Duration, SystemTime};

use serde::{Deserialize, Serialize};
use serde_json::Value;

use super::chat::{self, date_text, is_day, parse_date, Chat, Config};
use super::ctx::Ctx;
use super::fsutil::{self, clip};

/// The state file in the steward dir.
pub const IMPORT_FILE: &str = "import.json";

pub const SRC_CLAUDE: &str = "claude";
pub const SRC_CODEX: &str = "codex";
pub const SRC_WEB: &str = "web";

/// The most bytes of a tool call or its result.
const TOOL_BYTES: usize = 2000;

/// What a scan or an import takes.
#[derive(Clone, Debug, Default)]
pub struct ImportOpts {
    /// "claude", "codex" or "all" (or "": all).
    pub from: String,
    /// Seconds since the epoch; messages before it are dropped. None keeps all.
    pub since: Option<i64>,
    /// Adds tool calls and their results. Thinking is never taken.
    pub tools: bool,
    /// Dirs whose sessions are never taken: a session whose cwd is under
    /// one is coppice's own (FM-R-78).
    pub skip: Vec<String>,
    /// Sessions of workers and internal calls, by id or transcript path. A
    /// listed session is never taken.
    pub skip_sessions: std::collections::HashSet<String>,
    /// The folders a branch's route takes (a subset of skip), so left_out
    /// can say why a session was left out.
    pub routed: Vec<String>,
    /// When set, counts the sessions the scan leaves out, by why
    /// (a dry run never drops a chat in silence).
    pub left_out: Option<std::sync::Arc<Mutex<LeftOut>>>,
    /// Rewrites the front of a project path a transcript names (PD-R-9), so
    /// a transcript from another machine names the same project. It
    /// touches nothing in message text.
    pub map: Vec<super::import_web::PathMap>,
    /// The claude.ai export: the zip, or an unpacked conversations.json.
    pub web_zip: String,
    /// When set, where the Claude Code chats are read from instead of
    /// ~/.claude/projects: a folder of project folders, or a folder of
    /// session .jsonl files. Codex chats are not read then.
    pub dir: String,
}

impl ImportOpts {
    fn takes(&self, src: &str) -> bool {
        self.from.is_empty() || self.from == "all" || self.from == src
    }

    fn leave_out(&self, why: LeftWhy) {
        if let Some(l) = &self.left_out {
            l.lock().unwrap_or_else(|e| e.into_inner()).add(why);
        }
    }

    /// The left-out lines of left_out, "" when it is not set or counts none.
    pub fn left_out_lines(&self) -> String {
        match &self.left_out {
            Some(l) => l.lock().unwrap_or_else(|e| e.into_inner()).describe(),
            None => String::new(),
        }
    }
}

/// Counts the sessions a scan leaves out, by why.
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct LeftOut {
    pub branch: usize,
    pub skip_list: usize,
    pub own: usize,
    pub unread: usize,
}

#[derive(Clone, Copy)]
enum LeftWhy {
    Branch,
    SkipList,
    Own,
    Unread,
}

impl LeftOut {
    fn add(&mut self, why: LeftWhy) {
        match why {
            LeftWhy::Branch => self.branch += 1,
            LeftWhy::SkipList => self.skip_list += 1,
            LeftWhy::Own => self.own += 1,
            LeftWhy::Unread => self.unread += 1,
        }
    }

    /// The left-out lines of a dry run or an import, "" when none.
    pub fn describe(&self) -> String {
        let mut b = String::new();
        if self.branch > 0 {
            b.push_str(&format!("left out: {} in a branch's folder (it logs into its branch)\n", plural(self.branch as i64, "chat")));
        }
        if self.skip_list > 0 {
            b.push_str(&format!("left out: {} on the skip list (a worker's or a lead's own chat)\n", plural(self.skip_list as i64, "chat")));
        }
        if self.own > 0 {
            b.push_str(&format!("left out: {} in the floor's own folders\n", plural(self.own as i64, "chat")));
        }
        if self.unread > 0 {
            b.push_str(&format!("left out: {} that could not be read\n", plural(self.unread as i64, "chat")));
        }
        b
    }
}

/// One message of a transcript, ready for the chat.
#[derive(Clone, Debug)]
pub struct ImportMsg {
    /// The speaker tag text begins with ("claude user in proj" before ": ").
    /// Every part of a split message carries it (O42).
    pub tag: String,
    pub text: String,
    pub ts: i64,
    pub act: String,
}

/// One transcript file: its key, where it is, and how many new messages it
/// holds.
#[derive(Clone, Debug)]
pub struct ImportSession {
    pub key: String,
    pub src: String,
    pub path: PathBuf,
    pub new: usize,
    pub first: i64,
    /// Set for a web chat: its name and how many messages it holds in all.
    pub title: String,
    pub total: usize,
}

/// A time as RFC 3339 reads one, to the second, as seconds since the epoch.
pub fn parse_import_time(s: &str) -> Option<i64> {
    let b = s.as_bytes();
    if !s.is_ascii()
        || b.len() < 20
        || b[4] != b'-'
        || b[7] != b'-'
        || b[10] != b'T'
        || b[13] != b':'
        || b[16] != b':'
    {
        return None;
    }
    if !is_day(&s[..10]) {
        return None;
    }
    let num = |r: &[u8]| -> Option<i64> {
        r.iter()
            .all(u8::is_ascii_digit)
            .then(|| r.iter().fold(0i64, |n, c| n * 10 + (c - b'0') as i64))
    };
    let (h, mi, sec) = (num(&b[11..13])?, num(&b[14..16])?, num(&b[17..19])?);
    if h > 23 || mi > 59 || sec > 59 {
        return None;
    }
    let mut k = 19;
    if b[k] == b'.' {
        k += 1;
        let from = k;
        while k < b.len() && b[k].is_ascii_digit() {
            k += 1;
        }
        if k == from {
            return None;
        }
    }
    let off = match &b[k..] {
        b"Z" => 0,
        r if r.len() == 6 && (r[0] == b'+' || r[0] == b'-') && r[3] == b':' => {
            let (oh, om) = (num(&r[1..3])?, num(&r[4..6])?);
            if oh > 23 || om > 59 {
                return None;
            }
            let v = oh * 3600 + om * 60;
            if r[0] == b'-' {
                -v
            } else {
                v
            }
        }
        _ => return None,
    };
    let secs = day_secs(&s[..10])? + h * 3600 + mi * 60 + sec;
    Some(secs - off)
}

/// Seconds since the epoch of 00:00:00 UTC on a day YYYY-MM-DD.
fn day_secs(day: &str) -> Option<i64> {
    let t = parse_date(&format!("{day}T00:00:00Z"))?;
    Some(chat::unix_secs(t))
}

/// Seconds since the epoch of the date `YYYY-MM-DD`, if it is one.
pub fn parse_day(s: &str) -> Option<i64> {
    if !is_day(s) {
        return None;
    }
    day_secs(s)
}

/// A time as the log writes a date: 2006-01-02T15:04:05Z.
fn secs_text(secs: i64) -> String {
    let t = if secs >= 0 {
        SystemTime::UNIX_EPOCH + Duration::from_secs(secs as u64)
    } else {
        SystemTime::UNIX_EPOCH - Duration::from_secs((-secs) as u64)
    };
    date_text(t)
}

pub(crate) fn secs_time(secs: i64) -> SystemTime {
    if secs >= 0 {
        SystemTime::UNIX_EPOCH + Duration::from_secs(secs as u64)
    } else {
        SystemTime::UNIX_EPOCH - Duration::from_secs((-secs) as u64)
    }
}

/// Go's omitempty for an int.
fn is_zero(n: &i64) -> bool {
    *n == 0
}

/// Go's omitempty for a bool.
fn is_false(b: &bool) -> bool {
    !*b
}

/// import.json.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
#[serde(default)]
pub struct ImportState {
    pub v: i64,
    pub offered: bool,
    pub decision: String,
    pub paused: bool,
    pub from: String,
    pub since: String,
    pub tools: bool,
    /// The --map OLD=NEW words of the last accept.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub map: Vec<String>,
    pub total: i64,
    pub done: i64,
    /// had and left account for queued messages that were not logged: had
    /// were in the store already when their session's turn came; left were
    /// left out then (the session was skipped, unreadable or shorter than
    /// counted). done+had+left reaches total.
    #[serde(skip_serializing_if = "is_zero")]
    pub had: i64,
    #[serde(skip_serializing_if = "is_zero")]
    pub left: i64,
    /// The time of the newest message logged for each session.
    pub last: BTreeMap<String, String>,
    /// Set while an import logs, by the process run_pid. There is no
    /// queue: an import logs at once, under the store's short lock,
    /// and an import run again goes on by message ids.
    #[serde(skip_serializing_if = "is_false")]
    pub running: bool,
    #[serde(skip_serializing_if = "is_zero")]
    pub run_pid: i64,
}

impl Default for ImportState {
    fn default() -> Self {
        ImportState {
            v: 1,
            offered: false,
            decision: String::new(),
            paused: false,
            from: String::new(),
            since: String::new(),
            tools: false,
            map: Vec::new(),
            total: 0,
            done: 0,
            had: 0,
            left: 0,
            last: BTreeMap::new(),
            running: false,
            run_pid: 0,
        }
    }
}

impl ImportState {
    /// What the owner sees of the choice and the last run: off (not
    /// chosen), declined, running, paused or done. A run whose process is
    /// gone (a crash) is done: the next import goes on where it stopped, by
    /// ids.
    pub fn word(&self) -> &'static str {
        if self.decision == "declined" {
            "declined"
        } else if self.decision != "accepted" {
            "off"
        } else if self.paused {
            "paused"
        } else if self.running && process_alive(self.run_pid) {
            "running"
        } else {
            "done"
        }
    }

    /// The scan options the state holds.
    pub fn opts(&self) -> ImportOpts {
        ImportOpts {
            from: self.from.clone(),
            since: parse_import_time(&self.since),
            tools: self.tools,
            skip: Vec::new(),
            skip_sessions: std::collections::HashSet::new(),
            map: super::import_web::parse_maps(&self.map),
            web_zip: String::new(),
            dir: String::new(),
            ..Default::default()
        }
    }

    /// "done of total" for the status line, and how the messages that were
    /// not logged now are accounted for.
    pub fn progress(&self) -> String {
        let mut line = format!("{} of {}", self.done + self.had, plural(self.total, "message"));
        let mut parts = Vec::new();
        if self.done > 0 && (self.had > 0 || self.left > 0) {
            parts.push(format!("{} logged", self.done));
        }
        if self.had > 0 {
            parts.push(format!("{} already in the store", self.had));
        }
        if self.left > 0 {
            parts.push(format!("{} left out (skipped or unreadable when their turn came)", self.left));
        }
        if !parts.is_empty() {
            line.push_str(": ");
            line.push_str(&parts.join(", "));
        }
        line
    }
}

/// The status as floor.import and `--status --json` give it.
#[derive(Serialize)]
pub struct ImportStatus {
    pub state: String,
    pub offered: bool,
    pub paused: bool,
    pub done: i64,
    pub total: i64,
    pub had: i64,
    pub left: i64,
}

pub fn status_of(s: &ImportState) -> ImportStatus {
    ImportStatus {
        state: s.word().to_string(),
        offered: s.offered,
        paused: s.paused,
        done: s.done,
        total: s.total,
        had: s.had,
        left: s.left,
    }
}

/// Reads import.json in dir. A missing file is the empty state. A file that
/// cannot be read as state is set aside as import.json.broken and the empty
/// state is returned, so import never stops coppice.
pub fn read_import_state(dir: &Path) -> Result<ImportState, String> {
    let path = dir.join(IMPORT_FILE);
    let data = match std::fs::read(&path) {
        Ok(d) => d,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(ImportState::default()),
        Err(e) => return Err(fsutil::path_err("open", &path, &e)),
    };
    match serde_json::from_slice::<ImportState>(&data) {
        Ok(s) if s.v == 1 => Ok(s),
        _ => {
            let to = chat::free_name(&format!("{}.broken", path.display()));
            let _ = std::fs::rename(&path, to);
            Ok(ImportState::default())
        }
    }
}

/// Reads import.json under a short lock, lets f change it, and writes it
/// back, so the command and the server never lose each other's change.
pub fn update_import_state(
    dir: &Path,
    f: impl FnOnce(&mut ImportState) -> Result<(), String>,
) -> Result<(), String> {
    use std::os::unix::fs::OpenOptionsExt;
    use std::os::unix::io::AsRawFd;
    fsutil::ensure_dir(dir)?;
    let lock_path = dir.join("import.lock");
    let lock = std::fs::OpenOptions::new()
        .read(true)
        .write(true)
        .create(true)
        .mode(fsutil::FILE_MODE)
        .open(&lock_path)
        .map_err(|e| fsutil::path_err("open", &lock_path, &e))?;
    // SAFETY: flock on a descriptor this function owns; it waits for the
    // holder, who keeps it for one read and one write.
    if unsafe { libc::flock(lock.as_raw_fd(), libc::LOCK_EX) } != 0 {
        return Err(crate::sys::go_errno_text(&std::io::Error::last_os_error()));
    }
    let mut s = read_import_state(dir)?;
    f(&mut s)?;
    let mut data = serde_json::to_string(&s).map_err(|e| e.to_string())?;
    data.push('\n');
    fsutil::write_atomic(&dir.join(IMPORT_FILE), data.as_bytes())
}

// ---- transcripts ----

const CLAUDE_SKIP: [&str; 5] = [
    "<command-name>",
    "<command-message>",
    "<local-command-",
    "<system-reminder>",
    "Caveat: The messages below were generated by the user while running local commands.",
];
const CODEX_SKIP: [&str; 4] = [
    "<environment_context>",
    "<user_instructions>",
    "<INSTRUCTIONS>",
    "# AGENTS.md",
];

fn has_prefix(s: &str, ps: &[&str]) -> bool {
    ps.iter().any(|p| s.starts_with(p))
}

fn str_of(v: &Value) -> &str {
    v.as_str().unwrap_or("")
}

/// The text of a content value: a string, or the text of each block that
/// has one of the given types, joined by a blank line.
fn block_text(content: &Value, types: &[&str]) -> String {
    if let Some(s) = content.as_str() {
        return s.to_string();
    }
    let Some(list) = content.as_array() else {
        return String::new();
    };
    let mut parts: Vec<&str> = Vec::new();
    for b in list {
        if !b.is_object() {
            continue;
        }
        if types.contains(&str_of(&b["type"])) {
            if let Some(t) = b["text"].as_str() {
                parts.push(t);
            }
        }
    }
    parts.join("\n\n")
}

/// A tool call on one line: its name and the one field that says what it
/// does.
fn call_summary(name: &str, input: &Value) -> String {
    let mut line = name.to_string();
    for k in [
        "command",
        "file_path",
        "path",
        "pattern",
        "url",
        "query",
        "prompt",
    ] {
        let v = match &input[k] {
            Value::String(s) => s.clone(),
            Value::Array(a) => a.iter().map(|p| str_of(p)).collect::<Vec<_>>().join(" "),
            _ => String::new(),
        };
        if !v.is_empty() {
            line.push(' ');
            line.push_str(&v);
            break;
        }
    }
    clip(&line, TOOL_BYTES).to_string()
}

/// What Go's filepath.Base says.
pub(crate) fn go_base(s: &str) -> String {
    if s.is_empty() {
        return ".".into();
    }
    let t = s.trim_end_matches('/');
    if t.is_empty() {
        return "/".into();
    }
    t.rsplit('/').next().unwrap_or(t).to_string()
}

pub struct SessionRead {
    pub key: String,
    pub msgs: Vec<ImportMsg>,
    /// The session's cwd after --map; "" when it names none.
    pub cwd: String,
}

struct Adder<'a> {
    head: String,
    where_: String,
    since: Option<i64>,
    out: &'a mut Vec<ImportMsg>,
}

impl Adder<'_> {
    fn add(&mut self, role: &str, text: &str, ts: i64, act: String) {
        if text.trim().is_empty() {
            return;
        }
        if self.since.is_some_and(|s| ts < s) {
            return;
        }
        self.out.push(ImportMsg {
            tag: format!("{}{}{}", self.head, role, self.where_),
            text: format!("{}{}{}: {}", self.head, role, self.where_, text),
            ts,
            act,
        });
    }
}

/// Splits a transcript into lines as Go's bufio.ScanLines does.
fn lines_of(data: &[u8]) -> Vec<&[u8]> {
    let mut out: Vec<&[u8]> = data.split(|c| *c == b'\n').collect();
    if out.last().is_some_and(|l| l.is_empty()) {
        out.pop();
    }
    for l in out.iter_mut() {
        if l.last() == Some(&b'\r') {
            *l = &l[..l.len() - 1];
        }
    }
    out
}

fn parse_obj(ln: &[u8]) -> Option<Value> {
    serde_json::from_slice::<Value>(ln)
        .ok()
        .filter(Value::is_object)
}

/// Reads the importable messages of one transcript file. A line that is
/// not JSON, or has no time, is skipped.
pub(crate) fn read_session(path: &Path, src: &str, o: &ImportOpts) -> Result<SessionRead, String> {
    read_session_key(path, src, o, "")
}

#[cfg(test)]
thread_local! {
    /// Sees the path of every transcript read; tests prove where a read runs.
    pub(crate) static READ_HOOK: std::cell::RefCell<Option<Box<dyn Fn(&Path)>>> =
        std::cell::RefCell::new(None);
}

/// Whether dir is one of the dirs or inside one. Both are compared as
/// written and with symlinks resolved, because Claude Code records the
/// resolved cwd and a dir may be reached through a link (N-3).
fn under_any(dir: &str, dirs: &[String]) -> bool {
    if dir.is_empty() {
        return false;
    }
    let forms = path_forms(dir);
    dirs.iter().filter(|d| !d.is_empty()).any(|d| {
        path_forms(d).iter().any(|d| {
            forms
                .iter()
                .any(|f| f == d || f.starts_with(&format!("{}/", d.trim_end_matches('/'))))
        })
    })
}

/// The cleaned path, and the symlink-resolved one (the longest part that
/// exists, since a cwd may be gone by now) when it differs.
fn path_forms(p: &str) -> Vec<String> {
    let p = clean_path(p);
    let mut head = std::path::PathBuf::from(&p);
    let mut tail: Vec<std::ffi::OsString> = Vec::new();
    loop {
        if let Ok(mut r) = std::fs::canonicalize(&head) {
            for t in tail.iter().rev() {
                r.push(t);
            }
            let r = clean_path(&r.to_string_lossy());
            if r != p {
                return vec![p, r];
            }
            break;
        }
        let Some(name) = head.file_name().map(|n| n.to_os_string()) else {
            break;
        };
        tail.push(name);
        if !head.pop() {
            break;
        }
    }
    vec![p]
}

/// Go's filepath.Clean for the paths import compares.
fn clean_path(p: &str) -> String {
    let abs = p.starts_with('/');
    let mut parts: Vec<&str> = Vec::new();
    for seg in p.split('/') {
        match seg {
            "" | "." => {}
            ".." => {
                if parts.last().is_some_and(|l| *l != "..") {
                    parts.pop();
                } else if !abs {
                    parts.push("..");
                }
            }
            s => parts.push(s),
        }
    }
    let j = parts.join("/");
    match (abs, j.is_empty()) {
        (true, _) => format!("/{j}"),
        (false, true) => ".".into(),
        (false, false) => j,
    }
}

/// read_session with the queue key fixed by the caller, for a second file
/// that holds the same session id (FM-R-80). A session of coppice's own
/// (its cwd is under o.skip, or its first user message is a compactor
/// question) gives no message (FM-R-78).
pub(crate) fn read_session_key(
    path: &Path,
    src: &str,
    o: &ImportOpts,
    force: &str,
) -> Result<SessionRead, String> {
    #[cfg(test)]
    READ_HOOK.with(|h| {
        if let Some(f) = h.borrow().as_ref() {
            f(path)
        }
    });
    if src == SRC_WEB {
        return super::import_web::read_web_session(path, force, o);
    }
    let data = std::fs::read(path).map_err(|e| fsutil::path_err("open", path, &e))?;
    let name = path
        .file_name()
        .map(|n| n.to_string_lossy().into_owned())
        .unwrap_or_default();
    let stem = name.strip_suffix(".jsonl").unwrap_or(&name).to_string();
    let mut key = format!("{src}:{stem}");
    if super::live::skip_has(&o.skip_sessions, "", &path.to_string_lossy()) {
        o.leave_out(LeftWhy::SkipList);
        return Ok(SessionRead { key, msgs: Vec::new(), cwd: String::new() });
    }
    let lines = lines_of(&data);
    let (mut cwd, mut sid) = (String::new(), String::new());
    for ln in &lines {
        let Some(v) = parse_obj(ln) else { continue };
        if src == SRC_CLAUDE {
            if sid.is_empty() {
                sid = str_of(&v["sessionId"]).to_string();
            }
            if cwd.is_empty() {
                cwd = str_of(&v["cwd"]).to_string();
            }
        } else if str_of(&v["type"]) == "session_meta" {
            let p = &v["payload"];
            if sid.is_empty() {
                sid = str_of(&p["id"]).to_string();
            }
            if cwd.is_empty() {
                cwd = str_of(&p["cwd"]).to_string();
            }
        }
    }
    if !sid.is_empty() {
        key = format!("{src}:{sid}");
        // A file whose name does not hold its session id (a copy, a moved or
        // forked transcript) is its own session for the queue.
        if !stem.contains(&sid) {
            key.push('~');
            key.push_str(&stem);
        }
    }
    if !force.is_empty() {
        key = force.to_string();
    }
    let cwd = o.project(&cwd);
    let listed = super::live::skip_has(&o.skip_sessions, &sid, &path.to_string_lossy());
    if under_any(&cwd, &o.skip) || listed {
        o.leave_out(if listed {
            LeftWhy::SkipList
        } else if under_any(&cwd, &o.routed) {
            LeftWhy::Branch
        } else {
            LeftWhy::Own
        });
        return Ok(SessionRead {
            key,
            msgs: Vec::new(),
            cwd: String::new(),
        });
    }
    let project = if !cwd.is_empty() {
        go_base(&cwd)
    } else if src == SRC_CLAUDE {
        let dir = path.parent().map(|d| d.to_string_lossy().into_owned());
        go_base(&dir.unwrap_or_default())
    } else {
        String::new()
    };
    let mut msgs = Vec::new();
    {
        let mut ad = Adder {
            head: format!("{src} "),
            where_: if project.is_empty() {
                String::new()
            } else {
                format!(" in {project}")
            },
            since: o.since,
            out: &mut msgs,
        };
        let mut seen_lines: std::collections::HashMap<String, usize> =
            std::collections::HashMap::new();
        for (n, ln) in lines.iter().enumerate() {
            let Some(v) = parse_obj(ln) else { continue };
            let Some(ts) = parse_import_time(str_of(&v["timestamp"])) else {
                continue;
            };
            if src == SRC_CLAUDE {
                read_claude_line(&v, n, &key, o, ts, &mut ad);
            } else {
                let act = codex_act(ln, &mut seen_lines, &sid, &key);
                read_codex_line(&v, act, o, ts, &mut ad);
            }
        }
    }
    // A compactor call of coppice itself: its one user message is the
    // compactor's question (FM-R-78).
    let user = format!("{src} user");
    if let Some(m) = msgs.iter().find(|m| m.text.starts_with(&user)) {
        if m.text.contains(super::compactor::COMPACTOR_MARKER) {
            msgs.clear();
        }
    }
    Ok(SessionRead { key, msgs, cwd })
}

fn read_claude_line(v: &Value, n: usize, key: &str, o: &ImportOpts, ts: i64, ad: &mut Adder) {
    let typ = str_of(&v["type"]);
    if typ != "user" && typ != "assistant" {
        return;
    }
    if v["isMeta"] == Value::Bool(true) || v["isSidechain"] == Value::Bool(true) {
        return;
    }
    let mut id = str_of(&v["uuid"]).to_string();
    if id.is_empty() {
        id = format!("{key}.{n}");
    }
    let base = format!("imp:claude:{id}");
    let content = &v["message"]["content"];
    let text = block_text(content, &["text"]);
    if !(typ == "user" && has_prefix(&text, &CLAUDE_SKIP)) {
        ad.add(typ, &text, ts, base.clone());
    }
    if !o.tools {
        return;
    }
    let Some(list) = content.as_array() else {
        return;
    };
    for (k, b) in list.iter().enumerate() {
        match str_of(&b["type"]) {
            "tool_use" => ad.add(
                "tool",
                &call_summary(str_of(&b["name"]), &b["input"]),
                ts,
                format!("{base}:t{k}"),
            ),
            "tool_result" => ad.add(
                "tool result",
                clip(&block_text(&b["content"], &["text"]), TOOL_BYTES),
                ts,
                format!("{base}:t{k}"),
            ),
            _ => {}
        }
    }
}

/// Names a Codex line by its session id and its own bytes, so a copied or
/// forked rollout that repeats a line brings it once (N-5). A line that
/// repeats inside one file gets a count after its hash.
fn codex_act(
    ln: &[u8],
    seen: &mut std::collections::HashMap<String, usize>,
    sid: &str,
    key: &str,
) -> String {
    let sid = if sid.is_empty() { key } else { sid };
    // Go's line scanner drops a trailing CR; so does the hash.
    let ln = ln.strip_suffix(b"\r").unwrap_or(ln);
    let h: String = crate::sha256::digest(ln)[..8]
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect();
    let k = seen.entry(h.clone()).or_insert(0);
    let n = *k;
    *k += 1;
    let mut act = format!("imp:codex:{sid}:{h}");
    if n > 0 {
        act.push_str(&format!(".{n}"));
    }
    act
}

fn read_codex_line(v: &Value, act: String, o: &ImportOpts, ts: i64, ad: &mut Adder) {
    if str_of(&v["type"]) != "response_item" {
        return;
    }
    let p = &v["payload"];
    match str_of(&p["type"]) {
        "message" => {
            let role = str_of(&p["role"]);
            if role != "user" && role != "assistant" {
                return;
            }
            let text = block_text(&p["content"], &["input_text", "output_text", "text"]);
            if role == "user" && has_prefix(text.trim(), &CODEX_SKIP) {
                return;
            }
            ad.add(role, &text, ts, act);
        }
        "function_call" => {
            if !o.tools {
                return;
            }
            let args: Value = serde_json::from_str(str_of(&p["arguments"])).unwrap_or(Value::Null);
            ad.add("tool", &call_summary(str_of(&p["name"]), &args), ts, act);
        }
        "function_call_output" => {
            if !o.tools {
                return;
            }
            ad.add(
                "tool result",
                clip(str_of(&p["output"]), TOOL_BYTES),
                ts,
                act,
            );
        }
        _ => {}
    }
}

/// A cheap signature of the transcript files under home: their count, the
/// newest mtime and the total size. It reads no file. A cached estimate is
/// fresh only while the signature is the same (F-1).
pub fn transcript_sig(home: &Path) -> String {
    let files = transcript_files(home, &ImportOpts::default());
    let (mut newest, mut size) = (0u128, 0u64);
    for (_, p) in &files {
        if let Ok(md) = std::fs::metadata(p) {
            if let Ok(t) = md.modified() {
                if let Ok(d) = t.duration_since(std::time::UNIX_EPOCH) {
                    newest = newest.max(d.as_nanos());
                }
            }
            size += md.len();
        }
    }
    format!("{}/{newest}/{size}", files.len())
}

/// The transcript files under home for the sources o takes, in path order.
fn transcript_files(home: &Path, o: &ImportOpts) -> Vec<(String, PathBuf)> {
    let mut out = Vec::new();
    if !o.dir.is_empty() {
        let mut names: Vec<PathBuf> = Vec::new();
        if let Ok(rd) = std::fs::read_dir(&o.dir) {
            for d in rd.flatten() {
                if d.file_name().to_string_lossy().ends_with(".jsonl") {
                    names.push(d.path());
                }
                if let Ok(rd2) = std::fs::read_dir(d.path()) {
                    for f in rd2.flatten() {
                        if f.file_name().to_string_lossy().ends_with(".jsonl") {
                            names.push(f.path());
                        }
                    }
                }
            }
        }
        names.sort_by(|a, b| a.as_os_str().cmp(b.as_os_str()));
        out.extend(names.into_iter().map(|p| (SRC_CLAUDE.to_string(), p)));
        return out;
    }
    if o.takes(SRC_CLAUDE) {
        let mut names: Vec<PathBuf> = Vec::new();
        if let Ok(rd) = std::fs::read_dir(home.join(".claude").join("projects")) {
            for d in rd.flatten() {
                if let Ok(rd2) = std::fs::read_dir(d.path()) {
                    for f in rd2.flatten() {
                        if f.file_name().to_string_lossy().ends_with(".jsonl") {
                            names.push(f.path());
                        }
                    }
                }
            }
        }
        names.sort_by(|a, b| a.as_os_str().cmp(b.as_os_str()));
        out.extend(names.into_iter().map(|p| (SRC_CLAUDE.to_string(), p)));
    }
    if o.takes(SRC_CODEX) {
        let mut names: Vec<PathBuf> = Vec::new();
        walk(&home.join(".codex").join("sessions"), &mut names);
        names.sort_by(|a, b| a.as_os_str().cmp(b.as_os_str()));
        out.extend(names.into_iter().map(|p| (SRC_CODEX.to_string(), p)));
    }
    out
}

fn walk(dir: &Path, out: &mut Vec<PathBuf>) {
    let Ok(rd) = std::fs::read_dir(dir) else {
        return;
    };
    for e in rd.flatten() {
        let Ok(t) = e.file_type() else { continue };
        let name = e.file_name().to_string_lossy().into_owned();
        if t.is_dir() {
            walk(&e.path(), out);
        } else if t.is_file() && name.starts_with("rollout-") && name.ends_with(".jsonl") {
            out.push(e.path());
        }
    }
}

/// The messages of r that are not in the chat. With the chat at hand the act
/// ids decide, exactly: a later import with tool calls on still brings the
/// calls that are older than the last message. Without it (the server's
/// estimate), a message older than the session's last logged time counts as
/// imported.
pub(crate) fn new_msgs(
    msgs: &[ImportMsg],
    last: Option<&String>,
    has: Option<&dyn Fn(&str) -> bool>,
) -> Vec<ImportMsg> {
    let lt = last.and_then(|l| parse_import_time(l));
    msgs.iter()
        .filter(|m| match has {
            Some(h) => !h(&m.act),
            None => lt.is_none_or(|t| m.ts >= t),
        })
        .cloned()
        .collect()
}

/// The estimate pass: reads the transcripts under home and lists the
/// sessions that hold new messages, oldest first (first message time, then
/// key). It calls no model and writes nothing. has says whether an act id
/// is in the chat already; None means none is. It stops between files when
/// ctx ends.
pub fn scan(
    ctx: &Ctx,
    home: &Path,
    o: &ImportOpts,
    st: &ImportState,
    has: Option<&dyn Fn(&str) -> bool>,
) -> Vec<ImportSession> {
    let mut out: Vec<ImportSession> = Vec::new();
    let mut seen = std::collections::HashSet::new();
    for (src, path) in transcript_files(home, o) {
        if ctx.err().is_some() {
            return Vec::new();
        }
        let Ok(mut r) = read_session(&path, &src, o) else {
            o.leave_out(LeftWhy::Unread);
            continue;
        };
        if seen.contains(&r.key) {
            // Two files with one session id and one name: the second is its
            // own session, keyed by its path (FM-R-80).
            let sum = crate::sha256::digest(path.to_string_lossy().as_bytes());
            let short: String = sum[..4].iter().map(|b| format!("{b:02x}")).collect();
            let key = format!("{}~{short}", r.key);
            if seen.contains(&key) {
                continue;
            }
            r = match read_session_key(&path, &src, o, &key) {
                Ok(r) => r,
                Err(_) => continue,
            };
        }
        seen.insert(r.key.clone());
        let fresh = new_msgs(&r.msgs, st.last.get(&r.key), has);
        if fresh.is_empty() {
            continue;
        }
        out.push(ImportSession {
            key: r.key,
            src,
            path,
            new: fresh.len(),
            first: fresh[0].ts,
            title: String::new(),
            total: 0,
        });
    }
    out.sort_by(|a, b| a.first.cmp(&b.first).then_with(|| a.key.cmp(&b.key)));
    out
}

/// Sessions and messages.
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct ImportCount {
    pub sessions: usize,
    pub messages: usize,
}

/// Counts the sessions and messages of a scan, all and by source.
pub fn totals(ss: &[ImportSession]) -> (ImportCount, BTreeMap<String, ImportCount>) {
    let mut all = ImportCount::default();
    let mut by: BTreeMap<String, ImportCount> = BTreeMap::new();
    for s in ss {
        all.sessions += 1;
        all.messages += s.new;
        let c = by.entry(s.src.clone()).or_default();
        c.sessions += 1;
        c.messages += s.new;
    }
    (all, by)
}

pub fn plural(n: i64, one: &str) -> String {
    if n == 1 {
        format!("{n} {one}")
    } else {
        format!("{n} {one}s")
    }
}

/// The estimate as the owner reads it.
pub fn describe(ss: &[ImportSession]) -> String {
    let (all, by) = totals(ss);
    let mut b = format!(
        "past chats: {} (about {})\n",
        all.sessions,
        plural(all.messages as i64, "message")
    );
    for src in [SRC_CLAUDE, SRC_CODEX] {
        if let Some(c) = by.get(src) {
            b.push_str(&format!(
                "  {src}: {}, {}\n",
                plural(c.sessions as i64, "chat"),
                plural(c.messages as i64, "message")
            ));
        }
    }
    b
}

/// Records that the owner said no. The command still works later.
pub fn decline(dir: &Path) -> Result<(), String> {
    update_import_state(dir, |st| {
        st.decision = "declined".into();
        st.offered = true;
        Ok(())
    })
}

/// Pauses or lifts the pause. A pause stops a running import at its next
/// message.
pub fn set_paused(dir: &Path, paused: bool) -> Result<(), String> {
    update_import_state(dir, |st| {
        st.paused = paused;
        Ok(())
    })
}

// ---- the import ----
//
// Import with no queue. An import scans, then logs each
// session's messages at once, every one under the store's short lock, so it
// shares the store with every other writer and never waits for a queue to
// be drained. The status in import.json says how far it is and accounts for
// every counted message: logged, already in the store, or left out.

/// Counts one import run.
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct ImportResult {
    /// Written now.
    pub logged: i64,
    /// In the store already.
    pub had: i64,
    /// Left out: the session was skipped or unreadable when its turn came.
    pub left: i64,
    /// The owner paused the run before the end.
    pub stopped: bool,
}

#[cfg(test)]
thread_local! {
    /// Runs as an import starts, for a test.
    pub(crate) static IMPORT_START_HOOK: std::cell::RefCell<Option<Box<dyn Fn()>>> =
        std::cell::RefCell::new(None);
}

/// How many messages an import logs between two writes of its progress to
/// import.json.
const IMPORT_PROGRESS_EVERY: usize = 25;

/// Logs the sessions the scan found into the store at cfg.dir. Each session
/// is read outside the lock; each message is checked and logged in one
/// short-lock write, so a message another writer logged meanwhile is never
/// logged twice. A pause (`set_paused`) stops it at the next message; a run
/// made again goes on by message ids. skip are the dirs whose sessions are
/// never taken, besides the store's own and its branches'. The result
/// counts what the run did, also when it returns an error.
pub fn import_now(
    ctx: &Ctx,
    cfg: Config,
    o: &ImportOpts,
    ss: &[ImportSession],
    skip: &[String],
) -> (ImportResult, Option<String>) {
    let dir = cfg.dir.clone();
    let mut res = ImportResult::default();
    let total: i64 = ss.iter().map(|s| s.new as i64).sum();
    if let Err(e) = update_import_state(&dir, |st| {
        st.decision = "accepted".into();
        st.offered = true;
        st.paused = false;
        st.from = o.from.clone();
        st.tools = o.tools;
        st.map = o.map.iter().map(|m| format!("{}={}", m.old, m.new)).collect();
        st.since = o.since.map(secs_text).unwrap_or_default();
        st.total = total;
        st.done = 0;
        st.had = 0;
        st.left = 0;
        st.running = true;
        st.run_pid = std::process::id() as i64;
        Ok(())
    }) {
        return (res, Some(e));
    }
    let err = import_run(ctx, cfg, o, ss, skip, &mut res);
    let _ = update_import_state(&dir, |st| {
        st.running = false;
        st.run_pid = 0;
        Ok(())
    });
    (res, err)
}

/// The body of import_now, between marking the run and clearing the mark.
fn import_run(
    ctx: &Ctx,
    cfg: Config,
    o: &ImportOpts,
    ss: &[ImportSession],
    skip: &[String],
    res: &mut ImportResult,
) -> Option<String> {
    let dir = cfg.dir.clone();
    #[cfg(test)]
    IMPORT_START_HOOK.with(|h| {
        if let Some(f) = h.borrow().as_ref() {
            f()
        }
    });
    let mut c = match Chat::open(cfg) {
        Ok(c) => c,
        Err(e) => return Some(e),
    };
    let mut lo = o.clone();
    lo.skip = vec![dir.to_string_lossy().into_owned()];
    lo.skip.extend(skip.iter().cloned());
    lo.skip.extend(super::branch::folder_list(&dir));
    lo.skip_sessions = super::live::load_skip(&super::live::skip_list_path(&dir));
    lo.left_out = None;
    lo.dir = String::new();

    // What the run did since the last flush, added to import.json by flush.
    let mut pend = ImportResult::default();
    let mut last: BTreeMap<String, i64> = BTreeMap::new();
    let flush = |pend: &mut ImportResult, last: &mut BTreeMap<String, i64>| -> Result<(), String> {
        let p = std::mem::take(pend);
        let lt = std::mem::take(last);
        update_import_state(&dir, |st| {
            st.done += p.logged;
            st.had += p.had;
            st.left += p.left;
            for (k, t) in lt {
                let newer = st.last.get(&k).and_then(|l| parse_import_time(l)).is_none_or(|old| old < t);
                if newer {
                    st.last.insert(k, secs_text(t));
                }
            }
            Ok(())
        })
    };
    let paused = || read_import_state(&dir).is_ok_and(|st| st.paused);
    let out = |c: &mut Chat, err: Option<String>| {
        c.close();
        err
    };
    for s in ss {
        if let Some(e) = ctx.err() {
            let _ = flush(&mut pend, &mut last);
            return out(&mut c, Some(e.text().to_string()));
        }
        if paused() {
            res.stopped = true;
            let err = flush(&mut pend, &mut last).err();
            return out(&mut c, err);
        }
        let lout = std::sync::Arc::new(Mutex::new(LeftOut::default()));
        lo.left_out = Some(lout.clone());
        let r = read_session_key(&s.path, &s.src, &lo, &s.key);
        lo.left_out = None;
        let l = *lout.lock().unwrap_or_else(|e| e.into_inner());
        let r = match r {
            Ok(r) if l.branch + l.skip_list + l.own + l.unread == 0 => r,
            _ => {
                pend.left += s.new as i64;
                res.left += s.new as i64;
                continue;
            }
        };
        let mut logged = 0i64;
        for (k, m) in r.msgs.iter().enumerate() {
            if k > 0 && k % IMPORT_PROGRESS_EVERY == 0 {
                if let Err(e) = flush(&mut pend, &mut last) {
                    return out(&mut c, Some(e));
                }
                if paused() {
                    res.stopped = true;
                    return out(&mut c, None);
                }
            }
            match c.append_imported_once(m) {
                Err(e) => {
                    let _ = flush(&mut pend, &mut last);
                    return out(&mut c, Some(e));
                }
                Ok(false) => {}
                Ok(true) => {
                    logged += 1;
                    pend.logged += 1;
                    res.logged += 1;
                    if last.get(&s.key).is_none_or(|t| m.ts > *t) {
                        last.insert(s.key.clone(), m.ts);
                    }
                }
            }
        }
        // The scan counted s.new messages the store did not hold; what this
        // run did not log, another writer logged meanwhile.
        let had = s.new as i64 - logged;
        if had > 0 {
            pend.had += had;
            res.had += had;
        }
    }
    let err = flush(&mut pend, &mut last).err();
    out(&mut c, err)
}

/// Whether pid is a running process of this user.
fn process_alive(pid: i64) -> bool {
    if pid <= 0 || pid > i32::MAX as i64 {
        return false;
    }
    // SAFETY: signal 0 sends nothing; it only asks whether pid can be signalled.
    unsafe { libc::kill(pid as libc::pid_t, 0) == 0 }
}

// ---- the command ----

/// The words of coppice steward import.
#[derive(Default)]
pub struct ImportFlags {
    pub from: String,
    pub since: String,
    dry: bool,
    pause: bool,
    resume: bool,
    status: bool,
    tools: bool,
    chosen: bool,
    many: bool,
    /// Dirs whose sessions are never taken, besides the steward dir.
    pub skip: Vec<String>,
}

impl ImportFlags {
    pub fn new() -> ImportFlags {
        ImportFlags {
            from: "all".into(),
            ..Default::default()
        }
    }

    pub fn set(&mut self, a: &str) {
        match a {
            "--tools" => {
                self.tools = true;
                return;
            }
            "--dry-run" => self.dry = true,
            "--pause" => self.pause = true,
            "--resume" => self.resume = true,
            "--status" => self.status = true,
            _ => {}
        }
        if self.chosen {
            self.many = true;
        }
        self.chosen = true;
    }
}

/// coppice steward import. It reads transcripts under HOME and logs their
/// messages at once (FM-R-71; there is no queue).
pub fn run_import(
    dir: &Path,
    f: &ImportFlags,
    as_json: bool,
    out: &mut dyn Write,
    errw: &mut dyn Write,
) -> i32 {
    run_import_in(dir, f, as_json, None, out, errw)
}

/// run_import with the home dir given; None reads $HOME. A test gives its
/// scratch home.
pub fn run_import_in(
    dir: &Path,
    f: &ImportFlags,
    as_json: bool,
    home: Option<&Path>,
    out: &mut dyn Write,
    errw: &mut dyn Write,
) -> i32 {
    if as_json && !f.status {
        // --json alone is not a mode: it must never start an import (IM-R-9).
        let _ = writeln!(errw, "--json goes with --status");
        return 1;
    }
    if f.many {
        let _ = writeln!(
            errw,
            "import takes one of --dry-run, --pause, --resume and --status"
        );
        return 1;
    }
    if f.from != "claude" && f.from != "codex" && f.from != "all" {
        let _ = writeln!(
            errw,
            "--from needs claude, codex or all, not {}",
            crate::sys::go_quote(&f.from)
        );
        return 1;
    }
    let routed: Vec<String> = super::branch::folder_list(dir);
    let mut o = ImportOpts {
        from: f.from.clone(),
        since: None,
        tools: f.tools,
        skip: {
            let mut v = f.skip.clone();
            v.push(dir.to_string_lossy().into_owned());
            v.extend(routed.iter().cloned());
            v
        },
        skip_sessions: super::live::load_skip(&super::live::skip_list_path(dir)),
        routed,
        left_out: Some(Default::default()),
        ..Default::default()
    };
    if !f.since.is_empty() {
        match parse_day(&f.since) {
            Some(t) => o.since = Some(t),
            None => {
                let _ = writeln!(
                    errw,
                    "--since needs a date like 2026-03-01, not {}",
                    crate::sys::go_quote(&f.since)
                );
                return 1;
            }
        }
    }
    if f.pause || f.resume {
        // Pause stops a running import at its next message. Resume lifts
        // the pause and imports again: a run goes on by message ids, so
        // nothing is logged twice (there is no queue).
        if let Err(e) = set_paused(dir, f.pause) {
            let _ = writeln!(
                errw,
                "cannot write the import state in {}: {e}",
                dir.display()
            );
            return 1;
        }
        let st = read_import_state(dir).unwrap_or_default();
        let mut line = format!("import {}", if f.pause { "paused" } else { "resumed" });
        if st.total > 0 {
            line.push_str(&format!(" ({})", st.progress()));
        }
        let _ = writeln!(out, "{line}");
        if f.pause {
            return 0;
        }
    }
    if f.status {
        let st = match read_import_state(dir) {
            Ok(s) => s,
            Err(e) => {
                let _ = writeln!(
                    errw,
                    "cannot read the import state in {}: {e}",
                    dir.display()
                );
                return 1;
            }
        };
        if as_json {
            let _ = writeln!(
                out,
                "{}",
                serde_json::to_string(&status_of(&st)).unwrap_or_default()
            );
            return 0;
        }
        let _ = writeln!(out, "import: {}", st.word());
        if st.total > 0 {
            let _ = writeln!(out, "progress: {}", st.progress());
        }
        return 0;
    }
    let home = match home {
        Some(h) => h.to_path_buf(),
        None => match std::env::var_os("HOME").filter(|h| !h.is_empty()) {
            Some(h) => PathBuf::from(h),
            None => {
                let _ = writeln!(errw, "cannot find the home dir: $HOME is not defined");
                return 1;
            }
        },
    };
    import_at(dir, &home, &o, f, out, errw)
}

/// The scan and the import of coppice steward import, for the transcripts
/// under home.
pub fn import_at(
    dir: &Path,
    home: &Path,
    o: &ImportOpts,
    f: &ImportFlags,
    out: &mut dyn Write,
    errw: &mut dyn Write,
) -> i32 {
    let st = match read_import_state(dir) {
        Ok(s) => s,
        Err(e) => {
            let _ = writeln!(
                errw,
                "cannot read the import state in {}: {e}",
                dir.display()
            );
            return 1;
        }
    };
    let chat = Chat::open_read_only(dir).ok();
    let has = chat.as_ref().map(|c| move |a: &str| c.has_act(a));
    let ss = scan(
        &Ctx::background(),
        home,
        o,
        &st,
        has.as_ref().map(|h| h as &dyn Fn(&str) -> bool),
    );
    let _ = write!(out, "{}", describe(&ss));
    let _ = write!(out, "{}", o.left_out_lines());
    if f.dry {
        let _ = writeln!(out, "nothing was changed");
        return 0;
    }
    if ss.is_empty() {
        let _ = writeln!(out, "nothing to import");
        return 0;
    }
    let cfg = Config { dir: dir.to_path_buf(), ..Default::default() };
    let (res, err) = import_now(&Ctx::background(), cfg, o, &ss, &f.skip);
    let _ = writeln!(out, "logged: {}", plural(res.logged, "message"));
    if res.had > 0 {
        let _ = writeln!(out, "already in the store: {}", plural(res.had, "message"));
    }
    if res.left > 0 {
        let _ = writeln!(
            out,
            "left out: {} (their chats were skipped or unreadable)",
            plural(res.left, "message")
        );
    }
    if let Some(e) = err {
        let _ = writeln!(
            errw,
            "import stopped: {e}\nRun the import again: it goes on where it stopped."
        );
        return 1;
    }
    if res.stopped {
        let _ = writeln!(out, "paused: run coppice steward import --resume to go on");
    }
    0
}

/// under_any for the branch module.
pub(crate) fn under_any_pub(dir: &str, dirs: &[String]) -> bool {
    under_any(dir, dirs)
}
