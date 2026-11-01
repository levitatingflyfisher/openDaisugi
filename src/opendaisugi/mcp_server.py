"""MCP server exposing openDaisugi as tools for Claude Code, OpenClaw, etc.

A thin FastMCP wrapper over the :class:`Daisugi` facade. Consumers that
already speak MCP (Claude Code, OpenClaw, any MCP-compatible agent) can
call envelope generation, Z3 verification, and pathway lookup as tools
rather than shelling out or re-implementing the library in another
language.

Requires the ``[mcp]`` extra: ``uv add 'opendaisugi[mcp]'``.
"""

from __future__ import annotations

import asyncio
import math
import os
import time
from dataclasses import asdict
from typing import Any

from opendaisugi import Daisugi, router_answers
from opendaisugi.models import ActionPlan, Envelope
from opendaisugi.pathway_public import public_description, public_view
from opendaisugi.stage2 import verify_completed_step as _verify_completed_step

# Default ceiling for run_plan; overridable via OPENDAISUGI_MCP_RUN_TIMEOUT.
# Without this, a hung delegated step blocks the FastMCP stdio transport
# indefinitely — and stdio is single-threaded, so the entire agent session
# calling our server hangs with it.
_DEFAULT_RUN_PLAN_TIMEOUT = float(os.environ.get("OPENDAISUGI_MCP_RUN_TIMEOUT", "300"))


def _refuse_bad_mcp_rules(envelope: Envelope) -> None:
    """Raise for an ``mcp_rules`` entry the schemas on file or the regex rule
    reject (MP-5, MP-8): the same lint ``daisugi warden register`` runs."""
    rules = envelope.permissions.mcp_rules
    if not rules:
        return
    from opendaisugi.datahome import data_home
    from opendaisugi.mcp_rules import rule_lint
    from opendaisugi.mcp_schemas import load_schemas

    refusals, _notes = rule_lint(rules, load_schemas(data_home() / "warden"), envelope.permissions)
    if refusals:
        raise ValueError("; ".join(refusals))


