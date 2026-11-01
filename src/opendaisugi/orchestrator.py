"""Orchestrator — run one prompt end to end, safely and within budget (v0.32).

The forward-looking composition root. Where the Gardener/``tend()`` looks
*backward* (successful traces → distilled pathways), the Orchestrator looks
*forward*: a prompt becomes a verified plan becomes a result. It ties together
the five orchestration units and reuses the existing runtime-assurance spine:

    prompt
      → Tier-0 reuse         (a distilled pathway already covers it? reuse it)
      → decompose            (LLM authors a typed-step DAG; verified vs envelope)
      → size                 (per-step difficulty → cheapest capable model)
      → supervised execute   (Supervisor re-verifies each step; budget-aware
                              executor downgrades the model live when the token
                              budget is tight and records actual spend)
      → synthesize           (collect step outputs → final answer)

Every stage that touches an LLM takes an injectable client so the whole pipeline
is unit-testable without a live model. The plan is verified before it runs and
each step is re-verified at execution time — the orchestrator adds routing and
assembly on top of the assurance guarantees, it does not weaken them.
"""

from __future__ import annotations

import asyncio
import logging
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from opendaisugi.approval import ApprovalStrategy, CallbackStrategy
from opendaisugi.budget import BudgetExceeded, BudgetReport, BudgetTracker
from opendaisugi.decomposer import _DEFAULT_MODEL as _DEFAULT_DECOMPOSE_MODEL
from opendaisugi.decomposer import decompose
from opendaisugi.delegating_executor import DelegatingExecutor
from opendaisugi.executor import ExecutorResult, default_executors
from opendaisugi.model_sizer import (
    DEFAULT_LADDER,
    ModelLadder,
    StepSizing,
    size_plan,
    size_step,
)
from opendaisugi.models import ActionPlan, Envelope
from opendaisugi.orchestration_executors import (
    MCPExecutor,
    MCPTransport,
    SkillExecutor,
    SkillHandler,
)
from opendaisugi.supervisor import Supervisor
from opendaisugi.synthesizer import _DEFAULT_MODEL as _DEFAULT_SYNTH_MODEL
from opendaisugi.synthesizer import SynthesisResult, synthesize
from opendaisugi.verify import verify

_log = logging.getLogger("opendaisugi.orchestrator")


def _task_step_prompt(step) -> str:
    """Prompt a TaskStep with its own subtask (free-form answer).

    Each task step answers its subtask independently; the synthesizer integrates
    all step outputs into the final answer. (Threading a step's upstream outputs
    into its prompt is a future enhancement — it needs the Supervisor to pass
    prior receipts; deferred to keep the injection boundary simple.)
    """
    prompt = getattr(step, "prompt", None)
    if prompt:
        return f"{prompt}\n\nComplete this subtask and respond with a direct, complete answer."
    return step.model_dump_json()


class BudgetAwareDelegatingExecutor(DelegatingExecutor):
    """A DelegatingExecutor whose model choice is checked by a live budget.

    This is where the token budget is enforced *during* a run. On each step:

    1. The step is sized against the tracker's *current* remaining budget (not a
       static up-front decision), honoring an explicit ``preferred_model`` as the
       starting rung and downgrading it when the budget is tight — the routing warden.
    2. If the tracker is in strict-budget mode and even the cheapest rung is
       unaffordable, the step fails *without* an LLM call — a clean stop rather
       than a silent overspend.
    3. Otherwise the call runs and its spend is recorded: the backend's actual
       ``usage`` when available, else the chosen rung's estimate, so the running
       total advances and later steps see the pressure.

    Each step's realized :class:`StepSizing` is appended to ``live_sizings`` so the
    orchestrator can report what actually ran (including downgrades), not the
    pre-run estimate.
    """

    def __init__(
        self,
        *,
        tracker: BudgetTracker,
        ladder: ModelLadder = DEFAULT_LADDER,
        prompt_template=None,
        json_mode: bool = False,
        **kwargs: Any,
    ) -> None:
        # A TaskStep is a natural-language subtask: prompt with the subtask text
        # (free-form answer), not the DelegatingExecutor evidence-JSON default.
        super().__init__(
            prompt_template=prompt_template or _task_step_prompt,
            json_mode=json_mode,
            **kwargs,
        )
        self.tracker = tracker
        self.ladder = ladder
        self.live_sizings: list[StepSizing] = []

    @property
    def parallel_safe(self) -> bool:
        """Whether this executor's task steps may run concurrently (v0.40).

        True only under an *unlimited* budget. Budget checking is inherently
        sequential — each step's model is downgraded on what prior steps spent —
        but with no budget ``remaining()`` is +inf, so ``size_step`` never
        downgrades and the model choice is order-independent: concurrent execution
        is then provably identical to sequential. A set budget stays sequential.
        """
        return self.tracker.total_tokens is None

    def run(self, step, *, timeout_s: int, max_output_bytes: int):
        sizing = size_step(
            step,
            ladder=self.ladder,
            budget=self.tracker,
            target_model=getattr(step, "preferred_model", None),
        )
        self.live_sizings.append(sizing)  # list.append is atomic; keyed by step_id later

        if self.tracker.strict and not sizing.affordable:
            return ExecutorResult(
                rc=1,
                stdout=f"budget exhausted: cannot afford step {step.id!r} at any tier",
                duration_ms=0.0,
                timed_out=False,
            )

        # Carry the sized model on a per-call step COPY (not a shared instance slot):
        # the parent's _resolve_model returns copy.preferred_model, so concurrent runs
        # never clobber each other's model. Attribution then comes off the RESULT.
        sized_step = step.model_copy(update={"preferred_model": sizing.model})
        result = super().run(sized_step, timeout_s=timeout_s, max_output_bytes=max_output_bytes)
        tokens = result.tokens if result.tokens is not None else sizing.est_tokens
        try:
            self.tracker.record(
                step_id=step.id,
                model=result.model or sizing.model,
                tokens=tokens,
                cost_usd=result.cost_usd,
            )
        except BudgetExceeded:
            # strict_budget: the spend is already counted (tracker exhausted → the
            # next step's pre-warden stops and synthesis goes deterministic). Keep
            # THIS step's completed result rather than discarding it as an error.
            pass
        return result


