"""PandoR2 in pi: the extension in src/opendaisugi/harness_pi/pando/index.ts.

A fake `daisugi` on PATH records each call (its argv, stdin, cwd and the
branch marker it got) and prints a view for `pando context`. The real
hook's handling of the Turn event is tested in Go (clients/go/pando/
turn_test.go) and Rust; these tests pin what the extension sends.
"""

from __future__ import annotations

import json
import os
import subprocess
from pathlib import Path

import pytest

from tests.harness_pi._node_check import node_status

HERE = Path(__file__).parent
_ok, _reason = node_status()
_NODE = pytest.mark.skipif(not _ok, reason=_reason)

FAKE = """#!/usr/bin/env python3
import json, os, sys
rec = {"argv": sys.argv[1:], "stdin": sys.stdin.read(), "cwd": os.getcwd(),
       "branch": os.environ.get("DAISUGI_PANDO_BRANCH", "")}
with open(os.environ["FAKE_LOG"], "a") as f:
    f.write(json.dumps(rec) + "\\n")
if sys.argv[1:3] == ["pando", "context"] and os.environ.get("FAKE_VIEW"):
    print(os.environ["FAKE_VIEW"])
sys.exit(int(os.environ.get("FAKE_EXIT", "0")))
"""


def _fake_bin(tmp: Path) -> Path:
    d = tmp / "bin"
    d.mkdir()
    p = d / "daisugi"
    p.write_text(FAKE)
    p.chmod(0o755)
    return d


def _run(
    tmp: Path, events: list, *, view: str = "", extra_env: dict | None = None, exit_code: int = 0
):
    bindir = _fake_bin(tmp)
    log = tmp / "calls.jsonl"
    cwd = tmp / "proj"
    cwd.mkdir(exist_ok=True)
    script = {"cwd": str(cwd), "session_id": "sess-1", "events": events}
    env = {
        "PATH": f"{bindir}:{os.environ.get('PATH', '/usr/bin:/bin')}",
        "HOME": str(tmp),
        "FAKE_LOG": str(log),
        "FAKE_VIEW": view,
        "FAKE_EXIT": str(exit_code),
        **(extra_env or {}),
    }
    r = subprocess.run(
        ["node", "--experimental-strip-types", str(HERE / "run_pando.mjs"), json.dumps(script)],
        cwd=HERE,
        env=env,
        capture_output=True,
        text=True,
        timeout=30,
    )
    assert r.returncode == 0, r.stderr
    out = json.loads(r.stdout.strip().splitlines()[-1])
    calls = [json.loads(line) for line in log.read_text().splitlines()] if log.exists() else []
    return out, calls, cwd


USER = {"role": "user", "content": "fix the reader", "timestamp": 1000}
REPLY = {
    "role": "assistant",
    "content": [
        {"type": "thinking", "thinking": "hmm"},
        {"type": "text", "text": "Fixed it."},
        {"type": "toolCall", "id": "t1", "name": "bash", "arguments": {}},
        {"type": "text", "text": "<pando-line>Fixed the page count.</pando-line>"},
    ],
    "stopReason": "stop",
    "timestamp": 2000,
}
TOOL = {"role": "toolResult", "content": [{"type": "text", "text": "ok"}], "timestamp": 1500}


@_NODE
def test_it_registers_pando_serve_as_a_direct_mcp_server(tmp_path):
    out, calls, _ = _run(tmp_path, [])
    srv = out["servers"]["pando"]
    assert srv["command"] == "daisugi" and srv["args"] == ["pando", "serve"]
    assert srv["exposure"] == "direct"
    assert out["handlers"] == ["agent_end", "before_agent_start", "session_start"]
    assert calls == []


