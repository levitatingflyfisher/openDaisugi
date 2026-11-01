"""Lightweight Python reference implementation of the Sprig agent loop contract.

Mirrors the canonical Go/Rust Sprig harness contracts in ``harness/sprig/``:

- ``--pando-store none`` opt-out resolution (overrides profile/env defaults,
  creates zero files under ``pando/``, emits ``NO_STORE_NOTICE``).
- Fail-closed tool-envelope verification through openDaisugi's Z3/permission
  verifier before any tool executes, returning ``REFUSED by the warden: ...``
  to the model on denial.
- Canonical agent loop: turn cap, 4-bucket token cap with saturating sum and
  negative-count rejection, ``--tools none`` enforcement, single clarify nudge
  for empty/botched tool blocks, and coarse fleet state observer callbacks.
- ``m.Line`` self-summary hook: extracts ``<pando-line>...</pando-line>`` from
  the assistant reply and logs turns cleanly into ``PandoWriter`` when a
  writable chat-mode store is active (skipping writes for ``mode: corpus`` or
  ``read_only=True``).
"""

from __future__ import annotations

import sys
import uuid
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Protocol

from opendaisugi.models import (
    ActionPlan,
    Envelope,
    FileReadStep,
    FileWriteStep,
    MCPStep,
    ShellStep,
)
from opendaisugi.pando.store import (
    MODE_CORPUS,
    PandoStore,
    reply_line,
    store_dir,
    store_mode,
)
from opendaisugi.pando.writer import PandoWriter
from opendaisugi.verify import verify

CLARIFY_NUDGE = (
    "Your last reply was not a valid tool call and not a final answer. "
    "Reply with ONLY a ```sprig-tool block to call a tool, or your final answer as plain text."
)
ATTEMPT_FENCES = ("```sprig-tool", "```tool")
NO_STORE_NOTICE = (
    "pando: no store is set (--pando-store or SPRIG_PANDO_STORE); "
    "this run logs nowhere and sees no memory"
)
WORKER_NOTICE = (
    "pando: this process is a worker (DAISUGI_PANDO_SKIP); it logs nowhere and sees no memory"
)
PANDO_TOOL_PREFIX = "mcp__pando__"


def resolve_pando_store(
    *,
    cli_store: str = "",
    profile_store: str = "",
    env: Mapping[str, str] | None = None,
) -> tuple[str | None, str]:
    """Resolve effective Pando store name honoring ``--pando-store none`` opt-out.

    Returns ``(store_name_or_None, notice)``. ``"none"`` (case-insensitive)
    on CLI, profile, or ``SPRIG_PANDO_STORE`` explicitly disables Pando so
    zero store files are created.
    """
    env_map = env or {}
    skip = env_map.get("DAISUGI_PANDO_SKIP", "").strip()
    if skip not in ("", "0"):
        return None, WORKER_NOTICE

    cli_val = cli_store.strip()
    if cli_val.lower() == "none":
        return None, NO_STORE_NOTICE

    chosen = cli_val or profile_store.strip() or env_map.get("SPRIG_PANDO_STORE", "").strip()
    if not chosen or chosen.lower() == "none":
        return None, NO_STORE_NOTICE
    return chosen, ""


@dataclass(frozen=True)
class Usage:
    fresh: int = 0
    out: int = 0
    cache_read: int = 0
    cache_write: int = 0

    def has_negative(self) -> bool:
        return self.fresh < 0 or self.out < 0 or self.cache_read < 0 or self.cache_write < 0


@dataclass
class ToolCall:
    name: str
    input: dict[str, Any] = field(default_factory=dict)
    id: str = ""


@dataclass
class SprigMessage:
    role: str  # "user" | "assistant" | "tool"
    text: str = ""
    calls: list[ToolCall] = field(default_factory=list)
    model: str = ""
    usage: Usage = field(default_factory=Usage)
    line: str = ""


@dataclass(frozen=True)
class WardenVerdict:
    allowed: bool
    reason: str = ""


@dataclass(frozen=True)
class ToolResult:
    allowed: bool
    output: str = ""
    reason: str = ""
    error: str = ""

    def render(self) -> str:
        if not self.allowed:
            return f"REFUSED by the warden: {self.reason}"
        if self.error:
            return f"error: {self.error}\n{self.output}"
        return self.output


class SprigModel(Protocol):
    def next(self, history: Sequence[SprigMessage]) -> SprigMessage: ...


class SprigObserver(Protocol):
    def on_state(self, state: str) -> None: ...


def _sat_add(a: int, b: int) -> int:
    if b <= 0:
        return a
    return min(sys.maxsize, a + b)


def _needs_clarification(text: str) -> bool:
    t = text.strip()
    if not t:
        return True
    return any(fence in t for fence in ATTEMPT_FENCES)


