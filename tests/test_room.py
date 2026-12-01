"""Tests for Willow BFT hash-graph CRDT rooms (src/opendaisugi/room.py + CLI)."""

from __future__ import annotations

import json
import os
import random
import shutil
import socket
import stat
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

import pytest
from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.room import (
    DEFAULT_MAX_VIEW_BYTES,
    MAX_HTTP_BODY_BYTES,
    PANDO_MISSING_NOTICE,
    RoomError,
    RoomEvent,
    SummaryNode,
    WillowRoom,
    build_invite_uri,
    build_rsync_pull_cmd,
    build_rsync_push_cmd,
    build_ssh_mkdir_cmd,
    canonical_json,
    compute_event_id,
    derive_human_summary,
    detect_pando_status,
    extract_summary_and_text,
    init_room,
    load_room,
    make_room_server,
    parse_invite_uri,
    parse_ssh_target,
    post_event,
    post_summary,
    read_room_remote,
    room_dir,
    save_room_remote,
    sync_dir,
    sync_git,
    sync_http,
    validate_room_name,
)

runner = CliRunner()
REPO_ROOT = Path(__file__).resolve().parents[1]


def _free_loopback_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _wait_for_health(base_url: str, timeout_s: float = 10.0) -> None:
    deadline = time.monotonic() + timeout_s
    last_err: Exception | None = None
    while time.monotonic() < deadline:
        try:
            with urllib.request.urlopen(f"{base_url}/health", timeout=1.0) as resp:
                if resp.status == 200:
                    return
        except Exception as exc:
            last_err = exc
            time.sleep(0.05)
    raise AssertionError(f"room server did not become healthy at {base_url}: {last_err}")


