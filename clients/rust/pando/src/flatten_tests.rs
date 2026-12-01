//! `daisugi pando flatten`: the one-time move from nested branches to flat
//! ones. The Rust twin of Go's flatten_test.go.

use std::path::{Path, PathBuf};
use std::time::Duration;

use super::branch::*;
use super::chat::*;
use super::chat_tests::temp_dir;
use super::flat_tests::cli;
use super::flatten::FLATTEN_LOCK_WAIT;

/// A store in the old shape, as round 8b wrote it:
///
///   work                    2 messages
///     branch.sessions       dir routes, session lines, a root claim
///     children/w1/          a worker's transcript
///     branches/payments/     3 messages, children/t1/
///       branches/ui/        1 message
///         branches/deep/    2 messages
///     branches/other/       1 message
fn old_store() -> (PathBuf, PathBuf) {
    let data = temp_dir();
    let store = data.join("pando").join("work");
    let put = |rel: &str, texts: &[&str]| {
        let d = if rel.is_empty() { store.clone() } else { store.join(rel) };
        std::fs::create_dir_all(&d).unwrap();
        let mut c = Chat::open(Config { dir: d, ..Default::default() }).unwrap();
        for x in texts {
            assert!(c.append(KIND_USER, x).1.is_none());
        }
        c.close();
    };
    let branch = |rel: &str, path: &str, texts: &[&str]| {
        put(rel, texts);
        std::fs::write(
            store.join(rel).join(BRANCH_FILE),
            format!("{{\"path\":\"{path}\",\"created\":\"2026-11-01T00:00:00Z\",\"state\":\"open\"}}\n"),
        )
        .unwrap();
    };
    put("", &["root one", "root two"]);
    put("children/w1", &["a worker's line"]);
    branch("branches/payments", "payments", &["t one", "t two", "t three"]);
    put("branches/payments/children/t1", &["a payments worker's line"]);
    branch("branches/payments/branches/ui", "payments/ui", &["ui one"]);
    branch("branches/payments/branches/ui/branches/deep", "payments/ui/deep", &["deep one", "deep two"]);
    branch("branches/other", "other", &["other one"]);
    let routes = "dir:/home/u/code/Payments\tpayments\n\
                  sess-1\tpayments\n\
                  dir:/home/u/code/ui-a\tpayments/ui\n\
                  dir:/home/u/code/ui-b\tpayments/ui\n\
                  own-1\t-\n";
    std::fs::write(store.join("branch.sessions"), routes).unwrap();
    (data, store)
}

/// Every file under dir with its size, for a before and after.
fn tree_of(dir: &Path) -> String {
    fn walk(base: &Path, d: &Path, out: &mut Vec<String>) {
        let Ok(rd) = std::fs::read_dir(d) else { return };
        for e in rd.flatten() {
            let p = e.path();
            let rel = p.strip_prefix(base).unwrap().to_string_lossy().into_owned();
            let m = std::fs::symlink_metadata(&p).unwrap();
            if m.is_dir() {
                out.push(format!("{rel}/"));
                walk(base, &p, out);
            } else {
                out.push(format!("{rel} {}", m.len() % 10));
            }
        }
    }
    let mut out = Vec::new();
    walk(dir, dir, &mut out);
    out.sort();
    out.join("\n")
}

/// The day files of a log, name and bytes.
fn main_of(dir: &Path) -> Vec<(String, Vec<u8>)> {
    let mut out: Vec<(String, Vec<u8>)> = std::fs::read_dir(dir.join("main"))
        .unwrap()
        .flatten()
        .map(|e| (e.file_name().to_string_lossy().into_owned(), std::fs::read(e.path()).unwrap()))
        .collect();
    out.sort();
    out
}

fn attic_of(store: &Path) -> PathBuf {
    let mut a: Vec<PathBuf> = std::fs::read_dir(store)
        .unwrap()
        .flatten()
        .filter(|e| e.file_name().to_string_lossy().starts_with("attic-"))
        .map(|e| e.path())
        .collect();
    assert_eq!(a.len(), 1, "{a:?}");
    a.remove(0)
}

