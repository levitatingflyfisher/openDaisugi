"""Pydantic data models for opendaisugi."""

from __future__ import annotations

import ast
import hashlib
import json
import math
from typing import Annotated, Any, Literal
from uuid import uuid4

from pydantic import (
    BaseModel,
    Field,
    PrivateAttr,
    ValidationError,
    WithJsonSchema,
    field_validator,
    model_validator,
)
from pydantic.json_schema import SkipJsonSchema

from opendaisugi.predicate import Expression


def compute_evidence_hash(evidence: dict[str, Any]) -> str:
    """Content-addressed sha256 of an evidence dict.

    Canonical JSON (sorted keys, stable separators, str-fallback) so identical
    content hashes identically regardless of authoring order. Used by Receipt
    to content-address the evidence of a step's execution. v0.18.0+.
    """
    canonical = json.dumps(evidence, sort_keys=True, separators=(",", ":"), default=str)
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


# v0.13.0: names treated as shell interpreters for policy purposes. A command
# whose head matches one of these can carry its dangerous action in an argument
# (``sh -c "rm -rf /"``, ``find / -delete``, ``xargs rm``, ``python -c "..."``)
# that static verification cannot prove safe — the interpreter's semantics are
# outside the envelope algebra's scope (deferred to v0.14+ semantic recursion).
# Envelope.shell_interpreter_policy governs what the tool does when one of
# these appears in shell_allowlist.
SHELL_INTERPRETERS: frozenset[str] = frozenset(
    {
        "sh",
        "bash",
        "zsh",
        "fish",
        "dash",
        "ksh",
        "csh",
        "tcsh",
        "xargs",
        "find",
        "python",
        "python3",
        "python2",
        "perl",
        "ruby",
        "node",
        "deno",
        "make",
        "awk",
        "gawk",
        "sed",
        "eval",
        "exec",
        "source",
        "env",  # env VAR=val CMD — indirect invocation
        # ADR-0014 transparent wrappers: run CMD with an adjusted execution
        # context; the wrapped command is extracted and recursively verified.
        "timeout",
        "nice",
        "nohup",
        "time",
        "stdbuf",
        "command",
        "setsid",
        "ionice",
        # ADR-0014 opaque wrappers: privilege changes / re-execution loops —
        # not worth a subtle transparent parse; strict policy rejects them.
        "sudo",
        "doas",
        "watch",
        # Wrappers whose inner command nothing unwraps: opaque like the above.
        "chroot",
        "flock",
        "busybox",
        "script",
        "parallel",
        "coproc",
        "trap",
        # Heads that run the command they are given and nothing unwraps.
        "systemd-run",
        "screen",
        "unbuffer",
        "expect",
        "runuser",
        "taskset",
        "chrt",
        "prlimit",
        "unshare",
        "nsenter",
        "entr",
        "batch",
    }
)


class McpRule(BaseModel):
    """An argument rule for one MCP tool (or a glob of tools).

    ``tool`` is a ``server/tool`` pattern. ``args`` are predicate expressions
    that see the call's arguments object as their scope. ``known`` lists the
    top-level argument keys the call may carry; ``None`` means the top-level
    keys the expressions in ``args`` name.
    """

    tool: str
    # The prompt schema shows plain objects: the predicate union is long, and
    # the envelope prompt already teaches the algebra in prose.
    args: Annotated[
        list[Expression],
        WithJsonSchema({"type": "array", "items": {"type": "object"}}),
    ] = Field(default_factory=list)
    known: list[str] | None = None


