"""Call-time tool warden — the enforce-mode counterpart of the passive hook.

Where :mod:`opendaisugi.hook` observes a host harness's tool calls and fails
open (correct for capture, wrong for protection), this module takes each
intercepted call, synthesizes it into a one-step plan, and proves it inside
the session's registered envelope *before it runs* (ADR-0007). The two share
a code path, not a failure policy:

- **enforce** mode is fail-closed: unknown tool, unparseable input, internal
  exception, or a slow verifier all DENY. The warden owns an inner timeout that
  itself denies, because every known host's *outer* hook timeout fails open.
  A Z3 check that timed out inside ``verify()`` also denies here, even when
  ``verify()`` itself only warned about it (its lenient-mode default). The
  warden must never let a call through on an unfinished check.
- **audit** mode (the default) observes: every call is evaluated and the
  would-have-denied verdict recorded, and the host gets its allow contract,
  except for the standing rules, which deny in every mode. Audit mode is observation, not protection.

The full :func:`opendaisugi.verify.verify` pipeline runs per call — not the
``verify_step`` hot path — so plan-level strict-mode checks are never skipped
at the boundary, and strictness is resolved from the envelope's stakes
(``strict=None``), never relaxed at the warden.
"""

from __future__ import annotations

import contextlib
import json
import os
import re
import threading
import time
import warnings
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    import argparse

    from opendaisugi.session_tree import SessionTree

from opendaisugi import spawn
from opendaisugi._state_files import (
    StateWriteRefused,
    open_state_file,
    probe_state_text,
    read_state_text,
    unlink_state_file,
    verify_written,
    write_state_file,
)
from opendaisugi.datahome import data_home
from opendaisugi.effects import (
    PERMANENT,
    SILENT,
    UNDOABLE,
    Workspace,
    effect_class,
    tier_for,
    workspace_root,
)
from opendaisugi.floor_config import (
    DAISUGI_CONFIG_REFUSAL,
    HOME_OPAQUE_REFUSAL,
    OPENCODE_PLUGIN_REFUSAL,
    daisugi_config_hit,
    home_opaque_hit,
    opencode_plugin_hit,
)
from opendaisugi.harness_hook_rule import hook_config_hit
from opendaisugi.hook import (
    EXIT_CODE_FORMATS,
    STDOUT_BLOCK_FORMATS,
    _payload_to_record,
    _records_to_steps,
    _safe_session_id,
    is_patch_call,
    join_keys,
    parse_apply_patch,
    stdout_for_format,
)
from opendaisugi.models import ActionPlan, Envelope, Permission
from opendaisugi.owner_rule import REFUSAL as WARDEN_CHANGE_REFUSAL
from opendaisugi.owner_rule import warden_change_hit
from opendaisugi.pane_rule import PANDO_REFUSAL, pando_write_hit, pane_rule_hit
from opendaisugi.pane_rule import REFUSAL as PANE_REFUSAL
from opendaisugi.search_rule import UNREAD_REFUSAL, unread_hit
from opendaisugi.search_rule import _names_operator_verb as names_operator_verb
from opendaisugi.shell_decompose import dataless
from opendaisugi.tree_rule import tree_write_reason
from opendaisugi.verify import is_z3_timeout_warning, verify
from opendaisugi.warden_policy import Policy, first_hit, load_policy, project_base
from opendaisugi.warden_state_rule import refusal_for as warden_state_refusal_for
from opendaisugi.warden_state_rule import warden_state_hit

DEFAULT_WARDEN_ROOT = data_home() / "warden"

# re warns (FutureWarning) on a character class a future Python may read
# differently, such as a nested set "[[" in a predicate regex. The warning
# names this install's source path and line, and it would land on the
# hook's stderr, the host's deny channel, so the warden's output would depend
# on where it is installed. The regex is read exactly as before; only the
# warning is dropped. Installed at import, before any verifier thread.
warnings.filterwarnings(
    "ignore",
    message=r"Possible (nested set|set (difference|intersection|union|symmetric difference)) at position \d+",
    category=FutureWarning,
)
# The project directory the harness names in the hook's environment. The
# agent can move the payload's cwd with cd, but not this, so a write counts
# as inside the workspace only when it is inside both.
_PROJECT_DIR_ENV = "CLAUDE_PROJECT_DIR"
_DISARM_FILENAME = "DISARMED"
_DEFAULT_VERIFY_TIMEOUT_S = 10.0

# Reading a payload or a shell command costs time that grows with its size
# (CPython's shlex is quadratic), so past some size the verdict would depend
# on the verify budget and the speed of the box. The warden denies such input
# before reading it: fixed caps, the same in every client, far above any
# real hook payload or command.
MAX_PAYLOAD_BYTES = 16 * 1024 * 1024
MAX_SHELL_COMMAND_CHARS = 256 * 1024


def resolve_warden_mode(explicit: str | None, *, root: Path = DEFAULT_WARDEN_ROOT) -> str:
    """Resolve the warden verdict mode. An explicit ``--mode`` ALWAYS wins; config
    is only the fallback when the flag is absent.

    This precedence is load-bearing for safety, not a convenience: the installed
    hook command passes ``--mode`` (the one thing the agent cannot rewrite), and
    ``config.yaml`` is user-writable — so config must never be able to override
    the flag, especially to flip an installed ``enforce`` down to ``audit``.
    The config path is ``root.parent / config.yaml`` (the warden root lives under
    the data dir). Any read error or unrecognized value falls back to ``audit``.

    Two files in the warden root do override an installed ``--mode enforce``,
    both written by the operator's tools and both protected from typed
    writes by the warden-state rule: ``DISARMED`` turns the warden off, and a
    per-agent mode marker (``agents/<floor>/<pane>.mode``, see
    :func:`effective_warden_mode`) lowers one agent to ``audit`` (F11-R-12).
    """
    if explicit is not None:
        return explicit
    try:
        from opendaisugi.config import load_config

        mode = load_config(root.parent / "config.yaml").warden_mode
    except Exception:
        return "audit"
    return mode if mode in ("audit", "enforce") else "audit"


# The per-agent mode marker (F11-R-1, F11-R-6): coppice writes
# ``<warden root>/agents/<floor>/<pane>.mode`` when the owner lowers one
# agent from enforcing to watching. ``<floor>`` is agent_mode_floor of the
# floor's socket path, so two floors that share a warden root (and so pane
# ids such as w1:p1) never read each other's markers. These are the only
# bytes that lower it.
AGENT_MODE_DIR = "agents"
AGENT_MODE_WATCHING = (b"watching", b"watching\n")
# A marker larger than this is not read at all.
AGENT_MODE_MAX_BYTES = 64


def agent_mode_floor(sock: str) -> str:
    """The floor's directory name under agents/: the first 16 hex digits
    of the SHA-256 of the floor's socket path, as the OS spells it."""
    import hashlib

    return hashlib.sha256(os.fsencode(sock)).hexdigest()[:16]


def agent_mode_lowered(root: Path) -> bool:
    """True when the calling pane's marker says ``watching``.

    The calling pane and its floor are COPPICE_PANE and COPPICE_SOCK for a
    hook call, and the pane and socket the request names for a resident
    call (the resident server's own environment names no pane). Only an
    id of coppice's own shape (``w1:p3``) is read, so an id cannot lead
    out of the floor's directory, and a call that names no socket reads
    nothing. The warden root, ``agents/`` and the floor's directory are
    opened as directories without following a symlink, and the marker is
    opened in the floor's directory by its fd, without following a symlink
    and without blocking (F11-R-7, GR-R-1). The marker must be a regular
    file this user owns, with one link, writable by no group and no other
    user, of at most AGENT_MODE_MAX_BYTES bytes, and its bytes must be
    exactly ``watching`` with at most one newline after it. Anything else,
    a read error included, is False: the hook's own mode stands.
    """
    try:
        from opendaisugi._state_report import _valid_coppice_pane_id

        if getattr(_resident, "on", False):
            caller = getattr(_resident, "caller", None) or {}
            pane, sock = caller.get("pane"), caller.get("sock")
        else:
            pane, sock = os.environ.get("COPPICE_PANE"), os.environ.get("COPPICE_SOCK")
        if not _valid_coppice_pane_id(pane) or not isinstance(sock, str) or not sock:
            return False
        fd = open_state_file(
            Path(root),
            (AGENT_MODE_DIR, agent_mode_floor(sock)),
            f"{pane}.mode",
            max_bytes=AGENT_MODE_MAX_BYTES,
        )
        if fd is None:
            return False
        try:
            data = os.read(fd, AGENT_MODE_MAX_BYTES + 1)
        finally:
            os.close(fd)
        return data in AGENT_MODE_WATCHING
    except Exception:  # noqa: BLE001 - a marker that cannot be read lowers nothing
        return False


def effective_warden_mode(mode: str, root: Path) -> str:
    """The mode the call is decided in: ``mode``, except that an enforce
    hook becomes audit when the calling pane's marker says watching. The
    marker never raises a mode and never turns the warden off."""
    if mode == "enforce" and agent_mode_lowered(root):
        return "audit"
    return mode


@dataclass
class WardenDecision:
    """The warden's verdict on one intercepted tool call.

    ``allow`` is what the host is told in the current mode; ``would_deny``
    is what enforce mode would have done — in audit mode the pair diverges
    by design, and the audit report is built from ``would_deny``.
    """

    allow: bool
    would_deny: bool
    reason: str
    mode: str
    tool_name: str | None = None
    step_type: str | None = None
    detail: str = ""
    elapsed_ms: float = 0.0
    violations: list[dict[str, Any]] = field(default_factory=list)
    envelope_id: str | None = None
    plan_id: str | None = None
    ask: bool = False  # an operator answered (plan 3, Task 8)
    updated_input: dict[str, Any] | None = None
    # True when the pane rule denied the call. No mode and no operator ask
    # can turn that deny into an allow.
    pane_rule: bool = False
    # How careful an operator's answer must be: silent, undoable or
    # permanent. A decision that never set it is permanent.
    tier: str = PERMANENT
    # Who answered the ask and how that name is known. Set only when an
    # operator answered, so ask is True.
    answered_by: str | None = None
    who_from: str | None = None
    # The dialect audit: each word whose enforcement would deny this call
    # (verify's warnings that start with dialect.AUDIT_PREFIX). Recorded,
    # never a verdict.
    word_audit: list[str] = field(default_factory=list)
    # A graft rule that matched this call: its id, version,
    # shape and state, and whether it acted. Kept apart from would_deny, so a
    # cost redirect never counts as a safety deny.
    graft: dict[str, Any] | None = None
    # A fenced call's shell file accesses the kernel stops and the warden
    # records instead of denying (ADR-0028): each finding's message. Kept
    # apart from violations, so it never counts as a deny.
    fence_enforced: list[str] = field(default_factory=list)
    # The warden could not decide this call: a shell line it cannot read, or
    # a call the envelope does not cover (every violation is a permissions
    # one). A host that can ask the person may ask instead of deny.
    unknown: bool = False
    # The host was told to ask: the third answer beside allow and deny.
    # allow stays False and would_deny True, so a host that cannot ask, and
    # every report, still sees a deny.
    host_ask: bool = False

    @property
    def verdict(self) -> str:
        """What the host was told: allow, ask or deny."""
        if self.host_ask:
            return "ask"
        return "allow" if self.allow else "deny"

    @property
    def clause(self) -> str:
        """The envelope clause that decided it: ``<stage>: <message>`` of the first
        violation, or the reason when there is none (allow, internal error)."""
        if self.violations:
            v = self.violations[0]
            return f"{v.get('stage', '?')}: {v.get('message', '')}"
        return self.reason

    @property
    def counterexample(self) -> dict[str, Any]:
        return dict(self.violations[0].get("detail") or {}) if self.violations else {}


def _deny(
    mode: str,
    reason: str,
    *,
    tool_name: str | None = None,
    step_type: str | None = None,
    detail: str = "",
    t0: float,
    violations: list[dict[str, Any]] | None = None,
    envelope_id: str | None = None,
    plan_id: str | None = None,
) -> WardenDecision:
    return WardenDecision(
        allow=(mode == "audit"),
        would_deny=True,
        reason=reason,
        mode=mode,
        tool_name=tool_name,
        step_type=step_type,
        detail=detail,
        elapsed_ms=(time.monotonic() - t0) * 1000,
        violations=violations or [],
        envelope_id=envelope_id,
        plan_id=plan_id,
    )


def _maybe_ask(
    root: Path,
    payload: dict[str, Any],
    decision: WardenDecision,
    *,
    timeout_s: float,
    session_id: str | None = None,
    fmt: str = "claude",
    sleep: Callable[[float], None] = time.sleep,
    clock: Callable[[], float] = time.monotonic,
) -> WardenDecision:
    """Hand a would-deny to a present operator for at most ``timeout_s``.

    No operator (or no ``tool_use_id`` to key the ask on) → the deny stands,
    nothing is written. Operator allow → allow, marked ``ask``, carrying any
    ``updatedInput`` the operator supplied. Operator deny, a timeout, or a
    rejected (mismatched-nonce, stale, malformed) answer → deny with the
    reason. This function is pure file-polling I/O — it never touches Z3 or
    ``z3_checks.Z3_SOLVE_LOCK``: a would-deny is already fully decided by the
    time this runs, and a 90 s ask must never be able to block another
    session's (millisecond) Z3 solve on the shared resident warden server.
    """
    from dataclasses import replace

    from opendaisugi import ask as _ask

    tool_use_id = payload.get("tool_use_id")
    if not tool_use_id or not _ask.operator_present(root):
        return decision
    # GR-R-10: an asks/ or answers/ the warden refuses (a link, another user's,
    # writable by others) takes no ask, so the deny stands.
    if not _ask.channel_ok(root):
        return decision
    tid = str(tool_use_id)
    deadline = time.time() + timeout_s
    try:
        _ask.post_ask(
            root,
            tool_use_id=tid,
            question={
                "sessionId": payload.get("session_id"),
                "toolName": decision.tool_name,
                "detail": decision.detail,
                "reason": decision.reason,
                "clause": decision.clause,
                "counterexample": decision.counterexample,
                "toolInput": payload.get("tool_input"),
                "tier": decision.tier,
            },
            deadline=deadline,
        )
    except StateWriteRefused:
        return decision
    try:
        _report_blocked(
            root,
            payload,
            decision,
            session_id=session_id,
            fmt=fmt,
            tool_use_id=tid,
            deadline=deadline,
        )
    except Exception:  # noqa: BLE001 — must never skip wait_answer below
        pass
    # wait_answer starts its OWN clock here, not when `deadline` above was
    # computed — post_ask's file write and _report_blocked's own (bounded)
    # network call both cost real wall-clock time first. Deriving the
    # wait's timeout from the SAME `deadline` (as a remaining duration,
    # measured right before the call) keeps the floor's already-reported
    # ask.deadline consistent with when the operator's window actually
    # closes, instead of advertising a deadline the real wait outlives (S6).
    remaining = max(0.0, deadline - time.time())
    reply = _ask.wait_answer(root, tool_use_id=tid, timeout_s=remaining, sleep=sleep, clock=clock)
    by, who_from = _ask.who_of(reply.get("by"), reply.get("whoFrom")) if reply else (None, None)
    if reply and reply.get("decision") == "allow":
        why = reply.get("reason") or "no reason given"
        if reply.get("scope") == "task" and decision.tier == UNDOABLE:
            _propose_for_task(root, payload, decision, tid)
        return replace(
            decision,
            allow=True,
            ask=True,
            reason=f"allowed by operator: {why}",
            updated_input=reply.get("updatedInput") or None,
            answered_by=by,
            who_from=who_from,
        )
    why = "operator denied" if reply else f"operator did not answer within {int(timeout_s)} s"
    return replace(
        decision,
        ask=bool(reply),
        reason=f"{decision.reason} ({why})",
        answered_by=by,
        who_from=who_from,
    )