def build_server(
    daisugi: Daisugi | None = None,
    *,
    name: str = "opendaisugi",
    caller=None,
    runner=None,
    runs=None,
    lean: bool = False,
):
    """Construct a FastMCP server bound to a Daisugi instance.

    Separated from ``serve()`` so tests can drive the server's tool
    handlers directly without spinning up stdio transport.

    ``caller`` is a fenced pane (``opendaisugi.resident.PaneCaller``) as the
    resident service's header names it; None is today's unfenced caller.
    For a caller, ``runner`` starts the fenced child and ``runs`` holds the
    runs in progress by pane (shared by the service's sessions).
    """
    from opendaisugi.resident import PaneRuns

    if caller is not None and runs is None:
        runs = PaneRuns()
    from mcp.server.fastmcp import FastMCP

    d = daisugi if daisugi is not None else Daisugi()
    mcp = FastMCP(
        name=name,
        instructions=(
            "openDaisugi provides runtime-assurance primitives for agent "
            "actions: envelope generation with Z3-verified plan constraints, "
            "static verification of plans against envelopes, and a pathway "
            "cache for reusing verified plans across similar tasks."
        ),
    )

    @mcp.tool()
    async def envelope_for(
        task: str,
        stakes: str = "medium",
        context: str | None = None,
    ) -> dict[str, Any]:
        """Generate a verified permission envelope for a task. stakes is low,
        medium or high; to limit an MCP tool's arguments, use permissions.mcp_rules."""
        if stakes not in ("low", "medium", "high"):
            raise ValueError(f"stakes must be low|medium|high, got {stakes!r}")
        # A fenced_only pathway is a hit only for a fenced caller: the
        # resident service's header caller (security condition 3).
        env = await d.generate_envelope(
            task,
            context=context,
            stakes=stakes,  # type: ignore[arg-type]
            fenced_caller=caller is not None,
            caller=caller,
        )
        _refuse_bad_mcp_rules(env)
        return env.model_dump(mode="json")

    @mcp.tool()
    async def find_pathway(task: str) -> dict[str, Any]:
        """Look up a stored pathway for task and return a handle to run via
        run_plan(pathway_id=...), plus its read-only public view."""
        from opendaisugi import pathway_run

        store = d.pathway_store
        if store is None:
            return {**pathway_run._miss("no pathway store"), "pathway": None}
        match = await d.find_pathway(task)
        out = pathway_run.find_handle(store, match, fenced_caller=caller is not None)
        view = public_view(match.pathway) if out["hit"] and match is not None else None
        out["pathway"] = view.model_dump(mode="json") if view is not None else None
        return out

    @mcp.tool()
    async def recall(
        task: str,
        envelope: dict[str, Any],
        z3_timeout_ms: int = 500,
    ) -> dict[str, Any]:
        """Recall a stored pathway handle for task, re-checked against your
        envelope. Pass pathway_id to run_plan; on a miss plan as usual."""
        from opendaisugi import pathway_run

        store = d.pathway_store
        if store is None:
            return {**pathway_run._miss("no pathway store"), "provenance": None}
        env_obj = Envelope.model_validate(envelope)
        match = store.find(task)
        return pathway_run.recall_handle(
            store, match, env_obj, z3_timeout_ms=z3_timeout_ms, fenced_caller=caller is not None
        )

    @mcp.tool()
    def recall_answer(
        task: str,
        current_ground_hash: str | None = None,
        max_age_seconds: float = router_answers.DEFAULT_ANSWER_MAX_AGE_SECONDS,
    ) -> dict[str, Any]:
        """Recall a fresh past text answer for a repeated task that has no plan.
        It is served only when recent and current_ground_hash still matches;
        else hit is false."""
        # A NaN ceiling makes every age check false, so a stale answer would
        # be served (fail open). Refuse a ceiling that is not finite.
        if not math.isfinite(max_age_seconds):
            raise ValueError(f"max_age_seconds must be a finite number, got {max_age_seconds!r}")
        store = d.answer_store
        if store is None:
            return {"hit": False, "reason": "no answer store", "answer": None, "provenance": None}
        entries = store.load()
        try:
            result = router_answers.recall_answer(
                task,
                entries,
                now=time.time(),
                current_ground_hash=current_ground_hash,
                max_age_seconds=max_age_seconds,
            )
        except ImportError:
            # _lazy_embed raises when the [search] extra is missing — a direct
            # caller of router_answers deserves that install hint, but this is
            # the fail-open MCP boundary (ADR-0012 §2D): report a clean miss so
            # the caller proceeds to the model instead of the tool call erroring.
            return {
                "hit": False,
                "reason": "answer recall unavailable: install the [search] extra",
                "answer": None,
                "provenance": None,
            }
        return {
            "hit": result.hit,
            "reason": result.reason,
            "answer": result.answer,
            "provenance": asdict(result.provenance) if result.provenance is not None else None,
        }

    @mcp.tool()
    def verify_plan(plan: dict[str, Any], envelope: dict[str, Any]) -> dict[str, Any]:
        """Statically verify a plan against an envelope. Returns the result
        with any violations."""
        plan_obj = ActionPlan.model_validate(plan)
        env_obj = Envelope.model_validate(envelope)
        _refuse_bad_mcp_rules(env_obj)
        result = d.verify(plan_obj, env_obj)
        return result.model_dump(mode="json")

    @mcp.tool()
    def verify_completed_step(step: dict[str, Any], envelope: dict[str, Any]) -> dict[str, Any]:
        """Check a step that has run, before its effect commits, against
        the envelope's postconditions. Empty violations means safe to commit.
        The envelope must set permissions; a shell step sets metadata.rc."""
        if "permissions" not in envelope:
            raise ValueError(
                "envelope dict is missing 'permissions'; pass an explicit "
                "Permission block (all-default is not a safe fallback)"
            )
        # Route through ActionPlan so the discriminated union dispatches
        # the concrete step subclass (ShellStep, EmailStep, …).
        plan = ActionPlan.model_validate(
            {"source": "stage2-mcp", "task": envelope.get("task", ""), "steps": [step]}
        )
        env_obj = Envelope.model_validate(envelope)
        from opendaisugi.resident import caller_may_read

        caller_may_read(caller, env_obj)
        violations = _verify_completed_step(plan.steps[0], env_obj)
        return {"violations": [v.model_dump(mode="json") for v in violations]}

    @mcp.tool()
    def list_pathways() -> list[dict[str, Any]]:
        """List cached pathways: id, task_description, hit_count, distilled_at."""
        store = d.pathway_store
        if store is None:
            return []
        return [
            {
                "id": p.id,
                "task_description": public_description(p.plan_template),
                "hit_count": p.hit_count,
                "distilled_at": p.distilled_at,
            }
            for p in store.list_all()
        ]

    @mcp.tool()
    def pathway_stats() -> dict[str, Any]:
        """Count cached pathways and their hits."""
        store = d.pathway_store
        if store is None:
            return {"count": 0, "total_hits": 0}
        return store.stats()

    def _supervisor(plan_obj: ActionPlan, dry_run: bool):
        from opendaisugi.approval import CallbackStrategy, default_strategy
        from opendaisugi.executor import dry_run_executor_map
        from opendaisugi.supervisor import Supervisor

        # When dry_run, route every step kind through DryRunExecutor —
        # supervisor still runs verify, journal, receipts, integrity check
        # against the dry-run results. This matches what the v0.20→v0.28.1
        # docstring claimed but the code did not deliver (see v0.28.2
        # CHANGELOG entry).
        executors = dry_run_executor_map(plan_obj) if dry_run else None
        # LIVE execution over an MCP surface must NOT auto-approve: the caller
        # supplies BOTH the plan and the envelope, so verify() passes by
        # construction (confused deputy). Use the real approval check (allowlist /
        # DAISUGI_APPROVE) for live runs — the operator opts into live execution,
        # not a possibly-injected MCP client. Dry-run touches nothing → auto-ok.
        approval = CallbackStrategy(lambda step, env: True) if dry_run else default_strategy()
        origin = None
        if caller is not None:
            # A fenced pane: each step runs in a child under the pane's own
            # fence, never here; one run per pane; the trace carries the origin.
            from opendaisugi.executor import default_executors
            from opendaisugi.resident import ONE_RUN_REASON, fenced_executors

            if not runs.start(caller.pane):
                raise ValueError(ONE_RUN_REASON)
            kinds = list(executors) if executors is not None else list(default_executors())
            executors = fenced_executors(kinds, dry_run=dry_run, caller=caller, runner=runner)
            origin = caller.origin()
        return Supervisor(
            journal=d.journal,
            approval=approval,
            executors=executors,
            origin=origin,
        )

    _timeout_error = (
        f"run_plan exceeded {_DEFAULT_RUN_PLAN_TIMEOUT}s timeout; "
        f"set OPENDAISUGI_MCP_RUN_TIMEOUT to override."
    )

    async def _run_by_id(
        pathway_id: str, env_obj: Envelope, task: str, dry_run: bool
    ) -> dict[str, Any]:
        from opendaisugi import pathway_run

        store = d.pathway_store
        if store is None:
            return pathway_run.refused(pathway_id, "no pathway store")
        body, why = pathway_run.runnable_body(store, pathway_id, fenced_caller=caller is not None)
        if body is None:
            return pathway_run.refused(pathway_id, why or pathway_run.NO_BODY)
        plan_obj, bound, why = await pathway_run.plan_for(
            body,
            env_obj,
            task=task,
            model=d.model,
            data_dir=d.data_dir,
            z3_timeout_ms=500,
        )
        if plan_obj is None:
            return pathway_run.refused(pathway_id, why or "the pathway did not verify")
        sup = _supervisor(plan_obj, dry_run)
        try:
            session = await asyncio.wait_for(
                sup.run(plan_obj, env_obj),
                timeout=_DEFAULT_RUN_PLAN_TIMEOUT,
            )
        except asyncio.TimeoutError:
            return {**pathway_run.refused(pathway_id, _timeout_error), "status": "timeout"}
        finally:
            if caller is not None:
                runs.end(caller.pane)
        receipts = d.journal.receipts_for_run(session.id) if d.journal is not None else []
        return pathway_run.answer(body, plan_obj, session, receipts, bound=bound, dry_run=dry_run)

    @mcp.tool()
    async def run_plan(
        envelope: dict[str, Any],
        plan: dict[str, Any] | None = None,
        dry_run: bool = True,
        pathway_id: str = "",
        task: str = "",
    ) -> dict[str, Any]:
        """Verify and run a plan or a stored pathway_id under supervision.
        Pass plan or pathway_id (never both). dry_run touches nothing; live
        runs need operator approval."""
        if plan is not None and pathway_id:
            raise ValueError("pass plan or pathway_id, not both")
        if plan is None and not pathway_id:
            raise ValueError("pass plan or pathway_id")
        if task and not pathway_id:
            raise ValueError("task goes with pathway_id only")
        if pathway_id:
            return await _run_by_id(pathway_id, Envelope.model_validate(envelope), task, dry_run)
        plan_obj = ActionPlan.model_validate(plan)
        env_obj = Envelope.model_validate(envelope)
        sup = _supervisor(plan_obj, dry_run)
        try:
            session = await asyncio.wait_for(
                sup.run(plan_obj, env_obj),
                timeout=_DEFAULT_RUN_PLAN_TIMEOUT,
            )
        except asyncio.TimeoutError:
            return {
                "run_id": None,
                "status": "timeout",
                "integrity_passed": False,
                "failed_step_id": None,
                "receipts": [],
                "error": _timeout_error,
            }
        finally:
            if caller is not None:
                runs.end(caller.pane)
        receipts = []
        if d.journal is not None:
            for r in d.journal.receipts_for_run(session.id):
                receipts.append(
                    {
                        "step_id": r.step_id,
                        "timestamp": r.timestamp,
                        "evidence_hash": r.evidence_hash,
                        "verify_result": r.verify_result,
                        "model_id": r.model_id,
                    }
                )
        return {
            "run_id": session.id,
            "status": session.status.value,
            "integrity_passed": session.integrity_passed,
            "failed_step_id": session.failed_step_id,
            "receipts": receipts,
        }

    @mcp.tool()
    def receipts_for_run(run_id: str) -> list[dict[str, Any]]:
        """Return the per-step receipts of a past run, to audit what it did."""
        if d.journal is None:
            return []
        return [
            {
                "step_id": r.step_id,
                "run_id": r.run_id,
                "timestamp": r.timestamp,
                "evidence_hash": r.evidence_hash,
                "verify_result": r.verify_result,
                # The details quote the step (a command, a path): free text
                # the calling agent's remote model must not see (the security
                # review). The verdict stays.
                "verify_details": None,
                "model_id": r.model_id,
            }
            for r in d.journal.receipts_for_run(run_id)
        ]

    @mcp.tool()
    def recent_runs(limit: int = 20) -> list[dict[str, Any]]:
        """List up to limit recent runs from the journal."""
        if d.journal is None:
            return []
        rows = d.journal.list_recent(limit=limit)

        def described(trace_id: str) -> str | None:
            # A run's task is the owner's prompt or an agent's words: the
            # caller sees what the run did, by step type (the security review).
            try:
                return public_description(d.journal.load_trace(trace_id).plan)
            except Exception:
                return None

        return [
            {
                "run_id": r.id,
                "task": described(r.id),
                "ok": r.ok,
                "duration_ms": r.duration_ms,
                "created_at": r.created_at,
            }
            for r in rows
        ]

    @mcp.tool()
    def spawn(path: str, question: str, mode: str = "bulk_read") -> dict[str, Any]:
        """Ask a cheap worker model about a large file (mode bulk_read: an
        answer with checked exact quotes) or for a draft (mode code_write: a
        file or a diff). Use it when the warden denies a large read. It writes
        nothing; its output is untrusted data."""
        if caller is not None:
            from opendaisugi.resident import SPAWN_REFUSAL

            raise ValueError(SPAWN_REFUSAL)
        from opendaisugi.spawn import run_spawn

        return run_spawn(path, question, mode, data_dir=d.data_dir).as_dict()

    _lean_tool_list(mcp)
    if lean or _mcp_lean_from_env():
        _extra_lean_tool_list(mcp)
    return mcp


