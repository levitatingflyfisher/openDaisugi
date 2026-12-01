"""Pathways are never shown to a paid or remote model with prompt text
(board ruling, 14 Nov 2026).

What an MCP tool returns goes to the calling agent's model, which is
remote; so find_pathway, list_pathways and recall show the pathway's
public view (pathway_public): step-type text in every task field, no
embedding. A pathway whose steps hold free text is not shown at all.
adapt_plan sends the model the public view too. tend with a model that is
not local leaves out the traces captured from sessions, whose task is the
owner's prompt.
"""

from __future__ import annotations

import sqlite3

import numpy as np
import pytest

from opendaisugi import Daisugi
from opendaisugi.models import (
    ActionPlan,
    Envelope,
    Permission,
    ShellStep,
    TaskStep,
    VerificationResult,
)
from opendaisugi.pathway import CompiledPathway, PathwayMatch
from opendaisugi.pathway_public import public_view
from opendaisugi.pathway_store import PathwayStore

PROMPT = "move the Ledger budget rows for our family into the new sheet"
WORDS = ["Ledger", "budget", "family", "sheet"]


def _env() -> Envelope:
    return Envelope(
        generated_by="distilled",
        task=PROMPT,
        summary=PROMPT,
        permissions=Permission(
            shell=True, shell_allowlist=["echo"], file_read=["**"], file_write=["**"]
        ),
    )


def _pathway(steps=None) -> CompiledPathway:
    return CompiledPathway(
        id="pw",
        task_description=f"Move the {PROMPT}",
        task_embedding=[0.1, 0.2],
        envelope=_env(),
        plan_template=ActionPlan(
            source="hook-capture",
            task=PROMPT,
            steps=steps or [ShellStep(id="s1", command="echo hi")],
        ),
        source_trace_ids=["t1"],
        distilled_at=1000.0,
        hit_count=2,
    )


def _clean(value) -> None:
    text = str(value)
    for w in WORDS:
        assert w not in text, (w, text)


class _Store(PathwayStore):
    """find returns a canned match; list_all the seeded pathways."""

    def __init__(self, pathways: list[CompiledPathway]) -> None:
        self._ps = pathways

    def find(self, task: str, *, threshold: float | None = None):
        return PathwayMatch(pathway=self._ps[0], similarity=0.9) if self._ps else None

    def list_all(self):
        return list(self._ps)


def test_the_public_view_has_no_prompt_text_and_no_embedding():
    v = public_view(_pathway())
    _clean(v.model_dump_json())
    assert v.task_description == "A pathway of 1 step: shell 1."
    assert v.task_embedding == []
    assert public_view(_pathway(steps=[TaskStep(id="s1", prompt=PROMPT)])) is None


pytest.importorskip("mcp")
from opendaisugi.mcp_server import build_server  # noqa: E402


async def _call(tmp_path, tool, args, pathways):
    d = Daisugi(data_dir=tmp_path, cache=False, pathway_store=_Store(pathways))
    _, structured = await build_server(d).call_tool(tool, args)
    return structured


class _TwoHalves(PathwayStore):
    """A real store, both halves on disk, whose find returns its one row."""

    def find(self, task: str, *, threshold: float | None = None):
        rows = self.list_all()
        return PathwayMatch(pathway=rows[0], similarity=0.9) if rows else None


async def _call_stored(tmp_path, tool, args, pathway):
    from opendaisugi.pathway_local import store_pathway

    store = _TwoHalves(tmp_path / "pathways.db")
    store_pathway(store, pathway)
    d = Daisugi(data_dir=tmp_path, cache=False, pathway_store=store)
    _, structured = await build_server(d).call_tool(tool, args)
    return structured


@pytest.mark.asyncio
async def test_find_pathway_returns_the_public_view(tmp_path):
    out = await _call_stored(tmp_path, "find_pathway", {"task": "anything"}, _pathway())
    _clean(out)
    assert out["hit"] is True and out["description"] == "A pathway of 1 step: shell 1."
    assert out["pathway"]["task_description"] == "A pathway of 1 step: shell 1."
    assert out["pathway"]["task_embedding"] == []
    assert out["pathway"]["plan_template"]["steps"][0]["command"] == "echo"  # the program only


