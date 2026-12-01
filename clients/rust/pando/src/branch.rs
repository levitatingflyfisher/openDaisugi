//! Branches, flat since 14 Nov 2026. The twin of Go's pando branch.go.
//!
//! A long-running agent (a project lead the steward starts) gets a branch: a
//! store of its own inside the store, <store>/branches/<label>/, with the
//! same layout. Branches are one level deep; a branch never holds a branch.
//! Everything a lead says goes into its branch, never into the log above
//! it. A lead sees its branch; the store sees every branch.
//!
//! A branch is the lead's folder: <store>/branches/<label>/folder holds one
//! absolute dir, and a chat whose working dir is inside it is that branch's.
//! A process that carries the branch marker (BRANCH_VAR, which coppice sets
//! when it starts a lead pane) is that branch's wherever it runs. Anything
//! else is the store's.
//!
//! A branch is not a second store (PD-R-2 stands): it lives inside one
//! store, and no code reads two stores.

use std::collections::{BTreeMap, HashMap};
use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime};

use super::chat::{date_text, flat, Chat, Clock, Config, RedoSet, Summarizer, ERR_LOCKED};
use super::ctx::Ctx;
use super::fsutil::{clip, ensure_dir_plain, json_str, write_atomic};
use super::live::open_wait;
use super::recall::{Embed, RecallHit, Searched, RECALL_MAX};
use super::store::no_link;
use super::tend::{redo_calls, tend_calls, TendRun};
use crate::sys::go_quote;

/// The dir under a store that holds its branches.
pub const BRANCHES_DIR: &str = "branches";
/// Marks a branch dir and holds its state.
pub const BRANCH_FILE: &str = "branch.json";
/// The file in a branch dir that names its folder.
pub const FOLDER_FILE: &str = "folder";
/// Names the branch of this process.
pub const BRANCH_VAR: &str = "DAISUGI_PANDO_BRANCH";
pub const BRANCH_OPEN: &str = "open";
pub const BRANCH_CLOSED: &str = "closed";
/// Caps the text of one branch line in a view.
pub const BRANCH_LINE_BYTES: usize = 200;
/// Starts the branch lines of a view.
pub const BRANCH_LINES_HEAD: &str =
    "Branches below (the newest summary of each live branch; recall searches them, zoom with branch reads them):\n";

/// branch.json. path is the name the branch was made with; a store that
/// was flattened keeps the old path here, and the dir name is what names
/// the branch.
#[derive(Clone, Default, Debug)]
pub struct BranchInfo {
    pub path: String,
    pub created: String,
    pub state: String,
    pub closed: String,
}

impl BranchInfo {
    fn encode(&self) -> String {
        let mut s = format!(
            "{{\"path\":{},\"created\":{},\"state\":{}",
            json_str(&self.path),
            json_str(&self.created),
            json_str(&self.state)
        );
        if !self.closed.is_empty() {
            s.push_str(&format!(",\"closed\":{}", json_str(&self.closed)));
        }
        s.push_str("}\n");
        s
    }
}

/// Whether label can name a branch: a letter or digit, then letters,
/// digits, dot, dash and underscore, 64 at most; not "..".
pub fn valid_label(label: &str) -> bool {
    let b = label.as_bytes();
    if b.is_empty() || b.len() > 64 || label == ".." {
        return false;
    }
    if !b[0].is_ascii_alphanumeric() {
        return false;
    }
    b[1..].iter().all(|c| c.is_ascii_alphanumeric() || matches!(c, b'.' | b'_' | b'-'))
}

/// Why a branch name with a "/" is refused.
const NESTED_WHY: &str = "branches are one level deep: give one label, such as payments or payments.ui";

/// Checks a branch name and returns it as its one label. It refuses an
/// empty name, a path with a "/" (branches are one level deep) and a label
/// that is not valid.
pub fn parse_branch(name: &str) -> Result<Vec<String>, String> {
    if name.is_empty() {
        return Err("the branch is empty".into());
    }
    let parts: Vec<&str> = name.split('/').collect();
    if parts.len() > 1 && parts.iter().all(|p| valid_label(p)) {
        return Err(format!("bad branch {}: {NESTED_WHY}", go_quote(name)));
    }
    if !valid_label(name) {
        return Err(format!(
            "bad branch {}: a label is letters, digits, dot, dash and underscore, 1 to 64, starting with a letter or digit",
            go_quote(name)
        ));
    }
    Ok(vec![name.to_string()])
}