def _post_raw_http(
    url: str,
    raw_bytes: bytes,
    *,
    token: str | None = None,
) -> tuple[int, dict]:
    headers = {"Content-Type": "application/json; charset=utf-8"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    req = urllib.request.Request(url, data=raw_bytes, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=5.0) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as exc:
        body = exc.read(8192).decode("utf-8", errors="replace")
        return exc.code, json.loads(body)


def test_canonical_json_and_deterministic_event_id_utf8() -> None:
    """Canonical hashing uses sorted keys, compact separators, and ensure_ascii=False."""
    ev = RoomEvent(
        room_id="team-alpha",
        author="alice",
        kind="human",
        payload={"text": "café deploy ✓", "summary": "Confirm café deploy", "model": "local"},
        parents=(),
        hlc_ms=1700000000000,
    )
    expected = compute_event_id(
        "team-alpha",
        "alice",
        "human",
        {"model": "local", "summary": "Confirm café deploy", "text": "café deploy ✓"},
        [],
        1700000000000,
    )
    assert ev.event_id == expected
    assert len(ev.event_id) == 24
    raw = canonical_json(ev.to_dict())
    assert "café deploy ✓" in raw
    assert "\\u00e9" not in raw
    assert MAX_HTTP_BODY_BYTES == 16 * 1024 * 1024


def test_required_summary_tail_extraction_and_fail_closed(tmp_path: Path) -> None:
    """Every non-lease append requires a 1..240 char single-line summary (flag or inline tail)."""
    # 1. Explicit summary argument.
    t1, s1 = extract_summary_and_text("Full details here.", "Explicit one-liner")
    assert t1 == "Full details here."
    assert s1 == "Explicit one-liner"

    # 2. Inline <summary>...</summary> tail.
    t2, s2 = extract_summary_and_text(
        "Long explanation line 1\nLine 2\n<summary>Short summary tail</summary>\n"
    )
    assert t2 == "Long explanation line 1\nLine 2"
    assert s2 == "Short summary tail"

    # 3. Trailing Summary: line.
    t3, s3 = extract_summary_and_text("Build log attached.\nSummary: Build passed with 0 warnings")
    assert t3 == "Build log attached."
    assert s3 == "Build passed with 0 warnings"

    # 4. Missing, empty, and >240-char summaries fail closed.
    with pytest.raises(RoomError) as exc_missing:
        extract_summary_and_text("No summary here")
    assert exc_missing.value.code == "missing_summary"
    assert "--summary" in (exc_missing.value.hint or "")

    with pytest.raises(RoomError) as exc_empty:
        extract_summary_and_text("Body <summary>   </summary>")
    assert exc_empty.value.code == "missing_summary"

    with pytest.raises(RoomError) as exc_long:
        extract_summary_and_text("Body", "x" * 241)
    assert exc_long.value.code == "summary_too_long"

    # 5. Direct RoomEvent rejects missing/empty/multiline/untrimmed/>240 summaries for human/bot/system.
    for kind in ("human", "bot_reply", "system"):
        with pytest.raises(RoomError):
            RoomEvent("r1", "alice", kind, {"text": "hi"}, (), 100)
        with pytest.raises(RoomError):
            RoomEvent("r1", "alice", kind, {"text": "hi", "summary": ""}, (), 100)
        with pytest.raises(RoomError):
            RoomEvent("r1", "alice", kind, {"text": "hi", "summary": "a\nb"}, (), 100)
        with pytest.raises(RoomError):
            RoomEvent("r1", "alice", kind, {"text": "hi", "summary": " padded "}, (), 100)
        with pytest.raises(RoomError):
            RoomEvent("r1", "alice", kind, {"text": "hi", "summary": "z" * 241}, (), 100)

    # Lease allows optional summary directly, and post_event auto-fills one.
    lease_raw = RoomEvent(
        "r1", "bot-a", "lease", {"text": "claim", "prompt_id": "a" * 24}, ("a" * 24,), 100
    )
    assert lease_raw.kind == "lease"

    # 6. CLI `daisugi willow post`: human auto-summarizes when omitted; bot_reply/system fail closed.
    rdir = init_room("sum-cli", root=tmp_path)
    res_human_auto = runner.invoke(
        app,
        [
            "willow",
            "post",
            "sum-cli",
            "--author",
            "alice",
            "--root",
            str(tmp_path),
            "--json",
            "Ship Willow Wave 3 today?\n\nExtra context on line three.",
        ],
    )
    assert res_human_auto.exit_code == 0, res_human_auto.output
    ev_human = json.loads(res_human_auto.stdout)
    assert ev_human["kind"] == "human"
    assert ev_human["payload"]["summary"] == "Ship Willow Wave 3 today?"
    assert set(ev_human["payload"].keys()) == {"text", "summary"}

    for strict_kind in ("bot_reply", "system"):
        res_fail = runner.invoke(
            app,
            [
                "willow",
                "post",
                "sum-cli",
                "--author",
                "bot-1",
                "--kind",
                strict_kind,
                "--root",
                str(tmp_path),
                "--json",
                "No tail",
            ],
        )
        assert res_fail.exit_code != 0
        err_doc = json.loads(res_fail.stderr)
        assert err_doc["code"] == "missing_summary"
        assert "<summary>" in err_doc["hint"]

    # Explicit invalid --summary on human STILL fails closed (never silently mangled).
    for bad_sum, expected_code in (
        ("", "missing_summary"),
        ("   ", "missing_summary"),
        ("line1\nline2", "invalid_summary"),
        ("x" * 241, "summary_too_long"),
    ):
        res_bad = runner.invoke(
            app,
            [
                "willow",
                "post",
                "sum-cli",
                "--author",
                "alice",
                "--summary",
                bad_sum,
                "--root",
                str(tmp_path),
                "--json",
                "Valid body text",
            ],
        )
        assert res_bad.exit_code != 0
        bad_doc = json.loads(res_bad.stderr)
        assert bad_doc["code"] == expected_code

    res_tag = runner.invoke(
        app,
        [
            "willow",
            "post",
            "sum-cli",
            "--author",
            "bot-1",
            "--kind",
            "bot_reply",
            "--root",
            str(tmp_path),
            "--json",
            "Detailed analysis body.\n<summary>Concise bot takeaway</summary>",
        ],
    )
    assert res_tag.exit_code == 0, res_tag.output
    ev_tag = json.loads(res_tag.stdout)
    assert ev_tag["payload"]["text"] == "Detailed analysis body."
    assert ev_tag["payload"]["summary"] == "Concise bot takeaway"

    res_line = runner.invoke(
        app,
        [
            "willow",
            "post",
            "sum-cli",
            "--author",
            "alice",
            "--root",
            str(tmp_path),
            "--json",
            "Second body line.\nSummary: Trailing line summary",
        ],
    )
    assert res_line.exit_code == 0, res_line.output
    ev_line = json.loads(res_line.stdout)
    assert ev_line["payload"]["summary"] == "Trailing line summary"

    # Lease via post_event auto-generates summary.
    lease_ev = post_event(
        rdir,
        author="bot-1",
        kind="lease",
        reply_to=ev_tag["event_id"],
        text="claiming prompt",
        hlc_ms=5000,
    )
    assert "Lease claim" in lease_ev.payload["summary"]


def test_human_auto_summary_edge_cases_and_wire_invariants(tmp_path: Path) -> None:
    """derive_human_summary handles markdown, code blocks, >240 chars, Unicode, and empty text."""
    # Multiline with leading blanks and irregular spaces.
    assert (
        derive_human_summary("\n\n   Review   the\tdeployment   plan.\nSecond line details.")
        == "Review the deployment plan."
    )

    # Markdown bullets, headings, blockquotes, and divider rules.
    assert (
        derive_human_summary("- Fix login timeout\n- Add regression tests") == "Fix login timeout"
    )
    assert derive_human_summary("## Sprint 14 Goals\nMore details") == "Sprint 14 Goals"
    assert derive_human_summary("> Quoted user question\nBody") == "Quoted user question"
    assert derive_human_summary("---\nActual prompt line") == "Actual prompt line"

    # Code blocks: skips fence markers; falls back if only fences/whitespace.
    assert (
        derive_human_summary("```python\ndef solve(x):\n    return x + 1\n```") == "def solve(x):"
    )
    assert derive_human_summary("```\n```") == "Human prompt"
    assert derive_human_summary("") == "Human prompt"
    assert derive_human_summary("   \n\t  ") == "Human prompt"

    # Long prose (> 240 chars) truncates cleanly at a word boundary with '...'.
    long_prose = " ".join(f"word{i:03d}" for i in range(60))
    derived_prose = derive_human_summary(long_prose)
    assert len(derived_prose) <= 240
    assert derived_prose.endswith("...")
    assert not derived_prose[:-3].endswith(" ")
    # Last word before '...' must be a complete token from long_prose.
    last_token = derived_prose[:-3].split()[-1]
    assert last_token in long_prose.split()

    # Unbroken > 240-char token truncates cleanly to 240 chars with '...'.
    derived_blob = derive_human_summary("a" * 300)
    assert len(derived_blob) == 240
    assert derived_blob == ("a" * 237) + "..."

    # Unicode text (within limit and > 240 chars).
    assert derive_human_summary("café 日本語 deploy ✓\nmore") == "café 日本語 deploy ✓"
    long_unicode = "café 日本語 🚀 " * 30
    derived_unicode = derive_human_summary(long_unicode)
    assert 1 <= len(derived_unicode) <= 240
    assert derived_unicode.endswith("...")

    # post_event with kind='human' auto-derives summary with no extra payload keys.
    rdir = init_room("auto-sum-room", root=tmp_path)
    ev = post_event(
        rdir,
        author="alice",
        kind="human",
        text="- Check memory usage\nAttached metrics below.",
        hlc_ms=1000,
    )
    assert ev.payload == {
        "text": "- Check memory usage\nAttached metrics below.",
        "summary": "Check memory usage",
    }

    # Wire/ingest validation STILL rejects raw human events missing payload.summary.
    raw_missing_payload = {"text": "Forged human event without summary"}
    raw_missing = {
        "room_id": "auto-sum-room",
        "author": "alice",
        "kind": "human",
        "payload": raw_missing_payload,
        "parents": [],
        "hlc_ms": 1001,
        "event_id": compute_event_id(
            "auto-sum-room", "alice", "human", raw_missing_payload, [], 1001
        ),
    }
    room = load_room(rdir)
    accepted, reason = room.ingest_raw_event(raw_missing)
    assert accepted is False
    assert "summary" in reason.lower()


def test_out_of_order_and_duplicate_delivery_idempotency() -> None:
    """Any delivery permutation with duplicates converges to the exact same digest."""
    e1 = RoomEvent(
        "sprint-1", "alice", "human", {"text": "Kickoff", "summary": "Sprint kickoff"}, (), 100
    )
    e2 = RoomEvent(
        "sprint-1",
        "bot-a",
        "bot_reply",
        {
            "text": "Plan ready",
            "summary": "Initial plan posted",
            "reply_to": e1.event_id,
            "model": "claude",
        },
        (e1.event_id,),
        110,
    )
    e3 = RoomEvent(
        "sprint-1",
        "bob",
        "human",
        {"text": "Add tests", "summary": "Requested regression tests"},
        (e1.event_id,),
        115,
    )
    e4 = RoomEvent(
        "sprint-1",
        "bot-b",
        "bot_reply",
        {
            "text": "Tests green",
            "summary": "Regression tests passing",
            "reply_to": e3.event_id,
            "model": "gemini",
        },
        (e2.event_id, e3.event_id),
        130,
    )
    s1 = SummaryNode(
        room_id="sprint-1",
        span_hashes=(e1.event_id, e2.event_id),
        level=0,
        model_id="gemma",
        summary_text="Alice kicked off; bot-a wrote plan.",
        hlc_ms=120,
        author="bot-a",
    )
    s2 = SummaryNode(
        room_id="sprint-1",
        span_hashes=(e1.event_id, e2.event_id),
        level=0,
        model_id="claude",
        summary_text="Sprint kickoff and initial plan completed.",
        hlc_ms=125,
        author="bot-b",
    )

    events = [e1, e2, e3, e4]
    summaries = [s1, s2]

    baseline = WillowRoom("sprint-1")
    for ev in events:
        assert baseline.ingest_event(ev) is True
    for sn in summaries:
        assert baseline.ingest_summary(sn) is True
    expected_digest = baseline.digest()
    expected_heads = baseline.heads()
    assert expected_heads == [e4.event_id]

    rng = random.Random(20261201)
    for _ in range(25):
        replica = WillowRoom("sprint-1")
        bag_ev = list(events) + rng.sample(events, k=3)
        rng.shuffle(bag_ev)
        for ev in bag_ev:
            replica.ingest_event(ev)
        bag_sum = list(summaries) * 2
        rng.shuffle(bag_sum)
        for sn in bag_sum:
            replica.ingest_summary(sn)
        assert replica.digest() == expected_digest
        assert replica.heads() == expected_heads
        assert [ev.event_id for ev in replica.ordered_events()] == [
            ev.event_id for ev in baseline.ordered_events()
        ]
        assert replica.quarantine == {}
        assert replica.rejected == {}


def test_byzantine_tamper_and_before_u_rejection(tmp_path: Path) -> None:
    """Tampered files, missing summaries, cross-room replays, and forged reply_to are rejected."""
    rdir = init_room("sec-room", root=tmp_path)
    ev1 = post_event(rdir, author="alice", text="Hello team", summary="Greeting", hlc_ms=1000)

    # 1. Tamper a copied event payload without updating its hash.
    tampered_path = rdir / "events" / f"{'a' * 24}.json"
    tampered_obj = dict(ev1.to_dict())
    tampered_obj["event_id"] = "a" * 24
    tampered_obj["payload"] = {"text": "FORGED MESSAGE", "summary": "Forged"}
    tampered_path.write_text(canonical_json(tampered_obj) + "\n", encoding="utf-8")

    # 2. Validly hashed event whose reply_to is NOT in causal before(u).
    forged_reply = RoomEvent(
        room_id="sec-room",
        author="mallory",
        kind="bot_reply",
        payload={"text": "Fake answer", "summary": "Fake", "reply_to": "f" * 24},
        parents=(ev1.event_id,),
        hlc_ms=1010,
    )
    (rdir / "events" / f"{forged_reply.event_id}.json").write_text(
        canonical_json(forged_reply.to_dict()) + "\n", encoding="utf-8"
    )

    # 3. Event with dangling nonexistent parent stays quarantined, never delivered.
    dangling = RoomEvent(
        room_id="sec-room",
        author="mallory",
        kind="human",
        payload={"text": "Ghost", "summary": "Ghost message"},
        parents=("0" * 24,),
        hlc_ms=1020,
    )
    (rdir / "events" / f"{dangling.event_id}.json").write_text(
        canonical_json(dangling.to_dict()) + "\n", encoding="utf-8"
    )

    loaded = load_room(rdir)
    assert list(loaded.delivered.keys()) == [ev1.event_id]
    assert "a" * 24 in loaded.rejected
    assert forged_reply.event_id in loaded.rejected
    assert "before(u)" in loaded.rejected[forged_reply.event_id]
    assert dangling.event_id in loaded.quarantine
    assert dangling.event_id not in loaded.delivered

    # 4. Syncing from poisoned room to clean peer rejects tampered/forged files and never copies them.
    peer_dir = init_room("sec-room", root=tmp_path / "peer")
    res = sync_dir(peer_dir, rdir)
    assert res.pulled_events == 1
    assert res.rejected_events == 2
    assert res.quarantined_events == 1
    peer_room = load_room(peer_dir)
    assert list(peer_room.delivered.keys()) == [ev1.event_id]
    assert not (peer_dir / "events" / f"{'a' * 24}.json").exists()
    assert not (peer_dir / "events" / f"{forged_reply.event_id}.json").exists()


def test_deterministic_responder_election() -> None:
    """elect_responder picks one deterministic bot regardless of candidate order."""
    room = WillowRoom("election-room")
    prompt = RoomEvent(
        "election-room",
        "alice",
        "human",
        {"text": "Run tests?", "summary": "Ask to run tests"},
        (),
        100,
    )
    room.ingest_event(prompt)

    bots = ["bot-alpha", "bot-beta", "bot-gamma", "bot-delta"]
    winner1 = room.elect_responder(prompt.event_id, bots)
    winner2 = room.elect_responder(prompt.event_id, list(reversed(bots)))
    assert winner1 is not None
    assert winner1 == winner2
    assert winner1 in bots
    assert room.elect_responder("9" * 24, bots) is None

    lease1 = RoomEvent(
        "election-room",
        "bot-alpha",
        "lease",
        {"text": "claim", "prompt_id": prompt.event_id, "epoch": 1},
        (prompt.event_id,),
        110,
    )
    lease2 = RoomEvent(
        "election-room",
        "bot-beta",
        "lease",
        {"text": "claim", "prompt_id": prompt.event_id, "epoch": 2},
        (prompt.event_id,),
        120,
    )
    assert room.ingest_event(lease1) is True
    assert room.ingest_event(lease2) is True
    assert room.elect_responder(prompt.event_id) == "bot-beta"


def test_bounded_32kib_view_cap_stress_and_blob_show(tmp_path: Path) -> None:
    """250 events and 2 MiB blobs stay <= 32 KiB with summaries intact; `show` returns verbatim text."""
    rdir = init_room("stress-room", root=tmp_path)
    last_id = ""
    for i in range(250):
        ev = post_event(
            rdir,
            author=f"user-{i % 5}",
            text=f"turn {i:03d}: " + ("x" * 400) + " café",
            summary=f"Turn {i:03d} summary",
            hlc_ms=1000 + i,
        )
        last_id = ev.event_id
    post_summary(
        rdir,
        author="bot-a",
        model_id="local-8b",
        summary_text="High-level summary of the first 100 turns.",
        span_hashes=[last_id],
        level=0,
        hlc_ms=5000,
    )

    room = load_room(rdir)
    view = room.render_view(max_bytes=DEFAULT_MAX_VIEW_BYTES)
    encoded_json = canonical_json(view).encode("utf-8")
    assert len(encoded_json) <= DEFAULT_MAX_VIEW_BYTES
    assert view["truncated"] is True
    assert view["event_count"] == 250
    assert view["events"][-1]["event_id"] == last_id
    # Older compacted events retain their required summary tail.
    compacted_items = [e for e in view["events"] if e["payload"].get("compacted")]
    assert compacted_items
    assert all(e["payload"]["summary"].startswith("Turn ") for e in compacted_items)

    md = room.render_markdown(max_bytes=DEFAULT_MAX_VIEW_BYTES)
    assert len(md.encode("utf-8")) <= DEFAULT_MAX_VIEW_BYTES
    assert last_id[:8] in md

    # 2 MiB log paste NEVER crowds out surrounding conversation in 32 KiB view.
    blob_dir = init_room("blob-room", root=tmp_path)
    e_before = post_event(
        blob_dir,
        author="alice",
        text="Before the huge build log.",
        summary="Pre-log note",
        hlc_ms=1000,
    )
    huge_text = "LOG LINE 00001\n" + ("Z" * (2 * 1024 * 1024)) + "\nEND OF LOG"
    e_blob = post_event(
        blob_dir,
        author="ci-bot",
        text=huge_text,
        summary="Full 2 MiB compiler build log attached",
        hlc_ms=1010,
    )
    e_after = post_event(
        blob_dir,
        author="bob",
        text="Thanks, checking the failure line now.",
        summary="Bob investigating build log",
        hlc_ms=1020,
    )

    blob_room = load_room(blob_dir)
    bview = blob_room.render_view(max_bytes=DEFAULT_MAX_VIEW_BYTES)
    assert len(canonical_json(bview).encode("utf-8")) <= DEFAULT_MAX_VIEW_BYTES
    assert bview["truncated"] is True
    assert [e["event_id"] for e in bview["events"]] == [
        e_before.event_id,
        e_blob.event_id,
        e_after.event_id,
    ]
    blob_entry = bview["events"][1]
    assert blob_entry["payload"]["summary"] == "Full 2 MiB compiler build log attached"
    expected_pointer = (
        f"[blob: {len(huge_text.encode('utf-8'))} bytes; "
        f"run 'daisugi willow show blob-room {e_blob.event_id}' for full text]"
    )
    assert blob_entry["payload"]["text"] == expected_pointer

    bmd = blob_room.render_markdown(max_bytes=DEFAULT_MAX_VIEW_BYTES)
    assert len(bmd.encode("utf-8")) <= DEFAULT_MAX_VIEW_BYTES
    assert "Before the huge build log." in bmd
    assert "Full 2 MiB compiler build log attached" in bmd
    assert expected_pointer in bmd
    assert "Thanks, checking the failure line now." in bmd

    # Lossless retrieval via `daisugi willow show` (full id, prefix, and --json).
    res_show = runner.invoke(
        app, ["willow", "show", "blob-room", e_blob.event_id, "--root", str(tmp_path)]
    )
    assert res_show.exit_code == 0, res_show.stderr
    assert res_show.stdout.rstrip("\n") == huge_text

    res_prefix = runner.invoke(
        app,
        ["willow", "show", "blob-room", e_blob.event_id[:8], "--root", str(tmp_path), "--json"],
    )
    assert res_prefix.exit_code == 0, res_prefix.stderr
    shown_json = json.loads(res_prefix.stdout)
    assert shown_json["event_id"] == e_blob.event_id
    assert shown_json["payload"]["text"] == huge_text


def test_pando_detection_notice_on_init_and_status(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """`init` and `status` report pando_detected and emit stderr notice only when absent."""
    data_dir = tmp_path / "data"
    monkeypatch.delenv("OPENDAISUGI_HOME", raising=False)
    monkeypatch.setenv("DAISUGI_DATA_DIR", str(data_dir))

    assert detect_pando_status(data_dir) == {"pando_detected": False, "pando_stores": 0}

    r_init = runner.invoke(app, ["willow", "init", "solo-room", "--json"])
    assert r_init.exit_code == 0, r_init.stderr
    # stdout must be pure JSON with zero notice pollution.
    init_doc = json.loads(r_init.stdout)
    assert init_doc["pando_detected"] is False
    assert init_doc["pando_stores"] == 0
    assert PANDO_MISSING_NOTICE in r_init.stderr

    r_status = runner.invoke(app, ["willow", "status", "solo-room", "--json"])
    assert r_status.exit_code == 0, r_status.stderr
    st_doc = json.loads(r_status.stdout)
    assert st_doc["pando_detected"] is False
    assert st_doc["pando_stores"] == 0
    assert PANDO_MISSING_NOTICE in r_status.stderr

    # Create a local Pando store and verify notice disappears and count flips to 1.
    (data_dir / "pando" / "work" / "main").mkdir(parents=True)
    assert detect_pando_status(data_dir) == {"pando_detected": True, "pando_stores": 1}

    r_status2 = runner.invoke(app, ["willow", "status", "solo-room", "--json"])
    assert r_status2.exit_code == 0, r_status2.stderr
    st_doc2 = json.loads(r_status2.stdout)
    assert st_doc2["pando_detected"] is True
    assert st_doc2["pando_stores"] == 1
    assert PANDO_MISSING_NOTICE not in r_status2.stderr


def test_two_peer_concurrent_git_bare_repo_sync_e2e(tmp_path: Path) -> None:
    """Two offline peers sync via bare Git repo with zero merge conflicts and identical digest."""
    bare = tmp_path / "team-rooms.git"
    subprocess.run(
        ["git", "init", "--bare", "-b", "main", str(bare)], check=True, capture_output=True
    )

    root_a = tmp_path / "peer-a"
    root_b = tmp_path / "peer-b"
    dir_a = init_room("launch", root=root_a)
    dir_b = init_room("launch", root=root_b)

    a1 = post_event(
        dir_a,
        author="alice",
        text="Ship Willow CLI today?",
        summary="Ask about shipping Willow CLI",
        hlc_ms=1000,
    )
    a2 = post_event(
        dir_a,
        author="bot-a",
        kind="bot_reply",
        reply_to=a1.event_id,
        model="claude",
        text="Ready once tests pass.",
        summary="Ready after tests pass",
        hlc_ms=1010,
    )
    b1 = post_event(
        dir_b,
        author="bob",
        text="Adding HTTP relay too.",
        summary="Adding HTTP relay",
        hlc_ms=1005,
    )
    b2 = post_event(
        dir_b,
        author="bot-b",
        kind="bot_reply",
        reply_to=b1.event_id,
        model="gemini",
        text="Loopback E2E test drafted.",
        summary="Drafted loopback E2E test",
        hlc_ms=1015,
    )

    res_a1 = sync_git(dir_a, str(bare), branch="main")
    assert res_a1.pushed_events == 2
    assert res_a1.pulled_events == 0

    res_b1 = sync_git(dir_b, str(bare), branch="main")
    assert res_b1.pulled_events == 2
    assert res_b1.pushed_events == 2

    res_a2 = sync_git(dir_a, str(bare), branch="main")
    assert res_a2.pulled_events == 2
    assert res_a2.pushed_events == 0

    room_a = load_room(dir_a)
    room_b = load_room(dir_b)
    assert room_a.digest() == room_b.digest()
    assert room_a.heads() == room_b.heads() == sorted([a2.event_id, b2.event_id])
    assert set(room_a.delivered.keys()) == {a1.event_id, a2.event_id, b1.event_id, b2.event_id}
    assert set(room_b.delivered.keys()) == set(room_a.delivered.keys())
    assert len(canonical_json(room_a.render_view()).encode("utf-8")) <= DEFAULT_MAX_VIEW_BYTES

    a3 = post_event(
        dir_a, author="alice", text="Merged both threads.", summary="Merged threads", hlc_ms=2000
    )
    b3 = post_event(
        dir_b,
        author="bob",
        text="Tagging release candidate.",
        summary="Tagging RC",
        hlc_ms=2005,
    )
    sync_git(dir_a, str(bare), branch="main")
    sync_git(dir_b, str(bare), branch="main")
    sync_git(dir_a, str(bare), branch="main")
    room_a2 = load_room(dir_a)
    room_b2 = load_room(dir_b)
    assert room_a2.digest() == room_b2.digest()
    assert room_a2.heads() == room_b2.heads() == sorted([a3.event_id, b3.event_id])


def test_http_relay_multiprocess_sync_manifest_and_llm_error_rejection_e2e(tmp_path: Path) -> None:
    """Live `daisugi willow serve` handles /manifest + /sync delta and rejects LLM errors atomically."""
    server_root = tmp_path / "server-rooms"
    peer_a_root = tmp_path / "peer-a-rooms"
    peer_b_root = tmp_path / "peer-b-rooms"

    server_dir = init_room("live-room", root=server_root)
    dir_a = init_room("live-room", root=peer_a_root)
    dir_b = init_room("live-room", root=peer_b_root)

    port = _free_loopback_port()
    token = "test-room-secret-token"
    base_url = f"http://127.0.0.1:{port}"

    env = dict(os.environ, PYTHONPATH=str(REPO_ROOT / "src"))
    proc = subprocess.Popen(
        [
            sys.executable,
            "-m",
            "opendaisugi.cli",
            "willow",
            "serve",
            "live-room",
            "--bind",
            f"127.0.0.1:{port}",
            "--auth-token",
            token,
            "--root",
            str(server_root),
        ],
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    try:
        _wait_for_health(base_url)

        # 1. Missing auth token is rejected with 401 on /manifest, /sync, /events.
        for path in ("/manifest", "/events", "/status"):
            with pytest.raises(urllib.error.HTTPError) as exc_info:
                urllib.request.urlopen(f"{base_url}{path}", timeout=5.0)
            assert exc_info.value.code == 401

        # 2. Peer A and Peer B post concurrently offline.
        a1 = post_event(
            dir_a,
            author="alice",
            text="Hello over HTTP",
            summary="Alice HTTP greeting",
            hlc_ms=1000,
        )
        a2 = post_event(
            dir_a,
            author="bot-a",
            kind="bot_reply",
            reply_to=a1.event_id,
            model="claude",
            text="Acknowledged from bot-a",
            summary="bot-a acknowledged Alice",
            hlc_ms=1010,
        )
        post_summary(
            dir_a,
            author="bot-a",
            model_id="claude",
            summary_text="Alice greeted room; bot-a replied.",
            span_hashes=[a1.event_id, a2.event_id],
            level=0,
            hlc_ms=1020,
        )
        b1 = post_event(
            dir_b,
            author="bob",
            text="Hello from Peer B",
            summary="Bob Peer B greeting",
            hlc_ms=1005,
        )

        # 3. Strict LLM-error rejection suite (all return 400 with structured error/code/hint, ZERO mutation).
        status_req = urllib.request.Request(
            f"{base_url}/status", headers={"Authorization": f"Bearer {token}"}
        )
        with urllib.request.urlopen(status_req, timeout=5.0) as resp:
            status_before = json.loads(resp.read().decode("utf-8"))

        # 3a. Malformed JSON.
        st_code, err_body = _post_raw_http(f"{base_url}/events", b"{not valid json", token=token)
        assert st_code == 400
        assert err_body["code"] == "invalid_json"

        # 3b. Missing summary.
        no_sum_payload = {"text": "Forgot summary"}
        no_sum_ev = {
            "room_id": "live-room",
            "author": "llm-oops",
            "kind": "bot_reply",
            "payload": no_sum_payload,
            "parents": [],
            "hlc_ms": 1025,
            "event_id": compute_event_id(
                "live-room", "llm-oops", "bot_reply", no_sum_payload, [], 1025
            ),
        }
        st_code, err_body = _post_raw_http(
            f"{base_url}/events", canonical_json(no_sum_ev).encode("utf-8"), token=token
        )
        assert st_code == 400
        assert err_body["code"] == "missing_summary"
        assert "--summary" in err_body["hint"]

        # 3c. >240-char summary.
        long_sum_payload = {"text": "Verbose", "summary": "s" * 241}
        long_sum_ev = {
            "room_id": "live-room",
            "author": "llm-oops",
            "kind": "human",
            "payload": long_sum_payload,
            "parents": [],
            "hlc_ms": 1026,
            "event_id": compute_event_id(
                "live-room", "llm-oops", "human", long_sum_payload, [], 1026
            ),
        }
        st_code, err_body = _post_raw_http(
            f"{base_url}/sync",
            canonical_json(
                {"have_events": [], "have_summaries": [], "events": [long_sum_ev], "summaries": []}
            ).encode("utf-8"),
            token=token,
        )
        assert st_code == 400
        assert err_body["code"] == "summary_too_long"

        # 3d. Unknown kind.
        bad_kind_ev = dict(a1.to_dict(), kind="unknown_kind")
        st_code, err_body = _post_raw_http(
            f"{base_url}/events", canonical_json(bad_kind_ev).encode("utf-8"), token=token
        )
        assert st_code == 400
        assert err_body["code"] == "invalid_kind"

        # 3e. Missing/empty author.
        bad_author_ev = dict(a1.to_dict(), author="   ")
        st_code, err_body = _post_raw_http(
            f"{base_url}/events", canonical_json(bad_author_ev).encode("utf-8"), token=token
        )
        assert st_code == 400
        assert err_body["code"] == "invalid_author"

        # 3f. Tampered event_id / payload hash mismatch.
        tampered = dict(a1.to_dict())
        tampered["payload"] = {"text": "TAMPERED OVER WIRE", "summary": "Tampered"}
        st_code, err_body = _post_raw_http(
            f"{base_url}/events", canonical_json(tampered).encode("utf-8"), token=token
        )
        assert st_code == 400
        assert err_body["code"] == "hash_mismatch"

        # 3g. Mismatched room_id.
        wrong_room_ev = RoomEvent(
            "other-room", "alice", "human", {"text": "wrong", "summary": "Wrong room"}, (), 1030
        )
        st_code, err_body = _post_raw_http(
            f"{base_url}/events",
            canonical_json(wrong_room_ev.to_dict()).encode("utf-8"),
            token=token,
        )
        assert st_code == 400
        assert err_body["code"] == "room_mismatch"

        # 3h. Unobserved reply_to (before(u) rejection).
        forged_before = RoomEvent(
            room_id="live-room",
            author="mallory",
            kind="bot_reply",
            payload={"text": "Unobserved reply", "summary": "Unobserved", "reply_to": "e" * 24},
            parents=(),
            hlc_ms=1050,
        )
        st_code, err_body = _post_raw_http(
            f"{base_url}/events",
            canonical_json(forged_before.to_dict()).encode("utf-8"),
            token=token,
        )
        assert st_code == 400
        assert err_body["code"] == "invalid_before_u"

        # Verify ZERO state mutation after all 8 rejected requests!
        with urllib.request.urlopen(status_req, timeout=5.0) as resp:
            status_after = json.loads(resp.read().decode("utf-8"))
        assert status_after == status_before

        # 4. Sync Peer A -> Server, Peer B -> Server (via CLI with --token alias), Peer A -> Server.
        res_a1 = sync_http(dir_a, base_url, token=token)
        assert res_a1.pushed_events == 2
        assert res_a1.pushed_summaries == 1

        res_b1 = runner.invoke(
            app,
            [
                "willow",
                "sync",
                "live-room",
                "--http",
                base_url,
                "--token",
                token,
                "--root",
                str(peer_b_root),
                "--json",
            ],
        )
        assert res_b1.exit_code == 0, res_b1.output
        b1_json = json.loads(res_b1.stdout)
        assert b1_json["pulled_events"] == 2
        assert b1_json["pulled_summaries"] == 1
        assert b1_json["pushed_events"] == 1

        res_a2 = sync_http(dir_a, base_url, token=token)
        assert res_a2.pulled_events == 1
        assert res_a2.pushed_events == 0

        # 5. Verify 100% bitwise-identical digest across Server (disk + RAM), Peer A, and Peer B.
        room_srv = load_room(server_dir)
        room_a = load_room(dir_a)
        room_b = load_room(dir_b)
        assert room_srv.digest() == room_a.digest() == room_b.digest()
        assert (
            room_srv.heads()
            == room_a.heads()
            == room_b.heads()
            == sorted([a2.event_id, b1.event_id])
        )
        assert forged_before.event_id not in room_srv.delivered

        # 6. Verify GET /manifest, GET /status, GET /events/<id>, and GET /view (md + json).
        req_manifest = urllib.request.Request(
            f"{base_url}/manifest", headers={"Authorization": f"Bearer {token}"}
        )
        with urllib.request.urlopen(req_manifest, timeout=5.0) as resp:
            man = json.loads(resp.read().decode("utf-8"))
            assert man["digest"] == room_srv.digest()
            assert len(man["event_ids"]) == 3
            assert len(man["summary_ids"]) == 1

        req_single = urllib.request.Request(
            f"{base_url}/events/{a1.event_id}", headers={"Authorization": f"Bearer {token}"}
        )
        with urllib.request.urlopen(req_single, timeout=5.0) as resp:
            single = json.loads(resp.read().decode("utf-8"))
            assert single["event_id"] == a1.event_id
            assert single["payload"]["text"] == "Hello over HTTP"

        req_md = urllib.request.Request(
            f"{base_url}/view?format=md&max_bytes=4096",
            headers={"Authorization": f"Bearer {token}"},
        )
        with urllib.request.urlopen(req_md, timeout=5.0) as resp:
            md_body = resp.read().decode("utf-8")
            assert "# Willow Room: live-room" in md_body
            assert len(md_body.encode("utf-8")) <= 4096

        # 7. Verify a >2 MiB blob syncs cleanly over HTTP (16 MiB body cap).
        big_ev = post_event(
            dir_a,
            author="ci-bot",
            text="B" * (2 * 1024 * 1024),
            summary="Uploaded 2 MiB artifact log over HTTP",
            hlc_ms=2000,
        )
        res_big_a = sync_http(dir_a, base_url, token=token)
        assert res_big_a.pushed_events == 1
        res_big_b = sync_http(dir_b, base_url, token=token)
        assert res_big_b.pulled_events == 1
        assert load_room(dir_b).get_event(big_ev.event_id).payload["text"] == big_ev.payload["text"]
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)


def test_persistent_http_delta_sync_benchmark_beats_git(tmp_path: Path) -> None:
    """Persistent HTTP /manifest + /sync delta across 20 events + 100 KB blob is < 50ms and beats Git."""
    # Setup bare Git sync benchmark.
    bare = tmp_path / "bench.git"
    subprocess.run(
        ["git", "init", "--bare", "-b", "main", str(bare)], check=True, capture_output=True
    )
    git_a = init_room("bench-git", root=tmp_path / "git-a")
    git_b = init_room("bench-git", root=tmp_path / "git-b")

    # Seed 19 normal events + 1 x 100 KiB blob on Peer A and warm up git cache.
    for i in range(19):
        post_event(
            git_a,
            author="alice",
            text=f"Git event {i}: discussion payload",
            summary=f"Git turn {i}",
            hlc_ms=1000 + i,
        )
    post_event(
        git_a,
        author="ci-bot",
        text="G" * (100 * 1024),
        summary="100 KiB build log",
        hlc_ms=1050,
    )
    sync_git(git_a, str(bare), branch="main")
    sync_git(git_b, str(bare), branch="main")

    # Measure incremental bare-Git round-trip (Peer B posts 1 new event, pushes, Peer A pulls).
    post_event(
        git_b, author="bob", text="New incremental note", summary="Incremental note", hlc_ms=2000
    )
    t0_git = time.perf_counter()
    sync_git(git_b, str(bare), branch="main")
    sync_git(git_a, str(bare), branch="main")
    git_ms = (time.perf_counter() - t0_git) * 1000.0

    # Setup persistent in-memory HTTP relay benchmark with identical 20 events (incl. 100 KiB blob).
    srv_dir = init_room("bench-http", root=tmp_path / "http-srv")
    http_a = init_room("bench-http", root=tmp_path / "http-a")
    http_b = init_room("bench-http", root=tmp_path / "http-b")

    for i in range(19):
        post_event(
            http_a,
            author="alice",
            text=f"HTTP event {i}: discussion payload",
            summary=f"HTTP turn {i}",
            hlc_ms=1000 + i,
        )
    post_event(
        http_a,
        author="ci-bot",
        text="H" * (100 * 1024),
        summary="100 KiB build log",
        hlc_ms=1050,
    )

    port = _free_loopback_port()
    base_url = f"http://127.0.0.1:{port}"
    server = make_room_server(srv_dir, bind=f"127.0.0.1:{port}")
    import threading

    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        # Initial bulk sync of all 20 events + 100 KiB blob.
        t0_bulk = time.perf_counter()
        res_a = sync_http(http_a, base_url)
        res_b = sync_http(http_b, base_url)
        bulk_ms = (time.perf_counter() - t0_bulk) * 1000.0
        assert res_a.pushed_events == 20
        assert res_b.pulled_events == 20

        # Incremental delta sync (Peer B posts 1 new event -> pushes -> Peer A pulls, never re-uploading 100 KiB blob).
        post_event(
            http_b,
            author="bob",
            text="New incremental note",
            summary="Incremental note",
            hlc_ms=2000,
        )
        t0_http = time.perf_counter()
        res_b2 = sync_http(http_b, base_url)
        res_a2 = sync_http(http_a, base_url)
        http_ms = (time.perf_counter() - t0_http) * 1000.0

        assert res_b2.pushed_events == 1
        assert res_a2.pulled_events == 1
        assert load_room(http_a).digest() == load_room(http_b).digest()
        assert http_ms < 50.0, (
            f"expected persistent HTTP delta sync < 50ms, got {http_ms:.2f}ms (bulk={bulk_ms:.2f}ms)"
        )
        assert http_ms < git_ms, f"expected HTTP ({http_ms:.2f}ms) to beat Git ({git_ms:.2f}ms)"
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)


def test_invite_join_and_flagless_sync_e2e_git_and_http(tmp_path: Path) -> None:
    """1-line Slack-to-join UX (`invite` -> `join` -> flagless `sync`) over Git and HTTP."""
    # 1. Bare Git invite -> join -> flagless sync.
    bare = tmp_path / "slack-team.git"
    subprocess.run(
        ["git", "init", "--bare", "-b", "main", str(bare)], check=True, capture_output=True
    )
    root_a = tmp_path / "git-peer-a"
    root_b = tmp_path / "git-peer-b"

    dir_a = init_room("slack-git", root=root_a)
    post_event(
        dir_a,
        author="alice",
        text="Kicked off sprint planning.",
        summary="Sprint planning kicked off",
        hlc_ms=1000,
    )
    r_sync_a = runner.invoke(
        app, ["willow", "sync", "slack-git", "--git", str(bare), "--root", str(root_a), "--json"]
    )
    assert r_sync_a.exit_code == 0, r_sync_a.output
    assert read_room_remote(dir_a) == {
        "transport": "git",
        "target": str(bare.resolve()),
        "branch": "main",
    }

    # Invite falls back to saved remote in room.json!
    r_inv_git = runner.invoke(
        app, ["willow", "invite", "slack-git", "--root", str(root_a), "--json"]
    )
    assert r_inv_git.exit_code == 0, r_inv_git.output
    inv_git = json.loads(r_inv_git.stdout)
    assert inv_git["uri"].startswith("willow://git/slack-git?")
    assert inv_git["command"] == f'daisugi willow join "{inv_git["uri"]}"'

    # Peer B joins with 1 command!
    r_join_b = runner.invoke(
        app, ["willow", "join", inv_git["uri"], "--root", str(root_b), "--json"]
    )
    assert r_join_b.exit_code == 0, r_join_b.output
    join_b = json.loads(r_join_b.stdout)
    assert join_b["room_id"] == "slack-git"
    assert join_b["sync"]["pulled_events"] == 1
    assert join_b["latest_summary"] == "Sprint planning kicked off"

    # Peer B posts and runs flagless `daisugi willow sync slack-git`!
    post_event(
        root_b / "slack-git",
        author="bob",
        text="Joined from Slack link!",
        summary="Bob joined via Slack URI",
        hlc_ms=1100,
    )
    r_flagless_b = runner.invoke(
        app, ["willow", "sync", "slack-git", "--root", str(root_b), "--json"]
    )
    assert r_flagless_b.exit_code == 0, r_flagless_b.output
    assert json.loads(r_flagless_b.stdout)["pushed_events"] == 1

    r_flagless_a = runner.invoke(
        app, ["willow", "sync", "slack-git", "--root", str(root_a), "--json"]
    )
    assert r_flagless_a.exit_code == 0, r_flagless_a.output
    assert json.loads(r_flagless_a.stdout)["pulled_events"] == 1
    assert load_room(dir_a).digest() == load_room(root_b / "slack-git").digest()

    # 2. Loopback HTTP invite -> join (with 0600 room.json check!) -> flagless sync.
    srv_root = tmp_path / "http-srv-join"
    http_root_a = tmp_path / "http-peer-a"
    http_root_b = tmp_path / "http-peer-b"
    srv_dir = init_room("slack-http", root=srv_root)
    post_event(
        srv_dir,
        author="alice",
        text="HTTP relay is up.",
        summary="HTTP relay ready",
        hlc_ms=1000,
    )
    port = _free_loopback_port()
    secret = "super-secret-relay-token"
    base_url = f"http://127.0.0.1:{port}"
    server = make_room_server(srv_dir, bind=f"127.0.0.1:{port}", token=secret)
    import threading

    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        r_inv_http = runner.invoke(
            app,
            [
                "willow",
                "invite",
                "slack-http",
                "--http",
                base_url,
                "--auth-token",
                secret,
                "--root",
                str(http_root_a),
                "--json",
            ],
        )
        assert r_inv_http.exit_code == 0, r_inv_http.output
        inv_http = json.loads(r_inv_http.stdout)
        assert inv_http["uri"].startswith("willow://http/slack-http?")

        r_join_http = runner.invoke(
            app, ["willow", "join", inv_http["uri"], "--root", str(http_root_b), "--json"]
        )
        assert r_join_http.exit_code == 0, r_join_http.output
        join_http = json.loads(r_join_http.stdout)
        assert join_http["sync"]["pulled_events"] == 1
        assert join_http["latest_summary"] == "HTTP relay ready"

        # room.json containing auth_token MUST have strict 0600 permissions!
        meta_path = http_root_b / "slack-http" / "room.json"
        mode = stat.S_IMODE(meta_path.stat().st_mode)
        assert mode == 0o600, f"expected 0600 for room.json with auth_token, got {oct(mode)}"

        # Flagless sync works seamlessly using saved http remote + auth_token.
        post_event(
            http_root_b / "slack-http",
            author="bob",
            text="Replying over saved HTTP remote",
            summary="Bob replied over HTTP",
            hlc_ms=1200,
        )
        r_sync_http = runner.invoke(
            app, ["willow", "sync", "slack-http", "--root", str(http_root_b), "--json"]
        )
        assert r_sync_http.exit_code == 0, r_sync_http.output
        assert json.loads(r_sync_http.stdout)["pushed_events"] == 1
        assert load_room(srv_dir).digest() == load_room(http_root_b / "slack-http").digest()
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)

    # 3. Malformed / dangerous willow:// URIs fail closed.
    good_ssh_uri = build_invite_uri("ok-room", "ssh", "alice@devbox:/srv/willow")
    assert parse_invite_uri(good_ssh_uri)["target"] == "alice@devbox:/srv/willow"
    for bad_uri in (
        "https://example.com/room",
        "willow://ftp/sprint-1?target=foo",
        "willow://git/../evil?target=https://example.com/a.git",
        "willow://git/sprint-1?target=ext::sh%20-c%20id",
        "willow://git/sprint-1?target=--upload-pack=evil",
        "willow://ssh/sprint-1?target=alice@host;id:/tmp",
        "willow://http/sprint-1?target=ftp://bad",
        "willow://git/sprint-1",
    ):
        with pytest.raises(RoomError):
            parse_invite_uri(bad_uri)


