"""A fenced_only pathway is reused only for a fenced caller (security condition 3).

orchestrate and envelope_for read a pathway's local body. A body distilled
from work a fenced pane caused is fenced_only: for an unfenced caller it is
no reuse and no hit, as when there is no local body, so orchestrate plans
fresh and envelope_for generates a fresh envelope. A fenced caller is known
only for certain: the resident service's header caller for envelope_for;
orchestrate runs in the caller's own process, so it is unfenced unless told.
"""

from __future__ import annotations

import pytest

from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep
from opendaisugi.pathway import CompiledPathway, PathwayMatch
from opendaisugi.pathway_local import local_pathway, store_pathway
from opendaisugi.pathway_store import PathwayStore


class _Found(PathwayStore):
    def find(self, task, *, threshold=None):
        rows = self.list_all()
        return PathwayMatch(pathway=rows[0], similarity=0.9) if rows else None


def _store(tmp_path, monkeypatch) -> _Found:
    monkeypatch.setenv("HOME", "/home/u")
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: "/home/u")
    store = _Found(tmp_path / "pathways.db")
    full = CompiledPathway(
        id="pw",
        task_description="t",
        task_embedding=[0.5, 0.5],
        envelope=Envelope(
            generated_by="distilled",
            task="t",
            permissions=Permission(
                shell=True, shell_allowlist=["grep"], file_read=["/home/u/code/**"]
            ),
        ),
        plan_template=ActionPlan(
            source="hook-capture",
            task="t",
            steps=[ShellStep(id="s1", command="grep -rn x /home/u/code")],
        ),
        source_trace_ids=["t1"],
        distilled_at=1.0,
        fenced_only=True,
    )
    assert store_pathway(store, full) is None
    assert local_pathway(store, "pw").fenced_only is True
    return store


ENV = Envelope(
    generated_by="t", task="x", permissions=Permission(shell=True, shell_allowlist=["grep"])
)


@pytest.mark.asyncio
@pytest.mark.parametrize("fenced", [False, True])
async def test_orchestrate_reuses_a_fenced_only_body_only_for_a_fenced_caller(
    tmp_path, monkeypatch, fenced
):
    from opendaisugi.orchestrator import Orchestrator

    store = _store(tmp_path, monkeypatch)
    orch = Orchestrator(
        pathway_store=store, decompose_model="anthropic/claude-x", fenced_caller=fenced
    )
    plan = await orch._maybe_reuse("find the notes", envelope=ENV)
    if fenced:
        assert plan.steps[0].command == "grep -rn x /home/u/code"
    else:
        assert plan is None  # plans fresh


def test_an_orchestrator_is_unfenced_unless_told(tmp_path, monkeypatch):
    from opendaisugi.orchestrator import Orchestrator

    monkeypatch.setenv("DAISUGI_FENCED", "landlock")  # a variable anyone can set proves nothing
    assert Orchestrator(pathway_store=None).fenced_caller is False


class _Tier1:
    name = "stub"

    async def generate_envelope(self, task, *, context=None):
        return Envelope(generated_by="t", task=task, permissions=Permission(file_read=["/srv/**"]))


@pytest.mark.asyncio
@pytest.mark.parametrize("fenced", [False, True])
async def test_envelope_for_hits_a_fenced_only_body_only_for_a_fenced_caller(
    tmp_path, monkeypatch, fenced
):
    from opendaisugi.envelope import generate_envelope

    store = _store(tmp_path, monkeypatch)
    env = await generate_envelope(
        "anything", pathway_store=store, stakes="medium", tier1=_Tier1(), fenced_caller=fenced
    )
    if fenced:
        assert env.generated_by == "compiled-pathway:pw"
        assert store.get("pw").hit_count == 1
    else:
        assert not env.generated_by.startswith("compiled-pathway:")
        assert env.permissions.file_read == ["/srv/**"]
        assert store.get("pw").hit_count == 0  # as if nothing matched


def test_the_resident_service_tells_envelope_for_its_caller_is_fenced(tmp_path, monkeypatch):
    """The MCP tool passes the header caller on: fenced_caller is the header."""
    import asyncio
    import json
    import os

    pytest.importorskip("mcp")
    from opendaisugi import Daisugi
    from opendaisugi.mcp_server import build_server
    from opendaisugi.resident import parse_header

    seen = []

    async def _gen(self, task, **kw):
        seen.append(kw.get("fenced_caller"))
        return ENV

    monkeypatch.setattr(Daisugi, "generate_envelope", _gen)
    ws = tmp_path / "ws"
    ws.mkdir()
    plan = tmp_path / "plan.json"
    plan.write_text(json.dumps({"v": 1, "plan": {"rules": []}, "workspace": str(ws)}))
    os.chmod(plan, 0o600)
    caller = parse_header(
        json.dumps({"v": 1, "pane": "p", "plan": str(plan), "workspace": str(ws)})
    )
    d = Daisugi(data_dir=tmp_path / "data")
    for c in (None, caller):
        asyncio.run(
            build_server(d, caller=c).call_tool("envelope_for", {"task": "t", "stakes": "low"})
        )
    assert seen == [False, True]
