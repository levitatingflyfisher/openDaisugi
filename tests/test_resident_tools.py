"""The resident MCP service's tools for a fenced pane (the oracle's half).

The transport is the Go binary's (``daisugi mcp serve --resident``); what a
header caller's tools do is checked here as in clients/go/internal/cli/
mcpresident_test.go: run_plan runs each step in a child under
``daisugi fence --plan-from``, one run per pane, the trace carries the
fenced origin; spawn and a path outside the pane's fence are refused.
"""

from __future__ import annotations

import asyncio
import json
import os
import threading

import pytest

from opendaisugi.resident import (
    ONE_RUN_REASON,
    SPAWN_REFUSAL,
    HeaderError,
    PaneRuns,
    fenced_argv,
    parse_header,
)

pytest.importorskip("mcp")


def _plan_file(tmp_path, ws, mode=0o600, **over):
    pf = {
        "v": 1,
        "input": {"workspace": str(ws)},
        "plan": {"rules": [{"path": str(ws), "mode": "rw"}, {"path": "/usr", "mode": "ro"}]},
        "argv": ["claude"],
        "environ": ["HOME=/home/user"],
        "workspace": str(ws),
        "sandbox": False,
    }
    pf.update(over)
    p = tmp_path / f"plan-{len(list(tmp_path.iterdir()))}.json"
    p.write_text(json.dumps(pf))
    os.chmod(p, mode)
    return p


def _header(plan, ws, pane="lead-1", **over):
    h = {"v": 1, "pane": pane, "plan": str(plan), "workspace": str(ws)}
    h.update(over)
    return json.dumps(h)


def test_a_good_header_names_the_pane_and_its_plan(tmp_path):
    ws = tmp_path / "ws"
    ws.mkdir()
    plan = _plan_file(tmp_path, ws)
    c = parse_header(_header(plan, ws))
    assert (c.pane, c.plan_path, c.workspace) == ("lead-1", str(plan), str(ws))
    assert c.origin() == {"fenced": True, "pane": "lead-1"}


def test_a_bad_header_or_plan_file_is_refused(tmp_path):
    ws = tmp_path / "ws"
    ws.mkdir()
    good = _plan_file(tmp_path, ws)
    link = tmp_path / "link.json"
    link.symlink_to(good)
    cases = {
        "not json": "hello",
        "version 2": _header(good, ws, v=2),
        "no pane": _header(good, ws, pane=""),
        "a control char in the pane": _header(good, ws, pane="a\x07b"),
        "an extra key": _header(good, ws, x=1),
        "relative plan": _header("plan.json", ws),
        "relative workspace": _header(good, "ws"),
        "missing plan": _header(tmp_path / "none.json", ws),
        "plan 0644": _header(_plan_file(tmp_path, ws, 0o644), ws),
        "plan a symlink": _header(link, ws),
        "plan version 2": _header(_plan_file(tmp_path, ws, v=2), ws),
        "plan with refusals": _header(
            _plan_file(tmp_path, ws, plan={"rules": [], "refusals": ["x"]}), ws
        ),
        "plan with an extra key": _header(_plan_file(tmp_path, ws, extra=1), ws),
    }
    for name, line in cases.items():
        with pytest.raises(HeaderError):
            parse_header(line)
            pytest.fail(name)


def _server(tmp_path, caller, runner, runs=None):
    from opendaisugi import Daisugi
    from opendaisugi.mcp_server import build_server

    d = Daisugi(data_dir=tmp_path / "data")
    return build_server(d, caller=caller, runner=runner, runs=runs or PaneRuns()), d


def _call(server, name, args):
    return asyncio.run(server.call_tool(name, args))


ECHO_PLAN = {
    "source": "s",
    "task": "t",
    "steps": [{"id": "a", "type": "shell", "command": "echo hi"}],
}
ECHO_ENV = {
    "generated_by": "g",
    "task": "t",
    "permissions": {"shell": True, "shell_allowlist": ["echo"]},
}
ANSWER = json.dumps(
    {
        "rc": 0,
        "stdout": "hi\n",
        "duration_ms": 1.5,
        "timed_out": False,
        "model": None,
        "tokens": None,
        "cost_usd": None,
        "reversibility": None,
        "reversal": None,
    }
).encode()


