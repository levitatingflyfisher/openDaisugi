"""Context parameters: a run's own context values in its paths, named.

"Write today's report" is the same job in every venture. Before tend
intersects a cluster's envelopes, each run's recorded workspace, lead,
venture, memory dir, home and date in its paths become {workspace},
{lead} and the like, so two leads' runs keep {workspace}/reports/... instead
of losing every path (Corelead's context-parameters plan, step 2). Only
exact recorded values are lifted, as whole path segments or whole name
parts; nothing is guessed from shape. Binding at run time is step 3: until
then a lifted body is never reused.
"""

from __future__ import annotations

import json
import logging
import sqlite3
from datetime import datetime, timedelta, timezone
from pathlib import Path

import numpy as np
import pytest

from opendaisugi import hook
from opendaisugi.context_params import (
    CONTEXT_SUFFIX,
    NEEDS_BINDING,
    lift_record,
    lift_text,
    needs_binding,
    read_context,
    record_context_once,
    session_context,
)
from opendaisugi.journal import Journal

HOME = "/home/u"


@pytest.fixture(autouse=True)
def _home(monkeypatch):
    # The home comes from the password database, never $HOME.
    monkeypatch.setenv("HOME", "/not/the/home")
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: HOME)


@pytest.fixture
def local(monkeypatch):
    import opendaisugi.distiller as _dist

    monkeypatch.setattr(_dist, "_model_is_local", lambda model, data_dir=None: True)


def _ctx(ws: str, lead: str, date: str = "2026-11-14") -> dict[str, str]:
    return {
        "workspace": ws,
        "lead": lead,
        "venture": ws.split("/")[4],
        "lead_memory_dir": f"{HOME}/.claude/projects/-home-u-code-{lead}",
        "home": HOME,
        "date": date,
    }


# Recording the context, once, at capture.


def test_the_session_context(tmp_path):
    ws = tmp_path / "ws"
    ws.mkdir()
    link = tmp_path / "link"
    link.symlink_to(ws)
    payload = {
        "cwd": str(link),
        "transcript_path": f"{HOME}/.claude/projects/-home-u-code-payments/s1.jsonl",
    }
    ctx = session_context(payload, {"COPPICE_PANE_LABEL": "planner"})
    assert ctx == {
        "home": HOME,
        "workspace": str(ws),  # the cwd, resolved
        "lead": "planner",
        "lead_memory_dir": f"{HOME}/.claude/projects/-home-u-code-payments",
    }


def test_the_venture_is_the_first_folder_under_code():
    ctx = session_context({"cwd": f"{HOME}/code/Payments/lib/x"}, {})
    assert ctx["venture"] == "Payments"
    assert "venture" not in session_context({"cwd": "/srv/other"}, {})


def test_a_label_or_a_memory_dir_that_is_not_plain_is_left_out():
    payload = {"cwd": "/", "transcript_path": "/elsewhere/s1.jsonl"}
    ctx = session_context(payload, {"COPPICE_PANE_LABEL": "two words/../x"})
    assert "lead" not in ctx and "lead_memory_dir" not in ctx


def test_the_context_is_recorded_once_beside_the_capture(tmp_path, monkeypatch):
    monkeypatch.setenv("COPPICE_PANE_LABEL", "planner")
    root = tmp_path / "captures"
    payload = {"tool_name": "Bash", "tool_input": {"command": "ls"}, "session_id": "s1"}
    hook.record_call({**payload, "cwd": "/srv/a"}, root=root)
    hook.record_call({**payload, "cwd": "/srv/b"}, root=root)
    side = root / f"s1{CONTEXT_SUFFIX}"
    assert json.loads(side.read_text()) == {"home": HOME, "lead": "planner", "workspace": "/srv/a"}
    assert side.stat().st_mode & 0o777 == 0o600
    assert read_context(root / "s1.jsonl")["workspace"] == "/srv/a"
    # The capture listing reads the captures only.
    assert [r["session_id"] for r in hook.list_sessions(root=root)] == ["s1"]