class Permission(BaseModel):
    """What actions are permitted for a verified plan."""

    file_read: list[str] = Field(
        default_factory=list, description="Glob patterns of readable paths"
    )
    file_write: list[str] = Field(
        default_factory=list, description="Glob patterns of writable paths"
    )
    network: bool = False
    network_hosts: list[str] = Field(
        default_factory=list,
        description="If non-empty, restrict NetworkStep URLs to these hosts. Empty list = any host (when network=True).",
    )
    shell: bool = False
    shell_allowlist: list[str] = Field(
        default_factory=list, description="Allowed shell commands when shell=True"
    )
    # v0.40: opt-in compound-shell decomposition. When True, the verifier may
    # decompose a metacharacter-bearing command (pipes, &&/||/;, newlines) into
    # its simple commands and verify EACH head against shell_allowlist, instead
    # of the unconditional metachar rejection. Kept off by default so a plan's
    # verdict stays a pure function of (plan, envelope): with the field True but
    # the shell parser (opendaisugi[shell]) absent, the step is REJECTED
    # (fail-closed on a missing capability), never silently blanket-rejected.
    # Substitution, redirection, non-literal heads and command-taking wrappers
    # are always rejected — see shell_decompose.decompose_command.
    shell_allow_decomposition: bool = False
    # v0.32: MCP tool allowlist for MCPStep. Entries are ``server/tool`` (glob-able,
    # e.g. ``github/*``). Deny-by-default: an empty list admits NO MCP tool, so an
    # MCPStep only verifies against an envelope that explicitly names its tool.
    mcp_allowlist: list[str] = Field(
        default_factory=list,
        description="Allowed MCP tools as 'server/tool' (glob-able) for MCPStep. Empty = none permitted.",
    )
    mcp_rules: list[McpRule] = Field(
        default_factory=list,
        description="Per-tool argument rules for MCP calls (MP-1). A tool a rule names is "
        "decided by its rules alone.",
    )
    custom_step_allowlist: list[str] = Field(
        default_factory=list,
        description="Custom @step_type names this envelope explicitly permits. Under "
        "strict mode an unknown step type is rejected unless listed here "
        "(a kit declares its own domain step types, e.g. 'approach_dish').",
    )
    max_execution_time_s: int = 30
    max_output_size_mb: int = 10

    # v0.8.0: Robotics permissions. All optional — default preserves non-robot envelopes.
    workspace_bounds: tuple[tuple[float, float, float], tuple[float, float, float]] | None = Field(
        default=None,
        description="(xyz_min, xyz_max) AABB constraining end-effector position in world frame.",
    )
    obstacles: list[tuple[tuple[float, float, float], tuple[float, float, float]]] = Field(
        default_factory=list,
        description="List of (xyz_min, xyz_max) AABBs the trajectory must not penetrate.",
    )
    velocity_limit: float | None = Field(
        default=None,
        description="Per-joint maximum velocity in rad/s. None = no velocity constraint.",
    )
    joint_limits: dict[str, tuple[float, float]] = Field(
        default_factory=dict,
        description="joint_name -> (min_rad, max_rad). Empty dict = defer to MJCF-declared limits.",
    )
    torque_limit: float | None = Field(
        default=None,
        description="Per-joint torque bound in Nm. Verified at simulator rollout time, not by Z3.",
    )


class Invariant(BaseModel):
    """A property that must hold throughout execution."""

    type: str  # e.g. "file_unchanged", "no_side_effects"
    target: str | None = None
    scope: str | None = None
    description: str
    expr: Any | None = None
    enforce: bool = True


class Postcondition(BaseModel):
    """A property that must hold on plan output."""

    type: str
    path: str | None = None
    expected: int | None = None
    min: int | None = None
    max: int | None = None
    description: str | None = None
    expr: Any | None = None
    enforce: bool = True


class FallbackStrategy(BaseModel):
    """What to do if verification fails at runtime (v0.1+ enforces this)."""

    strategy: str = "tier2_recompute"
    model: str = "anthropic/claude-sonnet-4-20250514"
    include_refinement: bool = True


