"""Binding context parameters at run time (Corelead's plan, step 3).

A lifted pathway holds {workspace}, {lead}, {date} and the like. Before it
is reused, they are bound from the caller's own context, never from the
request: a fenced caller (the resident service's header caller) from
coppice's live pane record and its plan file; an unfenced caller
(orchestrate in its own process) from its own cwd, COPPICE_PANE_LABEL and
the password-database home. {date} is today. A parameter that cannot be
bound means no reuse: plan fresh, no error. The bound plan is then verified
against the caller's own envelope, as today.
"""

from __future__ import annotations

import sqlite3
from datetime import date, datetime, timedelta, timezone
from pathlib import Path

import numpy as np
import pytest

from opendaisugi.context_params import bind_pathway, caller_context
from opendaisugi.journal import Journal
from opendaisugi.models import (
    ActionPlan,
    Envelope,
    FileReadStep,
    FileWriteStep,
    Permission,
    VerificationResult,
)

HOME = "/home/u"
TODAY = date.today().strftime("%Y-%m-%d")


@pytest.fixture(autouse=True)
def _home(monkeypatch):
    monkeypatch.setenv("HOME", "/not/the/home")
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: HOME)


@pytest.fixture
def local(monkeypatch):
    import opendaisugi.distiller as _dist

    monkeypatch.setattr(_dist, "_model_is_local", lambda model, data_dir=None: True)


def _ctx(ws: str, lead: str, d: str) -> dict[str, str]:
    return {
        "workspace": ws,
        "lead": lead,
        "venture": ws.split("/")[4],
        "lead_memory_dir": f"{HOME}/.claude/projects/-home-u-code-{lead}",
        "home": HOME,
        "date": d,
    }


def _seed_report(j: Journal, venture: str, lead: str, d: str, i: int, origin=None) -> str:
    ws = f"{HOME}/code/{venture}"
    task = f"write today's report {i}"
    out = f"{ws}/reports/{lead}-night-{d}.md"
    env = Envelope(
        generated_by="t",
        task=task,
        permissions=Permission(file_read=[f"{ws}/AGENTS.md"], file_write=[out]),
    )
    plan = ActionPlan(
        source="hook-capture",
        task=task,
        steps=[
            FileReadStep(id="s1", path=f"{ws}/AGENTS.md"),
            FileWriteStep(id="s2", path=out, content="", depends_on=["s1"]),
        ],
    )
    result = VerificationResult(
        ok=True, violations=[], warnings=[], envelope_id=env.id, plan_id=plan.id, duration_ms=0.1
    )
    tid = j.log(
        task=task,
        envelope=env,
        plan=plan,
        result=result,
        origin=origin,
        context=_ctx(ws, lead, d),
        # Days before now, never a fixed date: tend reads only the last 30
        # days, so a fixed date ages out of the window and the test breaks.
        created_at=(datetime.now(timezone.utc) - timedelta(days=10 - i)).strftime(
            "%Y-%m-%dT10:00:00Z"
        ),
    )
    with sqlite3.connect(j._db_path) as con:
        con.execute(
            "UPDATE traces SET run_id = ?, run_status = 'succeeded' WHERE id = ?",
            (f"run_{tid}", tid),
        )
    return tid


async def _lifted_store(dd: Path, origin=None):
    """Five runs of two leads' "write today's report", distilled: one
    lifted pathway."""
    from opendaisugi.distiller import Distiller
    from opendaisugi.pathway_store import PathwayStore

    j = Journal(data_dir=dd)
    runs = [
        ("alpha", "planner", "2026-11-11"),
        ("beta", "archivist", "2026-11-12"),
        ("alpha", "planner", "2026-11-13"),
        ("beta", "archivist", "2026-11-14"),
        ("alpha", "planner", "2026-11-15"),
    ]
    for i, (v, lead, d) in enumerate(runs, 1):
        _seed_report(j, v, lead, d, i, origin=origin if i == 2 else None)
    store = PathwayStore(dd / "pathways.db")
    d = Distiller(journal=j, pathway_store=store, model="m", min_traces=3, similarity_threshold=0.9)
    d._embed_tasks = lambda tasks: np.ones((len(tasks), 4))
    d._embed_plan_structures = lambda sigs: np.ones((len(sigs), 4))
    report = await d.tend()
    assert report.created == 1, report.warnings
    (row,) = store.list_all()
    return store, row


def _body(store, row):
    from opendaisugi.pathway_local import LOCAL_DB_NAME, LocalPathways

    return LocalPathways(Path(store._db_path).with_name(LOCAL_DB_NAME)).get(row.id)


def _writes(p) -> list[str]:
    return [s.path for s in p.plan_template.steps]