#[test]
fn flatten_moves_nested_branches_whole() {
    let (data, store) = old_store();
    let pairs = [
        ("branches/payments/branches/ui", "branches/payments.ui"),
        ("branches/payments/branches/ui/branches/deep", "branches/payments.ui.deep"),
    ];
    let before: Vec<_> = pairs.iter().map(|(old, _)| main_of(&store.join(old))).collect();
    let (code, out, err) = cli(&data, &[], &["flatten"], "");
    assert_eq!(code, 0, "flatten: {out} {err}");
    // The nested branches are top level now, their files byte for byte.
    for ((old, now), b) in pairs.iter().zip(&before) {
        assert_eq!(&main_of(&store.join(now)), b, "{old} -> {now}");
        assert!(!store.join(old).exists(), "{old} is still there");
    }
    assert_eq!(list_branches(&store).join(","), "other,payments,payments.ui,payments.ui.deep");
    // The worker transcripts and the session map are in the attic.
    let attic = attic_of(&store);
    for p in ["children/w1/main", "branches/payments/children/t1/main", "branch.sessions"] {
        assert!(attic.join(p).exists(), "not in the attic: {p}");
    }
    for p in ["children", "branches/payments/children", "branch.sessions"] {
        assert!(!store.join(p).exists(), "{p} stayed");
    }
    // A folder from a lone dir route; ui had two, so it is unset and named.
    assert_eq!(branch_folder(&store, "payments"), "/home/u/code/Payments");
    assert_eq!(branch_folder(&store, "payments.ui"), "");
    for want in [
        "folder unset: payments.ui",
        "folder unset: other",
        "folder unset: payments.ui.deep",
        "(store)\t2",
        "payments\t3",
        "payments/ui\t1",
        "payments.ui\t1",
        "payments.ui.deep\t2",
        "other\t1",
        "counts match",
    ] {
        assert!(out.contains(want), "no {want:?} in:\n{out}");
    }
    // The flat store reads: recall finds a moved branch, zoom opens it.
    let (_, rec, _) = cli(&data, &[], &["recall", "deep two"], "");
    assert!(rec.contains("payments.ui.deep:1+1"), "recall: {rec}");
    let (code, z, _) = cli(&data, &[], &["zoom", "1", "1", "--branch", "payments.ui.deep"], "");
    assert!(code == 0 && z.contains("deep two"), "zoom: {code} {z}");
    // A second run finds nothing to move.
    let (code, out, _) = cli(&data, &[], &["flatten"], "");
    assert!(code == 0 && out.contains("nothing to move") && out.contains("counts match"), "second run: {code} {out}");
}

#[test]
fn flatten_dry_run_writes_nothing() {
    let (data, store) = old_store();
    let before = tree_of(store.parent().unwrap());
    let (code, out, err) = cli(&data, &[], &["flatten", "--dry-run"], "");
    assert_eq!(code, 0, "{out} {err}");
    assert_eq!(tree_of(store.parent().unwrap()), before, "a dry run wrote");
    for want in [
        "would move: branches/payments/branches/ui -> branches/payments.ui",
        "would set folder: payments /home/u/code/Payments",
        "would put aside: children",
        "nothing was changed",
    ] {
        assert!(out.contains(want), "no {want:?} in:\n{out}");
    }
}

#[test]
fn flatten_refuses_a_name_that_is_taken() {
    let (data, store) = old_store();
    ensure_branch(&store, "payments.ui", &None).unwrap();
    let before = tree_of(&store);
    let (code, _, err) = cli(&data, &[], &["flatten"], "");
    assert!(code == 1 && err.contains("payments.ui"), "{code} {err}");
    assert_eq!(tree_of(&store), before, "a refused flatten wrote");
}

#[test]
fn flatten_waits_for_no_writer() {
    let (data, store) = old_store();
    FLATTEN_LOCK_WAIT.with(|w| w.set(Duration::from_millis(100)));
    for d in [store.clone(), store.join("branches/payments/branches/ui")] {
        let held = super::chat::lock_dir(&d.join("lock")).unwrap();
        let before = tree_of(&store);
        let (code, _, err) = cli(&data, &[], &["flatten"], "");
        drop(held);
        assert!(code == 1 && err.contains("busy"), "a held lock in {d:?}: {code} {err}");
        assert_eq!(tree_of(&store), before, "a flatten that could not lock wrote");
    }
}

#[test]
fn flatten_is_the_owners() {
    let (data, _) = old_store();
    let (code, _, err) = cli(&data, &[(BRANCH_VAR, "payments")], &["flatten"], "");
    assert!(code == 1 && err.contains("a branch of the memory"), "{code} {err}");
}
