"""Lightweight Python reference implementation of the Coppice pane-state contract.

Implements master spec section 3.1 with full parity to Go's
``harness/coppice/internal/state/state.go`` and
``harness/coppice/internal/proto/state_event.go``:

- Provenance law: a pane with no observed source or an unparseable/out-of-enum
  event never defaults to ``idle``; it resolves to ``unknown``.
- Strict source precedence: ``operator > warden > headless > process > manifest``.
- Terminal ``done`` law: only ``process`` or ``headless`` may report ``done``;
  any other source claiming ``done`` is rejected by validation (or downgraded to
  ``unknown`` with ``ask=None`` if passed directly into ``merge_pane_state``).
  Once a pane is ``done``, it absorbs all subsequent events unconditionally.
- Warden ``blocked`` hold: holds until a ``warden`` event clears it, terminal
  ``done`` arrives, or ``ask.deadline`` passes (an ``operator`` event does NOT
  clear a warden hold).
- Server receive-clock hold window (2.0 s): applies ONLY to incoming
  ``manifest`` events and compares ``now - cur_received < 2.0`` so a hook with
  a skewed ``ts`` clock can never extend its own hold.
- Read-time ``effective_pane_state``: any ``blocked`` state with an expired
  ``ask.deadline`` reads as ``working`` with ``ask=None`` and
  ``detail="ask deadline passed"``.
- Thread-safe ``PaneStateStore`` and ``/pane/<16-hex-floor>/<wN:pN>`` prefix
  routing helpers.
"""

from __future__ import annotations

import copy
import json
import re
import threading
from dataclasses import dataclass, replace
from typing import Any

STATE_IDLE = "idle"
STATE_WORKING = "working"
STATE_BLOCKED = "blocked"
STATE_DONE = "done"
STATE_UNKNOWN = "unknown"
STATES = (STATE_IDLE, STATE_WORKING, STATE_BLOCKED, STATE_DONE, STATE_UNKNOWN)

SRC_OPERATOR = "operator"
SRC_WARDEN = "warden"
SRC_HEADLESS = "headless"
SRC_PROCESS = "process"
SRC_MANIFEST = "manifest"
SOURCES = (SRC_OPERATOR, SRC_WARDEN, SRC_HEADLESS, SRC_PROCESS, SRC_MANIFEST)

SOURCE_RANKS: dict[str, int] = {
    SRC_OPERATOR: 5,
    SRC_WARDEN: 4,
    SRC_HEADLESS: 3,
    SRC_PROCESS: 2,
    SRC_MANIFEST: 1,
}

TIER_UNDOABLE = "undoable"
TIER_PERMANENT = "permanent"
HOLD_WINDOW = 2.0
DETAIL_MAX = 200
HOLDER_HARNESS = "harness"

_PANE_PREFIX_RE = re.compile(r"^/pane/([0-9a-f]{16})/(w[0-9]{1,9}:p[0-9]{1,9})(?=/|\Z)", re.ASCII)


def source_rank(source: str) -> int:
    """Rank of ``source`` (0 for anything unknown, failing closed)."""
    return SOURCE_RANKS.get(source, 0)


def normal_tier(tier: object) -> str:
    """``undoable`` for exactly that string, ``permanent`` for everything else."""
    return TIER_UNDOABLE if tier == TIER_UNDOABLE else TIER_PERMANENT


def split_pane_prefix(path: str) -> tuple[str, str, str]:
    """Split ``/pane/<16-hex-floor>/<wN:pN>/rest`` into ``(floor, pane, rest)``."""
    m = _PANE_PREFIX_RE.match(path)
    if m is None:
        return "", "", path
    return m.group(1), m.group(2), path[m.end() :] or "/"


