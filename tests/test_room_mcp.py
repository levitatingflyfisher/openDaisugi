"""Tests for the opt-in stdlib Willow MCP server (src/opendaisugi/room_mcp.py + CLI)."""

from __future__ import annotations

import io
import json
import os
import socket
import subprocess
import sys
import threading
from pathlib import Path
from typing import Any

from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.room import (
    DEFAULT_MAX_VIEW_BYTES,
    init_room,
    load_room,
    make_room_server,
    post_event,
    read_room_remote,
)
from opendaisugi.room_mcp import (
    JSONRPC_INVALID_PARAMS,
    JSONRPC_INVALID_REQUEST,
    JSONRPC_METHOD_NOT_FOUND,
    JSONRPC_PARSE_ERROR,
    WillowMcpServer,
)

runner = CliRunner()
REPO_ROOT = Path(__file__).resolve().parents[1]


def _free_loopback_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _call_tool(
    server: WillowMcpServer,
    name: str,
    arguments: dict[str, Any],
    req_id: int = 1,
) -> dict[str, Any]:
    resp = server.handle_message(
        {
            "jsonrpc": "2.0",
            "id": req_id,
            "method": "tools/call",
            "params": {"name": name, "arguments": arguments},
        }
    )
    assert resp is not None
    assert "result" in resp, resp
    return resp["result"]


def test_mcp_protocol_handshake_tools_list_and_jsonrpc_errors(tmp_path: Path) -> None:
    """Server handles initialize, notifications, ping, tools/list, and JSON-RPC error codes."""
    server = WillowMcpServer(root=tmp_path)

    init_resp = server.handle_message(
        {
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {
                "protocolVersion": "2025-03-26",
                "capabilities": {},
                "clientInfo": {"name": "test-client", "version": "0.1"},
            },
        }
    )
    assert init_resp is not None
    assert init_resp["id"] == 1
    assert init_resp["result"]["protocolVersion"] == "2025-03-26"
    assert init_resp["result"]["serverInfo"]["name"] == "daisugi-willow"
    assert "tools" in init_resp["result"]["capabilities"]

    # Notifications MUST NOT produce a response.
    assert server.handle_message({"jsonrpc": "2.0", "method": "notifications/initialized"}) is None
    assert server.handle_message({"jsonrpc": "2.0", "method": "notifications/unknown"}) is None

    # Ping returns empty object.
    ping_resp = server.handle_message({"jsonrpc": "2.0", "id": 2, "method": "ping"})
    assert ping_resp == {"jsonrpc": "2.0", "id": 2, "result": {}}

    # tools/list exposes ONLY the 4 focused tools.
    list_resp = server.handle_message({"jsonrpc": "2.0", "id": 3, "method": "tools/list"})
    assert list_resp is not None
    tools = list_resp["result"]["tools"]
    assert [t["name"] for t in tools] == [
        "willow_view",
        "willow_post",
        "willow_show",
        "willow_sync",
    ]
    for tool in tools:
        assert "room" in tool["inputSchema"]["required"]

    # Scoped --room makes 'room' optional in tool schemas.
    scoped = WillowMcpServer(default_room="sprint-1", root=tmp_path)
    for tool in scoped.tool_definitions():
        assert "room" not in tool["inputSchema"]["required"]

    # Protocol error codes.
    bad_method = server.handle_message({"jsonrpc": "2.0", "id": 4, "method": "resources/list"})
    assert bad_method is not None
    assert bad_method["error"]["code"] == JSONRPC_METHOD_NOT_FOUND

    bad_tool = server.handle_message(
        {
            "jsonrpc": "2.0",
            "id": 5,
            "method": "tools/call",
            "params": {"name": "nonexistent_tool", "arguments": {}},
        }
    )
    assert bad_tool is not None
    assert bad_tool["error"]["code"] == JSONRPC_INVALID_PARAMS

    bad_req = server.handle_message({"jsonrpc": "1.0", "id": 6, "method": "ping"})
    assert bad_req is not None
    assert bad_req["error"]["code"] == JSONRPC_INVALID_REQUEST

    # Parse error via stdio stream.
    stdin = io.StringIO("{not valid json\n")
    stdout = io.StringIO()
    server.serve(stdin=stdin, stdout=stdout)
    lines = stdout.getvalue().splitlines()
    assert len(lines) == 1
    parse_err = json.loads(lines[0])
    assert parse_err["error"]["code"] == JSONRPC_PARSE_ERROR
    assert parse_err["id"] is None