@pytest.mark.parametrize(
    "bad_name",
    [
        "../evil",
        "..\\evil",
        "a/b",
        ".hidden",
        "-leading-dash",
        "room..traversal",
        "",
        "x" * 65,
        "has space",
    ],
)
def test_path_traversal_room_name_rejected(tmp_path: Path, bad_name: str) -> None:
    """Room names fail closed against traversal, slashes, leading dots, or dashes."""
    with pytest.raises(RoomError):
        validate_room_name(bad_name)
    res = runner.invoke(app, ["willow", "init", bad_name, "--root", str(tmp_path)])
    assert res.exit_code != 0


def test_git_sync_rejects_dangerous_transports_and_ignores_git_env(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """sync_git refuses ext::/fd:: remotes and strips inherited GIT_* hooks."""
    rdir = init_room("safe-git", root=tmp_path)
    marker = tmp_path / "pwned"
    with pytest.raises(RoomError, match="ext::"):
        sync_git(rdir, f'ext::sh -c "touch {marker}"')
    with pytest.raises(RoomError, match="fd::"):
        sync_git(rdir, "fd::7")
    with pytest.raises(RoomError):
        sync_git(rdir, "--upload-pack=evil")
    assert not marker.exists()

    bare = tmp_path / "remote.git"
    subprocess.run(
        ["git", "init", "--bare", "-b", "main", str(bare)], check=True, capture_output=True
    )
    hooks = tmp_path / "hooks"
    hooks.mkdir()
    hook_marker = tmp_path / "hook-ran"
    (hooks / "post-checkout").write_text(f"#!/bin/sh\ntouch {hook_marker}\n", encoding="utf-8")
    (hooks / "post-checkout").chmod(0o755)
    monkeypatch.setenv("GIT_CONFIG_COUNT", "1")
    monkeypatch.setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
    monkeypatch.setenv("GIT_CONFIG_VALUE_0", str(hooks))

    post_event(rdir, author="alice", text="clean sync", summary="Clean git sync", hlc_ms=1000)
    res = sync_git(rdir, str(bare), branch="main")
    assert res.pushed_events == 1
    assert not hook_marker.exists()


def test_cli_round_trip_willow_and_room_alias_env_isolation(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Visible `daisugi willow` and hidden alias `daisugi room` work end-to-end with DAISUGI_DATA_DIR."""
    data_a = tmp_path / "data-a"
    monkeypatch.delenv("OPENDAISUGI_HOME", raising=False)
    monkeypatch.setenv("DAISUGI_DATA_DIR", str(data_a))

    r_init = runner.invoke(app, ["willow", "init", "design", "--json"])
    assert r_init.exit_code == 0, r_init.output
    init_info = json.loads(r_init.stdout)
    assert init_info["room_id"] == "design"
    assert Path(init_info["path"]) == room_dir("design")
    assert Path(init_info["path"]).parent == data_a / "rooms"

    r_post1 = runner.invoke(
        app,
        [
            "willow",
            "post",
            "design",
            "--author",
            "alice",
            "--summary",
            "Draft spec posted",
            "--json",
            "Draft spec ready",
        ],
    )
    assert r_post1.exit_code == 0, r_post1.output
    ev1 = json.loads(r_post1.stdout)

    # Hidden `room` alias shares the exact same subcommand tree.
    r_post2 = runner.invoke(
        app,
        [
            "room",
            "post",
            "design",
            "--author",
            "bot-1",
            "--kind",
            "bot_reply",
            "--reply-to",
            ev1["event_id"],
            "--model",
            "gpt-5",
            "--json",
            "Reviewed and approved\n<summary>Spec approved by bot-1</summary>",
        ],
    )
    assert r_post2.exit_code == 0, r_post2.output
    ev2 = json.loads(r_post2.stdout)
    assert ev2["payload"]["reply_to"] == ev1["event_id"]
    assert ev2["payload"]["model"] == "gpt-5"
    assert ev2["payload"]["summary"] == "Spec approved by bot-1"

    shared = tmp_path / "shared-design"
    r_sync_a = runner.invoke(app, ["willow", "sync", "design", "--dir", str(shared), "--json"])
    assert r_sync_a.exit_code == 0, r_sync_a.output
    assert json.loads(r_sync_a.stdout)["pushed_events"] == 2

    root_b = tmp_path / "peer-b"
    assert runner.invoke(app, ["willow", "init", "design", "--root", str(root_b)]).exit_code == 0
    r_sync_b = runner.invoke(
        app,
        ["willow", "sync", "design", "--dir", str(shared), "--root", str(root_b), "--json"],
    )
    assert r_sync_b.exit_code == 0, r_sync_b.output
    assert json.loads(r_sync_b.stdout)["pulled_events"] == 2

    r_status = runner.invoke(app, ["willow", "status", "design", "--root", str(root_b), "--json"])
    assert r_status.exit_code == 0, r_status.output
    st = json.loads(r_status.stdout)
    assert st["events"] == 2
    assert st["heads"] == [ev2["event_id"]]

    r_log = runner.invoke(
        app, ["willow", "log", "design", "--limit", "1", "--root", str(root_b), "--json"]
    )
    assert r_log.exit_code == 0, r_log.output
    log_items = json.loads(r_log.stdout)
    assert len(log_items) == 1
    assert log_items[0]["event_id"] == ev2["event_id"]

    r_view_md = runner.invoke(
        app, ["willow", "view", "design", "--format", "md", "--root", str(root_b)]
    )
    assert r_view_md.exit_code == 0, r_view_md.output
    assert "# Willow Room: design" in r_view_md.stdout
    assert "Reviewed and approved" in r_view_md.stdout

    r_view_json = runner.invoke(
        app, ["willow", "view", "design", "--format", "json", "--root", str(root_b)]
    )
    assert r_view_json.exit_code == 0, r_view_json.output
    vj = json.loads(r_view_json.stdout)
    assert vj["digest"] == st["digest"]
    assert len(r_view_json.stdout.encode("utf-8")) <= DEFAULT_MAX_VIEW_BYTES

    # Sync fails closed on unsaved room with 0 transports, or when 2 transports are given.
    assert runner.invoke(app, ["willow", "init", "unsaved", "--root", str(root_b)]).exit_code == 0
    assert runner.invoke(app, ["willow", "sync", "unsaved", "--root", str(root_b)]).exit_code == 2
    assert (
        runner.invoke(
            app,
            ["willow", "sync", "design", "--dir", str(shared), "--git", str(shared)],
        ).exit_code
        == 2
    )


def test_ssh_command_builder_safe_argv_and_no_shell_injection(tmp_path: Path) -> None:
    """SSH and rsync argv builders use '--' separation, quoting, and reject bad targets."""
    target = "alice@devbox.internal:/srv/willow"
    assert parse_ssh_target(target) == ("alice@devbox.internal", "/srv/willow")

    mkdir_argv = build_ssh_mkdir_cmd(target, "sprint-1")
    assert mkdir_argv[:5] == ["ssh", "-o", "BatchMode=yes", "--", "alice@devbox.internal"]
    assert (
        mkdir_argv[5]
        == "mkdir -p -- /srv/willow/rooms/sprint-1/events /srv/willow/rooms/sprint-1/summaries"
    )

    pull_argv = build_rsync_pull_cmd(target, "sprint-1", tmp_path / "stage")
    assert pull_argv[:4] == ["rsync", "-az", "-e", "ssh -o BatchMode=yes"]
    assert "--" in pull_argv
    sep = pull_argv.index("--")
    assert pull_argv[sep + 1] == "alice@devbox.internal:/srv/willow/rooms/sprint-1/"
    assert pull_argv[sep + 2] == f"{tmp_path / 'stage'}/"

    push_argv = build_rsync_push_cmd(tmp_path / "local", target, "sprint-1")
    assert "--include=room.json" in push_argv
    assert "--include=events/*.json" in push_argv
    assert "--include=summaries/*.json" in push_argv
    assert "--exclude=*" in push_argv
    sep_push = push_argv.index("--")
    assert push_argv[sep_push + 1] == f"{tmp_path / 'local'}/"
    assert push_argv[sep_push + 2] == "alice@devbox.internal:/srv/willow/rooms/sprint-1/"

    quoted_argv = build_ssh_mkdir_cmd("alice@devbox:/srv/team's dir;id", "sprint-1")
    assert quoted_argv[5].startswith("mkdir -p -- '")
    assert ";id" in quoted_argv[5]
    assert "'/srv/team'\"'\"'s dir;id/rooms/sprint-1/events'" in quoted_argv[5]

    for bad_target in (
        "-oProxyCommand=evil:/tmp",
        "alice@host;id:/tmp",
        "alice@host $(id):/tmp",
        "alice@host:/tmp/../etc",
        "alice@host:-bad",
        "no-colon-target",
        "alice@host:\n/tmp",
    ):
        with pytest.raises(RoomError):
            parse_ssh_target(bad_target)


def test_sync_git_dead_remote_with_cached_clone_fails_closed(tmp_path: Path) -> None:
    """Bug A: a cached .sync-git must fail closed when the remote becomes unreachable."""
    bare = tmp_path / "remote.git"
    subprocess.run(
        ["git", "init", "--bare", "-b", "main", str(bare)], check=True, capture_output=True
    )
    rdir = init_room("dead-remote", root=tmp_path / "rooms")
    post_event(rdir, author="alice", text="first post", summary="First post", hlc_ms=1000)
    res = sync_git(rdir, str(bare), branch="willow")
    assert res.pushed_events == 1
    assert (rdir / ".sync-git" / ".git").exists()

    # Delete the remote repo while .sync-git cache remains intact.
    shutil.rmtree(bare)
    with pytest.raises(RoomError, match="git fetch failed"):
        sync_git(rdir, str(bare), branch="willow")

    # Pointing cached .sync-git at a different nonexistent remote also fails closed.
    missing = tmp_path / "does-not-exist.git"
    with pytest.raises(RoomError, match="git fetch failed"):
        sync_git(rdir, str(missing), branch="willow")


def test_sync_git_new_branch_on_nonempty_repo_creates_clean_orphan(tmp_path: Path) -> None:
    """Bug B: syncing to a new branch on a non-empty repo must never leak main files."""
    bare = tmp_path / "nonempty.git"
    subprocess.run(
        ["git", "init", "--bare", "-b", "main", str(bare)], check=True, capture_output=True
    )
    seed = tmp_path / "seed"
    subprocess.run(["git", "clone", str(bare), str(seed)], check=True, capture_output=True)
    (seed / "README.md").write_text("# Private Repo Main Branch\n", encoding="utf-8")
    (seed / ".gitignore").write_text("*.tmp\n", encoding="utf-8")
    (seed / "src").mkdir()
    (seed / "src" / "app.py").write_text("print('hi')\n", encoding="utf-8")
    subprocess.run(["git", "-C", str(seed), "add", "-A"], check=True, capture_output=True)
    subprocess.run(
        [
            "git",
            "-C",
            str(seed),
            "-c",
            "user.name=Seed",
            "-c",
            "user.email=seed@example.com",
            "commit",
            "-m",
            "seed main",
        ],
        check=True,
        capture_output=True,
    )
    subprocess.run(
        ["git", "-C", str(seed), "push", "origin", "HEAD:refs/heads/main"],
        check=True,
        capture_output=True,
    )

    rdir = init_room("orphan-room", root=tmp_path / "rooms")
    ev = post_event(rdir, author="alice", text="hello willow", summary="Hello willow", hlc_ms=2000)
    res = sync_git(rdir, str(bare), branch="willow")
    assert res.pushed_events == 1

    # Verify `willow` branch has zero leaked files from `main` and is a true orphan commit.
    tree = subprocess.run(
        ["git", "-C", str(bare), "ls-tree", "-r", "--name-only", "refs/heads/willow"],
        check=True,
        capture_output=True,
        text=True,
    ).stdout.splitlines()
    assert "README.md" not in tree
    assert ".gitignore" not in tree
    assert "src/app.py" not in tree
    assert set(tree) == {
        "rooms/orphan-room/room.json",
        f"rooms/orphan-room/events/{ev.event_id}.json",
    }

    parents = subprocess.run(
        ["git", "-C", str(bare), "log", "--format=%P", "refs/heads/willow"],
        check=True,
        capture_output=True,
        text=True,
    ).stdout.strip()
    assert parents == "", f"expected orphan root commit with no parents, got {parents!r}"

    # Verify `main` still retains its original files untouched.
    main_tree = subprocess.run(
        ["git", "-C", str(bare), "ls-tree", "-r", "--name-only", "refs/heads/main"],
        check=True,
        capture_output=True,
        text=True,
    ).stdout.splitlines()
    assert "README.md" in main_tree
    assert "src/app.py" in main_tree


def test_sync_git_retry_does_not_double_count_pushed_events(tmp_path: Path) -> None:
    """Bug C: retrying a rejected git push must not double-count pushed_events/summaries."""
    bare = tmp_path / "retry.git"
    subprocess.run(
        ["git", "init", "--bare", "-b", "main", str(bare)], check=True, capture_output=True
    )
    dir_a = init_room("retry-room", root=tmp_path / "peer-a")
    dir_b = init_room("retry-room", root=tmp_path / "peer-b")

    # Seed initial branch via peer A so both peers share the branch.
    ev0 = post_event(dir_a, author="alice", text="seed", summary="Seed event", hlc_ms=1000)
    sync_git(dir_a, str(bare), branch="willow")
    sync_git(dir_b, str(bare), branch="willow")

    # Peer A posts 1 new event and 1 summary.
    ev1 = post_event(dir_a, author="alice", text="after retry", summary="After retry", hlc_ms=2000)
    post_summary(
        dir_a,
        span_hashes=[ev0.event_id, ev1.event_id],
        level=1,
        model_id="test-model",
        summary_text="Two events summary",
        author="summarizer",
        hlc_ms=2001,
    )

    # Install a one-shot pre-receive hook that rejects the first push attempt,
    # forcing sync_git through its retry path deterministically.
    sentinel = tmp_path / "first-push-rejected"
    hook = bare / "hooks" / "pre-receive"
    hook.write_text(
        f"#!/bin/sh\nif [ ! -f '{sentinel}' ]; then\n  touch '{sentinel}'\n  echo 'simulated non-fast-forward reject' >&2\n  exit 1\nfi\nexit 0\n",
        encoding="utf-8",
    )
    hook.chmod(0o755)

    res = sync_git(dir_a, str(bare), branch="willow", max_push_retries=4)
    assert sentinel.exists(), "pre-receive hook did not trigger retry"
    assert res.pushed_events == 1, f"expected pushed_events=1 after retry, got {res.pushed_events}"
    assert res.pushed_summaries == 1, (
        f"expected pushed_summaries=1 after retry, got {res.pushed_summaries}"
    )


def test_save_room_remote_embedded_credentials_sets_0600(tmp_path: Path) -> None:
    """Bonus hygiene: URL userinfo credentials in target enforce 0600 on room.json."""
    rdir = init_room("cred-room", root=tmp_path)
    save_room_remote(
        rdir,
        "git",
        "https://alice:ghp_secret_token@github.com/org/private-willow.git",
        branch="willow",
    )
    mode = stat.S_IMODE((rdir / "room.json").stat().st_mode)
    assert mode == 0o600, (
        f"expected 0600 for room.json with embedded URL credentials, got {oct(mode)}"
    )