@pytest.mark.asyncio
async def test_find_pathway_shows_nothing_of_a_free_text_pathway(tmp_path):
    out = await _call(
        tmp_path,
        "find_pathway",
        {"task": "x"},
        [_pathway(steps=[TaskStep(id="s1", prompt=PROMPT)])],
    )
    _clean(out)
    assert out["hit"] is False and out["pathway_id"] is None and out["pathway"] is None


@pytest.mark.asyncio
async def test_list_pathways_shows_the_step_type_description(tmp_path):
    out = await _call(tmp_path, "list_pathways", {}, [_pathway()])
    _clean(out)
    assert [r["task_description"] for r in out["result"]] == ["A pathway of 1 step: shell 1."]


@pytest.mark.asyncio
async def test_recall_returns_a_handle_with_no_prompt_text(tmp_path):
    env = Envelope(
        generated_by="t", task="x", permissions=Permission(shell=True, shell_allowlist=["echo"])
    )
    out = await _call_stored(
        tmp_path,
        "recall",
        {"task": "say hi", "envelope": env.model_dump(mode="json")},
        _pathway(),
    )
    assert out["hit"] is True
    _clean(out)
    out = await _call(
        tmp_path,
        "recall",
        {"task": "say hi", "envelope": env.model_dump(mode="json")},
        [_pathway(steps=[TaskStep(id="s1", prompt=PROMPT)])],
    )
    assert out["hit"] is False and out["pathway_id"] is None
    _clean(out)


@pytest.mark.asyncio
async def test_adapt_plan_sends_the_model_no_prompt_text(monkeypatch):
    from opendaisugi import distiller as dist_mod

    sent: list[str] = []

    class _Client:
        class chat:  # noqa: N801
            class completions:  # noqa: N801
                @staticmethod
                async def create(**kw):
                    sent.extend(m["content"] for m in kw["messages"])
                    raise RuntimeError("no model here")

    monkeypatch.setattr(dist_mod, "get_model_client", lambda model: _Client())
    match = PathwayMatch(pathway=_pathway(), similarity=0.9)
    plan = await dist_mod.adapt_plan(
        match, "say hi to Bob", model="anthropic/claude-x", z3_timeout_ms=500
    )
    assert sent and all(w not in "".join(sent) for w in WORDS)
    _clean(plan.model_dump_json())


