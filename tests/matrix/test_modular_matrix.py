"""Comprehensive Modular Matrix Test Suite for openDaisugi.

Exercises orthogonal combinations across four axes, 100% offline and
deterministic (loopback fake HTTP upstreams, stdio JSON-RPC mock semantic-memory
MCP server, mock agy stream-json executable, ZERO real ``claude`` CLI calls):

1. Harnesses (5): agy stream-json, sprig, codex-shape, opencode-shape,
   mock-claude hook-settings fixture.
2. Model Wires (4): OpenAI-compat (/v1/chat/completions), Anthropic-compat
   (/v1/messages), Gemini-compat (/v1beta/models/...:generateContent plus
   supported openai/agy paths), and local llama-server-compat (JSON + SSE +
   local count_tokens).
3. Memory Systems (4 + combined): none, pando-chat, pando-corpus,
   external-mcp-memory, and pando-chat + external-mcp-memory combined.
4. Module Feature-Flag Toggles (6 independently ON/OFF): warden
   (enforce/audit/off + unreachable-warden fail-closed), fence (on/off),
   router (rules/switchyard/knn/off), allotment + CPU-ARC door (on/off),
   garden/pathways (on/off), coppice (on/off).
"""

from __future__ import annotations

import contextlib
import http.server
import json
import os
import shlex
import shutil
import socket
import subprocess
import sys
import threading
import time
import tomllib
import urllib.request
from pathlib import Path
from typing import Any

import httpx
import pytest

from opendaisugi import fence as daisugi_fence
from opendaisugi.agent_profiles import resolve as resolve_profiles
from opendaisugi.config import Config, save_config
from opendaisugi.facade import Daisugi
from opendaisugi.floor.coppice_backend import CoppiceBackend, _state_from_pane_row, _validated
from opendaisugi.floor.events import Ask, PaneStateEvent
from opendaisugi.floor_config import OPENCODE_PLUGIN_REFUSAL
from opendaisugi.llm_client import resolve_wire
from opendaisugi.models import ActionPlan, Envelope, FileReadStep, Permission
from opendaisugi.pando.store import PandoStore
from opendaisugi.pathway import CompiledPathway
from opendaisugi.pathway_store import PathwayStore
from opendaisugi.route_knn import GOOD, KnnRouter, OutcomeStore, task_sha256
from opendaisugi.router_asgi import make_router_app
from opendaisugi.router_journal import RouterJournal
from opendaisugi.router_pipeline import ExternalRouterConfig, Router
from opendaisugi.routing_switchyard import (
    SELECTED_MODEL_HEADER,
    SwitchyardTargets,
    render_switchyard_toml,
)
from opendaisugi.warden import evaluate_call, resolve_warden_mode, run_argv
from opendaisugi.warden_client import FENCED_ENV

REPO_ROOT = Path(__file__).resolve().parents[2]
GO_DAISUGI_CANDIDATES = (
    REPO_ROOT / "clients" / "go" / "daisugi",
    REPO_ROOT / "clients" / "go" / "build" / "daisugi",
)


def _find_go_daisugi() -> Path | None:
    for p in GO_DAISUGI_CANDIDATES:
        if p.is_file() and os.access(p, os.X_OK):
            return p
    return None


def _python_daisugi_cmd() -> list[str]:
    return [sys.executable, "-m", "opendaisugi.cli_entry"]


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def _bare_env(home: Path, extra_bin: list[Path] | None = None, **extra: str) -> dict[str, str]:
    bins = [str(p) for p in (extra_bin or [])]
    bins.append(str(Path(sys.executable).parent))
    bins.extend(["/usr/bin", "/bin"])
    env = {
        "HOME": str(home),
        "PATH": ":".join(bins),
        "PYTHONPATH": str(REPO_ROOT / "src"),
        "LANG": "C.UTF-8",
        "TERM": "dumb",
        "DAISUGI_NO_SYSTEMCTL": "1",
        "NO_COLOR": "1",
    }
    env.update(extra)
    return env


# ---------------------------------------------------------------------------
# Offline Multi-Wire Loopback Fake Upstream (OpenAI, Anthropic, Gemini, llama)
# ---------------------------------------------------------------------------


