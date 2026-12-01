//! Unit, E2E, benchmark, and live Python <-> Rust cross-client parity tests for
//! Willow BFT hash-graph CRDT rooms (`daisugi_verify::room` + `daisugi willow` / `daisugi room`).

use std::fs;
use std::io::{BufRead, BufReader, Cursor, Write};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::Instant;

use serde_json::{json, Map, Value};

use daisugi_verify::room::{
    build_invite_uri, build_rsync_pull_cmd, build_rsync_push_cmd, build_ssh_mkdir_cmd,
    canonical_json, compute_event_id, compute_summary_id, derive_human_summary,
    detect_pando_status, extract_summary_and_text, extract_summary_and_text_with_auto,
    http_request_raw, init_room, join_room, load_room, parse_bind_address, parse_invite_uri,
    parse_ssh_target, persist_event, post_event, post_summary, read_room_remote,
    save_room_remote, sync_dir, sync_git, sync_http, validate_branch, validate_git_url,
    validate_room_name, validate_summary_value, RoomEvent, RoomHttpServer, SummaryNode,
    WillowRoom, BLOB_INLINE_THRESHOLD_BYTES, DEFAULT_HTTP_TIMEOUT_SECS, DEFAULT_MAX_PUSH_RETRIES,
    DEFAULT_MAX_VIEW_BYTES, MAX_HTTP_BODY_BYTES, MAX_SUMMARY_CHARS, PANDO_MISSING_NOTICE,
    SUMMARY_HINT,
};
use daisugi_verify::room_mcp::{
    WillowMcpServer, JSONRPC_INVALID_PARAMS, JSONRPC_INVALID_REQUEST, JSONRPC_METHOD_NOT_FOUND,
    JSONRPC_PARSE_ERROR,
};

static DIR_SEQ: AtomicU64 = AtomicU64::new(1);

struct TestTempDir(PathBuf);

