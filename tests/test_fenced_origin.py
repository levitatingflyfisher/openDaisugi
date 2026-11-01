"""The fenced-origin mark (security condition 3 on the resident service).

A trace a fenced pane caused records its origin. A pathway distilled from a
cluster that holds one such trace is marked ``fenced_only``. The mark is
sparse: a trace or a pathway without it dumps exactly as before, so stores
and fixtures that hold no fenced work keep their shape.
"""

from __future__ import annotations

import sqlite3

import numpy as np
import pytest
import yaml

from opendaisugi.distiller import Distiller
from opendaisugi.journal import Journal, is_fenced_origin
from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep, VerificationResult
from opendaisugi.pathway import CompiledPathway
from opendaisugi.pathway_local import LocalPathways, local_pathway
from opendaisugi.pathway_public import public_view, require_public
from opendaisugi.pathway_store import PathwayStore

ORIGIN = {"fenced": True, "pane": "lead-1"}


@pytest.fixture(autouse=True)
def _a_local_model(monkeypatch):
    import opendaisugi.distiller as _dist

    monkeypatch.setattr(_dist, "_model_is_local", lambda model, data_dir=None: True)


def _parts(task: str):
    env = Envelope(
        generated_by="test",
        task=task,
        permissions=Permission(
            shell=True, shell_allowlist=["find"], file_read=["**"], file_write=["**"]
        ),
    )
    plan = ActionPlan(
        source="t", task=task, steps=[ShellStep(id="s1", command="find /tmp -name x")]
    )
    result = VerificationResult(
        ok=True, violations=[], warnings=[], envelope_id=env.id, plan_id=plan.id, duration_ms=0.1
    )
    return env, plan, result


def _succeeded(journal: Journal, task: str, origin=None) -> str:
    env, plan, result = _parts(task)
    tid = journal.log(task=task, envelope=env, plan=plan, result=result, origin=origin)
    with sqlite3.connect(journal._db_path) as con:
        con.execute(
            "UPDATE traces SET run_id = ?, run_status = 'succeeded' WHERE id = ?",
            (f"run_{tid}", tid),
        )
    return tid


def test_origin_round_trips_through_the_journal(tmp_path):
    j = Journal(data_dir=tmp_path)
    env, plan, result = _parts("t")
    fenced = j.log(task="t", envelope=env, plan=plan, result=result, origin=ORIGIN)
    plain = j.log(task="t", envelope=env, plan=plan, result=result)
    assert j.load_trace(fenced).origin == ORIGIN
    assert j.load_trace(plain).origin is None
    body = yaml.safe_load((tmp_path / "journal" / "traces" / f"{plain}.yaml").read_text())
    assert "origin" not in body  # an unfenced body is as before
    body = yaml.safe_load((tmp_path / "journal" / "traces" / f"{fenced}.yaml").read_text())
    assert list(body)[-1] == "origin" and body["origin"] == ORIGIN


def test_origin_round_trips_through_log_run(tmp_path):
    from opendaisugi.run_session import RunSession, RunStatus

    j = Journal(data_dir=tmp_path)
    env, plan, result = _parts("t")
    sess = RunSession(
        id="run_1",
        envelope_id=env.id,
        plan_id=plan.id,
        status=RunStatus.SUCCEEDED,
        verification=result,
        steps=[],
        started_at="x",
        ended_at="y",
    )
    tid = j.log_run(sess, task="t", envelope=env, plan=plan, origin=ORIGIN)
    assert j.load_trace(tid).origin == ORIGIN
    assert j.load_run(tid).id == "run_1"


@pytest.mark.parametrize(
    "origin,fenced",
    [
        (None, False),
        ({"fenced": True, "pane": "p"}, True),
        ({"fenced": False}, False),
        ({"pane": "p"}, True),  # an origin that does not say unfenced counts as fenced
        ("odd", True),
    ],
)
def test_what_counts_as_a_fenced_origin(origin, fenced):
    assert is_fenced_origin(origin) is fenced


def _pathway(fenced: bool) -> CompiledPathway:
    env, plan, _ = _parts("A pathway of 1 step: shell 1.")
    return CompiledPathway(
        id="pw_1",
        task_description="d",
        task_embedding=[1.0, 0.0],
        envelope=env,
        plan_template=plan,
        source_trace_ids=["t1"],
        distilled_at=1.0,
        fenced_only=fenced,
    )