def format_pane_prefix(floor: str, pane: str, path: str = "/") -> str:
    """Build a valid pane-routed path, raising ValueError on bad floor/pane."""
    if not re.fullmatch(r"[0-9a-f]{16}", floor):
        raise ValueError(f"invalid floor key {floor!r}: need 16 lowercase hex digits")
    if not re.fullmatch(r"w[0-9]{1,9}:p[0-9]{1,9}", pane):
        raise ValueError(f"invalid pane id {pane!r}: need w<n>:p<n>")
    rest = path if path.startswith("/") else "/" + path
    return f"/pane/{floor}/{pane}{rest}"


@dataclass(frozen=True)
class Ask:
    id: str
    tool: str
    summary: str
    deadline: float
    tier: str = TIER_PERMANENT
    holder: str = ""


@dataclass(frozen=True)
class PaneStateEvent:
    session_id: str
    harness: str
    state: str
    source: str
    ts: float
    harness_session_id: str | None = None
    pane: str | None = None
    ask: Ask | None = None
    detail: str = ""
    who: str | None = None
    v: int = 1

    def validate(self) -> None:
        if self.state not in STATES:
            raise ValueError(f"unknown state {self.state!r}")
        if source_rank(self.source) == 0:
            raise ValueError(f"unknown source {self.source!r}")
        if self.state == STATE_DONE and self.source not in (SRC_PROCESS, SRC_HEADLESS):
            raise ValueError("state 'done' may only come from source 'process' or 'headless'")
        if len(self.detail) > DETAIL_MAX:
            raise ValueError(f"detail exceeds {DETAIL_MAX} characters")
        if self.ask is not None and self.state != STATE_BLOCKED:
            raise ValueError("ask is only valid when state == 'blocked'")
        if self.source == SRC_WARDEN and self.state == STATE_BLOCKED and self.ask is None:
            raise ValueError("a warden blocked event needs an ask")
        if self.who is not None and self.source != SRC_OPERATOR:
            raise ValueError("who is only valid when source == 'operator'")
        if self.v != 1:
            raise ValueError(f"unsupported event schema version {self.v!r}")

    def to_json(self) -> str:
        row: dict[str, Any] = {
            "v": self.v,
            "ts": self.ts,
            "session_id": self.session_id,
            "harness_session_id": self.harness_session_id,
            "harness": self.harness,
            "pane": self.pane,
            "state": self.state,
            "source": self.source,
            "detail": self.detail,
        }
        if self.ask is not None:
            ask_dict: dict[str, Any] = {
                "id": self.ask.id,
                "tool": self.ask.tool,
                "summary": self.ask.summary,
                "deadline": self.ask.deadline,
                "tier": normal_tier(self.ask.tier),
            }
            if self.ask.holder:
                ask_dict["holder"] = self.ask.holder
            row["ask"] = ask_dict
        if self.who is not None:
            row["who"] = self.who
        return json.dumps(row)

    @classmethod
    def from_json(cls, line: str | bytes) -> PaneStateEvent:
        try:
            row = json.loads(line)
        except (ValueError, TypeError) as exc:
            raise ValueError(f"not valid JSON: {exc}") from exc
        if not isinstance(row, dict):
            raise ValueError("event must be a JSON object")
        required = ("session_id", "harness", "state", "source", "ts")
        missing = [k for k in required if k not in row]
        if missing:
            raise ValueError(f"missing required field(s): {', '.join(missing)}")
        for k in ("session_id", "harness", "state", "source"):
            if not isinstance(row[k], str):
                raise ValueError(f"{k} must be a string")
        ts_raw = row["ts"]
        if isinstance(ts_raw, bool) or not isinstance(ts_raw, (int, float)):
            raise ValueError("ts must be a number")
        detail_raw = row.get("detail", "")
        if not isinstance(detail_raw, str):
            raise ValueError("detail must be a string")
        v_raw = row.get("v", 1)
        if isinstance(v_raw, bool) or not isinstance(v_raw, int):
            raise ValueError(f"invalid schema version {v_raw!r}")

        opt: dict[str, str | None] = {}
        for k in ("harness_session_id", "pane", "who"):
            val = row.get(k)
            if val is not None and not isinstance(val, str):
                raise ValueError(f"{k} must be a string")
            opt[k] = val

        ask_obj: Ask | None = None
        ask_row = row.get("ask")
        if ask_row is not None:
            if not isinstance(ask_row, dict):
                raise ValueError("ask must be a JSON object")
            ask_missing = [k for k in ("id", "tool", "summary", "deadline") if k not in ask_row]
            if ask_missing:
                raise ValueError(f"ask missing field(s): {', '.join(ask_missing)}")
            for k in ("id", "tool", "summary"):
                if not isinstance(ask_row[k], str):
                    raise ValueError(f"ask {k} must be a string")
            dl = ask_row["deadline"]
            if isinstance(dl, bool) or not isinstance(dl, (int, float)):
                raise ValueError("ask deadline must be a number")
            tier_raw = ask_row.get("tier")
            if tier_raw is not None and not isinstance(tier_raw, str):
                raise ValueError("ask tier must be a string")
            holder_raw = ask_row.get("holder", "")
            if holder_raw is not None and not isinstance(holder_raw, str):
                raise ValueError("ask holder must be a string")
            ask_obj = Ask(
                id=ask_row["id"],
                tool=ask_row["tool"],
                summary=ask_row["summary"],
                deadline=float(dl),
                tier=normal_tier(tier_raw),
                holder=holder_raw or "",
            )

        ev = cls(
            session_id=row["session_id"],
            harness=row["harness"],
            state=row["state"],
            source=row["source"],
            ts=float(ts_raw),
            harness_session_id=opt["harness_session_id"],
            pane=opt["pane"],
            ask=ask_obj,
            detail=detail_raw,
            who=opt["who"],
            v=v_raw,
        )
        ev.validate()
        return ev


