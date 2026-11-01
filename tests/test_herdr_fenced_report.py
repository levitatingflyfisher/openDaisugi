"""A fenced hook's herdr report goes through the resident warden.

Inside ``daisugi fence`` the Landlock ruleset keeps herdr's socket out of
reach, so a Stop or Notification hook cannot run ``herdr pane report-agent``
itself. It sends the resident warden one narrow request instead:
``{"v": 1, "herdr_report": {"pane", "agent", "state"}}``. The resident
warden runs outside the fence and sends the report, but only to the herdr
pane the caller's fence run started in: ``daisugi fence`` records that pane,
outside the fence, beside the workspace it binds.
"""

from __future__ import annotations

import base64
import json
import os
import socket
import threading
from pathlib import Path

import pytest

from opendaisugi import fence_runs
from opendaisugi._state_report import report_state
from opendaisugi.warden import register_envelope, starter_envelope
from opendaisugi.warden_server import SOCK_NAME, serve

FAKE_HERDR = '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HERDR_LOG"\n'


@pytest.fixture
def fake_herdr(tmp_path: Path, monkeypatch) -> Path:
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    herdr = bin_dir / "herdr"
    herdr.write_text(FAKE_HERDR)
    herdr.chmod(0o755)
    log = tmp_path / "herdr.log"
    monkeypatch.setenv("PATH", f"{bin_dir}:{os.environ.get('PATH', '/usr/bin:/bin')}")
    monkeypatch.setenv("HERDR_LOG", str(log))
    return log


def _lines(log: Path) -> list[str]:
    return log.read_text().splitlines() if log.exists() else []


@pytest.fixture
def root(tmp_path: Path) -> Path:
    r = tmp_path / "data" / "warden"
    register_envelope(starter_envelope(tmp_path), root=r)
    return r


@pytest.fixture
def server(root: Path, fake_herdr: Path):
    ready, stop = threading.Event(), threading.Event()
    t = threading.Thread(
        target=serve, args=(root,), kwargs={"ready": ready, "stop": stop}, daemon=True
    )
    t.start()
    assert ready.wait(5), "server did not start"
    yield root / SOCK_NAME
    stop.set()
    t.join(5)


def _send(sock: Path, body: object) -> dict:
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
        s.settimeout(30)
        s.connect(str(sock))
        s.sendall(json.dumps(body).encode() + b"\n")
        buf = b""
        while not buf.endswith(b"\n"):
            chunk = s.recv(65536)
            assert chunk, "no reply"
            buf += chunk
    return json.loads(buf)


def _req(pane: str = "w1:p1", agent: str = "claude-code", state: str = "idle") -> dict:
    return {"v": 1, "herdr_report": {"pane": pane, "agent": agent, "state": state}}


# -- the fence run record --------------------------------------------------


def test_a_fence_run_records_its_herdr_pane(tmp_path: Path):
    root = tmp_path / "warden"
    fence_runs.register(root, os.getppid(), str(tmp_path), herdr_pane="w1:p1")
    assert fence_runs.bound_herdr_pane(root, os.getpid()) == "w1:p1"
    # A run with no herdr pane binds none.
    fence_runs.register(root, os.getppid(), str(tmp_path))
    assert fence_runs.bound_herdr_pane(root, os.getpid()) is None
    assert fence_runs.bound_herdr_pane(root, None) is None


def test_a_stale_fence_run_binds_no_herdr_pane(tmp_path: Path):
    root = tmp_path / "warden"
    fence_runs.register(root, os.getpid(), str(tmp_path), herdr_pane="w1:p1")
    f = root / "fence-runs" / f"{os.getpid()}.json"
    rec = json.loads(f.read_text())
    rec["start"] = "1"
    f.write_text(json.dumps(rec))
    assert fence_runs.bound_herdr_pane(root, os.getpid()) is None


# -- the resident warden ---------------------------------------------------