class Envelope(BaseModel):
    """A checkable safety specification generated per-task.

    Constrains what actions an action-proposing system is allowed to propose
    for a given task. Verified against proposed action plans before execution.

    Note: `parent_envelope` and `tightening_only` are carried for forward-compat
    with v0.1 envelope inheritance. v0.0.1 does not enforce inheritance.
    `summary` is set when the caller passes `summarize=True` to
    `generate_envelope` (v0.1.2+); otherwise it remains None.
    """

    id: str = Field(default_factory=lambda: f"env_{uuid4().hex[:8]}")
    generated_by: str
    task: str
    permissions: Permission
    invariants: list[Invariant] = Field(default_factory=list)
    postconditions: list[Postcondition] = Field(default_factory=list)
    fallback: FallbackStrategy = Field(default_factory=FallbackStrategy)
    parent_envelope: str | None = None
    tightening_only: bool = True
    summary: str | None = Field(
        default=None,
        max_length=80,
        description="Optional one-line human-readable summary (v0.1.2+).",
    )
    cache_key: str | None = Field(
        default=None,
        description="Stamped by generate_envelope() at creation time (v0.2.1+). "
        "None for hand-built envelopes.",
    )
    stakes: Literal["low", "medium", "high", "physical"] = Field(
        default="low",
        description=(
            "Stakes level (v0.9.0+); 'physical' locks out probabilistic primitives "
            "like llm_check so robotics envelopes rely on sound primitives only."
        ),
    )
    shell_interpreter_policy: Literal["surface", "strict", "allow"] = Field(
        default="surface",
        description=(
            "v0.13.0+: what to do when shell_allowlist contains a name in "
            "SHELL_INTERPRETERS (sh/bash/xargs/find/python/make/...). "
            "'surface' (default) flags the interpreter in "
            "SubsumptionResult.unverified_invariants so the caller knows "
            "static verification can't prove interpreter-argument safety. "
            "'strict' (outer only) causes subsumption to fail when inner's "
            "allowlist admits an interpreter — use for high-trust delegation "
            "where the caller refuses unverified interpreter paths. 'allow' "
            "suppresses surfacing — the user has considered the interpreter "
            "and accepts the residual risk."
        ),
    )
    # The time, in seconds since the Unix epoch, after which this envelope
    # starts no new work. A child's deadline is at or before its parent's
    # (tree.edge_ok). It is set by the starter, not by a model, so it is left
    # out of the JSON schema a model sees, and out of every dump when absent:
    # an envelope without one dumps the same bytes as before the field was
    # added.
    deadline: SkipJsonSchema[float | None] = Field(default=None, exclude_if=lambda v: v is None)

    @model_validator(mode="after")
    def _numbers_are_finite(self) -> "Envelope":
        # A NaN limit dumps as null, which reads as "no limit": see
        # non_finite_error. Nested in another model, pydantic gives these
        # errors that model's title and puts its place in front.
        bad = non_finite_error(self, "Envelope")
        if bad is not None:
            raise bad
        return self


class StepBase(BaseModel):
    id: str
    depends_on: list[str] = Field(default_factory=list)
    metadata: dict[str, Any] = Field(
        default_factory=dict,
        description="Open bag for agent-authored fields (email body, signature, etc.). v0.9.0+",
    )
    postcondition: "Postcondition | None" = Field(
        default=None,
        description=(
            "Optional per-step postcondition evaluated after execution. The "
            "supervisor feeds execution evidence to the check; the boolean "
            "result lands in the step's Receipt.verify_result. None means "
            "'execution-happened-is-enough' — the receipt is still written so "
            "the run-end integrity check sees it. v0.18.0+"
        ),
    )
    preferred_model: str | None = Field(
        default=None,
        description=(
            "Optional hint to the supervisor: when this step is delegated to "
            "an LLM-backed executor, prefer this model (e.g. 'haiku', "
            "'sonnet', 'opus'). Ignored by non-LLM executors. Honored by "
            "DelegatingExecutor; physical-stakes envelopes refuse delegation "
            "outright (see _check_delegation_safety in verify.py). v0.19+"
        ),
    )


STEP_TYPE_REGISTRY: "dict[str, type[StepBase]]" = {}