def _ends_the_session(ev: PaneStateEvent) -> bool:
    return ev.state == STATE_DONE and ev.source in (SRC_PROCESS, SRC_HEADLESS)


def parse_or_unknown(
    line: str | bytes,
    *,
    session_id: str = "",
    harness: str = "",
    pane: str | None = None,
    ts: float = 0.0,
    source: str = SRC_HEADLESS,
) -> PaneStateEvent:
    """Parse a state event line; on parse/enum error emit provenance-honest ``unknown``.

    Master spec section 3.1 provenance law: a broken or missing source must
    never be coerced into ``idle``.
    """
    try:
        return PaneStateEvent.from_json(line)
    except ValueError as exc:
        eff_source = source if source_rank(source) > 0 else SRC_HEADLESS
        detail = f"parse error: {exc}"[:DETAIL_MAX]
        return PaneStateEvent(
            session_id=session_id,
            harness=harness,
            state=STATE_UNKNOWN,
            source=eff_source,
            ts=ts,
            pane=pane,
            detail=detail,
        )


def merge_pane_state(
    current: PaneStateEvent | None,
    cur_received: float,
    incoming: PaneStateEvent,
    now: float,
) -> PaneStateEvent:
    """Merge ``incoming`` into ``current`` using Go's exact 6-rule state machine.

    ``cur_received`` and ``now`` are on the server's receive clock (never the
    event's self-reported ``ts``), matching Go ``state.Merge``.
    """
    if incoming.state == STATE_DONE and not _ends_the_session(incoming):
        incoming = replace(incoming, state=STATE_UNKNOWN, ask=None)
    elif incoming.state not in STATES or source_rank(incoming.source) == 0:
        eff_src = incoming.source if source_rank(incoming.source) > 0 else SRC_MANIFEST
        incoming = replace(incoming, state=STATE_UNKNOWN, source=eff_src, ask=None)

    # Rule 1: no current state.
    if current is None:
        return incoming

    # Rule 2: done is terminal and absorbs everything after it.
    if current.state == STATE_DONE:
        return current

    # Rule 3: incoming terminal done from process or headless wins immediately.
    if _ends_the_session(incoming):
        return incoming

    # Rule 4: warden blocked hold (releases only on warden event or expired deadline).
    if current.state == STATE_BLOCKED and current.source == SRC_WARDEN:
        if incoming.source == SRC_WARDEN:
            return incoming
        expired = current.ask is not None and now >= current.ask.deadline
        if not expired:
            return current

    # Rule 5: manifest blocked outranks process idle.
    if (
        current.state == STATE_BLOCKED
        and current.source == SRC_MANIFEST
        and incoming.source == SRC_PROCESS
        and incoming.state == STATE_IDLE
    ):
        return current

    # Rule 6: 2 s hold window on server receive clock, ONLY for incoming manifest.
    if (
        incoming.source == SRC_MANIFEST
        and source_rank(incoming.source) < source_rank(current.source)
        and (now - cur_received) < HOLD_WINDOW
    ):
        return current

    return incoming