@_NODE
def test_agent_end_sends_the_turn_to_the_hook(tmp_path):
    _, calls, cwd = _run(
        tmp_path,
        [["agent_end", {"messages": [USER, TOOL, REPLY]}]],
        extra_env={"DAISUGI_PANDO_BRANCH": "trefoil"},
    )
    assert len(calls) == 1
    c = calls[0]
    assert c["argv"] == ["pando", "hook"]
    assert c["cwd"] == str(cwd)
    assert c["branch"] == "trefoil"  # pi's own env reaches the hook
    ev = json.loads(c["stdin"])
    assert ev["hook_event_name"] == "Turn" and ev["harness"] == "pi"
    assert ev["session_id"] == "sess-1" and ev["cwd"] == str(cwd)
    assert ev["messages"] == [
        {"role": "user", "text": "fix the reader", "at_ms": 1000},
        {
            "role": "assistant",
            "text": "Fixed it.\n<pando-line>Fixed the page count.</pando-line>",
            "at_ms": 2000,
        },
    ]


@_NODE
def test_a_run_with_no_words_calls_nothing(tmp_path):
    empty = {
        "role": "assistant",
        "content": [{"type": "toolCall", "id": "t", "name": "bash", "arguments": {}}],
        "stopReason": "toolUse",
        "timestamp": 5,
    }
    _, calls, _ = _run(tmp_path, [["agent_end", {"messages": [TOOL, empty]}], ["agent_end", {}]])
    assert calls == []


@_NODE
def test_a_new_session_gets_the_view_once(tmp_path):
    out, calls, cwd = _run(
        tmp_path,
        [
            ["session_start", {"reason": "startup"}],
            ["before_agent_start", {}],
            ["before_agent_start", {}],
        ],
        view="0+4|the reader work so far",
    )
    first, second = out["results"][1][1], out["results"][2][1]
    assert first == {
        "message": {
            "customType": "pando-context",
            "content": "0+4|the reader work so far",
            "display": False,
        }
    }
    assert second is None
    assert [c["argv"] for c in calls] == [["pando", "context"]]
    assert calls[0]["cwd"] == str(cwd)


@_NODE
@pytest.mark.parametrize("reason", ["resume", "fork", "reload"])
def test_a_resumed_session_does_not_get_the_view_again(tmp_path, reason):
    out, calls, _ = _run(
        tmp_path, [["session_start", {"reason": reason}], ["before_agent_start", {}]], view="x"
    )
    assert out["results"][1][1] is None
    assert calls == []


@_NODE
def test_an_empty_view_adds_nothing(tmp_path):
    out, _, _ = _run(
        tmp_path, [["session_start", {"reason": "new"}], ["before_agent_start", {}]], view=""
    )
    assert out["results"][1][1] is None


@_NODE
def test_a_failed_call_is_no_view_and_never_breaks_pi(tmp_path):
    out, calls, _ = _run(
        tmp_path,
        [
            ["session_start", {"reason": "new"}],
            ["before_agent_start", {}],
            ["agent_end", {"messages": [USER]}],
        ],
        view="v",
        exit_code=1,
    )
    assert out["results"][1][1] is None
    assert [c["argv"] for c in calls] == [["pando", "context"], ["pando", "hook"]]


@_NODE
def test_no_daisugi_on_path_never_breaks_pi(tmp_path):
    script = {
        "cwd": str(tmp_path),
        "session_id": "s",
        "events": [
            ["session_start", {"reason": "startup"}],
            ["before_agent_start", {}],
            ["agent_end", {"messages": [USER]}],
        ],
    }
    r = subprocess.run(
        ["node", "--experimental-strip-types", str(HERE / "run_pando.mjs"), json.dumps(script)],
        cwd=HERE,
        env={"PATH": _node_only_path(), "HOME": str(tmp_path)},
        capture_output=True,
        text=True,
        timeout=30,
    )
    assert r.returncode == 0, r.stderr
    assert json.loads(r.stdout.strip().splitlines()[-1])["results"][1][1] is None


def _node_only_path() -> str:
    """A PATH with node on it and no daisugi."""
    import shutil

    node = shutil.which("node")
    assert node
    d = Path(node).resolve().parent
    assert not (d / "daisugi").exists()
    return str(d)
