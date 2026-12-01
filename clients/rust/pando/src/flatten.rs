//! The one-time move from the old shape to flat
//! branches. The twin of Go's pando flatten.go.
//!
//! The old shape had branches inside branches (<store>/branches/payments/
//! branches/ui/), worker transcripts in children/ at any level, and a
//! session map, branch.sessions. Flatten moves a nested branch whole to the
//! top as one label (payments/ui becomes payments.ui): nothing in it is
//! renumbered or written again. children/ and the session maps go aside to
//! <store>/attic-<date>/, never deleted. A branch's folder comes from its
//! dir routes in the old map when they name exactly one folder.

use std::collections::{BTreeMap, HashMap, HashSet};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant, SystemTime};

use super::branch::*;
use super::chat::{day_text, free_name, lock_dir, Chat, ERR_LOCKED};
use super::live::SKIP_LIST_NAME;
use super::store::no_link;

/// The old session map flatten puts aside.
pub const ROUTE_FILE: &str = "branch.sessions";
/// The old worker transcripts flatten puts aside.
pub const CHILDREN_DIR: &str = "children";

thread_local! {
    /// How long flatten waits for each store's writer. Tests cut it short.
    pub(crate) static FLATTEN_LOCK_WAIT: std::cell::Cell<Duration> = const { std::cell::Cell::new(Duration::from_secs(30)) };
}

/// One nested branch to move.
struct FlatMove {
    /// Where it was, from the store.
    old_rel: String,
    /// Where it is when its turn comes (its parent moved first).
    cur: PathBuf,
    /// Its new label, payments.ui.
    name: String,
}

/// What flatten will do to one store.
struct FlatPlan {
    moves: Vec<FlatMove>,
    /// Paths from the store to put in the attic.
    aside: Vec<String>,
    /// Every dir that holds a log: the store and each branch, for the locks.
    stores: Vec<PathBuf>,
    /// Old branch path ("" for the store) and its dir.
    before: Vec<(String, PathBuf)>,
    /// New label -> the distinct dirs its old dir routes named.
    routes: BTreeMap<String, Vec<String>>,
}

fn lexists(p: &Path) -> bool {
    std::fs::symlink_metadata(p).is_ok()
}

/// The branch dirs right under d/branches in the old shape: a real dir with
/// a good label that holds branch.json or a log.
fn old_branch_dirs(d: &Path) -> Vec<String> {
    if no_link(d, &[BRANCHES_DIR]).is_err() {
        return Vec::new();
    }
    let Ok(rd) = std::fs::read_dir(d.join(BRANCHES_DIR)) else { return Vec::new() };
    let mut out = Vec::new();
    for e in rd.flatten() {
        let name = e.file_name().to_string_lossy().into_owned();
        let bd = d.join(BRANCHES_DIR).join(&name);
        if !e.file_type().is_ok_and(|t| t.is_dir()) || !valid_label(&name) || no_link(d, &[BRANCHES_DIR, &name]).is_err() {
            continue;
        }
        if is_branch(&bd) || has_main(&bd) {
            out.push(name);
        }
    }
    out.sort();
    out
}

/// Reads the store and plans the move. It writes nothing. It refuses a new
/// label that is taken or not a good label.
fn plan_flatten(store: &Path) -> Result<FlatPlan, String> {
    let mut p = FlatPlan {
        moves: Vec::new(),
        aside: Vec::new(),
        stores: vec![store.to_path_buf()],
        before: vec![(String::new(), store.to_path_buf())],
        routes: BTreeMap::new(),
    };
    for f in [CHILDREN_DIR, ROUTE_FILE, SKIP_LIST_NAME] {
        if lexists(&store.join(f)) {
            p.aside.push(f.to_string());
        }
    }
    let top: HashSet<String> = old_branch_dirs(store).into_iter().collect();
    let mut taken: HashMap<String, String> = HashMap::new();
    struct Walk<'a> {
        store: &'a Path,
        top: &'a HashSet<String>,
    }
    #[allow(clippy::too_many_arguments)]
    fn walk(
        w: &Walk,
        p: &mut FlatPlan,
        taken: &mut HashMap<String, String>,
        dir: &Path,
        rel: &str,
        old_path: &str,
        name: &str,
        cur: &Path,
        depth: usize,
    ) -> Result<(), String> {
        p.stores.push(dir.to_path_buf());
        p.before.push((old_path.to_string(), dir.to_path_buf()));
        for f in [CHILDREN_DIR, ROUTE_FILE] {
            if lexists(&dir.join(f)) {
                p.aside.push(format!("{rel}/{f}"));
            }
        }
        if depth > 16 {
            return Err(format!("branch {old_path} is nested too deep to flatten"));
        }
        for sub in old_branch_dirs(dir) {
            let (sub_path, sub_name) = (format!("{old_path}/{sub}"), format!("{name}.{sub}"));
            if !valid_label(&sub_name) {
                return Err(format!(
                    "branch {sub_path} cannot become {}: a label is at most 64 letters, digits, dots, dashes and underscores",
                    crate::sys::go_quote(&sub_name)
                ));
            }
            if w.top.contains(&sub_name) {
                return Err(format!("branch {sub_path} cannot become {sub_name}: a branch of that name is there already"));
            }
            if let Some(prev) = taken.get(&sub_name) {
                return Err(format!("branches {prev} and {sub_path} would both become {sub_name}"));
            }
            taken.insert(sub_name.clone(), sub_path.clone());
            let sub_rel = format!("{rel}/{BRANCHES_DIR}/{sub}");
            p.moves.push(FlatMove { old_rel: sub_rel.clone(), cur: cur.join(BRANCHES_DIR).join(&sub), name: sub_name.clone() });
            let next = w.store.join(BRANCHES_DIR).join(&sub_name);
            walk(w, p, taken, &dir.join(BRANCHES_DIR).join(&sub), &sub_rel, &sub_path, &sub_name, &next, depth + 1)?;
        }
        Ok(())
    }
    let w = Walk { store, top: &top };
    for b in old_branch_dirs(store) {
        let d = store.join(BRANCHES_DIR).join(&b);
        walk(&w, &mut p, &mut taken, &d, &format!("{BRANCHES_DIR}/{b}"), &b, &b, &d, 1)?;
    }
    p.routes = old_dir_routes(store);
    Ok(p)
}