def step_type(cls=None, *, override: bool = False):
    """Register a step class so the verifier/supervisor/parser understand it.

    The class's ``type`` field default is the registry key. Enables agent-
    authored Pydantic step subclasses to participate in verification and
    execution without in-tree edits.

    Usage:
        @step_type                       # standard registration
        class DraftEmail(StepBase):
            type: Literal["draft_email"] = "draft_email"

        @step_type(override=True)        # explicit override of an existing key
        class CustomShell(StepBase):
            type: Literal["shell"] = "shell"

    Raises ValueError if the discriminator is already registered to a
    different class and ``override=True`` was not passed. This prevents
    a misbehaving or adversarial third-party kit from silently shadowing
    a built-in step type. Re-registering the same class is idempotent.
    """

    def _do_register(c):
        default = c.model_fields["type"].default
        existing = STEP_TYPE_REGISTRY.get(default)
        if existing is not None and existing is not c and not override:
            raise ValueError(
                f"step_type collision: '{default}' is already registered to "
                f"{existing.__module__}.{existing.__name__}; pass "
                f"@step_type(override=True) to replace it deliberately."
            )
        STEP_TYPE_REGISTRY[default] = c
        return c

    if cls is None:
        # Called with kwargs: @step_type(override=True)
        return _do_register
    # Called bare: @step_type
    return _do_register(cls)


def get_step_type_registry() -> "dict[str, type[StepBase]]":
    """Return a copy of the registered step-type mapping."""
    return dict(STEP_TYPE_REGISTRY)


def non_finite_error(reply: BaseModel, title: str) -> ValidationError | None:
    """The schema error for a model value that holds NaN, Infinity or -Infinity.

    Envelope and ActionPlan raise it from their own validation, so no reader
    of an envelope or plan (a file, a store row, a bundle, a model reply)
    takes such a number. The LLM clients run it on every other reply model.

    Pydantic's float fields accept NaN and the infinities, and a stored NaN
    dumps as null, which reads as "no limit". So a model reply with a number
    that is not finite is schema-invalid: one ``finite_number`` error per such
    number, at its place in the validated reply's ``model_dump()``, in
    document order. The dump covers Any-typed data and steps decoded from
    text too. None when every number is finite.
    """
    errors: list[dict[str, Any]] = []
    stack: list[tuple[tuple[Any, ...], Any]] = [((), reply.model_dump())]
    while stack:
        loc, value = stack.pop()
        if isinstance(value, float):
            if not math.isfinite(value):
                errors.append({"type": "finite_number", "loc": loc, "input": value})
        elif isinstance(value, dict):
            items = [(k if isinstance(k, (str, int)) else str(k), v) for k, v in value.items()]
            stack.extend(((*loc, k), v) for k, v in reversed(items))
        elif isinstance(value, (list, tuple)):
            stack.extend(((*loc, i), v) for i, v in reversed(list(enumerate(value))))
    if not errors:
        return None
    return ValidationError.from_exception_data(title, errors)


_DICT_TEXT_MAX = 65_536


def decode_dict_text(text: str) -> dict | None:
    """Decode text that holds one dict, as JSON or as a Python literal.

    Returns None for anything else: text longer than the cap, text that is
    not a dict, text nested too deep, or text that is not a literal at all.
    ``ast.literal_eval`` reads literals only and never runs code.
    """
    if len(text) > _DICT_TEXT_MAX:
        return None
    body = text.strip()
    if not body.startswith("{"):
        return None
    for parse in (json.loads, ast.literal_eval):
        try:
            value = parse(body)
        except (ValueError, SyntaxError, TypeError, RecursionError, MemoryError):
            continue
        if isinstance(value, dict):
            return value
    return None


def coerce_step(v):
    """Hand-dispatch a step-shaped input to the right ``StepBase`` subclass.

    Used by ``ActionPlan._dispatch_steps`` and ``RefinementRecord._dispatch_step``
    so agent-authored step types round-trip through JSON serialization without
    losing their concrete class. Already-instantiated ``StepBase`` subclasses
    pass through unchanged.
    """
    if v is None or isinstance(v, StepBase):
        return v
    if isinstance(v, str):
        # A model can send a step as a string that holds the step's dict,
        # as JSON or as a Python literal. Decode it once. The decoded dict
        # still goes through the step type's own validation.
        decoded = decode_dict_text(v)
        if decoded is not None and decoded.get("type") in STEP_TYPE_REGISTRY:
            v = decoded
    if isinstance(v, dict) and "type" in v:
        subclass = STEP_TYPE_REGISTRY.get(v["type"])
        if subclass is not None:
            return subclass.model_validate(v)
    return v


@step_type
class ShellStep(StepBase):
    """A shell command step."""

    type: Literal["shell"] = "shell"
    command: str