def _standing_once(
    root: Path,
    payload: dict[str, Any],
    decision: WardenDecision,
    envelope: Envelope,
    *,
    mode: str,
    verify_timeout_s: float,
    fmt: str,
) -> WardenDecision:
    """A standing rule refused this call. When the owner
    approved this exact call, the approval is used up and the call is
    decided again without the standing rules. Else the call is written as a
    proposal, and the refusal names the owner's command that allows it."""
    from dataclasses import replace

    from opendaisugi import ask as _ask

    cwd = payload.get("cwd") or ""
    session = payload.get("session_id") or ""
    kind = "shell" if decision.step_type == "shell" else decision.tool_name
    pid = _ask.command_id(kind, cwd, session, decision.detail)
    if pid is None or not isinstance(cwd, str) or not isinstance(session, str):
        return decision
    facts = {
        "tool_name": decision.tool_name,
        "cwd": cwd,
        "session_id": session,
        "detail": decision.detail,
    }
    try:
        if _ask.take_approval(root, pid, **facts):
            _CALL.approved = True
            try:
                again = evaluate_call(
                    payload,
                    envelope,
                    mode=mode,
                    verify_timeout_s=verify_timeout_s,
                    fmt=fmt,
                    root=root,
                )
            finally:
                _CALL.approved = False
            return replace(again, reason=f"approved once by the owner ({pid}): {again.reason}")
        pane = os.environ.get("COPPICE_PANE") or None
        _ask.propose_command(root, pid, rule=decision.reason, pane=pane, **facts)
    except Exception:  # noqa: BLE001 - the refusal stands as it was
        return decision
    return replace(
        decision,
        # Approvals come only from the owner's phone tap.
        reason=f"{decision.reason} The owner can allow this one call with a tap on the phone: {pid}",
    )


EDIT_REFUSAL = "the operator's edit does not pass the warden"

# What an ask adds to the rule's reason. Claude Code shows it in its prompt;
# in a -p run Claude Code denies the call and the model reads it.
ASK_NOTE = (
    "Claude Code asks the person to allow this one call; with no one to answer, it is denied."
)

# The permission modes in which Claude Code is documented to show a hook's
# ask as its prompt (default, acceptEdits, plan) or to deny it (dontAsk).
# bypassPermissions is left out: its docs do not say it prompts, so an ask
# there might let the call run. auto is left out until a live test shows a
# person gets the prompt: open reports say its classifier answers instead.
# A payload with no mode proves nothing and is left out too.
_ASKING_MODES = frozenset({"default", "acceptEdits", "plan", "dontAsk"})


def host_can_ask(fmt: str, claude_ask: bool, payload: Any) -> bool:
    """True when this hook may answer ask: the claude format, the hook
    passes --claude-ask, the payload names a permission mode that prompts
    or denies, and the payload is not Codex's. Codex runs the claude-shaped
    hook, reads an ask as an allow, and sends ``turn_id``, which Claude Code
    does not: a payload with that key never asks, whatever the flag says."""
    if not (claude_ask and fmt == "claude" and isinstance(payload, dict)):
        return False
    if "turn_id" in payload:
        return False
    mode = payload.get("permission_mode")
    return isinstance(mode, str) and mode in _ASKING_MODES


# The ask a host-ask report carries (_maybe_report_state): coppice's id for
# the harness's own prompt (prompthold.go harnessAskID), and how long, at
# least, no report but the warden's may replace it. The Notification hook
# uses the same pair.
HOST_ASK_ID = "harness"
HOST_ASK_HOLD_S = 90.0


def _host_ask(decision: WardenDecision) -> WardenDecision:
    """An unknown call, answered ask. No phone proposal is written: the
    host's prompt is the approval."""
    from dataclasses import replace

    return replace(decision, host_ask=True, reason=f"{decision.reason} {ASK_NOTE}")


def _asks(decision: WardenDecision, can_ask: bool) -> bool:
    return can_ask and decision.unknown and decision.would_deny and not decision.allow


def _recheck_edit(
    payload: dict[str, Any],
    decision: WardenDecision,
    envelope: Envelope,
    *,
    mode: str,
    verify_timeout_s: float,
    fmt: str,
    root: Path | None,
) -> WardenDecision:
    """Run an operator-edited call through the whole decision again.

    The operator allowed the call they saw. The host runs the edit instead,
    so the edit must pass everything a call must pass: the pane rule, the
    hard-deny rules and the envelope. An edit that fails any of them, or
    that is not a JSON object, is denied, and no second ask is posted.
    """
    from dataclasses import replace

    edit = decision.updated_input
    if not isinstance(edit, dict):
        return replace(
            decision,
            allow=mode == "audit",
            reason=f"{EDIT_REFUSAL}: the edit is not a JSON object",
            updated_input=None,
        )
    again = evaluate_call(
        {**payload, "tool_input": edit},
        envelope,
        mode=mode,
        verify_timeout_s=verify_timeout_s,
        fmt=fmt,
        root=root,
    )
    if not again.would_deny:
        return decision
    return replace(
        again,
        ask=True,
        reason=f"{EDIT_REFUSAL}: {again.reason}",
        answered_by=decision.answered_by,
        who_from=decision.who_from,
    )


# How long a proposal an operator makes with "allow for this task" stays
# listed before it expires. The same span the session view uses.
_TASK_PROPOSAL_TTL_S = 30 * 86400


def _propose_for_task(
    root: Path, payload: dict[str, Any], decision: WardenDecision, tool_use_id: str
) -> None:
    """Record an operator's "allow for this task" as a proposed envelope
    edit. Nothing applies it. Best-effort: a failed write changes no
    verdict."""
    from opendaisugi import ask as _ask

    try:
        _ask.propose(
            root,
            kind="allow-pattern",
            scope="task",
            expires_at=time.time() + _TASK_PROPOSAL_TTL_S,
            body={
                "sessionId": payload.get("session_id"),
                "toolUseId": tool_use_id,
                "toolInput": payload.get("tool_input"),
                "clause": decision.clause,
                "tier": decision.tier,
            },
        )
    except Exception:  # noqa: BLE001 - a proposal is best-effort by contract
        pass


_PANE_ENV_VARS: tuple[str, ...] = ("COPPICE_PANE", "HERDR_PANE_ID", "HERDR_PANE", "TMUX_PANE")


def _string_harness_session_id(payload: dict[str, Any]) -> str | None:
    """The payload's own session_id, kept only when it is actually a string.

    A hook payload is untrusted input: session_id can arrive as anything
    JSON allows. harness_session_id ends up in a PaneStateEvent and in the
    session tree's own header, both of which expect a string or nothing,
    so a non-string value is dropped here rather than carried through.
    """
    raw = payload.get("session_id")
    return raw if isinstance(raw, str) else None


def _pane_from_env() -> str | None:
    """The running pane's id, read straight from the environment.

    Checked in order: COPPICE_PANE, then HERDR_PANE_ID, then HERDR_PANE,
    then TMUX_PANE. None when none of the four is set. Reads os.environ
    only, no injected mapping: this module is part of the layer and may
    not import opendaisugi.floor, which owns the PaneStateEvent contract
    this value ends up in.
    """
    for name in _PANE_ENV_VARS:
        value = os.environ.get(name)
        if value:
            return value
    return None


# Set on a resident warden server's handler thread for the length of one
# call. See resident_call.
_resident = threading.local()

# warden_server.py's serve() drops these four from a resident server's own
# os.environ at start, so os.environ inside that process is already
# pane-free by the time any call runs. _pane_free_env() below filters them
# out again anyway rather than trust that invariant blindly: a resident
# report must never carry pane identity from this process's own
# environment, whatever else changes.
_RESIDENT_PANE_ENV_KEYS = ("COPPICE_SOCK", "COPPICE_PANE", "HERDR_PANE_ID", "HERDR_PANE")


def _pane_free_env() -> dict[str, str]:
    """A copy of this process's own environment with the four coppice/Herdr
    pane variables removed, and everything else (PATH, HOME,
    XDG_RUNTIME_DIR, ...) kept. Used for a resident report's ``env=``
    argument: an empty ``{}`` would starve the Herdr CLI subprocess of its
    own environment (it needs more than PATH to find its daemon), and a
    resident report must not use this process's environment for pane
    identity either way. This gives both at once.
    """
    return {k: v for k, v in os.environ.items() if k not in _RESIDENT_PANE_ENV_KEYS}


def _fenced_origin() -> dict[str, Any] | None:
    """The capture origin of this call: fenced, with the workspace, when the
    resident warden's caller runs inside a live fence run
    (fence_runs.bound_workspace); None otherwise."""
    if not getattr(_resident, "on", False):
        return None
    ws = (getattr(_resident, "caller", None) or {}).get("workspace")
    return {"fenced": True, "workspace": ws} if ws else None


@contextmanager
def resident_call(
    *,
    sock: str | None = None,
    pane: str | None = None,
    herdr_pane: str | None = None,
    peer_pid: int | None = None,
    data_dir: str | None = None,
    workspace: str | None = None,
) -> Iterator[None]:
    """Mark the calls made inside this block as served by the resident warden.

    The resident warden serves every session from one process. Its own
    environment names no pane at all (it drops COPPICE_SOCK, COPPICE_PANE,
    HERDR_PANE_ID and HERDR_PANE at start; see warden_server.py's serve()),
    so a resident call never names a transcript path or a harness session
    id to coppice: either would let a wrongly-attributed pane read another
    session's transcript or resume another session. The session tree keeps
    both.

    ``sock``/``pane``/``herdr_pane`` are the CALLER's own pane identity, as
    the request that reached the resident server named it explicitly
    (warden_server.py reads them off the wire request, never off this
    process's environment). ``peer_pid`` is different in kind: it is the
    real OS pid of whatever process connected to warden.sock for this call,
    read with SO_PEERCRED by warden_server.py's handler, never taken from
    the request body a caller controls. ``_report_and_append_state`` reads
    all four back out through ``_resident.caller`` and passes them
    straight to ``report_state``, the one place that still validates and
    delivers them, so the live coppice report lands on the caller's own
    pane, never on whichever pane the resident server happened to start
    in, never on nothing just because this process's environment was
    cleared, and (with ``peer_pid`` naming a real pid) never on a pane
    some OTHER caller merely claimed to be. The flag and the caller
    identity are both per thread, so the resident server's other threads
    and an in-process warden are not touched.

    ``data_dir`` is the caller's COPPICE_DATA_DIR, as its request named
    it. The hard-deny rules guard that directory's secrets and files the
    same as the default data directory's. It can only add a guarded
    directory, never take the default ones away.

    ``workspace`` is the workspace of the fence run the caller runs under
    (fence_runs.bound_workspace, from the peer pid), or None. A resident
    checkpoint is taken only inside it (FN-R-21).
    """
    prev_on = getattr(_resident, "on", False)
    prev_caller = getattr(_resident, "caller", None)
    _resident.on = True
    _resident.caller = {
        "sock": sock,
        "pane": pane,
        "herdr_pane": herdr_pane,
        "peer_pid": peer_pid,
        "data_dir": data_dir,
        "workspace": workspace,
    }
    try:
        yield
    finally:
        _resident.on = prev_on
        _resident.caller = prev_caller


def _report_and_append_state(
    root: Path,
    *,
    session_id: str,
    harness: str,
    cwd: str,
    harness_session_id: str | None,
    transcript_path: str | None,
    state: str,
    detail: str,
    ask: dict[str, Any] | None = None,
    tree: "SessionTree | None" = None,
    verdict: dict[str, Any] | None = None,
    mode: str | None = None,
) -> None:
    """Build one PaneStateEvent, deliver it, and mirror it into the session
    tree — three INDEPENDENT best-effort steps (spec-01): a socket failure
    must not also swallow the purely-local tree write, and neither may
    ever change a verdict.

    Shared by the live 'blocked' report (posted inside _maybe_ask, before
    the wait — there is no already-open tree to reuse there) and the final
    'working' report (posted once warden_and_contract's pipeline is done —
    _log_tree already opened one). ``tree``, when given, is reused instead
    of reopening the session tree file and rescanning it for its head a
    second time on the SAME warden call (S4, spec-01) — SessionTree.append's
    only expensive path (session_tree.py's head()/_compute_head) is a full
    ``path.read_text()``.

    ALL of the exception boundaries below matter: this is called (directly,
    for the blocked report; via _maybe_report_state, for the final report)
    from inside _maybe_ask/warden_and_contract's flow, where an escape must
    never propagate — for the blocked report specifically, it sits between
    post_ask and wait_answer, and an escape there would skip the wait
    entirely, leaving an operator's ask posted but never honored.
    """
    try:
        from opendaisugi._state_report import (
            _valid_coppice_pane_id,
            build_event,
            report_transcript_path,
        )

        resident = getattr(_resident, "on", False)
        # The caller's own pane identity, as resident_call() was entered
        # with it. Never this process's own environment, which the
        # resident server drops at start (warden_server.py's serve()).
        caller = (getattr(_resident, "caller", None) or {}) if resident else {}
        # The claimed pane is only a string the wire request carried; it is
        # authenticated against the caller's real peer_pid inside
        # report_state's own coppice leg below, but that authentication
        # happens on the LIVE coppice connection, not here. This event
        # body is written into the local session tree regardless of what
        # coppice ends up doing with the report, so an unshaped claim
        # (never a real coppice pane id in the first place) must not be
        # carried into it either: validate it here too, the same shape
        # check report_state itself applies, or drop it.
        claimed_pane = caller.get("pane") if resident else None
        resident_pane = claimed_pane if _valid_coppice_pane_id(claimed_pane) else None
        ev_json = build_event(
            session_id=session_id,
            harness=harness,
            state=state,
            source="warden",
            harness_session_id=None if resident else harness_session_id,
            pane=resident_pane if resident else _pane_from_env(),
            detail=detail,
            ask=ask,
            transcript_path=None if resident else report_transcript_path(transcript_path),
            verdict=verdict,
            mode=mode,
        )
    except Exception:  # noqa: BLE001 — best-effort by contract
        return
    try:
        from opendaisugi._state_report import report_state

        if resident:
            # A pane-free copy of this process's real environment, not {}.
            # report_state already ignores env for IDENTITY once any of
            # sock/pane/herdr_pane is given, but the Herdr leg still uses
            # env for the herdr subprocess's own environment (PATH to find
            # the binary, HOME/XDG_RUNTIME_DIR for it to run at all). An
            # empty env starves that subprocess, not just the identity it
            # must never read from here.
            report_state(
                ev_json,
                env=_pane_free_env(),
                sock=caller.get("sock"),
                pane=caller.get("pane"),
                herdr_pane=caller.get("herdr_pane"),
                peer_pid=caller.get("peer_pid"),
            )
        else:
            report_state(ev_json)
    except Exception:  # noqa: BLE001 — best-effort by contract
        pass
    try:
        from opendaisugi.session_tree import SessionTree

        t = tree
        if t is None:
            t = SessionTree.open_or_create(
                root.parent / "sessions",
                session_id=session_id,
                harness=harness,
                cwd=cwd,
                harness_session_id=harness_session_id,
                transcript_path=transcript_path,
            )
        t.append("state", json.loads(ev_json))
    except Exception:  # noqa: BLE001 — best-effort by contract
        pass