def test_fenced_only_is_sparse_in_the_dump():
    assert "fenced_only" not in _pathway(False).model_dump()
    assert "fenced_only" not in _pathway(False).model_dump_json()
    assert _pathway(True).model_dump()["fenced_only"] is True
    assert list(_pathway(True).model_dump())[-1] == "fenced_only"


def test_the_store_keeps_the_mark_and_its_shape(tmp_path):
    store = PathwayStore(tmp_path / "pathways.db")
    store.put(_pathway(False))
    cols = {
        r[1]
        for r in sqlite3.connect(tmp_path / "pathways.db").execute("PRAGMA table_info(pathways)")
    }
    assert "fenced_only" not in cols  # a store with no fenced pathway keeps its shape
    assert store.get("pw_1").fenced_only is False
    store.put(_pathway(True))
    assert store.get("pw_1").fenced_only is True
    assert [p.fenced_only for p in store.list_all()] == [True]
    # A fresh open reads the column it now has.
    assert PathwayStore(tmp_path / "pathways.db").get("pw_1").fenced_only is True


def test_the_local_body_keeps_the_mark(tmp_path):
    local = LocalPathways(tmp_path / "pathways_local.db")
    local.put(_pathway(True))
    assert local.get("pw_1").fenced_only is True


def test_the_public_view_keeps_the_mark(monkeypatch):
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: "/home/u")
    view = public_view(_pathway(True))
    assert view is not None and view.fenced_only is True
    require_public(public_view(_pathway(True)).model_copy(update={"task_embedding": [1.0, 0.0]}))
    assert public_view(_pathway(False)).fenced_only is False


async def _tend(tmp_path, monkeypatch, origins):
    journal = Journal(data_dir=tmp_path)
    store = PathwayStore(tmp_path / "pathways.db")
    for i, origin in enumerate(origins):
        _succeeded(journal, f"find stale files {i}", origin)
    d = Distiller(journal=journal, pathway_store=store, model="test-model", min_traces=len(origins))
    monkeypatch.setattr(d, "_embed_tasks", lambda tasks: np.ones((len(tasks), 4)))
    monkeypatch.setattr(d, "_embed_plan_structures", lambda sigs: np.ones((len(sigs), 4)))
    report = await d.tend()
    assert report.created == 1, report.warnings
    (p,) = store.list_all()
    return store, p


@pytest.mark.asyncio
async def test_one_fenced_trace_marks_the_pathway(tmp_path, monkeypatch):
    store, p = await _tend(tmp_path, monkeypatch, [None, ORIGIN, None])
    assert p.fenced_only is True
    assert local_pathway(store, p.id).fenced_only is True


@pytest.mark.asyncio
async def test_unfenced_traces_leave_the_pathway_unmarked(tmp_path, monkeypatch):
    store, p = await _tend(tmp_path, monkeypatch, [None, None, None])
    assert p.fenced_only is False
    cols = {
        r[1]
        for r in sqlite3.connect(tmp_path / "pathways.db").execute("PRAGMA table_info(pathways)")
    }
    assert "fenced_only" not in cols


@pytest.mark.asyncio
async def test_a_trace_whose_body_does_not_load_counts_as_fenced(tmp_path, monkeypatch):
    journal = Journal(data_dir=tmp_path)
    ids = [_succeeded(journal, f"find stale files {i}") for i in range(3)]
    # The oldest trace's body (a test-set one) is gone: its origin cannot be read.
    (tmp_path / "journal" / "traces" / f"{ids[0]}.yaml").unlink()
    store = PathwayStore(tmp_path / "pathways.db")
    d = Distiller(journal=journal, pathway_store=store, model="test-model", min_traces=3)
    monkeypatch.setattr(d, "_embed_tasks", lambda tasks: np.ones((len(tasks), 4)))
    monkeypatch.setattr(d, "_embed_plan_structures", lambda sigs: np.ones((len(sigs), 4)))
    report = await d.tend()
    assert report.created == 1, report.warnings
    (p,) = store.list_all()
    assert p.fenced_only is True
