//! Branches are flat, one per lead; a branch is the
//! lead's folder; workers keep nothing in the memory. The Rust twin of Go's
//! flat_test.go.

use std::path::{Path, PathBuf};

use super::branch::*;
use super::chat::*;
use super::chat_tests::temp_dir;
use super::cli::{run, CliEnv};
use super::live::{follow_once, ClaudeSource, FollowOpts, SKIP_VAR};
use super::mcp::CHILD_GONE;

fn put(store: &Path, branch: &str, text: &str) {
    let d = if branch.is_empty() { store.to_path_buf() } else { ensure_branch(store, branch, &None).unwrap() };
    let mut c = Chat::open(Config { dir: d, ..Default::default() }).unwrap();
    assert!(c.append(KIND_USER, text).1.is_none());
    c.close();
}

/// work, payments and other, one message each.
pub(crate) fn flat_fixture() -> (PathBuf, PathBuf) {
    let data = temp_dir();
    let store = data.join("pando").join("work");
    put(&store, "", "the household budget sheet lives in the attic");
    put(&store, "payments", "payments reader uses the epub parser");
    put(&store, "other", "the other project keeps a secret ledger");
    (data, store)
}

pub(crate) fn cli_home(data: &Path, home: &Path, vars: &[(&str, &str)], argv: &[&str], stdin: &str) -> (i32, String, String) {
    super::o42::use_gate_home(home); // the gate takes its home from the password database
    let argv: Vec<String> =
        argv.iter().map(|s| s.to_string()).chain(["--data-dir".to_string(), data.to_string_lossy().into_owned()]).collect();
    let (mut out, mut err) = (Vec::new(), Vec::new());
    let mut inp = std::io::Cursor::new(stdin.as_bytes().to_vec());
    let vars: Vec<(String, String)> = vars.iter().map(|(a, b)| (a.to_string(), b.to_string())).collect();
    let g = move |k: &str| vars.iter().find(|(a, _)| a == k).map(|(_, b)| b.clone()).unwrap_or_default();
    let code = run(
        &argv,
        &mut CliEnv {
            stdin: &mut inp,
            out: &mut out,
            err: &mut err,
            data_home: data.to_path_buf(),
            home: home.to_path_buf(),
            new_summarizer: None,
            progress: None,
            now: None,
            embed: super::lexical::vector,
            hermes_source: None,
            getenv: Some(&g),
        },
    );
    (code, String::from_utf8(out).unwrap(), String::from_utf8(err).unwrap())
}

pub(crate) fn cli(data: &Path, vars: &[(&str, &str)], argv: &[&str], stdin: &str) -> (i32, String, String) {
    cli_home(data, &data.join("nohome"), vars, argv, stdin)
}

/// A Claude transcript whose lines carry cwd.
pub(crate) fn transcript_in(proj: &Path, sid: &str, cwd: &Path, texts: &[&str]) -> PathBuf {
    std::fs::create_dir_all(proj).unwrap();
    let cwd = serde_json::to_string(&cwd.to_string_lossy()).unwrap();
    let body: Vec<String> = texts
        .iter()
        .enumerate()
        .map(|(k, text)| {
            format!("{{\"type\":\"user\",\"uuid\":\"{sid}-{k}\",\"sessionId\":\"{sid}\",\"cwd\":{cwd},\"timestamp\":\"2026-11-05T10:00:00Z\",\"message\":{{\"role\":\"user\",\"content\":[{{\"type\":\"text\",\"text\":\"{text}\"}}]}}}}")
        })
        .collect();
    let p = proj.join(format!("{sid}.jsonl"));
    std::fs::write(&p, body.join("\n") + "\n").unwrap();
    p
}

pub(crate) fn hook_ev(name: &str, sid: &str, path: &Path, cwd: &Path) -> String {
    serde_json::json!({"hook_event_name": name, "session_id": sid, "transcript_path": path.to_string_lossy(), "cwd": cwd.to_string_lossy()})
        .to_string()
}

pub(crate) fn texts(dir: &Path) -> String {
    if !has_main(dir) {
        return String::new();
    }
    let c = Chat::open_read_only(dir).unwrap();
    (0..c.count()).map(|i| c.message(i).unwrap().text + "\n").collect()
}

fn call(name: &str, args: serde_json::Value) -> String {
    serde_json::json!({"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":name,"arguments":args}}).to_string()
}