def test_an_existing_context_is_never_rewritten(tmp_path):
    side = tmp_path / f"s1{CONTEXT_SUFFIX}"
    side.write_text('{"workspace": "/first"}\n')
    record_context_once(tmp_path, "s1", {"cwd": "/second"})
    assert json.loads(side.read_text()) == {"workspace": "/first"}


def test_a_converted_trace_carries_the_context_and_its_own_date(tmp_path):
    root = tmp_path / "captures"
    root.mkdir()
    at = datetime(2026, 11, 14, 12, 0).timestamp()
    rec = {"captured_at": at, "session_id": "s1", "tool_name": "Bash", "step_type": "shell"}
    (root / "s1.jsonl").write_text(json.dumps({**rec, "command": "ls"}) + "\n")
    (root / f"s1{CONTEXT_SUFFIX}").write_text(json.dumps({"workspace": "/srv/a"}))
    (root / "s2.jsonl").write_text(json.dumps({**rec, "session_id": "s2", "command": "ls"}) + "\n")
    j = Journal(data_dir=tmp_path / "data")
    (t1,) = hook.captures_to_traces(root / "s1.jsonl", j)
    (t2,) = hook.captures_to_traces(root / "s2.jsonl", j)
    assert j.load_trace(t1).context == {"workspace": "/srv/a", "date": "2026-11-14"}
    assert j.load_trace(t2).context is None
    body = (tmp_path / "data" / "journal" / "traces" / f"{t2}.yaml").read_text()
    assert "context" not in body  # every other body is as before


# Lifting.


def test_whole_segments_longest_first():
    ctx = _ctx(f"{HOME}/code/alpha", "planner")
    assert lift_text(f"{HOME}/code/alpha/reports/x.md", ctx) == "{workspace}/reports/x.md"
    assert lift_text(f"{HOME}/notes/x.md", ctx) == "{home}/notes/x.md"
    assert lift_text(f"{HOME}/code/alpha", ctx) == "{workspace}"
    assert lift_text(f"{HOME}/code/alpha/**", ctx) == "{workspace}/**"
    assert (
        lift_text(f"cat {HOME}/code/alpha/a.md > {HOME}/b", ctx)
        == "cat {workspace}/a.md > {home}/b"
    )


def test_a_value_that_is_not_a_whole_segment_is_never_lifted():
    ctx = _ctx(f"{HOME}/code/alpha", "planner")
    for text, name in (
        (f"{HOME}/code/alphabet/x.md", "{workspace}"),  # a prefix of a segment
        (f"/srv{HOME}/code/alpha/x", "{workspace}"),  # the value inside a longer path
        (f"{HOME}x/y", "{home}"),
        (f"{HOME}/code/alpha.bak/x", "{workspace}"),
        ("reports/tenjinx-night.md", "{lead}"),  # the lead is part of a longer word
        ("reports/xtenjin.md", "{lead}"),
        ("reports/night-2026-11-145.md", "{date}"),  # not the run's date
        ("reports/night-2026-11-13.md", "{date}"),  # another day
        ("echo planner 2026-11-14", "{lead}"),  # a name part outside any path
        ("echo planner 2026-11-14", "{date}"),
    ):
        assert name not in lift_text(text, ctx), (text, name)
    # Only the whole segments that do match are lifted.
    assert lift_text(f"{HOME}/code/alphabet/x.md", ctx) == "{home}/code/alphabet/x.md"
    assert lift_text(f"{HOME}/code/alpha.bak/x", ctx) == "{home}/code/{venture}.bak/x"
    assert lift_text(f"/srv{HOME}/code/alpha/x", ctx) == f"/srv{HOME}/code/{{venture}}/x"
    assert lift_text(f"{HOME}x/y", ctx) == f"{HOME}x/y"


def test_a_name_part_is_lifted_and_the_rest_left_alone():
    ctx = _ctx(f"{HOME}/code/alpha", "planner")
    assert (
        lift_text(f"{HOME}/code/alpha/reports/planner-night-2026-11-14.md", ctx)
        == "{workspace}/reports/{lead}-night-{date}.md"
    )
    assert lift_text("scratch/reports/planner_2026-11-14.md", ctx) == (
        "scratch/reports/{lead}_{date}.md"
    )
    assert lift_text("notes/alpha/planner/x.md", ctx) == "notes/{venture}/{lead}/x.md"