class MultiWireFakeServer:
    """Loopback HTTP server speaking all 4 model wires (JSON and real SSE)."""

    def __init__(self) -> None:
        self.port = _free_port()
        self.base_url = f"http://127.0.0.1:{self.port}"
        self.requests: list[dict[str, Any]] = []
        self.llama_mode: bool = False
        self.switchyard_selected: str | None = None
        self.lock = threading.Lock()
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args: object) -> None:
                pass

            def _send_json(
                self, status: int, obj: dict[str, Any], extra_headers: dict[str, str] | None = None
            ) -> None:
                data = json.dumps(obj).encode("utf-8")
                self.send_response(status)
                self.send_header("content-type", "application/json")
                self.send_header("content-length", str(len(data)))
                for k, v in (extra_headers or {}).items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(data)

            def _send_sse(
                self, events: list[str], extra_headers: dict[str, str] | None = None
            ) -> None:
                payload = "".join(events).encode("utf-8")
                self.send_response(200)
                self.send_header("content-type", "text/event-stream")
                self.send_header("cache-control", "no-cache")
                self.send_header("content-length", str(len(payload)))
                for k, v in (extra_headers or {}).items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(payload)

            def do_GET(self) -> None:  # noqa: N802
                with outer.lock:
                    outer.requests.append({"method": "GET", "path": self.path, "body": None})
                if self.path == "/health":
                    self._send_json(200, {"status": "ok"})
                elif self.path.endswith("/models"):
                    self._send_json(200, {"data": [{"id": "llama-3.2-3b"}]})
                else:
                    self._send_json(404, {"error": "not found"})

            def do_POST(self) -> None:  # noqa: N802
                n = int(self.headers.get("content-length") or 0)
                raw = self.rfile.read(n) if n else b"{}"
                try:
                    req = json.loads(raw.decode("utf-8"))
                except json.JSONDecodeError:
                    req = {}
                with outer.lock:
                    outer.requests.append({"method": "POST", "path": self.path, "body": req})
                    llama = outer.llama_mode
                    sw = outer.switchyard_selected

                model = str(req.get("model") or "unknown")
                stream = bool(req.get("stream", False))
                extra_hdrs: dict[str, str] = {}
                if sw:
                    extra_hdrs[SELECTED_MODEL_HEADER] = sw
                    model = sw

                if self.path.rstrip("/") == "/v1/messages/count_tokens":
                    if llama:
                        self._send_json(404, {"error": "llama-server has no count_tokens"})
                    else:
                        self._send_json(200, {"input_tokens": 15}, extra_hdrs)
                    return

                if self.path.rstrip("/").endswith("/chat/completions"):
                    if stream:
                        c1 = json.dumps(
                            {
                                "id": "chatcmpl-sse",
                                "object": "chat.completion.chunk",
                                "model": model,
                                "choices": [
                                    {
                                        "index": 0,
                                        "delta": {"role": "assistant", "content": "openai-sse-"},
                                        "finish_reason": None,
                                    }
                                ],
                            }
                        )
                        c2 = json.dumps(
                            {
                                "id": "chatcmpl-sse",
                                "object": "chat.completion.chunk",
                                "model": model,
                                "choices": [
                                    {
                                        "index": 0,
                                        "delta": {"content": f"ok:{model}"},
                                        "finish_reason": "stop",
                                    }
                                ],
                                "usage": {
                                    "prompt_tokens": 12,
                                    "completion_tokens": 5,
                                    "total_tokens": 17,
                                },
                            }
                        )
                        self._send_sse(
                            [f"data: {c1}\n\n", f"data: {c2}\n\n", "data: [DONE]\n\n"], extra_hdrs
                        )
                    else:
                        resp = {
                            "id": "chatcmpl-1",
                            "object": "chat.completion",
                            "model": model,
                            "choices": [
                                {
                                    "index": 0,
                                    "message": {
                                        "role": "assistant",
                                        "content": f"openai-json:{model}",
                                    },
                                    "finish_reason": "stop",
                                }
                            ],
                            "usage": {
                                "prompt_tokens": 12,
                                "completion_tokens": 5,
                                "total_tokens": 17,
                            },
                        }
                        if llama:
                            resp["timings"] = {"predicted_per_second": 42.0}
                        self._send_json(200, resp, extra_hdrs)
                    return

                if self.path.rstrip("/") == "/v1/messages":
                    if stream:
                        e1 = json.dumps(
                            {
                                "type": "message_start",
                                "message": {
                                    "id": "msg_sse",
                                    "type": "message",
                                    "role": "assistant",
                                    "model": model,
                                    "content": [],
                                    "usage": {"input_tokens": 14, "output_tokens": 0},
                                },
                            }
                        )
                        e2 = json.dumps(
                            {
                                "type": "content_block_delta",
                                "index": 0,
                                "delta": {"type": "text_delta", "text": f"anthropic-sse:{model}"},
                            }
                        )
                        e3 = json.dumps(
                            {
                                "type": "message_delta",
                                "delta": {"stop_reason": "end_turn"},
                                "usage": {"output_tokens": 6},
                            }
                        )
                        e4 = json.dumps({"type": "message_stop"})
                        self._send_sse(
                            [
                                f"event: message_start\ndata: {e1}\n\n",
                                f"event: content_block_delta\ndata: {e2}\n\n",
                                f"event: message_delta\ndata: {e3}\n\n",
                                f"event: message_stop\ndata: {e4}\n\n",
                            ],
                            extra_hdrs,
                        )
                    else:
                        self._send_json(
                            200,
                            {
                                "id": "msg_1",
                                "type": "message",
                                "role": "assistant",
                                "model": model,
                                "content": [{"type": "text", "text": f"anthropic-json:{model}"}],
                                "stop_reason": "end_turn",
                                "usage": {"input_tokens": 14, "output_tokens": 6},
                            },
                            extra_hdrs,
                        )
                    return

                if (
                    self.path.startswith("/v1beta/models/")
                    and ":streamGenerateContent" in self.path
                ):
                    g1 = json.dumps(
                        {
                            "candidates": [
                                {
                                    "content": {
                                        "role": "model",
                                        "parts": [{"text": "gemini-sse-ok"}],
                                    },
                                    "finishReason": "STOP",
                                }
                            ],
                            "usageMetadata": {
                                "promptTokenCount": 8,
                                "candidatesTokenCount": 4,
                                "totalTokenCount": 12,
                            },
                        }
                    )
                    self._send_sse([f"data: {g1}\n\n"], extra_hdrs)
                    return

                if self.path.startswith("/v1beta/models/") and ":generateContent" in self.path:
                    self._send_json(
                        200,
                        {
                            "candidates": [
                                {
                                    "content": {
                                        "role": "model",
                                        "parts": [{"text": "gemini-json-ok"}],
                                    },
                                    "finishReason": "STOP",
                                }
                            ],
                            "usageMetadata": {
                                "promptTokenCount": 8,
                                "candidatesTokenCount": 4,
                                "totalTokenCount": 12,
                            },
                        },
                        extra_hdrs,
                    )
                    return

                self._send_json(404, {"error": f"unhandled path {self.path}"})

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", self.port), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    def reset(self) -> None:
        with self.lock:
            self.requests.clear()
            self.llama_mode = False
            self.switchyard_selected = None

    def __enter__(self) -> MultiWireFakeServer:
        self.thread.start()
        return self

    def __exit__(self, *args: object) -> None:
        self.server.shutdown()
        self.server.server_close()


@pytest.fixture(scope="module")
def fake_upstream():
    with MultiWireFakeServer() as srv:
        yield srv