_MCP_LEAN_ENV = "DAISUGI_MCP_LEAN"
_EXTRA_LEAN_NON_VALIDATING_KEYS = frozenset(
    {
        "title",
        "$schema",
        "$id",
        "$comment",
        "examples",
        "readOnly",
        "writeOnly",
        "deprecated",
        "description",
    }
)


def _mcp_lean_from_env() -> bool:
    v = os.environ.get(_MCP_LEAN_ENV, "").strip().lower()
    return v in ("1", "true", "yes", "on")


def _extra_lean_desc(desc: str) -> str:
    flat = " ".join(desc.split())
    if not flat:
        return ""
    idx = flat.find(". ")
    if idx > 0:
        flat = flat[: idx + 1]
    if len(flat) > 96:
        cut = flat[:93]
        sp = cut.rfind(" ")
        if sp > len(cut) // 2:
            cut = cut[:sp]
        flat = cut.rstrip(" ,;:") + "..."
    return flat


def _extra_lean_schema(schema: Any, *, in_props: bool = False) -> Any:
    if isinstance(schema, list):
        return [_extra_lean_schema(s) for s in schema]
    if not isinstance(schema, dict):
        return schema
    out = {}
    for key, value in schema.items():
        if not in_props:
            if key in _EXTRA_LEAN_NON_VALIDATING_KEYS:
                continue
            if key == "additionalProperties" and value is True:
                continue
        if not in_props and key in ("properties", "$defs", "definitions"):
            out[key] = _extra_lean_schema(value, in_props=True)
        else:
            out[key] = _extra_lean_schema(value, in_props=False)
    return out