def _floor_mode(mode: str) -> str:
    """The mode as the floor names it: ``enforce`` is ``enforcing``, and
    every other value, ``audit`` included, is ``watching``. A mode the
    warden does not know never reads as enforcing."""
    return "enforcing" if mode == "enforce" else "watching"


def _report_blocked(
    root: Path,
    payload: dict[str, Any],
    decision: WardenDecision,
    *,
    session_id: str | None,
    fmt: str,
    tool_use_id: str,
    deadline: float,
) -> None:
    """Live-report 'blocked' the moment an ask is posted to a present
    operator — before the wait, not after. That is the only point this
    state is actually true, and the only point a floor watching warden.sock
    can show a countdown against the ask's deadline.

    The whole body is wrapped, matching _log_tree/_maybe_checkpoint's own
    pattern: this sits BETWEEN post_ask and wait_answer (_maybe_ask), so
    an escape here must never propagate on its own — it would skip
    wait_answer entirely, leaving a posted ask nobody ever waits on.
    _maybe_ask ALSO wraps its call to this function as a second line of
    defense (spec-01).
    """
    try:
        sid = _safe_session_id(session_id or payload.get("session_id"))
        _report_and_append_state(
            root,
            session_id=sid,
            harness=_HARNESS_BY_FMT.get(fmt, fmt),
            cwd=str(payload.get("cwd") or ""),
            harness_session_id=_string_harness_session_id(payload),
            transcript_path=payload.get("transcript_path"),
            state="blocked",
            detail=f"awaiting operator: {decision.reason}"[:200],
            ask={
                "id": tool_use_id,
                "tool": str(decision.tool_name or "unknown"),
                "summary": decision.detail,
                "deadline": deadline,
                "tier": decision.tier,
            },
            verdict={
                "decision": "ask",
                "tool": str(decision.tool_name or "unknown"),
                "clause": decision.clause,
            },
            mode=_floor_mode(decision.mode),
        )
    except Exception:  # noqa: BLE001 — best-effort by contract; the wait must still happen
        pass


def _maybe_report_state(
    root: Path,
    payload: dict[str, Any] | None,
    decision: WardenDecision,
    *,
    session_id: str | None,
    fmt: str,
    tree: "SessionTree | None",
) -> None:
    """Best-effort: tell whatever floor is listening the call resolved.

    Runs once the verdict, the tree write, and any checkpoint are all final
    (spec-01) — mirrors _log_tree's own placement and contract. Any ask
    this call triggered is already resolved by the time this runs
    (_maybe_ask blocks synchronously), so the state reported here is
    'working': allow vs deny shows up in DETAIL, not in floor STATE —
    'blocked' means waiting on a human, never 'was denied'. The one
    exception is a host ask: the host's prompt waits on the person after
    this call returns, so the state is 'blocked', with the harness ask id.

    ``tree`` is the SessionTree `_log_tree` already opened for this same
    call (or `None` if that failed) — passed through so the state entry
    lands in the SAME tree object right after the verdict entry (S4/S5:
    no second file open+scan, and the file order is guaranteed
    tool_call → verdict → state by construction). The whole body is
    wrapped so a failure in this preamble (session-id sanitizing, the
    detail format string, the harness lookup) cannot escape either — its
    call site in warden_and_contract wraps it again, matching the pattern
    _report_blocked/`_maybe_ask` use (B4, spec-01).

    A non-dict ``payload`` (unparseable hook stdin — no tool call ever
    happened) reports nothing, mirroring ``_log_tree``'s own guard: there
    is no real call to say "resolved" about, and reporting one would create
    a session-tree directory for a session_id that only exists because a
    fallback filled it in (regression: ``test_no_payload_writes_nothing``).
    """
    if not isinstance(payload, dict):
        return
    try:
        p = payload
        sid = _safe_session_id(session_id or p.get("session_id"))
        detail = "verdict=allow" if decision.allow else f"verdict=deny clause={decision.clause}"
        state, ask, word = "working", None, "allow" if decision.allow else "deny"
        if decision.host_ask:
            # The host draws its prompt after this call returns. Mark the
            # pane blocked now, so coppice holds typing before the screen
            # or the Notification hook shows the prompt. The id is the one
            # coppice keeps for the harness's own prompt: the hold stands
            # until a later report replaces it.
            state, word = "blocked", "ask"
            detail = f"asking the person: {decision.reason}"
            ask = {
                "id": HOST_ASK_ID,
                "tool": str(decision.tool_name or "unknown"),
                "summary": decision.detail,
                "deadline": time.time() + HOST_ASK_HOLD_S,
                "tier": decision.tier,
            }
        _report_and_append_state(
            root,
            session_id=sid,
            harness=_HARNESS_BY_FMT.get(fmt, fmt),
            cwd=str(p.get("cwd") or ""),
            harness_session_id=_string_harness_session_id(p),
            transcript_path=p.get("transcript_path"),
            state=state,
            detail=detail[:200],
            ask=ask,
            tree=tree,
            verdict={
                "decision": word,
                "tool": str(decision.tool_name or "unknown"),
                # An allow names a clause only when an enforcing warden would
                # have denied the call, which in watching mode is the news.
                "clause": decision.clause if decision.would_deny else "",
            },
            mode=_floor_mode(decision.mode),
        )
    except Exception:  # noqa: BLE001 — best-effort by contract
        pass


# A dispatched verification gets this fraction of the warden's inner budget as
# the bound on the whole verify_via call, oracle included. The rest is slack
# so the join in _verify_with_timeout always sees a verdict. Without the
# split one hung client turns every tool call into a permanent "warden internal
# error" deny with no clue which client did it.
_DISPATCH_BUDGET_FRACTION = 0.5


def _warden_root(root: Path | None) -> Path:
    """The warden root in force: the one given, else the data dir's ``warden``."""
    from opendaisugi import DEFAULT_DATA_DIR

    return Path(root) if root is not None else DEFAULT_DATA_DIR / "warden"


def _configured_dialect_pin(root: Path | None = None) -> str | None:
    """The dialect hash config.yaml pins for enforcement, read now, or None.

    The file is ``root.parent / "config.yaml"``, as for the verifier client.
    A config that cannot be read pins nothing, so the words stay in audit,
    as an unreadable ``warden_mode`` falls back to audit.
    """
    from opendaisugi.config import load_config

    try:
        pin = load_config(_warden_root(root).parent / "config.yaml").dialect_enforce
    except Exception:  # noqa: BLE001 - an unreadable config is audit
        return None
    return pin if isinstance(pin, str) and pin else None


def _dialect_pin(mode: str, root: Path | None = None) -> str | None:
    """The dialect hash the warden enforces the words under (SG-9).

    ``dialect_enforce`` in config.yaml when it is set; else this build's
    hash when the warden's mode is ``enforce``; else None (the words are
    audited). A pin that differs from this build's hash makes every word use
    a violation, in both modes.
    """
    pin = _configured_dialect_pin(root)
    if pin is not None:
        return pin
    if mode == "enforce":
        from opendaisugi.dialect import DIALECT_HASH

        return DIALECT_HASH
    return None


def _configured_verifier_client(root: Path | None = None) -> tuple[Path, str]:
    """The warden root and the verifier_client named beside it, read now.

    The config file is ``root.parent / "config.yaml"``, the same file
    ``resolve_warden_mode`` reads, so a hook run with ``--root /srv/x/warden``
    takes both its mode and its verifier from ``/srv/x/config.yaml``. A
    config that cannot be read names python, so verification never skips.
    """
    from opendaisugi.config import load_config

    warden_root = _warden_root(root)
    try:
        client = load_config(warden_root.parent / "config.yaml").verifier_client
    except Exception:  # noqa: BLE001 - a broken config must not skip verification
        client = "python"
    return warden_root, str(client or "python")


def _dispatch_verify(
    plan: ActionPlan,
    envelope: Envelope,
    *,
    timeout_s: float,
    root: Path | None = None,
    dialect_base: str | None = None,
    mode: str = "audit",
    fenced: bool = False,
):
    """Verify with the client this warden's config names, right now.

    The choice is read per call, which is what makes the verifier stage live:
    the resident warden is long-lived, so a cached choice would need a restart.
    verify_via runs the oracle too and returns the conjunction, so a dispatch
    failure costs a warning and never an allow; anything that still escapes is
    caught by evaluate_record's fail-closed except.

    The choice comes from ``root.parent / "config.yaml"`` and the dispatch
    record is written under ``root``, so ``daisugi modules`` for that data dir
    sees the dispatch. With no root the warden lives under the data dir, so a
    test that points the data dir at a temp directory never writes to the
    operator's home. ``dialect_base`` is the call's cwd, which a word's
    relative target and relative write paths are placed from.
    """
    warden_root, client = _configured_verifier_client(root)
    pin = _dialect_pin(mode, root)
    if client == "python":
        return verify(
            plan, envelope, strict=None, dialect_pin=pin, dialect_base=dialect_base, fenced=fenced
        )
    from opendaisugi.bench import options
    from opendaisugi.verifier_dispatch import verify_via

    return verify_via(
        client,
        plan,
        envelope,
        timeout_s=timeout_s * _DISPATCH_BUDGET_FRACTION,
        root=warden_root,
        locate=options.warden_client_argv,
        dialect_pin=pin,
        dialect_base=dialect_base,
        fenced=fenced,
    )


def caller_fenced() -> bool:
    """True when this call is served by the resident warden and the caller
    runs under a fence run (ADR-0028): the server found the record from the
    caller's SO_PEERCRED pid. An in-process call is never fenced, and no
    variable makes one so."""
    if not getattr(_resident, "on", False):
        return False
    caller = getattr(_resident, "caller", None) or {}
    return caller.get("workspace") is not None


def _verify_with_timeout(
    plan: ActionPlan,
    envelope: Envelope,
    timeout_s: float,
    root: Path | None = None,
    dialect_base: str | None = None,
    mode: str = "audit",
):
    """Run the configured verifier in a worker thread with an inner deny-on-timeout.

    Returns the VerificationResult, or raises TimeoutError when the verifier
    outlives the budget. The worker is a daemon thread — a hung Z3 query
    cannot pin the warden process open past its own deadline.
    """
    box: list[Any] = []
    err: list[BaseException] = []
    # Read here: the resident caller is per thread, and verify runs in its own.
    fenced = caller_fenced()

    def _run() -> None:
        try:
            box.append(
                _dispatch_verify(
                    plan,
                    envelope,
                    timeout_s=timeout_s,
                    root=root,
                    dialect_base=dialect_base,
                    mode=mode,
                    fenced=fenced,
                )
            )
        except BaseException as exc:  # noqa: BLE001 — re-raised on the caller side
            err.append(exc)

    worker = threading.Thread(target=_run, daemon=True)
    worker.start()
    worker.join(timeout_s)
    if worker.is_alive():
        raise TimeoutError(f"verifier exceeded the warden's inner time budget ({timeout_s}s)")
    if err:
        raise err[0]
    return box[0]


def evaluate_record(
    record: dict[str, Any],
    envelope: Envelope,
    *,
    mode: str = "audit",
    verify_timeout_s: float = _DEFAULT_VERIFY_TIMEOUT_S,
    root: Path | None = None,
    cwd: Workspace | str | None = None,
    call_cwd: str | None = None,
) -> WardenDecision:
    """Decide one already-normalized capture record against an envelope.

    Deny-by-default: every failure path inside this function resolves to a
    deny decision, never an exception to the caller. ``root`` is the warden
    root whose config names the verifier client; None means the data dir's.
    ``cwd`` is the workspace the tier reads: a ``Workspace``, or one
    directory that is both the working directory and the root. Without it,
    no write counts as inside the workspace. ``call_cwd`` is the call's own
    working directory; the dialect's words are placed from it.
    """
    decision = _evaluate_record(
        record,
        envelope,
        mode=mode,
        verify_timeout_s=verify_timeout_s,
        root=root,
        dialect_base=call_cwd,
    )
    decision.tier = _tier(record, decision, cwd, call_cwd)
    return decision


def _tier(
    record: dict[str, Any] | None,
    decision: WardenDecision,
    cwd: Workspace | str | None,
    call_cwd: str | None = None,
) -> str:
    """The tier of one decision. An allowed call is silent. A deny with no
    envelope clause behind it, such as an internal error or a timeout, is
    permanent. Any other deny takes the tier of the call's effect class.
    Any error here is permanent."""
    try:
        if not decision.would_deny:
            return SILENT
        if not decision.violations:
            return PERMANENT
        return tier_for(effect_class(record, cwd, call_cwd))
    except Exception:  # noqa: BLE001 - an unplaced call is permanent
        return PERMANENT


def _fence_enforced(result: Any) -> list[str]:
    """The fence-enforced findings of a verification result, without the prefix."""
    from opendaisugi.verify import FENCE_PREFIX

    return [
        w[len(FENCE_PREFIX) :]
        for w in getattr(result, "warnings", [])
        if w.startswith(FENCE_PREFIX)
    ]


def _word_audit(result: Any) -> list[str]:
    """The dialect audit warnings of a verification result."""
    from opendaisugi.dialect import AUDIT_PREFIX

    return [w for w in getattr(result, "warnings", []) if w.startswith(AUDIT_PREFIX)]


def _evaluate_record(
    record: dict[str, Any],
    envelope: Envelope,
    *,
    mode: str,
    verify_timeout_s: float,
    root: Path | None,
    dialect_base: str | None = None,
) -> WardenDecision:
    t0 = time.monotonic()
    tool_name = record.get("tool_name")
    step_type = record.get("step_type")
    detail = str(record.get("command") or record.get("path") or record.get("url") or "")
    try:
        steps = _records_to_steps([record])
        if not steps:
            return _deny(
                mode,
                f"could not synthesize a step for tool {tool_name!r}",
                tool_name=tool_name,
                step_type=step_type,
                detail=detail,
                t0=t0,
            )
        plan = ActionPlan(source="call-time-warden", task=envelope.task, steps=steps)
        result = _verify_with_timeout(plan, envelope, verify_timeout_s, root, dialect_base, mode)
        word_audit = _word_audit(result)
        fence_enforced = _fence_enforced(result)
        if result.ok:
            timeout_warnings = [w for w in result.warnings if is_z3_timeout_warning(w)]
            if timeout_warnings:
                # verify() kept this Z3 `unknown` as a warning (lenient
                # library default), but the warden decides whether to let a
                # call run right now. It must never allow one whose check
                # could not finish, whatever the envelope's stakes. Audit
                # mode still logs this as a would-deny, same as any other
                # deny (see _log_audit's caller, warden_and_contract).
                decision = _deny(
                    mode,
                    "the verifier could not finish a check in time; denied ("
                    + "; ".join(timeout_warnings)
                    + ")",
                    tool_name=tool_name,
                    step_type=step_type,
                    detail=detail,
                    t0=t0,
                    envelope_id=result.envelope_id,
                    plan_id=result.plan_id,
                )
                decision.word_audit = word_audit
                decision.fence_enforced = fence_enforced
                return decision
            return WardenDecision(
                allow=True,
                would_deny=False,
                reason="verified in envelope",
                mode=mode,
                tool_name=tool_name,
                step_type=step_type,
                detail=detail,
                elapsed_ms=(time.monotonic() - t0) * 1000,
                violations=[],
                envelope_id=result.envelope_id,
                plan_id=result.plan_id,
                word_audit=word_audit,
                fence_enforced=fence_enforced,
            )
        summary = (
            "; ".join(f"{v.stage}: {v.message}" for v in result.violations) or "verification failed"
        )
        decision = _deny(
            mode,
            summary,
            tool_name=tool_name,
            step_type=step_type,
            detail=detail,
            t0=t0,
            violations=[v.model_dump(mode="json") for v in result.violations],
            envelope_id=result.envelope_id,
            plan_id=result.plan_id,
        )
        decision.word_audit = word_audit
        decision.fence_enforced = fence_enforced
        decision.unknown = _envelope_miss(decision.violations)
        return decision
    except Exception as exc:  # noqa: BLE001 — fail-closed: any error denies
        try:
            chosen = _configured_verifier_client(root)[1]
        except Exception:  # noqa: BLE001 - the deny must not depend on the config
            chosen = "python"
        via = "" if chosen == "python" else f" with verifier_client={chosen}"
        hint = (
            ""
            if chosen == "python"
            else " Set verifier_client: python in config.yaml to rule out the client."
        )
        return _deny(
            mode,
            f"warden internal error{via} (denied fail-closed): {exc}.{hint}",
            tool_name=tool_name,
            step_type=step_type,
            detail=detail,
            t0=t0,
        )