# Binding.


@pytest.mark.asyncio
async def test_two_workspaces_bind_the_same_pathway_to_their_own_paths(tmp_path, local):
    store, row = await _lifted_store(tmp_path / "data")
    body = _body(store, row)
    a = bind_pathway(body, _ctx(f"{HOME}/code/alpha", "planner", TODAY))
    b = bind_pathway(body, _ctx(f"{HOME}/code/beta", "archivist", TODAY))
    assert _writes(a) == [
        f"{HOME}/code/alpha/AGENTS.md",
        f"{HOME}/code/alpha/reports/planner-night-{TODAY}.md",
    ]
    assert _writes(b) == [
        f"{HOME}/code/beta/AGENTS.md",
        f"{HOME}/code/beta/reports/archivist-night-{TODAY}.md",
    ]
    assert b.envelope.permissions.file_write == [
        f"{HOME}/code/beta/reports/archivist-night-{TODAY}.md"
    ]
    # The body itself is untouched.
    assert _writes(body)[0] == "{workspace}/AGENTS.md"


@pytest.mark.asyncio
async def test_a_missing_lead_means_no_reuse(tmp_path, local):
    from opendaisugi.pathway_local import local_pathway

    store, row = await _lifted_store(tmp_path / "data")
    ctx = _ctx(f"{HOME}/code/alpha", "planner", TODAY)
    del ctx["lead"]
    assert bind_pathway(_body(store, row), ctx) is None
    assert local_pathway(store, row.id, context=ctx) is None
    full = _ctx(f"{HOME}/code/alpha", "planner", TODAY)
    assert local_pathway(store, row.id, context=full) is not None
    # With no context at all it stays refused (nothing binds it there).
    assert local_pathway(store, row.id) is None


@pytest.mark.asyncio
async def test_a_bound_path_outside_the_callers_envelope_fails_verify(tmp_path, local):
    from opendaisugi.verify import verify

    store, row = await _lifted_store(tmp_path / "data")
    bound = bind_pathway(_body(store, row), _ctx(f"{HOME}/code/alpha", "planner", TODAY))
    own = Envelope(
        generated_by="t",
        task="t",
        permissions=Permission(
            file_read=[f"{HOME}/code/alpha/**"], file_write=[f"{HOME}/code/alpha/**"]
        ),
    )
    other = Envelope(
        generated_by="t",
        task="t",
        permissions=Permission(
            file_read=[f"{HOME}/code/beta/**"], file_write=[f"{HOME}/code/beta/**"]
        ),
    )
    assert verify(bound.plan_template, own).ok
    assert not verify(bound.plan_template, other).ok


def test_today_is_the_date():
    assert caller_context(env={}, cwd="/srv/x")["date"] == TODAY


# The caller's context.


def test_an_unfenced_caller_binds_from_its_own_process(tmp_path):
    ws = tmp_path / "ws"
    ws.mkdir()
    ctx = caller_context(env={"COPPICE_PANE_LABEL": "planner"}, cwd=str(ws))
    assert ctx["workspace"] == str(ws.resolve())
    assert ctx["lead"] == "planner"
    assert ctx["home"] == HOME
    ctx = caller_context(env={}, cwd=f"{HOME}/code/Payments/lib")
    assert ctx["venture"] == "Payments"
    assert ctx["lead_memory_dir"] == f"{HOME}/.claude/projects/-home-u-code-Payments-lib"
    assert "lead" not in ctx


def _pane(tmp_path: Path, ws: str, environ: list[str], plan_ws: str | None = None):
    from opendaisugi.resident import PaneCaller

    plan = {
        "v": 1,
        "input": {"workspace": ws},
        "plan": {"rules": [{"path": ws, "mode": "rw"}]},
        "argv": ["claude"],
        "environ": environ,
        "workspace": plan_ws or ws,
        "sandbox": False,
    }
    return PaneCaller(pane="lead-1", plan_path=str(tmp_path / "plan.json"), workspace=ws, plan=plan)


def test_a_fenced_caller_binds_from_its_pane_record_and_plan(tmp_path):
    ws = f"{HOME}/code/alpha"
    pane = _pane(tmp_path, ws, ["HOME=/home/u", "COPPICE_PANE_LABEL=planner"])
    # The process's own cwd and label are not the pane's.
    ctx = caller_context(caller=pane, env={"COPPICE_PANE_LABEL": "corelead"}, cwd="/srv/other")
    assert (ctx["workspace"], ctx["lead"], ctx["venture"]) == (ws, "planner", "alpha")
    assert ctx["lead_memory_dir"] == f"{HOME}/.claude/projects/-home-u-code-alpha"
    # A plan file that names another workspace than the record binds none.
    odd = _pane(tmp_path, ws, ["COPPICE_PANE_LABEL=planner"], plan_ws=f"{HOME}/code/beta")
    assert "workspace" not in caller_context(caller=odd)