def test_mcp_post_fail_closed_for_bot_and_auto_summary_for_human(tmp_path: Path) -> None:
    """willow_post defaults to bot_reply (fail-closed on summary) and auto-summarizes human."""
    rdir = init_room("alpha", root=tmp_path)
    server = WillowMcpServer(root=tmp_path)

    # 1. Default kind='bot_reply' without summary fails closed with isError=True and hint.
    err_res = _call_tool(
        server,
        "willow_post",
        {"room": "alpha", "author": "bot-claude", "text": "Finished review."},
    )
    assert err_res["isError"] is True
    err_doc = json.loads(err_res["content"][0]["text"])
    assert err_doc["ok"] is False
    assert err_doc["code"] == "missing_summary"
    assert "hint" in err_doc

    # 2. kind='human' without summary auto-derives a clean single-line summary.
    human_res = _call_tool(
        server,
        "willow_post",
        {
            "room": "alpha",
            "author": "alice",
            "kind": "human",
            "text": "- Review release checklist\nAlso check latency metrics.",
        },
    )
    assert human_res["isError"] is False
    human_doc = json.loads(human_res["content"][0]["text"])
    assert human_doc["ok"] is True
    assert human_doc["kind"] == "human"
    assert human_doc["summary"] == "Review release checklist"
    assert len(human_doc["event_id"]) == 24
    assert len(human_doc["digest"]) == 64
    assert human_doc["heads"] == [human_doc["event_id"]]

    # Verify stored canonical payload has zero undocumented keys.
    stored_human = load_room(rdir).get_event(human_doc["event_id"])
    assert set(stored_human.payload.keys()) == {"text", "summary"}

    # 3. Explicit invalid summary on kind='human' STILL fails closed.
    for bad_sum, code in (
        ("", "missing_summary"),
        ("a\nb", "invalid_summary"),
        ("z" * 241, "summary_too_long"),
    ):
        bad_res = _call_tool(
            server,
            "willow_post",
            {
                "room": "alpha",
                "author": "alice",
                "kind": "human",
                "text": "Normal prompt",
                "summary": bad_sum,
            },
        )
        assert bad_res["isError"] is True
        assert json.loads(bad_res["content"][0]["text"])["code"] == code

    # 4. bot_reply with explicit summary + reply_to + model succeeds.
    bot_res = _call_tool(
        server,
        "willow_post",
        {
            "room": "alpha",
            "author": "bot-claude",
            "text": "Checklist verified and latency is under 10ms.",
            "summary": "Checklist verified; latency <10ms",
            "model": "claude",
            "reply_to": human_doc["event_id"],
        },
    )
    assert bot_res["isError"] is False
    bot_doc = json.loads(bot_res["content"][0]["text"])
    assert bot_doc["kind"] == "bot_reply"
    assert bot_doc["summary"] == "Checklist verified; latency <10ms"
    assert bot_doc["heads"] == [bot_doc["event_id"]]

    # 5. bot_reply with inline <summary>...</summary> succeeds.
    inline_res = _call_tool(
        server,
        "willow_post",
        {
            "room": "alpha",
            "author": "bot-gemini",
            "text": "Detailed trace attached.\n<summary>Attached trace</summary>",
        },
    )
    assert inline_res["isError"] is False
    inline_doc = json.loads(inline_res["content"][0]["text"])
    assert inline_doc["summary"] == "Attached trace"

    # 6. Invalid reply_to fails closed with invalid_before_u.
    bad_reply = _call_tool(
        server,
        "willow_post",
        {
            "room": "alpha",
            "author": "bot-claude",
            "text": "Replying to missing event",
            "summary": "Bad reply",
            "reply_to": "f" * 24,
        },
    )
    assert bad_reply["isError"] is True
    assert json.loads(bad_reply["content"][0]["text"])["code"] == "invalid_before_u"