#[test]
fn a_branch_is_one_label() {
    let (data, store) = flat_fixture();
    for bad in ["payments/ui", "a/b", "a/", "/a"] {
        assert!(parse_branch(bad).is_err(), "{bad:?} was taken");
        assert!(ensure_branch(&store, bad, &None).is_err(), "ensure_branch made {bad:?}");
    }
    let e = parse_branch("payments/ui").unwrap_err();
    assert!(e.contains("one level"), "the refusal does not say why: {e}");
    // An escape is a bad label, not a nested branch.
    let e = parse_branch("../x").unwrap_err();
    assert!(!e.contains("one level"), "../x: {e}");
    for good in ["payments", "payments.ui", "a.b-c_d"] {
        assert!(parse_branch(good).is_ok(), "{good}");
    }
    // The CLI refuses a nested --branch with the same line.
    let (code, _, err) = cli(&data, &[], &["view", "--branch", "payments/ui"], "");
    assert!(code == 2 && err.contains("one level"), "view --branch payments/ui: {code} {err:?}");
}

#[test]
fn the_branch_verb_sets_the_folder() {
    let (data, store) = flat_fixture();
    let root = temp_dir();
    let tr = root.join("Payments");
    let trs = format!("{}/", tr.display());
    let (code, out, err) = cli(&data, &[], &["branch", "payments", "--folder", &trs], "");
    assert!(code == 0 && out.contains("payments"), "branch: {code} {out:?} {err:?}");
    assert_eq!(branch_folder(&store, "payments"), tr.to_string_lossy());
    let b = std::fs::read_to_string(store.join(BRANCHES_DIR).join("payments").join(FOLDER_FILE)).unwrap();
    assert_eq!(b.trim(), tr.to_string_lossy());
    // A new branch is made with its folder.
    let hl = root.join("AppA");
    let (code, _, err) = cli(&data, &[], &["branch", "app-a", "--folder", &hl.to_string_lossy()], "");
    assert!(code == 0 && is_branch(&store.join(BRANCHES_DIR).join("app-a")), "a new branch: {code} {err:?}");
    // Folders that nest are refused, either way round, and the same one too.
    for bad in [tr.join("ui"), root.clone(), tr.clone()] {
        let (code, _, err) = cli(&data, &[], &["branch", "other", "--folder", &bad.to_string_lossy()], "");
        assert!(code == 1 && err.contains("nests with"), "{bad:?}: {code} {err:?}");
    }
    assert_eq!(branch_folder(&store, "other"), "", "a refused folder was written");
    // A relative folder, and a nested name, are refused.
    assert_eq!(cli(&data, &[], &["branch", "other", "--folder", "rel/dir"], "").0, 2);
    assert_eq!(cli(&data, &[], &["branch", "payments/ui", "--folder", &root.join("x").to_string_lossy()], "").0, 2);
    // Moving a branch's own folder is fine.
    let tr2 = root.join("Payments2");
    let (code, _, err) = cli(&data, &[], &["branch", "payments", "--folder", &tr2.to_string_lossy()], "");
    assert!(code == 0, "a new folder for payments: {code} {err:?}");
    // It reopens a closed branch, as a new lead does.
    close_branch(&store, "other", &None).unwrap();
    cli(&data, &[], &["branch", "other"], "");
    assert_eq!(read_branch(&store.join(BRANCHES_DIR).join("other")).unwrap().state, BRANCH_OPEN);
    // A process in a branch cannot set one.
    let (code, _, err) =
        cli(&data, &[(BRANCH_VAR, "payments")], &["branch", "other", "--folder", &root.join("o").to_string_lossy()], "");
    assert!(code == 1 && err.contains("a branch of the memory"), "marked: {code} {err:?}");
    // branches shows the folder.
    let (_, out, _) = cli(&data, &[], &["branches"], "");
    assert!(out.contains(&*tr2.to_string_lossy()), "branches: {out}");
}