/// The dir of the branch name in the store in store_dir. Neither the
/// branches dir nor the branch may be a symbolic link. It does not say
/// whether the branch exists.
pub fn branch_dir(store_dir: &Path, name: &str) -> Result<PathBuf, String> {
    parse_branch(name)?;
    no_link(store_dir, &[BRANCHES_DIR, name])?;
    Ok(store_dir.join(BRANCHES_DIR).join(name))
}

/// branch_dir for a branch that exists: a real dir that holds branch.json.
pub fn existing_branch(store_dir: &Path, name: &str) -> Result<PathBuf, String> {
    let d = branch_dir(store_dir, name)?;
    if !is_branch(&d) {
        return Err(format!("no branch {name}"));
    }
    Ok(d)
}

/// Whether dir is a branch: a real dir with a branch.json.
pub fn is_branch(dir: &Path) -> bool {
    std::fs::symlink_metadata(dir.join(BRANCH_FILE)).is_ok_and(|m| m.file_type().is_file())
}

/// Reads branch.json.
pub fn read_branch(dir: &Path) -> Result<BranchInfo, std::io::Error> {
    let b = std::fs::read(dir.join(BRANCH_FILE))?;
    let v: serde_json::Value = serde_json::from_slice(&b)
        .map_err(|e| std::io::Error::new(std::io::ErrorKind::InvalidData, e.to_string()))?;
    let s = |k: &str| v.get(k).and_then(|x| x.as_str()).unwrap_or("").to_string();
    let mut bi = BranchInfo { path: s("path"), created: s("created"), state: s("state"), closed: s("closed") };
    if bi.state.is_empty() {
        bi.state = BRANCH_OPEN.into();
    }
    Ok(bi)
}

fn write_branch(dir: &Path, bi: &BranchInfo) -> Result<(), String> {
    write_atomic(&dir.join(BRANCH_FILE), bi.encode().as_bytes())
}

fn now_of(now: &Option<Clock>) -> SystemTime {
    match now {
        Some(f) => f(),
        None => SystemTime::now(),
    }
}

/// Makes the branch when it is missing, with its branch.json, and returns
/// its dir. A closed branch stays closed (F5): only a new lead opens it
/// again (reopen_branch).
pub fn ensure_branch(store_dir: &Path, name: &str, now: &Option<Clock>) -> Result<PathBuf, String> {
    ensure_branch_with(store_dir, name, now, false)
}

/// ensure_branch that also opens a closed branch again: a new lead.
pub fn reopen_branch(store_dir: &Path, name: &str, now: &Option<Clock>) -> Result<PathBuf, String> {
    ensure_branch_with(store_dir, name, now, true)
}

fn ensure_branch_with(store_dir: &Path, name: &str, now: &Option<Clock>, reopen: bool) -> Result<PathBuf, String> {
    let d = branch_dir(store_dir, name)?;
    ensure_dir_plain(&d)?;
    no_link(store_dir, &[BRANCHES_DIR, name])?;
    let bi = match read_branch(&d) {
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => BranchInfo {
            path: name.to_string(),
            created: date_text(now_of(now)),
            state: BRANCH_OPEN.into(),
            closed: String::new(),
        },
        Err(e) => return Err(e.to_string()),
        Ok(bi) if bi.state == BRANCH_OPEN || !reopen => return Ok(d),
        Ok(mut bi) => {
            bi.state = BRANCH_OPEN.into();
            bi.closed.clear();
            bi
        }
    };
    write_branch(&d, &bi)?;
    Ok(d)
}

/// Marks a branch closed. Its messages stay and recall finds them; the view
/// above no longer names it.
pub fn close_branch(store_dir: &Path, name: &str, now: &Option<Clock>) -> Result<(), String> {
    let d = existing_branch(store_dir, name)?;
    let mut bi = read_branch(&d).map_err(|e| e.to_string())?;
    if bi.state == BRANCH_CLOSED {
        return Ok(());
    }
    bi.state = BRANCH_CLOSED.into();
    bi.closed = date_text(now_of(now));
    write_branch(&d, &bi)
}

/// Names the branches of the store in dir, sorted. A branch dir has no
/// branches, so it lists none.
pub fn list_branches(dir: &Path) -> Vec<String> {
    if no_link(dir, &[BRANCHES_DIR]).is_err() {
        return Vec::new();
    }
    let Ok(rd) = std::fs::read_dir(dir.join(BRANCHES_DIR)) else {
        return Vec::new();
    };
    let mut out = Vec::new();
    for e in rd.flatten() {
        let name = e.file_name().to_string_lossy().into_owned();
        if !e.file_type().is_ok_and(|t| t.is_dir()) || !valid_label(&name) {
            continue;
        }
        if is_branch(&dir.join(BRANCHES_DIR).join(&name)) {
            out.push(name);
        }
    }
    out.sort();
    out
}