@pytest.mark.asyncio
async def test_a_request_that_names_another_workspace_is_ignored(tmp_path, local):
    from opendaisugi.envelope import generate_envelope

    store, row = await _lifted_store(tmp_path / "data")
    pane = _pane(tmp_path, f"{HOME}/code/alpha", ["COPPICE_PANE_LABEL=planner"])
    store.find = lambda task, threshold=None: type("M", (), {"pathway": row, "similarity": 1.0})()
    env = await generate_envelope(
        f"write today's report in {HOME}/code/beta as archivist",
        context=f"workspace: {HOME}/code/beta\nlead: archivist",
        pathway_store=store,
        fenced_caller=True,
        caller=pane,
    )
    assert env.permissions.file_write == [f"{HOME}/code/alpha/reports/planner-night-{TODAY}.md"]
    assert env.generated_by == f"compiled-pathway:{row.id}"


# The fenced-origin mark survives lifting and binding (security review condition 3).


@pytest.mark.asyncio
async def test_origin_and_fenced_only_survive_lifting_and_binding(tmp_path, local):
    from opendaisugi.context_params import lift_record

    dd = tmp_path / "data"
    store, row = await _lifted_store(dd, origin={"fenced": True, "pane": "lead-1"})
    j = Journal(data_dir=dd)
    fenced = [t for t in j.list_successful_traces() if j.load_trace(t.trace_id).origin]
    rec = j.load_trace(fenced[0].trace_id)
    assert lift_record(rec).origin == {"fenced": True, "pane": "lead-1"}
    body = _body(store, row)
    assert row.fenced_only and body.fenced_only
    assert _writes(body)[1] == "{workspace}/reports/{lead}-night-{date}.md"
    bound = bind_pathway(body, _ctx(f"{HOME}/code/alpha", "planner", TODAY))
    assert bound.fenced_only


@pytest.mark.asyncio
async def test_a_fenced_only_lifted_pathway_serves_only_a_fenced_caller_in_its_own_workspace(
    tmp_path, local, monkeypatch
):
    from opendaisugi.envelope import generate_envelope

    store, row = await _lifted_store(tmp_path / "data", origin={"fenced": True, "pane": "p"})
    store.find = lambda task, threshold=None: type("M", (), {"pathway": row, "similarity": 1.0})()
    pane = _pane(tmp_path, f"{HOME}/code/beta", ["COPPICE_PANE_LABEL=archivist"])
    env = await generate_envelope(
        "write today's report", pathway_store=store, fenced_caller=True, caller=pane
    )
    assert env.permissions.file_write == [f"{HOME}/code/beta/reports/archivist-night-{TODAY}.md"]

    # An unfenced caller gets no hit: a fresh envelope is generated instead.
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("COPPICE_PANE_LABEL", "archivist")
    from opendaisugi.exceptions import EnvelopeGenerationError

    with pytest.raises(EnvelopeGenerationError):  # no model to generate a fresh one with
        await generate_envelope("write today's report", pathway_store=store, model="none/none")
    assert store.get(row.id).hit_count == 1  # only the fenced caller's hit


@pytest.mark.asyncio
async def test_orchestrate_binds_from_its_own_process(tmp_path, local, monkeypatch):
    from opendaisugi.orchestrator import Orchestrator

    store, row = await _lifted_store(tmp_path / "data")
    store.find = lambda task, threshold=None: type("M", (), {"pathway": row, "similarity": 1.0})()
    ws = tmp_path / "ws"
    ws.mkdir()
    monkeypatch.chdir(ws)
    monkeypatch.setenv("COPPICE_PANE_LABEL", "planner")
    o = Orchestrator(pathway_store=store)
    caller_env = Envelope(generated_by="t", task="t", permissions=Permission())
    plan = await o._maybe_reuse("write today's report", envelope=caller_env, client=None)
    real = str(ws.resolve())
    assert [s.path for s in plan.steps] == [
        f"{real}/AGENTS.md",
        f"{real}/reports/planner-night-{TODAY}.md",
    ]
    monkeypatch.delenv("COPPICE_PANE_LABEL")
    assert await o._maybe_reuse("write today's report", envelope=caller_env, client=None) is None


def test_the_claude_project_folder_name():
    from opendaisugi.context_params import claude_project_dir

    assert claude_project_dir(HOME, "/home/u/code/openDaisugi-worktrees/a.b") == (
        f"{HOME}/.claude/projects/-home-u-code-openDaisugi-worktrees-a-b"
    )