def _tool_call_to_step(call: ToolCall):
    name = call.name.lower()
    inp = call.input
    step_id = call.id or "step_1"
    if name in ("bash", "shell"):
        cmd = str(inp.get("cmd") or inp.get("command") or "")
        return ShellStep(id=step_id, command=cmd)
    if name in ("read", "file_read"):
        return FileReadStep(id=step_id, path=str(inp.get("path") or inp.get("file_path") or ""))
    if name in ("write", "edit", "file_write"):
        return FileWriteStep(
            id=step_id,
            path=str(inp.get("path") or inp.get("file_path") or ""),
            content=str(inp.get("content") or ""),
        )
    if name.startswith("mcp__"):
        parts = call.name.split("__", 2)
        if len(parts) == 3:
            server, tool = parts[1], parts[2]
        else:
            server, tool = "mcp", call.name
        return MCPStep(id=step_id, server=server, tool=tool, arguments=dict(inp))
    return MCPStep(id=step_id, server="sprig", tool=call.name, arguments=dict(inp))


class ToolEnvelopeChecker:
    """Fail-closed warden checker translating Sprig tool calls into envelope verification."""

    def __init__(
        self,
        envelope: Envelope | None = None,
        *,
        custom_check: Callable[[ToolCall], WardenVerdict] | None = None,
        z3_timeout_ms: int = 500,
    ) -> None:
        self.envelope = envelope
        self.custom_check = custom_check
        self.z3_timeout_ms = z3_timeout_ms

    def check(self, call: ToolCall) -> WardenVerdict:
        if self.custom_check is not None:
            return self.custom_check(call)
        if self.envelope is None:
            return WardenVerdict(allowed=False, reason="no envelope configured (fail closed)")
        step = _tool_call_to_step(call)
        plan = ActionPlan(
            id=f"sprig-{call.id or 'call'}",
            source="sprig-ref",
            task=f"tool:{call.name}",
            steps=[step],
        )
        res = verify(plan, self.envelope, z3_timeout_ms=self.z3_timeout_ms)
        if res.ok:
            return WardenVerdict(allowed=True, reason="verified in envelope")
        msg = res.violations[0].message if res.violations else "denied by envelope"
        return WardenVerdict(allowed=False, reason=msg)


@dataclass
class SprigRunResult:
    answer: str
    summary_line: str
    history: list[SprigMessage]
    states: list[str]
    tokens_used: int
    pando_logged: bool = False
    pando_notice: str = ""