// ---- the folder: which chats belong to which branch ----

fn folder_ok(f: &str) -> bool {
    f.starts_with('/') && !f.contains(['\r', '\n'])
}

/// The folder of a branch, or "" when none is set or the file is not one
/// absolute path.
pub fn branch_folder(store_dir: &Path, name: &str) -> String {
    let Ok(d) = branch_dir(store_dir, name) else { return String::new() };
    if no_link(&d, &[FOLDER_FILE]).is_err() {
        return String::new();
    }
    let Ok(b) = std::fs::read(d.join(FOLDER_FILE)) else { return String::new() };
    let text = String::from_utf8_lossy(&b);
    let f = text.trim();
    if !folder_ok(f) {
        return String::new();
    }
    crate::sys::clean(f)
}

/// Maps each branch of the store that has a folder to it.
pub fn branch_folders(store_dir: &Path) -> BTreeMap<String, String> {
    let mut out = BTreeMap::new();
    for b in list_branches(store_dir) {
        let f = branch_folder(store_dir, &b);
        if !f.is_empty() {
            out.insert(b, f);
        }
    }
    out
}

/// The folders of the store's branches, sorted: the importer leaves the
/// chats in them alone.
pub fn folder_list(store_dir: &Path) -> Vec<String> {
    let mut out: Vec<String> = branch_folders(store_dir).into_values().collect();
    out.sort();
    out
}

fn under(a: &str, b: &str) -> bool {
    super::import::under_any_pub(a, &[b.to_string()])
}

/// Whether a and b are the same dir or one holds the other.
pub fn nests(a: &str, b: &str) -> bool {
    under(a, b) || under(b, a)
}

/// Makes the branch when it is missing (and opens it again when closed: a
/// lead starts in it) and sets its folder. The folder must be absolute. It
/// refuses a folder that is, holds or sits inside another branch's folder:
/// a chat must have one branch.
pub fn set_branch_folder(store_dir: &Path, name: &str, folder: &str) -> Result<(), String> {
    set_branch_folder_with(store_dir, name, folder, true)
}

/// set_branch_folder; reopen false leaves a closed branch closed (flatten
/// sets folders and opens nothing).
pub(crate) fn set_branch_folder_with(store_dir: &Path, name: &str, folder: &str, reopen: bool) -> Result<(), String> {
    parse_branch(name)?;
    if !folder_ok(folder) {
        return Err(format!("the folder must be an absolute path, not {}", go_quote(folder)));
    }
    let folder = crate::sys::clean(folder);
    for (b, f) in branch_folders(store_dir) {
        if b != name && nests(&folder, &f) {
            return Err(format!(
                "the folder {folder} nests with {f}, the folder of branch {b}: a chat must have one branch"
            ));
        }
    }
    let d = ensure_branch_with(store_dir, name, &None, reopen)?;
    no_link(&d, &[FOLDER_FILE])?;
    write_atomic(&d.join(FOLDER_FILE), format!("{folder}\n").as_bytes())
}

fn longest_under(folders: &BTreeMap<String, String>, cwd: &str) -> String {
    if cwd.is_empty() || !cwd.starts_with('/') {
        return String::new();
    }
    let mut best = (String::new(), -1i64);
    for (b, f) in folders {
        if under(cwd, f) && f.len() as i64 > best.1 {
            best = (b.clone(), f.len() as i64);
        }
    }
    best.0
}

/// The branch whose folder holds cwd, or "".
pub fn branch_for_cwd(store_dir: &Path, cwd: &str) -> String {
    if cwd.is_empty() || !cwd.starts_with('/') {
        return String::new();
    }
    longest_under(&branch_folders(store_dir), cwd)
}

/// The branch of a chat: the marker when it is set, else the branch whose
/// folder holds cwd, else "" (the store).
pub fn session_branch(store_dir: &Path, marker: &str, cwd: &str) -> String {
    let m = marker.trim();
    if !m.is_empty() {
        return m.to_string();
    }
    branch_for_cwd(store_dir, cwd)
}

// ---- the stores tend builds ----

/// Whether dir holds a log.
pub fn has_main(dir: &Path) -> bool {
    dir.join("main").is_dir()
}