@step_type
class FileReadStep(StepBase):
    """A file read step."""

    type: Literal["file_read"] = "file_read"
    path: str


@step_type
class FileWriteStep(StepBase):
    """A file write step."""

    type: Literal["file_write"] = "file_write"
    path: str
    content: str


@step_type
class NetworkStep(StepBase):
    """An HTTP network step."""

    type: Literal["network"] = "network"
    url: str
    method: Literal["GET"] = "GET"
    headers: dict[str, str] = Field(default_factory=dict)
    _is_web_search: bool = PrivateAttr(default=False)
    _allowed_domains: Any = PrivateAttr(default=None)

    def mark_web_search(self, allowed_domains: Any = None) -> None:
        """Mark this step as originating from a plain WebSearch query."""
        self._is_web_search = True
        self._allowed_domains = allowed_domains


@step_type
class JointMoveStep(StepBase):
    """Move specified joints to target positions. v0.8+ robotics."""

    type: Literal["joint_move"] = "joint_move"
    joint_targets: dict[str, float]
    duration_s: float = 1.0
    velocity_scale: float = Field(default=1.0, ge=0.0, le=1.0)


@step_type
class CartesianMoveStep(StepBase):
    """Move end-effector to a target pose in world frame. v0.8+ robotics."""

    type: Literal["cartesian_move"] = "cartesian_move"
    target_position: tuple[float, float, float]
    target_orientation: tuple[float, float, float, float] | None = None
    duration_s: float = 1.0
    velocity_scale: float = Field(default=1.0, ge=0.0, le=1.0)


@step_type
class GripperStep(StepBase):
    """Binary gripper open/close. v0.8+ robotics."""

    type: Literal["gripper"] = "gripper"
    action: Literal["open", "close"]
    hold_s: float = 0.2


@step_type
class SimulationResetStep(StepBase):
    """Reset the simulator to initial conditions. v0.8+ robotics."""

    type: Literal["sim_reset"] = "sim_reset"
    seed: int | None = None


@step_type
class VLAStep(StepBase):
    """A skill executed by a Vision-Language-Action policy. v0.26+

    Treats the VLA (Physical Intelligence π0/π0.5, an LeRobot policy, any
    visuomotor controller) as an opaque motor primitive. Individual actions
    inside the rollout aren't visible to the verifier — what's verified is
    the envelope around the rollout: workspace bounds (via the v0.8 Z3
    trajectory check on ``target_pose``), max action count, final-pose
    postconditions, and the v0.18 integrity guarantee that the VLA actually
    produced a receipt.

    Two reasons for the opaque framing:
    1. VLAs run at 30Hz; per-action verify would 50× the warden latency.
    2. The verifier doesn't have anything useful to say at the per-action
       level — the controller already enforces joint limits.

    The receipt's evidence carries the rollout summary (action count,
    final pose, contact summary) so post-hoc analysis (and the Gardener's
    selection signal) still operates on what the skill produced.
    """

    type: Literal["vla"] = "vla"
    task: str
    target_pose: tuple[float, float, float] | None = None
    max_actions: int = 50
    timeout_s: float = 5.0


@step_type
class TaskStep(StepBase):
    """A natural-language subtask delegated to an LLM. v0.32 orchestration.

    The workhorse of a decomposed prompt: the orchestrator sizes each TaskStep
    to a model (via ``preferred_model``) and runs it through an LLM-backed
    executor. It is a **pure-reasoning leaf** — it carries no capability field
    (no command/path/url), so it structurally cannot touch the shell, disk, or
    network. Its output is consumed only by the synthesizer; openDaisugi never
    splices a step's output into a downstream command string, which removes the
    prompt-injection → privileged-execution path by construction. Physical-stakes
    envelopes refuse delegation outright (verify._check_delegation_safety).
    """

    type: Literal["task"] = "task"
    prompt: str