class SprigAgent:
    """Canonical Python reference implementation of the Sprig loop."""

    def __init__(
        self,
        model: SprigModel,
        *,
        tools: Mapping[str, Callable[[dict[str, Any]], str]] | None = None,
        checker: ToolEnvelopeChecker | None = None,
        warden_enabled: bool = True,
        max_turns: int = 20,
        max_tokens: int | None = None,
        extra_tokens: Callable[[], int] | None = None,
        no_tools: bool = False,
        observer: SprigObserver | None = None,
        data_dir: Path | str | None = None,
        pando_store: str = "",
        profile_pando_store: str = "",
        pando_read_only: bool = False,
        env: Mapping[str, str] | None = None,
    ) -> None:
        self.model = model
        self.tools: dict[str, Callable[[dict[str, Any]], str]] = dict(tools or {})
        self.checker = checker
        self.warden_enabled = warden_enabled
        self.max_turns = max_turns
        self.max_tokens = max_tokens
        self.extra_tokens = extra_tokens
        self.no_tools = no_tools
        self.observer = observer
        self.data_dir = Path(data_dir) if data_dir is not None else None
        self.pando_read_only = pando_read_only
        self.history: list[SprigMessage] = []
        self._states: list[str] = []
        self._clarified = False

        self.resolved_store, self.pando_notice = resolve_pando_store(
            cli_store=pando_store,
            profile_store=profile_pando_store,
            env=env,
        )
        self._pando_path: Path | None = None
        if self.resolved_store and self.data_dir is not None:
            self._pando_path = store_dir(self.data_dir, self.resolved_store)
            self._install_pando_tools()

    def _install_pando_tools(self) -> None:
        if self._pando_path is None or self.no_tools:
            return
        pando_path = self._pando_path

        def _zoom(inp: dict[str, Any]) -> str:
            return PandoStore.open(pando_path).zoom(
                int(inp["id"]), int(inp["n"]), int(inp.get("offset", 0)), int(inp.get("size", 0))
            )

        def _date(inp: dict[str, Any]) -> str:
            return PandoStore.open(pando_path).date(int(inp["id"]))

        def _recall(inp: dict[str, Any]) -> str:
            hits = PandoStore.open(pando_path).recall(str(inp["query"]), int(inp.get("k", 8)))
            return "\n".join(h.format() for h in hits) if hits else "no match"

        self.tools.setdefault(f"{PANDO_TOOL_PREFIX}zoom", _zoom)
        self.tools.setdefault(f"{PANDO_TOOL_PREFIX}date", _date)
        self.tools.setdefault(f"{PANDO_TOOL_PREFIX}recall", _recall)

    def _report(self, state: str) -> None:
        self._states.append(state)
        if self.observer is not None:
            self.observer.on_state(state)

    def tokens_used(self) -> int:
        n = 0
        for m in self.history:
            if m.role == "assistant":
                for c in (m.usage.fresh, m.usage.out, m.usage.cache_read, m.usage.cache_write):
                    n = _sat_add(n, c)
        if self.extra_tokens is not None:
            n = _sat_add(n, self.extra_tokens())
        return n

    def _execute_tool(self, call: ToolCall) -> ToolResult:
        if self.warden_enabled:
            if self.checker is None:
                return ToolResult(
                    allowed=False, reason="warden enabled without checker (fail closed)"
                )
            verdict = self.checker.check(call)
            if not verdict.allowed:
                return ToolResult(allowed=False, reason=verdict.reason)
        fn = self.tools.get(call.name)
        if fn is None:
            return ToolResult(allowed=True, error=f"unknown tool {call.name!r}")
        try:
            out = fn(dict(call.input))
            return ToolResult(allowed=True, output=str(out))
        except Exception as exc:
            return ToolResult(allowed=True, error=str(exc))

    def _can_log_pando(self) -> bool:
        if self._pando_path is None or self.pando_read_only:
            return False
        if self._pando_path.is_dir() and store_mode(self._pando_path) == MODE_CORPUS:
            return False
        return True

    def run(self, task: str) -> SprigRunResult:
        """Drive the agent loop until final answer, turn exhaustion, or failure."""
        self.history = [SprigMessage(role="user", text=task)]
        self._states = []
        self._clarified = False
        self._report("running")

        pando_logged = False
        for _turn in range(self.max_turns):
            if self.max_tokens is not None and self.tokens_used() >= self.max_tokens:
                self._report("failed")
                raise RuntimeError(
                    f"used {self.tokens_used()} tokens of the {self.max_tokens} allowed"
                )

            msg = self.model.next(list(self.history))
            if msg.usage.has_negative():
                self._report("failed")
                raise ValueError("the model reported a negative token count")

            for call in msg.calls:
                if not call.id:
                    call.id = f"tc_{uuid.uuid4().hex[:12]}"

            if not msg.line and msg.text:
                msg.line = reply_line(msg.text)

            self.history.append(msg)

            if not msg.calls:
                if not self._clarified and _needs_clarification(msg.text):
                    self._clarified = True
                    self.history.append(SprigMessage(role="user", text=CLARIFY_NUDGE))
                    continue

                self._report("done")
                summary = msg.line or reply_line(msg.text)
                if self._can_log_pando() and self._pando_path is not None:
                    with PandoWriter(self._pando_path, fsync=False) as writer:
                        writer.append("user", task, src="sprig", harness=True)
                        writer.append(
                            "steward",
                            msg.text,
                            src="sprig",
                            line=summary or None,
                            harness=True,
                        )
                    pando_logged = True
                return SprigRunResult(
                    answer=msg.text,
                    summary_line=summary,
                    history=list(self.history),
                    states=list(self._states),
                    tokens_used=self.tokens_used(),
                    pando_logged=pando_logged,
                    pando_notice=self.pando_notice,
                )

            if self.no_tools:
                for call in msg.calls:
                    if call.name not in self.tools:
                        self._report("failed")
                        raise RuntimeError(
                            f"the model called the tool {call.name!r}, and this run offers no tools"
                        )

            self._clarified = False
            for call in msg.calls:
                self._report(f"tool:{call.name}")
                res = self._execute_tool(call)
                if not res.allowed:
                    self._report("blocked")
                self.history.append(SprigMessage(role="tool", text=res.render()))

        self._report("failed")
        raise RuntimeError(f"sprig: gave up after {self.max_turns} turns without finishing")


__all__ = [
    "ATTEMPT_FENCES",
    "CLARIFY_NUDGE",
    "NO_STORE_NOTICE",
    "PANDO_TOOL_PREFIX",
    "WORKER_NOTICE",
    "SprigAgent",
    "SprigMessage",
    "SprigModel",
    "SprigObserver",
    "SprigRunResult",
    "ToolCall",
    "ToolEnvelopeChecker",
    "ToolResult",
    "Usage",
    "WardenVerdict",
    "resolve_pando_store",
]