/// A branch of a store. rel is how a command names it: "branches/payments/".
pub struct SubStore {
    pub rel: String,
    pub dir: PathBuf,
}

/// Every branch of the store in dir that holds messages.
pub fn sub_stores(dir: &Path) -> Vec<SubStore> {
    list_branches(dir)
        .into_iter()
        .filter_map(|b| {
            let bd = dir.join(BRANCHES_DIR).join(&b);
            has_main(&bd).then(|| SubStore { rel: format!("{BRANCHES_DIR}/{b}/"), dir: bd })
        })
        .collect()
}

/// Builds the pending nodes of every branch of a store with s. It returns
/// how many nodes it built and the first error.
pub fn tend_branches(ctx: &Ctx, store_dir: &Path, s: &dyn Summarizer, max: usize, now: Option<Clock>) -> (usize, Option<String>) {
    let mut run = TendRun::default();
    let err = tend_branches_calls(ctx, store_dir, s, max, now, &mut run);
    (run.built, err)
}

/// `tend_branches` that counts into run. max caps the model calls of this
/// run across the branches, counted from run.spent at the start.
pub fn tend_branches_calls(
    ctx: &Ctx,
    store_dir: &Path,
    s: &dyn Summarizer,
    max: usize,
    now: Option<Clock>,
    run: &mut TendRun,
) -> Option<String> {
    let start = run.spent;
    for ss in sub_stores(store_dir) {
        let mut left = 0;
        if max > 0 {
            if run.spent - start >= max {
                break;
            }
            left = max - (run.spent - start);
        }
        if let Some(e) = tend_dir_calls(ctx, &ss.dir, s, left, now.clone(), run) {
            return Some(e);
        }
    }
    None
}

/// Builds the pending nodes of the store in dir with s. A store another
/// process has open is left for that process (0, None).
pub fn tend_dir(ctx: &Ctx, dir: &Path, s: &dyn Summarizer, max: usize, now: Option<Clock>) -> (usize, Option<String>) {
    let mut run = TendRun::default();
    let err = tend_dir_calls(ctx, dir, s, max, now, &mut run);
    (run.built, err)
}

fn tend_dir_calls(ctx: &Ctx, dir: &Path, s: &dyn Summarizer, max: usize, now: Option<Clock>, run: &mut TendRun) -> Option<String> {
    let mut c = match Chat::open(Config { dir: dir.to_path_buf(), now, ..Default::default() }) {
        Ok(c) => c,
        Err(e) if e == ERR_LOCKED => return None,
        Err(e) => return Some(e),
    };
    let r = tend_calls(ctx, &mut c, s, max, run);
    c.close();
    r
}

/// `redo_calls` over the branches of a store (sub_stores).
pub fn redo_branches(
    ctx: &Ctx,
    store_dir: &Path,
    s: &dyn Summarizer,
    set: RedoSet,
    max: usize,
    now: Option<Clock>,
    run: &mut TendRun,
) -> Option<String> {
    let start = run.spent;
    for ss in sub_stores(store_dir) {
        let mut left = 0;
        if max > 0 {
            if run.spent - start >= max {
                break;
            }
            left = max - (run.spent - start);
        }
        let d = ss.dir;
        let mut c = match Chat::open(Config { dir: d.clone(), now: now.clone(), ..Default::default() }) {
            Ok(c) => c,
            Err(e) if e == ERR_LOCKED => {
                run.locked.push(d);
                continue;
            }
            Err(e) => return Some(e),
        };
        let r = redo_calls(ctx, &mut c, s, set, left, run);
        c.close();
        if r.is_some() {
            return r;
        }
    }
    None
}

// ---- the scope of a process ----

/// What a process may read: dir and, for the store, its branches. branch is
/// its branch ("" for the store itself). worker says the process is a
/// short worker of the branch: search and zoom only, no view, and nothing
/// logged. closed says the process may read nothing.
#[derive(Clone, Default, Debug)]
pub struct Scope {
    pub store: PathBuf,
    pub dir: PathBuf,
    pub branch: String,
    pub worker: bool,
    pub closed: bool,
    pub why: String,
}