#[test]
fn a_session_goes_to_the_branch_of_its_folder() {
    let (data, store) = flat_fixture();
    let tr = temp_dir().join("Payments");
    set_branch_folder(&store, "payments", &tr.to_string_lossy()).unwrap();
    // A hook reads a transcript only under $HOME/.claude/projects (O42); the
    // test HOME is data/nohome.
    let proj = data.join("nohome/.claude/projects/-p");
    let lib = tr.join("lib");
    let next = PathBuf::from(format!("{}-other", tr.display()));
    let lead = transcript_in(&proj, "lead1", &lib, &["lead words in the payments folder"]);
    let owner = transcript_in(&proj, "own1", &next, &["owner words next door"]);
    // The hook of an unmarked session: the folder decides.
    let (code, out, _) = cli(&data, &[], &["hook"], &hook_ev("SessionStart", "lead1", &lead, &lib));
    assert!(code == 0 && out.contains("epub parser") && !out.contains("budget"), "SessionStart in the folder: {code} {out}");
    cli(&data, &[], &["hook"], &hook_ev("Stop", "lead1", &lead, &lib));
    cli(&data, &[], &["hook"], &hook_ev("Stop", "own1", &owner, &next));
    let b = texts(&store.join(BRANCHES_DIR).join("payments"));
    assert!(b.contains("lead words") && !b.contains("owner words"), "branch: {b}");
    let s = texts(&store);
    assert!(!s.contains("lead words") && s.contains("owner words"), "store: {s}");
    // The follow service agrees.
    transcript_in(&proj, "lead2", &tr, &["a second lead chat"]);
    let mut log = Vec::new();
    let mut o = FollowOpts::new(store.clone(), &mut log);
    o.sources = vec![Box::new(ClaudeSource::new(proj.parent().unwrap().to_path_buf()))];
    follow_once(&super::ctx::Ctx::default(), &mut o).unwrap();
    assert!(texts(&store.join(BRANCHES_DIR).join("payments")).contains("second lead chat"));
    assert!(!texts(&store).contains("second lead chat"));
    // Nothing wrote a session map.
    for f in [store.join("branch.sessions"), store.join(BRANCHES_DIR).join("payments").join("branch.sessions")] {
        assert!(!f.exists(), "{f:?} was written");
    }
}

#[test]
fn the_marker_wins_over_the_folder() {
    let (data, store) = flat_fixture();
    let tr = temp_dir().join("Payments");
    set_branch_folder(&store, "payments", &tr.to_string_lossy()).unwrap();
    // A hook reads a transcript only under $HOME/.claude/projects (O42); the
    // test HOME is data/nohome.
    let proj = data.join("nohome/.claude/projects/-p");
    let p = transcript_in(&proj, "o1", &tr, &["other lead visits the payments folder"]);
    let (code, _, _) = cli(&data, &[(BRANCH_VAR, "other")], &["hook"], &hook_ev("Stop", "o1", &p, &tr));
    assert_eq!(code, 0);
    assert!(texts(&store.join(BRANCHES_DIR).join("other")).contains("visits the payments folder"));
    assert!(!texts(&store.join(BRANCHES_DIR).join("payments")).contains("visits"));
}

#[test]
fn import_skips_a_branch_folder() {
    let (data, store) = flat_fixture();
    let home = temp_dir();
    let tr = home.join("code").join("Payments");
    set_branch_folder(&store, "payments", &tr.to_string_lossy()).unwrap();
    transcript_in(&home.join(".claude").join("projects").join("-t"), "lead9", &tr, &["a lead's words"]);
    let (_, _, err) = cli_home(&data, &home, &[], &["import", "--from", "claude"], "");
    assert!(!texts(&store).contains("lead's words"), "import took a branch chat into the store: {err}");
}

#[test]
fn the_child_is_gone() {
    let (data, _) = flat_fixture();
    let (code, _, err) = cli(&data, &[], &["zoom", "0", "1", "--child", "w1"], "");
    assert!(code == 2 && err.contains(CHILD_GONE), "--child: {code} {err:?}");
    let input = [
        "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}".to_string(),
        call("zoom", serde_json::json!({"id":0,"n":1,"child":"w1"})),
        call("zoom", serde_json::json!({"id":0,"n":1,"branch":"payments"})),
    ]
    .join("\n")
        + "\n";
    let (_, out, _) = cli(&data, &[], &["serve"], &input);
    let lines: Vec<&str> = out.trim().lines().collect();
    assert_eq!(lines.len(), 3, "{out}");
    assert!(!lines[0].contains("\"child\"") && !lines[0].contains("worker's report"), "tools/list still offers child: {}", lines[0]);
    assert!(lines[1].contains("\"isError\":true") && lines[1].contains(CHILD_GONE), "zoom with child: {}", lines[1]);
    assert!(lines[2].contains("epub parser"), "zoom with branch: {}", lines[2]);
}