def test_the_resident_warden_reports_to_the_callers_bound_pane(
    root: Path, server: Path, fake_herdr: Path, tmp_path: Path
):
    fence_runs.register(root, os.getpid(), str(tmp_path), herdr_pane="w1:p1")
    for state in ("working", "blocked", "idle"):
        reply = _send(server, _req(state=state))
        assert reply == {"v": 1, "stdout": "", "stderr": "", "exit_code": 0}
    assert _lines(fake_herdr) == [
        f"pane report-agent w1:p1 --source daisugi --agent claude-code --state {s}"
        for s in ("working", "blocked", "idle")
    ]


def test_another_pane_is_refused(root: Path, server: Path, fake_herdr: Path, tmp_path: Path):
    fence_runs.register(root, os.getpid(), str(tmp_path), herdr_pane="w1:p1")
    reply = _send(server, _req(pane="w1:p2"))
    assert reply["exit_code"] == 1
    assert "herdr pane the caller's fence run started in" in reply["stderr"]
    assert _lines(fake_herdr) == []


def test_a_caller_under_no_fence_run_is_refused(server: Path, fake_herdr: Path):
    reply = _send(server, _req())
    assert reply["exit_code"] == 1
    assert "herdr pane the caller's fence run started in" in reply["stderr"]
    assert _lines(fake_herdr) == []


@pytest.mark.parametrize(
    "body",
    [
        {"v": 1, "herdr_report": {"pane": "w1:p1", "agent": "claude-code"}},
        {"v": 1, "herdr_report": {**_req()["herdr_report"], "source": "other"}},
        {**_req(), "argv": ["--mode", "enforce"]},
        {**_req(), "herdr_pane": "w1:p1"},
        {"v": 2, "herdr_report": _req()["herdr_report"]},
        {"v": 1.0, "herdr_report": _req()["herdr_report"]},
        {"v": True, "herdr_report": _req()["herdr_report"]},
        {"herdr_report": _req()["herdr_report"]},
        {"v": 1, "herdr_report": "w1:p1"},
        _req(state="done"),
        _req(state="unknown"),
        _req(agent="claude-code --state idle"),
        _req(agent="sh"),
        _req(pane="-w1:p1"),
        _req(pane="w1:p1 x"),
        {"v": 1, "herdr_report": {"pane": 1, "agent": "claude-code", "state": "idle"}},
    ],
)
def test_any_other_shape_is_refused_and_runs_nothing(
    root: Path, server: Path, fake_herdr: Path, tmp_path: Path, body: dict
):
    fence_runs.register(root, os.getpid(), str(tmp_path), herdr_pane="w1:p1")
    reply = _send(server, body)
    assert reply["exit_code"] == 1, reply
    assert reply["stderr"].startswith("daisugi herdr report: "), reply
    assert _lines(fake_herdr) == []


# -- the fenced hook's side ------------------------------------------------


def _event(state: str = "idle") -> str:
    return json.dumps(
        {
            "v": 1,
            "ts": 1.0,
            "session_id": "s",
            "harness": "claude-code",
            "state": state,
            "source": "headless",
        }
    )


def test_a_fenced_hook_reports_through_the_resident_warden(
    root: Path, server: Path, fake_herdr: Path, tmp_path: Path
):
    fence_runs.register(root, os.getpid(), str(tmp_path), herdr_pane="w1:p1")
    env = {
        "PATH": "/nonexistent",  # herdr is not reachable from here
        "OPENDAISUGI_HOME": str(root.parent),
        "HERDR_PANE_ID": "w1:p1",
        "DAISUGI_FENCED": "1",
    }
    assert report_state(_event("blocked"), env=env) == "herdr"
    assert _lines(fake_herdr) == [
        "pane report-agent w1:p1 --source daisugi --agent claude-code --state blocked"
    ]


def test_a_fenced_hook_with_no_resident_warden_reports_nothing(tmp_path: Path, fake_herdr: Path):
    env = {
        "PATH": os.environ["PATH"],
        "OPENDAISUGI_HOME": str(tmp_path / "data"),
        "HERDR_PANE_ID": "w1:p1",
        "DAISUGI_FENCED": "1",
    }
    # The fenced hook never runs herdr itself, even when herdr is on PATH.
    assert report_state(_event(), env=env) == "none"
    assert _lines(fake_herdr) == []