@dataclass
class OrchestrationResult:
    """Everything the orchestration produced, for the caller and the CLI."""

    prompt: str
    plan: ActionPlan
    session: Any  # RunSession
    final_answer: str
    sizings: list[StepSizing]
    budget: BudgetReport
    reused_pathway: bool
    used_llm_synthesis: bool

    @property
    def status(self) -> str:
        return self.session.status.value


def _model_is_local(model: str, data_dir: "str | None" = None) -> bool:
    """Whether the model's requests stay local: its wire goes to exactly an
    endpoint `daisugi tiers setup` recorded in ``data_dir`` (model_locality,
    the one allow-list)."""
    from opendaisugi.model_locality import model_is_local

    return model_is_local(model, data_dir=data_dir)


class Orchestrator:
    """Runs a prompt end to end via decompose → size → execute → synthesize."""

    def __init__(
        self,
        *,
        ladder: ModelLadder = DEFAULT_LADDER,
        skill_handlers: dict[str, SkillHandler] | None = None,
        mcp_transport: MCPTransport | None = None,
        available_mcp_tools: list[str] | None = None,
        pathway_store: Any | None = None,
        journal: Any | None = None,
        decompose_model: str = _DEFAULT_DECOMPOSE_MODEL,
        synth_model: str = _DEFAULT_SYNTH_MODEL,
        backend: str | None = None,
        z3_timeout_ms: int = 500,
        pathway_threshold: float | None = None,
        endpoint_overrides: "dict[str, dict[str, Any]] | None" = None,
        step_timeout_s: int = 180,
        max_parallel: int = 1,
        agent: str = "claude",
        agent_tokens: int | None = None,
        agent_turns: int | None = None,
        fenced_caller: bool = False,
        caller=None,
    ) -> None:
        self.ladder = ladder
        # The fenced caller itself (resident.PaneCaller), when there is one:
        # a reused pathway's context parameters bind from its pane, else
        # from this process (context_params.caller_context).
        self.caller = caller
        # Whether the caller is known for certain to run under a fence. A
        # fenced_only pathway is reused only then (security condition 3).
        # orchestrate runs in the caller's own process, where nothing proves
        # it (a variable anyone can set does not), so the default is False.
        self.fenced_caller = fenced_caller
        # The budget of each agentic step's tree (None: no budget).
        self.agent_tokens = agent_tokens
        self.agent_turns = agent_turns
        # The runtime of agentic steps: a reused delegated pathway carries
        # them, so this map needs an agentic executor too.
        self.agent = agent
        # >1 lets the Supervisor run independent deterministic steps concurrently
        # (opt-in; default 1 = sequential).
        self.max_parallel = max_parallel
        # LLM-backed task steps need far longer than the shell-oriented 30s
        # Supervisor default — a frontier model can take a minute-plus per step.
        self.step_timeout_s = step_timeout_s
        self.skill_handlers = dict(skill_handlers or {})
        self.mcp_transport = mcp_transport
        # The transport is opaque (no introspectable tool list), so the caller
        # declares which server/tool values the decomposer may emit.
        self.available_mcp_tools = (
            list(available_mcp_tools) if available_mcp_tools is not None else None
        )
        self.pathway_store = pathway_store
        self.journal = journal
        self.decompose_model = decompose_model
        self.synth_model = synth_model
        self.backend = backend
        self.z3_timeout_ms = z3_timeout_ms
        # None resolves the active backend's reuse threshold once (ADR-0018).
        if pathway_threshold is None:
            from opendaisugi._search import active_threshold

            pathway_threshold = active_threshold()
        self.pathway_threshold = pathway_threshold
        # Per-model endpoint settings (api_base/api_key) threaded into the task
        # executor so a local rung's model reaches its endpoint.
        self.endpoint_overrides = dict(endpoint_overrides or {})

    async def _maybe_reuse(
        self, prompt: str, *, envelope: Envelope, client: Any | None = None
    ) -> ActionPlan | None:
        """Tier-0: find a distilled pathway whose plan covers ``prompt`` (D6).

        Frozen pathways return their template (deep-copied); typed pathways (ADR-0008)
        bind their holes for ``prompt`` and re-verify — always against the *caller's*
        ``envelope`` (the authorization ceiling), never the pathway's own. The caller
        re-verifies the returned plan too, so binding never widens authorization.
        """
        if self.pathway_store is None:
            return None
        try:
            match = await asyncio.to_thread(
                self.pathway_store.find, prompt, threshold=self.pathway_threshold
            )
        except Exception as exc:  # store/embedder issues must not break orchestration
            _log.warning("orchestrate.pathway_lookup_failed", extra={"error": str(exc)})
            match = None
        if match is None:
            return None
        _log.info("orchestrate.reuse_pathway", extra={"pathway_id": match.pathway.id})
        # The plan runs on this box: the pathway's local body, the commands as
        # captured (security round 3). Only a model whose requests stay local may
        # bind its parameters; it sees the observed values.
        from opendaisugi.context_params import caller_context
        from opendaisugi.pathway_local import local_pathway

        # Context parameters bind from the caller's own context, never from
        # the prompt (step 3).
        if self.fenced_caller:
            bind_ctx = caller_context(caller=self.caller) if self.caller is not None else {}
        else:
            bind_ctx = caller_context()
        body = local_pathway(self.pathway_store, match.pathway.id, context=bind_ctx)
        if body is None:
            # No local body (a registry pull, an old row): the public row is
            # not a runnable plan, so nothing is reused; plan fresh (the security review).
            return None
        if (body.fenced_only or match.pathway.fenced_only) and not self.fenced_caller:
            # Distilled from a fenced pane's work: it runs only under a fence
            # (security condition 3). For any other caller it is no reuse.
            return None
        data_dir = getattr(self.pathway_store, "_db_path", None)
        data_dir = (
            None if data_dir is None or str(data_dir) == ":memory:" else Path(data_dir).parent
        )
        if not body.parameters or not _model_is_local(self.decompose_model, data_dir):
            # Frozen. Deep-copy: sizing mutates preferred_model, and the store's
            # template is shared/cached — mutating it would corrupt it.
            return body.plan_template.model_copy(deep=True)
        # Typed skill: bind the holes for this task, re-verified against the caller's
        # envelope; falls back to the frozen template on any bind/verify failure.
        from opendaisugi import pathway_bind

        return await pathway_bind.bind_parameters(
            body,
            prompt,
            envelope=envelope,
            model=self.decompose_model,
            z3_timeout_ms=self.z3_timeout_ms,
            client=client,
            backend=self.backend,
        )

    async def orchestrate(
        self,
        prompt: str,
        *,
        envelope: Envelope,
        budget_tokens: int | None = None,
        strict: bool | None = None,
        strict_budget: bool = False,
        synth_llm: bool = True,
        decompose_client: Any | None = None,
        synth_client: Any | None = None,
        approval: ApprovalStrategy | None = None,
    ) -> OrchestrationResult:
        """Run ``prompt`` to a final answer within an optional token budget.

        ``envelope`` is the authorization boundary — the decomposed plan must
        verify against it and each step is re-verified before execution. Steps
        are auto-approved by default (the verified envelope is the authorization);
        pass ``approval=`` to warden execution differently.

        ``budget_tokens`` bounds the *mid-plan step routing*: each executed step is
        sized against what remains and downgraded when tight. The decompose and
        synthesize calls that bracket the run are orchestration overhead and are
        not drawn from this budget. ``strict_budget=True`` makes a step whose
        cheapest tier is still unaffordable fail cleanly instead of overspending
        (default is graceful downgrade). ``strict`` controls *verification*
        strictness, a separate axis.

        ``synth_llm=False`` assembles the final answer deterministically from the
        step outputs instead of calling a model. Combined with a reused
        deterministic pathway (decompose skipped, shell/file/network steps run
        without inference) it yields a run that touches no model at all.
        """
        tracker = BudgetTracker(total_tokens=budget_tokens, strict=strict_budget)

        # The caller's ``envelope`` is the authorization ceiling for BOTH paths.
        run_envelope = envelope
        reused = False
        plan = await self._maybe_reuse(prompt, envelope=envelope, client=decompose_client)
        if plan is not None:
            # A reused pathway is only trusted if it verifies against the CALLER's
            # envelope — never its own (possibly broader) distillation envelope.
            # Otherwise a prompt matching a pathway with file_write/network could
            # run outside the read-only boundary the caller asked for. If it
            # doesn't fit, fall through and decompose fresh under the envelope.
            if verify(plan, envelope, z3_timeout_ms=self.z3_timeout_ms).ok:
                reused = True
            else:
                _log.info("orchestrate.reuse_rejected_by_caller_envelope")
                plan = None
        if not reused:
            # Ground the decomposer in what can actually run: only skills with a
            # registered handler, and (if the caller declared them) MCP tools.
            plan = await decompose(
                prompt,
                model=self.decompose_model,
                client=decompose_client,
                backend=self.backend,
                envelope=envelope,
                z3_timeout_ms=self.z3_timeout_ms,
                available_skills=list(self.skill_handlers),
                available_mcp_tools=self.available_mcp_tools,
            )

        # Static, budget-free sizing = the capability plan (difficulty → cheapest
        # capable model). It sets each task step's preferred_model. The live,
        # budget-checked routing happens in the executor and is reported back below.
        planned = size_plan(plan, ladder=self.ladder)
        _apply_preferred_models(plan, planned)

        task_executor = BudgetAwareDelegatingExecutor(
            tracker=tracker,
            ladder=self.ladder,
            backend=self.backend,
            endpoint_overrides=self.endpoint_overrides,
        )
        executors = default_executors()
        executors["task"] = task_executor
        # B5 composition (pathway-as-skill) is available as a MECHANISM in
        # `compose.py` but is NOT auto-wired here yet: a safety review showed that
        # auto-exposing pathways as skills without stamping each SkillStep's
        # contract_envelope (for the subsumption proof) and routing composed
        # sub-steps through the Supervisor's per-step verify would create a latent
        # gap. It is also currently unreachable (the decomposer isn't told pathway
        # ids). Wiring it safely is a scoped follow-up (ADR-0008).
        executors["skill"] = SkillExecutor(handlers=self.skill_handlers)
        executors["mcp"] = MCPExecutor(transport=self.mcp_transport)
        from opendaisugi.agent_profiles import configured_table
        from opendaisugi.agentic_executor import AgenticExecutor

        executors["agentic"] = AgenticExecutor(
            envelope=run_envelope,
            runtime=self.agent,
            profiles=configured_table(),
            tokens=self.agent_tokens,
            turns=self.agent_turns,
        )

        supervisor = Supervisor(
            executors=executors,
            approval=approval or CallbackStrategy(lambda step, env: True),
            journal=self.journal,
            z3_timeout_ms=self.z3_timeout_ms,
            step_timeout_s=self.step_timeout_s,
            strict=strict,
            max_parallel=self.max_parallel,
        )
        session = await supervisor.run(plan, run_envelope)

        # Report what actually ran: overlay each task step's realized sizing
        # (incl. any budget downgrade) over the capability plan.
        realized = {s.step_id: s for s in task_executor.live_sizings}
        sizings = [realized.get(s.step_id, s) for s in planned]

        # Assemble deterministically when the caller asked for an inference-free
        # run (synth_llm=False) or the budget is spent — either way, don't spend
        # tokens on final assembly. On a reused deterministic pathway this makes
        # the whole run touch no model at all.
        use_llm = synth_llm and not tracker.exhausted()
        synth: SynthesisResult = await synthesize(
            prompt,
            session,
            plan,
            model=self.synth_model,
            client=synth_client,
            backend=self.backend,
            use_llm=use_llm,
        )

        return OrchestrationResult(
            prompt=prompt,
            plan=plan,
            session=session,
            final_answer=synth.answer,
            sizings=sizings,
            budget=tracker.report(),
            reused_pathway=reused,
            used_llm_synthesis=synth.used_llm,
        )


def _apply_preferred_models(plan: ActionPlan, sizings: list[StepSizing]) -> None:
    """Set ``preferred_model`` on task steps from their sizing.

    Only task steps are delegated to an LLM, so only they carry a model hint;
    other kinds run on their own (non-LLM) executors and ignore it. Keeping the
    hint off non-task steps also avoids tripping the physical-stakes delegation
    check on a future robotics orchestration.
    """
    by_id = {s.step_id: s for s in sizings}
    for step in plan.steps:
        if getattr(step, "type", None) != "task":
            continue
        sizing = by_id.get(step.id)
        if sizing is not None:
            step.preferred_model = sizing.model


__all__ = ["BudgetAwareDelegatingExecutor", "OrchestrationResult", "Orchestrator"]