# The shell-access findings of the permissions stage: a path outside the
# envelope's file scopes (verify._check_shell_accesses).
_UNCOVERED_ACCESS = frozenset(
    {
        "shell_write",
        "shell_read",
        "redirect_write",
        "redirect_read",
        "shell_write_tree",
        "shell_read_tree",
    }
)
_NET_DEVICES = ("/dev/tcp", "/dev/udp")


def _uncovered(v: dict[str, Any]) -> bool:
    """True when one violation says only that the envelope does not cover
    the call: a command head, a path, a host or an MCP tool not in an
    allowlist or scope, or a whole capability (shell, network) the envelope
    does not grant. The shapes are named one by one, by the violation's
    detail keys, so a rule that decided (an mcp_rules deny or cap, a line
    with shell metacharacters, an opaque interpreter, a /dev/tcp access, a
    URL scheme, the interpreter depth) is never one of them."""
    if v.get("stage") != "permissions":
        return False
    detail = v.get("detail")
    message = v.get("message")
    if not isinstance(detail, dict) or not isinstance(message, str):
        return False
    step = detail.get("step")
    keys = set(detail) - {"step"}
    if keys == {"command_head", "depth"}:
        return True
    if keys == {"mcp_tool"}:
        tool = detail["mcp_tool"]
        return message.startswith(f"Step '{step}' MCP tool '{tool}' not in mcp_allowlist [")
    if len(keys) == 1:
        (key,) = keys
        value = detail[key]
        if key in _UNCOVERED_ACCESS:
            return isinstance(value, str) and not any(
                value == d or value.startswith(d + "/") for d in _NET_DEVICES
            )
        return key in ("shell_writes_unknown", "shell_reads_unknown", "path")
    if keys in ({"host", "url"}, {"mcp_tool", "argument"}):
        return True
    if not keys:
        return message in (
            f"Step '{step}' requires shell but envelope forbids it",
            f"Step '{step}' requires network but envelope forbids it",
        )
    return False


def _envelope_miss(violations: list[dict[str, Any]]) -> bool:
    """True when the envelope only failed to cover the call: there is a
    violation and every one is an uncovered one (:func:`_uncovered`). A rule
    that decided stays a deny: a predicate, a Z3 timeout, a delegation
    violation, and the permissions rules that refuse a call outright."""
    return bool(violations) and all(_uncovered(v) for v in violations)


def evaluate_call(
    payload: Any,
    envelope: Envelope,
    *,
    mode: str = "audit",
    verify_timeout_s: float = _DEFAULT_VERIFY_TIMEOUT_S,
    fmt: str = "claude",
    root: Path | None = None,
) -> WardenDecision:
    """Decide one raw hook payload against an envelope. Deny-by-default.

    Never raises: malformed payloads, unknown tools, verifier errors, and
    verifier timeouts all come back as deny decisions (allowed-but-flagged
    in audit mode). ``fmt`` selects the host-specific tool-name
    classification in hook's ``_payload_to_record``. It does not change
    verification itself.
    """
    t0 = time.monotonic()
    try:
        if not isinstance(payload, dict):
            return _deny(mode, "hook payload is not a JSON object", t0=t0)
        tool_name = payload.get("tool_name") or payload.get("tool") or payload.get("name")
        if not tool_name:
            return _deny(mode, "no tool name in hook payload", t0=t0)
        args = (envelope, mode, verify_timeout_s, root, t0)
        if is_patch_call(tool_name, fmt):
            return _decide_patch(payload, str(tool_name), *args)
        record = _payload_to_record(payload, fmt=fmt)
        # One record: once its hard rules pass, an escape in audit mode may
        # allow (_escape_outcome). A patch runs them once per file.
        _CALL.one_record = True
        try:
            return _decide(payload, record, str(tool_name), *args)
        finally:
            _CALL.one_record = False
    except Exception as exc:  # noqa: BLE001 — fail-closed: any error denies
        return _deny(mode, f"warden internal error (denied fail-closed): {exc}", t0=t0)


_TIER_RANK = {SILENT: 0, UNDOABLE: 1, PERMANENT: 2}


# DAISUGI_WARDEN_NOW pins the clock the deadline check reads, for tests. It
# is read as plain decimal Unix seconds, and only a later time than the real
# one counts: a pin can add denies, never extend a deadline.
_NOW_ENV = "DAISUGI_WARDEN_NOW"
_NOW_PIN = re.compile(r"[0-9]{1,12}(\.[0-9]{1,6})?")


def warden_now() -> float:
    """The time the deadline check reads: the real time, or a later pin."""
    now = time.time()
    pin = os.environ.get(_NOW_ENV)
    if pin is not None and _NOW_PIN.fullmatch(pin):
        now = max(now, float(pin))
    return now


def past_deadline(envelope: Envelope) -> bool:
    """True when the envelope has a deadline and the time is after it."""
    return envelope.deadline is not None and warden_now() > envelope.deadline


def deadline_reason(deadline: float | None) -> str:
    return (
        f"the envelope's deadline {json.dumps(deadline)} (Unix seconds) has passed; "
        "it starts no new work"
    )


def _call_policy(payload: Any, root: Path | None) -> Policy:
    """The policy in force for this call: the one warden_and_contract read
    for it, or a fresh read for a call judged on its own."""
    pol = getattr(_CALL, "policy", None)
    if pol is not None:
        return pol
    return _read_policy(payload, root)


def _read_policy(payload: Any, root: Path | None) -> Policy:
    """load_policy for this call. Any error is a strict policy: every call
    is denied, with the reason."""
    try:
        base = project_base(payload) if isinstance(payload, dict) else None
        return load_policy(_warden_root(root), base)
    except Exception as exc:  # noqa: BLE001 - fail closed
        return Policy(
            layers=["policy:strict"],
            strict=[f"the warden could not read its policy ({exc}), so it denies the call."],
        )


def _decide(
    payload: dict[str, Any],
    record: dict[str, Any] | None,
    tool_name: str,
    envelope: Envelope,
    mode: str,
    verify_timeout_s: float,
    root: Path | None,
    t0: float,
) -> WardenDecision:
    """Decide one normalized record of a call: the pane rule and the
    hard-deny rules first, then the envelope."""
    command = record.get("command") if record else None
    if record and record.get("step_type") == "shell" and isinstance(command, str):
        if len(command) > MAX_SHELL_COMMAND_CHARS:
            return _deny(
                mode,
                f"shell command is longer than {MAX_SHELL_COMMAND_CHARS} characters; the warden does not read it",
                tool_name=tool_name,
                step_type="shell",
                detail=command,
                t0=t0,
            )
    # The standing rules judge what the line touches, so they read it with
    # the data it writes cut out. The envelope reads it whole.
    judged = record
    if record and record.get("step_type") == "shell" and isinstance(command, str):
        judged = {**record, "command": dataless(command)}
    # An approval the owner gave for this one call lifts the standing rules
    # for it, once; the envelope still decides.
    approved = getattr(_CALL, "approved", False)

    def hard(reason: str, *, unknown: bool = False) -> WardenDecision:
        return WardenDecision(
            allow=False,
            would_deny=True,
            reason=reason,
            mode=mode,
            tool_name=tool_name,
            step_type=record.get("step_type") if record else None,
            detail=str((record or {}).get("command") or (record or {}).get("path") or ""),
            elapsed_ms=(time.monotonic() - t0) * 1000,
            pane_rule=True,
            unknown=unknown,
        )

    if not approved:
        # The invariants: what keeps the guarded agent from disarming or
        # rewriting its own warden. They run first, and no policy layer can
        # lift one.
        if pane_rule_hit(payload, judged, root):
            return hard(PANE_REFUSAL)
        if home_opaque_hit(payload, judged):
            return hard(HOME_OPAQUE_REFUSAL)
        if daisugi_config_hit(payload, judged, root=root):
            return hard(DAISUGI_CONFIG_REFUSAL)
        if opencode_plugin_hit(payload, judged):
            return hard(OPENCODE_PLUGIN_REFUSAL)
        hook = hook_config_hit(payload, judged)
        if hook is not None:
            return hard(hook)
        tree_why = tree_write_reason(payload, judged)
        if tree_why is not None:
            return hard(tree_why)
        if warden_change_hit(payload, judged):
            return hard(WARDEN_CHANGE_REFUSAL)
        # The state rule cuts the data itself: it asks whether the line
        # names a data dir of the whole line, and places the writes from
        # the cut one (security O45).
        state_dir = warden_state_hit(payload, record, root)
        if state_dir is not None:
            return hard(warden_state_refusal_for(state_dir, payload, record, root))
        # The policy: the rules in the layers in force, which a person can
        # read, change or drop (warden_policy).
        policy = _call_policy(payload, root)
        if policy.strict:
            return hard(policy.strict[0])
        got = first_hit(policy, payload, judged, root)
        if got is not None:
            rule, reason = got
            return hard(reason, unknown=rule.decision == "ask")
        # The unread rule runs last, after every other rule: its deny is
        # the one a host may turn into an ask, so a line it cannot read must
        # first pass every rule that would deny it outright. An operator
        # verb in a line the warden cannot read stays a hard deny: the verb
        # rules leave such a line to this one.
        if unread_hit(payload, judged):
            return hard(
                UNREAD_REFUSAL,
                unknown=not names_operator_verb(str((judged or {}).get("command") or "")),
            )
        # A write of daisugi's own that is no invariant: a write to the
        # owner's conversation memory. It runs after every deny, so its ask
        # never lifts one; a read of the memory passes (daisugi_verbs).
        if pando_write_hit(payload, judged):
            return hard(PANDO_REFUSAL, unknown=True)
    if getattr(_CALL, "one_record", False):
        _CALL.hard_rules_passed = True
    if past_deadline(envelope):
        return _deny(
            mode,
            deadline_reason(envelope.deadline),
            tool_name=tool_name,
            step_type=record.get("step_type") if record else None,
            detail=str((record or {}).get("command") or (record or {}).get("path") or ""),
            t0=t0,
        )
    if record is None:
        return _deny(
            mode,
            f"unrecognized tool {tool_name!r} — not in the warden's "
            "classification map, denied by default",
            tool_name=tool_name,
            t0=t0,
        )
    cwd = workspace_root(payload.get("cwd"), os.environ.get(_PROJECT_DIR_ENV))
    call_cwd = payload.get("cwd") if isinstance(payload.get("cwd"), str) else None
    decision = evaluate_record(
        record,
        envelope,
        mode=mode,
        verify_timeout_s=verify_timeout_s,
        root=root,
        cwd=cwd,
        call_cwd=call_cwd,
    )
    if (
        not decision.would_deny
        and record.get("step_type") == "mcp"
        and record.get("mcp_server") == spawn.SPAWN_SERVER
        and record.get("mcp_tool") == spawn.SPAWN_NAME
    ):
        decision = _decide_delegate_call(
            payload, record, decision, envelope, mode, verify_timeout_s, root, t0, cwd, call_cwd
        )
    return decision


def _decide_delegate_call(
    payload: dict[str, Any],
    record: dict[str, Any],
    decision: WardenDecision,
    envelope: Envelope,
    mode: str,
    verify_timeout_s: float,
    root: Path | None,
    t0: float,
    cwd: Any,
    call_cwd: str | None,
) -> WardenDecision:
    """Check the effects of an allowed spawn MCP call: the spawn reads
    the file its ``path`` names, and a remote worker gets the file's text.
    The envelope must allow the read, and the network send to a remote
    worker. The MCP allowlist alone does not grant them."""
    from dataclasses import replace

    tool_name = str(record.get("tool_name"))
    args = record.get("arguments")
    if not isinstance(args, dict):
        args = {}
    path = args.get("path")
    if not isinstance(path, str) or not os.path.isabs(path):
        return _deny(
            mode,
            "spawn: the path must be an absolute path, so the warden checks the file "
            "the spawn reads",
            tool_name=tool_name,
            step_type="mcp",
            detail=path if isinstance(path, str) else "",
            t0=t0,
        )
    if envelope.stakes == "physical":
        return _deny(
            mode,
            "spawn: the spawn is refused under physical stakes",
            tool_name=tool_name,
            step_type="mcp",
            detail=path,
            t0=t0,
        )
    norm = os.path.normpath(path)
    # A code write reads its target only when the target exists; a new
    # file is drafted from the request alone. lexists, as the tool reads it.
    writes_new = args.get("mode") == "code_write" and not os.path.lexists(norm)
    if writes_new:
        return _delegate_send(
            payload, decision, envelope, mode, verify_timeout_s, root, cwd, call_cwd, norm
        )
    read = {
        "captured_at": time.time(),
        "session_id": _safe_session_id(payload.get("session_id")),
        "tool_name": "Read",
        "step_type": "file_read",
        "path": norm,
    }
    read.update(join_keys(payload))
    got = evaluate_record(
        read,
        envelope,
        mode=mode,
        verify_timeout_s=verify_timeout_s,
        root=root,
        cwd=cwd,
        call_cwd=call_cwd,
    )
    if got.would_deny:
        return replace(got, tool_name=tool_name, reason=f"spawn reads {norm}: {got.reason}")
    return _delegate_send(
        payload, decision, envelope, mode, verify_timeout_s, root, cwd, call_cwd, norm
    )


def _delegate_send(
    payload: dict[str, Any],
    decision: WardenDecision,
    envelope: Envelope,
    mode: str,
    verify_timeout_s: float,
    root: Path | None,
    cwd: Any,
    call_cwd: str | None,
    norm: str,
) -> WardenDecision:
    """The network send of a spawn call to a remote worker: the
    envelope must allow it."""
    from dataclasses import replace

    tool_name = decision.tool_name
    if root is None:
        return decision
    rule = spawn.acting_rule(root)
    route = spawn.route_spawn(
        root.parent, envelope, allow_remote=rule.allow_remote if rule else False
    )
    if route.ok and route.tier == "remote":
        send = {
            "captured_at": time.time(),
            "session_id": _safe_session_id(payload.get("session_id")),
            "tool_name": "WebFetch",
            "step_type": "network",
            "url": route.url,
        }
        send.update(join_keys(payload))
        got = evaluate_record(
            send,
            envelope,
            mode=mode,
            verify_timeout_s=verify_timeout_s,
            root=root,
            cwd=cwd,
            call_cwd=call_cwd,
        )
        if got.would_deny:
            return replace(
                got,
                tool_name=tool_name,
                reason=f"spawn sends {norm} to {route.host}: {got.reason}",
                tier=PERMANENT,
            )
    return decision