/// The dir routes of the old session map: for each branch (by its new
/// label), the distinct absolute dirs that route to it.
fn old_dir_routes(store: &Path) -> BTreeMap<String, Vec<String>> {
    let mut out: BTreeMap<String, Vec<String>> = BTreeMap::new();
    if no_link(store, &[ROUTE_FILE]).is_err() {
        return out;
    }
    let Ok(data) = std::fs::read(store.join(ROUTE_FILE)) else { return out };
    let mut seen = HashSet::new();
    for line in String::from_utf8_lossy(&data).split('\n') {
        let line = line.strip_suffix('\r').unwrap_or(line);
        let Some((id, br)) = line.split_once('\t') else { continue };
        let (id, br) = (id.trim(), br.trim());
        let Some(d) = id.strip_prefix("dir:") else { continue };
        if br.is_empty() || br == "-" || !d.starts_with('/') {
            continue;
        }
        let name = br.replace('/', ".");
        let d = crate::sys::clean(d);
        if !seen.insert(format!("{name}\t{d}")) {
            continue;
        }
        out.entry(name).or_default().push(d);
    }
    out
}

/// The number of messages in the log in dir; 0 with no log.
fn count_of(dir: &Path) -> Result<i64, String> {
    if !has_main(dir) {
        return Ok(0);
    }
    Ok(Chat::open_read_only(dir)?.count())
}

/// Takes the write lock of every dir, waiting up to FLATTEN_LOCK_WAIT for
/// each. It returns the held locks, or an error naming the first busy dir.
fn lock_all(dirs: &[PathBuf]) -> Result<Vec<std::fs::File>, String> {
    let wait = FLATTEN_LOCK_WAIT.with(|w| w.get());
    let mut held = Vec::new();
    for d in dirs {
        let deadline = Instant::now() + wait;
        loop {
            match lock_dir(&d.join("lock")) {
                Ok(f) => {
                    held.push(f);
                    break;
                }
                Err(e) if e == ERR_LOCKED => {
                    if Instant::now() >= deadline {
                        return Err(format!(
                            "busy: a writer holds {}; nothing was changed. Stop the follow service and the lead panes, then run flatten again",
                            d.display()
                        ));
                    }
                    std::thread::sleep(Duration::from_millis(5));
                }
                Err(e) => return Err(e),
            }
        }
    }
    Ok(held)
}

/// Picks each branch's folder from its old dir routes: the one dir when
/// there is exactly one, and it nests with no other branch's folder. It
/// returns the folders to set and, for every branch left without one, why.
fn choose_folders(
    store: &Path,
    names: &[String],
    routes: &BTreeMap<String, Vec<String>>,
) -> (BTreeMap<String, String>, Vec<(String, String)>) {
    let mut set = BTreeMap::new();
    let mut unset = Vec::new();
    let have = branch_folders(store);
    for n in names {
        if have.contains_key(n) {
            continue;
        }
        match routes.get(n).map(|v| v.as_slice()).unwrap_or(&[]) {
            [] => unset.push((n.clone(), "no dir route".to_string())),
            [d] => {
                set.insert(n.clone(), d.clone());
            }
            ds => unset.push((n.clone(), format!("{} dir routes", ds.len()))),
        }
    }
    // A folder that nests with another is a choice for the owner.
    let mut bad = Vec::new();
    for (n, d) in &set {
        if set.iter().any(|(m, e)| m != n && nests(d, e)) || have.iter().any(|(m, e)| m != n && nests(d, e)) {
            bad.push(n.clone());
        }
    }
    for n in bad {
        if set.remove(&n).is_some() {
            unset.push((n, "its dir route nests with another branch's folder".to_string()));
        }
    }
    unset.sort();
    (set, unset)
}