def test_no_context_lifts_nothing():
    assert lift_text(f"{HOME}/code/alpha/x", {}) == f"{HOME}/code/alpha/x"


def test_lifting_changes_paths_and_commands_only(tmp_path):
    from opendaisugi.models import (
        ActionPlan,
        Envelope,
        FileWriteStep,
        Permission,
        ShellStep,
        VerificationResult,
    )

    ws = f"{HOME}/code/alpha"
    env = Envelope(
        generated_by="t",
        task="captured session s1 prompt 0",
        permissions=Permission(
            shell=True, shell_allowlist=["cat"], file_read=[f"{ws}/**"], file_write=[f"{ws}/x"]
        ),
    )
    plan = ActionPlan(
        source="t",
        task="captured session s1 prompt 0",
        steps=[
            ShellStep(id="s1", command=f"cat {ws}/a"),
            FileWriteStep(id="s2", path=f"{ws}/x", content=f"{ws} stays", depends_on=["s1"]),
        ],
    )
    result = VerificationResult(
        ok=True, violations=[], warnings=[], envelope_id=env.id, plan_id=plan.id, duration_ms=0.1
    )
    j = Journal(data_dir=tmp_path)
    tid = j.log(task=env.task, envelope=env, plan=plan, result=result, context=_ctx(ws, "planner"))
    rec = j.load_trace(tid)
    lifted = lift_record(rec)
    assert lifted.envelope.permissions.file_read == ["{workspace}/**"]
    assert lifted.envelope.permissions.file_write == ["{workspace}/x"]
    assert [s.model_dump().get("command") or s.path for s in lifted.plan.steps] == [
        "cat {workspace}/a",
        "{workspace}/x",
    ]
    # Everything else is as it was: ids, the task, the result, the context,
    # the content, the allowlist and any mark the record carries.
    assert lifted.plan.steps[1].content == f"{ws} stays"
    assert (lifted.id, lifted.task, lifted.result, lifted.context) == (
        rec.id,
        rec.task,
        rec.result,
        rec.context,
    )
    assert lifted.envelope.permissions.shell_allowlist == ["cat"]
    assert lifted.envelope.id == rec.envelope.id and lifted.plan.id == rec.plan.id
    import dataclasses

    for f in dataclasses.fields(rec):
        if f.name not in ("envelope", "plan"):
            assert getattr(lifted, f.name) == getattr(rec, f.name), f.name


# Two leads' "write today's report" runs: one cluster, one pathway.


def _seed_report(journal: Journal, ws: str, lead: str, date: str, i: int) -> str:
    from opendaisugi.models import (
        ActionPlan,
        Envelope,
        FileReadStep,
        FileWriteStep,
        Permission,
        VerificationResult,
    )

    task = f"write today's report {i}"
    out = f"{ws}/reports/{lead}-night-{date}.md"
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
    tid = journal.log(
        task=task,
        envelope=env,
        plan=plan,
        result=result,
        context=_ctx(ws, lead, date),
        # Days before now, never a fixed date: tend reads only the last 30
        # days, so a fixed date ages out of the window and the test breaks.
        created_at=(datetime.now(timezone.utc) - timedelta(days=10 - i)).strftime(
            "%Y-%m-%dT10:00:00Z"
        ),
    )
    with sqlite3.connect(journal._db_path) as con:
        con.execute(
            "UPDATE traces SET run_id = ?, run_status = 'succeeded' WHERE id = ?",
            (f"run_{tid}", tid),
        )
    return tid


def _two_leads(dd: Path) -> Journal:
    j = Journal(data_dir=dd)
    runs = [
        ("alpha", "planner", "2026-11-11"),
        ("beta", "archivist", "2026-11-12"),
        ("alpha", "planner", "2026-11-13"),
        ("beta", "archivist", "2026-11-14"),
        ("alpha", "planner", "2026-11-15"),
    ]
    for i, (venture, lead, date) in enumerate(runs, 1):
        _seed_report(j, f"{HOME}/code/{venture}", lead, date, i)
    return j