def effective_pane_state(current: PaneStateEvent | None, *, now: float) -> PaneStateEvent | None:
    """Read-time counterpart to ``merge_pane_state`` ask deadline expiry."""
    if current is None or current.state != STATE_BLOCKED:
        return current
    if current.ask is None or now < current.ask.deadline:
        return current
    return replace(current, state=STATE_WORKING, ask=None, detail="ask deadline passed")


def _ask_changed(a: Ask | None, b: Ask | None) -> bool:
    if a is None and b is None:
        return False
    if a is None or b is None:
        return True
    return a.id != b.id


class PaneStateStore:
    """Thread-safe per-pane state store implementing Coppice provenance law."""

    def __init__(self) -> None:
        self._lock = threading.RLock()
        self._cur: dict[str, PaneStateEvent] = {}
        self._received: dict[str, float] = {}

    def apply(self, pane: str, incoming: PaneStateEvent, now: float) -> tuple[PaneStateEvent, bool]:
        with self._lock:
            prev = self._cur.get(pane)
            prev_received = self._received.get(pane, 0.0)
            merged = merge_pane_state(prev, prev_received, incoming, now)
            changed = (
                prev is None
                or prev.state != merged.state
                or prev.source != merged.source
                or _ask_changed(prev.ask, merged.ask)
            )
            self._cur[pane] = copy.deepcopy(merged)
            if changed:
                self._received[pane] = now
            return copy.deepcopy(merged), changed

    def current(self, pane: str) -> PaneStateEvent | None:
        with self._lock:
            ev = self._cur.get(pane)
            return copy.deepcopy(ev) if ev is not None else None

    def resolve_state(self, pane: str, *, now: float) -> str:
        """Provenance law: return effective state, or ``unknown`` when no source reported."""
        with self._lock:
            ev = self._cur.get(pane)
            if ev is None:
                return STATE_UNKNOWN
            eff = effective_pane_state(ev, now=now)
            return eff.state if eff is not None else STATE_UNKNOWN

    def received(self, pane: str) -> float | None:
        with self._lock:
            return self._received.get(pane)

    def forget(self, pane: str) -> None:
        with self._lock:
            self._cur.pop(pane, None)
            self._received.pop(pane, None)

    def panes(self) -> list[str]:
        with self._lock:
            return sorted(self._cur.keys())


__all__ = [
    "DETAIL_MAX",
    "HOLDER_HARNESS",
    "HOLD_WINDOW",
    "SOURCES",
    "SOURCE_RANKS",
    "SRC_HEADLESS",
    "SRC_MANIFEST",
    "SRC_OPERATOR",
    "SRC_PROCESS",
    "SRC_WARDEN",
    "STATES",
    "STATE_BLOCKED",
    "STATE_DONE",
    "STATE_IDLE",
    "STATE_UNKNOWN",
    "STATE_WORKING",
    "TIER_PERMANENT",
    "TIER_UNDOABLE",
    "Ask",
    "PaneStateEvent",
    "PaneStateStore",
    "effective_pane_state",
    "format_pane_prefix",
    "merge_pane_state",
    "normal_tier",
    "parse_or_unknown",
    "source_rank",
    "split_pane_prefix",
]