impl TestTempDir {
    fn new(tag: &str) -> Self {
        let seq = DIR_SEQ.fetch_add(1, Ordering::Relaxed);
        let dir = PathBuf::from(env!("CARGO_TARGET_TMPDIR"))
            .join(format!("room-parity-{tag}-{}-{seq}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).expect("create temp test dir");
        Self(dir)
    }

    fn path(&self) -> &Path {
        &self.0
    }
}

impl Drop for TestTempDir {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn repo_python() -> PathBuf {
    let manifest = PathBuf::from(env!("CARGO_MANIFEST_DIR"));
    let venv_py = manifest.join("../../.venv/bin/python");
    if venv_py.is_file() {
        return venv_py;
    }
    PathBuf::from("python3")
}

fn run_python_script(script: &str, args: &[&str]) -> String {
    let py = repo_python();
    let manifest = PathBuf::from(env!("CARGO_MANIFEST_DIR"));
    let src_dir = manifest.join("../../src");
    let out = Command::new(&py)
        .arg("-c")
        .arg(script)
        .args(args)
        .env("PYTHONPATH", &src_dir)
        .output()
        .expect("spawn python");
    assert!(
        out.status.success(),
        "python failed (code {:?})\nstdout: {}\nstderr: {}",
        out.status.code(),
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr)
    );
    String::from_utf8(out.stdout).expect("utf-8 stdout")
}

fn payload_text(text: &str) -> Map<String, Value> {
    let mut m = Map::new();
    m.insert("text".into(), Value::String(text.to_string()));
    let short_sum: String = text
        .lines()
        .collect::<Vec<_>>()
        .join(" ")
        .trim()
        .chars()
        .take(80)
        .collect();
    let summary = if short_sum.is_empty() {
        "Event summary".to_string()
    } else {
        short_sum
    };
    m.insert("summary".into(), Value::String(summary));
    m
}

fn payload_text_summary(text: &str, summary: &str) -> Map<String, Value> {
    let mut m = Map::new();
    m.insert("text".into(), Value::String(text.to_string()));
    m.insert("summary".into(), Value::String(summary.to_string()));
    m
}

#[test]
fn room_canonical_json_sorts_keys_and_preserves_utf8_and_angle_brackets() {
    let mut inner = Map::new();
    inner.insert("z".into(), json!(1));
    inner.insert("a".into(), json!("<script>&\"'Привет 🚀 日本語"));
    let mut outer = Map::new();
    outer.insert("b".into(), Value::Object(inner));
    outer.insert("a".into(), json!([3, 2, 1]));

    let serialized = canonical_json(&Value::Object(outer));
    assert_eq!(
        serialized,
        r#"{"a":[3,2,1],"b":{"a":"<script>&\"'Привет 🚀 日本語","z":1}}"#
    );
    assert!(!serialized.contains("\\u003c"));
    assert!(!serialized.contains("\\u003e"));
    assert!(!serialized.contains("\\u0026"));
}

#[test]
fn room_name_validation_rejects_traversal_and_invalid_names() {
    for good in ["sprint-1", "A", "room.v1_2-beta", "0123456789"] {
        assert!(validate_room_name(good).is_ok(), "expected valid: {good}");
    }
    let too_long = "a".repeat(65);
    for bad in [
        "",
        ".hidden",
        "-leading-dash",
        "../escape",
        "a/b",
        "a\\b",
        "room..evil",
        "space name",
        "room:1",
        &too_long,
    ] {
        assert!(validate_room_name(bad).is_err(), "expected invalid: {bad}");
    }
}

#[test]
fn room_event_and_summary_id_deduplicate_and_sort_refs() {
    let p1 = "aaaaaaaaaaaaaaaaaaaaaaaa".to_string();
    let p2 = "bbbbbbbbbbbbbbbbbbbbbbbb".to_string();
    let id_a = compute_event_id(
        "sprint-1",
        "alice",
        "human",
        &payload_text("hello <world> & 🚀"),
        &[p2.clone(), p1.clone(), p2.clone()],
        1_700_000_000_000,
    );
    let id_b = compute_event_id(
        "sprint-1",
        "alice",
        "human",
        &payload_text("hello <world> & 🚀"),
        &[p1.clone(), p2.clone()],
        1_700_000_000_000,
    );
    assert_eq!(id_a.len(), 24);
    assert_eq!(id_a, id_b);

    let s_a = compute_summary_id(
        "sprint-1",
        &[p2.clone(), p1.clone(), p1.clone()],
        0,
        "claude",
        "summary text",
        1_700_000_001_000,
        "bot-a",
    );
    let s_b = compute_summary_id(
        "sprint-1",
        &[p1, p2],
        0,
        "claude",
        "summary text",
        1_700_000_001_000,
        "bot-a",
    );
    assert_eq!(s_a.len(), 24);
    assert_eq!(s_a, s_b);
}

#[test]
fn room_mandatory_summary_validation_and_extraction() {
    assert_eq!(MAX_SUMMARY_CHARS, 240);
    assert_eq!(MAX_HTTP_BODY_BYTES, 16 * 1024 * 1024);
    assert_eq!(BLOB_INLINE_THRESHOLD_BYTES, 1_024);

    // Missing summary fails closed on required kinds.
    let err_missing = validate_summary_value(None, true).unwrap_err();
    assert_eq!(err_missing.code(), "missing_summary");
    assert_eq!(err_missing.hint(), Some(SUMMARY_HINT));

    let err_empty = validate_summary_value(Some(&json!("   ")), true).unwrap_err();
    assert_eq!(err_empty.code(), "missing_summary");

    // Multiline or untrimmed direct summary fails with invalid_summary.
    let err_nl = validate_summary_value(Some(&json!("line1\nline2")), true).unwrap_err();
    assert_eq!(err_nl.code(), "invalid_summary");

    let err_trim = validate_summary_value(Some(&json!(" padded ")), true).unwrap_err();
    assert_eq!(err_trim.code(), "invalid_summary");

    // > 240 chars fails with summary_too_long (counted by Unicode chars).
    let over = "я".repeat(241);
    let err_long = validate_summary_value(Some(&json!(over)), true).unwrap_err();
    assert_eq!(err_long.code(), "summary_too_long");
    let ok_exact = "я".repeat(240);
    assert_eq!(
        validate_summary_value(Some(&json!(ok_exact)), true).unwrap(),
        Some(ok_exact)
    );

    // Inline <summary>...</summary> extraction (case-insensitive, multiline) strips tag from text.
    let (clean_text, clean_sum) = extract_summary_and_text(
        "Full explanation body.\n\n<SUMMARY>First line\nSecond line</SUMMARY>  \n",
        None,
    )
    .unwrap();
    assert_eq!(clean_text, "Full explanation body.");
    assert_eq!(clean_sum, "First line Second line");

    // Trailing Summary: line extraction strips line from text.
    let (clean_text2, clean_sum2) =
        extract_summary_and_text("Detailed report\n  summary: Concise takeaway  ", None).unwrap();
    assert_eq!(clean_text2, "Detailed report");
    assert_eq!(clean_sum2, "Concise takeaway");

    // Explicit --summary preserves full text untouched, trims single-line whitespace,
    // and fails closed on multi-line input.
    let (clean_text3, clean_sum3) =
        extract_summary_and_text("Keep body intact", Some("  Explicit summary  ")).unwrap();
    assert_eq!(clean_text3, "Keep body intact");
    assert_eq!(clean_sum3, "Explicit summary");
    let err_explicit_nl =
        extract_summary_and_text("Keep body intact", Some("  Explicit\nsummary  ")).unwrap_err();
    assert_eq!(err_explicit_nl.code(), "invalid_summary");

    // Missing summary in extract fails closed.
    let err = extract_summary_and_text("Plain body without any summary tail", None).unwrap_err();
    assert_eq!(err.code(), "missing_summary");

    // RoomEvent::new fails closed without summary for human, bot_reply, system.
    let mut no_sum = Map::new();
    no_sum.insert("text".into(), json!("no summary here"));
    for kind in ["human", "bot_reply", "system"] {
        let e = RoomEvent::new("sprint-1", "alice", kind, no_sum.clone(), vec![], 1000)
            .unwrap_err();
        assert_eq!(e.code(), "missing_summary", "kind={kind}");
    }

    // Lease does not require summary in RoomEvent::new, and post_event auto-fills it.
    let tmp = TestTempDir::new("lease-summary");
    let rdir = init_room("sprint-1", Some(tmp.path()), Some(1000)).unwrap();
    let root_ev = post_event(
        &rdir,
        "alice",
        "Initial prompt",
        Some("Prompt summary"),
        "human",
        None,
        None,
        Some(1001),
    )
    .unwrap();
    let lease_ev = post_event(
        &rdir,
        "bot-a",
        "claiming prompt",
        None,
        "lease",
        Some(&root_ev.event_id),
        None,
        Some(1002),
    )
    .unwrap();
    assert_eq!(
        lease_ev.payload.get("summary").and_then(|v| v.as_str()),
        Some("Lease claim by bot-a")
    );
}

#[test]
fn room_bft_rejects_tampered_hash_and_invalid_before_u() {
    let mut room = WillowRoom::new("sprint-1").unwrap();
    let root_ev = RoomEvent::new(
        "sprint-1",
        "alice",
        "human",
        payload_text("root prompt"),
        vec![],
        1000,
    )
    .unwrap();
    let sibling_ev = RoomEvent::new(
        "sprint-1",
        "bob",
        "human",
        payload_text("concurrent sibling"),
        vec![],
        1001,
    )
    .unwrap();
    assert!(room.ingest_event(root_ev.clone()));
    assert!(room.ingest_event(sibling_ev.clone()));

    // 1. Tampered event hash is rejected.
    let mut tampered = root_ev.to_value();
    tampered["payload"]["text"] = json!("evil modified text");
    let (accepted, reason) = room.ingest_raw_event(&tampered, None);
    assert!(!accepted);
    assert!(reason.contains("hash mismatch"), "unexpected reason: {reason}");

    // 2. Filename stem mismatch is rejected.
    let (accepted_fn, reason_fn) =
        room.ingest_raw_event(&root_ev.to_value(), Some("000000000000000000000000"));
    assert!(!accepted_fn);
    assert!(
        reason_fn.contains("filename mismatch"),
        "unexpected reason: {reason_fn}"
    );

    // 3. Kleppmann before(u) violation: reply_to references sibling not in parent cone.
    let mut bad_reply_payload = payload_text("forged reply");
    bad_reply_payload.insert("reply_to".into(), Value::String(sibling_ev.event_id.clone()));
    let bad_reply = RoomEvent::new(
        "sprint-1",
        "mallory",
        "human",
        bad_reply_payload,
        vec![root_ev.event_id.clone()],
        1002,
    )
    .unwrap();
    assert!(!room.ingest_event(bad_reply.clone()));
    assert!(room.rejected.contains_key(&bad_reply.event_id));
    assert!(room.rejected[&bad_reply.event_id].contains("before(u)"));

    // 4. Kleppmann before(u) violation on lease event.
    let mut bad_lease_payload = payload_text("claiming lease");
    bad_lease_payload.insert("prompt_id".into(), Value::String(sibling_ev.event_id.clone()));
    let bad_lease = RoomEvent::new(
        "sprint-1",
        "bot-x",
        "lease",
        bad_lease_payload,
        vec![root_ev.event_id.clone()],
        1003,
    )
    .unwrap();
    assert!(!room.ingest_event(bad_lease.clone()));
    assert!(room.rejected.contains_key(&bad_lease.event_id));

    // 5. Valid reply_to in transitive causal ancestor cone succeeds, even out of order via quarantine.
    let child = RoomEvent::new(
        "sprint-1",
        "bob",
        "human",
        payload_text("intermediate"),
        vec![root_ev.event_id.clone()],
        1004,
    )
    .unwrap();
    let mut grand_payload = payload_text("transitive reply to root");
    grand_payload.insert("reply_to".into(), Value::String(root_ev.event_id.clone()));
    let grandchild = RoomEvent::new(
        "sprint-1",
        "carol",
        "bot_reply",
        grand_payload,
        vec![child.event_id.clone()],
        1005,
    )
    .unwrap();

    assert!(!room.ingest_event(grandchild.clone()));
    assert!(room.quarantine.contains_key(&grandchild.event_id));
    assert!(room.ingest_event(child.clone()));
    assert!(room.quarantine.is_empty());
    assert!(room.delivered.contains_key(&child.event_id));
    assert!(room.delivered.contains_key(&grandchild.event_id));
}

#[test]
fn room_bounded_view_and_markdown_strictly_respect_byte_cap() {
    let mut room = WillowRoom::new("bounded-room").unwrap();
    let mut parents = Vec::new();
    for i in 0..80u64 {
        let ev = RoomEvent::new(
            "bounded-room",
            "alice",
            "human",
            payload_text_summary(
                &format!("message #{i}: {} 🚀", "x".repeat(600)),
                &format!("Short summary #{i}"),
            ),
            parents.clone(),
            10_000 + i,
        )
        .unwrap();
        let eid = ev.event_id.clone();
        assert!(room.ingest_event(ev));
        parents = vec![eid];
    }

    let view_default = room.render_view(DEFAULT_MAX_VIEW_BYTES).unwrap();
    let view_bytes = canonical_json(&view_default).len();
    assert!(
        view_bytes <= DEFAULT_MAX_VIEW_BYTES,
        "view exceeded 32 KiB: {view_bytes}"
    );
    assert_eq!(view_default["truncated"], json!(true));
    // Older events in view should have been smart-compacted past 75% budget.
    let evs = view_default["events"].as_array().unwrap();
    assert!(
        evs.iter()
            .any(|e| e["payload"].get("compacted") == Some(&json!(true))),
        "expected older events to be smart-compacted"
    );

    let view_small = room.render_view(512).unwrap();
    let small_bytes = canonical_json(&view_small).len();
    assert!(small_bytes <= 512, "small view exceeded 512B: {small_bytes}");
    assert_eq!(view_small["truncated"], json!(true));

    let md_default = room.render_markdown(DEFAULT_MAX_VIEW_BYTES).unwrap();
    assert!(md_default.len() <= DEFAULT_MAX_VIEW_BYTES);

    let md_small = room.render_markdown(512).unwrap();
    assert!(md_small.len() <= 512);
    assert!(std::str::from_utf8(md_small.as_bytes()).is_ok());

    assert!(room.render_view(100).is_err());
    assert!(room.render_markdown(100).is_err());
}

#[test]
fn room_100kib_blob_smart_compaction_and_show_lookup() {
    let tmp = TestTempDir::new("blob-show");
    let rdir = init_room("blob-room", Some(tmp.path()), Some(1_700_000_000_000)).unwrap();

    let small_ev = post_event(
        &rdir,
        "alice",
        "Kickoff note",
        Some("Kickoff summary"),
        "human",
        None,
        None,
        Some(1_700_000_001_000),
    )
    .unwrap();

    let big_body = format!("BEGIN_LOG\n{}\nEND_LOG", "A".repeat(102_400));
    let big_bytes = big_body.len();
    let blob_ev = post_event(
        &rdir,
        "bot-ci",
        &big_body,
        Some("CI build log attached (100 KiB)"),
        "bot_reply",
        Some(&small_ev.event_id),
        Some("ci-runner"),
        Some(1_700_000_002_000),
    )
    .unwrap();

    let room = load_room(&rdir).unwrap();
    let view = room.render_view(DEFAULT_MAX_VIEW_BYTES).unwrap();
    let view_raw = canonical_json(&view);
    assert!(view_raw.len() <= DEFAULT_MAX_VIEW_BYTES);
    assert_eq!(view["truncated"], json!(true));
    let events = view["events"].as_array().unwrap();
    assert_eq!(events.len(), 2);

    let compact_blob = &events[1];
    assert_eq!(compact_blob["event_id"], json!(blob_ev.event_id));
    assert_eq!(
        compact_blob["payload"]["summary"],
        json!("CI build log attached (100 KiB)")
    );
    assert_eq!(compact_blob["payload"]["compacted"], json!(true));
    assert_eq!(compact_blob["payload"]["blob_bytes"], json!(big_bytes));
    let expected_ptr = format!(
        "[blob: {big_bytes} bytes; run 'daisugi willow show blob-room {}' for full text]",
        blob_ev.event_id
    );
    assert_eq!(compact_blob["payload"]["text"], json!(expected_ptr));

    let md = room.render_markdown(DEFAULT_MAX_VIEW_BYTES).unwrap();
    assert!(md.len() <= DEFAULT_MAX_VIEW_BYTES);
    assert!(md.contains("CI build log attached (100 KiB)"));
    assert!(md.contains(&expected_ptr));

    // Exact lookup and 4+ char prefix lookup work.
    assert_eq!(room.get_event(&blob_ev.event_id).unwrap().event_id, blob_ev.event_id);
    let prefix = &blob_ev.event_id[..6];
    assert_eq!(room.get_event(prefix).unwrap().event_id, blob_ev.event_id);
    assert_eq!(
        room.get_event(&blob_ev.event_id[..3]).unwrap_err().code(),
        "event_not_found"
    );

    // CLI `daisugi willow show` recovers full 100 KiB verbatim text and full JSON.
    let bin = env!("CARGO_BIN_EXE_daisugi");
    let root_str = tmp.path().to_string_lossy().into_owned();
    let out = Command::new(bin)
        .args(["willow", "show", "blob-room", prefix, "--root", &root_str])
        .env("HOME", tmp.path())
        .output()
        .expect("run daisugi willow show");
    assert!(out.status.success(), "stderr: {}", String::from_utf8_lossy(&out.stderr));
    let shown = String::from_utf8(out.stdout).unwrap();
    assert_eq!(shown.trim_end_matches('\n'), big_body);

    let out_json = Command::new(bin)
        .args([
            "willow",
            "show",
            "blob-room",
            prefix,
            "--root",
            &root_str,
            "--json",
        ])
        .env("HOME", tmp.path())
        .output()
        .expect("run daisugi willow show --json");
    assert!(out_json.status.success());
    let shown_doc: Value = serde_json::from_slice(&out_json.stdout).unwrap();
    assert_eq!(shown_doc["event_id"], json!(blob_ev.event_id));
    assert_eq!(shown_doc["payload"]["text"], json!(big_body));
}

#[test]
fn room_elect_responder_is_deterministic_for_candidates_and_leases() {
    let mut room = WillowRoom::new("elect-room").unwrap();
    let prompt = RoomEvent::new(
        "elect-room",
        "alice",
        "human",
        payload_text("who answers?"),
        vec![],
        2000,
    )
    .unwrap();
    room.ingest_event(prompt.clone());

    let w1 = room
        .elect_responder(&prompt.event_id, &["bot-b", "bot-a", "bot-c"], 0)
        .unwrap();
    let w2 = room
        .elect_responder(&prompt.event_id, &["bot-c", "bot-a", "bot-b", "bot-a"], 0)
        .unwrap();
    assert_eq!(w1, w2);

    let mut l0_p = payload_text("lease epoch 0");
    l0_p.insert("prompt_id".into(), Value::String(prompt.event_id.clone()));
    l0_p.insert("epoch".into(), json!(0));
    let l0 = RoomEvent::new(
        "elect-room",
        "bot-early",
        "lease",
        l0_p,
        vec![prompt.event_id.clone()],
        2001,
    )
    .unwrap();
    assert!(room.ingest_event(l0));
    assert_eq!(
        room.elect_responder(&prompt.event_id, &[], 0).as_deref(),
        Some("bot-early")
    );

    let mut l1_p = payload_text("lease epoch 1");
    l1_p.insert("prompt_id".into(), Value::String(prompt.event_id.clone()));
    l1_p.insert("epoch".into(), json!(1));
    let l1 = RoomEvent::new(
        "elect-room",
        "bot-next",
        "lease",
        l1_p,
        vec![prompt.event_id.clone()],
        2002,
    )
    .unwrap();
    assert!(room.ingest_event(l1));
    assert_eq!(
        room.elect_responder(&prompt.event_id, &[], 0).as_deref(),
        Some("bot-next")
    );
}

#[test]
fn room_ssh_and_git_argv_safety_checks() {
    assert_eq!(
        parse_ssh_target("alice@devbox.internal:/srv/willow").unwrap(),
        ("alice@devbox.internal".to_string(), "/srv/willow".to_string())
    );
    for bad in [
        "-oProxyCommand=evil:/srv/willow",
        "alice@host:-/bad",
        "alice@host:/srv/../etc",
        "alice@host\n:/srv/willow",
        "no-colon-here",
    ] {
        assert!(parse_ssh_target(bad).is_err(), "expected rejected: {bad}");
    }

    let mk = build_ssh_mkdir_cmd("alice@devbox:/srv/willow", "sprint-1").unwrap();
    assert_eq!(&mk[..5], &["ssh", "-o", "BatchMode=yes", "--", "alice@devbox"]);
    assert!(mk[5].contains("mkdir -p -- "));

    let pull = build_rsync_pull_cmd("alice@devbox:/srv/willow", "sprint-1", Path::new("/tmp/s"))
        .unwrap();
    assert_eq!(
        pull,
        vec![
            "rsync",
            "-az",
            "-e",
            "ssh -o BatchMode=yes",
            "--",
            "alice@devbox:/srv/willow/rooms/sprint-1/",
            "/tmp/s/"
        ]
    );

    let push = build_rsync_push_cmd(Path::new("/tmp/r"), "alice@devbox:/srv/willow", "sprint-1")
        .unwrap();
    assert!(push.contains(&"--include=room.json".to_string()));
    assert!(push.contains(&"--include=events/*.json".to_string()));
    assert!(push.contains(&"--include=summaries/*.json".to_string()));
    assert!(push.contains(&"--exclude=*".to_string()));
    assert!(push.contains(&"--".to_string()));

    assert!(validate_git_url("ext::sh -c id").is_err());
    assert!(validate_git_url("fd::17/repo").is_err());
    assert!(validate_git_url("--upload-pack=evil").is_err());
    assert!(validate_branch("main").is_ok());
    assert!(validate_branch("../bad").is_err());
    assert!(validate_branch("main.lock").is_err());
    assert_eq!(
        parse_bind_address("127.0.0.1:8097").unwrap(),
        ("127.0.0.1".to_string(), 8097)
    );
    assert_eq!(
        parse_bind_address("[::1]:9000").unwrap(),
        ("::1".to_string(), 9000)
    );
}

#[test]
fn room_two_peer_concurrent_bare_git_sync_e2e() {
    let tmp = TestTempDir::new("git-e2e");
    let bare = tmp.path().join("remote.git");
    let st = Command::new("git")
        .args(["init", "--bare"])
        .arg(&bare)
        .status()
        .expect("git init --bare");
    assert!(st.success());

    let root_a = tmp.path().join("peer-a");
    let root_b = tmp.path().join("peer-b");
    let dir_a = init_room("sprint-1", Some(&root_a), Some(1_700_000_000_000)).unwrap();
    let dir_b = init_room("sprint-1", Some(&root_b), Some(1_700_000_000_000)).unwrap();

    let ev_a1 = post_event(
        &dir_a,
        "alice",
        "Alice offline post 1",
        Some("Alice post 1"),
        "human",
        None,
        None,
        Some(1_700_000_001_000),
    )
    .unwrap();
    let ev_b1 = post_event(
        &dir_b,
        "bob",
        "Bob offline post 1",
        Some("Bob post 1"),
        "human",
        None,
        None,
        Some(1_700_000_002_000),
    )
    .unwrap();

    let bare_str = bare.to_string_lossy().into_owned();
    let res_a1 = sync_git(&dir_a, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    assert_eq!(res_a1.pushed_events, 1);
    assert_eq!(res_a1.pulled_events, 0);

    let res_b1 = sync_git(&dir_b, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    assert_eq!(res_b1.pulled_events, 1);
    assert_eq!(res_b1.pushed_events, 1);

    let _ev_a2 = post_event(
        &dir_a,
        "alice",
        "Alice round 2",
        Some("Alice round 2"),
        "human",
        Some(&ev_a1.event_id),
        None,
        Some(1_700_000_003_000),
    )
    .unwrap();
    let _ev_b2 = post_event(
        &dir_b,
        "bob",
        "Bob round 2",
        Some("Bob round 2"),
        "bot_reply",
        Some(&ev_b1.event_id),
        Some("local-7b"),
        Some(1_700_000_004_000),
    )
    .unwrap();
    let _sum_b = post_summary(
        &dir_b,
        "bot-b",
        "local-7b",
        "Summary of round 1",
        &[ev_a1.event_id.clone(), ev_b1.event_id.clone()],
        0,
        Some(1_700_000_005_000),
    )
    .unwrap();

    let _ = sync_git(&dir_a, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    let _ = sync_git(&dir_b, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    let final_a = sync_git(&dir_a, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    let final_b = sync_git(&dir_b, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();

    assert_eq!(final_a.digest, final_b.digest);
    assert_eq!(final_a.heads, final_b.heads);

    let room_a = load_room(&dir_a).unwrap();
    let room_b = load_room(&dir_b).unwrap();
    assert_eq!(room_a.delivered.len(), 4);
    assert_eq!(room_b.delivered.len(), 4);
    assert_eq!(room_a.summaries.len(), 1);
    assert_eq!(room_b.summaries.len(), 1);
    assert_eq!(room_a.digest(), room_b.digest());
}

#[test]
fn room_loopback_http_relay_auth_bft_delta_and_benchmark_e2e() {
    let tmp = TestTempDir::new("http-e2e");
    let server_root = tmp.path().join("server");
    let client_root = tmp.path().join("client");
    let server_dir = init_room("relay-1", Some(&server_root), Some(1_700_000_000_000)).unwrap();
    let client_dir = init_room("relay-1", Some(&client_root), Some(1_700_000_000_000)).unwrap();

    let s_ev = post_event(
        &server_dir,
        "alice",
        "Server genesis",
        Some("Genesis"),
        "human",
        None,
        None,
        Some(1_700_000_001_000),
    )
    .unwrap();
    let c_ev = post_event(
        &client_dir,
        "bob",
        "Client offline <hello> & 🚀",
        Some("Client hello"),
        "human",
        None,
        None,
        Some(1_700_000_002_000),
    )
    .unwrap();
    let _c_sum = post_summary(
        &client_dir,
        "bot-c",
        "model-x",
        "Client summary",
        &[c_ev.event_id.clone()],
        0,
        Some(1_700_000_003_000),
    )
    .unwrap();

    let token = "secret-room-token-42";
    let server = RoomHttpServer::bind(&server_dir, "127.0.0.1:0", Some(token)).unwrap();
    let handle = server.start_background();
    let url = handle.url();

    // 1. /health succeeds without token.
    let health = http_request_raw(&url, "/health", "GET", None, None, 5).unwrap();
    assert_eq!(health.status, 200);
    let health_json: Value = serde_json::from_slice(&health.body).unwrap();
    assert_eq!(health_json["ok"], json!(true));
    assert_eq!(health_json["room_id"], json!("relay-1"));

    // 2. Protected endpoints reject missing or wrong token with 401.
    for ep in ["/manifest", "/status", "/events", "/view?format=json"] {
        let r_none = http_request_raw(&url, ep, "GET", None, None, 5).unwrap();
        assert_eq!(r_none.status, 401, "expected 401 on {ep}");
        let r_bad = http_request_raw(&url, ep, "GET", None, Some("wrong-token"), 5).unwrap();
        assert_eq!(r_bad.status, 401, "expected 401 on {ep} with bad token");
    }

    // 3. GET /manifest returns lightweight manifest.
    let m_resp = http_request_raw(&url, "/manifest", "GET", None, Some(token), 5).unwrap();
    assert_eq!(m_resp.status, 200);
    let m_doc: Value = serde_json::from_slice(&m_resp.body).unwrap();
    assert_eq!(m_doc["room_id"], json!("relay-1"));
    assert_eq!(m_doc["event_ids"], json!([s_ev.event_id]));

    // 4. Atomic 400 rejection on bad LLM payloads: missing summary, tampered hash, bad before(u).
    let mut missing_sum_payload = Map::new();
    missing_sum_payload.insert("text".into(), json!("forgot summary"));
    let bad_eid = compute_event_id(
        "relay-1",
        "bot-bad",
        "bot_reply",
        &missing_sum_payload,
        &[s_ev.event_id.clone()],
        1_700_000_004_000,
    );
    let missing_sum_ev = json!({
        "event_id": bad_eid,
        "room_id": "relay-1",
        "author": "bot-bad",
        "kind": "bot_reply",
        "payload": missing_sum_payload,
        "parents": [s_ev.event_id],
        "hlc_ms": 1_700_000_004_000u64,
    });
    let sync_bad = json!({
        "have_events": [],
        "have_summaries": [],
        "events": [missing_sum_ev],
        "summaries": [],
    });
    let r_nosum = http_request_raw(
        &url,
        "/sync",
        "POST",
        Some(canonical_json(&sync_bad).as_bytes()),
        Some(token),
        5,
    )
    .unwrap();
    assert_eq!(r_nosum.status, 400);
    let r_nosum_doc: Value = serde_json::from_slice(&r_nosum.body).unwrap();
    assert_eq!(r_nosum_doc["ok"], json!(false));
    assert_eq!(r_nosum_doc["code"], json!("missing_summary"));
    assert!(r_nosum_doc["hint"].as_str().unwrap().contains("<summary>"));
    assert!(!r_nosum_doc["rejected"].as_array().unwrap().is_empty());

    // Tampered hash rejected atomically.
    let mut tampered = c_ev.to_value();
    tampered["payload"]["text"] = json!("tampered over wire");
    let r_tamper = http_request_raw(
        &url,
        "/events",
        "POST",
        Some(canonical_json(&tampered).as_bytes()),
        Some(token),
        5,
    )
    .unwrap();
    assert_eq!(r_tamper.status, 400);
    let r_tamper_doc: Value = serde_json::from_slice(&r_tamper.body).unwrap();
    assert_eq!(r_tamper_doc["code"], json!("hash_mismatch"));
    assert!(!server_dir
        .join("events")
        .join(format!("{}.json", c_ev.event_id))
        .exists());

    // Invalid before(u) rejected atomically without mutating server RAM or rejected count.
    let mut forged_payload = payload_text("forged causal reply");
    forged_payload.insert("reply_to".into(), Value::String(c_ev.event_id.clone()));
    let forged = RoomEvent::new(
        "relay-1",
        "mallory",
        "human",
        forged_payload,
        vec![s_ev.event_id.clone()],
        1_700_000_004_000,
    )
    .unwrap();
    let r_forged = http_request_raw(
        &url,
        "/events",
        "POST",
        Some(canonical_json(&forged.to_value()).as_bytes()),
        Some(token),
        5,
    )
    .unwrap();
    assert_eq!(r_forged.status, 400);
    let r_forged_doc: Value = serde_json::from_slice(&r_forged.body).unwrap();
    assert_eq!(r_forged_doc["code"], json!("invalid_before_u"));

    // Verify server RAM stayed untouched (rejected count still 0, events still 1).
    let st_before = http_request_raw(&url, "/status", "GET", None, Some(token), 5).unwrap();
    let st_before_doc: Value = serde_json::from_slice(&st_before.body).unwrap();
    assert_eq!(st_before_doc["events"], json!(1));
    assert_eq!(st_before_doc["rejected"], json!(0));

    // 5. Bidirectional persistent HTTP delta sync converges server and client.
    let sync_res = sync_http(&client_dir, &url, Some(token), DEFAULT_HTTP_TIMEOUT_SECS).unwrap();
    assert_eq!(sync_res.pulled_events, 1);
    assert_eq!(sync_res.pushed_events, 1);
    assert_eq!(sync_res.pushed_summaries, 1);

    // Second sync short-circuits on matching manifest digest.
    let noop_res = sync_http(&client_dir, &url, Some(token), DEFAULT_HTTP_TIMEOUT_SECS).unwrap();
    assert_eq!(noop_res.pulled_events, 0);
    assert_eq!(noop_res.pushed_events, 0);
    assert_eq!(noop_res.digest, sync_res.digest);

    // 6. GET /events/<id_prefix> fetches full event JSON; missing returns 404.
    let ev_prefix = format!("/events/{}", &c_ev.event_id[..8]);
    let single_resp = http_request_raw(&url, &ev_prefix, "GET", None, Some(token), 5).unwrap();
    assert_eq!(single_resp.status, 200);
    let single_doc: Value = serde_json::from_slice(&single_resp.body).unwrap();
    assert_eq!(single_doc["event_id"], json!(c_ev.event_id));

    let miss_resp = http_request_raw(&url, "/events/00000000", "GET", None, Some(token), 5).unwrap();
    assert_eq!(miss_resp.status, 404);

    // 7. View endpoint works in markdown and JSON.
    let view_md = http_request_raw(
        &url,
        "/view?format=md&max_bytes=4096",
        "GET",
        None,
        Some(token),
        5,
    )
    .unwrap();
    assert_eq!(view_md.status, 200);
    assert!(view_md.body.len() <= 4096);
    assert!(String::from_utf8_lossy(&view_md.body).contains("# Willow Room: relay-1"));

    // 8. Resident HTTP delta sync latency benchmark vs bare Git sync.
    let bare = tmp.path().join("bench.git");
    assert!(Command::new("git")
        .args(["init", "--bare"])
        .arg(&bare)
        .status()
        .unwrap()
        .success());
    let bare_str = bare.to_string_lossy().into_owned();
    let git_dir = init_room("bench-git", Some(&tmp.path().join("bench-git-root")), Some(1000))
        .unwrap();
    let _ = sync_git(&git_dir, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();

    let rounds = 10u64;
    let http_start = Instant::now();
    for i in 0..rounds {
        let _ = post_event(
            &client_dir,
            "bench",
            &format!("delta event {i}"),
            Some(&format!("Delta {i}")),
            "human",
            None,
            None,
            Some(1_700_100_000_000 + i),
        )
        .unwrap();
        let r = sync_http(&client_dir, &url, Some(token), DEFAULT_HTTP_TIMEOUT_SECS).unwrap();
        assert_eq!(r.pushed_events, 1);
    }
    let http_avg_ms = http_start.elapsed().as_secs_f64() * 1000.0 / rounds as f64;

    let git_start = Instant::now();
    for i in 0..rounds {
        let _ = post_event(
            &git_dir,
            "bench",
            &format!("git delta event {i}"),
            Some(&format!("Git delta {i}")),
            "human",
            None,
            None,
            Some(1_700_200_000_000 + i),
        )
        .unwrap();
        let r = sync_git(&git_dir, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();
        assert_eq!(r.pushed_events, 1);
    }
    let git_avg_ms = git_start.elapsed().as_secs_f64() * 1000.0 / rounds as f64;

    eprintln!(
        "RUST_WILLOW_BENCH: persistent_http_delta_avg_ms={http_avg_ms:.2} bare_git_avg_ms={git_avg_ms:.2}"
    );
    assert!(
        http_avg_ms < git_avg_ms,
        "expected persistent HTTP delta ({http_avg_ms:.2} ms) to beat bare Git ({git_avg_ms:.2} ms)"
    );

    handle.shutdown();
}

#[test]
fn room_invite_join_flagless_sync_and_remote_permissions() {
    let tmp = TestTempDir::new("invite-join");
    let srv_root = tmp.path().join("srv");
    let peer_a_root = tmp.path().join("peer-a");
    let peer_b_root = tmp.path().join("peer-b");
    let shared_dir = tmp.path().join("shared");

    let srv_dir = init_room("team-1", Some(&srv_root), Some(1_700_000_000_000)).unwrap();
    let ev1 = post_event(
        &srv_dir,
        "alice",
        "Welcome to team-1",
        Some("Team welcome"),
        "human",
        None,
        None,
        Some(1_700_000_001_000),
    )
    .unwrap();

    let token = "tok+with/slash=and space";
    let srv = RoomHttpServer::bind(&srv_dir, "127.0.0.1:0", Some(token)).unwrap();
    let handle = srv.start_background();
    let url = handle.url();

    // 1. Invite URI grammar, percent-encoding, and auth_token query alias.
    let uri = build_invite_uri("team-1", "http", &url, None, Some(token)).unwrap();
    assert!(uri.starts_with("willow://http/team-1?target="));
    assert!(uri.contains("&token="));
    let parsed = parse_invite_uri(&uri).unwrap();
    assert_eq!(parsed.room_id, "team-1");
    assert_eq!(parsed.remote.transport, "http");
    assert_eq!(parsed.remote.target, url);
    assert_eq!(parsed.remote.auth_token.as_deref(), Some(token));

    let alias_uri = uri.replace("&token=", "&auth_token=");
    let parsed_alias = parse_invite_uri(&alias_uri).unwrap();
    assert_eq!(parsed_alias.remote.auth_token.as_deref(), Some(token));

    // Guardrail rejections on malicious invite URIs.
    for bad in [
        "",
        "https://http/team-1?target=http://127.0.0.1:8097",
        "willow://ftp/team-1?target=ftp://example.com",
        "willow://git/../escape?target=https://example.com/r.git",
        "willow://git/team-1?target=ext::sh%20-c%20id",
        "willow://git/team-1?target=https://example.com/r.git&branch=../bad",
        "willow://http/team-1",
    ] {
        assert!(parse_invite_uri(bad).is_err(), "expected invalid URI: {bad}");
    }

    // 2. Join from invite URI initializes room, saves remote with mode 0600, and pulls events.
    let (joined_dir, join_res, joined_room) =
        join_room(&uri, Some(&peer_a_root), DEFAULT_HTTP_TIMEOUT_SECS).unwrap();
    assert_eq!(join_res.pulled_events, 1);
    assert_eq!(joined_room.delivered.len(), 1);
    assert!(joined_room.delivered.contains_key(&ev1.event_id));
    assert_eq!(joined_room.latest_summary().as_deref(), Some("Team welcome"));

    let saved = read_room_remote(&joined_dir).unwrap().unwrap();
    assert_eq!(saved.transport, "http");
    assert_eq!(saved.auth_token.as_deref(), Some(token));

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let mode = fs::metadata(joined_dir.join("room.json"))
            .unwrap()
            .permissions()
            .mode()
            & 0o777;
        assert_eq!(mode, 0o600, "room.json with auth_token must be mode 0600");
    }

    // 3. sync_dir NEVER leaks saved remote/auth_token into a shared directory's room.json.
    let _ = sync_dir(&joined_dir, &shared_dir).unwrap();
    let shared_meta: Value =
        serde_json::from_str(&fs::read_to_string(shared_dir.join("room.json")).unwrap()).unwrap();
    assert!(
        shared_meta.get("remote").is_none(),
        "shared dir room.json must never contain local remote/auth_token"
    );

    // 4. CLI invite -> join -> flagless sync and --no-save test.
    let bin = env!("CARGO_BIN_EXE_daisugi");
    let run_cli = |args: &[&str]| -> (i32, String, String) {
        let out = Command::new(bin)
            .args(args)
            .env("HOME", tmp.path())
            .env("OPENDAISUGI_HOME", tmp.path().join("odhome"))
            .output()
            .expect("run daisugi");
        (
            out.status.code().unwrap_or(-1),
            String::from_utf8_lossy(&out.stdout).into_owned(),
            String::from_utf8_lossy(&out.stderr).into_owned(),
        )
    };

    let ra = peer_a_root.to_string_lossy().into_owned();
    let rb = peer_b_root.to_string_lossy().into_owned();
    // The saved token leaves only when the person asks for it.
    let (c, bare_out, bare_err) = run_cli(&["willow", "invite", "team-1", "--root", &ra, "--json"]);
    assert_eq!(c, 0, "stderr: {bare_err}");
    assert!(!format!("{bare_out}{bare_err}").contains(token));
    assert!(bare_err.contains("--show-token"), "{bare_err}");
    let bare: Value = serde_json::from_str(&bare_out).unwrap();
    assert_eq!(bare["left_out"], json!(["token"]));

    let (c, inv_out, inv_err) = run_cli(&[
        "willow",
        "invite",
        "team-1",
        "--root",
        &ra,
        "--json",
        "--show-token",
    ]);
    assert_eq!(c, 0, "stderr: {inv_err}");
    let inv_doc: Value = serde_json::from_str(&inv_out).unwrap();
    let inv_uri = inv_doc["uri"].as_str().unwrap().to_string();
    assert_eq!(
        inv_doc["command"].as_str().unwrap(),
        format!("daisugi willow join \"{inv_uri}\"")
    );

    let (c, join_out, join_err) = run_cli(&["willow", "join", &inv_uri, "--root", &rb, "--json"]);
    assert_eq!(c, 0, "stderr: {join_err}");
    let join_doc: Value = serde_json::from_str(&join_out).unwrap();
    assert_eq!(join_doc["room_id"], json!("team-1"));
    assert_eq!(join_doc["sync"]["pulled_events"], json!(1));
    assert_eq!(join_doc["pando_detected"], json!(false));
    assert_eq!(join_doc["pando_stores"], json!(0));
    assert!(join_err.contains(PANDO_MISSING_NOTICE));

    // Peer B posts with inline <summary> and runs FLAGLESS `daisugi willow sync team-1`.
    let (c, _, err) = run_cli(&[
        "willow",
        "post",
        "team-1",
        "--author",
        "bob",
        "--root",
        &rb,
        "Hello from Peer B\n<summary>Bob joined via 1-line invite</summary>",
    ]);
    assert_eq!(c, 0, "stderr: {err}");

    let (c, sync_out, sync_err) = run_cli(&["willow", "sync", "team-1", "--root", &rb, "--json"]);
    assert_eq!(c, 0, "stderr: {sync_err}");
    let sync_doc: Value = serde_json::from_str(&sync_out).unwrap();
    assert_eq!(sync_doc["pushed_events"], json!(1));

    // Flagless sync on Peer A pulls Bob's event.
    let (c, sync_a_out, sync_a_err) =
        run_cli(&["willow", "sync", "team-1", "--root", &ra, "--json"]);
    assert_eq!(c, 0, "stderr: {sync_a_err}");
    let sync_a_doc: Value = serde_json::from_str(&sync_a_out).unwrap();
    assert_eq!(sync_a_doc["pulled_events"], json!(1));
    assert_eq!(sync_a_doc["digest"], sync_doc["digest"]);

    // Verify --no-save does not overwrite saved remote in room.json.
    let alt_dir = tmp.path().join("alt-dir");
    let alt_str = alt_dir.to_string_lossy().into_owned();
    let (c, _, err) = run_cli(&[
        "willow",
        "sync",
        "team-1",
        "--dir",
        &alt_str,
        "--no-save",
        "--root",
        &ra,
    ]);
    assert_eq!(c, 0, "stderr: {err}");
    let still_http = read_room_remote(&joined_dir).unwrap().unwrap();
    assert_eq!(still_http.transport, "http");

    // Verify save_room_remote + status redacts auth_token.
    let _ = save_room_remote(&joined_dir, "http", &url, None, Some(token)).unwrap();
    let (c, st_out, _) = run_cli(&["willow", "status", "team-1", "--root", &ra, "--json"]);
    assert_eq!(c, 0);
    let st_doc: Value = serde_json::from_str(&st_out).unwrap();
    assert_eq!(st_doc["remote"]["auth_token_configured"], json!(true));
    assert!(st_doc["remote"].get("auth_token").is_none());

    handle.shutdown();
}

#[test]
fn room_pando_detection_and_willow_cli_alias_surface() {
    let tmp = TestTempDir::new("pando-cli");
    let od_home = tmp.path().join("odhome");
    fs::create_dir_all(&od_home).unwrap();
    let bin = env!("CARGO_BIN_EXE_daisugi");

    // 1. Visible top-level `willow` in `daisugi --help`; `room` stays hidden.
    let help_out = Command::new(bin)
        .args(["--help"])
        .env("HOME", tmp.path())
        .output()
        .expect("daisugi --help");
    assert!(help_out.status.success());
    let help_text = String::from_utf8(help_out.stdout).unwrap();
    assert!(help_text.contains("willow init"));
    assert!(help_text.contains("willow show"));
    assert!(help_text.contains("willow invite"));
    assert!(help_text.contains("willow join"));
    assert!(help_text.contains("willow mcp"));
    assert!(!help_text.contains("\n  room "));

    // Both `willow --help` and hidden `room --help` list all 11 subcommands.
    for alias in ["willow", "room"] {
        let sub_help = Command::new(bin)
            .args([alias, "--help"])
            .env("HOME", tmp.path())
            .output()
            .expect("sub help");
        assert!(sub_help.status.success());
        let txt = String::from_utf8(sub_help.stdout).unwrap();
        for cmd in [
            "init", "post", "sync", "serve", "view", "show", "status", "log", "invite", "join",
            "mcp",
        ] {
            assert!(txt.contains(cmd), "missing {cmd} in {alias} --help");
        }
    }

    // 2. Pando detection: absent initially.
    let status_none = detect_pando_status(Some(&od_home), None, None);
    assert!(!status_none.pando_detected);
    assert_eq!(status_none.pando_stores, 0);

    let init_no_pando = Command::new(bin)
        .args(["willow", "init", "pando-test", "--json"])
        .env("HOME", tmp.path())
        .env("OPENDAISUGI_HOME", &od_home)
        .output()
        .expect("willow init");
    assert!(init_no_pando.status.success());
    let init_stdout = String::from_utf8(init_no_pando.stdout).unwrap();
    let init_stderr = String::from_utf8(init_no_pando.stderr).unwrap();
    let init_doc: Value = serde_json::from_str(&init_stdout).unwrap();
    assert_eq!(init_doc["pando_detected"], json!(false));
    assert_eq!(init_doc["pando_stores"], json!(0));
    assert!(init_stderr.contains(PANDO_MISSING_NOTICE));
    assert!(!init_stdout.contains(PANDO_MISSING_NOTICE));

    // Create a hidden dot-dir and a symlink inside pando/ -> must still report 0!
    let pando_root = od_home.join("pando");
    fs::create_dir_all(pando_root.join(".hidden")).unwrap();
    let external = tmp.path().join("external-store");
    fs::create_dir_all(&external).unwrap();
    #[cfg(unix)]
    std::os::unix::fs::symlink(&external, pando_root.join("linked")).unwrap();

    let status_ignored = detect_pando_status(Some(&od_home), None, None);
    assert!(!status_ignored.pando_detected);
    assert_eq!(status_ignored.pando_stores, 0);

    // Add real non-dot non-symlink store -> detected = true, stores = 1, no stderr notice!
    fs::create_dir_all(pando_root.join("work")).unwrap();
    let status_found = detect_pando_status(Some(&od_home), None, None);
    assert!(status_found.pando_detected);
    assert_eq!(status_found.pando_stores, 1);

    let st_with_pando = Command::new(bin)
        .args(["willow", "status", "pando-test", "--json"])
        .env("HOME", tmp.path())
        .env("OPENDAISUGI_HOME", &od_home)
        .output()
        .expect("willow status");
    assert!(st_with_pando.status.success());
    let st_doc: Value = serde_json::from_slice(&st_with_pando.stdout).unwrap();
    let st_stderr = String::from_utf8(st_with_pando.stderr).unwrap();
    assert_eq!(st_doc["pando_detected"], json!(true));
    assert_eq!(st_doc["pando_stores"], json!(1));
    assert!(!st_stderr.contains(PANDO_MISSING_NOTICE));
}

#[test]
fn room_cli_binary_end_to_end() {
    let tmp = TestTempDir::new("cli-e2e");
    let root_a = tmp.path().join("a");
    let root_b = tmp.path().join("b");
    let bin = env!("CARGO_BIN_EXE_daisugi");

    let run_cli = |args: &[&str]| -> (i32, String, String) {
        let out = Command::new(bin)
            .args(args)
            .env("HOME", tmp.path())
            .env("OPENDAISUGI_HOME", tmp.path().join("odhome"))
            .output()
            .expect("run daisugi");
        (
            out.status.code().unwrap_or(-1),
            String::from_utf8_lossy(&out.stdout).into_owned(),
            String::from_utf8_lossy(&out.stderr).into_owned(),
        )
    };

    let ra = root_a.to_string_lossy().into_owned();
    let rb = root_b.to_string_lossy().into_owned();

    // Hidden `room` alias still works identically to `willow`.
    let (c, out, err) = run_cli(&["room", "init", "demo", "--root", &ra, "--json"]);
    assert_eq!(c, 0, "stderr: {err}");
    let init_doc: Value = serde_json::from_str(&out).unwrap();
    assert_eq!(init_doc["room_id"], json!("demo"));
    assert_eq!(init_doc["pando_detected"], json!(false));

    // Missing summary fails closed for bot_reply and system with structured error JSON on stderr.
    for strict_kind in ["bot_reply", "system"] {
        let (c, _out, err) = run_cli(&[
            "willow",
            "post",
            "demo",
            "--author",
            "bot-1",
            "--kind",
            strict_kind,
            "--root",
            &ra,
            "--json",
            "missing summary text",
        ]);
        assert_eq!(c, 2, "expected fail-closed for {strict_kind}");
        let err_doc: Value = serde_json::from_str(err.trim()).unwrap();
        assert_eq!(err_doc["ok"], json!(false));
        assert_eq!(err_doc["code"], json!("missing_summary"));
        assert_eq!(err_doc["hint"], json!(SUMMARY_HINT));
    }

    // Explicit invalid --summary STILL fails closed on kind=human.
    for (bad_sum, expected_code) in [
        ("", "missing_summary"),
        ("   ", "missing_summary"),
        ("line1\nline2", "invalid_summary"),
        (&"x".repeat(241), "summary_too_long"),
    ] {
        let (c, _out, err) = run_cli(&[
            "willow",
            "post",
            "demo",
            "--author",
            "alice",
            "--summary",
            bad_sum,
            "--root",
            &ra,
            "--json",
            "valid human prompt",
        ]);
        assert_eq!(c, 2, "expected fail-closed for bad_sum={bad_sum:?}");
        let err_doc: Value = serde_json::from_str(err.trim()).unwrap();
        assert_eq!(err_doc["code"], json!(expected_code));
    }

    // Valid post with --summary.
    let (c, out, err) = run_cli(&[
        "willow",
        "post",
        "demo",
        "--author",
        "alice",
        "--summary",
        "Rust CLI greeting",
        "--root",
        &ra,
        "--json",
        "hello from rust cli",
    ]);
    assert_eq!(c, 0, "stderr: {err}");
    let ev1: Value = serde_json::from_str(&out).unwrap();
    let eid1 = ev1["event_id"].as_str().unwrap().to_string();

    let (c, _, err) = run_cli(&["willow", "init", "demo", "--root", &rb]);
    assert_eq!(c, 0, "stderr: {err}");
    let (c, _, err) = run_cli(&[
        "willow",
        "post",
        "demo",
        "--author",
        "bob",
        "--kind",
        "bot_reply",
        "--model",
        "local-qwen",
        "--root",
        &rb,
        "reply from bob\nSummary: Bob replied",
    ]);
    assert_eq!(c, 0, "stderr: {err}");

    let dir_b_path = root_b.join("demo").to_string_lossy().into_owned();
    let (c, out, err) = run_cli(&[
        "willow",
        "sync",
        "demo",
        "--dir",
        &dir_b_path,
        "--root",
        &ra,
        "--json",
    ]);
    assert_eq!(c, 0, "stderr: {err}");
    let sync_doc: Value = serde_json::from_str(&out).unwrap();
    assert_eq!(sync_doc["pulled_events"], json!(1));
    assert_eq!(sync_doc["pushed_events"], json!(1));

    let (c, out_a, _) = run_cli(&["willow", "status", "demo", "--root", &ra, "--json"]);
    assert_eq!(c, 0);
    let (c, out_b, _) = run_cli(&["room", "status", "demo", "--root", &rb, "--json"]);
    assert_eq!(c, 0);
    let st_a: Value = serde_json::from_str(&out_a).unwrap();
    let st_b: Value = serde_json::from_str(&out_b).unwrap();
    assert_eq!(st_a["digest"], st_b["digest"]);
    assert_eq!(st_a["events"], json!(2));

    let (c, view_json_str, _) = run_cli(&[
        "willow",
        "view",
        "demo",
        "--format",
        "json",
        "--max-bytes",
        "4096",
        "--root",
        &ra,
    ]);
    assert_eq!(c, 0);
    assert!(view_json_str.len() <= 4096);
    let view_doc: Value = serde_json::from_str(&view_json_str).unwrap();
    assert_eq!(view_doc["digest"], st_a["digest"]);

    let (c, log_out, _) = run_cli(&["willow", "log", "demo", "--limit", "5", "--root", &ra]);
    assert_eq!(c, 0);
    assert!(log_out.contains(&eid1[..8]));
    assert!(log_out.contains("local-qwen"));

    // Verify sync_dir directly also rejects tampered remote files.
    let bad_file = root_b.join("demo/events/deadbeefdeadbeefdeadbeef.json");
    fs::write(&bad_file, r#"{"event_id":"deadbeefdeadbeefdeadbeef","room_id":"demo","author":"x","kind":"human","payload":{"summary":"bad","text":"bad"},"parents":[],"hlc_ms":1}"#).unwrap();
    let res = sync_dir(&root_a.join("demo"), &root_b.join("demo")).unwrap();
    assert_eq!(res.rejected_events, 1);
}

#[test]
fn room_live_python_rust_cross_client_parity_git_and_http() {
    let tmp = TestTempDir::new("py-rs-parity");

    // ------------------------------------------------------------------
    // Part 1: Byte-identical event_id, summary_id, digest, manifest, and
    //         smart-compacted render_view (with 100 KiB blob)
    // ------------------------------------------------------------------
    let py_hash_out = run_python_script(
        r#"
import json
from opendaisugi.room import RoomEvent, SummaryNode, WillowRoom, build_invite_uri

ev1 = RoomEvent(
    room_id="parity-room",
    author="alice",
    kind="human",
    payload={"text": "Привет 🚀 日本語 <tag>&\"'", "summary": "UTF-8 & symbols", "meta": {"z": 2, "a": 1}},
    parents=(),
    hlc_ms=1700000001000,
)
ev2 = RoomEvent(
    room_id="parity-room",
    author="bot-claude",
    kind="bot_reply",
    payload={
        "text": "BLOB_START:" + ("Z" * 102400) + ":BLOB_END",
        "summary": "100 KiB diagnostic trace attached",
        "model": "claude",
        "reply_to": ev1.event_id,
    },
    parents=(ev1.event_id,),
    hlc_ms=1700000002000,
)
s1 = SummaryNode(
    room_id="parity-room",
    span_hashes=(ev2.event_id, ev1.event_id),
    level=0,
    model_id="claude",
    summary_text="Summary with UTF-8 café & <xml>",
    hlc_ms=1700000003000,
    author="bot-claude",
)
r = WillowRoom("parity-room")
r.ingest_event(ev1)
r.ingest_event(ev2)
r.ingest_summary(s1)
uri = build_invite_uri("parity-room", "http", "http://127.0.0.1:8097", auth_token="sec+ret/42")
print(json.dumps({
    "ev1_id": ev1.event_id,
    "ev2_id": ev2.event_id,
    "sum_id": s1.summary_id,
    "digest": r.digest(),
    "heads": r.heads(),
    "manifest": r.manifest(),
    "view": r.render_view(32768),
    "md": r.render_markdown(32768),
    "invite_uri": uri,
}, ensure_ascii=False))
"#,
        &[],
    );
    let py_doc: Value = serde_json::from_str(&py_hash_out).unwrap();

    let mut p1 = Map::new();
    p1.insert("text".into(), json!("Привет 🚀 日本語 <tag>&\"'"));
    p1.insert("summary".into(), json!("UTF-8 & symbols"));
    p1.insert("meta".into(), json!({"z": 2, "a": 1}));
    let rs_ev1 = RoomEvent::new(
        "parity-room",
        "alice",
        "human",
        p1,
        vec![],
        1_700_000_001_000,
    )
    .unwrap();

    let mut p2 = Map::new();
    p2.insert(
        "text".into(),
        json!(format!("BLOB_START:{}:BLOB_END", "Z".repeat(102_400))),
    );
    p2.insert("summary".into(), json!("100 KiB diagnostic trace attached"));
    p2.insert("model".into(), json!("claude"));
    p2.insert("reply_to".into(), Value::String(rs_ev1.event_id.clone()));
    let rs_ev2 = RoomEvent::new(
        "parity-room",
        "bot-claude",
        "bot_reply",
        p2,
        vec![rs_ev1.event_id.clone()],
        1_700_000_002_000,
    )
    .unwrap();

    let rs_s1 = SummaryNode::new(
        "parity-room",
        vec![rs_ev2.event_id.clone(), rs_ev1.event_id.clone()],
        0,
        "claude",
        "Summary with UTF-8 café & <xml>",
        1_700_000_003_000,
        "bot-claude",
    )
    .unwrap();

    let mut rs_room = WillowRoom::new("parity-room").unwrap();
    assert!(rs_room.ingest_event(rs_ev1.clone()));
    assert!(rs_room.ingest_event(rs_ev2.clone()));
    assert!(rs_room.ingest_summary(rs_s1.clone()));

    assert_eq!(rs_ev1.event_id, py_doc["ev1_id"].as_str().unwrap());
    assert_eq!(rs_ev2.event_id, py_doc["ev2_id"].as_str().unwrap());
    assert_eq!(rs_s1.summary_id, py_doc["sum_id"].as_str().unwrap());
    assert_eq!(rs_room.digest(), py_doc["digest"].as_str().unwrap());
    assert_eq!(json!(rs_room.heads()), py_doc["heads"]);
    assert_eq!(
        canonical_json(&rs_room.manifest()),
        canonical_json(&py_doc["manifest"])
    );
    assert_eq!(
        canonical_json(&rs_room.render_view(32_768).unwrap()),
        canonical_json(&py_doc["view"])
    );
    assert_eq!(
        rs_room.render_markdown(32_768).unwrap(),
        py_doc["md"].as_str().unwrap()
    );
    assert_eq!(
        build_invite_uri(
            "parity-room",
            "http",
            "http://127.0.0.1:8097",
            None,
            Some("sec+ret/42")
        )
        .unwrap(),
        py_doc["invite_uri"].as_str().unwrap()
    );

    // ------------------------------------------------------------------
    // Part 2: Bare Git cross-client sync (Python <-> Rust)
    // ------------------------------------------------------------------
    let bare = tmp.path().join("parity.git");
    assert!(Command::new("git")
        .args(["init", "--bare"])
        .arg(&bare)
        .status()
        .unwrap()
        .success());
    let bare_str = bare.to_string_lossy().into_owned();
    let py_git_root = tmp.path().join("py-git");
    let rs_git_root = tmp.path().join("rs-git");

    let py_git_init = run_python_script(
        r#"
import json, sys
from opendaisugi.room import init_room, post_event, sync_git
rdir = init_room("xclient", root=sys.argv[1], created_ms=1700000000000)
ev = post_event(
    rdir,
    author="py-alice",
    text="Hello from Python <git> & 🚀",
    summary="Python git hello",
    hlc_ms=1700000010000,
)
res = sync_git(rdir, sys.argv[2], branch="main")
print(json.dumps({"event_id": ev.event_id, "digest": res.digest}))
"#,
        &[&py_git_root.to_string_lossy(), &bare_str],
    );
    let py_git_ev: Value = serde_json::from_str(&py_git_init).unwrap();

    let rs_git_dir = init_room("xclient", Some(&rs_git_root), Some(1_700_000_000_000)).unwrap();
    let rs_git_ev = post_event(
        &rs_git_dir,
        "rs-bob",
        "Hello from Rust <git> & 日本語\n<summary>Rust git hello</summary>",
        None,
        "human",
        None,
        None,
        Some(1_700_000_020_000),
    )
    .unwrap();
    let rs_git_res = sync_git(&rs_git_dir, &bare_str, "main", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    assert_eq!(rs_git_res.pulled_events, 1);
    assert_eq!(rs_git_res.pushed_events, 1);

    let py_git_final = run_python_script(
        r#"
import json, sys
from pathlib import Path
from opendaisugi.room import load_room, sync_git
rdir = Path(sys.argv[1]) / "xclient"
res = sync_git(rdir, sys.argv[2], branch="main")
r = load_room(rdir)
print(json.dumps({
    "pulled": res.pulled_events,
    "digest": res.digest,
    "heads": res.heads,
    "ordered": [e.event_id for e in r.ordered_events()],
}))
"#,
        &[&py_git_root.to_string_lossy(), &bare_str],
    );
    let py_git_doc: Value = serde_json::from_str(&py_git_final).unwrap();
    assert_eq!(py_git_doc["pulled"], json!(1));
    assert_eq!(rs_git_res.digest, py_git_doc["digest"].as_str().unwrap());
    assert_eq!(json!(rs_git_res.heads), py_git_doc["heads"]);
    assert_eq!(
        py_git_doc["ordered"],
        json!([py_git_ev["event_id"].as_str().unwrap(), rs_git_ev.event_id])
    );

    // ------------------------------------------------------------------
    // Part 3: Live Persistent HTTP /manifest + /sync: Python serve <-> Rust sync
    // ------------------------------------------------------------------
    let py_srv_root = tmp.path().join("py-srv");
    let rs_cli_root = tmp.path().join("rs-cli");
    let http_token = "cross-client-token-99";

    let py = repo_python();
    let manifest = PathBuf::from(env!("CARGO_MANIFEST_DIR"));
    let src_dir = manifest.join("../../src");

    let py_server_script = r#"
import sys
from opendaisugi.room import init_room, post_event, make_room_server
rdir = init_room("http-py-srv", root=sys.argv[1], created_ms=1700000000000)
post_event(
    rdir,
    author="py-server",
    text="Served by Python <http> & café",
    summary="Python relay genesis",
    hlc_ms=1700000100000,
)
srv = make_room_server(rdir, bind="127.0.0.1:0", token=sys.argv[2])
host, port = srv.server_address[:2]
print(f"http://{host}:{port}", flush=True)
try:
    srv.serve_forever()
except KeyboardInterrupt:
    pass
finally:
    srv.server_close()
"#;
    let mut py_child = Command::new(&py)
        .arg("-c")
        .arg(py_server_script)
        .arg(&py_srv_root)
        .arg(http_token)
        .env("PYTHONPATH", &src_dir)
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .expect("spawn python WillowHttpServer");

    let mut py_url = String::new();
    {
        let stdout = py_child.stdout.as_mut().expect("child stdout");
        let mut reader = BufReader::new(stdout);
        reader.read_line(&mut py_url).expect("read python server url");
    }
    let py_url = py_url.trim().to_string();
    assert!(
        py_url.starts_with("http://127.0.0.1:"),
        "unexpected python server url: {py_url:?}"
    );

    let rs_cli_dir =
        init_room("http-py-srv", Some(&rs_cli_root), Some(1_700_000_000_000)).unwrap();
    let rs_cli_ev = post_event(
        &rs_cli_dir,
        "rs-client",
        &format!("Pushed by Rust <http> & 🚀 {}", "B".repeat(20_000)),
        Some("Rust 20 KiB blob"),
        "human",
        None,
        None,
        Some(1_700_000_200_000),
    )
    .unwrap();

    let rs_sync_py = sync_http(&rs_cli_dir, &py_url, Some(http_token), 10).unwrap();
    assert_eq!(rs_sync_py.pulled_events, 1);
    assert_eq!(rs_sync_py.pushed_events, 1);

    let py_status_resp =
        http_request_raw(&py_url, "/status", "GET", None, Some(http_token), 5).unwrap();
    assert_eq!(py_status_resp.status, 200);
    let py_status: Value = serde_json::from_slice(&py_status_resp.body).unwrap();
    assert_eq!(rs_sync_py.digest, py_status["digest"].as_str().unwrap());
    assert_eq!(py_status["events"], json!(2));

    // Fetch Rust's event back from Python server via GET /events/<prefix>.
    let py_get_ev = http_request_raw(
        &py_url,
        &format!("/events/{}", &rs_cli_ev.event_id[..8]),
        "GET",
        None,
        Some(http_token),
        5,
    )
    .unwrap();
    assert_eq!(py_get_ev.status, 200);
    let py_ev_doc: Value = serde_json::from_slice(&py_get_ev.body).unwrap();
    assert_eq!(py_ev_doc["event_id"], json!(rs_cli_ev.event_id));

    let _ = py_child.kill();
    let _ = py_child.wait();

    // ------------------------------------------------------------------
    // Part 4: Live Persistent HTTP /manifest + /sync: Rust serve <-> Python sync
    // ------------------------------------------------------------------
    let rs_srv_root = tmp.path().join("rs-srv");
    let py_cli_root = tmp.path().join("py-cli");
    let rs_srv_dir =
        init_room("http-rs-srv", Some(&rs_srv_root), Some(1_700_000_000_000)).unwrap();
    let rs_srv_ev = post_event(
        &rs_srv_dir,
        "rs-server",
        "Served by Rust <relay> & Привет",
        Some("Rust relay genesis"),
        "human",
        None,
        None,
        Some(1_700_000_300_000),
    )
    .unwrap();

    persist_event(&rs_srv_dir, &rs_srv_ev).unwrap();
    let rs_srv = RoomHttpServer::bind(&rs_srv_dir, "127.0.0.1:0", Some(http_token)).unwrap();
    let rs_handle = rs_srv.start_background();
    let rs_url = rs_handle.url();

    let py_sync_out = run_python_script(
        r#"
import json, sys, urllib.error, urllib.request
from opendaisugi.room import init_room, post_event, sync_http, canonical_json

rdir = init_room("http-rs-srv", root=sys.argv[1], created_ms=1700000000000)
ev = post_event(
    rdir,
    author="py-client",
    text="Pushed by Python <relay> & 日本語 " + ("P" * 20000),
    summary="Python 20 KiB blob",
    hlc_ms=1700000400000,
)
res = sync_http(rdir, sys.argv[2], token=sys.argv[3])
res_noop = sync_http(rdir, sys.argv[2], token=sys.argv[3])

# Verify GET /events/<prefix> on Rust server returns exact event.
req_get = urllib.request.Request(
    f"{sys.argv[2]}/events/{ev.event_id[:8]}",
    headers={"Authorization": f"Bearer {sys.argv[3]}"},
    method="GET",
)
with urllib.request.urlopen(req_get, timeout=5) as resp:
    fetched = json.loads(resp.read().decode("utf-8"))

# Confirm Rust relay rejects tampered POST from Python with structured HTTP 400.
tampered = ev.to_dict()
tampered["payload"]["text"] = "forged-by-mallory"
req = urllib.request.Request(
    f"{sys.argv[2]}/sync",
    data=canonical_json({"have_events": [], "have_summaries": [], "events": [tampered], "summaries": []}).encode("utf-8"),
    headers={
        "Authorization": f"Bearer {sys.argv[3]}",
        "Content-Type": "application/json",
    },
    method="POST",
)
tamper_status = 0
tamper_code = ""
try:
    urllib.request.urlopen(req, timeout=5)
except urllib.error.HTTPError as exc:
    tamper_status = exc.code
    tamper_code = json.loads(exc.read().decode("utf-8")).get("code", "")

print(json.dumps({
    "pulled": res.pulled_events,
    "pushed": res.pushed_events,
    "noop_pulled": res_noop.pulled_events,
    "noop_pushed": res_noop.pushed_events,
    "digest": res.digest,
    "heads": res.heads,
    "fetched_id": fetched["event_id"],
    "expected_id": ev.event_id,
    "tamper_status": tamper_status,
    "tamper_code": tamper_code,
}))
"#,
        &[&py_cli_root.to_string_lossy(), &rs_url, http_token],
    );
    let py_sync_doc: Value = serde_json::from_str(&py_sync_out).unwrap();
    assert_eq!(py_sync_doc["pulled"], json!(1));
    assert_eq!(py_sync_doc["pushed"], json!(1));
    assert_eq!(py_sync_doc["noop_pulled"], json!(0));
    assert_eq!(py_sync_doc["noop_pushed"], json!(0));
    assert_eq!(py_sync_doc["fetched_id"], py_sync_doc["expected_id"]);
    assert_eq!(py_sync_doc["tamper_status"], json!(400));
    assert_eq!(py_sync_doc["tamper_code"], json!("hash_mismatch"));

    let rs_srv_room = load_room(&rs_srv_dir).unwrap();
    assert_eq!(rs_srv_room.delivered.len(), 2);
    assert_eq!(
        rs_srv_room.digest(),
        py_sync_doc["digest"].as_str().unwrap()
    );
    assert_eq!(json!(rs_srv_room.heads()), py_sync_doc["heads"]);

    eprintln!(
        "PY_RS_PARITY_PROOF: event_id={} digest={}",
        rs_ev1.event_id,
        rs_srv_room.digest()
    );

    rs_handle.shutdown();
}

#[test]
fn room_human_auto_summary_edge_cases_and_python_parity() {
    let tmp = TestTempDir::new("human-auto-sum");

    let long_prose = (0..60)
        .map(|i| format!("word{i:03}"))
        .collect::<Vec<_>>()
        .join(" ");
    let long_unbroken = "a".repeat(300);
    let long_unicode = "café 日本語 🚀 ".repeat(30);
    let early_space_unicode = format!("{} {}", "я".repeat(15), "β".repeat(250));
    let exact_240 = "x".repeat(240);
    let boundary_space_237 = format!("{} tail", "b".repeat(237));
    let cr_and_lsep = "   \r\r\u{2028}  ### > - Nested   markdown\tprompt\r\nSecond line";

    let vectors: Vec<(&str, String)> = vec![
        (
            "multiline_spaces",
            "\n\n   Review   the\tdeployment   plan.\nSecond line details.".to_string(),
        ),
        (
            "bullet",
            "- Fix login timeout\n- Add regression tests".to_string(),
        ),
        ("heading", "## Sprint 14 Goals\nMore details".to_string()),
        ("quote", "> Quoted user question\nBody".to_string()),
        ("rule_divider", "---\nActual prompt line".to_string()),
        ("tilde_fence", "~~~\ncode body line\n~~~".to_string()),
        (
            "backtick_fence",
            "```python\ndef solve(x):\n    return x + 1\n```".to_string(),
        ),
        ("empty_fences", "```\n```".to_string()),
        ("empty", "".to_string()),
        ("whitespace_only", "   \n\t  ".to_string()),
        ("long_prose", long_prose.clone()),
        ("long_unbroken", long_unbroken.clone()),
        ("unicode_short", "café 日本語 deploy ✓\nmore".to_string()),
        ("long_unicode", long_unicode.clone()),
        ("early_space_unicode", early_space_unicode),
        ("exact_240", exact_240.clone()),
        ("boundary_space_237", boundary_space_237),
        ("cr_and_lsep", cr_and_lsep.to_string()),
    ];

    // Local sanity assertions matching Python oracle.
    assert_eq!(
        derive_human_summary("\n\n   Review   the\tdeployment   plan.\nSecond line details."),
        "Review the deployment plan."
    );
    assert_eq!(
        derive_human_summary("- Fix login timeout\n- Add regression tests"),
        "Fix login timeout"
    );
    assert_eq!(
        derive_human_summary("## Sprint 14 Goals\nMore details"),
        "Sprint 14 Goals"
    );
    assert_eq!(
        derive_human_summary("> Quoted user question\nBody"),
        "Quoted user question"
    );
    assert_eq!(
        derive_human_summary("---\nActual prompt line"),
        "Actual prompt line"
    );
    assert_eq!(
        derive_human_summary("```python\ndef solve(x):\n    return x + 1\n```"),
        "def solve(x):"
    );
    assert_eq!(derive_human_summary("```\n```"), "Human prompt");
    assert_eq!(derive_human_summary(""), "Human prompt");
    assert_eq!(derive_human_summary("   \n\t  "), "Human prompt");
    assert_eq!(derive_human_summary(&long_unbroken), format!("{}...", "a".repeat(237)));
    assert_eq!(derive_human_summary(&exact_240), exact_240);

    // Live Python <-> Rust character-for-character summary & event_id parity check.
    let inputs_json = serde_json::to_string(
        &vectors
            .iter()
            .map(|(k, v)| json!([k, v]))
            .collect::<Vec<_>>(),
    )
    .unwrap();
    let py_root = tmp.path().join("py-auto");
    let py_out = run_python_script(
        r#"
import json, sys
from opendaisugi.room import derive_human_summary, init_room, load_room, post_event

vectors = json.loads(sys.argv[1])
rdir = init_room("auto-parity", root=sys.argv[2], created_ms=1700000000000)
summaries = {}
event_ids = {}
for idx, (label, text) in enumerate(vectors):
    summaries[label] = derive_human_summary(text)
    ev = post_event(
        rdir,
        author="alice",
        kind="human",
        text=text,
        hlc_ms=1700000001000 + idx,
    )
    assert set(ev.payload.keys()) == {"text", "summary"}
    event_ids[label] = ev.event_id

room = load_room(rdir)
print(json.dumps({
    "summaries": summaries,
    "event_ids": event_ids,
    "digest": room.digest(),
}, ensure_ascii=False))
"#,
        &[&inputs_json, &py_root.to_string_lossy()],
    );
    let py_doc: Value = serde_json::from_str(&py_out).unwrap();

    let rs_root = tmp.path().join("rs-auto");
    let rs_dir = init_room("auto-parity", Some(&rs_root), Some(1_700_000_000_000)).unwrap();
    for (idx, (label, text)) in vectors.iter().enumerate() {
        let rs_sum = derive_human_summary(text);
        let py_sum = py_doc["summaries"][label].as_str().unwrap();
        assert_eq!(
            rs_sum, py_sum,
            "derive_human_summary mismatch on vector {label:?}"
        );
        assert!(rs_sum.chars().count() >= 1 && rs_sum.chars().count() <= MAX_SUMMARY_CHARS);

        let ev = post_event(
            &rs_dir,
            "alice",
            text,
            None,
            "human",
            None,
            None,
            Some(1_700_000_001_000 + idx as u64),
        )
        .unwrap();
        let keys: Vec<&String> = ev.payload.keys().collect();
        assert_eq!(keys, vec!["summary", "text"], "no extra payload keys");
        assert_eq!(
            ev.event_id,
            py_doc["event_ids"][label].as_str().unwrap(),
            "event_id mismatch on vector {label:?}"
        );
    }

    let rs_room = load_room(&rs_dir).unwrap();
    assert_eq!(rs_room.digest(), py_doc["digest"].as_str().unwrap());

    // Explicit invalid summary still fails closed even with allow_auto_summary=true.
    for (bad, code) in [
        ("", "missing_summary"),
        ("   ", "missing_summary"),
        ("line1\nline2", "invalid_summary"),
        ("line1\rline2", "invalid_summary"),
        (&"z".repeat(241), "summary_too_long"),
    ] {
        let err = extract_summary_and_text_with_auto("Good body", Some(bad), true).unwrap_err();
        assert_eq!(err.code(), code, "bad summary {bad:?}");
    }

    // Wire/ingest validation STILL rejects raw human events missing payload["summary"].
    let mut raw_missing_payload = Map::new();
    raw_missing_payload.insert("text".into(), json!("Forged human event without summary"));
    let forged_id = compute_event_id(
        "auto-parity",
        "alice",
        "human",
        &raw_missing_payload,
        &[],
        1_700_000_999_000,
    );
    let raw_missing = json!({
        "room_id": "auto-parity",
        "author": "alice",
        "kind": "human",
        "payload": raw_missing_payload,
        "parents": [],
        "hlc_ms": 1_700_000_999_000u64,
        "event_id": forged_id,
    });
    let mut loaded = load_room(&rs_dir).unwrap();
    let (accepted, reason) = loaded.ingest_raw_event(&raw_missing, None);
    assert!(!accepted);
    assert!(
        reason.to_ascii_lowercase().contains("summary"),
        "unexpected reason: {reason}"
    );

    eprintln!(
        "PY_RS_AUTO_SUMMARY_PARITY: vectors={} digest={}",
        vectors.len(),
        rs_room.digest()
    );
}

fn mcp_call_tool(server: &WillowMcpServer, name: &str, arguments: Value, req_id: i64) -> Value {
    let resp = server
        .handle_message(&json!({
            "jsonrpc": "2.0",
            "id": req_id,
            "method": "tools/call",
            "params": {"name": name, "arguments": arguments},
        }))
        .expect("expected JSON-RPC response");
    assert!(resp.get("result").is_some(), "unexpected resp: {resp}");
    resp["result"].clone()
}

#[test]
fn room_mcp_protocol_tools_and_e2e_stdio() {
    let tmp = TestTempDir::new("mcp-e2e");

    // ------------------------------------------------------------------
    // 1. Handshake, notifications, ping, tools/list, and JSON-RPC errors
    // ------------------------------------------------------------------
    let server = WillowMcpServer::new(None, Some(tmp.path())).unwrap();

    let init_resp = server
        .handle_message(&json!({
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {
                "protocolVersion": "2025-03-26",
                "capabilities": {},
                "clientInfo": {"name": "test-client", "version": "0.1"},
            },
        }))
        .unwrap();
    assert_eq!(init_resp["id"], json!(1));
    assert_eq!(init_resp["result"]["protocolVersion"], json!("2025-03-26"));
    assert_eq!(init_resp["result"]["serverInfo"]["name"], json!("daisugi-willow"));
    assert!(init_resp["result"]["capabilities"].get("tools").is_some());

    // Notifications MUST NOT emit a response.
    assert!(server
        .handle_message(&json!({"jsonrpc": "2.0", "method": "notifications/initialized"}))
        .is_none());
    assert!(server
        .handle_message(&json!({"jsonrpc": "2.0", "method": "notifications/cancelled"}))
        .is_none());
    assert!(server
        .handle_message(&json!({"jsonrpc": "2.0", "method": "notifications/other"}))
        .is_none());

    // Ping returns empty object.
    let ping_resp = server
        .handle_message(&json!({"jsonrpc": "2.0", "id": 2, "method": "ping"}))
        .unwrap();
    assert_eq!(ping_resp, json!({"jsonrpc": "2.0", "id": 2, "result": {}}));

    // tools/list exposes ONLY the 4 focused tools in exact order.
    let list_resp = server
        .handle_message(&json!({"jsonrpc": "2.0", "id": 3, "method": "tools/list"}))
        .unwrap();
    let tools = list_resp["result"]["tools"].as_array().unwrap();
    let tool_names: Vec<&str> = tools
        .iter()
        .map(|t| t["name"].as_str().unwrap())
        .collect();
    assert_eq!(
        tool_names,
        vec!["willow_view", "willow_post", "willow_show", "willow_sync"]
    );
    for t in tools {
        let req = t["inputSchema"]["required"].as_array().unwrap();
        assert!(req.contains(&json!("room")));
    }

    // Scoped default_room makes 'room' optional in tool schemas.
    let scoped = WillowMcpServer::new(Some("sprint-1"), Some(tmp.path())).unwrap();
    for t in scoped.tool_definitions() {
        let req = t["inputSchema"]["required"].as_array().unwrap();
        assert!(!req.contains(&json!("room")));
    }

    // Protocol error codes.
    let bad_method = server
        .handle_message(&json!({"jsonrpc": "2.0", "id": 4, "method": "resources/list"}))
        .unwrap();
    assert_eq!(bad_method["error"]["code"], json!(JSONRPC_METHOD_NOT_FOUND));

    let bad_tool = server
        .handle_message(&json!({
            "jsonrpc": "2.0",
            "id": 5,
            "method": "tools/call",
            "params": {"name": "nonexistent_tool", "arguments": {}},
        }))
        .unwrap();
    assert_eq!(bad_tool["error"]["code"], json!(JSONRPC_INVALID_PARAMS));

    let bad_req = server
        .handle_message(&json!({"jsonrpc": "1.0", "id": 6, "method": "ping"}))
        .unwrap();
    assert_eq!(bad_req["error"]["code"], json!(JSONRPC_INVALID_REQUEST));

    // Parse error via stdio stream.
    let mut out_buf: Vec<u8> = Vec::new();
    server
        .serve(Cursor::new(b"{not valid json\n"), &mut out_buf)
        .unwrap();
    let out_str = String::from_utf8(out_buf).unwrap();
    let lines: Vec<&str> = out_str.lines().collect();
    assert_eq!(lines.len(), 1);
    let parse_err: Value = serde_json::from_str(lines[0]).unwrap();
    assert_eq!(parse_err["error"]["code"], json!(JSONRPC_PARSE_ERROR));
    assert_eq!(parse_err["id"], Value::Null);

    // ------------------------------------------------------------------
    // 2. willow_post: bot fail-closed vs human auto-summary
    // ------------------------------------------------------------------
    let alpha_dir = init_room("alpha", Some(tmp.path()), Some(1_700_000_000_000)).unwrap();

    // Default kind='bot_reply' without summary fails closed.
    let err_res = mcp_call_tool(
        &server,
        "willow_post",
        json!({"room": "alpha", "author": "bot-claude", "text": "Finished review."}),
        10,
    );
    assert_eq!(err_res["isError"], json!(true));
    let err_doc: Value = serde_json::from_str(err_res["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(err_doc["ok"], json!(false));
    assert_eq!(err_doc["code"], json!("missing_summary"));
    assert!(err_doc.get("hint").is_some());

    // kind='human' without summary auto-derives a clean single-line summary.
    let human_res = mcp_call_tool(
        &server,
        "willow_post",
        json!({
            "room": "alpha",
            "author": "alice",
            "kind": "human",
            "text": "- Review release checklist\nAlso check latency metrics.",
        }),
        11,
    );
    assert_eq!(human_res["isError"], json!(false));
    let human_doc: Value =
        serde_json::from_str(human_res["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(human_doc["ok"], json!(true));
    assert_eq!(human_doc["kind"], json!("human"));
    assert_eq!(human_doc["summary"], json!("Review release checklist"));
    let human_eid = human_doc["event_id"].as_str().unwrap().to_string();
    assert_eq!(human_eid.len(), 24);
    assert_eq!(human_doc["heads"], json!([human_eid]));
    let stored_human = load_room(&alpha_dir).unwrap();
    let stored_ev = stored_human.get_event(&human_eid).unwrap();
    let payload_keys: Vec<&String> = stored_ev.payload.keys().collect();
    assert_eq!(payload_keys, vec!["summary", "text"]);

    // Explicit invalid summary on kind='human' STILL fails closed.
    for (bad_sum, code) in [
        ("", "missing_summary"),
        ("a\nb", "invalid_summary"),
        (&"z".repeat(241), "summary_too_long"),
    ] {
        let bad_res = mcp_call_tool(
            &server,
            "willow_post",
            json!({
                "room": "alpha",
                "author": "alice",
                "kind": "human",
                "text": "Normal prompt",
                "summary": bad_sum,
            }),
            12,
        );
        assert_eq!(bad_res["isError"], json!(true));
        let bad_doc: Value =
            serde_json::from_str(bad_res["content"][0]["text"].as_str().unwrap()).unwrap();
        assert_eq!(bad_doc["code"], json!(code));
    }

    // bot_reply with explicit summary + reply_to + model succeeds.
    let bot_res = mcp_call_tool(
        &server,
        "willow_post",
        json!({
            "room": "alpha",
            "author": "bot-claude",
            "text": "Checklist verified and latency is under 10ms.",
            "summary": "Checklist verified; latency <10ms",
            "model": "claude",
            "reply_to": human_eid,
        }),
        13,
    );
    assert_eq!(bot_res["isError"], json!(false));
    let bot_doc: Value =
        serde_json::from_str(bot_res["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(bot_doc["kind"], json!("bot_reply"));
    assert_eq!(bot_doc["summary"], json!("Checklist verified; latency <10ms"));

    // bot_reply with inline <summary>...</summary> succeeds.
    let inline_res = mcp_call_tool(
        &server,
        "willow_post",
        json!({
            "room": "alpha",
            "author": "bot-gemini",
            "text": "Detailed trace attached.\n<summary>Attached trace</summary>",
        }),
        14,
    );
    assert_eq!(inline_res["isError"], json!(false));
    let inline_doc: Value =
        serde_json::from_str(inline_res["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(inline_doc["summary"], json!("Attached trace"));

    // Invalid reply_to fails closed with invalid_before_u.
    let bad_reply = mcp_call_tool(
        &server,
        "willow_post",
        json!({
            "room": "alpha",
            "author": "bot-claude",
            "text": "Replying to missing event",
            "summary": "Bad reply",
            "reply_to": "f".repeat(24),
        }),
        15,
    );
    assert_eq!(bad_reply["isError"], json!(true));
    let bad_reply_doc: Value =
        serde_json::from_str(bad_reply["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(bad_reply_doc["code"], json!("invalid_before_u"));

    // ------------------------------------------------------------------
    // 3. willow_view & willow_show with 20 KB blob and missing room/event
    // ------------------------------------------------------------------
    let logs_dir = init_room("logs", Some(tmp.path()), Some(1_700_000_000_000)).unwrap();
    let huge_log = format!("BUILD START\n{}\nBUILD END", "L".repeat(20_000));
    let blob_ev = post_event(
        &logs_dir,
        "ci-bot",
        &huge_log,
        Some("20 KB build log attached"),
        "bot_reply",
        None,
        None,
        Some(1000),
    )
    .unwrap();
    let logs_srv = WillowMcpServer::new(Some("logs"), Some(tmp.path())).unwrap();

    let md_res = mcp_call_tool(&logs_srv, "willow_view", json!({"max_bytes": 4096}), 20);
    assert_eq!(md_res["isError"], json!(false));
    let md_text = md_res["content"][0]["text"].as_str().unwrap();
    assert!(md_text.len() <= 4096);
    assert!(md_text.contains("20 KB build log attached"));
    assert!(md_text.contains(&format!("daisugi willow show logs {}", blob_ev.event_id)));

    let json_res = mcp_call_tool(&logs_srv, "willow_view", json!({"format": "json"}), 21);
    assert_eq!(json_res["isError"], json!(false));
    let json_text = json_res["content"][0]["text"].as_str().unwrap();
    assert!(json_text.len() <= DEFAULT_MAX_VIEW_BYTES);
    let view_obj: Value = serde_json::from_str(json_text).unwrap();
    assert_eq!(view_obj["room_id"], json!("logs"));
    assert_eq!(view_obj["events"][0]["payload"]["compacted"], json!(true));

    // willow_show retrieves verbatim text using a 6-char hex prefix.
    let show_text = mcp_call_tool(
        &logs_srv,
        "willow_show",
        json!({"event_id": &blob_ev.event_id[..6]}),
        22,
    );
    assert_eq!(show_text["isError"], json!(false));
    assert_eq!(show_text["content"][0]["text"].as_str().unwrap(), huge_log);

    // willow_show JSON format returns complete event record.
    let show_json = mcp_call_tool(
        &logs_srv,
        "willow_show",
        json!({"event_id": blob_ev.event_id, "format": "json"}),
        23,
    );
    assert_eq!(show_json["isError"], json!(false));
    let ev_doc: Value =
        serde_json::from_str(show_json["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(ev_doc["event_id"], json!(blob_ev.event_id));
    assert_eq!(ev_doc["payload"]["text"], json!(huge_log));

    // Nonexistent room returns structured room_not_found error with init hint.
    let missing_room = mcp_call_tool(
        &logs_srv,
        "willow_view",
        json!({"room": "does-not-exist"}),
        24,
    );
    assert_eq!(missing_room["isError"], json!(true));
    let missing_doc: Value =
        serde_json::from_str(missing_room["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(missing_doc["code"], json!("room_not_found"));
    assert!(missing_doc["hint"]
        .as_str()
        .unwrap()
        .contains("daisugi willow init"));

    // Nonexistent event returns structured event_not_found error.
    let missing_ev = mcp_call_tool(&logs_srv, "willow_show", json!({"event_id": "deadbeef"}), 25);
    assert_eq!(missing_ev["isError"], json!(true));
    let missing_ev_doc: Value =
        serde_json::from_str(missing_ev["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(missing_ev_doc["code"], json!("event_not_found"));

    // ------------------------------------------------------------------
    // 4. willow_sync: dir + flagless saved remote + loopback HTTP relay
    // ------------------------------------------------------------------
    let root_a = tmp.path().join("sync-peer-a");
    let root_b = tmp.path().join("sync-peer-b");
    let shared_dir = tmp.path().join("sync-shared");
    let dir_a = init_room("sync-room", Some(&root_a), Some(1_700_000_000_000)).unwrap();
    let dir_b = init_room("sync-room", Some(&root_b), Some(1_700_000_000_000)).unwrap();
    post_event(
        &dir_a,
        "alice",
        "First prompt from peer A",
        None,
        "human",
        None,
        None,
        Some(1000),
    )
    .unwrap();

    let srv_a = WillowMcpServer::new(Some("sync-room"), Some(&root_a)).unwrap();
    let srv_b = WillowMcpServer::new(Some("sync-room"), Some(&root_b)).unwrap();

    let no_remote = mcp_call_tool(&srv_a, "willow_sync", json!({}), 30);
    assert_eq!(no_remote["isError"], json!(true));
    let no_remote_doc: Value =
        serde_json::from_str(no_remote["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(no_remote_doc["code"], json!("no_saved_remote"));

    let partial = mcp_call_tool(&srv_a, "willow_sync", json!({"remote_kind": "dir"}), 31);
    assert_eq!(partial["isError"], json!(true));
    let partial_doc: Value =
        serde_json::from_str(partial["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(partial_doc["code"], json!("invalid_remote"));

    let sync_a1 = mcp_call_tool(
        &srv_a,
        "willow_sync",
        json!({"remote_kind": "dir", "target": shared_dir.to_string_lossy()}),
        32,
    );
    assert_eq!(sync_a1["isError"], json!(false));
    let doc_a1: Value =
        serde_json::from_str(sync_a1["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(doc_a1["ok"], json!(true));
    assert_eq!(doc_a1["pushed_events"], json!(1));
    let saved_a = read_room_remote(&dir_a).unwrap().unwrap();
    assert_eq!(saved_a.transport, "dir");

    let sync_b1 = mcp_call_tool(
        &srv_b,
        "willow_sync",
        json!({"remote_kind": "dir", "target": shared_dir.to_string_lossy()}),
        33,
    );
    assert_eq!(sync_b1["isError"], json!(false));
    let doc_b1: Value =
        serde_json::from_str(sync_b1["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(doc_b1["pulled_events"], json!(1));

    let post_b = mcp_call_tool(
        &srv_b,
        "willow_post",
        json!({"author": "bot-b", "text": "Reply from peer B", "summary": "Peer B replied"}),
        34,
    );
    assert_eq!(post_b["isError"], json!(false));

    let sync_b2 = mcp_call_tool(&srv_b, "willow_sync", json!({}), 35);
    assert_eq!(sync_b2["isError"], json!(false));
    let doc_b2: Value =
        serde_json::from_str(sync_b2["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(doc_b2["pushed_events"], json!(1));

    let sync_a2 = mcp_call_tool(&srv_a, "willow_sync", json!({}), 36);
    assert_eq!(sync_a2["isError"], json!(false));
    let doc_a2: Value =
        serde_json::from_str(sync_a2["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(doc_a2["pulled_events"], json!(1));
    assert_eq!(
        doc_a2["digest"].as_str().unwrap(),
        load_room(&dir_b).unwrap().digest()
    );

    // Loopback HTTP relay sync with auth_token + saved flagless push.
    let http_srv_root = tmp.path().join("http-srv");
    let http_peer_root = tmp.path().join("http-peer");
    let http_srv_dir =
        init_room("http-mcp", Some(&http_srv_root), Some(1_700_000_000_000)).unwrap();
    let http_peer_dir =
        init_room("http-mcp", Some(&http_peer_root), Some(1_700_000_000_000)).unwrap();
    post_event(
        &http_srv_dir,
        "alice",
        "Relay ready",
        None,
        "human",
        None,
        None,
        Some(2000),
    )
    .unwrap();

    let token = "mcp-relay-secret";
    let http_srv = RoomHttpServer::bind(&http_srv_dir, "127.0.0.1:0", Some(token)).unwrap();
    let http_handle = http_srv.start_background();
    let http_url = http_handle.url();

    let mcp_http = WillowMcpServer::new(Some("http-mcp"), Some(&http_peer_root)).unwrap();
    let res_http = mcp_call_tool(
        &mcp_http,
        "willow_sync",
        json!({
            "remote_kind": "http",
            "target": http_url,
            "auth_token": token,
        }),
        40,
    );
    assert_eq!(res_http["isError"], json!(false));
    let http_doc: Value =
        serde_json::from_str(res_http["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(http_doc["pulled_events"], json!(1));
    assert_eq!(
        http_doc["digest"].as_str().unwrap(),
        load_room(&http_srv_dir).unwrap().digest()
    );

    post_event(
        &http_peer_dir,
        "bob",
        "Pushed over saved HTTP",
        None,
        "human",
        None,
        None,
        Some(2010),
    )
    .unwrap();
    let res_flagless = mcp_call_tool(&mcp_http, "willow_sync", json!({}), 41);
    assert_eq!(res_flagless["isError"], json!(false));
    let flagless_doc: Value =
        serde_json::from_str(res_flagless["content"][0]["text"].as_str().unwrap()).unwrap();
    assert_eq!(flagless_doc["pushed_events"], json!(1));
    assert_eq!(
        load_room(&http_srv_dir).unwrap().digest(),
        load_room(&http_peer_dir).unwrap().digest()
    );
    http_handle.shutdown();

    // ------------------------------------------------------------------
    // 5. Live `daisugi willow mcp` binary stdio subprocess E2E + Python tool parity
    // ------------------------------------------------------------------
    let bin = env!("CARGO_BIN_EXE_daisugi");

    // Invalid --room fails closed with exit 2 before entering stdio loop.
    let bad_cli = Command::new(bin)
        .args([
            "willow",
            "mcp",
            "--room",
            "../evil",
            "--root",
            &tmp.path().to_string_lossy(),
        ])
        .env("HOME", tmp.path())
        .output()
        .expect("run bad willow mcp");
    assert_eq!(bad_cli.status.code(), Some(2));
    assert!(bad_cli.stdout.is_empty());

    let live_root = tmp.path().join("live-rooms");
    let live_shared = tmp.path().join("live-shared");
    init_room("live-mcp", Some(&live_root), Some(1_700_000_000_000)).unwrap();

    let messages = vec![
        json!({
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {"protocolVersion": "2024-11-05", "capabilities": {}, "clientInfo": {}},
        }),
        json!({"jsonrpc": "2.0", "method": "notifications/initialized"}),
        json!({"jsonrpc": "2.0", "id": 2, "method": "ping"}),
        json!({"jsonrpc": "2.0", "id": 3, "method": "tools/list"}),
        json!({
            "jsonrpc": "2.0",
            "id": 4,
            "method": "tools/call",
            "params": {
                "name": "willow_post",
                "arguments": {
                    "author": "alice",
                    "kind": "human",
                    "text": "Hello from live Rust MCP stdio session!",
                },
            },
        }),
        json!({
            "jsonrpc": "2.0",
            "id": 5,
            "method": "tools/call",
            "params": {
                "name": "willow_view",
                "arguments": {"format": "markdown"},
            },
        }),
        json!({
            "jsonrpc": "2.0",
            "id": 6,
            "method": "tools/call",
            "params": {
                "name": "willow_sync",
                "arguments": {"remote_kind": "dir", "target": live_shared.to_string_lossy()},
            },
        }),
    ];
    let mut stdin_payload = String::new();
    for m in &messages {
        stdin_payload.push_str(&serde_json::to_string(m).unwrap());
        stdin_payload.push('\n');
    }

    let mut child = Command::new(bin)
        .args([
            "willow",
            "mcp",
            "--room",
            "live-mcp",
            "--root",
            &live_root.to_string_lossy(),
        ])
        .env("HOME", tmp.path())
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .expect("spawn daisugi willow mcp");
    child
        .stdin
        .take()
        .unwrap()
        .write_all(stdin_payload.as_bytes())
        .unwrap();
    let out = child.wait_with_output().expect("wait willow mcp");
    assert!(
        out.status.success(),
        "stderr={}",
        String::from_utf8_lossy(&out.stderr)
    );
    let stdout_str = String::from_utf8(out.stdout).unwrap();
    let out_lines: Vec<&str> = stdout_str
        .lines()
        .filter(|l| !l.trim().is_empty())
        .collect();
    assert_eq!(out_lines.len(), 6, "out_lines={out_lines:?}");
    let responses: Vec<Value> = out_lines
        .iter()
        .map(|l| serde_json::from_str(l).expect("clean JSON-RPC 2.0 line on stdout"))
        .collect();
    let ids: Vec<i64> = responses.iter().map(|r| r["id"].as_i64().unwrap()).collect();
    assert_eq!(ids, vec![1, 2, 3, 4, 5, 6]);

    let live_post: Value =
        serde_json::from_str(responses[3]["result"]["content"][0]["text"].as_str().unwrap())
            .unwrap();
    assert_eq!(live_post["ok"], json!(true));
    assert_eq!(
        live_post["summary"],
        json!("Hello from live Rust MCP stdio session!")
    );
    let live_view = responses[4]["result"]["content"][0]["text"].as_str().unwrap();
    assert!(live_view.contains("# Willow Room: live-mcp"));
    assert!(live_view.contains("Hello from live Rust MCP stdio session!"));
    let live_sync: Value =
        serde_json::from_str(responses[5]["result"]["content"][0]["text"].as_str().unwrap())
            .unwrap();
    assert_eq!(live_sync["pushed_events"], json!(1));
    assert_eq!(live_sync["digest"], live_post["digest"]);

    // Verify `tools/list` schema parity against Python WillowMcpServer.
    let py_tools_out = run_python_script(
        r#"
import json
from opendaisugi.room_mcp import WillowMcpServer
srv = WillowMcpServer(default_room="live-mcp")
print(json.dumps(srv.tool_definitions(), sort_keys=True, separators=(",", ":"), ensure_ascii=False))
"#,
        &[],
    );
    let py_tools: Value = serde_json::from_str(py_tools_out.trim()).unwrap();
    assert_eq!(
        canonical_json(&responses[2]["result"]["tools"]),
        canonical_json(&py_tools)
    );
}

#[test]
fn test_sync_git_dead_remote_with_cached_clone_fails_closed() {
    let tmp = TestTempDir::new("dead-remote");
    let bare = tmp.path().join("remote.git");
    let status = Command::new("git")
        .args(["init", "--bare", "-b", "main"])
        .arg(&bare)
        .status()
        .unwrap();
    assert!(status.success());

    let rdir = init_room("dead-remote", Some(&tmp.path().join("rooms")), Some(1000)).unwrap();
    post_event(
        &rdir,
        "alice",
        "first post",
        Some("First post"),
        "human",
        None,
        None,
        Some(1000),
    )
    .unwrap();
    let bare_str = bare.to_string_lossy().into_owned();
    let res = sync_git(&rdir, &bare_str, "willow", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    assert_eq!(res.pushed_events, 1);
    assert!(rdir.join(".sync-git/.git").exists());

    // Delete the remote bare repo while .sync-git cache stays on disk.
    fs::remove_dir_all(&bare).unwrap();
    let err = sync_git(&rdir, &bare_str, "willow", DEFAULT_MAX_PUSH_RETRIES).unwrap_err();
    assert!(
        err.message().contains("git fetch failed"),
        "expected git fetch failed on deleted remote, got: {}",
        err.message()
    );

    // Pointing cached .sync-git at a missing remote also fails closed.
    let missing = tmp.path().join("does-not-exist.git");
    let err2 = sync_git(
        &rdir,
        &missing.to_string_lossy(),
        "willow",
        DEFAULT_MAX_PUSH_RETRIES,
    )
    .unwrap_err();
    assert!(
        err2.message().contains("git fetch failed"),
        "expected git fetch failed on missing remote, got: {}",
        err2.message()
    );
}

#[test]
fn test_sync_git_new_branch_on_nonempty_repo_creates_clean_orphan() {
    let tmp = TestTempDir::new("clean-orphan");
    let bare = tmp.path().join("nonempty.git");
    assert!(Command::new("git")
        .args(["init", "--bare", "-b", "main"])
        .arg(&bare)
        .status()
        .unwrap()
        .success());

    let seed = tmp.path().join("seed");
    assert!(Command::new("git")
        .arg("clone")
        .arg(&bare)
        .arg(&seed)
        .status()
        .unwrap()
        .success());
    fs::write(seed.join("README.md"), "# Main README\n").unwrap();
    fs::write(seed.join(".gitignore"), "*.tmp\n").unwrap();
    fs::create_dir_all(seed.join("src")).unwrap();
    fs::write(seed.join("src/main.rs"), "fn main() {}\n").unwrap();
    for args in [
        vec!["add", "-A"],
        vec![
            "-c",
            "user.name=Seed",
            "-c",
            "user.email=seed@example.com",
            "commit",
            "-m",
            "seed main",
        ],
        vec!["push", "origin", "HEAD:refs/heads/main"],
    ] {
        let out = Command::new("git")
            .arg("-C")
            .arg(&seed)
            .args(&args)
            .output()
            .unwrap();
        assert!(
            out.status.success(),
            "git {:?} failed: {}",
            args,
            String::from_utf8_lossy(&out.stderr)
        );
    }

    let rdir = init_room("orphan-room", Some(&tmp.path().join("rooms")), Some(1000)).unwrap();
    let ev = post_event(
        &rdir,
        "alice",
        "hello willow",
        Some("Hello willow"),
        "human",
        None,
        None,
        Some(2000),
    )
    .unwrap();
    let bare_str = bare.to_string_lossy().into_owned();
    let res = sync_git(&rdir, &bare_str, "willow", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    assert_eq!(res.pushed_events, 1);

    let tree_out = Command::new("git")
        .arg("-C")
        .arg(&bare)
        .args(["ls-tree", "-r", "--name-only", "refs/heads/willow"])
        .output()
        .unwrap();
    assert!(tree_out.status.success());
    let mut files: Vec<String> = String::from_utf8_lossy(&tree_out.stdout)
        .lines()
        .map(|s| s.to_string())
        .collect();
    files.sort();
    let mut expected = vec![
        format!("rooms/orphan-room/events/{}.json", ev.event_id),
        "rooms/orphan-room/room.json".to_string(),
    ];
    expected.sort();
    assert_eq!(files, expected, "willow branch leaked files from main");

    let log_out = Command::new("git")
        .arg("-C")
        .arg(&bare)
        .args(["log", "--format=%P", "refs/heads/willow"])
        .output()
        .unwrap();
    assert!(log_out.status.success());
    assert_eq!(
        String::from_utf8_lossy(&log_out.stdout).trim(),
        "",
        "expected true orphan root commit with no parents"
    );
}

#[test]
fn test_sync_git_retry_does_not_double_count_pushed_events() {
    let tmp = TestTempDir::new("retry-count");
    let bare = tmp.path().join("retry.git");
    assert!(Command::new("git")
        .args(["init", "--bare", "-b", "main"])
        .arg(&bare)
        .status()
        .unwrap()
        .success());
    let bare_str = bare.to_string_lossy().into_owned();

    let dir_a = init_room("retry-room", Some(&tmp.path().join("peer-a")), Some(1000)).unwrap();
    let ev0 = post_event(
        &dir_a,
        "alice",
        "seed",
        Some("Seed event"),
        "human",
        None,
        None,
        Some(1000),
    )
    .unwrap();
    sync_git(&dir_a, &bare_str, "willow", DEFAULT_MAX_PUSH_RETRIES).unwrap();

    let ev1 = post_event(
        &dir_a,
        "alice",
        "after retry",
        Some("After retry"),
        "human",
        None,
        None,
        Some(2000),
    )
    .unwrap();
    post_summary(
        &dir_a,
        "summarizer",
        "test-model",
        "Two events summary",
        &[ev0.event_id.clone(), ev1.event_id.clone()],
        1,
        Some(2001),
    )
    .unwrap();

    let sentinel = tmp.path().join("first-push-rejected");
    let hook_path = bare.join("hooks/pre-receive");
    let hook_body = format!(
        "#!/bin/sh\nif [ ! -f '{}' ]; then\n  touch '{}'\n  echo 'simulated reject' >&2\n  exit 1\nfi\nexit 0\n",
        sentinel.display(),
        sentinel.display()
    );
    fs::write(&hook_path, hook_body).unwrap();
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(&hook_path, fs::Permissions::from_mode(0o755)).unwrap();
    }

    let res = sync_git(&dir_a, &bare_str, "willow", DEFAULT_MAX_PUSH_RETRIES).unwrap();
    assert!(sentinel.exists(), "pre-receive hook did not trigger retry");
    assert_eq!(res.pushed_events, 1, "pushed_events must not double-count on retry");
    assert_eq!(
        res.pushed_summaries, 1,
        "pushed_summaries must not double-count on retry"
    );
}

#[test]
fn test_save_room_remote_embedded_credentials_sets_0600() {
    let tmp = TestTempDir::new("cred-mode");
    let rdir = init_room("cred-room", Some(tmp.path()), Some(1000)).unwrap();
    save_room_remote(
        &rdir,
        "git",
        "https://alice:ghp_secret_token@github.com/org/private-willow.git",
        Some("willow"),
        None,
    )
    .unwrap();
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let mode = fs::metadata(rdir.join("room.json")).unwrap().permissions().mode() & 0o777;
        assert_eq!(
            mode, 0o600,
            "room.json with embedded URL credentials must be mode 0600"
        );
    }
}