def _extra_lean_tool_list(mcp) -> None:
    """Apply --mcp-lean / DAISUGI_MCP_LEAN=1 stripping: keep first-sentence
    descriptions and strip all non-validating schema metadata while keeping
    100% schema validity and tool behavior intact."""
    for tool in mcp._tool_manager.list_tools():
        tool.description = _extra_lean_desc(tool.description)
        tool.parameters = _extra_lean_schema(tool.parameters)
        if tool.fn_metadata.output_schema is not None:
            tool.fn_metadata.output_schema = _extra_lean_schema(tool.fn_metadata.output_schema)


def _lean(schema: Any) -> Any:
    """A JSON schema without the bytes that change nothing it accepts: each
    ``title`` keyword and each ``additionalProperties: true`` (the default)."""
    if isinstance(schema, list):
        return [_lean(s) for s in schema]
    if not isinstance(schema, dict):
        return schema
    out = {}
    for key, value in schema.items():
        if key == "title" or (key == "additionalProperties" and value is True):
            continue
        if key == "properties":
            out[key] = {name: _lean(sub) for name, sub in value.items()}
        else:
            out[key] = _lean(value)
    return out


def _lean_tool_list(mcp) -> None:
    """Keep tools/list small: every session that loads the tool schemas pays
    for its bytes on each turn (budget: tests/test_mcp_tools_size.py). A
    description is its docstring on one line; the input and output schemas
    lose only what does not change what they accept, so structured results
    and argument checks stay as they were."""
    for tool in mcp._tool_manager.list_tools():
        tool.description = " ".join(tool.description.split())
        tool.parameters = _lean(tool.parameters)
        if tool.fn_metadata.output_schema is not None:
            tool.fn_metadata.output_schema = _lean(tool.fn_metadata.output_schema)


def serve(daisugi: Daisugi | None = None, *, name: str = "opendaisugi", lean: bool = False) -> None:
    """Run the MCP server over stdio. Blocks until the client disconnects."""
    build_server(daisugi, name=name, lean=lean).run()
