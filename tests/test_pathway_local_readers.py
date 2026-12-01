"""What runs on this box reads a pathway's local body (security round 3).

The pathway row is the public view; its full body, the commands as
captured, the real envelope and the observed values, is local. envelope_for
answers with the body's real permissions and the step-type task, never the
prompt. orchestrate runs the body's template on this box, and binds its
parameters only with a model whose requests stay local; otherwise it runs
the template as stored, and nothing of it is sent.
"""

from __future__ import annotations

import pytest

from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep
from opendaisugi.pathway import CompiledPathway, PathwayMatch, PathwayParameter
from opendaisugi.pathway_local import local_pathway, store_pathway
from opendaisugi.pathway_store import PathwayStore

CANARY = "heron-ibex-4402"


class _Found(PathwayStore):
    """A real two-half store whose find returns its one row."""

    def find(self, task, *, threshold=None):
        rows = self.list_all()
        return PathwayMatch(pathway=rows[0], similarity=0.9) if rows else None


def _store(tmp_path, monkeypatch, *, typed: bool) -> _Found:
    monkeypatch.setenv("HOME", "/home/u")
    # The transcript check and the view take the home from the password database.
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: "/home/u")
    store = _Found(tmp_path / "pathways.db")
    full = CompiledPathway(
        id="pw",
        task_description="captured session s1 prompt 0",
        task_embedding=[0.5, 0.5],
        envelope=Envelope(
            generated_by="distilled",
            task="captured session s1 prompt 0",
            permissions=Permission(
                shell=True, shell_allowlist=["grep"], file_read=["/home/u/code/**"]
            ),
        ),
        plan_template=ActionPlan(
            source="hook-capture",
            task="captured session s1 prompt 0",
            steps=[ShellStep(id="s1", command=f"grep -rn {CANARY} /home/u/code")],
        ),
        source_trace_ids=["t1"],
        distilled_at=1.0,
        parameters=[
            PathwayParameter(
                name="s1.command",
                step_index=0,
                step_id="s1",
                field="command",
                head="grep",
                observed=[f"grep -rn {CANARY} /home/u/code"],
            )
        ]
        if typed
        else [],
    )
    assert store_pathway(store, full) is None
    return store


def test_the_row_is_public_and_the_body_is_local(tmp_path, monkeypatch):
    store = _store(tmp_path, monkeypatch, typed=True)
    (row,) = store.list_all()
    assert CANARY not in row.model_dump_json() and row.parameters == []
    body = local_pathway(store, "pw")
    assert body.plan_template.steps[0].command == f"grep -rn {CANARY} /home/u/code"
    assert body.parameters[0].observed == [f"grep -rn {CANARY} /home/u/code"]
    assert body.task_description == "A pathway of 1 step: shell 1." == body.envelope.task
    store.delete("pw")
    assert local_pathway(store, "pw") is None


@pytest.mark.asyncio
async def test_envelope_for_answers_with_the_real_permissions_and_no_prompt(tmp_path, monkeypatch):
    from opendaisugi.envelope import generate_envelope

    store = _store(tmp_path, monkeypatch, typed=False)
    env = await generate_envelope("anything", pathway_store=store, stakes="medium")
    assert env.generated_by == "compiled-pathway:pw"
    assert env.permissions.file_read == ["/home/u/code/**"]
    assert env.task == "A pathway of 1 step: shell 1."
    assert "prompt" not in env.task


@pytest.mark.asyncio
@pytest.mark.parametrize("local", [False, True])
async def test_orchestrate_runs_the_local_template_and_binds_only_locally(
    tmp_path, monkeypatch, local
):
    import opendaisugi.orchestrator as orch_mod
    import opendaisugi.pathway_bind as bind_mod
    from opendaisugi.orchestrator import Orchestrator

    store = _store(tmp_path, monkeypatch, typed=True)
    bound: list[CompiledPathway] = []

    async def _bind(pw, task, **kw):
        bound.append(pw)
        return pw.plan_template

    monkeypatch.setattr(bind_mod, "bind_parameters", _bind)
    monkeypatch.setattr(orch_mod, "_model_is_local", lambda model, data_dir=None: local)
    orch = Orchestrator(pathway_store=store, decompose_model="anthropic/claude-x")
    env = Envelope(
        generated_by="t", task="x", permissions=Permission(shell=True, shell_allowlist=["grep"])
    )
    plan = await orch._maybe_reuse("find the notes", envelope=env)
    assert plan.steps[0].command == f"grep -rn {CANARY} /home/u/code"  # runs on this box
    if local:
        assert len(bound) == 1 and bound[0].parameters[0].observed  # the local body
    else:
        assert bound == []  # nothing sent to a remote model


def _row_only(tmp_path, monkeypatch) -> _Found:
    """A store holding the public row and no local body, as a registry pull
    leaves it."""
    from opendaisugi.pathway_local import local_store_for
    from opendaisugi.pathway_public import public_view

    store = _store(tmp_path, monkeypatch, typed=True)
    (row,) = store.list_all()
    store.delete("pw")
    local_store_for(store).delete("pw")
    store.put(public_view(row).model_copy(update={"task_embedding": [0.5, 0.5]}))
    assert local_pathway(store, "pw") is None and len(store.list_all()) == 1
    return store


@pytest.mark.asyncio
async def test_with_no_local_body_orchestrate_plans_fresh(tmp_path, monkeypatch):
    """The public row runs bare program names (make with no target still
    builds the default): it is never a plan (security distill-pointers Medium)."""
    from opendaisugi.orchestrator import Orchestrator

    store = _row_only(tmp_path, monkeypatch)
    orch = Orchestrator(pathway_store=store, decompose_model="anthropic/claude-x")
    env = Envelope(
        generated_by="t", task="x", permissions=Permission(shell=True, shell_allowlist=["grep"])
    )
    assert await orch._maybe_reuse("find the notes", envelope=env) is None


@pytest.mark.asyncio
async def test_with_no_local_body_envelope_for_generates_fresh(tmp_path, monkeypatch):
    from opendaisugi.envelope import generate_envelope

    store = _row_only(tmp_path, monkeypatch)
    fresh = Envelope(
        generated_by="t", task="anything", permissions=Permission(file_read=["/srv/**"])
    )

    class _Tier1:
        name = "stub"

        async def generate_envelope(self, task, *, context=None):
            return fresh

    env = await generate_envelope("anything", pathway_store=store, stakes="medium", tier1=_Tier1())
    assert not env.generated_by.startswith("compiled-pathway:")
    assert env.permissions.file_read == ["/srv/**"]
    assert store.get("pw").hit_count == 0  # as if nothing matched


def test_the_local_table_is_private(tmp_path, monkeypatch):
    """The commands as captured live in pathways_local.db: its folder is made
    0700 and the file 0600 (security Low)."""
    import stat

    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: "/home/u")
    dd = tmp_path / "fresh" / "data"
    store = _Found(dd / "pathways.db")
    assert stat.S_IMODE(dd.stat().st_mode) == 0o700
    full = _store(tmp_path / "other", monkeypatch, typed=False)
    body = local_pathway(full, "pw")
    assert store_pathway(store, body) is None
    assert stat.S_IMODE((dd / "pathways_local.db").stat().st_mode) == 0o600