macro_rules! wl {
    ($w:expr, $($a:tt)*) => {{ let _ = writeln!($w, $($a)*); }};
}

/// `daisugi pando flatten [--dry-run]` over the store in store.
pub fn cli_flatten(out: &mut dyn Write, err: &mut dyn Write, store_name: &str, store: &Path, dry: bool, now: SystemTime) -> i32 {
    if !store.is_dir() {
        wl!(err, "no store {store_name} at {}", store.display());
        return 1;
    }
    let p = match plan_flatten(store) {
        Ok(p) => p,
        Err(e) => {
            wl!(err, "{e}");
            wl!(err, "nothing was changed");
            return 1;
        }
    };
    wl!(out, "store: {}", store.display());
    let _held = if dry {
        Vec::new()
    } else {
        match lock_all(&p.stores) {
            Ok(h) => h,
            Err(e) => {
                wl!(err, "{e}");
                return 1;
            }
        }
    };
    // The counts before, by old path.
    let mut want: BTreeMap<String, i64> = BTreeMap::new();
    wl!(out, "before:");
    for (path, dir) in &p.before {
        let n = match count_of(dir) {
            Ok(n) => n,
            Err(e) => {
                wl!(err, "{e}");
                wl!(err, "nothing was changed");
                return 1;
            }
        };
        let label = if path.is_empty() { "(store)" } else { path.as_str() };
        wl!(out, "  {label}\t{n}");
        want.insert(path.replace('/', "."), n);
    }
    let would = if dry { "would " } else { "" };
    if p.moves.is_empty() && p.aside.is_empty() {
        wl!(out, "nothing to move");
    }
    let attic = PathBuf::from(free_name(&store.join(format!("attic-{}", day_text(now))).to_string_lossy()));
    let attic_base = attic.file_name().map(|s| s.to_string_lossy().into_owned()).unwrap_or_default();
    for a in &p.aside {
        wl!(out, "{would}put aside: {a} -> {attic_base}/{a}");
    }
    for m in &p.moves {
        wl!(out, "{would}move: {} -> {BRANCHES_DIR}/{}", m.old_rel, m.name);
    }
    let names: Vec<String> = want.keys().filter(|k| !k.is_empty()).cloned().collect();
    let (set, unset) = choose_folders(store, &names, &p.routes);
    for (n, d) in &set {
        wl!(out, "{would}set folder: {n} {d}");
    }
    for (n, why) in &unset {
        wl!(out, "folder unset: {n} ({why}); set it with: daisugi pando branch {n} --folder DIR");
    }
    if dry {
        wl!(out, "nothing was changed");
        return 0;
    }
    let fail = |err: &mut dyn Write, e: String| -> i32 {
        wl!(err, "{e}");
        wl!(err, "flatten stopped part way: the lines above say what moved. Nothing was deleted.");
        1
    };
    for a in &p.aside {
        let to = attic.join(a);
        if let Err(e) = super::fsutil::ensure_dir_plain(to.parent().unwrap_or(&attic)) {
            return fail(err, e);
        }
        let from = store.join(a);
        if let Err(e) = std::fs::rename(&from, &to) {
            return fail(err, super::fsutil::path_err("rename", &from, &e));
        }
    }
    for m in &p.moves {
        let to = store.join(BRANCHES_DIR).join(&m.name);
        if let Err(e) = std::fs::rename(&m.cur, &to) {
            return fail(err, super::fsutil::path_err("rename", &m.cur, &e));
        }
        // The parent's branches dir is empty once its last branch moved.
        if let Some(parent) = m.cur.parent() {
            let _ = std::fs::remove_dir(parent);
        }
    }
    for (n, d) in &set {
        if let Err(e) = set_branch_folder_with(store, n, d, false) {
            return fail(err, e);
        }
    }
    if let Err(e) = super::fsutil::sync_dir(store) {
        return fail(err, e);
    }
    wl!(out, "after:");
    let mut ok = true;
    let mut got: HashSet<String> = HashSet::from([String::new()]);
    let n = match count_of(store) {
        Ok(n) => n,
        Err(e) => return fail(err, e),
    };
    wl!(out, "  (store)\t{n}");
    ok = ok && Some(&n) == want.get("");
    for b in list_branches(store) {
        let n = match count_of(&store.join(BRANCHES_DIR).join(&b)) {
            Ok(n) => n,
            Err(e) => return fail(err, e),
        };
        wl!(out, "  {b}\t{n}");
        ok = ok && want.get(&b) == Some(&n);
        got.insert(b);
    }
    ok = ok && want.keys().all(|k| got.contains(k));
    if !ok {
        wl!(err, "the counts before and after differ: read the lines above, and the attic. Nothing was deleted.");
        return 1;
    }
    wl!(out, "counts match");
    0
}