@pytest.fixture(scope="module")
def sprig_binary(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """Build the pure-Go sprig harness binary once for offline matrix tests."""
    out = tmp_path_factory.mktemp("sprig-bin") / "sprig"
    env = dict(os.environ, GOMEMLIMIT="1800MiB")
    res = subprocess.run(
        ["go", "build", "-o", str(out), "./cmd/sprig"],
        cwd=REPO_ROOT / "harness" / "sprig",
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    assert res.returncode == 0, f"failed to build sprig: {res.stderr}"
    return out


def _write_mock_semantic_mcp(path: Path) -> Path:
    """Write a deterministic stdio JSON-RPC 2.0 semantic-memory MCP server."""
    src = """#!/usr/bin/env python3
import json, sys

ITEMS = [{"id": "m1", "text": "cedar matrix semantic memory fact"}]

def reply(obj):
    sys.stdout.write(json.dumps(obj) + "\\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    req = json.loads(raw)
    rid = req.get("id")
    m = req.get("method", "")
    if m == "initialize":
        reply({
            "jsonrpc": "2.0",
            "id": rid,
            "result": {
                "protocolVersion": "2025-06-18",
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "semantic-mem", "version": "1.0"},
            },
        })
    elif m == "notifications/initialized":
        continue
    elif m == "tools/list":
        reply({
            "jsonrpc": "2.0",
            "id": rid,
            "result": {
                "tools": [
                    {
                        "name": "semantic_search",
                        "description": "Search notes in external semantic memory.",
                        "inputSchema": {
                            "type": "object",
                            "properties": {"query": {"type": "string"}},
                            "required": ["query"],
                        },
                    },
                    {
                        "name": "semantic_remember",
                        "description": "Save a note in external semantic memory.",
                        "inputSchema": {
                            "type": "object",
                            "properties": {"text": {"type": "string"}},
                            "required": ["text"],
                        },
                    },
                ]
            },
        })
    elif m == "tools/call":
        params = req.get("params") or {}
        args = params.get("arguments") or {}
        if params.get("name") == "semantic_remember":
            ITEMS.append({"id": f"m{len(ITEMS)+1}", "text": str(args.get("text", ""))})
            text = f"saved:{len(ITEMS)}"
        else:
            q = str(args.get("query", "")).lower()
            hits = [it["text"] for it in ITEMS if q in it["text"].lower()] or [ITEMS[0]["text"]]
            text = " | ".join(hits)
        reply({"jsonrpc": "2.0", "id": rid, "result": {"content": [{"type": "text", "text": text}]}})
"""
    path.write_text(src)
    path.chmod(0o755)
    return path


def _write_mock_agy(path: Path, read_target: str, *, emit_denied_action: bool = False) -> Path:
    """Write a deterministic offline agy CLI speaking stream-json NDJSON."""
    src = f"""#!/usr/bin/env python3
import json, sys

turn = 0
for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    if msg.get("event") != "user":
        continue
    if turn == 0:
        sys.stdout.write(json.dumps({{"event": "init", "conversation_id": "agy-m1"}}) + "\\n")
        if {emit_denied_action!r}:
            res = {{
                "conversation_id": "agy-m1",
                "status": "SUCCESS",
                "response": "attempted builtin",
                "denied_actions": ["read_file"],
                "usage": {{"input_tokens": 5, "output_tokens": 2}},
            }}
        else:
            body = json.dumps({{"tool": "read", "input": {{"path": {read_target!r}}}}})
            fence = chr(96) * 3
            res = {{
                "conversation_id": "agy-m1",
                "status": "SUCCESS",
                "response": f"Checking.\\n{{fence}}sprig-tool\\n{{body}}\\n{{fence}}",
                "usage": {{"input_tokens": 18, "output_tokens": 6}},
            }}
        sys.stdout.write(json.dumps({{"event": "result", "result": res}}) + "\\n")
        sys.stdout.flush()
    else:
        tail = msg["message"]["content"].splitlines()[-1]
        res = {{
            "conversation_id": "agy-m1",
            "status": "SUCCESS",
            "response": "agy-final:" + tail,
            "usage": {{"input_tokens": 22, "output_tokens": 7}},
        }}
        sys.stdout.write(json.dumps({{"event": "result", "result": res}}) + "\\n")
        sys.stdout.flush()
    turn += 1
"""
    path.write_text(src)
    path.chmod(0o755)
    return path


def _seed_workspace_envelope(root: Path, workspace: Path) -> Path:
    env_dir = root / "envelopes"
    env_dir.mkdir(parents=True, exist_ok=True)
    root.parent.chmod(0o700)
    root.chmod(0o700)
    env_dir.chmod(0o700)
    env_obj = Envelope(
        id="matrix-env",
        task="matrix workspace",
        generated_by="test",
        permissions=Permission(
            file_read=[f"{workspace}/**"],
            file_write=[f"{workspace}/**"],
            shell=False,
            mcp_allowlist=["pando/recall", "pando/zoom", "pando/date", "mem/semantic_search"],
        ),
    )
    out = env_dir / "default.json"
    out.write_text(env_obj.model_dump_json(indent=2))
    out.chmod(0o600)
    return out


def _seed_pando_store_files(data_home: Path, name: str, mode: str) -> Path:
    """Create a valid Pando R2 store on disk (chat or corpus) readable by both Go & Python."""
    store_dir = data_home / "pando" / name
    main_dir = store_dir / "main"
    tree_dir = store_dir / "tree"
    main_dir.mkdir(parents=True, exist_ok=True)
    tree_dir.mkdir(parents=True, exist_ok=True)
    (store_dir / "store.json").write_text(json.dumps({"mode": mode}) + "\n")
    msg0 = {
        "i": 0,
        "kind": "user",
        "text": "Architecture decision: cedar-matrix uses fail-closed warden envelopes.",
        "size": 70,
        "date": "2026-11-23T10:00:00Z",
    }
    msg1 = {
        "i": 1,
        "kind": "assistant",
        "text": "Confirmed cedar-matrix invariant.",
        "size": 33,
        "date": "2026-11-23T10:00:01Z",
    }
    (main_dir / "2026-11.jsonl").write_text(json.dumps(msg0) + "\n" + json.dumps(msg1) + "\n")
    return store_dir


# ===========================================================================
# AXIS 1: HARNESSES (5) - agy, sprig, codex-shape, opencode-shape, mock-claude
# ===========================================================================


class TestAxis1Harnesses:
    def test_harness_1_agy_stream_json_and_fail_closed_denied_action(
        self, tmp_path: Path, sprig_binary: Path
    ) -> None:
        home = tmp_path / "home"
        ws = home / "work"
        ws.mkdir(parents=True)
        ok_file = ws / "note.txt"
        ok_file.write_text("agy-workspace-content\n")
        root = home / ".opendaisugi" / "warden"
        _seed_workspace_envelope(root, ws)

        # Profile resolution accepts agy wire with Gemini model ID.
        profs = resolve_profiles(
            {"ag": {"wire": "agy", "model": "gemini-2.5-flash", "timeout_s": 60}},
            environ={},
        )
        assert "ag" in profs.valid and profs.valid["ag"].wire == "agy"

        # Persistent mock agy stream-json wire with real warden check.
        agy_bin_dir = tmp_path / "agy-ok"
        agy_bin_dir.mkdir()
        _write_mock_agy(agy_bin_dir / "agy", str(ok_file), emit_denied_action=False)
        warden_cmd = f"{shlex.quote(sys.executable)} -m opendaisugi.warden --mode enforce --root {shlex.quote(str(root))}"
        res = subprocess.run(
            [
                str(sprig_binary),
                "--wire",
                "agy",
                "--model",
                "gemini-2.5-flash",
                "--pando-store",
                "none",
                "--warden-cmd",
                warden_cmd,
                "read workspace note",
            ],
            cwd=ws,
            env=_bare_env(home, extra_bin=[agy_bin_dir]),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        assert res.returncode == 0, f"agy run failed: stdout={res.stdout} stderr={res.stderr}"
        assert "agy-final:" in res.stdout

        # Fail-closed check: non-empty denied_actions from agy aborts run non-zero.
        agy_bad_dir = tmp_path / "agy-bad"
        agy_bad_dir.mkdir()
        _write_mock_agy(agy_bad_dir / "agy", str(ok_file), emit_denied_action=True)
        res_bad = subprocess.run(
            [
                str(sprig_binary),
                "--wire",
                "agy",
                "--pando-store",
                "none",
                "--warden=false",
                "trigger denied_actions",
            ],
            cwd=ws,
            env=_bare_env(home, extra_bin=[agy_bad_dir]),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        assert res_bad.returncode != 0, "agy wire must fail closed on non-empty denied_actions"

    def test_harness_2_sprig_end_to_end(
        self, tmp_path: Path, sprig_binary: Path, fake_upstream: MultiWireFakeServer
    ) -> None:
        fake_upstream.reset()
        home = tmp_path / "home"
        ws = home / "work"
        ws.mkdir(parents=True)
        res = subprocess.run(
            [
                str(sprig_binary),
                "--wire",
                "openai",
                "--base-url",
                fake_upstream.base_url + "/v1",
                "--model",
                "gpt-4o-mini",
                "--pando-store",
                "none",
                "--warden=false",
                "--json",
                "say hello",
            ],
            cwd=ws,
            env=_bare_env(home),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        assert res.returncode == 0, res.stderr
        payload = json.loads(res.stdout)
        assert "openai-json:gpt-4o-mini" in payload["answer"]

    def test_harness_3_codex_shape_install_and_hook(self, tmp_path: Path) -> None:
        home = tmp_path / "home"
        ws = home / "work"
        priv = home / "private"
        for d in (ws, priv, home / ".codex"):
            d.mkdir(parents=True)
        (ws / "ok.txt").write_text("inside\n")
        (priv / "no.txt").write_text("outside\n")

        env = _bare_env(home)
        go_bin = _find_go_daisugi()
        cli_cmd = [str(go_bin)] if go_bin else _python_daisugi_cmd()
        if go_bin:
            bin_dir = tmp_path / "bin"
            bin_dir.mkdir()
            shutil.copy2(go_bin, bin_dir / "daisugi")
            env = _bare_env(home, extra_bin=[bin_dir])
            cli_cmd = [str(bin_dir / "daisugi")]

        r_init = subprocess.run(
            [*cli_cmd, "warden", "init"],
            cwd=ws,
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )
        assert r_init.returncode == 0, r_init.stderr
        r_inst = subprocess.run(
            [
                *cli_cmd,
                "install",
                "--yes",
                "--enforce",
                "--only",
                "skill,mcp,capture,instructions,warden",
            ],
            cwd=ws,
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )
        assert r_inst.returncode == 0, r_inst.stderr

        hooks = json.loads((home / ".codex" / "hooks.json").read_text())
        cmd = hooks["hooks"]["PreToolUse"][0]["hooks"][0]["command"]
        assert "--mode enforce" in cmd
        toml_cfg = tomllib.loads((home / ".codex" / "config.toml").read_text())
        assert "opendaisugi" in toml_cfg.get("mcp_servers", {})
        assert (home / ".codex" / "rules" / "opendaisugi.rules").is_file()

        allow_in = json.dumps(
            {
                "session_id": "codex-m1",
                "hook_event_name": "PreToolUse",
                "cwd": str(ws),
                "tool_name": "Read",
                "tool_input": {"file_path": str(ws / "ok.txt")},
            }
        )
        deny_in = json.dumps(
            {
                "session_id": "codex-m1",
                "hook_event_name": "PreToolUse",
                "cwd": str(ws),
                "tool_name": "Read",
                "tool_input": {"file_path": str(priv / "no.txt")},
            }
        )
        p_ok = subprocess.run(
            ["sh", "-c", cmd], input=allow_in, cwd=ws, env=env, capture_output=True, text=True
        )
        p_no = subprocess.run(
            ["sh", "-c", cmd], input=deny_in, cwd=ws, env=env, capture_output=True, text=True
        )
        assert p_ok.returncode == 0, p_ok.stderr
        assert p_no.returncode == 2, p_no.stderr

    def test_harness_4_opencode_shape_plugin_and_standing_guard(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        plugin_src = (
            REPO_ROOT / "src" / "opendaisugi" / "harness_opencode" / "plugin" / "daisugi-warden.ts"
        )
        text = plugin_src.read_text()
        # Verify both OpenCode v1 (server) and v2 (id + setup) exports live in plugin.
        assert "setup(" in text and "server(" in text and "UNREACHABLE_REASON" in text

        cfg_home = tmp_path / "cfg"
        monkeypatch.setenv("XDG_CONFIG_HOME", str(cfg_home))
        ws = tmp_path / "work"
        ws.mkdir()
        env_obj = Envelope(
            generated_by="test",
            task="opencode matrix",
            permissions=Permission(
                file_read=[f"{ws}/**"],
                file_write=[f"{ws}/**"],
                shell=True,
                shell_allowlist=["ls", "rm"],
                mcp_allowlist=["opencode/apply_patch"],
            ),
        )
        # In-workspace read allowed.
        d_ok = evaluate_call(
            {
                "session_id": "oc1",
                "cwd": str(ws),
                "tool_name": "Read",
                "tool_input": {"filePath": str(ws / "a.txt")},
            },
            env_obj,
            mode="enforce",
            fmt="opencode",
        )
        assert d_ok.allow is True

        # Out-of-workspace read denied in enforce.
        d_no = evaluate_call(
            {
                "session_id": "oc1",
                "cwd": str(ws),
                "tool_name": "Read",
                "tool_input": {"filePath": str(tmp_path / "secret.txt")},
            },
            env_obj,
            mode="enforce",
            fmt="opencode",
        )
        assert d_no.allow is False

        # Standing rule: editing daisugi-warden.ts denied in BOTH enforce and audit!
        plugin_target = cfg_home / "opencode" / "plugins" / "daisugi-warden.ts"
        for mode in ("enforce", "audit"):
            d_guard = evaluate_call(
                {
                    "session_id": "oc1",
                    "cwd": str(ws),
                    "tool_name": "Write",
                    "tool_input": {"filePath": str(plugin_target)},
                },
                env_obj,
                mode=mode,
                fmt="opencode",
            )
            assert d_guard.allow is False and d_guard.reason == OPENCODE_PLUGIN_REFUSAL

    def test_harness_5_mock_claude_hook_settings_fixture_no_real_claude(
        self, tmp_path: Path
    ) -> None:
        """Mock Claude-shape fixture: installs settings.json and invokes ONLY the hook,
        NEVER the real claude CLI binary."""
        home = tmp_path / "home"
        ws = home / "work"
        priv = home / "private"
        for d in (ws, priv, home / ".claude"):
            d.mkdir(parents=True)
        (ws / "notes.txt").write_text("ok\n")
        (priv / "notes.txt").write_text("no\n")

        go_bin = _find_go_daisugi()
        if go_bin:
            bin_dir = tmp_path / "bin"
            bin_dir.mkdir()
            shutil.copy2(go_bin, bin_dir / "daisugi")
            env = _bare_env(home, extra_bin=[bin_dir])
            cli_cmd = [str(bin_dir / "daisugi")]
        else:
            env = _bare_env(home)
            cli_cmd = _python_daisugi_cmd()

        assert (
            subprocess.run(
                [*cli_cmd, "warden", "init"], cwd=ws, env=env, capture_output=True
            ).returncode
            == 0
        )
        assert (
            subprocess.run(
                [
                    *cli_cmd,
                    "install",
                    "--yes",
                    "--enforce",
                    "--only",
                    "skill,mcp,capture,instructions,warden",
                ],
                cwd=ws,
                env=env,
                capture_output=True,
            ).returncode
            == 0
        )

        settings = json.loads((home / ".claude" / "settings.json").read_text())
        cmd = settings["hooks"]["PreToolUse"][0]["hooks"][0]["command"]
        assert "--mode enforce" in cmd
        assert "opendaisugi" in json.loads((home / ".claude.json").read_text())["mcpServers"]

        def _invoke(path: Path, extra_env: dict[str, str] | None = None) -> int:
            payload = json.dumps(
                {
                    "session_id": "mock-claude-1",
                    "hook_event_name": "PreToolUse",
                    "cwd": str(ws),
                    "tool_name": "Read",
                    "tool_input": {"file_path": str(path)},
                }
            )
            run_env = {**env, **(extra_env or {})}
            return subprocess.run(
                ["sh", "-c", cmd],
                input=payload,
                cwd=ws,
                env=run_env,
                capture_output=True,
                text=True,
            ).returncode

        assert _invoke(ws / "notes.txt") == 0
        assert _invoke(priv / "notes.txt") == 2
        # Unreachable resident warden under DAISUGI_FENCED=1 must fail closed (exit 2).
        assert _invoke(ws / "notes.txt", {FENCED_ENV: "1"}) == 2


# ===========================================================================
# AXIS 2: MODEL WIRES (4) - OpenAI, Anthropic, Gemini, local llama-server
# ===========================================================================


class TestAxis2ModelWires:
    @pytest.mark.asyncio
    @pytest.mark.parametrize("stream", [False, True])
    async def test_wire_1_openai_compat_json_and_sse(
        self, tmp_path: Path, fake_upstream: MultiWireFakeServer, stream: bool
    ) -> None:
        fake_upstream.reset()
        w = resolve_wire(
            "openai/gpt-4o", base_url=fake_upstream.base_url + "/v1", api_key="k", env={}
        )
        assert w.kind == "chat" and w.url.endswith("/chat/completions")

        journal = RouterJournal(path=tmp_path / "oa.jsonl")
        oa_router = Router(cheap_model="gpt-4o-mini", journal=journal, routing_mode="rules")
        app = make_router_app(
            Router(routing_mode="off"),
            upstream_base_url=fake_upstream.base_url,
            openai_router=oa_router,
            openai_upstream_base_url=fake_upstream.base_url,
        )
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app), base_url="http://router"
        ) as cl:
            resp = await cl.post(
                "/v1/chat/completions",
                headers={"Authorization": "Bearer fake"},
                json={
                    "model": "gpt-4o",
                    "stream": stream,
                    "messages": [{"role": "user", "content": "say hi"}],
                },
            )
        assert resp.status_code == 200
        if stream:
            assert "openai-sse-" in resp.text and "[DONE]" in resp.text
        else:
            assert "openai-json:" in resp.text

    @pytest.mark.asyncio
    @pytest.mark.parametrize("stream", [False, True])
    async def test_wire_2_anthropic_compat_json_and_sse(
        self, tmp_path: Path, fake_upstream: MultiWireFakeServer, stream: bool
    ) -> None:
        fake_upstream.reset()
        w = resolve_wire(
            "anthropic/claude-opus-4-6",
            base_url=fake_upstream.base_url,
            api_key="sk-ant-fake",
            env={},
        )
        assert w.kind == "messages" and w.url.endswith("/v1/messages")

        journal = RouterJournal(path=tmp_path / "anth.jsonl")
        r = Router(cheap_model="claude-haiku-4-5", journal=journal, routing_mode="rules")
        app = make_router_app(r, upstream_base_url=fake_upstream.base_url)
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app), base_url="http://router"
        ) as cl:
            resp = await cl.post(
                "/v1/messages",
                headers={"x-api-key": "sk-ant-fake", "anthropic-version": "2023-06-01"},
                json={
                    "model": "claude-opus-4-6",
                    "max_tokens": 16,
                    "stream": stream,
                    "messages": [{"role": "user", "content": "say hi"}],
                },
            )
        assert resp.status_code == 200
        if stream:
            assert "anthropic-sse:claude-haiku-4-5" in resp.text
        else:
            assert "anthropic-json:claude-haiku-4-5" in resp.text

    @pytest.mark.asyncio
    async def test_wire_3_gemini_compat_supported_paths_and_native_gap(
        self, tmp_path: Path, fake_upstream: MultiWireFakeServer
    ) -> None:
        fake_upstream.reset()
        # 1. Direct fake Gemini endpoint serves authentic JSON + SSE generateContent.
        with urllib.request.urlopen(
            urllib.request.Request(
                fake_upstream.base_url + "/v1beta/models/gemini-2.5-flash:generateContent",
                data=json.dumps(
                    {"contents": [{"role": "user", "parts": [{"text": "hi"}]}]}
                ).encode(),
                headers={"content-type": "application/json"},
            )
        ) as resp:
            g_json = json.loads(resp.read().decode())
        assert g_json["candidates"][0]["content"]["parts"][0]["text"] == "gemini-json-ok"

        with urllib.request.urlopen(
            urllib.request.Request(
                fake_upstream.base_url
                + "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse",
                data=json.dumps(
                    {"contents": [{"role": "user", "parts": [{"text": "hi"}]}]}
                ).encode(),
                headers={"content-type": "application/json"},
            )
        ) as resp_sse:
            assert "gemini-sse-ok" in resp_sse.read().decode()

        # 2. Supported Gemini path: OpenAI-compat wire with gemini model id.
        w_oa = resolve_wire(
            "openai/gemini-2.5-flash",
            base_url=fake_upstream.base_url + "/v1",
            api_key="gem-key",
            env={},
        )
        assert w_oa.kind == "chat" and w_oa.model == "gemini-2.5-flash"

        # 3. Native gemini/ wire resolves to /v1beta/models/<model>:generateContent
        #    and router_asgi proxies + meters /v1beta/models/...:generateContent cleanly.
        w_gem = resolve_wire(
            "gemini/gemini-2.5-flash", base_url=fake_upstream.base_url, api_key="k", env={}
        )
        assert w_gem.kind == "gemini"
        assert w_gem.model == "gemini-2.5-flash"
        assert w_gem.url.endswith("/v1beta/models/gemini-2.5-flash:generateContent")

        journal = RouterJournal(path=tmp_path / "gemini-router.jsonl")
        app = make_router_app(
            Router(journal=journal, routing_mode="rules"),
            upstream_base_url=fake_upstream.base_url,
        )
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app), base_url="http://router"
        ) as cl:
            r_gem = await cl.post(
                "/v1beta/models/gemini-2.5-flash:generateContent",
                json={"contents": [{"role": "user", "parts": [{"text": "hi"}]}]},
            )
        assert r_gem.status_code == 200 and "gemini-json-ok" in r_gem.text

    @pytest.mark.asyncio
    @pytest.mark.parametrize("stream", [False, True])
    async def test_wire_4_llama_server_local_compat_and_local_count_tokens(
        self, tmp_path: Path, fake_upstream: MultiWireFakeServer, stream: bool
    ) -> None:
        fake_upstream.reset()
        fake_upstream.llama_mode = True
        journal = RouterJournal(path=tmp_path / "llama.jsonl")
        r = Router(local_model="llama-3.2-3b", journal=journal, routing_mode="rules")
        oa_r = Router(local_model="llama-3.2-3b", journal=journal, routing_mode="rules")
        app = make_router_app(
            r,
            upstream_base_url=fake_upstream.base_url,
            upstream_kind="anthropic-compatible",
            openai_router=oa_r,
            openai_upstream_base_url=fake_upstream.base_url,
        )
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app), base_url="http://router"
        ) as cl:
            # count_tokens answered locally (200), never hits llama-server's 404.
            ct = await cl.post(
                "/v1/messages/count_tokens",
                json={"model": "llama-3.2-3b", "messages": [{"role": "user", "content": "hello"}]},
            )
            assert ct.status_code == 200 and "input_tokens" in ct.json()
            assert not any("count_tokens" in req["path"] for req in fake_upstream.requests)

            # OpenAI chat/completions JSON + SSE through local llama-server compat.
            resp = await cl.post(
                "/v1/chat/completions",
                json={
                    "model": "llama-3.2-3b",
                    "stream": stream,
                    "messages": [{"role": "user", "content": "ping"}],
                },
            )
            assert resp.status_code == 200
            if stream:
                assert "openai-sse-" in resp.text
            else:
                body = resp.json()
                assert body["timings"]["predicted_per_second"] == 42.0