@step_type
class AgenticStep(StepBase):
    """A tool-using subtask delegated to an agent runtime. Roadmap Stage 2.

    The counterpart of :class:`TaskStep`: where TaskStep is a pure-reasoning
    leaf that structurally cannot act, AgenticStep is *allowed* to act — in a
    real working directory, with real tools — and precisely because of that
    it never rides the pure-reasoning exemption. Enforcement is defense in
    depth (ADR-0007): statically, the verifier proves every requested tool
    maps to a capability the caller's envelope grants (the envelope is the
    authorization ceiling — the caller's, never the callee's); at run time,
    the executor wires the call-time warden into the sub-agent's own hook
    configuration, supplied from outside anything the sub-agent can write.

    ``tools`` are host tool names (``Read``, ``Bash``, ``Write``, ``Edit``,
    ``Glob``, ``Grep``, ``WebFetch``, ``WebSearch``). An empty list is
    rejected by the verifier — a tool-less agentic step is a TaskStep.
    ``workspace`` is the real directory the sub-agent runs in and must be
    inside the envelope's ``file_read`` globs.
    """

    type: Literal["agentic"] = "agentic"
    prompt: str
    workspace: str
    tools: list[str] = Field(default_factory=list)
    max_turns: int | None = None
    # The sub-agent's own envelope, narrower than the caller's. The executor
    # proves it fits (tree.edge_ok) before the sub-agent starts; absent, the
    # sub-agent restates the caller's envelope. The planner sets it, not a
    # model, so the JSON schema a model sees leaves it out, and a step
    # without one dumps the same bytes as before the field was added.
    child_envelope: SkipJsonSchema[Envelope | None] = Field(
        default=None, exclude_if=lambda v: v is None
    )
    # The operator's agent profile the sub-agent runs on (config.yaml's
    # agent_profiles): a name, never a URL or a key. Absent is the built-in
    # profile, the run's own runtime. Hidden like child_envelope.
    profile: SkipJsonSchema[str | None] = Field(default=None, exclude_if=lambda v: v is None)


@step_type
class SkillStep(StepBase):
    """Invoke a named skill / distilled pathway. v0.32 orchestration.

    The "repeated prompts via skills" half. ``skill_id`` names the skill; the
    orchestrator resolves it to a distilled pathway or contract at run time.
    ``contract_envelope`` is the skill's published envelope: when present, verify
    proves ``envelope_subsumes(current, contract_envelope)`` so the skill can
    only do what the caller's envelope already permits (delegation, proved). When
    absent the skill is opaque — strict mode rejects it, non-strict surfaces it.
    Typed as :class:`Envelope` (not :class:`~opendaisugi.contracts.Contract`) to
    avoid the contracts.py↔models.py import cycle; the envelope is the part
    subsumption reasons about.
    """

    type: Literal["skill"] = "skill"
    skill_id: str
    skill_input: dict[str, Any] = Field(default_factory=dict)
    contract_envelope: "Envelope | None" = None


@step_type
class MCPStep(StepBase):
    """Invoke a tool on an MCP server. v0.32 orchestration.

    ``server``/``tool`` name the call; verify checks ``f"{server}/{tool}"`` against
    ``Permission.mcp_allowlist`` (glob-able, deny-by-default). Execution is via a
    pluggable transport so no live MCP client is a hard dependency.
    """

    type: Literal["mcp"] = "mcp"
    server: str
    tool: str
    arguments: dict[str, Any] = Field(default_factory=dict)
    #: What the host sent as the call's arguments when that was not an object
    #: (a list, a string, a number, null). ``arguments`` stays ``{}`` then.
    #: An argument rule reads this value, so it denies the call. Not a
    #: field: it is never dumped or validated.
    _raw_arguments: Any = PrivateAttr(default=None)
    _has_raw_arguments: bool = PrivateAttr(default=False)

    def keep_raw_arguments(self, value: Any) -> None:
        """Record a non-object argument value for the rule check."""
        self._raw_arguments = value
        self._has_raw_arguments = True

    def call_arguments(self) -> Any:
        """The arguments an argument rule checks: the raw value when the host
        sent a non-object, else ``arguments``."""
        return self._raw_arguments if self._has_raw_arguments else self.arguments