def test_mcp_view_and_show_with_large_blob_and_missing_room(tmp_path: Path) -> None:
    """willow_view caps bytes and compacts blobs; willow_show retrieves full text by prefix."""
    rdir = init_room("logs", root=tmp_path)
    huge_log = "BUILD START\n" + ("L" * 20_000) + "\nBUILD END"
    blob_ev = post_event(
        rdir,
        author="ci-bot",
        kind="bot_reply",
        text=huge_log,
        summary="20 KB build log attached",
        hlc_ms=1000,
    )
    server = WillowMcpServer(default_room="logs", root=tmp_path)

    # Markdown view omits 'room' using default_room and compacts the 20 KB blob.
    md_res = _call_tool(server, "willow_view", {"max_bytes": 4096})
    assert md_res["isError"] is False
    md_text = md_res["content"][0]["text"]
    assert len(md_text.encode("utf-8")) <= 4096
    assert "20 KB build log attached" in md_text
    assert f"daisugi willow show logs {blob_ev.event_id}" in md_text

    # JSON view stays within DEFAULT_MAX_VIEW_BYTES.
    json_res = _call_tool(server, "willow_view", {"format": "json"})
    assert json_res["isError"] is False
    json_text = json_res["content"][0]["text"]
    assert len(json_text.encode("utf-8")) <= DEFAULT_MAX_VIEW_BYTES
    view_obj = json.loads(json_text)
    assert view_obj["room_id"] == "logs"
    assert view_obj["events"][0]["payload"]["compacted"] is True

    # willow_show retrieves verbatim text using a 6-char hex prefix.
    show_text = _call_tool(server, "willow_show", {"event_id": blob_ev.event_id[:6]})
    assert show_text["isError"] is False
    assert show_text["content"][0]["text"] == huge_log

    # willow_show JSON format returns complete event record.
    show_json = _call_tool(server, "willow_show", {"event_id": blob_ev.event_id, "format": "json"})
    assert show_json["isError"] is False
    ev_doc = json.loads(show_json["content"][0]["text"])
    assert ev_doc["event_id"] == blob_ev.event_id
    assert ev_doc["payload"]["text"] == huge_log

    # Nonexistent room returns structured room_not_found error.
    missing_room = _call_tool(server, "willow_view", {"room": "does-not-exist"})
    assert missing_room["isError"] is True
    missing_doc = json.loads(missing_room["content"][0]["text"])
    assert missing_doc["code"] == "room_not_found"
    assert "daisugi willow init" in missing_doc["hint"]

    # Nonexistent event returns structured event_not_found error.
    missing_ev = _call_tool(server, "willow_show", {"event_id": "deadbeef"})
    assert missing_ev["isError"] is True
    assert json.loads(missing_ev["content"][0]["text"])["code"] == "event_not_found"


def test_mcp_sync_dir_and_http_saved_remote(tmp_path: Path) -> None:
    """willow_sync supports explicit transport (saving remote) and flagless sync."""
    root_a = tmp_path / "peer-a"
    root_b = tmp_path / "peer-b"
    shared = tmp_path / "shared-dir"
    dir_a = init_room("sync-room", root=root_a)
    dir_b = init_room("sync-room", root=root_b)

    post_event(dir_a, author="alice", text="First prompt from peer A", hlc_ms=1000)

    server_a = WillowMcpServer(default_room="sync-room", root=root_a)
    server_b = WillowMcpServer(default_room="sync-room", root=root_b)

    # Flagless sync before any remote is saved fails closed.
    no_remote = _call_tool(server_a, "willow_sync", {})
    assert no_remote["isError"] is True
    assert json.loads(no_remote["content"][0]["text"])["code"] == "no_saved_remote"

    # Partial remote params fail closed.
    partial = _call_tool(server_a, "willow_sync", {"remote_kind": "dir"})
    assert partial["isError"] is True
    assert json.loads(partial["content"][0]["text"])["code"] == "invalid_remote"

    # Explicit dir sync saves remote in room.json by default.
    sync_a1 = _call_tool(server_a, "willow_sync", {"remote_kind": "dir", "target": str(shared)})
    assert sync_a1["isError"] is False
    doc_a1 = json.loads(sync_a1["content"][0]["text"])
    assert doc_a1["ok"] is True
    assert doc_a1["pushed_events"] == 1
    assert read_room_remote(dir_a) == {"transport": "dir", "target": str(shared)}

    # Peer B pulls via explicit dir sync, posts a reply, then runs flagless willow_sync!
    sync_b1 = _call_tool(server_b, "willow_sync", {"remote_kind": "dir", "target": str(shared)})
    assert sync_b1["isError"] is False
    assert json.loads(sync_b1["content"][0]["text"])["pulled_events"] == 1

    post_b = _call_tool(
        server_b,
        "willow_post",
        {"author": "bot-b", "text": "Reply from peer B", "summary": "Peer B replied"},
    )
    assert post_b["isError"] is False

    sync_b2 = _call_tool(server_b, "willow_sync", {})
    assert sync_b2["isError"] is False
    assert json.loads(sync_b2["content"][0]["text"])["pushed_events"] == 1

    sync_a2 = _call_tool(server_a, "willow_sync", {})
    assert sync_a2["isError"] is False
    doc_a2 = json.loads(sync_a2["content"][0]["text"])
    assert doc_a2["pulled_events"] == 1
    assert doc_a2["digest"] == load_room(dir_b).digest()

    # Live HTTP relay sync via willow_sync with auth_token + saved remote.
    srv_dir = init_room("http-mcp", root=tmp_path / "srv")
    peer_dir = init_room("http-mcp", root=tmp_path / "peer-http")
    post_event(srv_dir, author="alice", text="Relay ready", hlc_ms=2000)

    token = "mcp-relay-secret"
    http_srv = make_room_server(srv_dir, bind="127.0.0.1:0", token=token)
    port = http_srv.server_address[1]
    thread = threading.Thread(target=http_srv.serve_forever, daemon=True)
    thread.start()
    try:
        mcp_http = WillowMcpServer(default_room="http-mcp", root=tmp_path / "peer-http")
        res_http = _call_tool(
            mcp_http,
            "willow_sync",
            {
                "remote_kind": "http",
                "target": f"http://127.0.0.1:{port}",
                "auth_token": token,
            },
        )
        assert res_http["isError"] is False
        http_doc = json.loads(res_http["content"][0]["text"])
        assert http_doc["pulled_events"] == 1
        assert http_doc["digest"] == load_room(srv_dir).digest()

        # Post locally and push via flagless willow_sync using saved auth_token.
        post_event(peer_dir, author="bob", text="Pushed over saved HTTP", hlc_ms=2010)
        res_flagless = _call_tool(mcp_http, "willow_sync", {})
        assert res_flagless["isError"] is False
        assert json.loads(res_flagless["content"][0]["text"])["pushed_events"] == 1
        assert load_room(srv_dir).digest() == load_room(peer_dir).digest()
    finally:
        http_srv.shutdown()
        http_srv.server_close()
        thread.join(timeout=5)