def _graft_redirect_reason(lines: int, min_lines: int) -> str:
    return (
        f"this file has {lines} lines, over the {min_lines}-line threshold for a whole "
        f"read. Call the spawn tool ({spawn.SPAWN_TOOL}) with the file's "
        "absolute path and your question: a worker model reads the file and returns "
        "exact quotes. For exact text before an edit, read the part you need with Read "
        f"and a limit of at most {min_lines} lines"
    )


def _maybe_graft(
    root: Path,
    payload: dict[str, Any],
    decision: WardenDecision,
    envelope: Envelope,
    fmt: str,
    verify_timeout_s: float = _DEFAULT_VERIFY_TIMEOUT_S,
    session_id: str | None = None,
) -> WardenDecision:
    """Apply a deny_redirect graft to an allowed whole read of a large file.

    Only an allowed call with no would-deny is grafted, so a graft never
    turns a deny into an allow. The rule matches a Read tool call under the
    claude format (the one host format where the spawn's tool name is
    known) of an absolute path the spawn can read, with more lines than
    the rule's threshold, and no integer ``limit`` at or below it. With no
    worker, or an envelope that would not allow the spawn call, the read
    goes through as the warden decided it. An audit rule only records, and so
    does any rule under an audit-mode warden: a cost deny never surprises an
    audit-mode user. The redirect is never a would-deny: it is a cost rule,
    not a safety one.

    A rule in audit or trial records the session's arm (``spawn.arm_of``
    of the safe session id) on every graft record. A trial rule redirects
    only in the graft arm.
    """
    from dataclasses import replace

    if fmt != "claude" or not decision.allow or decision.would_deny:
        return decision
    tool_name = payload.get("tool_name") or payload.get("tool") or payload.get("name")
    if tool_name != "Read" or decision.step_type != "file_read":
        return decision
    rule = spawn.acting_rule(root)
    if rule is None:
        return decision
    inp = payload.get("tool_input") or payload.get("args") or payload.get("input") or {}
    limit = inp.get("limit") if isinstance(inp, dict) else None
    if isinstance(limit, int) and not isinstance(limit, bool) and 0 < limit <= rule.min_lines:
        return decision
    record = _payload_to_record(payload, fmt=fmt)
    path = record.get("path") if record else None
    if not isinstance(path, str) or not os.path.isabs(path):
        return decision
    m = spawn.measure(path)
    if isinstance(m, str) or m.lines <= rule.min_lines:
        return decision
    graft: dict[str, Any] = {**rule.as_dict(), "lines": m.lines, "file_lines_over": rule.min_lines}
    arm = None
    if rule.state in ("audit", "trial"):
        arm = spawn.arm_of(rule, _safe_session_id(session_id))
        graft["arm"] = arm
    route = spawn.route_spawn(root.parent, envelope, allow_remote=rule.allow_remote)
    if not route.ok:
        graft.update(applied=False, why=route.reason)
        return replace(decision, graft=graft)
    graft["worker"] = route.as_dict()
    call = {
        "captured_at": time.time(),
        "session_id": _safe_session_id(payload.get("session_id")),
        "tool_name": spawn.SPAWN_TOOL,
        "step_type": "mcp",
        "mcp_server": spawn.SPAWN_SERVER,
        "mcp_tool": spawn.SPAWN_NAME,
        "arguments": {"path": path},
    }
    call.update(join_keys(payload))
    got = evaluate_record(
        call,
        envelope,
        mode=decision.mode,
        verify_timeout_s=verify_timeout_s,
        root=root,
        call_cwd=payload.get("cwd") if isinstance(payload.get("cwd"), str) else None,
    )
    if got.would_deny:
        graft.update(
            applied=False,
            why=f"the envelope would not allow the spawn tool: {got.reason}",
        )
        return replace(decision, graft=graft)
    if rule.state == "audit":
        graft.update(applied=False, why="the rule is in audit: the read is not denied")
        return replace(decision, graft=graft)
    if rule.state == "trial" and arm == "control":
        graft.update(
            applied=False, why="the session is in the trial's control arm: the read is not denied"
        )
        return replace(decision, graft=graft)
    if decision.mode == "audit":
        graft.update(applied=False, why="the warden is in audit mode: the read is not denied")
        return replace(decision, graft=graft)
    graft.update(applied=True, why=None)
    return replace(
        decision,
        allow=False,
        would_deny=False,
        reason=_graft_redirect_reason(m.lines, rule.min_lines),
        graft=graft,
    )


def _decide_patch(
    payload: dict[str, Any],
    tool_name: str,
    envelope: Envelope,
    mode: str,
    verify_timeout_s: float,
    root: Path | None,
    t0: float,
) -> WardenDecision:
    """Decide an OpenCode or Codex apply_patch as one file write per path it names,
    each placed from the call's working directory.

    A patch the warden cannot read, or a call with no absolute working
    directory, is denied. A hard-deny hit on any path
    decides the call. Else the call is allowed only when every path is, and
    a deny carries the worst tier among its paths.
    """
    inp = payload.get("tool_input") or payload.get("args") or payload.get("input") or {}
    # OpenCode sends patchText; Codex sends the patch as tool_input.command.
    text = None
    if isinstance(inp, dict):
        text = inp.get("patchText") if "patchText" in inp else inp.get("command")
    paths = parse_apply_patch(text)
    if paths is None:
        return _deny(
            mode,
            "apply_patch: the warden cannot read this patch, so it denies it. A patch "
            "needs Begin Patch and End Patch lines and at least one file header.",
            tool_name=tool_name,
            t0=t0,
        )
    cwd = payload.get("cwd")
    if not isinstance(cwd, str) or not os.path.isabs(cwd):
        return _deny(
            mode,
            "apply_patch: the call names no absolute working directory, so the warden "
            "cannot place the patch's paths. It denies the patch.",
            tool_name=tool_name,
            t0=t0,
        )
    decisions: list[WardenDecision] = []
    for raw in paths:
        # OpenCode resolves each patch path from the session directory,
        # so the warden checks the path it will write, not the text.
        path = os.path.normpath(os.path.join(cwd, raw))
        record: dict[str, Any] = {
            "captured_at": time.time(),
            "session_id": _safe_session_id(payload.get("session_id")),
            "tool_name": "Write",
            "step_type": "file_write",
            "path": path,
            "content_len": 0,
        }
        record.update(join_keys(payload))
        d = _decide(payload, record, tool_name, envelope, mode, verify_timeout_s, root, t0)
        if d.pane_rule:
            return d
        decisions.append(d)
    denies = [d for d in decisions if d.would_deny]
    chosen = decisions[-1]
    if denies:
        chosen = max(denies, key=lambda d: _TIER_RANK.get(d.tier, 2))
    chosen.tool_name = tool_name
    return chosen


# ---------------------------------------------------------------------------
# Envelope registration channel + disarm switch + host contract (I/O layer)
# ---------------------------------------------------------------------------


def _envelopes_dir(root: Path) -> Path:
    return root / "envelopes"


def _audit_dir(root: Path) -> Path:
    return root / "audit"


def _legacy_audit_dir(root: Path) -> Path:
    """Where the audit log was written while audit mode was called shadow
    mode. Nothing writes here now; the report still reads it, since it
    holds the operator's history."""
    return root / "shadow"


def _mkdir_private(d: Path) -> None:
    """Make ``d`` (and its parents) and set it 0700. The mode is set on the
    directory's own fd, opened without following a link, so a link planted
    at ``d`` is never chmod-ed through (GR-R-9): the link is left alone."""
    d.mkdir(parents=True, exist_ok=True, mode=0o700)
    try:
        fd = os.open(d, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC)
    except OSError:
        return
    try:
        if os.fstat(fd).st_uid == os.geteuid():
            os.fchmod(fd, 0o700)
    except OSError:
        pass
    finally:
        os.close(fd)


# A conservative starting shell allowlist for a generated envelope: read-
# oriented inspection plus version control and test runners. It is
# deliberately NOT a blanket ``*`` and omits the interpreters (``bash``,
# ``sh``) and anything that trivially shells out, because the operator is
# meant to *review and tighten or widen* this before trusting enforce mode.
# Shell allowlisting matches only the command head, and audit mode is where
# you discover what your real session actually needs.
_STARTER_SHELL_ALLOWLIST: tuple[str, ...] = (
    "cat",
    "cd",
    "echo",
    "find",
    "git",
    "grep",
    "head",
    "ls",
    "npm",
    "cargo",
    "printf",
    "pwd",
    "pytest",
    "python",
    "python3",
    "rg",
    "sort",
    "tail",
    "uniq",
    "wc",
    "which",
)


def starter_envelope(
    workspace: Path, *, stakes: str = "medium", allow_shell_decomposition: bool = False
) -> Envelope:
    """Generate a reviewable starter envelope for an existing session.

    This is the drafted-then-reviewed answer to "where does the envelope come
    from?" for an operator's *own* running session (roadmap Stage 1's open
    sub-problem; the onboarding funnel of Stage 6). It grants read/write
    within one workspace, a conservative shell head allowlist, and NO network
    — a sane, tight default that the operator edits before enforcing. It is
    not a security guarantee on its own; it is a starting point that audit
    mode and `daisugi warden report` help tune.

    ``allow_shell_decomposition`` carries ADR-0010's opt-in through to the
    registered envelope: with it on, a compound command (``a && b``, a pipe) is
    parsed by a real bash grammar and EVERY head is checked against the
    allowlist, instead of the blanket metacharacter rejection. Default off —
    the verdict stays a pure function of (plan, envelope), and the opt-in needs
    ``opendaisugi[shell]`` to be present or the step fails closed.
    """
    ws = str(Path(workspace).resolve())
    return Envelope(
        generated_by="opendaisugi.warden.starter_envelope",
        task=f"session in {ws}",
        permissions=Permission(
            file_read=[f"{ws}/**"],
            file_write=[f"{ws}/**"],
            shell=True,
            shell_allowlist=sorted(_STARTER_SHELL_ALLOWLIST),
            shell_allow_decomposition=allow_shell_decomposition,
            network=False,
            max_execution_time_s=60,
            max_output_size_mb=20,
        ),
        stakes=stakes,
    )


_DEV_CEILING_EXTRA_SHELL_ALLOWLIST: tuple[str, ...] = (
    "awk",
    "cp",
    "cut",
    "dart",
    "diff",
    "flutter",
    "go",
    "jq",
    "mkdir",
    "mv",
    "node",
    "npx",
    "rm",
    "ruff",
    "sed",
    "touch",
    "tr",
    "uv",
)


def dev_ceiling_envelope(
    workspace: Path, *, stakes: str = "medium", allow_tmp: bool = True
) -> Envelope:
    """Developer ceiling preset with ADR-0010 bash decomposition enabled.

    Keeps ``starter_envelope`` unchanged for strict backward compatibility while
    providing a lower-friction developer ceiling for real daily sessions:
    ``shell_allow_decomposition=True``, standard text/build/test CLI heads
    (still omitting ``*``, ``bash``, ``sh``, and network access), and optional
    ``/tmp/**`` scratch access.
    """
    ws = str(Path(workspace).resolve())
    scopes = [f"{ws}/**", "/tmp/**"] if allow_tmp else [f"{ws}/**"]
    allowlist = sorted(set(_STARTER_SHELL_ALLOWLIST) | set(_DEV_CEILING_EXTRA_SHELL_ALLOWLIST))
    return Envelope(
        generated_by="opendaisugi.warden.dev_ceiling_envelope",
        task=f"dev session in {ws}",
        permissions=Permission(
            file_read=list(scopes),
            file_write=list(scopes),
            shell=True,
            shell_allowlist=allowlist,
            shell_allow_decomposition=True,
            network=False,
            max_execution_time_s=60,
            max_output_size_mb=20,
        ),
        stakes=stakes,
    )


def register_envelope(
    envelope: Envelope, *, session_id: str | None = None, root: Path = DEFAULT_WARDEN_ROOT
) -> Path:
    """Register an envelope for the warden to check calls against.

    With a ``session_id`` the envelope binds to that session, and only a
    warden pinned to it (``--session``) reads it. Without one it becomes the
    ``default`` envelope every unpinned call is checked against. Files are
    private (0700 dir / 0600 file) — envelopes reveal what a session is
    allowed to touch.
    """
    # The warden reads its state only from directories no group or other user
    # can write (GR-R-1), so the root and envelopes/ are made private
    # whatever the umask, through no link (GR-R-9). A link at the file's name
    # is refused, never written through, and the file is read back with the
    # warden's own reader: a refusal there raises, so a registration never
    # reports success for an envelope the warden would not load.
    name = _safe_session_id(session_id) if session_id else "default"
    path = write_state_file(
        root,
        ("envelopes",),
        f"{name}.json",
        envelope.model_dump_json(indent=2),
        replace_link=False,
    )
    verify_written(root, ("envelopes",), f"{name}.json")
    return path


def load_envelope_checked(
    session_id: str | None, *, root: Path = DEFAULT_WARDEN_ROOT
) -> tuple[Envelope | None, str | None]:
    """``load_envelope`` with the third answer: (envelope, None); (None,
    None) when none is registered; (None, refusal) when the root, envelopes/
    or the file is refused (GR-R-7). A caller for whom an absence is the
    looser reading must treat the refusal as "cannot be read"."""
    name = _safe_session_id(session_id) if session_id else "default"
    text, refusal = probe_state_text(root, ("envelopes",), f"{name}.json")
    if text is None:
        return None, refusal
    return Envelope.model_validate_json(text), None


def load_envelope(session_id: str | None, *, root: Path = DEFAULT_WARDEN_ROOT) -> Envelope | None:
    """Load a session's own envelope, or ``default`` when no session is given.

    A named session never falls back to ``default``: a session with no
    envelope of its own has none, and the warden denies its calls.
    """
    return load_envelope_checked(session_id, root=root)[0]


def disarm(root: Path = DEFAULT_WARDEN_ROOT) -> Path:
    """One-command kill switch: an armed warden allows everything while the
    marker exists. Deliberately requires no allowed tool call — the operator
    runs it from any shell, outside the checked agent.

    The marker is written through the root's directory fd (GR-R-9): a link
    planted at ``DISARMED`` is refused, and the marker is read back with the
    warden's reader, so this never reports a kill switch the warden ignores."""
    path = write_state_file(
        root, (), _DISARM_FILENAME, "disarmed by operator\n", replace_link=False
    )
    verify_written(root, (), _DISARM_FILENAME)
    return path


def arm(root: Path = DEFAULT_WARDEN_ROOT) -> None:
    """Remove the disarm marker; the warden resumes evaluating calls. The
    marker goes through the root's directory fd (GR-R-9); a refused root
    raises StateWriteRefused, so this never reports an armed warden it did
    not arm."""
    unlink_state_file(root, (), _DISARM_FILENAME)


def is_disarmed(root: Path = DEFAULT_WARDEN_ROOT) -> bool:
    """True when DISARMED is a regular file this user owns (GR-R-1): the
    root and the file are opened without following a symlink, and a file
    with a second link or one that group or other can write does not count.
    A refusal reads as armed, and leaves a stderr note."""
    fd = open_state_file(Path(root), (), _DISARM_FILENAME)
    if fd is None:
        return False
    os.close(fd)
    return True


@dataclass
class WardenOutcome:
    """What the warden process should emit to the host: stdout, stderr, exit
    code — plus the decision for logging/inspection."""

    stdout: str
    stderr: str
    exit_code: int
    decision: WardenDecision