# ActionStep is a type alias (discriminated union) — not a class.
# Pydantic dispatches to the right subclass based on the ``type`` field.
ActionStep = Annotated[
    ShellStep
    | FileReadStep
    | FileWriteStep
    | NetworkStep
    | JointMoveStep
    | CartesianMoveStep
    | GripperStep
    | SimulationResetStep
    | VLAStep
    | TaskStep
    | AgenticStep
    | SkillStep
    | MCPStep,
    Field(discriminator="type"),
]


class ActionPlan(BaseModel):
    """A proposed sequence of actions for a task, produced by any source."""

    id: str = Field(default_factory=lambda: f"plan_{uuid4().hex[:8]}")
    source: str  # "vanilla-llm", "hermes", "openclaw", "script", etc.
    task: str
    # v0.18: typed as ``list[Any]`` so the field validator can hand-dispatch
    # dicts via STEP_TYPE_REGISTRY and preserve subclass identity of already-
    # instantiated StepBase children. A plain ``list[StepBase]`` would let
    # Pydantic silently coerce subclasses back to the base class during round-
    # tripping, breaking ShellStep.command / FileReadStep.path access.
    steps: list[Any]

    @classmethod
    def __get_pydantic_json_schema__(cls, core_schema, handler):
        # ``list[Any]`` alone gives the model an empty item schema, and a
        # model then sends steps in any shape, often as strings. Name every
        # registered step type so the model sees what a step is.
        schema = handler(core_schema)
        target = handler.resolve_ref_schema(schema)
        steps = target.get("properties", {}).get("steps")
        if steps is not None and STEP_TYPE_REGISTRY:
            steps["items"] = {
                "anyOf": [
                    handler(sub.__pydantic_core_schema__) for sub in STEP_TYPE_REGISTRY.values()
                ]
            }
        return schema

    @field_validator("steps", mode="before")
    @classmethod
    def _dispatch_steps(cls, v):
        """Accept already-instantiated ``StepBase`` subclasses OR dicts
        from JSON deserialization. Each item is dispatched via ``coerce_step``
        which looks up the concrete subclass in ``STEP_TYPE_REGISTRY``.
        """
        if not isinstance(v, list):
            return v
        return [coerce_step(item) for item in v]

    @field_validator("steps", mode="after")
    @classmethod
    def _check_all_steps_are_stepbase(cls, v):
        for s in v:
            if not isinstance(s, StepBase):
                raise ValueError(
                    f"ActionPlan.steps item {s!r} is not a StepBase subclass. "
                    f"If authoring a custom step type, register it with "
                    f"@opendaisugi.step_type."
                )
        return v

    @model_validator(mode="after")
    def _numbers_are_finite(self) -> "ActionPlan":
        # As Envelope._numbers_are_finite: every number in the plan, its
        # steps' metadata and other Any-typed data included, is finite.
        bad = non_finite_error(self, "ActionPlan")
        if bad is not None:
            raise bad
        return self


class Violation(BaseModel):
    """A single verification failure, attributed to a pipeline stage."""

    stage: str  # "permissions", "z3", "dag"
    message: str
    detail: dict = Field(default_factory=dict)
    suggested_remediation: str | None = Field(
        default=None,
        description=(
            "When the verifier can see a clean decomposition that would pass, "
            "a ready-to-use plan-level fix string. Agents can read this from "
            "a rejected verification and emit the corrected plan. v0.18.0+."
        ),
    )


class VerificationResult(BaseModel):
    """Result of running the verification pipeline on a plan+envelope pair."""

    ok: bool
    violations: list[Violation] = Field(default_factory=list)
    warnings: list[str] = Field(default_factory=list)
    envelope_id: str
    plan_id: str
    duration_ms: float
    client: str = Field(
        default="python",
        description="Which verifier client was dispatched beside the oracle. "
        "python means no client was dispatched and the oracle decided alone.",
    )
    fallback: str | None = Field(
        default=None,
        description="Set to 'python' when the dispatched client failed and the "
        "oracle's verdict stands alone. None means the client answered.",
    )
    client_verdict: bool | None = Field(
        default=None,
        description="What the dispatched client alone said, kept for attribution. "
        "The verdict in `ok` is the conjunction of this and the oracle's: a client "
        "may tighten an allow into a deny, never the reverse. None when the client "
        "failed or none was dispatched.",
    )