/// The scope of a process with getenv over the store in store_dir. No
/// marker is the store. A worker with no branch is closed. A branch marker
/// that is bad, a link or not there is closed: never the store above.
pub fn scope_of(store_dir: &Path, getenv: Option<&dyn Fn(&str) -> String>) -> Scope {
    let mut sc = Scope { store: store_dir.to_path_buf(), dir: store_dir.to_path_buf(), ..Default::default() };
    let Some(g) = getenv else {
        return sc;
    };
    let skip = super::live::skip_on(getenv);
    let branch = g(BRANCH_VAR).trim().to_string();
    if branch.is_empty() {
        if skip {
            sc.closed = true;
            sc.why = super::mcp::CLOSED_TEXT.into();
            sc.dir = PathBuf::new();
        }
        return sc;
    }
    sc.branch = branch.clone();
    sc.worker = skip;
    match existing_branch(store_dir, &branch) {
        Ok(d) => sc.dir = d,
        Err(e) => {
            sc.closed = true;
            sc.why = format!("The memory is closed to this process: its branch {branch} cannot be read ({e}).");
            sc.dir = PathBuf::new();
        }
    }
    sc
}

impl Scope {
    /// Resolves a branch named from the scope ("" is the scope itself) to an
    /// existing dir inside it. The store reaches each branch; a branch
    /// reaches itself only.
    pub fn below(&self, name: &str) -> Result<PathBuf, String> {
        if name.is_empty() {
            return Ok(self.dir.clone());
        }
        parse_branch(name)?;
        if !self.branch.is_empty() {
            if name == self.branch {
                return Ok(self.dir.clone());
            }
            return Err(format!("no branch {name} in branch {}: a branch holds no branch", self.branch));
        }
        existing_branch(&self.dir, name)
    }
}

/// Sends each chat's messages to the branch of its folder. The follow
/// service and the hooks of an unmarked chat use it over the store they
/// hold open; a branch chat is never routed again.
pub struct Router {
    store: PathBuf,
    now: Option<Clock>,
    folders: BTreeMap<String, String>,
    open: HashMap<String, Chat>,
    pub wait: Duration,
}

impl Router {
    /// The router of the store in dir. For a branch it routes nothing.
    pub fn new(dir: &Path, now: Option<Clock>) -> Router {
        let folders = if is_branch(dir) { BTreeMap::new() } else { branch_folders(dir) };
        Router { store: dir.to_path_buf(), now, folders, open: HashMap::new(), wait: Duration::from_secs(3) }
    }

    /// The branch whose folder holds cwd, or "" (the store).
    pub fn target(&self, cwd: &str) -> String {
        if self.folders.is_empty() {
            return String::new();
        }
        longest_under(&self.folders, cwd)
    }

    /// The branch chat that takes the messages of branch, made when
    /// missing and opened for writing once per router.
    pub fn chat(&mut self, branch: &str) -> Result<&mut Chat, String> {
        if !self.open.contains_key(branch) {
            let d = ensure_branch(&self.store, branch, &self.now)?;
            let now = self.now.clone();
            let c = open_wait(|| Config { dir: d.clone(), now: now.clone(), ..Default::default() }, self.wait)?;
            self.open.insert(branch.to_string(), c);
        }
        Ok(self.open.get_mut(branch).expect("opened"))
    }
}

impl Drop for Router {
    fn drop(&mut self) {
        for (_, mut c) in self.open.drain() {
            c.close();
        }
    }
}

// ---- reading branches ----

/// The part of a view that names the live branches of the store in dir,
/// one line each. "" when no branch is open. A closed branch is left out;
/// recall still finds it.
pub fn branch_lines(dir: &Path) -> String {
    let mut b = String::new();
    for name in list_branches(dir) {
        let d = dir.join(BRANCHES_DIR).join(&name);
        match read_branch(&d) {
            Ok(bi) if bi.state == BRANCH_OPEN => {}
            _ => continue,
        }
        if b.is_empty() {
            b.push_str(BRANCH_LINES_HEAD);
        }
        b.push_str(&format!("- {}: {}\n", name, branch_newest(&d)));
    }
    b
}

fn branch_newest(dir: &Path) -> String {
    const NONE: &str = "(no message yet)";
    if !has_main(dir) {
        return NONE.into();
    }
    let Ok(c) = Chat::open_read_only(dir) else {
        return NONE.into();
    };
    if c.count() == 0 {
        return NONE.into();
    }
    let roots = c.roots();
    if let Some(n) = roots.last().and_then(|r| c.node(*r)) {
        return clip(&flat(&n.shown()), BRANCH_LINE_BYTES).to_string();
    }
    match c.message(c.count() - 1) {
        Ok(m) => clip(&flat(&m.text), BRANCH_LINE_BYTES).to_string(),
        Err(_) => NONE.into(),
    }
}