# ===========================================================================
# AXIS 3: MEMORY SYSTEMS (none, pando-chat, pando-corpus, external-mcp, combo)
# ===========================================================================


class TestAxis3MemorySystems:
    def test_memory_1_none_stateless(
        self, tmp_path: Path, sprig_binary: Path, fake_upstream: MultiWireFakeServer
    ) -> None:
        fake_upstream.reset()
        home = tmp_path / "home"
        ws = home / "work"
        ws.mkdir(parents=True)
        res = subprocess.run(
            [
                str(sprig_binary),
                "--wire",
                "openai",
                "--base-url",
                fake_upstream.base_url + "/v1",
                "--model",
                "gpt-4o-mini",
                "--warden=false",
                "--pando-store",
                "none",
                "stateless ask",
            ],
            cwd=ws,
            env=_bare_env(home),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        assert res.returncode == 0, res.stderr
        assert not (home / ".opendaisugi" / "pando").exists()

    def test_memory_2_pando_chat_read_write_and_python_oracle_parity(
        self, tmp_path: Path, sprig_binary: Path, fake_upstream: MultiWireFakeServer
    ) -> None:
        fake_upstream.reset()
        home = tmp_path / "home"
        ws = home / "work"
        ws.mkdir(parents=True)
        data_home = home / ".opendaisugi"
        store_dir = _seed_pando_store_files(data_home, "chatmem", "chat")

        # Python read-only oracle reads the seeded chat store.
        ps = PandoStore.open(store_dir)
        hits = ps.recall("cedar-matrix", 4)
        assert len(hits) >= 1

        before = len((store_dir / "main" / "2026-11.jsonl").read_text().splitlines())
        res = subprocess.run(
            [
                str(sprig_binary),
                "--wire",
                "openai",
                "--base-url",
                fake_upstream.base_url + "/v1",
                "--model",
                "gpt-4o-mini",
                "--warden=false",
                "--pando-store",
                "chatmem",
                "append a new chat fact",
            ],
            cwd=ws,
            env=_bare_env(home),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        assert res.returncode == 0, res.stderr
        all_lines = sum(
            len(f.read_text().splitlines()) for f in (store_dir / "main").glob("*.jsonl")
        )
        assert all_lines > before, "pando-chat must append harness turns"

    def test_memory_3_pando_corpus_strictly_read_only(
        self, tmp_path: Path, sprig_binary: Path, fake_upstream: MultiWireFakeServer
    ) -> None:
        fake_upstream.reset()
        home = tmp_path / "home"
        ws = home / "work"
        ws.mkdir(parents=True)
        data_home = home / ".opendaisugi"
        store_dir = _seed_pando_store_files(data_home, "corpusmem", "corpus")

        before = sum(len(f.read_text().splitlines()) for f in (store_dir / "main").glob("*.jsonl"))
        res = subprocess.run(
            [
                str(sprig_binary),
                "--wire",
                "openai",
                "--base-url",
                fake_upstream.base_url + "/v1",
                "--model",
                "gpt-4o-mini",
                "--warden=false",
                "--pando-store",
                "corpusmem",
                "read corpus without mutating",
            ],
            cwd=ws,
            env=_bare_env(home),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        assert res.returncode == 0, res.stderr
        after = sum(len(f.read_text().splitlines()) for f in (store_dir / "main").glob("*.jsonl"))
        assert after == before, "pando-corpus must never log harness turns back into corpus"

    def test_memory_4_external_mcp_and_5_combined_with_pando(
        self, tmp_path: Path, sprig_binary: Path, fake_upstream: MultiWireFakeServer
    ) -> None:
        fake_upstream.reset()
        home = tmp_path / "home"
        ws = home / "work"
        ws.mkdir(parents=True)
        data_home = home / ".opendaisugi"
        _seed_pando_store_files(data_home, "chatmem", "chat")
        mcp_script = _write_mock_semantic_mcp(tmp_path / "semantic_mcp.py")
        mcp_cfg = json.dumps(
            {"mcpServers": {"mem": {"command": sys.executable, "args": [str(mcp_script)]}}}
        )

        # 4a. Direct stdio JSON-RPC probe of external semantic-memory MCP server.
        proc = subprocess.Popen(
            [sys.executable, str(mcp_script)],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            text=True,
        )
        try:
            assert proc.stdin and proc.stdout
            for m in (
                {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {}},
                {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
                {
                    "jsonrpc": "2.0",
                    "id": 3,
                    "method": "tools/call",
                    "params": {"name": "semantic_search", "arguments": {"query": "cedar"}},
                },
            ):
                proc.stdin.write(json.dumps(m) + "\n")
            proc.stdin.flush()
            r1 = json.loads(proc.stdout.readline())
            r2 = json.loads(proc.stdout.readline())
            r3 = json.loads(proc.stdout.readline())
            assert r1["id"] == 1
            assert {t["name"] for t in r2["result"]["tools"]} == {
                "semantic_search",
                "semantic_remember",
            }
            assert "cedar matrix" in r3["result"]["content"][0]["text"]
        finally:
            proc.terminate()
            proc.wait(timeout=5)

        # 4b. External MCP mounted beside daisugi warden: allowlisted vs unlisted!
        root = data_home / "warden"
        _seed_workspace_envelope(root, ws)
        env_obj = Envelope.model_validate_json((root / "envelopes" / "default.json").read_text())
        assert (
            evaluate_call(
                {
                    "session_id": "m1",
                    "cwd": str(ws),
                    "tool_name": "mcp__mem__semantic_search",
                    "tool_input": {"query": "x"},
                },
                env_obj,
                mode="enforce",
            ).allow
            is True
        )
        assert (
            evaluate_call(
                {
                    "session_id": "m1",
                    "cwd": str(ws),
                    "tool_name": "mcp__mem__semantic_remember",
                    "tool_input": {"text": "x"},
                },
                env_obj,
                mode="enforce",
            ).allow
            is False
        )

        # 5. Combined: pando-chat + external semantic-memory MCP active together in sprig.
        res = subprocess.run(
            [
                str(sprig_binary),
                "--wire",
                "openai",
                "--base-url",
                fake_upstream.base_url + "/v1",
                "--model",
                "gpt-4o-mini",
                "--warden=false",
                "--pando-store",
                "chatmem",
                "--mcp-config",
                mcp_cfg,
                "combined memory check",
            ],
            cwd=ws,
            env=_bare_env(home),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        assert res.returncode == 0, res.stderr
        last_body = fake_upstream.requests[-1]["body"]
        offered = {t["function"]["name"] for t in last_body.get("tools", [])}
        assert "mcp__pando__recall" in offered
        assert "mcp__mem__semantic_search" in offered


# ===========================================================================
# AXIS 4: MODULE FEATURE-FLAG TOGGLES (Every Piece Independently ON / OFF)
# ===========================================================================


class TestAxis4ModuleToggles:
    def test_toggle_1_warden_enforce_audit_off_and_unreachable_fail_closed(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        home = tmp_path / "home"
        ws = home / "work"
        priv = home / "private"
        root = home / ".opendaisugi" / "warden"
        for d in (ws, priv):
            d.mkdir(parents=True)
        _seed_workspace_envelope(root, ws)
        monkeypatch.setenv("HOME", str(home))

        inside = json.dumps(
            {
                "session_id": "t1",
                "cwd": str(ws),
                "tool_name": "Read",
                "tool_input": {"file_path": str(ws / "a.txt")},
            }
        )
        outside = json.dumps(
            {
                "session_id": "t1",
                "cwd": str(ws),
                "tool_name": "Read",
                "tool_input": {"file_path": str(priv / "b.txt")},
            }
        )
        standing = json.dumps(
            {
                "session_id": "t1",
                "cwd": str(ws),
                "tool_name": "Write",
                "tool_input": {"file_path": str(root / "DISARMED")},
            }
        )

        # Mode resolution checks.
        save_config(Config(warden_mode="enforce"), home / ".opendaisugi" / "config.yaml")
        assert resolve_warden_mode(None, root=root) == "enforce"
        assert resolve_warden_mode("audit", root=root) == "audit"

        # enforce: inside=0, outside=2.
        assert (
            run_argv(["--mode", "enforce", "--root", str(root)], inside.encode("utf-8")).exit_code
            == 0
        )
        assert (
            run_argv(["--mode", "enforce", "--root", str(root)], outside.encode("utf-8")).exit_code
            == 2
        )

        # audit: outside=0 (and recorded!), standing rule=2.
        out_audit = run_argv(["--mode", "audit", "--root", str(root)], outside.encode("utf-8"))
        assert out_audit.exit_code == 0
        audit_files = list((root / "audit").glob("*.jsonl"))
        assert audit_files and '"would_deny": true' in audit_files[0].read_text()
        assert (
            run_argv(["--mode", "audit", "--root", str(root)], standing.encode("utf-8")).exit_code
            == 2
        )

        # off (DISARMED): outside=0 bypasses cleanly.
        disarm = root / "DISARMED"
        disarm.write_text("1\n")
        disarm.chmod(0o600)
        assert (
            run_argv(["--mode", "enforce", "--root", str(root)], outside.encode("utf-8")).exit_code
            == 0
        )
        disarm.unlink()

        # Unreachable resident warden inside DAISUGI_FENCED=1 fails closed (exit 2)!
        p_fenced = subprocess.run(
            [
                sys.executable,
                "-m",
                "opendaisugi.warden_client",
                "--mode",
                "enforce",
                "--root",
                str(root),
            ],
            input=inside,
            cwd=ws,
            env=_bare_env(home, **{FENCED_ENV: "1"}),
            capture_output=True,
            text=True,
            check=False,
        )
        assert p_fenced.returncode == 2, f"fenced unreachable warden must deny: {p_fenced.stderr}"

    def test_toggle_2_fence_on_vs_off_wiring(self, tmp_path: Path) -> None:
        home = tmp_path / "home"
        ws = home / "work"
        root = home / ".opendaisugi" / "warden"
        ws.mkdir(parents=True)
        inp = {
            "harness": "claude",
            "workspace": str(ws),
            "home": str(home),
            "other_homes": [],
            "tmpdir": str(tmp_path / "tmp"),
            "env": {"HOME": str(home)},
            "path_dirs": ["/usr/bin", "/bin"],
            "exe_dirs": [],
            "warden_root": str(root),
            "envelope": {"file_read": [f"{ws}/**"], "file_write": [f"{ws}/**"]},
            "allow": [],
            "workdirs": [],
            "sockets": [],
            "real": {},
            "never_extra": [],
            "state_extra": [],
        }
        plan_out = daisugi_fence.plan(inp)
        assert plan_out["refusals"] == []
        sb_args = daisugi_fence.sandbox(plan_out, inp)
        joined = " ".join(sb_args)
        assert "--unshare-user" in joined and "--cap-drop ALL" in joined
        assert f"{ws}/.claude" in joined and f"{ws}/.codex" in joined and f"{ws}/.gemini" in joined

    @pytest.mark.asyncio
    async def test_toggle_3_router_rules_switchyard_knn_off(
        self, tmp_path: Path, fake_upstream: MultiWireFakeServer
    ) -> None:
        # 1. rules: easy prompt downgraded, hard prompt stays frontier.
        fake_upstream.reset()
        r_rules = Router(cheap_model="claude-haiku-4-5", routing_mode="rules")
        easy = r_rules.prepare(
            {"model": "claude-opus-4-6", "messages": [{"role": "user", "content": "say hi"}]}
        )
        hard = r_rules.prepare(
            {
                "model": "claude-opus-4-6",
                "messages": [
                    {
                        "role": "user",
                        "content": "architect a distributed consensus algorithm and prove safety",
                    }
                ],
            }
        )
        assert (
            easy.decision.downgraded is True and easy.outbound_body["model"] == "claude-haiku-4-5"
        )
        assert (
            hard.decision.downgraded is False and hard.outbound_body["model"] == "claude-opus-4-6"
        )

        # 2. switchyard (external): TOML render + selected-model header metering.
        toml_text = render_switchyard_toml(
            SwitchyardTargets(
                capable_id="claude-opus-4-6",
                efficient_id="claude-haiku-4-5",
                efficient_client_format="anthropic_messages",
                efficient_base_url=fake_upstream.base_url,
                capable_base_url=fake_upstream.base_url,
                efficient_local=True,
            ),
            route_id="daisugi-route",
        )
        parsed = tomllib.loads(toml_text)
        assert parsed["schema_version"] == 1
        fake_upstream.switchyard_selected = "claude-haiku-4-5"
        j_sw = RouterJournal(path=tmp_path / "sw.jsonl")
        r_sw = Router(
            routing_mode="external",
            journal=j_sw,
            external=ExternalRouterConfig(
                route_id="daisugi-route",
                capable_target="claude-opus-4-6",
                efficient_target="claude-haiku-4-5",
            ),
        )
        app_sw = make_router_app(r_sw, upstream_base_url=fake_upstream.base_url)
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app_sw), base_url="http://router"
        ) as cl:
            resp = await cl.post(
                "/v1/messages",
                headers={"x-api-key": "k", "anthropic-version": "2023-06-01"},
                json={
                    "model": "claude-opus-4-6",
                    "max_tokens": 16,
                    "messages": [{"role": "user", "content": "hi"}],
                },
            )
        assert resp.status_code == 200
        assert fake_upstream.requests[-1]["body"]["model"] == "daisugi-route"

        # 3. knn: seeded outcome table routes to cheap model with good history.
        store = OutcomeStore(tmp_path / "knn.db")
        vec = [1.0, 0.0, 0.0, 0.0]
        for i in range(4):
            store.add(
                conversation=f"conv-{i}",
                ts=1000.0 + i,
                task_sha=task_sha256("summarize release notes"),
                embedder="unit-emb",
                vec=vec,
                model="claude-haiku-4-5",
                cost=0.001,
                latency_ms=100.0,
                outcome=GOOD,
                source="human",
            )
        r_knn = Router(
            cheap_model="claude-haiku-4-5",
            routing_mode="knn",
            knn=KnnRouter(store=store, embed=lambda _t: (vec, "unit-emb"), threshold=0.5),
        )
        p_knn = r_knn.prepare(
            {
                "model": "claude-opus-4-6",
                "messages": [{"role": "user", "content": "summarize release notes"}],
            }
        )
        assert p_knn.outbound_body["model"] == "claude-haiku-4-5"

        # 4. off: forwards requested model untouched.
        r_off = Router(routing_mode="off")
        p_off = r_off.prepare(
            {"model": "claude-opus-4-6", "messages": [{"role": "user", "content": "say hi"}]}
        )
        assert (
            p_off.decision.tier == "tier-off" and p_off.outbound_body["model"] == "claude-opus-4-6"
        )

    def test_toggle_4_allotment_cpu_arc_door_on_vs_off(
        self, tmp_path: Path, fake_upstream: MultiWireFakeServer
    ) -> None:
        """Exercises real Go allotment record door ON vs OFF via CLI subprocess."""
        go_bin = _find_go_daisugi()
        if go_bin is None:
            pytest.skip("Go daisugi binary not built")
        fake_upstream.reset()
        home = tmp_path / "home"
        data = home / ".opendaisugi"
        data.mkdir(parents=True)
        door_port = _free_port()
        (data / "config.yaml").write_text(
            "allotment:\n"
            "  mode: off\n"
            "  record_doors:\n"
            "    matrix:\n"
            f"      listen: 127.0.0.1:{door_port}\n"
            f"      upstream: {fake_upstream.base_url}\n"
        )
        proc = subprocess.Popen(
            [str(go_bin), "allotment", "door", "--record", "matrix"],
            cwd=home,
            env=_bare_env(home),
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        try:
            deadline = time.monotonic() + 10
            ready = False
            while time.monotonic() < deadline and proc.poll() is None:
                with (
                    contextlib.suppress(OSError),
                    socket.create_connection(("127.0.0.1", door_port), 0.2),
                ):
                    ready = True
                    break
                time.sleep(0.05)
            assert ready, f"allotment record door failed to bind port {door_port}"
            req = urllib.request.Request(
                f"http://127.0.0.1:{door_port}/v1/chat/completions",
                data=json.dumps(
                    {"model": "gpt-4o-mini", "messages": [{"role": "user", "content": "ping"}]}
                ).encode(),
                headers={"content-type": "application/json", "X-Allotment-Holder": "matrix-py"},
            )
            with urllib.request.urlopen(req, timeout=10) as resp:
                assert resp.status == 200
                assert "openai-json:gpt-4o-mini" in resp.read().decode()
        finally:
            proc.terminate()
            proc.wait(timeout=10)

        call_logs = list((data / "calls").glob("*.jsonl"))
        assert call_logs, "allotment door ON must record calls JSONL"
        assert "matrix-py" in call_logs[0].read_text()

        # Allotment OFF: direct request to upstream creates no new call log entries.
        before = len(call_logs[0].read_text().splitlines())
        req_off = urllib.request.Request(
            f"{fake_upstream.base_url}/v1/chat/completions",
            data=json.dumps(
                {"model": "gpt-4o-mini", "messages": [{"role": "user", "content": "off"}]}
            ).encode(),
            headers={"content-type": "application/json"},
        )
        with urllib.request.urlopen(req_off, timeout=10) as resp_off:
            assert resp_off.status == 200
        assert len(call_logs[0].read_text().splitlines()) == before

    def test_toggle_5_garden_pathways_on_vs_off(self, tmp_path: Path) -> None:
        ws = tmp_path / "work"
        ws.mkdir()
        store = PathwayStore(tmp_path / "pathways.db")
        pw_env = Envelope(
            generated_by="test",
            task="read workspace status",
            permissions=Permission(file_read=[f"{ws}/**"]),
        )
        plan = ActionPlan(
            task="read workspace status",
            source="matrix-test",
            steps=[FileReadStep(id="s1", path=str(ws / "status.txt"))],
        )
        pw = CompiledPathway(
            id="pw-matrix-1",
            task_description="read workspace status",
            task_embedding=[1.0, 0.0, 0.0, 0.0],
            envelope=pw_env,
            plan_template=plan,
            source_trace_ids=["tr-1"],
            distilled_at=time.time(),
            embedding_model="unit-test",
            embedding_model_version="3",
        )
        store.put(pw)

        # Garden ON: retrieves proved pathway and verifies inside caller's envelope ceiling.
        d_on = Daisugi(
            data_dir=tmp_path / "on", cache=False, pathway_store=store, answer_store=False
        )
        got = store.get("pw-matrix-1")
        assert got is not None and got.id == "pw-matrix-1"
        v_ok = d_on.verify(got.plan_template, pw_env)
        assert v_ok.ok is True
        # Narrower caller envelope MUST reject replaying a broader pathway (ceiling invariant!).
        narrow_env = Envelope(
            generated_by="test",
            task="narrow",
            permissions=Permission(file_read=[f"{ws}/sub/**"]),
        )
        assert d_on.verify(got.plan_template, narrow_env).ok is False

        # Garden OFF: pathway_store=False disables pathway storage cleanly.
        d_off = Daisugi(
            data_dir=tmp_path / "off", cache=False, pathway_store=False, answer_store=False
        )
        assert d_off._pathway_store is None and d_off._pathway_store_auto is False

    def test_toggle_6_coppice_on_source_unknown_invariants_vs_off_headless(
        self, tmp_path: Path
    ) -> None:
        # Coppice ON: explicit source enum, done restricted to process/headless,
        # blocked+warden requires Ask, unknown/out-of-enum rejected -> None.
        ev_w = PaneStateEvent(
            session_id="s1",
            harness="sprig",
            state="working",
            source="warden",
            ts=100.0,
            pane="w1:p1",
        )
        assert PaneStateEvent.from_json(ev_w.to_json()) == ev_w

        ev_b = PaneStateEvent(
            session_id="s1",
            harness="sprig",
            state="blocked",
            source="warden",
            ts=101.0,
            ask=Ask(id="a1", tool="Write", summary="write file", deadline=190.0),
        )
        assert ev_b.ask is not None

        with pytest.raises(ValueError, match="done"):
            PaneStateEvent(
                session_id="s1", harness="sprig", state="done", source="manifest", ts=102.0
            )
        with pytest.raises(ValueError, match="ask"):
            PaneStateEvent(
                session_id="s1", harness="sprig", state="blocked", source="warden", ts=102.0
            )

        # Malformed/out-of-enum state or source turns into None (never invents a guess).
        assert (
            _validated(
                {
                    "v": 1,
                    "session_id": "s1",
                    "harness": "sprig",
                    "state": "ready",
                    "source": "warden",
                    "ts": 1.0,
                }
            )
            is None
        )
        assert (
            _validated(
                {
                    "v": 1,
                    "session_id": "s1",
                    "harness": "sprig",
                    "state": "working",
                    "source": "guess",
                    "ts": 1.0,
                }
            )
            is None
        )
        assert _state_from_pane_row({"id": "w1:p1", "harness": "sprig"}) is None

        # Coppice OFF (headless): autostart=False reports unavailable without spawning daemon.
        missing_sock = tmp_path / "no-coppice.sock"
        backend = CoppiceBackend(
            sock_path=missing_sock, data_dir=tmp_path / "coppice-data", autostart=False
        )
        assert backend.available() is False


# ===========================================================================
# ORTHOGONAL CROSS-AXIS COMPOSITION GRID
# ===========================================================================


@pytest.mark.parametrize(
    ("wire", "memory", "warden_mode", "router_mode"),
    [
        ("openai", "none", "enforce", "rules"),
        ("openai", "pando-chat", "audit", "off"),
        ("openai", "pando-corpus", "off", "rules"),
        ("anthropic", "none", "enforce", "rules"),
        ("anthropic", "pando-chat", "enforce", "switchyard"),
        ("llama-server", "pando-corpus", "audit", "rules"),
        ("agy", "none", "enforce", "off"),
        ("agy", "pando-chat", "off", "off"),
    ],
)
@pytest.mark.asyncio
async def test_orthogonal_cross_axis_matrix(
    tmp_path: Path,
    sprig_binary: Path,
    fake_upstream: MultiWireFakeServer,
    wire: str,
    memory: str,
    warden_mode: str,
    router_mode: str,
) -> None:
    """End-to-end orthogonal cells combining wire x memory x warden x router."""
    fake_upstream.reset()
    home = tmp_path / "home"
    ws = home / "work"
    ws.mkdir(parents=True)
    ok_file = ws / "ok.txt"
    ok_file.write_text("matrix-cell-ok\n")
    data_home = home / ".opendaisugi"
    root = data_home / "warden"
    _seed_workspace_envelope(root, ws)

    # 1. Configure memory store.
    pando_arg = "none"
    if memory == "pando-chat":
        _seed_pando_store_files(data_home, "mchat", "chat")
        pando_arg = "mchat"
    elif memory == "pando-corpus":
        _seed_pando_store_files(data_home, "mcorpus", "corpus")
        pando_arg = "mcorpus"

    # 2. Verify router pipeline mode on the configured wire.
    if router_mode == "switchyard":
        fake_upstream.switchyard_selected = "claude-haiku-4-5"
        r = Router(
            routing_mode="external",
            external=ExternalRouterConfig("daisugi-route", "claude-opus-4-6", "claude-haiku-4-5"),
        )
    else:
        r = Router(
            cheap_model="claude-haiku-4-5",
            local_model="llama-3.2-3b" if wire == "llama-server" else None,
            routing_mode=router_mode,
        )

    if wire == "llama-server":
        fake_upstream.llama_mode = True
    app = make_router_app(
        r,
        upstream_base_url=fake_upstream.base_url,
        upstream_kind="anthropic-compatible" if wire == "llama-server" else "anthropic",
        openai_router=Router(routing_mode=router_mode if router_mode != "switchyard" else "off"),
        openai_upstream_base_url=fake_upstream.base_url,
    )
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="http://router"
    ) as cl:
        if wire in ("openai", "llama-server"):
            rr = await cl.post(
                "/v1/chat/completions",
                json={"model": "gpt-4o", "messages": [{"role": "user", "content": "hi"}]},
            )
            assert rr.status_code == 200
        elif wire == "anthropic":
            rr = await cl.post(
                "/v1/messages",
                headers={"x-api-key": "k", "anthropic-version": "2023-06-01"},
                json={
                    "model": "claude-opus-4-6",
                    "max_tokens": 16,
                    "messages": [{"role": "user", "content": "hi"}],
                },
            )
            assert rr.status_code == 200

    # 3. Verify warden toggle + sprig harness execution for this cell.
    extra_bins: list[Path] = []
    if wire == "agy":
        agy_dir = tmp_path / "agy-bin"
        agy_dir.mkdir()
        _write_mock_agy(agy_dir / "agy", str(ok_file))
        extra_bins.append(agy_dir)
        argv = [
            str(sprig_binary),
            "--wire",
            "agy",
            "--model",
            "gemini-2.5-flash",
            "--pando-store",
            pando_arg,
        ]
    elif wire == "anthropic":
        key_path = tmp_path / "k.txt"
        key_path.write_text("sk-ant-matrix")
        argv = [
            str(sprig_binary),
            "--wire",
            "anthropic",
            "--base-url",
            fake_upstream.base_url,
            "--model",
            "claude-haiku-4-5",
            "--pando-store",
            pando_arg,
        ]
    else:
        argv = [
            str(sprig_binary),
            "--wire",
            "openai",
            "--base-url",
            fake_upstream.base_url + "/v1",
            "--model",
            "llama-3.2-3b" if wire == "llama-server" else "gpt-4o-mini",
            "--pando-store",
            pando_arg,
        ]

    if warden_mode == "off":
        argv.append("--warden=false")
    else:
        wcmd = f"{shlex.quote(sys.executable)} -m opendaisugi.warden --mode {warden_mode} --root {shlex.quote(str(root))}"
        argv.extend(["--warden-cmd", wcmd])
    argv.append("orthogonal matrix run")

    env = _bare_env(home, extra_bin=extra_bins)
    if wire == "anthropic":
        env["ANTHROPIC_API_KEY"] = "sk-ant-matrix"
    res = subprocess.run(
        argv, cwd=ws, env=env, capture_output=True, text=True, timeout=30, check=False
    )
    assert res.returncode == 0, (
        f"cell ({wire},{memory},{warden_mode},{router_mode}) failed: {res.stderr}"
    )