def _seed(journal, task: str, source: str):
    env = Envelope(
        generated_by="t",
        task=task,
        permissions=Permission(shell=True, shell_allowlist=["find"], file_read=["**"]),
    )
    plan = ActionPlan(source=source, task=task, steps=[ShellStep(id="s1", command="find /tmp")])
    result = VerificationResult(
        ok=True, violations=[], warnings=[], envelope_id=env.id, plan_id=plan.id, duration_ms=0.1
    )
    tid = journal.log(task=task, envelope=env, plan=plan, result=result)
    with sqlite3.connect(journal._db_path) as con:
        con.execute(
            "UPDATE traces SET run_id = ?, run_status = 'succeeded' WHERE id = ?",
            (f"run_{tid}", tid),
        )
    return tid


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("model", "base", "local"),
    [
        ("anthropic/claude-sonnet-4-20250514", "", False),
        ("openai/gpt-x", "", False),
        ("ollama/q", "", True),
        ("openai/q", "http://localhost:8080/v1", True),
    ],
)
async def test_tend_with_a_remote_model_sees_no_traces(tmp_path, monkeypatch, model, base, local):
    """Every task may hold the owner's words, whoever wrote it (the security
    review): a model that is not local sees no trace at all. Local is the
    endpoint `tiers setup` recorded (model_locality, the allow-list)."""
    import json

    from opendaisugi.distiller import Distiller
    from opendaisugi.journal import Journal

    monkeypatch.setenv("OPENDAISUGI_LLM_BACKEND", "api")
    monkeypatch.delenv("OPENAI_API_BASE", raising=False)
    monkeypatch.delenv("OPENAI_BASE_URL", raising=False)
    monkeypatch.delenv("OLLAMA_API_BASE", raising=False)
    tmp_path.mkdir(parents=True, exist_ok=True)
    for recorded in (["http://localhost:11434", "ollama"], ["http://localhost:8080/v1", "openai"]):
        if (recorded[1] == "ollama") == model.startswith("ollama/"):
            (tmp_path / "local_tier1.json").write_text(
                json.dumps({"model": model, "base_url": recorded[0], "host_kind": recorded[1]})
            )
            (tmp_path / "local_tier1.json").chmod(0o600)
    if base:
        monkeypatch.setenv("OPENAI_API_BASE", base)
    journal = Journal(data_dir=tmp_path)
    for i in range(3):
        _seed(journal, f"tidy the temp files {i}", "hook-capture")
    for i in range(3):
        _seed(journal, f"an agent's own task {i}", "agent")
    d = Distiller(
        journal=journal, pathway_store=PathwayStore(tmp_path / "p.db"), model=model, min_traces=3
    )
    monkeypatch.setattr(d, "_embed_tasks", lambda tasks: np.ones((len(tasks), 4)))
    monkeypatch.setattr(d, "_embed_plan_structures", lambda sigs: np.ones((len(sigs), 4)))
    warnings: list[str] = []
    chosen = d._choose_groups(0.0, warnings)
    if local:
        groups, _ = chosen
        assert sum(len(g[0]) for g in groups) == 6
    else:
        assert not isinstance(chosen, tuple) or not chosen[0]
        assert any(
            f"{model} is not a local model" in w for w in warnings + getattr(chosen, "warnings", [])
        )


# The security review: every MCP tool that reads the journal shows no task text.
# recent_runs gives each run's step-type description; receipts_for_run
# keeps the verdict and drops the free-text details.
@pytest.mark.asyncio
async def test_recent_runs_and_receipts_show_no_task_text(tmp_path):
    from opendaisugi.models import Receipt

    d = Daisugi(data_dir=tmp_path, cache=False)
    plan = ActionPlan(source="t", task=PROMPT, steps=[ShellStep(id="s1", command=f"echo {PROMPT}")])
    result = VerificationResult(
        ok=True, violations=[], warnings=[], envelope_id=_env().id, plan_id=plan.id, duration_ms=0.1
    )
    tid = d.journal.log(task=PROMPT, envelope=_env(), plan=plan, result=result)
    d.journal.append_receipt(
        Receipt(
            step_id="s1",
            run_id="run1",
            timestamp=1.0,
            evidence_hash="h",
            verify_result=False,
            verify_details=f"echo {PROMPT} failed",
        )
    )
    server = build_server(d)
    _, runs = await server.call_tool("recent_runs", {})
    _clean(runs)
    (row,) = runs["result"]
    assert row["run_id"] == tid and row["task"] == "A pathway of 1 step: shell 1."
    _, receipts = await server.call_tool("receipts_for_run", {"run_id": "run1"})
    _clean(receipts)
    assert (
        receipts["result"][0]["verify_details"] is None
        and receipts["result"][0]["verify_result"] is False
    )


@pytest.mark.asyncio
async def test_adapt_plan_gives_no_plan_for_a_pathway_the_view_refuses(monkeypatch):
    """Security review nit on c430b9cd: a pathway the public view refuses (a
    free-text step) gives no plan, as the facade gives none without a local
    body; its template, which may hold prompt text, never comes back."""
    from opendaisugi import distiller as dist_mod
    from opendaisugi.models import AgenticStep

    called: list[str] = []
    monkeypatch.setattr(dist_mod, "get_model_client", lambda model: called.append(model))
    p = _pathway().model_copy(deep=True)
    p.plan_template.steps = [AgenticStep(id="s1", prompt="move the Ledger rows", workspace="/w")]
    plan = await dist_mod.adapt_plan(
        PathwayMatch(pathway=p, similarity=0.9), "t", model="anthropic/claude-x", z3_timeout_ms=500
    )
    assert plan is None and called == []