/// One line of `daisugi pando branches`.
pub struct BranchRow {
    pub path: String,
    pub state: String,
    pub messages: i64,
    pub folder: String,
    pub newest: String,
}

/// Every branch of the store in dir.
pub fn branch_rows(dir: &Path) -> Vec<BranchRow> {
    let mut out = Vec::new();
    for p in list_branches(dir) {
        let d = dir.join(BRANCHES_DIR).join(&p);
        let state = read_branch(&d).map(|b| b.state).unwrap_or_default();
        let mut row = BranchRow { folder: branch_folder(dir, &p), path: p, state, messages: 0, newest: branch_newest(&d) };
        if has_main(&d) {
            if let Ok(c) = Chat::open_read_only(&d) {
                row.messages = c.count();
            }
        }
        out.push(row);
    }
    out
}

/// Recall over the store (or branch) in dir and every branch of it. A hit
/// in a branch has the id "<branch>:<first>+<count>".
pub fn recall_tree(dir: &Path, query: &str, k: usize, embed: Embed) -> Result<Vec<RecallHit>, String> {
    recall_tree_searched(dir, query, k, embed).map(|(h, _)| h)
}

/// recall_tree that also says what it searched (see Go's RecallTreeSearched).
pub fn recall_tree_searched(dir: &Path, query: &str, k: usize, embed: Embed) -> Result<(Vec<RecallHit>, Searched), String> {
    let k = if k == 0 { 8 } else { k.min(RECALL_MAX) };
    let mut seen = Searched::default();
    let mut all = Vec::new();
    if has_main(dir) {
        let top = Chat::open_read_only(dir)?;
        all = top.recall_cands(query, embed);
        let (m, l) = top.recall_size();
        seen.messages += m;
        seen.lines += l;
    } else if let Err(e) = std::fs::metadata(dir) {
        return Err(super::fsutil::path_err("stat", dir, &e));
    }
    for b in list_branches(dir) {
        let Ok(d) = existing_branch(dir, &b) else {
            continue;
        };
        if !has_main(&d) {
            continue;
        }
        let Ok(c) = Chat::open_read_only(&d) else {
            continue;
        };
        seen.branches += 1;
        let (m, l) = c.recall_size();
        seen.messages += m;
        seen.lines += l;
        for mut h in c.recall_cands(query, embed) {
            h.branch = b.clone();
            h.hit.id = format!("{b}:{}", h.hit.id);
            all.push(h);
        }
    }
    super::recall::sort_cands(&mut all);
    all.truncate(k);
    Ok((all.into_iter().map(|c| c.hit).collect(), seen))
}

/// The Claude hook of a lead's chat: one whose process carries the branch
/// marker, or whose working dir is in the branch's folder (see Go's
/// RunBranchHook). SessionStart prints the branch's view. The logging
/// events write the transcript into the branch. A bad name gives nothing;
/// nothing ever goes to the store above.
pub fn run_branch_hook(
    store_dir: &Path,
    branch: &str,
    ev: &super::live::HookEvent,
    skip: &[String],
    now: Option<Clock>,
) -> String {
    if branch_dir(store_dir, branch).is_err() {
        return String::new();
    }
    match ev.event.as_str() {
        "SessionStart" => match existing_branch(store_dir, branch) {
            Ok(d) => super::live::run_hook(&d, ev, skip, now),
            Err(_) => String::new(),
        },
        "UserPromptSubmit" | "Stop" | "SessionEnd" | "PreCompact" | super::turn::TURN_EVENT => {
            if ev.transcript_path.is_empty() && (ev.event != super::turn::TURN_EVENT || ev.messages.is_empty()) {
                return String::new();
            }
            match ensure_branch(store_dir, branch, &now) {
                Ok(d) => super::live::run_hook(&d, ev, skip, now),
                Err(_) => String::new(),
            }
        }
        _ => String::new(),
    }
}

/// The dir of the first branch of dir with nodes to build, or None when
/// none waits.
pub fn pending_sub_dir(dir: &Path) -> Option<PathBuf> {
    sub_stores(dir)
        .into_iter()
        .find(|ss| Chat::open_read_only(&ss.dir).is_ok_and(|c| c.pending() > 0))
        .map(|ss| ss.dir)
}

/// Whether a branch of dir has nodes to build.
pub fn any_pending_sub(dir: &Path) -> bool {
    sub_stores(dir).iter().any(|ss| Chat::open_read_only(&ss.dir).is_ok_and(|c| c.pending() > 0))
}