def _distiller(dd: Path, store=None):
    from opendaisugi.distiller import Distiller
    from opendaisugi.pathway_store import PathwayStore

    d = Distiller(
        journal=Journal(data_dir=dd),
        pathway_store=store or PathwayStore(":memory:"),
        model="m",
        min_traces=3,
        similarity_threshold=0.9,
    )
    d._embed_tasks = lambda tasks: np.ones((len(tasks), 4))
    d._embed_plan_structures = lambda sigs: np.ones((len(sigs), 4))
    return d


@pytest.mark.asyncio
async def test_two_leads_reports_give_one_pathway_that_keeps_the_path(tmp_path, local):
    from opendaisugi.pathway_local import LOCAL_DB_NAME, LocalPathways
    from opendaisugi.pathway_store import PathwayStore

    dd = tmp_path / "data"
    _two_leads(dd)
    store = PathwayStore(dd / "pathways.db")
    report = await _distiller(dd, store).tend()
    assert report.created == 1, report.warnings
    (row,) = store.list_all()
    body = LocalPathways(dd / LOCAL_DB_NAME).get(row.id)
    assert body.envelope.permissions.file_write == ["{workspace}/reports/{lead}-night-{date}.md"]
    assert body.envelope.permissions.file_read == ["{workspace}/AGENTS.md"]
    assert [s.path for s in body.plan_template.steps] == [
        "{workspace}/AGENTS.md",
        "{workspace}/reports/{lead}-night-{date}.md",
    ]
    assert needs_binding(body)
    # The public view of a lifted pathway holds no real path.
    public = row.model_dump_json()
    assert HOME not in public and "alpha" not in public and "planner" not in public
    paths = row.envelope.model_dump_json() + row.plan_template.model_dump_json()
    assert "2026-11-1" not in paths


def test_explain_fills_the_with_lifting_column(tmp_path, local):
    dd = tmp_path / "data"
    _two_leads(dd)
    (c,) = _distiller(dd).explain_clusters().clusters
    # Three train runs of two leads: without lifting no path is shared.
    assert (c.permissions.kept, c.permissions.with_lifting) == (0, 2)


@pytest.mark.asyncio
async def test_a_lifted_body_is_never_reused(tmp_path, local, caplog):
    from opendaisugi.pathway_local import local_pathway
    from opendaisugi.pathway_store import PathwayStore

    dd = tmp_path / "data"
    _two_leads(dd)
    store = PathwayStore(dd / "pathways.db")
    await _distiller(dd, store).tend()
    (row,) = store.list_all()
    with caplog.at_level(logging.WARNING, logger="opendaisugi.pathway_local"):
        assert local_pathway(store, row.id) is None
    assert NEEDS_BINDING in caplog.text
    assert NEEDS_BINDING == "context parameters need binding (step 3)"


# The binder: a path hole's value cannot leave its folder.


def test_a_path_hole_value_may_not_hold_a_slash_or_dotdot():
    from opendaisugi.models import ActionPlan, FileWriteStep
    from opendaisugi.pathway import PathwayParameter
    from opendaisugi.pathway_params import apply_bindings

    plan = ActionPlan(
        source="t", task="t", steps=[FileWriteStep(id="s1", path="/w/r/a.md", content="")]
    )
    hole = [
        PathwayParameter(
            name="p", step_index=0, step_id="s1", field="path", head="/w/r", observed=[]
        )
    ]
    assert apply_bindings(plan, hole, {"p": "/w/r/b.md"}).steps[0].path == "/w/r/b.md"
    for bad in ("/w/r/..", "/w/r/a..md", "/w/r/.", "/w/r/"):
        assert apply_bindings(plan, hole, {"p": bad}) is None, bad
    # A value in another folder already fails its head.
    assert apply_bindings(plan, hole, {"p": "/w/r/x/b.md"}) is None