def test_cli_willow_mcp_stdio_subprocess_e2e(tmp_path: Path) -> None:
    """Live `daisugi willow mcp` speaks clean newline-delimited JSON-RPC 2.0 on stdout."""
    # Invalid --room fails closed before entering stdio loop.
    bad_cli = runner.invoke(app, ["willow", "mcp", "--room", "../evil", "--root", str(tmp_path)])
    assert bad_cli.exit_code == 2

    root_dir = tmp_path / "rooms"
    shared_dir = tmp_path / "shared"
    init_room("live-mcp", root=root_dir)

    messages = [
        {
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {"protocolVersion": "2024-11-05", "capabilities": {}, "clientInfo": {}},
        },
        {"jsonrpc": "2.0", "method": "notifications/initialized"},
        {"jsonrpc": "2.0", "id": 2, "method": "ping"},
        {"jsonrpc": "2.0", "id": 3, "method": "tools/list"},
        {
            "jsonrpc": "2.0",
            "id": 4,
            "method": "tools/call",
            "params": {
                "name": "willow_post",
                "arguments": {
                    "author": "alice",
                    "kind": "human",
                    "text": "Hello from live MCP stdio session!",
                },
            },
        },
        {
            "jsonrpc": "2.0",
            "id": 5,
            "method": "tools/call",
            "params": {
                "name": "willow_view",
                "arguments": {"format": "markdown"},
            },
        },
        {
            "jsonrpc": "2.0",
            "id": 6,
            "method": "tools/call",
            "params": {
                "name": "willow_sync",
                "arguments": {"remote_kind": "dir", "target": str(shared_dir)},
            },
        },
    ]
    payload = "".join(json.dumps(m) + "\n" for m in messages)

    env = dict(os.environ, PYTHONPATH=str(REPO_ROOT / "src"))
    proc = subprocess.run(
        [
            sys.executable,
            "-m",
            "opendaisugi.cli",
            "willow",
            "mcp",
            "--room",
            "live-mcp",
            "--root",
            str(root_dir),
        ],
        input=payload,
        capture_output=True,
        text=True,
        env=env,
        timeout=20,
        check=False,
    )
    assert proc.returncode == 0, f"stderr={proc.stderr!r}"

    # Every single stdout line must be valid JSON-RPC 2.0 (zero stray log pollution).
    out_lines = [line for line in proc.stdout.splitlines() if line.strip()]
    assert len(out_lines) == 6, out_lines  # 7 inputs minus 1 notification
    responses = [json.loads(line) for line in out_lines]
    assert [r["id"] for r in responses] == [1, 2, 3, 4, 5, 6]

    assert [t["name"] for t in responses[2]["result"]["tools"]] == [
        "willow_view",
        "willow_post",
        "willow_show",
        "willow_sync",
    ]
    post_doc = json.loads(responses[3]["result"]["content"][0]["text"])
    assert post_doc["ok"] is True
    assert post_doc["summary"] == "Hello from live MCP stdio session!"

    view_md = responses[4]["result"]["content"][0]["text"]
    assert "# Willow Room: live-mcp" in view_md
    assert "Hello from live MCP stdio session!" in view_md

    sync_doc = json.loads(responses[5]["result"]["content"][0]["text"])
    assert sync_doc["pushed_events"] == 1
    assert sync_doc["digest"] == post_doc["digest"]