#[test]
fn a_worker_hook_writes_nothing() {
    let (data, store) = flat_fixture();
    let proj = temp_dir().join("projects").join("-p");
    let p = transcript_in(&proj, "w1", Path::new("/work/proj"), &["worker words"]);
    for vars in [&[(SKIP_VAR, "1")][..], &[(SKIP_VAR, "1"), (BRANCH_VAR, "payments")]] {
        for ev in ["SessionStart", "Stop"] {
            let (code, out, _) = cli(&data, vars, &["hook"], &hook_ev(ev, "w1", &p, Path::new("/work/proj")));
            assert!(code == 0 && out.is_empty(), "{vars:?} {ev}: {code} {out:?}");
        }
    }
    for d in [store.clone(), store.join(BRANCHES_DIR).join("payments")] {
        assert!(!texts(&d).contains("worker words"), "a worker was logged in {d:?}");
        assert!(!d.join("children").exists(), "children/ was made in {d:?}");
    }
}

#[test]
fn the_routes_verbs_are_gone() {
    let (data, _) = flat_fixture();
    for verb in [&["routes"][..], &["unroute", "x"]] {
        assert_eq!(cli(&data, &[], verb, "").0, 2, "{verb:?}");
    }
}

// The Go twins of branch_fix1_test.go that use the folder.

#[test]
fn a_folder_is_component_aware() {
    let (_, store) = flat_fixture();
    let base = temp_dir();
    let wt = base.join("lead-payments");
    let wts = wt.to_string_lossy().into_owned();
    std::fs::create_dir_all(&wt).unwrap();
    std::fs::create_dir_all(format!("{wts}-other")).unwrap();
    set_branch_folder(&store, "payments", &wts).unwrap();
    assert_eq!(branch_for_cwd(&store, &wts), "payments");
    assert_eq!(branch_for_cwd(&store, &format!("{wts}/src")), "payments");
    for c in [format!("{wts}-other"), format!("{wts}x"), base.to_string_lossy().into_owned(), format!("{wts}-other/src"), String::new(), "rel/x".into()] {
        assert_eq!(branch_for_cwd(&store, &c), "", "{c} is under {wts}");
    }
    // A sibling folder that only shares a prefix is not a nest.
    set_branch_folder(&store, "other", &format!("{wts}-other")).expect("a sibling folder was refused");
}

#[test]
fn a_session_in_a_folder_is_the_branchs_for_every_hook() {
    let (data, store) = flat_fixture();
    let wt = temp_dir().join("lead-payments");
    set_branch_folder(&store, "payments", &wt.to_string_lossy()).unwrap();
    // A hook reads a transcript only under $HOME/.claude/projects (O42); the
    // test HOME is data/nohome.
    let proj = data.join("nohome/.claude/projects/-wt");
    let x = wt.join("x");
    let tr = transcript_in(&proj, "lead8", &x, &["LEAD8 WORDS"]);
    cli(&data, &[], &["hook"], &hook_ev("SessionStart", "lead8", &tr, &x));
    cli(&data, &[], &["hook"], &hook_ev("Stop", "lead8", &tr, &x));
    transcript_in(&proj, "lead8", &x, &["LEAD8 WORDS", "MORE WORDS"]);
    cli(&data, &[(BRANCH_VAR, "payments")], &["hook"], &hook_ev("Stop", "lead8", &tr, &x));
    assert!(!texts(&store).contains("WORDS"));
    let b = texts(&store.join(BRANCHES_DIR).join("payments"));
    assert!(b.contains("LEAD8 WORDS") && b.contains("MORE WORDS"), "branch: {b}");
}

#[test]
fn the_router_appends_to_the_folders_branch() {
    let (_, store) = flat_fixture();
    let folder = temp_dir();
    set_branch_folder(&store, "other", &folder.to_string_lossy()).unwrap();
    let mut rt = Router::new(&store, None);
    assert_eq!(rt.target(""), "");
    assert_eq!(rt.target("rel"), "");
    let br = rt.target(&folder.join("src").to_string_lossy());
    assert_eq!(br, "other");
    assert!(rt.chat(&br).unwrap().append(KIND_USER, "routed by the folder").1.is_none());
    drop(rt);
    assert!(texts(&store.join(BRANCHES_DIR).join("other")).contains("routed by the folder"));
    assert!(!texts(&store).contains("routed by the folder"));
}