def _caller(tmp_path):
    ws = tmp_path / "ws"
    ws.mkdir(exist_ok=True)
    return parse_header(_header(_plan_file(tmp_path, ws), ws)), ws


def _structured(result):
    # FastMCP's call_tool: (content, structured) for a tool with a return type.
    return result[1] if isinstance(result, tuple) else result


def test_a_fenced_panes_run_plan_runs_each_step_under_its_fence(tmp_path):
    caller, ws = _caller(tmp_path)
    calls = []

    def spy(argv, cwd, stdin, timeout_s, max_out):
        calls.append((argv, cwd, json.loads(stdin)))
        return ANSWER

    server, d = _server(tmp_path, caller, spy)
    out = _structured(
        _call(server, "run_plan", {"plan": ECHO_PLAN, "envelope": ECHO_ENV, "dry_run": True})
    )
    assert out["status"] == "succeeded"
    assert len(calls) == 1
    argv, cwd, req = calls[0]
    assert argv == fenced_argv("daisugi", caller.plan_path)
    assert argv[1:5] == ["fence", "--plan-from", caller.plan_path, "--"]
    assert cwd == str(ws)
    assert req["kind"] == "shell" and req["dry_run"] is True and req["step"]["command"] == "echo hi"
    # The service wrote the trace, with the fenced origin.
    (row,) = d.journal.list_recent(limit=5)
    assert d.journal.load_trace(row.id).origin == {"fenced": True, "pane": "lead-1"}


def test_a_pane_runs_one_run_plan_at_a_time(tmp_path):
    caller, _ = _caller(tmp_path)
    runs = PaneRuns()
    assert runs.start("lead-1")  # a run of this pane is in progress
    server, _ = _server(tmp_path, caller, lambda *a: ANSWER, runs)
    from mcp.server.fastmcp.exceptions import ToolError

    with pytest.raises(ToolError, match=ONE_RUN_REASON):
        _call(server, "run_plan", {"plan": ECHO_PLAN, "envelope": ECHO_ENV, "dry_run": True})
    # Another pane is not held up.
    assert runs.start("lead-2")
    runs.end("lead-2")
    runs.end("lead-1")
    out = _structured(
        _call(server, "run_plan", {"plan": ECHO_PLAN, "envelope": ECHO_ENV, "dry_run": True})
    )
    assert out["status"] == "succeeded"
    assert runs.start("lead-1")  # the run's end freed the pane


def test_one_run_per_pane_holds_across_threads():
    runs = PaneRuns()
    got = []
    barrier = threading.Barrier(8)

    def go():
        barrier.wait()
        got.append(runs.start("p"))

    ts = [threading.Thread(target=go) for _ in range(8)]
    for t in ts:
        t.start()
    for t in ts:
        t.join()
    assert got.count(True) == 1


def test_a_fenced_pane_is_not_served_spawn_or_a_path_outside_its_fence(tmp_path):
    caller, ws = _caller(tmp_path)
    server, _ = _server(tmp_path, caller, lambda *a: ANSWER)
    from mcp.server.fastmcp.exceptions import ToolError

    with pytest.raises(ToolError, match=SPAWN_REFUSAL):
        _call(server, "spawn", {"path": "/etc/hostname", "question": "q"})

    def step(path):
        env = dict(
            ECHO_ENV, postconditions=[{"type": "file_exists", "path": path, "enforce": True}]
        )
        return {"step": {"id": "a", "type": "shell", "command": "ls"}, "envelope": env}

    with pytest.raises(ToolError, match="does not let it read"):
        _call(server, "verify_completed_step", step("/etc/hostname"))
    out = _structured(_call(server, "verify_completed_step", step(str(ws / "x"))))
    assert out["violations"]  # inside the fence: checked, and x does not exist


def test_an_unfenced_caller_is_unchanged(tmp_path):
    server, d = _server(
        tmp_path, None, lambda *a: pytest.fail("no fenced child for an unfenced caller")
    )
    out = _structured(
        _call(server, "run_plan", {"plan": ECHO_PLAN, "envelope": ECHO_ENV, "dry_run": True})
    )
    assert out["status"] == "succeeded"
    (row,) = d.journal.list_recent(limit=5)
    assert d.journal.load_trace(row.id).origin is None