def _outcome(decision: WardenDecision, fmt: str) -> WardenOutcome:
    # ``not decision.allow`` rather than ``mode == "enforce" and would_deny``:
    # today the two are equivalent for every decision constructor (`_deny`
    # sets ``allow = (mode == "audit")``, so mode selects allow directly),
    # but an operator-allowed decision (Task 8, `_maybe_ask`) is the first
    # case where they diverge — ``would_deny`` stays True (the report must
    # still show what enforce would have denied) while ``allow`` is True.
    # ``allow`` is the one field that must drive the host contract.
    deny_now = not decision.allow
    if decision.host_ask and fmt == "claude":
        # Claude Code's PreToolUse ask: its own prompt, with the reason.
        # Any other format reads host_ask as the deny it also is.
        stdout = json.dumps(
            {
                "hookSpecificOutput": {
                    "hookEventName": "PreToolUse",
                    "permissionDecision": "ask",
                    "permissionDecisionReason": decision.reason,
                }
            }
        )
        return WardenOutcome(stdout=stdout, stderr="", exit_code=0, decision=decision)
    if fmt in EXIT_CODE_FORMATS:
        if deny_now:
            return WardenOutcome(
                stdout="",
                stderr=f"openDaisugi warden: DENIED — {decision.reason}",
                exit_code=2,
                decision=decision,
            )
        if decision.updated_input:
            if fmt == "claude":
                # The operator edited the call before allowing it. Claude
                # Code's PreToolUse contract for a modified-but-allowed call
                # is hookSpecificOutput.updatedInput, not {"continue":true}.
                stdout = json.dumps(
                    {
                        "hookSpecificOutput": {
                            "hookEventName": "PreToolUse",
                            "permissionDecision": "allow",
                            "permissionDecisionReason": decision.reason,
                            "updatedInput": decision.updated_input,
                        }
                    }
                )
                return WardenOutcome(stdout=stdout, stderr="", exit_code=0, decision=decision)
            # An exit-code-only host has no channel that carries an operator
            # edit. Deny fail-closed rather than run the original input,
            # which was already denied.
            return WardenOutcome(
                stdout="",
                stderr=(
                    f"openDaisugi warden: DENIED: {decision.reason}. The operator edit "
                    f"cannot be carried on the {fmt!r} format. It has no updatedInput "
                    "channel. Denied fail-closed rather than running the original input."
                ),
                exit_code=2,
                decision=decision,
            )
        return WardenOutcome(
            stdout=stdout_for_format(fmt, block=False),
            stderr="",
            exit_code=0,
            decision=decision,
        )
    if fmt in STDOUT_BLOCK_FORMATS:
        if decision.updated_input:
            # An operator edited the call before allowing it, but only the
            # claude contract above has a channel that carries an edit to
            # the host. A plain allow here would drop the edit and run the
            # original, denied input. Deny fail-closed instead.
            return WardenOutcome(
                stdout=stdout_for_format(
                    fmt,
                    block=True,
                    reason=f"{decision.reason}. The operator edit cannot be carried on the "
                    f"{fmt!r} format. It has no updatedInput channel. Denied fail-closed "
                    "rather than running the original input",
                ),
                stderr="",
                exit_code=0,
                decision=decision,
            )
        return WardenOutcome(
            stdout=stdout_for_format(fmt, block=deny_now, reason=decision.reason),
            stderr="",
            exit_code=0,
            decision=decision,
        )
    # fmt is in neither set. --format is an unrestricted string, so a typo or
    # a host with no wired contract reaches here. stdout_for_format's default
    # body is an allow at exit 0, which could carry a real deny. Fail closed
    # instead of guessing how an unknown host reads a body it never learned.
    return WardenOutcome(
        stdout="",
        stderr=(
            f"openDaisugi warden: DENIED: unknown host format {fmt!r}. "
            "Use --format claude, pi, opencode, hermes, or openclaw."
        ),
        exit_code=2,
        decision=decision,
    )


# The deny of an enforce-mode allow whose audit line could not be written
# (FN-R-17): an agent that can chmod the log must not turn the audit off
# with no word.
AUDIT_REFUSAL = "the warden cannot write its audit log, so it denies the call"


def _log_audit(
    root: Path,
    session_id: str | None,
    decision: WardenDecision,
    payload_session_id: str | None = None,
    *,
    join: dict[str, Any] | None = None,
) -> bool:
    """Best-effort JSONL decision log — the raw material of the audit
    report. Never raises; True when the line landed. Only the caller of an
    enforce-mode allow reads the answer (FN-R-17)."""
    try:
        d = _audit_dir(root)
        _mkdir_private(d)
        path = d / f"{_safe_session_id(session_id)}.jsonl"
        newly_created = not path.exists()
        rec = {
            "at": time.time(),
            "session_id": _safe_session_id(session_id),
            # What the payload claimed, kept even when the envelope was pinned
            # to something else — so a report can show a mismatch.
            "payload_session_id": payload_session_id,
            "tool_name": decision.tool_name,
            "step_type": decision.step_type,
            "detail": decision.detail,
            "mode": decision.mode,
            "allow": decision.allow,
            "would_deny": decision.would_deny,
            "reason": decision.reason,
            "elapsed_ms": round(decision.elapsed_ms, 3),
            "clause": decision.clause,
            "violations": decision.violations,
            "envelope_id": decision.envelope_id,
            "plan_id": decision.plan_id,
            "ask": decision.ask,
            "tier": decision.tier,
            # The policy layers this call was judged with; none when the
            # warden judged nothing (disarmed).
            "layers": list(getattr(getattr(_CALL, "policy", None), "layers", None) or []),
        }
        # Only when a word would deny, so the log of a call with no word
        # use is as before.
        if decision.word_audit:
            rec["word_audit"] = decision.word_audit
        # Only for a fenced call that made such an access (ADR-0028).
        if decision.fence_enforced:
            rec["fence_enforced"] = decision.fence_enforced
        # Only when a graft rule matched, so the log of any other call is
        # as before.
        if decision.graft is not None:
            rec["graft"] = decision.graft
        # Only when the host was told to ask, so every other line is as before.
        if decision.host_ask:
            rec["host_ask"] = True
        if decision.ask:
            # An answered ask always names who gave it. No name is local.
            key = "allowed_by" if decision.allow else "denied_by"
            rec[key] = decision.answered_by or "local"
            rec["who_from"] = decision.who_from or "none"
        rec.update(join or {})
        with path.open("a", encoding="utf-8") as f:
            f.write(json.dumps(rec) + "\n")
        if newly_created:
            try:
                os.chmod(path, 0o600)
            except OSError:
                pass
    except Exception:  # noqa: BLE001 — logging is best-effort by contract
        return False
    return True


_HARNESS_BY_FMT = {
    "claude": "claude-code",
    "codex": "codex",
    "hermes": "hermes",
    "openclaw": "openclaw",
    "pi": "pi",
}


def _log_tree(
    root: Path,
    payload: dict[str, Any] | None,
    decision: WardenDecision,
    *,
    session_id: str | None,
    fmt: str,
) -> "SessionTree | None":
    """Best-effort mirror of the call and its verdict into the session tree.

    The multi-session view reads this. Never raises; a store failure must
    not change a verdict (same contract as ``_log_audit``). Returns the
    ``SessionTree`` it opened on success, ``None`` on any failure or a
    non-dict payload — the caller (``_maybe_report_state``, via
    ``warden_and_contract``) reuses this SAME tree for the final 'working'
    state entry instead of reopening the file and rescanning it for its
    head a second time (S4, spec-01); every prior caller already ignored
    the return value, so this is additive.
    """
    if not isinstance(payload, dict):
        return None
    try:
        from opendaisugi.session_tree import SessionTree

        sid = _safe_session_id(session_id or payload.get("session_id"))
        tree = SessionTree.open_or_create(
            root.parent / "sessions",
            session_id=sid,
            harness=_HARNESS_BY_FMT.get(fmt, fmt),
            cwd=str(payload.get("cwd") or ""),
            harness_session_id=_string_harness_session_id(payload),
            transcript_path=payload.get("transcript_path"),
        )
        tool_use_id = payload.get("tool_use_id")
        call = tree.append(
            "tool_call",
            {
                "toolUseId": tool_use_id,
                "name": decision.tool_name or payload.get("tool_name"),
                "stepType": decision.step_type,
                "detail": decision.detail,
                "agentId": payload.get("agent_id"),
                "agentType": payload.get("agent_type"),
            },
        )
        tree.append(
            "verdict",
            {
                "toolUseId": tool_use_id,
                "decision": decision.verdict,
                "wouldDeny": decision.would_deny,
                "mode": decision.mode,
                "reason": decision.reason,
                "clause": decision.clause,
                "counterexample": decision.counterexample,
                "envelopeId": decision.envelope_id,
                "planId": decision.plan_id,
                "latencyMs": round(decision.elapsed_ms, 3),
                "answeredBy": "operator" if decision.ask else None,
                "tier": decision.tier,
                **({"fenceEnforced": decision.fence_enforced} if decision.fence_enforced else {}),
            },
            parent_id=call.id,
        )
        return tree
    except Exception:  # noqa: BLE001 — logging is best-effort by contract
        return None


_SKIPPED_INLINE_BYTE_BUDGET = 1500  # keeps the WHOLE checkpoint line comfortably under PIPE_BUF


def _cap_skipped_for_line(
    skipped: list[str], *, budget: int = _SKIPPED_INLINE_BYTE_BUDGET
) -> list[str]:
    """Keep the leading paths whose JSON-encoded size stays under ``budget`` bytes.

    A raw COUNT cap (e.g. "first 20") is not enough: skipped path length
    varies with how deep the workspace nests (a node_modules tree routinely
    puts single paths past 200 chars), so 20 such names alone can still push
    the whole checkpoint line past ``PIPE_BUF`` (4096) — reintroducing
    exactly the unbounded-line problem ``coversCount`` exists to avoid for
    ``covers``. Budgeting bytes instead keeps the guarantee regardless of
    how long any individual skipped path happens to be.
    """
    out: list[str] = []
    used = 0
    for name in skipped:
        cost = len(json.dumps(name)) + 1  # +1 for the list's separating comma
        if used + cost > budget:
            break
        out.append(name)
        used += cost
    return out


def _maybe_checkpoint(root: Path, payload: dict[str, Any], *, session_id: str | None) -> None:
    """Snapshot the workspace once per new prompt. Best-effort; never touches the verdict.

    Stores ``coversCount`` and the ref, not every covered path: a session
    with thousands of files would write a multi-KB JSONL line, which
    exceeds ``PIPE_BUF`` and breaks the single-line ``O_APPEND`` atomicity
    that concurrent writers on a shared session id rely on. The full path
    list is still recoverable later via ``git ls-tree <ref>``. ``skipped``
    stays inline (it names what could NOT be captured, which is exactly what
    an operator needs without another git call) but is capped by
    :func:`_cap_skipped_for_line` — a byte budget, not a count — for the
    same reason; ``skippedCount`` carries the true total.
    """
    try:
        from opendaisugi.checkpoints import is_repo, snapshot
        from opendaisugi.claude_transcript import last_prompt_uuid, parse_turns, read_turns
        from opendaisugi.session_tree import SessionTree

        cwd = payload.get("cwd")
        tpath = payload.get("transcript_path")
        if not cwd or not tpath:
            return
        # A resident call snapshots the workspace its fence run bound, never
        # a tree git finds from the cwd, and reads only a transcript under
        # ~/.claude/projects (FN-R-27, FN-R-29). resident_refusal already
        # denied a cwd outside it and a git dir that leads out.
        workspace: str | None = None
        if getattr(_resident, "on", False):
            from opendaisugi.fence_runs import resident_transcript

            workspace = (getattr(_resident, "caller", None) or {}).get("workspace")
            text = resident_transcript(tpath) if workspace else None
            if text is None:
                return
            turns = parse_turns(text)
        else:
            if not is_repo(Path(cwd)):
                return
            turns = read_turns(Path(tpath))
        prompt = last_prompt_uuid(turns)
        if not prompt:
            return
        sid = _safe_session_id(session_id or payload.get("session_id"))
        text = read_state_text(root, ("checkpoint-state",), f"{sid}.json")
        last = json.loads(text).get("prompt") if text is not None else None
        if last == prompt:
            return
        tree = SessionTree.open(root.parent / "sessions", sid)
        entry_id = tree.head() or "root"
        cp = snapshot(Path(cwd), session_id=sid, entry_id=entry_id, workspace=workspace)
        tree.append(
            "checkpoint",
            {
                "ref": cp.ref,
                "commit": cp.commit,
                "coversCount": len(cp.covers),
                "skipped": _cap_skipped_for_line(cp.skipped),
                "skippedCount": len(cp.skipped),
                "promptUuid": prompt,
            },
        )
        # A link planted at the state file is replaced, never written through.
        write_state_file(
            root,
            ("checkpoint-state",),
            f"{sid}.json",
            json.dumps({"prompt": prompt}),
            replace_link=True,
        )
    except Exception:  # noqa: BLE001 — best-effort by contract, same as _log_tree
        pass


def _resident_refusal(payload: Any, pin_session: str | None, checkpoints: bool) -> str | None:
    """Why a resident call is denied before it is checked (FN-R-21), or None
    for a call this process makes for itself."""
    if not getattr(_resident, "on", False):
        return None
    from opendaisugi.fence_runs import resident_refusal

    caller = getattr(_resident, "caller", None) or {}
    body = payload if isinstance(payload, dict) else {}
    return resident_refusal(body, pin_session, checkpoints, caller.get("workspace"))


def warden_and_contract(
    raw: bytes,
    *,
    root: Path = DEFAULT_WARDEN_ROOT,
    fmt: str = "claude",
    mode: str = "audit",
    verify_timeout_s: float = _DEFAULT_VERIFY_TIMEOUT_S,
    captures_root: Path | None = None,
    pin_session: str | None = None,
    ask: bool = False,
    ask_timeout_s: float = 90.0,
    checkpoints: bool = False,
    claude_ask: bool = False,
    narrow: Path | None = None,
) -> WardenOutcome:
    """Full warden entry: raw hook stdin → decision → host contract.

    Failure policy is mode-selected (ADR-0007): enforce fails CLOSED (any
    error here denies with exit 2), audit fails OPEN (observation must
    never break the host). Every decision is appended to the audit log,
    in both modes — enforce sessions produce the same report material.

    With ``captures_root``, calls the warden *allows* are also mirrored into
    passive-capture format (best-effort), classified under the host's own
    ``fmt``, so a checked session feeds the same
    captures → to-trace → journal pipeline distillation already reads.
    Denied calls are never mirrored — they didn't happen.

    ``pin_session`` fixes which registered envelope is used: that session's
    own, never ``default``, so a pin with no envelope denies. Unpinned, every
    call is checked against ``default``. The session id in the payload never
    selects an envelope. Authorization must not key on input the caller can
    influence: the agent can start a harness with any session id, and in a
    shared warden root that harness's calls reach this warden. The hook command
    supplies the pin from outside anything the agent can rewrite — the same
    principle as the sub-agent warden root living outside its workspace.

    ``checkpoints`` (off by default) snapshots the workspace into a private
    git ref at most once per new prompt boundary — best-effort, AFTER the
    verdict is already final and fully wrapped (:func:`_maybe_checkpoint`),
    so a checkpoint failure can never change what the host is told.

    ``ask`` (enforce mode only; off by default) hands a would-deny to a
    present operator for at most ``ask_timeout_s`` before letting the deny
    stand (:func:`_maybe_ask`). No ``--ask`` flag, no operator present, an
    operator deny, a rejected/late answer, or a timeout all fall through to
    the same deny this function already produces without ``ask`` — the flag
    only ever *narrows* what gets denied, never widens it beyond what an
    operator explicitly allowed in time.

    ``claude_ask`` (--claude-ask, off by default) turns an unknown call (a
    line the warden cannot read, a call the envelope does not cover) into
    Claude Code's own prompt instead of a deny (:func:`host_can_ask`). The
    standing rules stay hard denies.

    ``narrow`` (--narrow) names a second envelope file, a persona's
    warden-envelope.json. A call the first decision lets through is checked
    against it too, and stands only if it allows as well: the two envelopes
    intersect, so a persona can narrow a run and never widen it
    (:func:`_narrowed`). The flag can only add denies.
    """
    t0 = time.monotonic()
    _CALL.policy = None
    from opendaisugi.warden_state_rule import NARROW_DIR

    token = NARROW_DIR.set(
        None if narrow is None else os.path.normpath(os.path.expanduser(str(narrow.parent)))
    )
    try:
        return _warden_and_contract(
            raw,
            mode=mode,
            verify_timeout_s=verify_timeout_s,
            root=root,
            fmt=fmt,
            captures_root=captures_root,
            pin_session=pin_session,
            ask=ask,
            ask_timeout_s=ask_timeout_s,
            checkpoints=checkpoints,
            claude_ask=claude_ask,
            narrow=narrow,
            t0=t0,
        )
    finally:
        _CALL.policy = None
        NARROW_DIR.reset(token)