def test_an_unfenced_hook_still_runs_herdr_itself(tmp_path: Path, fake_herdr: Path):
    env = {
        "PATH": os.environ["PATH"],
        "HERDR_LOG": str(fake_herdr),
        "OPENDAISUGI_HOME": str(tmp_path / "data"),
        "HERDR_PANE_ID": "w1:p1",
    }
    assert report_state(_event("working"), env=env, budget_s=2.0) == "herdr"
    assert _lines(fake_herdr) == [
        "pane report-agent w1:p1 --source daisugi --agent claude-code --state working"
    ]


# -- the warden's own facts for a fenced caller ------------------------------

PAYLOAD = json.dumps(
    {"session_id": "s1", "tool_name": "Read", "tool_input": {"file_path": "README.md"}}
)


def _check(sock: Path, claim: str | None) -> dict:
    body: dict = {
        "v": 1,
        "argv": ["--mode", "enforce", "--format", "claude"],
        "stdin_b64": base64.b64encode(PAYLOAD.encode()).decode(),
    }
    if claim is not None:
        body["herdr_pane"] = claim
    return _send(sock, body)


def _hook_report(sock: Path, claim: str | None) -> dict:
    body: dict = {
        "v": 1,
        "argv": ["hook", "report"],
        "stdin_b64": base64.b64encode(_event("blocked").encode()).decode(),
    }
    if claim is not None:
        body["herdr_pane"] = claim
    return _send(sock, body)


def _wait_lines(log: Path, n: int) -> list[str]:
    import time

    deadline = time.monotonic() + 3
    while len(_lines(log)) < n and time.monotonic() < deadline:
        time.sleep(0.01)
    time.sleep(0.2)  # a report to a second pane would land by now
    return _lines(log)


@pytest.mark.parametrize("claim", ["w1:p2", "w1:p1", None])
def test_a_fenced_callers_warden_facts_go_only_to_its_bound_pane(
    root: Path, server: Path, fake_herdr: Path, tmp_path: Path, claim: str | None
):
    fence_runs.register(root, os.getpid(), str(tmp_path), herdr_pane="w1:p1")
    reply = _check(server, claim)
    assert reply["exit_code"] in (0, 2), reply
    lines = _wait_lines(fake_herdr, 1)
    assert lines, "no herdr fact reached the bound pane"
    assert all(line.startswith("pane report-agent w1:p1 ") for line in lines), lines


def test_a_fenced_caller_with_no_bound_pane_sends_no_warden_facts(
    root: Path, server: Path, fake_herdr: Path, tmp_path: Path
):
    fence_runs.register(root, os.getpid(), str(tmp_path))
    reply = _check(server, "w1:p2")
    assert reply["exit_code"] in (0, 2), reply
    assert _wait_lines(fake_herdr, 1) == []


@pytest.mark.parametrize("claim", ["w1:p2", None])
def test_a_fenced_callers_hook_report_goes_only_to_its_bound_pane(
    root: Path, server: Path, fake_herdr: Path, tmp_path: Path, claim: str | None
):
    fence_runs.register(root, os.getpid(), str(tmp_path), herdr_pane="w1:p1")
    reply = _hook_report(server, claim)
    assert reply == {"v": 1, "stdout": "", "stderr": "", "exit_code": 0}
    assert _wait_lines(fake_herdr, 1) == [
        "pane report-agent w1:p1 --source daisugi --agent claude-code --state blocked"
    ]


def test_an_unfenced_callers_warden_facts_still_follow_its_claim(server: Path, fake_herdr: Path):
    reply = _check(server, "w1:p2")
    assert reply["exit_code"] in (0, 2), reply
    lines = _wait_lines(fake_herdr, 1)
    assert lines and all(line.startswith("pane report-agent w1:p2 ") for line in lines), lines