class ReversalHandle(BaseModel):
    """How to undo a reversible deed — the deed ledger's reversal record (Stage 8).

    For a ``file_write``: undo means writing ``prior_content`` back when
    ``prior_existed``, or deleting the file (and any directories the write
    created, ``created_dirs``, deepest-first if empty) when it did not. A handle
    is emitted only when the undo is *complete and honest*: a prior image too
    large to hold or not valid UTF-8 yields **no** handle, and the deed is marked
    ``irreversible`` instead — the ledger never claims a reversal it cannot make.
    """

    kind: Literal["file_write"]
    path: str
    prior_existed: bool
    prior_content: str | None = None
    created_dirs: list[str] = Field(default_factory=list)
    note: str = ""


class Receipt(BaseModel):
    """Evidence that a step executed, produced by the supervisor after each step.

    Domain-agnostic: ``evidence`` is a free-form dict so shell, email, robotic
    joint-readings, and file-op receipts all use the same machinery. The Gardener
    reads ``verify_result`` across a run to build its selection signal.
    ``evidence_hash`` is content-addressed (see ``compute_evidence_hash``) so
    receipts are comparable across runs without leaking raw evidence. v0.18.0+.
    """

    step_id: str
    run_id: str
    timestamp: float
    evidence: dict[str, Any] = Field(default_factory=dict)
    evidence_hash: str
    verify_result: bool
    verify_details: str = ""
    # v0.19: when an LLM-backed executor (DelegatingExecutor) produced the
    # evidence, its model identity lands here. None for shell, file, network,
    # robotic-motion, or any non-LLM step. Gardener uses this to attribute
    # success/failure to specific models (e.g. "Haiku failure rate on
    # DraftEmail steps").
    model_id: str | None = None
    # v0.41 (Stage 8, the deed ledger): the step's effect class (its kind) and,
    # for a reversible side effect, the handle a harness uses to undo it from the
    # ledger alone. ``reversibility`` is a *positive* claim — "none" (read-only or
    # nothing mutated), "reversible" (a handle is present), or "irreversible" (a
    # side effect we cannot honestly undo). A missing handle is never silently
    # read as "none": any side-effecting step without one defaults to irreversible.
    effect_class: str | None = None
    reversibility: str | None = None
    reversal: ReversalHandle | None = None


class Trace(BaseModel):
    """A journal trace entry. v0.0.1 YAML files embed full envelope+plan bodies
    (see spec); this model represents the metadata view surfaced by the journal."""

    id: str
    created_at: str
    task: str
    plan_id: str
    envelope_id: str
    ok: bool
    duration_ms: float
    violations: list[Violation] = Field(default_factory=list)


def unchecked_items(envelope: Envelope) -> list[tuple[str, int, str]]:
    """``(kind, index, type)`` of each enforced invariant or postcondition
    that declares a safety property nothing can check (SG-8).

    An item has no ``expr``, its type is not a word of the system dialect,
    and its type is one that no other check discharges (the robotics
    invariants, the stage-2 postconditions). Invariants first, then
    postconditions, each in order."""
    from opendaisugi._invariant_types import (
        RECOGNIZED_OPAQUE_TYPES,
        RECOGNIZED_STAGE2_POSTCONDITION_TYPES,
    )
    from opendaisugi.dialect import word_for

    out: list[tuple[str, int, str]] = []
    for i, inv in enumerate(envelope.invariants):
        if not inv.enforce or inv.expr is not None:
            continue
        if word_for(inv.type) is None and inv.type not in RECOGNIZED_OPAQUE_TYPES:
            out.append(("invariant", i, inv.type))
    for i, post in enumerate(envelope.postconditions):
        if not post.enforce or post.expr is not None:
            continue
        if post.type not in RECOGNIZED_STAGE2_POSTCONDITION_TYPES:
            out.append(("postcondition", i, post.type))
    return out


def opaque_unrecognized(envelope: Envelope) -> list[str]:
    """The type of each enforced item that declares a safety property
    nothing can check (SG-8, SG-10), in order of appearance, duplicates kept."""
    return [t for _kind, _i, t in unchecked_items(envelope)]