NARROW_PREFIX = "persona envelope: "
_NARROW_MAX_BYTES = 1 << 20


def load_narrow(path: Path) -> tuple[Envelope | None, str | None]:
    """A --narrow envelope: (envelope, None), or (None, why it is refused). A
    file that is missing, not a regular file, too big, not JSON or not an
    envelope is refused, and a refused narrow file denies every call. The
    reasons are fixed words, the same in every twin."""
    import stat

    try:
        st = path.lstat()
    except OSError:
        return None, f"cannot read {path}"
    if not stat.S_ISREG(st.st_mode):
        return None, f"{path} is not a regular file"
    if st.st_size > _NARROW_MAX_BYTES:
        return None, f"{path} is larger than {_NARROW_MAX_BYTES} bytes"
    try:
        raw = path.read_bytes()
    except OSError:
        return None, f"cannot read {path}"
    try:
        return Envelope.model_validate_json(raw), None
    except Exception:  # noqa: BLE001 — any parse failure refuses the file
        return None, f"{path} is not an envelope"


def _narrowed(
    payload: Any,
    decision: WardenDecision,
    narrow: Path,
    *,
    mode: str,
    verify_timeout_s: float,
    fmt: str,
    root: Path,
    t0: float,
) -> WardenDecision:
    """The decision once the --narrow envelope has had its say. It runs only on
    a call the first decision let through; a deny of its own replaces that
    decision, named as the persona's. An operator's edit is what is checked.

    A persona deny is hard in every mode, as a standing rule is: audit mode
    records what the run's own envelope would deny, but a persona that only
    logged would narrow nothing, and its SOUL.md promise would be false. The
    decision keeps the warden's mode, so the logs say which mode ran."""
    from dataclasses import replace

    env, refusal = load_narrow(narrow)
    if env is None:
        return replace(_deny(mode, f"{NARROW_PREFIX}{refusal}", t0=t0), allow=False)
    if not isinstance(payload, dict):
        return replace(
            _deny(mode, f"{NARROW_PREFIX}hook payload is not a JSON object", t0=t0), allow=False
        )
    checked = payload
    if decision.updated_input is not None:
        checked = {**payload, "tool_input": decision.updated_input}
    second = evaluate_call(
        checked, env, mode=mode, verify_timeout_s=verify_timeout_s, fmt=fmt, root=root
    )
    if not second.would_deny:
        return decision
    return replace(second, allow=False, reason=f"{NARROW_PREFIX}{second.reason}")


def _warden_and_contract(
    raw: bytes,
    *,
    mode: str,
    verify_timeout_s: float,
    root: Path,
    fmt: str,
    captures_root: Path | None,
    pin_session: str | None,
    ask: bool,
    ask_timeout_s: float,
    checkpoints: bool,
    claude_ask: bool,
    t0: float,
    narrow: Path | None = None,
) -> WardenOutcome:
    try:
        if is_disarmed(root):
            decision = WardenDecision(
                allow=True,
                would_deny=False,
                reason="warden disarmed by operator (marker file present)",
                mode=mode,
                elapsed_ms=(time.monotonic() - t0) * 1000,
            )
            _log_audit(root, None, decision)
            return _outcome(decision, fmt)
        too_big = len(raw) > MAX_PAYLOAD_BYTES
        try:
            text = "" if too_big else raw.decode("utf-8", "replace")
            payload = json.loads(text) if text.strip() else None
        except Exception:  # noqa: BLE001 — malformed stdin is a deny, not a crash
            payload = None
        payload_session = payload.get("session_id") if isinstance(payload, dict) else None
        # The policy layers in force for this call: read once, used by every
        # record of it, and named on its audit line.
        _CALL.policy = _read_policy(payload, root)
        # The payload's claim is recorded but never selects an envelope: the
        # checked agent can start a harness with any session id it likes.
        # Pinned, the call gets the pin's own envelope or none; unpinned, it
        # gets the default.
        session_id = pin_session or payload_session
        can_ask = host_can_ask(fmt, claude_ask, payload)
        why = _resident_refusal(payload, pin_session, checkpoints)
        envelope, refusal = (
            (None, None) if why else load_envelope_checked(pin_session or None, root=root)
        )
        if why:
            # Denied in every mode: the server makes the writes, so it must
            # not make them where the caller points (FN-R-21).
            decision = WardenDecision(
                allow=False,
                would_deny=True,
                reason=why,
                mode=mode,
                elapsed_ms=(time.monotonic() - t0) * 1000,
            )
        elif envelope is None and refusal is not None:
            # A refusal is not an absence: say which file, and the fix (GR-R-8).
            decision = _deny(mode, f"the warden refused its envelope state: {refusal}", t0=t0)
        elif envelope is None:
            decision = _deny(
                mode,
                "no envelope registered for this session — run "
                "`daisugi warden register <envelope.json>` to authorize it, or "
                "`daisugi warden disarm` to switch the warden off",
                t0=t0,
            )
            # Security O36: the standing rules deny in every
            # mode, with or without an envelope. Judge the call against an
            # envelope that permits nothing, and keep only a standing-rule
            # refusal; any other call keeps the no-envelope answer above.
            if not too_big and isinstance(payload, dict):
                none = _no_envelope()
                if none is not None:
                    standing = evaluate_call(
                        payload,
                        none,
                        mode=mode,
                        verify_timeout_s=verify_timeout_s,
                        fmt=fmt,
                        root=root,
                    )
                    if _asks(standing, can_ask):
                        decision = _host_ask(standing)
                    elif standing.pane_rule and standing.would_deny:
                        decision = _standing_once(
                            root,
                            payload,
                            standing,
                            none,
                            mode=mode,
                            verify_timeout_s=verify_timeout_s,
                            fmt=fmt,
                        )
        elif too_big:
            decision = _deny(
                mode,
                f"hook payload is larger than {MAX_PAYLOAD_BYTES} bytes; the warden does not read it",
                t0=t0,
            )
        elif payload is None:
            decision = _deny(mode, "hook payload was not parseable JSON", t0=t0)
        else:
            decision = evaluate_call(
                payload,
                envelope,
                mode=mode,
                verify_timeout_s=verify_timeout_s,
                fmt=fmt,
                root=root,
            )
            if _asks(decision, can_ask):
                decision = _host_ask(decision)
            elif decision.pane_rule and decision.would_deny and isinstance(payload, dict):
                decision = _standing_once(
                    root,
                    payload,
                    decision,
                    envelope,
                    mode=mode,
                    verify_timeout_s=verify_timeout_s,
                    fmt=fmt,
                )
            if (
                ask
                and mode == "enforce"
                and decision.would_deny
                and not decision.pane_rule
                and not decision.host_ask
                and isinstance(payload, dict)
            ):
                decision = _maybe_ask(
                    root, payload, decision, timeout_s=ask_timeout_s, session_id=session_id, fmt=fmt
                )
                if decision.allow and decision.updated_input is not None:
                    decision = _recheck_edit(
                        payload,
                        decision,
                        envelope,
                        mode=mode,
                        verify_timeout_s=verify_timeout_s,
                        fmt=fmt,
                        root=root,
                    )
            if isinstance(payload, dict) and not decision.ask:
                decision = _maybe_graft(
                    root,
                    payload,
                    decision,
                    envelope,
                    fmt,
                    verify_timeout_s=verify_timeout_s,
                    session_id=session_id,
                )
        if narrow is not None and not decision.would_deny:
            decision = _narrowed(
                payload,
                decision,
                narrow,
                mode=mode,
                verify_timeout_s=verify_timeout_s,
                fmt=fmt,
                root=root,
                t0=t0,
            )
        join = join_keys(payload) if isinstance(payload, dict) else {}
        logged = _log_audit(
            root, session_id, decision, payload_session_id=payload_session, join=join
        )
        tree = _log_tree(root, payload, decision, session_id=session_id, fmt=fmt)
        if checkpoints and decision.allow and isinstance(payload, dict):
            _maybe_checkpoint(root, payload, session_id=session_id)
        if captures_root is not None and decision.allow and isinstance(payload, dict):
            try:
                from opendaisugi.hook import record_call

                # The nightly timer tends; the warden starts no process.
                record_call(payload, root=captures_root, fmt=fmt, origin=_fenced_origin())
            except Exception:  # noqa: BLE001 — mirroring is best-effort
                pass
        try:
            _maybe_report_state(root, payload, decision, session_id=session_id, fmt=fmt, tree=tree)
        except Exception:  # noqa: BLE001 — reporting is best-effort by contract (B4, spec-01)
            pass
        if not logged and mode == "enforce" and decision.allow:
            return _outcome(_deny(mode, AUDIT_REFUSAL, t0=t0), fmt)
        return _outcome(decision, fmt)
    except Exception as exc:  # noqa: BLE001 — mode-selected failure policy
        decision = _deny(mode, f"warden I/O error (denied fail-closed): {exc}", t0=t0)
        if mode != "enforce":
            decision = WardenDecision(
                allow=True,
                would_deny=True,
                reason=f"warden I/O error (audit mode allows): {exc}",
                mode=mode,
                elapsed_ms=(time.monotonic() - t0) * 1000,
            )
        return _outcome(decision, fmt)


# ---------------------------------------------------------------------------
# Audit report + capture replay
# ---------------------------------------------------------------------------


def _is_false_positive_candidate(reason: str) -> bool:
    """Classify a would-deny as a likely false positive worth operator review.

    Two known classes (the product's false-positive economics, per the
    roadmap): compound-command metachar denials (the command may be benign;
    the warden can't prove it and offers a decomposition instead) and host
    tools the classification map doesn't know (TodoWrite, Task, …) which
    deny-by-default sweeps up wholesale.
    """
    return "metacharacters" in reason or reason.startswith("unrecognized tool")


def _word_lines(record: dict[str, Any]) -> list[Any]:
    """A log record's dialect audit lines: its word_audit list, else none."""
    lines = record.get("word_audit")
    return lines if isinstance(lines, list) else []


def _build_report(records: list[dict[str, Any]]) -> dict[str, Any]:
    denied = [r for r in records if r.get("would_deny")]
    reasons: dict[str, int] = {}
    for r in denied:
        key = (r.get("reason") or "")[:120]
        reasons[key] = reasons.get(key, 0) + 1
    return {
        "calls": len(records),
        "allowed": sum(1 for r in records if not r.get("would_deny")),
        "would_deny": len(denied),
        "word_would_deny": sum(1 for r in records if _word_lines(r)),
        "word_denied": [r for r in records if _word_lines(r)],
        "reasons": reasons,
        "denied": denied,
        "false_positive_candidates": [
            r for r in denied if _is_false_positive_candidate(r.get("reason") or "")
        ],
    }


def audit_report(
    *, root: Path = DEFAULT_WARDEN_ROOT, session_id: str | None = None
) -> dict[str, Any]:
    """Summarize the audit log: what an enforcing warden would have denied.

    The log from before audit mode was renamed, ``<root>/shadow``, is read
    first, then ``<root>/audit``.

    Denied records are included verbatim so the operator can adjudicate each
    one; the ``false_positive_candidates`` subset flags the two known
    over-denial classes (compound-command metachars, unrecognized host
    tools). One session, or all sessions when ``session_id`` is None.
    """
    files: list[Path] = []
    for d in (_legacy_audit_dir(root), _audit_dir(root)):
        if session_id:
            files.append(d / f"{_safe_session_id(session_id)}.jsonl")
        elif d.exists():
            files.extend(sorted(d.glob("*.jsonl")))
    records: list[dict[str, Any]] = []
    for f in files:
        if not f.exists():
            continue
        for line in f.read_text(encoding="utf-8").splitlines():
            if not line.strip():
                continue
            try:
                rec = json.loads(line)
            except json.JSONDecodeError:
                continue
            if isinstance(rec, dict):  # a line that is JSON but not a record is skipped too
                records.append(rec)
    return _build_report(records)


def word_would_deny(*, root: Path = DEFAULT_WARDEN_ROOT) -> int:
    """The calls in the audit log that a word of the system dialect would
    deny: records with a non-empty ``word_audit`` list.

    It reads what :func:`audit_report` reads, but never raises: a file it
    cannot read, or that is not UTF-8, is skipped, and so is a line that is
    not a JSON object. ``warden status`` shows the count.
    """
    count = 0
    for d in (_legacy_audit_dir(root), _audit_dir(root)):
        if not d.is_dir():
            continue
        for f in sorted(d.glob("*.jsonl")):
            try:
                text = f.read_text(encoding="utf-8")
            except (OSError, UnicodeDecodeError):
                continue
            for line in text.splitlines():
                if not line.strip():
                    continue
                try:
                    rec = json.loads(line)
                except (ValueError, RecursionError):
                    continue
                if isinstance(rec, dict) and _word_lines(rec):
                    count += 1
    return count


def replay_captures(
    captures_jsonl: Path,
    envelope: Envelope,
    *,
    verify_timeout_s: float = _DEFAULT_VERIFY_TIMEOUT_S,
    root: Path | None = None,
) -> dict[str, Any]:
    """Run a passively captured session back through the warden, offline.

    This is how an operator tunes an envelope against a real session before
    trusting enforce mode: every captured call is decided in audit terms
    against ``envelope`` and summarized like :func:`audit_report` — false
    positive candidates included. Nothing is executed and nothing is denied;
    the captures are historical.
    """
    records: list[dict[str, Any]] = []
    for line in captures_jsonl.read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        try:
            cap = json.loads(line)
        except json.JSONDecodeError:
            continue
        decision = evaluate_record(
            cap,
            envelope,
            mode="audit",
            verify_timeout_s=verify_timeout_s,
            root=root,
        )
        rec = {
            "at": cap.get("captured_at"),
            "session_id": cap.get("session_id"),
            "tool_name": decision.tool_name,
            "step_type": decision.step_type,
            "detail": decision.detail,
            "mode": "audit",
            "allow": decision.allow,
            "would_deny": decision.would_deny,
            "reason": decision.reason,
            "elapsed_ms": round(decision.elapsed_ms, 3),
        }
        if decision.word_audit:
            rec["word_audit"] = decision.word_audit
        # Only for a fenced call that made such an access (ADR-0028).
        if decision.fence_enforced:
            rec["fence_enforced"] = decision.fence_enforced
        # Only when a graft rule matched, so the log of any other call is
        # as before.
        if decision.graft is not None:
            rec["graft"] = decision.graft
        records.append(rec)
    return _build_report(records)


# ---------------------------------------------------------------------------
# Host wiring: settings emitter + lean hook entry
# ---------------------------------------------------------------------------


def warden_settings_json(
    *,
    mode: str = "audit",
    root: Path = DEFAULT_WARDEN_ROOT,
    fmt: str = "claude",
    hook_timeout_s: int = 30,
    python: str | None = None,
    verify_timeout_s: float = _DEFAULT_VERIFY_TIMEOUT_S,
    captures_root: Path | None = None,
    session: str | None = None,
    ask: bool = False,
    ask_timeout_s: float = 90.0,
    claude_ask: bool = False,
) -> str:
    """Return the Claude Code hooks-settings JSON that wires in the warden.

    Usable inline (``claude --settings "$(daisugi warden settings ...)"``) or
    merged into a settings file. The matcher is ``*`` — total by design;
    tool classification happens *inside* the warden so an unmatched tool can
    never be silently allowed. The command uses ``python -m opendaisugi.warden_client``
    (stdlib only, no typer import) — it asks the resident warden server first
    (``daisugi warden serve``, milliseconds) and falls back to the in-process
    ``opendaisugi.warden`` (argparse only, ADR-0007's latency-critical path,
    ~0.7 s) when no server is running or its reply can't be trusted. The
    one-flag flip to protection is ``mode="enforce"``.

    The host-side ``timeout`` is a backstop only: on every known host an
    outer hook timeout fails OPEN, which is why the warden owns an inner
    ``verify_timeout_s`` that denies first.

    ``ask=True`` bakes ``--ask --ask-timeout {ask_timeout_s}`` into the
    command (off by default — Task 8) and widens the host-side ``timeout``
    to ``max(hook_timeout_s, ask_timeout_s + verify_timeout_s + 5)`` so the
    host's own outer timeout — which fails OPEN — can never fire while the
    warden is legitimately waiting on a present operator. This budgets exactly
    one pass through the warden; the resident-server client's own round-trip
    timeout is a separate, narrower window (``warden_client.py``) and is not
    widened here.

    ``claude_ask=True`` bakes ``--claude-ask`` into a claude-format command:
    an unknown call becomes Claude Code's own prompt. Any other format never
    gets it.
    """
    import shlex
    import sys as _sys

    # -I (isolated): the host runs the hook in the agent's working
    # directory with the agent's environment. `python -m` would put that
    # directory first on sys.path, and so would an empty or relative
    # PYTHONPATH entry, so an agent that may write there could plant its own
    # opendaisugi.warden_client or sitecustomize. -I drops the cwd, every
    # PYTHON* variable and the user site, and keeps the interpreter's own
    # site-packages, where the installed package lives.
    py = python or _sys.executable
    inner = min(verify_timeout_s, max(1.0, hook_timeout_s - 5.0))
    command = (
        f"{shlex.quote(py)} -I -m opendaisugi.warden_client"
        f" --mode {shlex.quote(mode)}"
        f" --root {shlex.quote(str(root))}"
        f" --format {shlex.quote(fmt)}"
        f" --verify-timeout {inner}"
    )
    if captures_root is not None:
        command += f" --captures-root {shlex.quote(str(captures_root))}"
    # Pin the envelope from OUTSIDE the agent: with --session set, a payload
    # claiming another session's id cannot select that session's (possibly
    # more permissive) envelope. The agent cannot rewrite this command.
    if session is not None:
        command += f" --session {shlex.quote(session)}"
    effective_hook_timeout_s = hook_timeout_s
    if ask:
        command += f" --ask --ask-timeout {int(ask_timeout_s)}"
        effective_hook_timeout_s = max(hook_timeout_s, int(ask_timeout_s + verify_timeout_s + 5))
    if claude_ask and fmt == "claude":
        command += " --claude-ask"
    # Default-deny at the PROCESS boundary. The host runs `command` through a
    # shell (verified live), and on Claude Code any hook exit that is not 2 is
    # non-blocking — so a crashed warden (exit 1), or a package that fails to
    # import (where main() never runs to trap anything), would silently ALLOW.
    # `... || exit 2` maps every nonzero exit — including import failure, since
    # the whole invocation is the left operand — to a deny, while leaving exit 0
    # an allow and exit 2 a deny. `python -m …` is an external command, so its
    # nonzero exit triggers `||` (unlike a shell `exit` builtin). Live-verified:
    # without this, an exit-1 hook lets the read through; with it, it blocks.
    # ENFORCE only, and only for the claude contract (exit-code deny). In
    # AUDIT mode a crash must stay non-blocking — audit never breaks the
    # host, so mapping a warden error to exit 2 (deny) would be the exact
    # regression audit exists to avoid. hermes/openclaw deny via stdout JSON,
    # where this idiom is meaningless anyway (their crash behavior is part of
    # the documented 'unverified' enforcement class).
    if fmt == "claude" and mode == "enforce":
        command = f"{command} || exit 2"
    return json.dumps(
        {
            "hooks": {
                "PreToolUse": [
                    {
                        "matcher": "*",
                        "hooks": [
                            {
                                "type": "command",
                                "command": command,
                                "timeout": effective_hook_timeout_s,
                            }
                        ],
                    }
                ],
            },
        }
    )


def _mode_arg(value: str) -> str:
    """``--mode``'s type. The old name of audit mode gets one line that
    names the new one; the choices check then refuses anything else."""
    if value == "shadow":
        import argparse

        raise argparse.ArgumentTypeError("'shadow' is now 'audit': use --mode audit")
    return value


def _build_parser() -> "argparse.ArgumentParser":
    import argparse

    parser = argparse.ArgumentParser(prog="opendaisugi.warden", add_help=True)
    # default=None so we can tell "flag omitted" from an explicit choice, and
    # fall back to config.warden_mode only in the omitted case (resolve_warden_mode).
    parser.add_argument("--mode", type=_mode_arg, choices=("audit", "enforce"), default=None)
    parser.add_argument("--root", type=Path, default=DEFAULT_WARDEN_ROOT)
    parser.add_argument("--format", dest="fmt", default="claude")
    parser.add_argument("--verify-timeout", type=float, default=_DEFAULT_VERIFY_TIMEOUT_S)
    parser.add_argument("--captures-root", type=Path, default=None)
    parser.add_argument(
        "--session",
        default=None,
        help="Pin the envelope to this registered session, ignoring the "
        "session id in the payload (authorization must not key on "
        "caller-influenceable input).",
    )
    parser.add_argument(
        "--narrow",
        type=Path,
        default=None,
        help="A second envelope file, such as a persona's warden-envelope.json. "
        "A call must be allowed by both envelopes: it can only add denies.",
    )
    parser.add_argument(
        "--ask",
        action="store_true",
        help="Enforce mode only: hand a would-deny to a present operator for "
        "up to --ask-timeout seconds before letting the deny stand. Off by "
        "default.",
    )
    parser.add_argument("--ask-timeout", type=float, default=90.0, dest="ask_timeout")
    parser.add_argument(
        "--claude-ask",
        action="store_true",
        dest="claude_ask",
        help="The claude format only: answer Claude Code's ask, so it shows its own "
        "prompt, for a line the warden cannot read or a call the envelope does not "
        "cover. Never set it on a Codex hook: Codex reads ask as allow.",
    )
    parser.add_argument(
        "--checkpoints",
        action="store_true",
        help="Snapshot the workspace into a private git ref at most once per "
        "new prompt boundary. Off by default; best-effort and never affects "
        "the verdict.",
    )
    return parser


def _fmt_from_argv(argv: list[str]) -> str:
    """Best-effort --format recovery for the escape path.

    Full argparse parsing has already failed by the time this runs, so
    ``args.fmt`` was never bound. Defaults to "claude" when the flag is
    absent or unreadable.
    """
    for i, a in enumerate(argv):
        if a == "--format" and i + 1 < len(argv):
            return argv[i + 1]
        if a.startswith("--format="):
            return a.split("=", 1)[1]
    return "claude"


# One call's progress, per thread (the resident server checks calls on
# threads): whether its hard rules have passed. run_argv starts each call
# with False.
_CALL = threading.local()


def _hard_rules_passed() -> bool:
    return bool(getattr(_CALL, "hard_rules_passed", False))


def _escape_outcome(
    mode: str, exc: BaseException, fmt: str = "claude", hard_rules_passed: bool | None = None
) -> "WardenOutcome":
    """Build the fail-closed WardenOutcome for an escape from run_argv's try.

    enforce denies; audit has nothing to protect, so it allows, the same
    posture main()'s own try/except already used.

    ``fmt`` shapes the audit-mode stdout body, and now the enforce-mode
    body too, for a host whose deny contract is JSON on stdout rather than
    the exit code (:data:`STDOUT_BLOCK_FORMATS`: hermes, openclaw). Before
    this, enforce's body was always empty at exit 2 regardless of ``fmt``.
    Exit 2 carries no signal to those hosts, which read an empty stdout as
    allow: the exact fail-open an argv error (an unrecognized flag, say)
    must not cause. claude/pi/opencode (they read the exit code, never
    stdout) and any format this warden does not know keep the plain exit-2
    deny, empty stdout, unchanged.
    """
    t0 = time.monotonic()
    text = str(exc) or (
        "interrupted by a signal" if isinstance(exc, KeyboardInterrupt) else type(exc).__name__
    )
    reason = f"warden escape: {text}"
    if hard_rules_passed is None:
        hard_rules_passed = _hard_rules_passed()
    # In audit mode an escape allows only once the call's hard rules have
    # passed. Before that it denies as enforce does: a signal any process of
    # the user can send, or a line slow enough to time out, must not get past
    # a hard rule (O30, GT-15).
    if mode == "enforce" or not hard_rules_passed:
        decision = _deny("enforce", reason, t0=t0)
        if fmt in STDOUT_BLOCK_FORMATS:
            return _outcome(decision, fmt)
        return WardenOutcome(
            stdout="",
            stderr=f"openDaisugi warden: DENIED (fail-closed on error): {text}",
            exit_code=2,
            decision=decision,
        )
    return WardenOutcome(
        stdout=stdout_for_format(fmt, block=False),
        stderr="",
        exit_code=0,
        decision=_deny("audit", reason, t0=t0),
    )


def run_argv(argv: list[str], raw: bytes) -> WardenOutcome:
    """The whole warden for one call, as an outcome: argv + stdin bytes in, verdict out.

    Fail-closed wrapper: ANY escape (a BaseException out of the verify thread,
    a bad argv) denies in enforce mode. Shared by the process entry (main),
    the resident server, and the client's fallback so the three cannot drift.

    ``argparse`` raises ``SystemExit`` both for ``--help`` (code 0 — a normal,
    intentional exit that must propagate untouched) and for a malformed argv
    (code 2 — an escape, since the mode couldn't even be resolved; that case
    denies in the fail-closed default posture below).

    Parsing is its own ``try``, separate from everything after it. Once
    ``parse_args`` returns, ``args.fmt`` is a real, fully-parsed value (the
    flag always has a default), strictly more precise than
    :func:`_fmt_from_argv`'s raw-text guess. So an escape AFTER a
    successful parse (anything ``warden_and_contract`` itself raises) is
    denied in the format the caller actually asked for, while an escape
    from parsing itself falls back to the guess, same as before.
    """
    mode = "enforce"  # until argv proves otherwise, an escape must deny
    _CALL.hard_rules_passed = False
    _CALL.one_record = False
    try:
        args = _build_parser().parse_args(argv)
    except SystemExit as exc:
        if exc.code == 0:  # --help, --version, etc.: a real, intentional exit
            raise
        return _escape_outcome(mode, exc, fmt=_fmt_from_argv(argv))
    try:
        mode = effective_warden_mode(resolve_warden_mode(args.mode, root=args.root), args.root)
        return warden_and_contract(
            raw,
            root=args.root,
            fmt=args.fmt,
            mode=mode,
            verify_timeout_s=args.verify_timeout,
            captures_root=args.captures_root,
            pin_session=args.session,
            ask=args.ask,
            ask_timeout_s=args.ask_timeout,
            checkpoints=args.checkpoints,
            claude_ask=args.claude_ask,
            narrow=args.narrow,
        )
    except SystemExit as exc:
        if exc.code == 0:  # --help, --version, etc.: a real, intentional exit
            raise
        return _escape_outcome(mode, exc, fmt=args.fmt)
    except BaseException as exc:  # noqa: BLE001 — deny-by-default on any escape
        return _escape_outcome(mode, exc, fmt=args.fmt)


def _resolved_mode(argv: list[str], fallback: str) -> str:
    """The mode the check will run in, worked out with the functions the check
    uses. ``fallback`` (the ``--mode`` text of argv, else enforce) stands when
    argv or the config cannot be read: the check itself then denies."""
    import io

    if "-h" in argv or "--help" in argv:
        return fallback
    try:
        with contextlib.redirect_stderr(io.StringIO()), contextlib.redirect_stdout(io.StringIO()):
            args = _build_parser().parse_args(argv)
        return effective_warden_mode(resolve_warden_mode(args.mode, root=args.root), args.root)
    except (SystemExit, Exception):  # noqa: BLE001
        return fallback


def main(argv: list[str] | None = None) -> int:
    """Lean hook entry: ``python -m opendaisugi.warden`` (no typer import).

    Reads one hook payload from stdin, emits the host contract, and returns
    the process exit code (2 = deny on the Claude Code path). Kept argparse-
    only because hook round-trip latency is import-dominated; the full
    ``daisugi warden check`` command delegates here. The verdict itself comes
    from :func:`run_argv`, shared with the resident server and its client.
    """
    import sys as _sys

    from opendaisugi.warden_client import mode_from_argv, terminate_as_interrupt

    args_in = list(_sys.argv[1:] if argv is None else argv)
    mode = mode_from_argv(args_in)
    try:
        with terminate_as_interrupt():
            try:
                try:
                    raw = _sys.stdin.buffer.read()
                except Exception:  # noqa: BLE001 — a broken stdin still gets a verdict
                    raw = b""
                mode = _resolved_mode(args_in, mode)
                out = run_argv(args_in, raw)
            except SystemExit as exc:
                if exc.code == 0:
                    raise
                out = _escape_outcome(mode, exc, fmt=_fmt_from_argv(args_in))
            except BaseException as exc:  # noqa: BLE001 — a signal before the verdict
                out = _escape_outcome(mode, exc, fmt=_fmt_from_argv(args_in))
    except KeyboardInterrupt as exc:  # a signal as the handler is put back
        out = _escape_outcome(mode, exc, fmt=_fmt_from_argv(args_in))
    try:
        if out.stdout:
            print(out.stdout)
        if out.stderr:
            print(out.stderr, file=_sys.stderr)
    except Exception:  # noqa: BLE001 — a broken stdout must not un-deny
        pass
    return out.exit_code


_NO_ENVELOPE_TEXT = (
    '{"id": "no-envelope", "generated_by": "warden", "task": "no envelope registered", '
    '"permissions": {}}'
)


def _no_envelope() -> Envelope | None:
    """An envelope that permits nothing: what a session with no envelope is
    judged against for the standing rules."""
    try:
        return Envelope.model_validate_json(_NO_ENVELOPE_TEXT)
    except Exception:  # noqa: BLE001 - no standing check is better than a crash
        return None


if __name__ == "__main__":  # pragma: no cover — exercised via main() tests
    raise SystemExit(main())
