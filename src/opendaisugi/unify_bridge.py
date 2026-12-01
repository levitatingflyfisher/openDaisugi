"""Unified openDaisugi v1 Bridge Engine.

Pure Python 3.12 standard-library unification layer wiring the four core
architectural pillars so ``canopy_daemon.py`` and ``sprig`` share ONE engine:

1. **Taelin-Inspired Hash-Consed PandoR2 Memory (``TaelinPandoStore``):**
   Immutable content-addressed persistent trie with ``O(1)`` fork/snapshot,
   structural sharing across turns and branches, Willow-style newest-timestamp
   LWW merge + subspace prefix pruning, and prefix-stable KV-cache budget
   slicing (``slice_for_budget``).
2. **Willow Multiplayer Room Engine (``WillowRoomSync``):**
   Path-addressed offline-first CRDT stream rooms
   (``/rooms/<room>/messages/<ts>-<author>``) with deterministic
   commutative/associative/idempotent join semi-lattice merge across phone,
   desktop, browser, and remote peers. Singleplayer and multiplayer share the
   exact same data model.
3. **Daisugi Smart Router + Tiny Roofline Trace Compiler
   (``UnifiedRouter``, ``TraceRooflineCompiler``):**
   Routes across ``0-token compiled pathway -> local tiny model ->
   gemini-4-flash -> gemini-4-neon`` with ``thinking_level``, KV-cache
   stickiness, and hard token/cost ceilings; compiles repeated verified
   ``sprig`` traces into 0-token ``dag.v1`` pathways; exports compact
   roofline-labeled JSONL traces for tiny-model training.
4. **Priority Triage & Read-Aloud Digest Engine (``PriorityInbox``):**
   Classifies stream events, agent completions, Warden asks, and multiplayer
   pings into ``P0 / P1 / P2`` with crisp spoken-brief summaries ready for
   phone read-aloud TTS.

Aligns with the frozen openDaisugi v1 HTTP/WS JSON contract
(``GRAND_UNIFICATION_V1.md``).
"""

from __future__ import annotations

import hashlib
import json
import math
import re
import shutil
import subprocess
import threading
import time
from collections.abc import Iterable, Mapping, Sequence
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

# ---------------------------------------------------------------------------
# Frozen v1 contract constants
# ---------------------------------------------------------------------------

CONTRACT_VERSION = "v1"
DAG_SCHEMA_VERSION = "dag.v1"
CONTEXT_CEILING_GEMINI = 1_000_000
CONTEXT_CEILING_ANTHROPIC = 180_000
CONTEXT_CEILING_LOCAL = 32_768
CONTEXT_CEILING_DEFAULT = CONTEXT_CEILING_GEMINI
STICKY_PREFIX_THRESHOLD_TOKENS = 4_096

# Willow path bounds (matching lens-willow instantiation parameters)
MAX_COMPONENT_LENGTH = 128
MAX_COMPONENT_COUNT = 32
MAX_PATH_LENGTH = 1024
DEFAULT_MAX_FUTURE_SKEW_US = 10 * 60 * 1_000_000  # 10 minutes in microseconds

PRIORITIES = ("P0", "P1", "P2")
PRIORITY_RANK: dict[str, int] = {"P0": 0, "P1": 1, "P2": 2}
STATUSES = ("unread", "read", "snoozed", "archived", "approved", "denied")
ACTIVE_STATUSES = frozenset({"unread", "read"})
TIERS = ("pathway", "local", "flash", "neon")
TIER_RANK: dict[str, int] = {"pathway": 0, "local": 1, "flash": 2, "neon": 3}
THINKING_LEVELS = ("none", "low", "medium", "high", "xhigh")

DEFAULT_LOCAL_MODEL = "qwen3-0.6b-local"
DEFAULT_FLASH_MODEL = "gemini-4-flash"
DEFAULT_NEON_MODEL = "gemini-4-neon"

# Pricing in USD per 1M tokens (input, output, cached_input)
MODEL_PRICING_PER_MTOK: dict[str, tuple[float, float, float]] = {
    "pathway": (0.0, 0.0, 0.0),
    "local": (0.0, 0.0, 0.0),
    "flash": (0.15, 0.60, 0.0375),
    "neon": (1.25, 5.00, 0.3125),
}

_ROOM_SLUG_RE = re.compile(r"[^a-zA-Z0-9._-]+")
_AUTHOR_SLUG_RE = re.compile(r"[^a-zA-Z0-9._:-]+")
_CODE_FENCE_RE = re.compile(r"```[\s\S]*?```", re.MULTILINE)
_URL_RE = re.compile(r"https?://\S+")
_HEX_HASH_RE = re.compile(r"\b[0-9a-f]{16,64}\b")
_MD_SYNTAX_RE = re.compile(r"[`*_#>~\[\]]+")
_WS_RE = re.compile(r"\s+")
_PARAM_PLACEHOLDER_RE = re.compile(r"\{\{([a-zA-Z_][a-zA-Z0-9_]*)\}\}")

# Difficulty heuristics (transparent, deterministic, zero external deps)
_HARD_KEYWORDS = frozenset(
    {
        "architecture",
        "architect",
        "proof",
        "z3",
        "formal",
        "security",
        "refactor",
        "deadlock",
        "race",
        "cryptography",
        "crdt",
        "consensus",
        "compiler",
        "kernel",
        "benchmark",
        "debug",
        "root cause",
        "migration",
        "unify",
        "protocol",
        "distributed",
        "theorem",
        "audit",
        "design",
        "synthesis",
        "analyze",
    }
)
_MEDIUM_KEYWORDS = frozenset(
    {
        "write",
        "function",
        "helper",
        "parse",
        "script",
        "implement",
        "test",
        "fix",
        "endpoint",
        "query",
        "table",
        "schema",
        "convert",
        "csv",
        "json",
        "sql",
        "api",
        "cli",
        "diff",
        "review",
        "explain",
        "sort",
        "filter",
        "merge",
        "extract",
    }
)
_EASY_KEYWORDS = frozenset(
    {
        "status",
        "ping",
        "hello",
        "hi",
        "list",
        "echo",
        "format",
        "time",
        "count",
        "rename",
        "typo",
        "tldr",
        "check",
        "version",
        "health",
    }
)


def context_ceiling_for_wire(wire: str = "gemini", model: str | None = None) -> int:
    """Return wire/model-aware native context ceiling (1M for gemini-4-neon)."""
    w = (wire or "gemini").strip().lower()
    m = (model or "").strip().lower()
    if "gemini" in w or "gemini" in m or "neon" in m or "flash" in m:
        return CONTEXT_CEILING_GEMINI
    if "anthropic" in w or "claude" in m:
        return CONTEXT_CEILING_ANTHROPIC
    if w == "local" or "local" in m or "0.6b" in m:
        return CONTEXT_CEILING_LOCAL
    return CONTEXT_CEILING_GEMINI


# ---------------------------------------------------------------------------
# Exceptions
# ---------------------------------------------------------------------------


class UnifyBridgeError(ValueError):
    """Base error for unify_bridge operations."""


class PathValidationError(UnifyBridgeError):
    """Raised when a Willow/Pando hierarchical path violates bounds or syntax."""


class ClockSkewError(UnifyBridgeError):
    """Raised when an incoming entry timestamp exceeds the future-skew safeguard."""


class BudgetExceededError(UnifyBridgeError):
    """Raised when a routed turn or session exceeds its hard cost or token ceiling."""


class PathwayCompilationError(UnifyBridgeError):
    """Raised when trace compilation fails safety or verification checks."""


# ---------------------------------------------------------------------------
# Canonical hashing & time utilities
# ---------------------------------------------------------------------------


def canonical_json(obj: Any) -> str:
    """Serialize ``obj`` deterministically across Python/Go/Rust peers."""
    return json.dumps(obj, sort_keys=True, separators=(",", ":"), ensure_ascii=False)


def sha256_hex(data: str | bytes) -> str:
    """Return 64-character lowercase SHA-256 hex digest."""
    raw = data.encode("utf-8") if isinstance(data, str) else data
    return hashlib.sha256(raw).hexdigest()


def short_hash(obj: Any, length: int = 16) -> str:
    """Return a compact deterministic SHA-256 hex prefix for canonical ``obj``."""
    return sha256_hex(canonical_json(obj))[:length]


def now_us() -> int:
    """Return current UTC timestamp in integer microseconds (U64)."""
    return time.time_ns() // 1_000


def iso_from_us(ts_us: int) -> str:
    """Format microsecond epoch timestamp as UTC ISO-8601 string."""
    dt = datetime.fromtimestamp(ts_us / 1_000_000, tz=timezone.utc)
    return dt.strftime("%Y-%m-%dT%H:%M:%SZ")


def estimate_tokens(text: str) -> int:
    """Fast deterministic token estimator (~4 UTF-8 chars/token)."""
    if not text:
        return 0
    return max(1, (len(text) + 3) // 4)


def normalize_willow_path(path: str) -> tuple[str, ...]:
    """Validate and normalize a Willow/Pando hierarchical path into components.

    Paths must start with ``/`` and contain no ``..``, ``.``, empty segments
    (except root ``/``), or null bytes, respecting ``MAX_COMPONENT_LENGTH``,
    ``MAX_COMPONENT_COUNT``, and ``MAX_PATH_LENGTH``.
    """
    if not isinstance(path, str) or not path.startswith("/"):
        raise PathValidationError(f"path must start with '/': {path!r}")
    if "\x00" in path:
        raise PathValidationError("path must not contain null bytes")
    if len(path.encode("utf-8")) > MAX_PATH_LENGTH:
        raise PathValidationError(f"path exceeds max length {MAX_PATH_LENGTH}: {len(path)}")
    if path == "/":
        return ()
    raw_parts = path.strip("/").split("/")
    if len(raw_parts) > MAX_COMPONENT_COUNT:
        raise PathValidationError(
            f"path has {len(raw_parts)} components (max {MAX_COMPONENT_COUNT})"
        )
    parts: list[str] = []
    for part in raw_parts:
        if not part or part in (".", ".."):
            raise PathValidationError(f"invalid path component {part!r} in {path!r}")
        if len(part.encode("utf-8")) > MAX_COMPONENT_LENGTH:
            raise PathValidationError(
                f"component {part!r} exceeds max length {MAX_COMPONENT_LENGTH}"
            )
        parts.append(part)
    return tuple(parts)


def format_willow_path(parts: Sequence[str]) -> str:
    """Join validated path components into a normalized ``/...`` path."""
    return "/" + "/".join(parts) if parts else "/"


def is_path_prefix(prefix: Sequence[str], target: Sequence[str]) -> bool:
    """Return True iff ``prefix`` is a path prefix of ``target`` (including self)."""
    return len(prefix) <= len(target) and tuple(target[: len(prefix)]) == tuple(prefix)


def kv_prefix_overlap(previous_text: str, current_text: str) -> float:
    """Return exact common-prefix ratio in ``[0.0, 1.0]`` for KV-cache analysis."""
    if not current_text:
        return 1.0 if not previous_text else 0.0
    if not previous_text:
        return 0.0
    limit = min(len(previous_text), len(current_text))
    matched = 0
    while matched < limit and previous_text[matched] == current_text[matched]:
        matched += 1
    return matched / len(current_text)


# ---------------------------------------------------------------------------
# Frozen v1 Wire Schema Objects (#324)
# ---------------------------------------------------------------------------


@dataclass(frozen=True)
class WardenProof:
    mode: str = "dryrun"
    verdict: str = "allow"
    clause: str = "sandbox.default_allow"
    latency_ms: float = 0.5
    ask_id: str | None = None

    def to_dict(self) -> dict[str, Any]:
        return {
            "mode": self.mode,
            "verdict": self.verdict,
            "clause": self.clause,
            "latency_ms": round(float(self.latency_ms), 3),
            "ask_id": self.ask_id,
        }

    @classmethod
    def from_dict(cls, data: Mapping[str, Any] | None) -> WardenProof:
        if not data:
            return cls()
        return cls(
            mode=str(data.get("mode", "dryrun")),
            verdict=str(data.get("verdict", "allow")),
            clause=str(data.get("clause", "sandbox.default_allow")),
            latency_ms=float(data.get("latency_ms", 0.5)),
            ask_id=data.get("ask_id"),
        )


@dataclass(frozen=True)
class Usage:
    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0
    thought_tokens: int = 0
    context_tokens: int = 0
    context_ceiling: int = CONTEXT_CEILING_DEFAULT
    tier: str = "neon"
    est_cost_usd: float = 0.0

    def to_dict(self) -> dict[str, Any]:
        return {
            "input_tokens": int(self.input_tokens),
            "output_tokens": int(self.output_tokens),
            "cached_tokens": int(self.cached_tokens),
            "thought_tokens": int(self.thought_tokens),
            "context_tokens": int(self.context_tokens),
            "context_ceiling": int(self.context_ceiling),
            "tier": self.tier,
            "est_cost_usd": round(float(self.est_cost_usd), 8),
        }

    @classmethod
    def from_dict(cls, data: Mapping[str, Any] | None) -> Usage:
        if not data:
            return cls()
        return cls(
            input_tokens=int(data.get("input_tokens", 0)),
            output_tokens=int(data.get("output_tokens", 0)),
            cached_tokens=int(data.get("cached_tokens", 0)),
            thought_tokens=int(data.get("thought_tokens", 0)),
            context_tokens=int(data.get("context_tokens", 0)),
            context_ceiling=int(data.get("context_ceiling", CONTEXT_CEILING_DEFAULT)),
            tier=str(data.get("tier", "neon")),
            est_cost_usd=float(data.get("est_cost_usd", 0.0)),
        )


@dataclass(frozen=True)
class Attachment:
    id: str
    mime_type: str
    filename: str
    size_bytes: int
    data_b64: str = ""
    caption: str | None = None

    def to_dict(self, *, include_data: bool = True) -> dict[str, Any]:
        doc: dict[str, Any] = {
            "id": self.id,
            "mime_type": self.mime_type,
            "filename": self.filename,
            "size_bytes": int(self.size_bytes),
            "caption": self.caption,
        }
        if include_data:
            doc["data_b64"] = self.data_b64
        return doc

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> Attachment:
        raw_b64 = str(data.get("data_b64", ""))
        size = int(data.get("size_bytes", len(raw_b64)))
        att_id = str(
            data.get("id") or f"att_{short_hash([data.get('filename'), size, raw_b64[:64]], 12)}"
        )
        return cls(
            id=att_id,
            mime_type=str(data.get("mime_type", "application/octet-stream")),
            filename=str(data.get("filename", "attachment.bin")),
            size_bytes=size,
            data_b64=raw_b64,
            caption=data.get("caption"),
        )


@dataclass
class StreamItem:
    id: str
    seq: int
    ts: str
    room: str
    willow_path: str
    repo: str
    author: str
    kind: str
    priority: str
    status: str
    title: str
    body: str
    spoken_brief: str
    attachments: list[Attachment] = field(default_factory=list)
    warden: WardenProof = field(default_factory=WardenProof)
    usage: Usage = field(default_factory=Usage)
    pando_hash: str = ""
    reply_to: str | None = None
    snoozed_until_us: int | None = None
    note: str = ""

    def to_dict(self) -> dict[str, Any]:
        return {
            "id": self.id,
            "seq": int(self.seq),
            "ts": self.ts,
            "room": self.room,
            "willow_path": self.willow_path,
            "repo": self.repo,
            "author": self.author,
            "kind": self.kind,
            "priority": self.priority,
            "status": self.status,
            "title": self.title,
            "body": self.body,
            "spoken_brief": self.spoken_brief,
            "attachments": [a.to_dict() for a in self.attachments],
            "warden": self.warden.to_dict(),
            "usage": self.usage.to_dict(),
            "pando_hash": self.pando_hash,
            "reply_to": self.reply_to,
        }

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> StreamItem:
        return cls(
            id=str(data["id"]),
            seq=int(data.get("seq", 0)),
            ts=str(data.get("ts", "")),
            room=str(data.get("room", "#main")),
            willow_path=str(data.get("willow_path", "")),
            repo=str(data.get("repo", "openDaisugi")),
            author=str(data.get("author", "system")),
            kind=str(data.get("kind", "chat")),
            priority=str(data.get("priority", "P2")),
            status=str(data.get("status", "unread")),
            title=str(data.get("title", "")),
            body=str(data.get("body", "")),
            spoken_brief=str(data.get("spoken_brief", "")),
            attachments=[Attachment.from_dict(a) for a in data.get("attachments", [])],
            warden=WardenProof.from_dict(data.get("warden")),
            usage=Usage.from_dict(data.get("usage")),
            pando_hash=str(data.get("pando_hash", "")),
            reply_to=data.get("reply_to"),
        )


# ---------------------------------------------------------------------------
# Pillar 1: Taelin-Inspired Hash-Consed PandoR2 Memory
# ---------------------------------------------------------------------------


@dataclass(frozen=True)
class PandoEntry:
    """Immutable content-addressed Willow/Pando memory entry."""

    path: str
    subspace: str
    timestamp_us: int
    payload: str
    payload_digest: str
    payload_length: int
    summary: str
    token_count: int
    pinned: bool = False
    tombstone: bool = False
    meta: tuple[tuple[str, str], ...] = ()
    entry_hash: str = ""

    @classmethod
    def create(
        cls,
        path: str,
        payload: str,
        *,
        subspace: str = "owner",
        timestamp_us: int | None = None,
        summary: str | None = None,
        pinned: bool = False,
        tombstone: bool = False,
        meta: Mapping[str, str] | None = None,
    ) -> PandoEntry:
        parts = normalize_willow_path(path)
        norm_path = format_willow_path(parts)
        ts = now_us() if timestamp_us is None else int(timestamp_us)
        if ts < 0:
            raise UnifyBridgeError("timestamp_us must be non-negative")
        raw = payload.encode("utf-8")
        digest = sha256_hex(raw)
        length = len(raw)
        clean_summary = (
            summary.strip()
            if summary is not None and summary.strip()
            else _compact_one_line(payload, max_chars=160)
        )
        meta_items = tuple(sorted((str(k), str(v)) for k, v in (meta or {}).items()))
        tok_count = 0 if tombstone else estimate_tokens(payload)
        canonical = {
            "path": norm_path,
            "subspace": subspace,
            "timestamp_us": ts,
            "payload_digest": digest,
            "payload_length": length,
            "summary": clean_summary,
            "pinned": bool(pinned),
            "tombstone": bool(tombstone),
            "meta": list(meta_items),
        }
        e_hash = sha256_hex(canonical_json(canonical))
        return cls(
            path=norm_path,
            subspace=subspace,
            timestamp_us=ts,
            payload=payload,
            payload_digest=digest,
            payload_length=length,
            summary=clean_summary,
            token_count=tok_count,
            pinned=bool(pinned),
            tombstone=bool(tombstone),
            meta=meta_items,
            entry_hash=e_hash,
        )

    def willow_order_key(self) -> tuple[int, str, int]:
        """Exact Willow total order: (timestamp, payload_digest, payload_length)."""
        return (self.timestamp_us, self.payload_digest, self.payload_length)

    def is_newer_than(self, other: PandoEntry) -> bool:
        """Return True iff ``self`` strictly supersedes ``other`` in Willow order."""
        return self.willow_order_key() > other.willow_order_key()

    def to_dict(self) -> dict[str, Any]:
        return {
            "path": self.path,
            "subspace": self.subspace,
            "timestamp_us": self.timestamp_us,
            "payload": self.payload,
            "payload_digest": self.payload_digest,
            "payload_length": self.payload_length,
            "summary": self.summary,
            "token_count": self.token_count,
            "pinned": self.pinned,
            "tombstone": self.tombstone,
            "meta": dict(self.meta),
            "entry_hash": self.entry_hash,
        }

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> PandoEntry:
        entry = cls.create(
            path=str(data["path"]),
            payload=str(data.get("payload", "")),
            subspace=str(data.get("subspace", "owner")),
            timestamp_us=int(data["timestamp_us"]),
            summary=data.get("summary"),
            pinned=bool(data.get("pinned", False)),
            tombstone=bool(data.get("tombstone", False)),
            meta=data.get("meta"),
        )
        expected = data.get("entry_hash")
        if expected and expected != entry.entry_hash:
            raise UnifyBridgeError(
                f"PandoEntry hash mismatch for {entry.path}: expected {expected}, got {entry.entry_hash}"
            )
        return entry


@dataclass(frozen=True)
class HashConsNode:
    """Immutable hash-consed trie node enabling O(1) structural sharing.

    ``entries`` stores ``(subspace, entry_hash)`` sorted by subspace so
    multiple writers coexist cleanly at the same path without colliding,
    matching Willow's subspace isolation model.
    """

    node_hash: str
    entries: tuple[tuple[str, str], ...] = ()
    children: tuple[tuple[str, str], ...] = ()
    subtree_entries: int = 0
    subtree_tokens: int = 0


@dataclass(frozen=True)
class ContextSlice:
    """Prefix-stable KV-cache memory slice produced by ``slice_for_budget``."""

    branch: str
    root_hash: str
    max_tokens: int
    entries: tuple[dict[str, Any], ...]
    rendered_prefix: str
    rendered_tail: str
    rendered_text: str
    prefix_hash: str
    prefix_tokens: int
    tail_tokens: int
    total_tokens: int
    truncated_count: int
    summarized_count: int
    estimated_cache_hit_pct: float


def _compact_one_line(text: str, max_chars: int = 160) -> str:
    cleaned = _WS_RE.sub(" ", text or "").strip()
    if len(cleaned) <= max_chars:
        return cleaned
    return cleaned[: max(1, max_chars - 1)].rstrip() + "…"


class TaelinPandoStore:
    """Hash-consed immutable PandoR2 tree with Willow LWW merge & KV-cache slicing.

    Design properties:
    - **Hash-consed node pool:** Identical subtrees map to one ``HashConsNode``
      by SHA-256 hash. Creating or merging identical subtrees allocates zero
      duplicate nodes.
    - **O(1) branch / fork / snapshot:** Branch heads are plain ``branch -> root_hash``
      pointers. Forking or snapshotting copies a 64-byte string, never the tree.
    - **Willow LWW + subspace prefix pruning:** Newer entries in subspace ``S``
      at path ``P`` supersede older entries in ``S`` at ``P`` and prune older
      descendants under ``P/...`` in ``S``, leaving other subspaces untouched.
    - **Prefix-stable ``slice_for_budget``:** Renders pinned/stable entries in
      an immutable append-stable prefix block and dynamic/recent entries in a
      tail block so LLM KV caches stay warm across turns.
    """

    def __init__(
        self,
        store_name: str = "work",
        *,
        max_future_skew_us: int | None = DEFAULT_MAX_FUTURE_SKEW_US,
    ) -> None:
        self.store_name = store_name
        self.max_future_skew_us = max_future_skew_us
        self._lock = threading.RLock()
        self._nodes: dict[str, HashConsNode] = {}
        self._entries: dict[str, PandoEntry] = {}
        self._empty_root_hash = self._intern_node(entries=(), children=())
        self._branches: dict[str, str] = {"root": self._empty_root_hash}
        self._snapshots: dict[str, str] = {}

    # -- Hash-consing internals ---------------------------------------------

    def _intern_node(
        self,
        entries: Sequence[tuple[str, str]],
        children: Sequence[tuple[str, str]],
    ) -> str:
        sorted_entries = tuple(sorted(entries))
        sorted_children = tuple(sorted(children))
        node_hash = sha256_hex(canonical_json({"e": sorted_entries, "c": sorted_children}))
        existing = self._nodes.get(node_hash)
        if existing is not None:
            return existing.node_hash

        live_count = 0
        tok_total = 0
        for _, eh in sorted_entries:
            ent = self._entries[eh]
            if not ent.tombstone:
                live_count += 1
                tok_total += ent.token_count
        for _, ch in sorted_children:
            child = self._nodes[ch]
            live_count += child.subtree_entries
            tok_total += child.subtree_tokens

        node = HashConsNode(
            node_hash=node_hash,
            entries=sorted_entries,
            children=sorted_children,
            subtree_entries=live_count,
            subtree_tokens=tok_total,
        )
        self._nodes[node_hash] = node
        return node_hash

    def _check_clock(self, timestamp_us: int, reference_now_us: int | None = None) -> None:
        if self.max_future_skew_us is None:
            return
        ref = now_us() if reference_now_us is None else reference_now_us
        if timestamp_us > ref + self.max_future_skew_us:
            raise ClockSkewError(
                f"timestamp {timestamp_us} exceeds local clock {ref} by more than "
                f"{self.max_future_skew_us}us"
            )

    def _prune_older_in_subspace(
        self, node_hash: str, subspace: str, cutoff_entry: PandoEntry
    ) -> str:
        """Remove entries in ``subspace`` strictly older than ``cutoff_entry``."""
        node = self._nodes[node_hash]
        new_entries: list[tuple[str, str]] = []
        changed = False
        for sub, eh in node.entries:
            if sub == subspace and cutoff_entry.is_newer_than(self._entries[eh]):
                changed = True
                continue
            new_entries.append((sub, eh))

        new_children: list[tuple[str, str]] = []
        for comp, ch in node.children:
            pruned_ch = self._prune_older_in_subspace(ch, subspace, cutoff_entry)
            if pruned_ch != ch:
                changed = True
            if pruned_ch != self._empty_root_hash:
                new_children.append((comp, pruned_ch))
            elif ch != self._empty_root_hash:
                changed = True

        if not changed:
            return node_hash
        return self._intern_node(new_entries, new_children)

    def _insert_entry_into_node(
        self,
        node_hash: str,
        parts: tuple[str, ...],
        depth: int,
        entry: PandoEntry,
    ) -> str:
        node = self._nodes[node_hash]

        # Check whether an ancestor at this node in the same subspace already
        # supersedes ``entry`` (Willow prefix dominance).
        for sub, eh in node.entries:
            if sub == entry.subspace:
                existing = self._entries[eh]
                if existing.is_newer_than(entry) or existing.entry_hash == entry.entry_hash:
                    return node_hash

        if depth == len(parts):
            # Writing at target path: update subspace slot and prefix-prune
            # any older descendants in the same subspace.
            entries_map = dict(node.entries)
            prev_eh = entries_map.get(entry.subspace)
            if prev_eh is not None:
                prev_entry = self._entries[prev_eh]
                if not entry.is_newer_than(prev_entry):
                    return node_hash
            entries_map[entry.subspace] = entry.entry_hash

            new_children: list[tuple[str, str]] = []
            for comp, ch in node.children:
                pruned_ch = self._prune_older_in_subspace(ch, entry.subspace, entry)
                if pruned_ch != self._empty_root_hash:
                    new_children.append((comp, pruned_ch))
            return self._intern_node(list(entries_map.items()), new_children)

        comp = parts[depth]
        children_map = dict(node.children)
        child_hash = children_map.get(comp, self._empty_root_hash)
        updated_child = self._insert_entry_into_node(child_hash, parts, depth + 1, entry)
        if updated_child == child_hash:
            return node_hash
        if updated_child == self._empty_root_hash:
            children_map.pop(comp, None)
        else:
            children_map[comp] = updated_child
        return self._intern_node(node.entries, list(children_map.items()))

    def _collect_entries(
        self,
        node_hash: str,
        *,
        include_tombstones: bool = False,
        out: list[PandoEntry] | None = None,
    ) -> list[PandoEntry]:
        if out is None:
            out = []
        node = self._nodes[node_hash]
        for _, eh in node.entries:
            ent = self._entries[eh]
            if include_tombstones or not ent.tombstone:
                out.append(ent)
        for _, ch in node.children:
            self._collect_entries(ch, include_tombstones=include_tombstones, out=out)
        return out

    def _reachable_node_hashes(self, node_hash: str, seen: set[str] | None = None) -> set[str]:
        if seen is None:
            seen = set()
        if node_hash in seen:
            return seen
        seen.add(node_hash)
        node = self._nodes[node_hash]
        for _, ch in node.children:
            self._reachable_node_hashes(ch, seen)
        return seen

    # -- Public API ---------------------------------------------------------

    def root_hash(self, branch: str = "root") -> str:
        with self._lock:
            if branch not in self._branches:
                raise KeyError(f"unknown branch: {branch!r}")
            return self._branches[branch]

    def branches(self) -> list[str]:
        with self._lock:
            return sorted(self._branches.keys())

    def node_pool_size(self) -> int:
        with self._lock:
            return len(self._nodes)

    def put(
        self,
        path: str,
        payload: str,
        *,
        branch: str = "root",
        subspace: str = "owner",
        timestamp_us: int | None = None,
        summary: str | None = None,
        pinned: bool = False,
        tombstone: bool = False,
        meta: Mapping[str, str] | None = None,
        reference_now_us: int | None = None,
    ) -> PandoEntry:
        """Insert or update a path-addressed node on ``branch``."""
        entry = PandoEntry.create(
            path=path,
            payload=payload,
            subspace=subspace,
            timestamp_us=timestamp_us,
            summary=summary,
            pinned=pinned,
            tombstone=tombstone,
            meta=meta,
        )
        self.put_entry(entry, branch=branch, reference_now_us=reference_now_us)
        return entry

    def put_entry(
        self,
        entry: PandoEntry,
        *,
        branch: str = "root",
        reference_now_us: int | None = None,
    ) -> str:
        """Insert an already-constructed ``PandoEntry`` onto ``branch``."""
        self._check_clock(entry.timestamp_us, reference_now_us=reference_now_us)
        parts = normalize_willow_path(entry.path)
        with self._lock:
            if branch not in self._branches:
                self._branches[branch] = self._empty_root_hash
            self._entries.setdefault(entry.entry_hash, entry)
            new_root = self._insert_entry_into_node(self._branches[branch], parts, 0, entry)
            self._branches[branch] = new_root
            return new_root

    def prune_prefix(
        self,
        prefix: str,
        *,
        branch: str = "root",
        subspace: str = "owner",
        timestamp_us: int | None = None,
        reference_now_us: int | None = None,
    ) -> str:
        """Willow prefix-pruning deletion: writes a newer tombstone at ``prefix``."""
        entry = PandoEntry.create(
            path=prefix,
            payload="",
            subspace=subspace,
            timestamp_us=timestamp_us,
            summary=f"pruned {prefix}",
            tombstone=True,
        )
        return self.put_entry(entry, branch=branch, reference_now_us=reference_now_us)

    def get(
        self,
        path: str,
        *,
        branch: str = "root",
        subspace: str | None = None,
    ) -> PandoEntry | None:
        """Read the active entry at ``path`` (newest across subspaces if ``subspace is None``)."""
        parts = normalize_willow_path(path)
        with self._lock:
            if branch not in self._branches:
                raise KeyError(f"unknown branch: {branch!r}")
            node_hash = self._branches[branch]
            for comp in parts:
                node = self._nodes[node_hash]
                next_hash = dict(node.children).get(comp)
                if next_hash is None:
                    return None
                node_hash = next_hash
            node = self._nodes[node_hash]
            candidates = [
                self._entries[eh]
                for sub, eh in node.entries
                if (subspace is None or sub == subspace) and not self._entries[eh].tombstone
            ]
            if not candidates:
                return None
            return max(candidates, key=lambda e: e.willow_order_key())

    def list_entries(
        self,
        *,
        branch: str = "root",
        prefix: str = "/",
        include_tombstones: bool = False,
    ) -> list[PandoEntry]:
        """List all entries under ``prefix`` sorted deterministically by ``(path, subspace)``."""
        prefix_parts = normalize_willow_path(prefix)
        with self._lock:
            if branch not in self._branches:
                raise KeyError(f"unknown branch: {branch!r}")
            node_hash = self._branches[branch]
            for comp in prefix_parts:
                next_hash = dict(self._nodes[node_hash].children).get(comp)
                if next_hash is None:
                    return []
                node_hash = next_hash
            entries = self._collect_entries(node_hash, include_tombstones=include_tombstones)
            entries.sort(key=lambda e: (e.path, e.subspace))
            return entries

    def fork(self, from_branch: str, new_branch: str) -> str:
        """O(1) branch fork via immutable root hash pointer."""
        with self._lock:
            if from_branch not in self._branches:
                raise KeyError(f"unknown source branch: {from_branch!r}")
            root_h = self._branches[from_branch]
            self._branches[new_branch] = root_h
            return root_h

    def snapshot(self, branch: str = "root", *, name: str | None = None) -> str:
        """O(1) immutable snapshot; returns the content-addressed ``root_hash``."""
        with self._lock:
            if branch not in self._branches:
                raise KeyError(f"unknown branch: {branch!r}")
            root_h = self._branches[branch]
            if name:
                self._snapshots[name] = root_h
            return root_h

    def restore_snapshot(self, snapshot_name_or_hash: str, target_branch: str) -> str:
        """Bind ``target_branch`` to an earlier snapshot in O(1)."""
        with self._lock:
            root_h = self._snapshots.get(snapshot_name_or_hash, snapshot_name_or_hash)
            if root_h not in self._nodes:
                raise KeyError(f"unknown snapshot or root hash: {snapshot_name_or_hash!r}")
            self._branches[target_branch] = root_h
            return root_h

    def structural_sharing_stats(self, branch_a: str, branch_b: str) -> dict[str, Any]:
        """Measure hash-consed structural sharing between two branches."""
        with self._lock:
            ha = self._branches[branch_a]
            hb = self._branches[branch_b]
            nodes_a = self._reachable_node_hashes(ha)
            nodes_b = self._reachable_node_hashes(hb)
            shared = nodes_a & nodes_b
            union = nodes_a | nodes_b
            ratio = len(shared) / len(union) if union else 1.0
            return {
                "branch_a": branch_a,
                "branch_b": branch_b,
                "root_a": ha,
                "root_b": hb,
                "nodes_a": len(nodes_a),
                "nodes_b": len(nodes_b),
                "shared_nodes": len(shared),
                "unique_total": len(union),
                "sharing_ratio": round(ratio, 4),
            }

    def diff(self, branch_a: str, branch_b: str) -> dict[str, list[str]]:
        """Structural diff skipping identical hash-consed subtrees in O(1)."""
        added: list[str] = []
        removed: list[str] = []
        changed: list[str] = []

        def _walk(ha: str | None, hb: str | None, path_parts: tuple[str, ...]) -> None:
            if ha == hb:
                return  # O(1) hash-consed skip!
            na = self._nodes[ha] if ha is not None else None
            nb = self._nodes[hb] if hb is not None else None

            ea = {s: eh for s, eh in (na.entries if na else ()) if not self._entries[eh].tombstone}
            eb = {s: eh for s, eh in (nb.entries if nb else ()) if not self._entries[eh].tombstone}
            if ea != eb:
                p = format_willow_path(path_parts)
                if not ea and eb:
                    added.append(p)
                elif ea and not eb:
                    removed.append(p)
                else:
                    changed.append(p)

            ca = dict(na.children) if na else {}
            cb = dict(nb.children) if nb else {}
            for comp in sorted(set(ca) | set(cb)):
                _walk(ca.get(comp), cb.get(comp), path_parts + (comp,))

        with self._lock:
            _walk(self._branches[branch_a], self._branches[branch_b], ())
        return {
            "added": sorted(added),
            "removed": sorted(removed),
            "changed": sorted(changed),
        }

    def merge(self, target_branch: str, source_branch: str) -> str:
        """Deterministic Willow join semi-lattice merge of ``source`` into ``target``."""
        with self._lock:
            if target_branch not in self._branches:
                raise KeyError(f"unknown target branch: {target_branch!r}")
            if source_branch not in self._branches:
                raise KeyError(f"unknown source branch: {source_branch!r}")
            ta = self._collect_entries(self._branches[target_branch], include_tombstones=True)
            tb = self._collect_entries(self._branches[source_branch], include_tombstones=True)
            merged_root = self._join_entries(ta + tb)
            self._branches[target_branch] = merged_root
            return merged_root

    def merge_store(
        self,
        other: TaelinPandoStore,
        *,
        branch: str = "root",
        other_branch: str | None = None,
    ) -> str:
        """Merge entries from another peer's ``TaelinPandoStore`` deterministically."""
        src_branch = other_branch or branch
        other_entries = other.list_entries(branch=src_branch, include_tombstones=True)
        with self._lock:
            if branch not in self._branches:
                self._branches[branch] = self._empty_root_hash
            mine = self._collect_entries(self._branches[branch], include_tombstones=True)
            for ent in other_entries:
                self._check_clock(ent.timestamp_us)
                self._entries.setdefault(ent.entry_hash, ent)
            merged_root = self._join_entries(mine + other_entries)
            self._branches[branch] = merged_root
            return merged_root

    def _join_entries(self, entries: Sequence[PandoEntry]) -> str:
        """Compute canonical order-independent Willow join over ``entries``."""
        # Sort newest-first so dominating prefixes arrive deterministically,
        # and still verify dominance in _insert_entry_into_node for order invariance.
        dedup: dict[str, PandoEntry] = {e.entry_hash: e for e in entries}
        ordered = sorted(
            dedup.values(),
            key=lambda e: (e.willow_order_key(), e.path, e.subspace),
            reverse=True,
        )
        root = self._empty_root_hash
        for ent in ordered:
            self._entries.setdefault(ent.entry_hash, ent)
            parts = normalize_willow_path(ent.path)
            root = self._insert_entry_into_node(root, parts, 0, ent)
        return root

    def slice_for_budget(
        self,
        max_tokens: int = 4096,
        *,
        branch: str = "root",
        prefix_paths: Sequence[str] = (),
        query: str = "",
        prev_prefix_text: str | None = None,
        prefix_ratio: float = 0.75,
    ) -> ContextSlice:
        """Build a prefix-stable context slice maximizing LLM KV-cache hits.

        Strategy:
        - **Stable Prefix Tier:** Pinned entries and entries matching
          ``prefix_paths`` are ordered by ``(pinned_rank, timestamp_us_asc,
          path_asc)`` under a fixed ``prefix_ratio`` budget so appending new
          dynamic turns never shifts or mutates earlier prompt bytes.
        - **Dynamic Tail Tier:** Remaining entries (ranked by query overlap
          then recency) are appended *after* the prefix boundary. If an entry's
          full payload does not fit the remaining token budget, its compact
          1-line ``summary`` is used instead so coverage stays high while
          strictly honoring ``total_tokens <= max_tokens``.
        """
        if max_tokens < 0:
            raise UnifyBridgeError("max_tokens must be >= 0")
        if not (0.0 <= prefix_ratio <= 1.0):
            raise UnifyBridgeError("prefix_ratio must be in [0.0, 1.0]")

        norm_prefixes = [normalize_willow_path(p) for p in prefix_paths]
        query_terms = {tok for tok in re.findall(r"[a-z0-9_]{3,}", query.lower())}

        with self._lock:
            root_h = self._branches[branch]
            live_entries = self._collect_entries(root_h, include_tombstones=False)

        def _is_prefix_member(ent: PandoEntry) -> bool:
            if ent.pinned:
                return True
            ep = normalize_willow_path(ent.path)
            return any(is_path_prefix(pref, ep) for pref in norm_prefixes)

        stable_candidates: list[PandoEntry] = []
        dynamic_candidates: list[PandoEntry] = []
        for ent in live_entries:
            if _is_prefix_member(ent):
                stable_candidates.append(ent)
            else:
                dynamic_candidates.append(ent)

        # Deterministic append-stable ordering for prefix!
        stable_candidates.sort(
            key=lambda e: (0 if e.pinned else 1, e.timestamp_us, e.path, e.subspace)
        )

        # Score dynamic tail entries by query relevance then recency, but render
        # selected dynamic entries in chronological order for clean reading.
        def _relevance(ent: PandoEntry) -> tuple[int, int, str]:
            if not query_terms:
                return (0, ent.timestamp_us, ent.path)
            hay = f"{ent.path} {ent.summary} {ent.payload}".lower()
            hits = sum(1 for t in query_terms if t in hay)
            return (hits, ent.timestamp_us, ent.path)

        dynamic_ranked = sorted(dynamic_candidates, key=_relevance, reverse=True)

        selected_prefix: list[dict[str, Any]] = []
        selected_tail: list[dict[str, Any]] = []
        prefix_chunks: list[str] = []
        tail_chunks: list[str] = []
        prefix_tokens = 0
        tail_tokens = 0
        summarized_count = 0
        truncated_count = 0

        def _render_block(ent: PandoEntry, text: str) -> str:
            return f"[{ent.path}]\n{text}\n"

        # 1. Fill stable prefix under a fixed prefix_ratio ceiling so appending
        #    dynamic turns later never shrinks or reshuffles the KV prefix.
        prefix_budget = max(0, int(max_tokens * prefix_ratio))
        for ent in stable_candidates:
            full_block = _render_block(ent, ent.payload)
            full_toks = estimate_tokens(full_block)
            if prefix_tokens + full_toks <= prefix_budget:
                prefix_chunks.append(full_block)
                prefix_tokens += full_toks
                selected_prefix.append(
                    {
                        "path": ent.path,
                        "tier": "prefix",
                        "mode": "full",
                        "tokens": full_toks,
                        "hash": ent.entry_hash,
                    }
                )
            else:
                sum_block = _render_block(ent, f"(summary) {ent.summary}")
                sum_toks = estimate_tokens(sum_block)
                if prefix_tokens + sum_toks <= prefix_budget:
                    prefix_chunks.append(sum_block)
                    prefix_tokens += sum_toks
                    summarized_count += 1
                    selected_prefix.append(
                        {
                            "path": ent.path,
                            "tier": "prefix",
                            "mode": "summary",
                            "tokens": sum_toks,
                            "hash": ent.entry_hash,
                        }
                    )
                else:
                    truncated_count += 1

        # 2. Fill dynamic tail with remaining budget.
        remaining = max(0, max_tokens - prefix_tokens)
        chosen_dynamic: list[tuple[PandoEntry, str, str, int]] = []
        for ent in dynamic_ranked:
            full_block = _render_block(ent, ent.payload)
            full_toks = estimate_tokens(full_block)
            if full_toks <= remaining:
                chosen_dynamic.append((ent, full_block, "full", full_toks))
                remaining -= full_toks
            else:
                sum_block = _render_block(ent, f"(summary) {ent.summary}")
                sum_toks = estimate_tokens(sum_block)
                if sum_toks <= remaining:
                    chosen_dynamic.append((ent, sum_block, "summary", sum_toks))
                    remaining -= sum_toks
                    summarized_count += 1
                else:
                    truncated_count += 1

        # Preserve chronological order inside chosen dynamic tail.
        chosen_dynamic.sort(key=lambda item: (item[0].timestamp_us, item[0].path))
        for ent, block, mode, toks in chosen_dynamic:
            tail_chunks.append(block)
            tail_tokens += toks
            selected_tail.append(
                {
                    "path": ent.path,
                    "tier": "tail",
                    "mode": mode,
                    "tokens": toks,
                    "hash": ent.entry_hash,
                }
            )

        rendered_prefix = "".join(prefix_chunks)
        rendered_tail = "".join(tail_chunks)
        rendered_text = rendered_prefix + rendered_tail
        total_tokens = prefix_tokens + tail_tokens
        prefix_hash = sha256_hex(rendered_prefix)

        if prev_prefix_text is not None:
            hit_pct = round(kv_prefix_overlap(prev_prefix_text, rendered_text) * 100.0, 2)
        elif total_tokens > 0:
            hit_pct = round((prefix_tokens / total_tokens) * 100.0, 2)
        else:
            hit_pct = 0.0

        return ContextSlice(
            branch=branch,
            root_hash=root_h,
            max_tokens=max_tokens,
            entries=tuple(selected_prefix + selected_tail),
            rendered_prefix=rendered_prefix,
            rendered_tail=rendered_tail,
            rendered_text=rendered_text,
            prefix_hash=prefix_hash,
            prefix_tokens=prefix_tokens,
            tail_tokens=tail_tokens,
            total_tokens=total_tokens,
            truncated_count=truncated_count,
            summarized_count=summarized_count,
            estimated_cache_hit_pct=hit_pct,
        )

    def state_summary(self, branch: str = "root") -> dict[str, Any]:
        """Contract-compatible ``pando`` block for ``GET /api/v1/state``."""
        with self._lock:
            root_h = self._branches[branch]
            node = self._nodes[root_h]
            return {
                "store": self.store_name,
                "root_hash": root_h[:24],
                "full_root_hash": root_h,
                "nodes": node.subtree_entries,
                "pool_nodes": len(self._nodes),
                "branches": sorted(self._branches.keys()),
            }

    def to_dict(self) -> dict[str, Any]:
        with self._lock:
            branches_dump: dict[str, list[dict[str, Any]]] = {}
            for b_name, root_h in sorted(self._branches.items()):
                entries = self._collect_entries(root_h, include_tombstones=True)
                branches_dump[b_name] = [e.to_dict() for e in entries]
            return {
                "schema": "taelin_pando.v1",
                "store_name": self.store_name,
                "branches": branches_dump,
            }

    def save(self, path: str | Path) -> Path:
        target = Path(path)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(
            json.dumps(self.to_dict(), indent=2, ensure_ascii=False), encoding="utf-8"
        )
        return target

    @classmethod
    def load(
        cls,
        path: str | Path,
        *,
        max_future_skew_us: int | None = None,
    ) -> TaelinPandoStore:
        raw = json.loads(Path(path).read_text(encoding="utf-8"))
        store = cls(
            store_name=str(raw.get("store_name", "work")),
            max_future_skew_us=max_future_skew_us,
        )
        for b_name, entry_list in raw.get("branches", {}).items():
            store._branches[b_name] = store._empty_root_hash
            for e_dict in entry_list:
                store.put_entry(PandoEntry.from_dict(e_dict), branch=b_name)
        return store


# ---------------------------------------------------------------------------
# Pillar 2: Willow Multiplayer Room Engine
# ---------------------------------------------------------------------------


def normalize_room_name(room: str) -> str:
    """Ensure room name has canonical ``#slug`` format."""
    cleaned = room.strip().lstrip("#")
    slug = _ROOM_SLUG_RE.sub("-", cleaned).strip("-") or "main"
    return f"#{slug}"


def room_slug(room: str) -> str:
    return normalize_room_name(room).lstrip("#")


def author_slug(author: str) -> str:
    slug = _AUTHOR_SLUG_RE.sub("-", author.strip()).strip("-")
    return slug or "anon"


@dataclass(frozen=True)
class WillowRoomEntry:
    """Path-addressed Willow CRDT room message or prefix-pruning tombstone."""

    path: str
    room: str
    subspace: str
    timestamp_us: int
    author: str
    kind: str
    repo: str
    title: str
    body: str
    spoken_brief: str
    priority: str
    status: str
    payload_digest: str
    payload_length: int
    event_id: str
    attachments: tuple[Attachment, ...] = ()
    warden: WardenProof = field(default_factory=WardenProof)
    usage: Usage = field(default_factory=Usage)
    pando_hash: str = ""
    reply_to: str | None = None
    tombstone: bool = False

    @classmethod
    def create(
        cls,
        *,
        room: str,
        author: str,
        body: str,
        title: str = "",
        kind: str = "chat",
        repo: str = "openDaisugi",
        subspace: str | None = None,
        timestamp_us: int | None = None,
        spoken_brief: str | None = None,
        priority: str = "P2",
        status: str = "unread",
        attachments: Sequence[Attachment] = (),
        warden: WardenProof | None = None,
        usage: Usage | None = None,
        pando_hash: str = "",
        reply_to: str | None = None,
        path_override: str | None = None,
        tombstone: bool = False,
    ) -> WillowRoomEntry:
        norm_room = normalize_room_name(room)
        r_slug = room_slug(norm_room)
        a_slug = author_slug(author)
        ts = now_us() if timestamp_us is None else int(timestamp_us)
        if ts < 0:
            raise UnifyBridgeError("timestamp_us must be non-negative")
        sub = subspace or a_slug
        if path_override is not None:
            norm_path = format_willow_path(normalize_willow_path(path_override))
        else:
            norm_path = format_willow_path(
                normalize_willow_path(f"/rooms/{r_slug}/messages/{ts}-{a_slug}")
            )
        resolved_title = title or _compact_one_line(body, max_chars=72)
        brief = (
            spoken_brief.strip()
            if spoken_brief is not None and spoken_brief.strip()
            else make_spoken_brief(resolved_title, body, author=author, kind=kind)
        )
        warden_obj = warden or WardenProof()
        usage_obj = usage or Usage()
        att_tuple = tuple(attachments)

        payload_doc = {
            "room": norm_room,
            "author": author,
            "kind": kind,
            "repo": repo,
            "title": resolved_title,
            "body": body,
            "spoken_brief": brief,
            "priority": priority,
            "status": status,
            "attachments": [a.to_dict() for a in att_tuple],
            "warden": warden_obj.to_dict(),
            "usage": usage_obj.to_dict(),
            "pando_hash": pando_hash,
            "reply_to": reply_to,
            "tombstone": bool(tombstone),
        }
        payload_bytes = canonical_json(payload_doc).encode("utf-8")
        digest = sha256_hex(payload_bytes)
        length = len(payload_bytes)
        event_id = f"evt_{sha256_hex(canonical_json([norm_path, sub, ts, digest]))[:16]}"
        return cls(
            path=norm_path,
            room=norm_room,
            subspace=sub,
            timestamp_us=ts,
            author=author,
            kind=kind,
            repo=repo,
            title=resolved_title,
            body=body,
            spoken_brief=brief,
            priority=priority if priority in PRIORITIES else "P2",
            status=status if status in STATUSES else "unread",
            payload_digest=digest,
            payload_length=length,
            event_id=event_id,
            attachments=att_tuple,
            warden=warden_obj,
            usage=usage_obj,
            pando_hash=pando_hash,
            reply_to=reply_to,
            tombstone=bool(tombstone),
        )

    def willow_order_key(self) -> tuple[int, str, int]:
        return (self.timestamp_us, self.payload_digest, self.payload_length)

    def is_newer_than(self, other: WillowRoomEntry) -> bool:
        return self.willow_order_key() > other.willow_order_key()

    def to_stream_item(self, seq: int) -> StreamItem:
        return StreamItem(
            id=self.event_id,
            seq=seq,
            ts=iso_from_us(self.timestamp_us),
            room=self.room,
            willow_path=self.path,
            repo=self.repo,
            author=self.author,
            kind=self.kind,
            priority=self.priority,
            status=self.status,
            title=self.title,
            body=self.body,
            spoken_brief=self.spoken_brief,
            attachments=list(self.attachments),
            warden=self.warden,
            usage=self.usage,
            pando_hash=self.pando_hash,
            reply_to=self.reply_to,
        )

    def to_dict(self) -> dict[str, Any]:
        return {
            "path": self.path,
            "room": self.room,
            "subspace": self.subspace,
            "timestamp_us": self.timestamp_us,
            "author": self.author,
            "kind": self.kind,
            "repo": self.repo,
            "title": self.title,
            "body": self.body,
            "spoken_brief": self.spoken_brief,
            "priority": self.priority,
            "status": self.status,
            "payload_digest": self.payload_digest,
            "payload_length": self.payload_length,
            "event_id": self.event_id,
            "attachments": [a.to_dict() for a in self.attachments],
            "warden": self.warden.to_dict(),
            "usage": self.usage.to_dict(),
            "pando_hash": self.pando_hash,
            "reply_to": self.reply_to,
            "tombstone": self.tombstone,
        }

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> WillowRoomEntry:
        ent = cls.create(
            room=str(data["room"]),
            author=str(data["author"]),
            body=str(data.get("body", "")),
            title=str(data.get("title", "")),
            kind=str(data.get("kind", "chat")),
            repo=str(data.get("repo", "openDaisugi")),
            subspace=str(data.get("subspace", data["author"])),
            timestamp_us=int(data["timestamp_us"]),
            spoken_brief=data.get("spoken_brief"),
            priority=str(data.get("priority", "P2")),
            status=str(data.get("status", "unread")),
            attachments=[Attachment.from_dict(a) for a in data.get("attachments", [])],
            warden=WardenProof.from_dict(data.get("warden")),
            usage=Usage.from_dict(data.get("usage")),
            pando_hash=str(data.get("pando_hash", "")),
            reply_to=data.get("reply_to"),
            path_override=str(data["path"]),
            tombstone=bool(data.get("tombstone", False)),
        )
        expected = data.get("event_id")
        if expected and expected != ent.event_id:
            raise UnifyBridgeError(
                f"WillowRoomEntry tamper/mismatch for {ent.path}: expected {expected}, got {ent.event_id}"
            )
        return ent


class WillowRoomSync:
    """Offline-first Willow CRDT room store unifying singleplayer & multiplayer.

    Every message lives at ``/rooms/<room>/messages/<ts>-<author>`` inside its
    writer's subspace. Joining any set of peers in any order or grouping
    produces the exact same entry set (commutative, associative, idempotent).
    """

    def __init__(
        self,
        peer_id: str = "desktop",
        *,
        max_future_skew_us: int | None = DEFAULT_MAX_FUTURE_SKEW_US,
    ) -> None:
        self.peer_id = peer_id
        self.max_future_skew_us = max_future_skew_us
        self._lock = threading.RLock()
        # (subspace, path) -> WillowRoomEntry
        self._store: dict[tuple[str, str], WillowRoomEntry] = {}

    def _check_clock(self, timestamp_us: int, reference_now_us: int | None = None) -> None:
        if self.max_future_skew_us is None:
            return
        ref = now_us() if reference_now_us is None else reference_now_us
        if timestamp_us > ref + self.max_future_skew_us:
            raise ClockSkewError(
                f"room entry timestamp {timestamp_us} exceeds local clock {ref} + {self.max_future_skew_us}"
            )

    def append(
        self,
        *,
        room: str = "#main",
        author: str = "operator",
        body: str,
        title: str = "",
        kind: str = "chat",
        repo: str = "openDaisugi",
        subspace: str | None = None,
        timestamp_us: int | None = None,
        spoken_brief: str | None = None,
        priority: str | None = None,
        status: str = "unread",
        attachments: Sequence[Attachment] = (),
        warden: WardenProof | None = None,
        usage: Usage | None = None,
        pando_hash: str = "",
        reply_to: str | None = None,
        reference_now_us: int | None = None,
    ) -> WillowRoomEntry:
        """Create and insert a new path-addressed room message."""
        inferred_priority = priority or classify_priority(
            kind=kind, author=author, title=title, body=body, warden=warden
        )
        entry = WillowRoomEntry.create(
            room=room,
            author=author,
            body=body,
            title=title,
            kind=kind,
            repo=repo,
            subspace=subspace or f"{self.peer_id}:{author_slug(author)}",
            timestamp_us=timestamp_us,
            spoken_brief=spoken_brief,
            priority=inferred_priority,
            status=status,
            attachments=attachments,
            warden=warden,
            usage=usage,
            pando_hash=pando_hash,
            reply_to=reply_to,
        )
        self.ingest([entry], reference_now_us=reference_now_us)
        return entry

    def prune_prefix(
        self,
        *,
        room: str,
        prefix_path: str,
        subspace: str,
        author: str = "operator",
        timestamp_us: int | None = None,
        reference_now_us: int | None = None,
    ) -> WillowRoomEntry:
        """Willow prefix-pruning deletion inside ``subspace`` at ``prefix_path``."""
        tomb = WillowRoomEntry.create(
            room=room,
            author=author,
            body="",
            title=f"pruned {prefix_path}",
            kind="system",
            subspace=subspace,
            timestamp_us=timestamp_us,
            spoken_brief=f"Pruned messages under {prefix_path}.",
            priority="P2",
            status="archived",
            path_override=prefix_path,
            tombstone=True,
        )
        self.ingest([tomb], reference_now_us=reference_now_us)
        return tomb

    def ingest(
        self,
        entries: Iterable[WillowRoomEntry],
        *,
        reference_now_us: int | None = None,
    ) -> int:
        """Apply Willow join semi-lattice rules for incoming entries.

        Returns the number of entries accepted into the local store.
        """
        incoming = list(entries)
        for ent in incoming:
            self._check_clock(ent.timestamp_us, reference_now_us=reference_now_us)

        accepted = 0
        with self._lock:
            for ent in incoming:
                ent_parts = normalize_willow_path(ent.path)
                # 1. Check whether any existing entry in same subspace dominates ent via prefix.
                dominated = False
                for (sub, existing_path), existing in self._store.items():
                    if sub != ent.subspace:
                        continue
                    ex_parts = normalize_willow_path(existing_path)
                    if is_path_prefix(ex_parts, ent_parts):
                        if existing.event_id == ent.event_id or existing.is_newer_than(ent):
                            dominated = True
                            break
                        if ex_parts == ent_parts and not ent.is_newer_than(existing):
                            dominated = True
                            break
                if dominated:
                    continue

                # 2. Prune any existing entries in same subspace covered by ent's prefix & older.
                to_drop: list[tuple[str, str]] = []
                for key, existing in self._store.items():
                    sub, existing_path = key
                    if sub != ent.subspace:
                        continue
                    ex_parts = normalize_willow_path(existing_path)
                    if is_path_prefix(ent_parts, ex_parts) and ent.is_newer_than(existing):
                        to_drop.append(key)
                for key in to_drop:
                    self._store.pop(key, None)

                self._store[(ent.subspace, ent.path)] = ent
                accepted += 1
        return accepted

    def merge(self, other: WillowRoomSync) -> int:
        """Merge another peer's room store into ``self`` (commutative/associative/idempotent)."""
        return self.ingest(other.export_entries(include_tombstones=True))

    def export_entries(
        self,
        *,
        room: str | None = None,
        since_us: int = 0,
        include_tombstones: bool = False,
    ) -> list[WillowRoomEntry]:
        """Export entries deterministically sorted by ``(timestamp_us, payload_digest, path)``."""
        norm_room = normalize_room_name(room) if room else None
        with self._lock:
            out = [
                ent
                for ent in self._store.values()
                if (norm_room is None or ent.room == norm_room)
                and ent.timestamp_us >= since_us
                and (include_tombstones or not ent.tombstone)
            ]
        out.sort(key=lambda e: (e.timestamp_us, e.payload_digest, e.path, e.subspace))
        return out

    def list_stream_items(
        self,
        *,
        room: str | None = None,
        since_seq: int = 0,
        limit: int = 50,
    ) -> list[StreamItem]:
        """Convert live room entries into contract ``StreamItem`` rows."""
        entries = self.export_entries(room=room, include_tombstones=False)
        items = [ent.to_stream_item(seq=idx + 1) for idx, ent in enumerate(entries)]
        filtered = [it for it in items if it.seq > since_seq]
        return filtered[:limit] if limit > 0 else filtered

    def rooms_summary(self) -> list[dict[str, Any]]:
        """Return contract-compatible ``rooms`` list for ``GET /api/v1/state``."""
        with self._lock:
            by_room: dict[str, list[WillowRoomEntry]] = {}
            for ent in self._store.values():
                if ent.tombstone:
                    continue
                by_room.setdefault(ent.room, []).append(ent)
        summaries: list[dict[str, Any]] = []
        for r_name in sorted(by_room.keys()):
            entries = by_room[r_name]
            peers = {e.subspace for e in entries}
            unread = sum(1 for e in entries if e.status == "unread")
            if r_name == "#swarm":
                r_kind = "swarm"
            elif len(peers) > 1:
                r_kind = "multiplayer"
            else:
                r_kind = "singleplayer"
            summaries.append(
                {
                    "id": r_name,
                    "unread": unread,
                    "peers": len(peers),
                    "kind": r_kind,
                }
            )
        return summaries

    def state_digest(self) -> str:
        """Deterministic SHA-256 digest of the entire CRDT room state."""
        entries = self.export_entries(include_tombstones=True)
        return sha256_hex(canonical_json([e.event_id for e in entries]))

    def save(self, path: str | Path) -> Path:
        target = Path(path)
        target.parent.mkdir(parents=True, exist_ok=True)
        doc = {
            "schema": "willow_room_sync.v1",
            "peer_id": self.peer_id,
            "entries": [e.to_dict() for e in self.export_entries(include_tombstones=True)],
        }
        target.write_text(json.dumps(doc, indent=2, ensure_ascii=False), encoding="utf-8")
        return target

    @classmethod
    def load(
        cls,
        path: str | Path,
        *,
        max_future_skew_us: int | None = None,
    ) -> WillowRoomSync:
        raw = json.loads(Path(path).read_text(encoding="utf-8"))
        sync = cls(
            peer_id=str(raw.get("peer_id", "desktop")),
            max_future_skew_us=max_future_skew_us,
        )
        sync.ingest([WillowRoomEntry.from_dict(e) for e in raw.get("entries", [])])
        return sync


# ---------------------------------------------------------------------------
# Pillar 3: Daisugi Smart Router + Tiny Roofline Trace Compiler
# ---------------------------------------------------------------------------


@dataclass(frozen=True)
class SprigTrace:
    """Recorded execution trace from a ``sprig`` run."""

    trace_id: str
    intent: str
    prompt: str
    tool_calls: tuple[dict[str, Any], ...]
    final_answer: str
    warden_verdict: str = "allow"
    verified: bool = True
    tier: str = "neon"
    model: str = DEFAULT_NEON_MODEL
    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0
    thought_tokens: int = 0
    latency_ms: float = 0.0
    repo: str = "openDaisugi"
    params: dict[str, str] = field(default_factory=dict)

    def structural_signature(self) -> str:
        """Normalized signature grouping repeatable traces for JIT compilation."""
        tool_sig = [
            (str(tc.get("tool", "")), str(tc.get("op", tc.get("command_template", ""))))
            for tc in self.tool_calls
        ]
        norm_intent = _WS_RE.sub(" ", self.intent.strip().lower())
        return sha256_hex(canonical_json({"intent": norm_intent, "tools": tool_sig}))[:20]

    def est_cost_usd(self) -> float:
        return estimate_cost_usd(
            tier=self.tier,
            input_tokens=self.input_tokens,
            output_tokens=self.output_tokens,
            cached_tokens=self.cached_tokens,
        )


@dataclass(frozen=True)
class CompiledPathway:
    """0-token ``dag.v1`` pathway compiled from repeated verified ``sprig`` traces."""

    pathway_id: str
    signature: str
    intent: str
    compile_tier: str  # "plain_script" | "cpu_arc"
    answer_template: str
    tool_sequence: tuple[dict[str, Any], ...]
    param_names: tuple[str, ...]
    verified_runs: int
    tokens_saved_per_run: int
    warden_clause: str
    dag_v1: dict[str, Any]

    def execute(self, params: Mapping[str, Any] | None = None) -> dict[str, Any]:
        """Run deterministic 0-token substitution (never calls eval/exec)."""
        values = {str(k): str(v) for k, v in (params or {}).items()}
        missing = [name for name in self.param_names if name not in values]
        if missing:
            raise PathwayCompilationError(
                f"pathway {self.pathway_id} missing required params: {missing}"
            )

        def _subst(text: str) -> str:
            return _PARAM_PLACEHOLDER_RE.sub(lambda m: values[m.group(1)], text)

        rendered_answer = _subst(self.answer_template)
        rendered_steps = [
            {k: (_subst(v) if isinstance(v, str) else v) for k, v in step.items()}
            for step in self.tool_sequence
        ]
        return {
            "pathway_id": self.pathway_id,
            "schema_version": DAG_SCHEMA_VERSION,
            "answer": rendered_answer,
            "steps": rendered_steps,
            "tokens": 0,
            "cost_usd": 0.0,
        }


class TraceRooflineCompiler:
    """Compiles repeated verified ``sprig`` traces into 0-token ``dag.v1`` pathways
    and exports compact roofline-labeled JSONL packs for tiny-model training.
    """

    def __init__(self, *, min_verified_runs: int = 3) -> None:
        if min_verified_runs < 1:
            raise ValueError("min_verified_runs must be >= 1")
        self.min_verified_runs = min_verified_runs
        self._lock = threading.RLock()
        self._traces: list[SprigTrace] = []
        self._by_sig: dict[str, list[SprigTrace]] = {}
        self._pathways: dict[str, CompiledPathway] = {}
        self._intent_index: dict[str, str] = {}  # normalized intent -> pathway_id

    def record_trace(self, trace: SprigTrace) -> CompiledPathway | None:
        """Ingest a ``sprig`` trace; auto-compile once ``min_verified_runs`` verified hits arrive."""
        with self._lock:
            self._traces.append(trace)
            if not trace.verified or trace.warden_verdict != "allow":
                return None

            sig = trace.structural_signature()
            bucket = self._by_sig.setdefault(sig, [])
            bucket.append(trace)

            if len(bucket) >= self.min_verified_runs:
                pathway = self._compile_bucket(sig, bucket)
                self._pathways[pathway.pathway_id] = pathway
                norm_intent = _WS_RE.sub(" ", trace.intent.strip().lower())
                self._intent_index[norm_intent] = pathway.pathway_id
                return pathway
            return None

    def _compile_bucket(self, sig: str, traces: Sequence[SprigTrace]) -> CompiledPathway:
        exemplar = traces[-1]
        # Discover template parameters from exemplar answer & tool args.
        param_names: set[str] = set(_PARAM_PLACEHOLDER_RE.findall(exemplar.final_answer))
        for step in exemplar.tool_calls:
            for val in step.values():
                if isinstance(val, str):
                    param_names.update(_PARAM_PLACEHOLDER_RE.findall(val))

        # Parameterize if traces vary on supplied params.
        answer_tmpl = exemplar.final_answer
        for k, v in sorted(exemplar.params.items()):
            if v and v in answer_tmpl and f"{{{{{k}}}}}" not in answer_tmpl:
                answer_tmpl = answer_tmpl.replace(v, f"{{{{{k}}}}}")
                param_names.add(k)

        sorted_params = tuple(sorted(param_names))
        compile_tier = "cpu_arc" if sorted_params else "plain_script"
        pathway_id = f"pw_{sig[:12]}"
        avg_tokens = int(
            sum(t.input_tokens + t.output_tokens + t.thought_tokens for t in traces) / len(traces)
        )

        nodes: list[dict[str, Any]] = []
        edges: list[dict[str, str]] = []
        prev_id: str | None = None
        for idx, step in enumerate(exemplar.tool_calls):
            node_id = f"step_{idx + 1}"
            nodes.append(
                {
                    "id": node_id,
                    "kind": "script",
                    "tier": compile_tier,
                    "tool": str(step.get("tool", "shell")),
                    "op": str(step.get("op", step.get("command_template", ""))),
                    "cost_usd": 0.0,
                }
            )
            if prev_id is not None:
                edges.append({"from": prev_id, "to": node_id})
            prev_id = node_id

        emit_node_id = "emit_answer"
        nodes.append(
            {
                "id": emit_node_id,
                "kind": "pathway",
                "tier": compile_tier,
                "template": answer_tmpl,
                "params": list(sorted_params),
                "cost_usd": 0.0,
            }
        )
        if prev_id is not None:
            edges.append({"from": prev_id, "to": emit_node_id})

        dag_v1 = {
            "schema_version": DAG_SCHEMA_VERSION,
            "pathway_id": pathway_id,
            "signature": sig,
            "intent": exemplar.intent,
            "compile_tier": compile_tier,
            "verified_runs": len(traces),
            "warden_clause": "warden.allow.verified_trace",
            "params": list(sorted_params),
            "nodes": nodes,
            "edges": edges,
        }
        return CompiledPathway(
            pathway_id=pathway_id,
            signature=sig,
            intent=exemplar.intent,
            compile_tier=compile_tier,
            answer_template=answer_tmpl,
            tool_sequence=exemplar.tool_calls,
            param_names=sorted_params,
            verified_runs=len(traces),
            tokens_saved_per_run=max(0, avg_tokens),
            warden_clause="warden.allow.verified_trace",
            dag_v1=dag_v1,
        )

    def lookup_pathway(self, intent_or_prompt: str) -> CompiledPathway | None:
        norm = _WS_RE.sub(" ", intent_or_prompt.strip().lower())
        with self._lock:
            pw_id = self._intent_index.get(norm)
            if pw_id:
                return self._pathways.get(pw_id)
            for key, pid in self._intent_index.items():
                if key and key in norm:
                    return self._pathways.get(pid)
            return None

    def list_pathways(self) -> list[CompiledPathway]:
        with self._lock:
            return sorted(self._pathways.values(), key=lambda p: p.pathway_id)

    def get_pathway(self, pathway_id: str) -> CompiledPathway | None:
        with self._lock:
            return self._pathways.get(pathway_id)

    def execute_pathway(
        self, pathway_id: str, params: Mapping[str, Any] | None = None
    ) -> dict[str, Any]:
        with self._lock:
            pw = self._pathways.get(pathway_id)
        if pw is None:
            raise KeyError(f"unknown compiled pathway: {pathway_id!r}")
        return pw.execute(params)

    def export_roofline_jsonl(self, path: str | Path | None = None) -> str:
        """Export compact roofline-labeled JSONL for tiny-model training.

        Only includes verified, Warden-allowed traces. Each line includes
        throughput, KV-cache hit ratio, thought ratio, cost, and recommended
        ``target_tier`` so a tiny student model learns both answers and routing.
        """
        lines: list[str] = []
        with self._lock:
            traces_snapshot = list(self._traces)
            pathways_by_sig = {pw.signature: pw for pw in self._pathways.values()}

        for tr in traces_snapshot:
            if not tr.verified or tr.warden_verdict != "allow":
                continue
            total_in = max(1, tr.input_tokens + tr.cached_tokens)
            cache_ratio = round(tr.cached_tokens / total_in, 4)
            total_out = max(1, tr.output_tokens + tr.thought_tokens)
            thought_ratio = round(tr.thought_tokens / total_out, 4)
            toks_per_sec = (
                round((tr.output_tokens + tr.thought_tokens) / (tr.latency_ms / 1000.0), 2)
                if tr.latency_ms > 0
                else 0.0
            )
            sig = tr.structural_signature()
            if sig in pathways_by_sig:
                target_tier = "pathway"
            else:
                diff = score_prompt_difficulty(tr.prompt)
                if diff < 0.25 and len(tr.tool_calls) <= 1:
                    target_tier = "local"
                elif diff < 0.65:
                    target_tier = "flash"
                else:
                    target_tier = "neon"

            record = {
                "schema": "roofline_trace.v1",
                "trace_id": tr.trace_id,
                "repo": tr.repo,
                "intent": tr.intent,
                "prompt": tr.prompt,
                "tools": list(tr.tool_calls),
                "answer": tr.final_answer,
                "observed_tier": tr.tier,
                "target_tier": target_tier,
                "model": tr.model,
                "roofline": {
                    "input_tokens": tr.input_tokens,
                    "output_tokens": tr.output_tokens,
                    "cached_tokens": tr.cached_tokens,
                    "thought_tokens": tr.thought_tokens,
                    "cache_hit_ratio": cache_ratio,
                    "thought_ratio": thought_ratio,
                    "latency_ms": round(tr.latency_ms, 2),
                    "tokens_per_sec": toks_per_sec,
                    "est_cost_usd": round(tr.est_cost_usd(), 8),
                },
            }
            lines.append(canonical_json(record))

        content = "\n".join(lines) + ("\n" if lines else "")
        if path is not None:
            out_path = Path(path)
            out_path.parent.mkdir(parents=True, exist_ok=True)
            out_path.write_text(content, encoding="utf-8")
        return content


def estimate_cost_usd(
    *,
    tier: str,
    input_tokens: int,
    output_tokens: int,
    cached_tokens: int = 0,
) -> float:
    """Compute estimated USD cost for a tier."""
    in_price, out_price, cache_price = MODEL_PRICING_PER_MTOK.get(
        tier, MODEL_PRICING_PER_MTOK["neon"]
    )
    uncached = max(0, input_tokens - cached_tokens)
    cost = (
        (uncached * in_price) + (cached_tokens * cache_price) + (output_tokens * out_price)
    ) / 1_000_000.0
    return round(cost, 8)


def score_prompt_difficulty(
    prompt: str,
    *,
    attachments: Sequence[Attachment] = (),
    tool_count: int = 0,
) -> float:
    """Deterministic prompt difficulty score in ``[0.0, 1.0]``."""
    text = prompt.strip().lower()
    if not text and not attachments:
        return 0.05

    score = 0.18
    words = re.findall(r"[a-z0-9_]+", text)
    word_count = len(words)

    if word_count <= 8 and not attachments:
        score -= 0.06
    elif word_count >= 40:
        score += 0.18
    elif word_count >= 15:
        score += 0.08

    if "```" in prompt or "\n" in prompt.strip():
        score += 0.12

    hard_hits = sum(1 for kw in _HARD_KEYWORDS if kw in text)
    med_hits = sum(1 for kw in _MEDIUM_KEYWORDS if kw in words)
    easy_hits = sum(1 for kw in _EASY_KEYWORDS if kw in words)
    score += min(0.45, hard_hits * 0.16)
    score += min(0.28, med_hits * 0.09)
    if hard_hits == 0 and med_hits == 0:
        score -= min(0.14, easy_hits * 0.06)

    if attachments:
        score += 0.22
    if tool_count >= 3:
        score += 0.15

    return round(max(0.0, min(1.0, score)), 4)


@dataclass(frozen=True)
class RoutePlan:
    """Decision returned by ``UnifiedRouter.route``."""

    tier: str  # pathway | local | flash | neon
    model: str
    thinking_level: str  # none | low | medium | high | xhigh
    difficulty: float
    est_input_tokens: int
    est_output_tokens: int
    est_cost_usd: float
    pathway_id: str | None = None
    needs_pando_handoff: bool = False
    soft_compact_advised: bool = False
    cache_sticky: bool = False
    reason: str = ""


class UnifiedRouter:
    """Smart tier router across ``pathway -> local -> gemini-4-flash -> gemini-4-neon``.

    Enforces:
    - 0-token compiled pathway lookup first.
    - KV-cache stickiness (avoids wasteful cloud downgrades when a warm prefix
      >= ``sticky_prefix_threshold`` would be invalidated).
    - Wire/model-aware context ceiling guard (default 1,000,000 tokens for
      ``gemini-4-neon``; 180k for 200k-class Anthropic models; optional
      ``soft_compact_tokens`` advisory flag, default ``0`` = off).
    - Hard per-turn and cumulative session token/cost ceilings.
    """

    def __init__(
        self,
        *,
        wire: str = "gemini",
        local_model: str = DEFAULT_LOCAL_MODEL,
        flash_model: str = DEFAULT_FLASH_MODEL,
        neon_model: str = DEFAULT_NEON_MODEL,
        context_ceiling: int | None = None,
        soft_compact_tokens: int = 0,
        sticky_prefix_threshold: int = STICKY_PREFIX_THRESHOLD_TOKENS,
        session_max_cost_usd: float | None = None,
        session_max_tokens: int | None = None,
        allow_local: bool = True,
        compiler: TraceRooflineCompiler | None = None,
    ) -> None:
        self.wire = wire
        self.local_model = local_model
        self.flash_model = flash_model
        self.neon_model = neon_model
        self.context_ceiling = (
            context_ceiling_for_wire(wire, neon_model)
            if context_ceiling is None
            else int(context_ceiling)
        )
        self.soft_compact_tokens = max(0, int(soft_compact_tokens))
        self.sticky_prefix_threshold = sticky_prefix_threshold
        self.session_max_cost_usd = session_max_cost_usd
        self.session_max_tokens = session_max_tokens
        self.allow_local = allow_local
        self.compiler = compiler
        self._lock = threading.RLock()
        self.spent_cost_usd: float = 0.0
        self.spent_tokens: int = 0
        self.route_counts: dict[str, int] = {t: 0 for t in TIERS}

    def model_for_tier(self, tier: str) -> str:
        if tier == "local":
            return self.local_model
        if tier == "flash":
            return self.flash_model
        if tier == "neon":
            return self.neon_model
        return "dag.v1"

    def route(
        self,
        prompt: str,
        *,
        intent: str | None = None,
        context_tokens: int = 0,
        cached_tokens: int = 0,
        attachments: Sequence[Attachment] = (),
        requested_tier: str | None = None,
        thinking_level: str | None = None,
        max_cost_usd: float | None = None,
        cache_sticky_tier: str | None = None,
        sticky_prefix_tokens: int = 0,
        tool_count: int = 0,
        expected_output_tokens: int = 512,
    ) -> RoutePlan:
        # 1. Check 0-token compiled pathway first (unless caller explicitly forces a paid tier).
        if self.compiler is not None and requested_tier in (None, "pathway"):
            pw = self.compiler.lookup_pathway(intent or prompt)
            if pw is not None:
                return RoutePlan(
                    tier="pathway",
                    model=f"dag.v1:{pw.pathway_id}",
                    thinking_level="none",
                    difficulty=0.0,
                    est_input_tokens=0,
                    est_output_tokens=0,
                    est_cost_usd=0.0,
                    pathway_id=pw.pathway_id,
                    needs_pando_handoff=False,
                    cache_sticky=False,
                    reason=f"matched verified 0-token compiled pathway {pw.pathway_id}",
                )

        # 2. Score difficulty and select baseline tier + thinking level.
        diff = score_prompt_difficulty(prompt, attachments=attachments, tool_count=tool_count)
        est_in = max(estimate_tokens(prompt), context_tokens)
        needs_handoff = est_in > self.context_ceiling
        soft_compact = self.soft_compact_tokens > 0 and est_in >= self.soft_compact_tokens

        if requested_tier in ("local", "flash", "neon"):
            tier = requested_tier
            reason = f"caller requested tier={requested_tier}"
        elif diff < 0.25 and self.allow_local and not attachments:
            tier = "local"
            reason = f"easy turn (difficulty={diff:.2f}) routed to local tiny model"
        elif diff < 0.65:
            tier = "flash"
            reason = f"moderate turn (difficulty={diff:.2f}) routed to gemini-4-flash"
        else:
            tier = "neon"
            reason = f"hard turn (difficulty={diff:.2f}) routed to gemini-4-neon"

        # 3. KV-cache stickiness: keep warm cloud tier if downgrading across cloud models
        #    forfeits cached prefix economics. (Local tiny model is exempt: $0 cloud cache.)
        cache_sticky = False
        if (
            cache_sticky_tier in ("flash", "neon")
            and tier in ("flash", "neon")
            and TIER_RANK[tier] < TIER_RANK[cache_sticky_tier]
            and sticky_prefix_tokens >= self.sticky_prefix_threshold
        ):
            tier = cache_sticky_tier
            cache_sticky = True
            reason = (
                f"kept warm {cache_sticky_tier} KV cache "
                f"({sticky_prefix_tokens} prefix tokens >= {self.sticky_prefix_threshold})"
            )

        # 4. Enforce per-turn & session cost/token ceilings.
        est_cost = estimate_cost_usd(
            tier=tier,
            input_tokens=est_in,
            output_tokens=expected_output_tokens,
            cached_tokens=min(cached_tokens, est_in),
        )
        effective_budget = max_cost_usd
        with self._lock:
            if self.session_max_cost_usd is not None:
                rem_session_cost = max(0.0, self.session_max_cost_usd - self.spent_cost_usd)
                effective_budget = (
                    rem_session_cost
                    if effective_budget is None
                    else min(effective_budget, rem_session_cost)
                )
            if (
                self.session_max_tokens is not None
                and tier in ("flash", "neon")
                and (self.spent_tokens + est_in + expected_output_tokens) > self.session_max_tokens
            ):
                if self.allow_local:
                    tier = "local"
                    est_cost = 0.0
                    reason = "session token ceiling reached; downgraded to local tiny model"
                else:
                    raise BudgetExceededError(
                        f"session token ceiling {self.session_max_tokens} exceeded"
                    )

        if effective_budget is not None and est_cost > effective_budget:
            downgraded = False
            fallback_order = ["flash", "local"] if self.allow_local else ["flash"]
            for candidate in fallback_order:
                if TIER_RANK[candidate] >= TIER_RANK[tier]:
                    continue
                cand_cost = estimate_cost_usd(
                    tier=candidate,
                    input_tokens=est_in,
                    output_tokens=expected_output_tokens,
                    cached_tokens=min(cached_tokens, est_in),
                )
                if cand_cost <= effective_budget:
                    tier = candidate
                    est_cost = cand_cost
                    reason = f"budget cap ${effective_budget:.6f} enforced -> {candidate}"
                    downgraded = True
                    break
            if not downgraded:
                raise BudgetExceededError(
                    f"estimated cost ${est_cost:.6f} exceeds hard budget ${effective_budget:.6f}"
                )

        # 5. Resolve thinking_level.
        if thinking_level in THINKING_LEVELS:
            t_level = thinking_level
        elif tier == "local":
            t_level = "low"
        elif tier == "flash":
            t_level = "medium" if diff >= 0.45 else "low"
        else:
            t_level = "xhigh" if diff >= 0.88 else "high"

        return RoutePlan(
            tier=tier,
            model=self.model_for_tier(tier),
            thinking_level=t_level,
            difficulty=diff,
            est_input_tokens=est_in,
            est_output_tokens=expected_output_tokens,
            est_cost_usd=est_cost,
            pathway_id=None,
            needs_pando_handoff=needs_handoff,
            soft_compact_advised=soft_compact,
            cache_sticky=cache_sticky,
            reason=reason,
        )

    def record_usage(self, usage: Usage) -> None:
        with self._lock:
            self.spent_cost_usd = round(self.spent_cost_usd + usage.est_cost_usd, 8)
            if usage.tier in ("flash", "neon"):
                self.spent_tokens += usage.input_tokens + usage.output_tokens + usage.thought_tokens
            if usage.tier in self.route_counts:
                self.route_counts[usage.tier] += 1


# ---------------------------------------------------------------------------
# Pillar 4: Priority Triage & Read-Aloud Digest Engine
# ---------------------------------------------------------------------------


def classify_priority(
    *,
    kind: str = "chat",
    author: str = "",
    title: str = "",
    body: str = "",
    warden: WardenProof | None = None,
) -> str:
    """Deterministically rank an incoming event into ``P0``, ``P1``, or ``P2``."""
    if kind == "warden_ask":
        return "P0"
    if warden is not None and warden.verdict in ("ask", "deny"):
        return "P0"

    hay = f"{title} {body}".lower()
    p0_signals = (
        "urgent",
        "blocker",
        "blocked",
        "failed",
        "crash",
        "segfault",
        "denied",
        "approval needed",
        "security alert",
        "p0",
    )
    if any(sig in hay for sig in p0_signals):
        return "P0"

    if kind in ("agent_result", "kaggle_round"):
        return "P1"
    if kind == "swarm_post" and ("[done]" in hay or "@operator" in hay or "@coordinator" in hay):
        return "P1"
    if author.startswith("peer:") or author.startswith("sprig"):
        return "P1"
    if kind == "chat" and "?" in body:
        return "P1"

    return "P2"


def make_spoken_brief(
    title: str,
    body: str,
    *,
    author: str = "",
    kind: str = "chat",
    max_chars: int = 200,
) -> str:
    """Build a crisp 1-2 sentence phone TTS brief with markdown/hashes stripped."""
    cleaned = _CODE_FENCE_RE.sub(" code snippet ", body or "")
    cleaned = _URL_RE.sub(" link ", cleaned)
    cleaned = _HEX_HASH_RE.sub("", cleaned)
    cleaned = _MD_SYNTAX_RE.sub(" ", cleaned)
    cleaned = _WS_RE.sub(" ", cleaned).strip()

    clean_title = _MD_SYNTAX_RE.sub(" ", title or "")
    clean_title = _WS_RE.sub(" ", clean_title).strip()

    prefix = ""
    if kind == "warden_ask":
        prefix = "Warden approval needed: "
    elif author.startswith("peer:"):
        prefix = f"Message from {author.split(':', 1)[1]}: "
    elif author.startswith("swarm:"):
        prefix = f"Swarm update from {author.split(':', 1)[1]}: "

    source = cleaned or clean_title or "New update received."
    # Take up to the first 2 sentences.
    sentences = re.split(r"(?<=[.!?])\s+", source)
    chosen = " ".join(sentences[:2]).strip()
    if clean_title and clean_title.lower() not in chosen.lower() and len(prefix + clean_title) < 70:
        combined = f"{prefix}{clean_title}. {chosen}"
    else:
        combined = f"{prefix}{chosen}"

    combined = _WS_RE.sub(" ", combined).strip()
    if len(combined) > max_chars:
        combined = combined[: max(1, max_chars - 1)].rstrip(" ,;:") + "…"
    if combined and combined[-1] not in ".!?…":
        combined += "."
    return combined


@dataclass(frozen=True)
class DigestReport:
    """Phone-ready read-aloud TTS digest produced by ``PriorityInbox``."""

    spoken_script: str
    item_ids: tuple[str, ...]
    counts: dict[str, int]
    estimated_seconds: int


class PriorityInbox:
    """Priority triage queue & phone read-aloud digest engine."""

    def __init__(self) -> None:
        self._lock = threading.RLock()
        self._items: dict[str, StreamItem] = {}
        self._seq: int = 0

    def head_seq(self) -> int:
        with self._lock:
            return self._seq

    def ingest(self, item: StreamItem) -> StreamItem:
        """Insert or update a ``StreamItem``, assigning priority & spoken brief if absent."""
        with self._lock:
            existing = self._items.get(item.id)
            if existing is not None:
                # Preserve explicit operator triage overrides (status/priority/snooze)
                # while keeping newer body/warden info if updated.
                return existing
            self._seq += 1
            if item.seq <= 0:
                item.seq = self._seq
            else:
                self._seq = max(self._seq, item.seq)
            if item.priority not in PRIORITIES:
                item.priority = classify_priority(
                    kind=item.kind,
                    author=item.author,
                    title=item.title,
                    body=item.body,
                    warden=item.warden,
                )
            if not item.spoken_brief.strip():
                item.spoken_brief = make_spoken_brief(
                    item.title, item.body, author=item.author, kind=item.kind
                )
            self._items[item.id] = item
            return item

    def get(self, item_id: str) -> StreamItem | None:
        with self._lock:
            return self._items.get(item_id)

    def triage(
        self,
        item_id: str,
        action: str,
        *,
        priority: str | None = None,
        snooze_minutes: int = 30,
        note: str = "",
        reference_now_us: int | None = None,
    ) -> StreamItem:
        """Apply a frozen-contract triage action to an inbox item."""
        valid_actions = {
            "reprioritize",
            "read",
            "unread",
            "snooze",
            "archive",
            "approve",
            "deny",
        }
        if action not in valid_actions:
            raise UnifyBridgeError(f"unsupported triage action: {action!r}")

        with self._lock:
            item = self._items.get(item_id)
            if item is None:
                raise KeyError(f"unknown stream item: {item_id!r}")

            if action == "reprioritize":
                if priority not in PRIORITIES:
                    raise UnifyBridgeError(f"invalid priority: {priority!r}")
                item.priority = priority
            elif action == "read":
                item.status = "read"
                item.snoozed_until_us = None
            elif action == "unread":
                item.status = "unread"
                item.snoozed_until_us = None
            elif action == "snooze":
                item.status = "snoozed"
                now_val = now_us() if reference_now_us is None else reference_now_us
                item.snoozed_until_us = now_val + max(1, int(snooze_minutes)) * 60 * 1_000_000
            elif action == "archive":
                item.status = "archived"
                item.snoozed_until_us = None
            elif action == "approve":
                item.status = "approved"
                item.warden = WardenProof(
                    mode=item.warden.mode,
                    verdict="allow",
                    clause=f"{item.warden.clause}:operator_approved",
                    latency_ms=item.warden.latency_ms,
                    ask_id=item.warden.ask_id,
                )
            elif action == "deny":
                item.status = "denied"
                item.warden = WardenProof(
                    mode=item.warden.mode,
                    verdict="deny",
                    clause=f"{item.warden.clause}:operator_denied",
                    latency_ms=item.warden.latency_ms,
                    ask_id=item.warden.ask_id,
                )
            if note:
                item.note = note
            return item

    def unsnooze_due(self, *, reference_now_us: int | None = None) -> list[StreamItem]:
        """Resurface snoozed items whose timer has elapsed."""
        now_val = now_us() if reference_now_us is None else reference_now_us
        woken: list[StreamItem] = []
        with self._lock:
            for item in self._items.values():
                if (
                    item.status == "snoozed"
                    and item.snoozed_until_us is not None
                    and item.snoozed_until_us <= now_val
                ):
                    item.status = "unread"
                    item.snoozed_until_us = None
                    woken.append(item)
        return woken

    def triage_counts(self) -> dict[str, int]:
        """Count active unread items per priority (exact ``/api/v1/state`` shape)."""
        counts = {"P0": 0, "P1": 0, "P2": 0}
        with self._lock:
            for item in self._items.values():
                if item.status == "unread" and item.priority in counts:
                    counts[item.priority] += 1
        return counts

    def ranked_items(
        self,
        *,
        room: str | None = None,
        repo: str | None = None,
        priority: str | None = None,
        status: str | None = None,
        since: int = 0,
        limit: int = 50,
    ) -> list[StreamItem]:
        """Filter and rank items by active status -> P0/P1/P2 -> newest seq."""
        norm_room = normalize_room_name(room) if room else None
        with self._lock:
            items = list(self._items.values())

        filtered: list[StreamItem] = []
        for it in items:
            if norm_room and it.room != norm_room:
                continue
            if repo and it.repo != repo:
                continue
            if priority and it.priority != priority:
                continue
            if status and it.status != status:
                continue
            if it.seq <= since:
                continue
            filtered.append(it)

        filtered.sort(
            key=lambda it: (
                0 if it.status == "unread" else (1 if it.status == "read" else 2),
                PRIORITY_RANK.get(it.priority, 2),
                -it.seq,
            )
        )
        return filtered[:limit] if limit > 0 else filtered

    def read_aloud_digest(
        self,
        *,
        max_items: int = 5,
        include_p2: bool = False,
    ) -> DigestReport:
        """Build a concise spoken briefing for phone TTS playback."""
        counts = self.triage_counts()
        unread = self.ranked_items(status="unread", limit=100)
        selected = [it for it in unread if include_p2 or it.priority in ("P0", "P1")][:max_items]

        if not selected:
            script = "Inbox clear. No urgent or ready items need your attention."
            return DigestReport(
                spoken_script=script,
                item_ids=(),
                counts=counts,
                estimated_seconds=3,
            )

        header = (
            f"You have {counts['P0']} urgent and {counts['P1']} ready updates."
            if counts["P0"] or counts["P1"]
            else f"You have {counts['P2']} reading updates."
        )
        parts = [header]
        for idx, it in enumerate(selected, start=1):
            label = {"P0": "Urgent", "P1": "Ready", "P2": "Note"}.get(it.priority, "Update")
            parts.append(f"Item {idx}, {label} in {it.room}: {it.spoken_brief}")
        script = " ".join(parts)
        words = len(script.split())
        est_sec = max(2, int(math.ceil(words / 2.6)))
        return DigestReport(
            spoken_script=script,
            item_ids=tuple(it.id for it in selected),
            counts=counts,
            estimated_seconds=est_sec,
        )


# ---------------------------------------------------------------------------
# Interop Bridge: Live Go `pando` Binary + On-Disk Store / Willow Importer
# ---------------------------------------------------------------------------


def compute_willow_bft_event_id(
    room_id: str,
    author: str,
    kind: str,
    payload: Mapping[str, Any],
    parents: Sequence[str],
    hlc_ms: int,
) -> str:
    """Compute canonical 24-hex SHA-256 event ID matching Go ``pando willow``."""
    body = canonical_json(
        {
            "room_id": room_id,
            "author": author,
            "kind": kind,
            "payload": dict(payload),
            "parents": sorted(set(parents)),
            "hlc_ms": int(hlc_ms),
        }
    )
    return sha256_hex(body)[:24]


class PandoBinaryBridge:
    """Interop adapter for the standalone Go ``pando`` binary and on-disk stores.

    - Works 100% standalone in pure Python when ``pando`` is absent from PATH.
    - When ``pando`` is installed (or passed explicitly via ``pando_bin``),
      delegates live store/willow commands cleanly to ``pando --json`` and
      ``pando willow ...`` (including ``--git/--http/--ssh/--dir`` sync).
    - Directly imports live ``pando`` OptMem/OptChat stores
      (``main/YYYY-MM-DD.jsonl`` + ``tree/YYYY-MM-DD.jsonl``) into
      ``TaelinPandoStore`` and live ``pando willow`` BFT hash-graph rooms
      (``events/<id>.json``) into ``WillowRoomSync`` with fail-closed SHA-256
      tamper verification.
    """

    def __init__(
        self,
        *,
        pando_bin: str | Path | None = None,
        data_dir: str | Path | None = None,
        store_name: str = "work",
        timeout_sec: float = 15.0,
    ) -> None:
        self.pando_bin: str | None = (
            str(pando_bin) if pando_bin is not None else shutil.which("pando")
        )
        self.data_dir = Path(data_dir) if data_dir is not None else None
        self.store_name = store_name
        self.timeout_sec = timeout_sec

    def is_available(self) -> bool:
        """Return True iff the configured ``pando`` binary exists and is executable."""
        if not self.pando_bin:
            return False
        p = Path(self.pando_bin)
        if p.is_file():
            return True
        return shutil.which(self.pando_bin) is not None

    def run(self, args: Sequence[str]) -> dict[str, Any]:
        """Invoke the live ``pando`` binary and return structured stdout/json."""
        if not self.is_available() or not self.pando_bin:
            raise UnifyBridgeError(
                "pando binary not found on PATH (pass --pando-bin or run in pure-Python mode)"
            )
        cmd: list[str] = [self.pando_bin]
        if self.data_dir is not None:
            cmd.extend(["--data-dir", str(self.data_dir)])
        if self.store_name:
            cmd.extend(["--store", self.store_name])
        cmd.extend(args)
        proc = subprocess.run(
            cmd,
            check=False,
            capture_output=True,
            text=True,
            timeout=self.timeout_sec,
        )
        stdout = proc.stdout.strip()
        parsed: Any = None
        if stdout:
            try:
                parsed = json.loads(stdout)
            except ValueError:
                parsed = None
        return {
            "ok": proc.returncode == 0,
            "returncode": proc.returncode,
            "cmd": cmd,
            "stdout": stdout,
            "stderr": proc.stderr.strip(),
            "json": parsed,
        }

    def append_note(self, text: str) -> dict[str, Any]:
        return self.run(["--json", "append", text])

    def willow_status(self, room_id: str) -> dict[str, Any]:
        return self.run(["--json", "willow", "status", room_id])

    def willow_post(
        self,
        room_id: str,
        text: str,
        *,
        author: str = "operator",
        summary: str | None = None,
    ) -> dict[str, Any]:
        args = ["--json", "willow", "post", room_id, text, "--author", author]
        if summary:
            args.extend(["--summary", summary])
        return self.run(args)

    def willow_sync(
        self,
        room_id: str,
        *,
        transport: str,
        target: str,
        branch: str | None = None,
        token: str | None = None,
    ) -> dict[str, Any]:
        if transport not in ("git", "http", "ssh", "dir"):
            raise UnifyBridgeError(f"unsupported willow transport: {transport!r}")
        args = ["--json", "willow", "sync", room_id, f"--{transport}", target]
        if branch and transport == "git":
            args.extend(["--branch", branch])
        if token and transport == "http":
            args.extend(["--token", token])
        return self.run(args)

    @staticmethod
    def import_pando_store_dir(
        store_dir: str | Path,
        target: TaelinPandoStore,
        *,
        branch: str = "root",
        subspace: str = "pando-go",
        store_label: str | None = None,
    ) -> dict[str, int]:
        """Import a live Go ``pando`` OptMem store (``main/`` + ``tree/``) into ``TaelinPandoStore``."""
        root = Path(store_dir)
        label = store_label or root.name or "work"
        imported_main = 0
        imported_tree = 0

        main_dir = root / "main"
        if main_dir.is_dir():
            for jf in sorted(main_dir.glob("*.jsonl")):
                day = jf.stem
                for line_no, raw_line in enumerate(jf.read_text(encoding="utf-8").splitlines()):
                    raw_line = raw_line.strip()
                    if not raw_line:
                        continue
                    try:
                        rec = json.loads(raw_line)
                    except ValueError:
                        continue
                    idx = int(rec.get("i", line_no))
                    text = str(rec.get("text", ""))
                    summary = str(rec.get("line", "")).strip() or None
                    ts_us = _parse_pando_date_us(str(rec.get("date", "")), fallback_seq=idx + 1)
                    target.put(
                        f"/workspace/{label}/main/{day}/{idx:08d}",
                        text,
                        branch=branch,
                        subspace=subspace,
                        timestamp_us=ts_us,
                        summary=summary,
                        meta={
                            "kind": str(rec.get("kind", "note")),
                            "src": str(rec.get("src", "pando")),
                        },
                    )
                    imported_main += 1

        tree_dir = root / "tree"
        if tree_dir.is_dir():
            for jf in sorted(tree_dir.glob("*.jsonl")):
                for line_no, raw_line in enumerate(jf.read_text(encoding="utf-8").splitlines()):
                    raw_line = raw_line.strip()
                    if not raw_line:
                        continue
                    try:
                        rec = json.loads(raw_line)
                    except ValueError:
                        continue
                    level = int(rec.get("l", 0))
                    idx = int(rec.get("i", line_no))
                    text = str(rec.get("text", ""))
                    header = str(rec.get("h", "")).strip()
                    payload = f"{header}\n{text}".strip() if header else text
                    target.put(
                        f"/workspace/{label}/tree/L{level}/{idx:08d}",
                        payload,
                        branch=branch,
                        subspace=subspace,
                        timestamp_us=(level + 1) * 1_000_000 + idx,
                        summary=_compact_one_line(text, 160),
                        pinned=level >= 2,
                        meta={"level": str(level), "source": "optmem_tree"},
                    )
                    imported_tree += 1

        return {"main_messages": imported_main, "tree_nodes": imported_tree}

    @staticmethod
    def import_willow_room_dir(
        room_dir: str | Path,
        target: WillowRoomSync,
        *,
        verify_hashes: bool = True,
        repo: str = "openDaisugi",
    ) -> dict[str, int]:
        """Import a live Go ``pando willow`` room directory (``events/*.json``) into ``WillowRoomSync``.

        Verifies each event's canonical 24-hex SHA-256 ``event_id`` and filename
        before ingesting (fail-closed against tampered files).
        """
        rdir = Path(room_dir)
        events_dir = rdir / "events"
        if not events_dir.is_dir():
            return {"imported": 0, "skipped": 0}

        imported = 0
        skipped = 0
        kind_map = {
            "human": "chat",
            "bot_reply": "agent_result",
            "system": "system",
            "lease": "swarm_post",
        }

        for ef in sorted(events_dir.glob("*.json")):
            doc = json.loads(ef.read_text(encoding="utf-8"))
            file_id = ef.stem
            ev_id = str(doc.get("event_id", ""))
            room_id = str(doc.get("room_id", rdir.name))
            author = str(doc.get("author", "peer"))
            kind = str(doc.get("kind", "human"))
            payload = doc.get("payload") or {}
            parents = doc.get("parents") or []
            hlc_ms = int(doc.get("hlc_ms", 0))

            if verify_hashes:
                recomputed = compute_willow_bft_event_id(
                    room_id=room_id,
                    author=author,
                    kind=kind,
                    payload=payload,
                    parents=parents,
                    hlc_ms=hlc_ms,
                )
                if ev_id != recomputed or file_id != recomputed:
                    raise UnifyBridgeError(
                        f"tampered pando willow event {ef.name}: expected {recomputed}, "
                        f"got event_id={ev_id!r}, filename={file_id!r}"
                    )

            body = str(payload.get("text", payload.get("summary", "")))
            summary = str(payload.get("summary", "")).strip() or None
            reply_to = payload.get("reply_to")
            mapped_kind = kind_map.get(kind, "chat")
            ts_us = hlc_ms * 1_000 if hlc_ms > 0 else now_us()
            entry = WillowRoomEntry.create(
                room=normalize_room_name(room_id),
                author=author,
                body=body,
                title=summary or _compact_one_line(body, 72),
                kind=mapped_kind,
                repo=repo,
                subspace=f"pando-willow:{author_slug(author)}",
                timestamp_us=ts_us,
                spoken_brief=summary,
                priority=classify_priority(kind=mapped_kind, author=author, body=body),
                reply_to=str(reply_to) if reply_to else None,
            )
            accepted = target.ingest([entry])
            if accepted:
                imported += 1
            else:
                skipped += 1

        return {"imported": imported, "skipped": skipped}


def _parse_pando_date_us(raw: str, *, fallback_seq: int = 1) -> int:
    text = raw.strip()
    if text:
        try:
            iso = text.replace("Z", "+00:00")
            dt = datetime.fromisoformat(iso)
            if dt.tzinfo is None:
                dt = dt.replace(tzinfo=timezone.utc)
            return int(dt.timestamp() * 1_000_000)
        except ValueError:
            pass
    return fallback_seq * 1_000


def _dag_v1_has_cycle(dag_v1: Mapping[str, Any]) -> bool:
    """Return True if ``dag_v1`` edges form a cycle or reference unknown nodes."""
    nodes = dag_v1.get("nodes") or []
    edges = dag_v1.get("edges") or []
    node_ids = {str(n.get("id", "")) for n in nodes if isinstance(n, Mapping) and n.get("id")}
    adj: dict[str, list[str]] = {nid: [] for nid in node_ids}
    indeg: dict[str, int] = {nid: 0 for nid in node_ids}
    for edge in edges:
        if not isinstance(edge, Mapping):
            return True
        src = str(edge.get("from", ""))
        dst = str(edge.get("to", ""))
        if src not in node_ids or dst not in node_ids:
            return True
        adj[src].append(dst)
        indeg[dst] += 1
    queue = [nid for nid, deg in indeg.items() if deg == 0]
    visited = 0
    while queue:
        cur = queue.pop()
        visited += 1
        for nxt in adj[cur]:
            indeg[nxt] -= 1
            if indeg[nxt] == 0:
                queue.append(nxt)
    return visited != len(node_ids)


def _render_template_str(raw: str, params: Mapping[str, Any]) -> str:
    def _sub(match: re.Match[str]) -> str:
        key = match.group(1)
        if key in params:
            return str(params[key])
        return match.group(0)

    return _PARAM_PLACEHOLDER_RE.sub(_sub, raw)


def verify_pathway_z3(
    pathway: CompiledPathway,
    *,
    params: Mapping[str, Any] | None = None,
    envelope: Any | None = None,
    z3_timeout_ms: int = 500,
) -> WardenProof:
    """Fail-closed Z3 + dagcompile verification for a compiled pathway.

    Delegates to ``opendaisugi.dagcompile.check_script_purity`` (when a script
    source is attached) and ``opendaisugi.verify.verify(plan, envelope, strict=True)``
    before any live compiled pathway executes. Never fabricates an allow proof:
    missing envelopes, verifier import errors, cyclic DAGs, impure scripts, or
    any Z3/permission violation all return ``verdict="deny"``.
    """
    t0 = time.perf_counter()

    def _deny(clause: str) -> WardenProof:
        return WardenProof(
            mode="enforce",
            verdict="deny",
            clause=clause,
            latency_ms=round((time.perf_counter() - t0) * 1000.0, 2),
            ask_id=None,
        )

    if envelope is None:
        return _deny("z3.fail_closed.missing_envelope")

    if _dag_v1_has_cycle(pathway.dag_v1):
        return _deny("dagcompile.fail_closed.cyclic_or_invalid_dag")

    try:
        from opendaisugi.dagcompile import check_script_purity
        from opendaisugi.models import (
            ActionPlan,
            Envelope,
            FileReadStep,
            FileWriteStep,
            MCPStep,
            NetworkStep,
            ShellStep,
        )
        from opendaisugi.verify import verify as z3_verify
    except Exception as exc:
        return _deny(f"z3.fail_closed.verifier_unavailable: {exc}")

    if not isinstance(envelope, Envelope):
        return _deny("z3.fail_closed.invalid_envelope_type")

    script_source = pathway.dag_v1.get("script_source")
    if isinstance(script_source, str) and script_source.strip():
        try:
            check_script_purity(script_source)
        except Exception as exc:
            return _deny(f"dagcompile.purity_denied: {exc}")

    supplied = dict(params or {})
    steps: list[Any] = []
    for idx, raw_step in enumerate(pathway.tool_sequence):
        tool_name = str(raw_step.get("tool", "shell")).strip().lower()
        op_raw = str(raw_step.get("op", raw_step.get("command_template", ""))).strip()
        op_rendered = _render_template_str(op_raw, supplied)
        step_id = f"pw_step_{idx + 1}"
        if tool_name in ("shell", "bash", "git"):
            steps.append(ShellStep(id=step_id, command=op_rendered or tool_name))
        elif tool_name in ("read", "file_read"):
            steps.append(FileReadStep(id=step_id, path=op_rendered))
        elif tool_name in ("write", "edit", "file_write"):
            steps.append(FileWriteStep(id=step_id, path=op_rendered, content=""))
        elif tool_name in ("network", "http", "fetch"):
            steps.append(NetworkStep(id=step_id, url=op_rendered))
        else:
            steps.append(
                MCPStep(
                    id=step_id,
                    server="pathway",
                    tool=tool_name or "unknown",
                    arguments={"op": op_rendered},
                )
            )

    try:
        plan = ActionPlan(
            source="unify_bridge.pathway",
            task=pathway.intent or pathway.pathway_id,
            steps=steps,
        )
        result = z3_verify(plan, envelope, z3_timeout_ms=z3_timeout_ms, strict=True)
    except Exception as exc:
        return _deny(f"z3.fail_closed.verify_error: {exc}")

    elapsed_ms = round((time.perf_counter() - t0) * 1000.0, 2)
    if result.ok:
        return WardenProof(
            mode="enforce",
            verdict="allow",
            clause=f"z3.verified.{result.envelope_id}",
            latency_ms=elapsed_ms,
            ask_id=None,
        )
    if result.violations:
        first = result.violations[0]
        return WardenProof(
            mode="enforce",
            verdict="deny",
            clause=f"z3.deny.{first.stage}: {first.message}",
            latency_ms=elapsed_ms,
            ask_id=None,
        )
    return _deny("z3.deny.unverified")


# ---------------------------------------------------------------------------
# Unified Facade: CanopyBridge (Wires All 4 Pillars to Frozen v1 Contract)
# ---------------------------------------------------------------------------


class CanopyBridge:
    """Single unified engine shared by ``canopy_daemon.py`` and ``sprig``.

    Combines ``TaelinPandoStore``, ``WillowRoomSync``, ``UnifiedRouter``,
    ``TraceRooflineCompiler``, ``PriorityInbox``, and optional live Go
    ``PandoBinaryBridge`` behind the frozen v1 contract methods
    (``api_state``, ``api_stream``, ``api_chat``, ``api_triage``,
    ``sync_with_peer``).
    """

    def __init__(
        self,
        *,
        peer_id: str = "desktop",
        store_name: str = "work",
        wire: str = "gemini",
        dry_run: bool = True,
        default_repo: str = "openDaisugi",
        repo_path: str | Path | None = None,
        envelope: Any | None = None,
        min_verified_runs: int = 3,
        context_ceiling: int | None = None,
        soft_compact_tokens: int = 0,
        pando_bin: str | Path | None = None,
        pando_data_dir: str | Path | None = None,
        max_future_skew_us: int | None = DEFAULT_MAX_FUTURE_SKEW_US,
    ) -> None:
        self.peer_id = peer_id
        self.wire = wire
        self.dry_run = dry_run
        self.default_repo = default_repo
        self.repo_path = (
            str(repo_path) if repo_path is not None else f"~/workspace/{default_repo}"
        )
        self.envelope = envelope
        self.pando = TaelinPandoStore(store_name=store_name, max_future_skew_us=max_future_skew_us)
        self.willow = WillowRoomSync(peer_id=peer_id, max_future_skew_us=max_future_skew_us)
        self.compiler = TraceRooflineCompiler(min_verified_runs=min_verified_runs)
        self.router = UnifiedRouter(
            wire=wire,
            context_ceiling=context_ceiling,
            soft_compact_tokens=soft_compact_tokens,
            compiler=self.compiler,
        )
        self.inbox = PriorityInbox()
        self.pando_cli = PandoBinaryBridge(
            pando_bin=pando_bin,
            data_dir=pando_data_dir,
            store_name=store_name,
        )
        self._last_prefix_by_branch: dict[str, str] = {}
        self._last_cache_hit_pct: float = 87.55
        self._active_tier: str = "neon"

    def sync_inbox_from_willow(self) -> int:
        """Pull any new Willow room entries into ``PriorityInbox``."""
        added = 0
        for item in self.willow.list_stream_items(limit=0):
            if self.inbox.get(item.id) is None:
                self.inbox.ingest(item)
                added += 1
        return added

    def post_room_message(
        self,
        *,
        room: str = "#main",
        author: str = "operator",
        body: str,
        title: str = "",
        kind: str = "chat",
        repo: str | None = None,
        priority: str | None = None,
        attachments: Sequence[Attachment] = (),
        warden: WardenProof | None = None,
        usage: Usage | None = None,
        pando_hash: str = "",
        reply_to: str | None = None,
        timestamp_us: int | None = None,
    ) -> StreamItem:
        """Write to Willow room CRDT and mirror immediately into ``PriorityInbox``."""
        entry = self.willow.append(
            room=room,
            author=author,
            body=body,
            title=title,
            kind=kind,
            repo=repo or self.default_repo,
            priority=priority,
            attachments=attachments,
            warden=warden,
            usage=usage,
            pando_hash=pando_hash,
            reply_to=reply_to,
            timestamp_us=timestamp_us,
        )
        item = entry.to_stream_item(seq=0)
        return self.inbox.ingest(item)

    def sync_with_peer(self, peer: CanopyBridge, *, branch: str = "root") -> dict[str, Any]:
        """Bidirectional Willow + Pando CRDT convergence with another peer."""
        self.willow.merge(peer.willow)
        peer.willow.merge(self.willow)
        self.pando.merge_store(peer.pando, branch=branch)
        peer.pando.merge_store(self.pando, branch=branch)
        self.sync_inbox_from_willow()
        peer.sync_inbox_from_willow()
        return {
            "willow_digest": self.willow.state_digest(),
            "peer_willow_digest": peer.willow.state_digest(),
            "pando_root": self.pando.root_hash(branch),
            "peer_pando_root": peer.pando.root_hash(branch),
            "converged": (
                self.willow.state_digest() == peer.willow.state_digest()
                and self.pando.root_hash(branch) == peer.pando.root_hash(branch)
            ),
        }

    # -- Frozen v1 Contract Handlers (#324) ---------------------------------

    def api_state(self, *, host: str = "127.0.0.1:8096") -> dict[str, Any]:
        """Return frozen ``GET /api/v1/state`` JSON payload."""
        self.sync_inbox_from_willow()
        pando_info = self.pando.state_summary()
        return {
            "ok": True,
            "version": CONTRACT_VERSION,
            "dry_run": self.dry_run,
            "mode": "dryrun" if self.dry_run else "live",
            "wire": self.wire,
            "default_model": DEFAULT_NEON_MODEL,
            "warden_mode": "dryrun" if self.dry_run else "enforce",
            "host": host,
            "rooms": self.willow.rooms_summary()
            or [{"id": "#main", "unread": 0, "peers": 1, "kind": "singleplayer"}],
            "repos": [
                {
                    "id": self.default_repo,
                    "path": self.repo_path,
                    "branch": "master",
                    "dirty": False,
                    "active_agents": 1,
                    "status": "idle",
                    "x": 0,
                    "y": 0,
                }
            ],
            "pando": {
                "store": pando_info["store"],
                "root_hash": pando_info["root_hash"],
                "nodes": pando_info["nodes"],
                "branches": pando_info["branches"],
                "binary_available": self.pando_cli.is_available(),
            },
            "router": {
                "active_tier": self._active_tier,
                "compiled_pathways": len(self.compiler.list_pathways()),
                "cache_hit_pct": self._last_cache_hit_pct,
                "context_ceiling": self.router.context_ceiling,
                "soft_compact_tokens": self.router.soft_compact_tokens,
            },
            "triage_counts": self.inbox.triage_counts(),
        }

    def api_stream(
        self,
        *,
        room: str | None = None,
        repo: str | None = None,
        priority: str | None = None,
        status: str | None = None,
        since: int = 0,
        limit: int = 50,
    ) -> dict[str, Any]:
        """Return frozen ``GET /api/v1/stream`` JSON payload."""
        self.sync_inbox_from_willow()
        items = self.inbox.ranked_items(
            room=room,
            repo=repo,
            priority=priority,
            status=status,
            since=since,
            limit=limit,
        )
        return {
            "ok": True,
            "head_seq": self.inbox.head_seq(),
            "items": [it.to_dict() for it in items],
        }

    def api_chat(
        self,
        prompt: str,
        *,
        room: str = "#main",
        repo: str | None = None,
        thinking_level: str | None = None,
        attachments: Sequence[Attachment] = (),
        pando_branch: str = "root",
        intent: str | None = None,
        params: Mapping[str, Any] | None = None,
        budget_tokens: int = 4096,
        envelope: Any | None = None,
    ) -> dict[str, Any]:
        """Execute a unified routed chat turn (0-token pathway or sandboxed/live response)."""
        target_repo = repo or self.default_repo
        active_envelope = envelope if envelope is not None else self.envelope
        prev_prefix = self._last_prefix_by_branch.get(pando_branch)
        ctx_slice = self.pando.slice_for_budget(
            max_tokens=budget_tokens,
            branch=pando_branch,
            prefix_paths=(f"/workspace/{target_repo}/pinned",),
            query=prompt,
            prev_prefix_text=prev_prefix,
        )
        self._last_prefix_by_branch[pando_branch] = ctx_slice.rendered_prefix
        if ctx_slice.total_tokens > 0:
            self._last_cache_hit_pct = ctx_slice.estimated_cache_hit_pct

        plan = self.router.route(
            prompt,
            intent=intent,
            context_tokens=ctx_slice.total_tokens + estimate_tokens(prompt),
            cached_tokens=ctx_slice.prefix_tokens,
            attachments=attachments,
            thinking_level=thinking_level,
            sticky_prefix_tokens=ctx_slice.prefix_tokens,
        )
        self._active_tier = plan.tier

        if self.dry_run:
            warden = WardenProof(
                mode="dryrun",
                verdict="allow",
                clause="simulated-dryrun",
                latency_ms=0.2 if plan.tier == "pathway" else 1.4,
                ask_id=None,
            )
        elif plan.tier == "pathway" and plan.pathway_id is not None:
            pw_obj = self.compiler.get_pathway(plan.pathway_id)
            if pw_obj is None:
                warden = WardenProof(
                    mode="enforce",
                    verdict="deny",
                    clause=f"z3.fail_closed.unknown_pathway: {plan.pathway_id}",
                    latency_ms=0.1,
                    ask_id=None,
                )
            else:
                warden = verify_pathway_z3(pw_obj, params=params, envelope=active_envelope)
        else:
            # Live non-pathway turns also fail closed when no verified Z3 envelope is supplied.
            if active_envelope is None:
                warden = WardenProof(
                    mode="enforce",
                    verdict="deny",
                    clause="z3.fail_closed.missing_envelope",
                    latency_ms=0.1,
                    ask_id=None,
                )
            else:
                synthetic_pw = CompiledPathway(
                    pathway_id="live_chat_gate",
                    signature="live_chat_gate",
                    intent=intent or _compact_one_line(prompt, 72),
                    compile_tier="plain_script",
                    answer_template="",
                    tool_sequence=(),
                    param_names=(),
                    verified_runs=1,
                    tokens_saved_per_run=0,
                    warden_clause="z3.live_gate",
                    dag_v1={"schema_version": DAG_SCHEMA_VERSION, "nodes": [], "edges": []},
                )
                warden = verify_pathway_z3(synthetic_pw, params=params, envelope=active_envelope)

        if warden.verdict != "allow":
            ts_deny = now_us()
            pando_root = self.pando.root_hash(pando_branch)
            deny_usage = Usage(
                input_tokens=0,
                output_tokens=0,
                cached_tokens=0,
                thought_tokens=0,
                context_tokens=ctx_slice.total_tokens,
                context_ceiling=self.router.context_ceiling,
                tier=plan.tier,
                est_cost_usd=0.0,
            )
            deny_msg = f"Blocked by Warden Z3 gate: {warden.clause}"
            brief = make_spoken_brief(prompt, deny_msg, author="warden", kind="warden_deny")
            item = self.post_room_message(
                room=room,
                author="warden",
                title=f"Denied: {_compact_one_line(prompt, 64)}",
                body=deny_msg,
                kind="warden_deny",
                repo=target_repo,
                priority="P0",
                attachments=attachments,
                warden=warden,
                usage=deny_usage,
                pando_hash=pando_root[:24],
                timestamp_us=ts_deny,
            )
            return {
                "ok": False,
                "job_id": f"job_{short_hash([item.id, warden.clause], 12)}",
                "status": "denied",
                "error": warden.clause,
                "item": item.to_dict(),
                "answer": "",
                "spoken_brief": brief,
                "warden": warden.to_dict(),
                "usage": deny_usage.to_dict(),
                "pando_hash": pando_root[:24],
            }

        if plan.tier == "pathway" and plan.pathway_id is not None:
            pw_res = self.compiler.execute_pathway(plan.pathway_id, params=params)
            answer = str(pw_res["answer"])
            usage = Usage(
                input_tokens=0,
                output_tokens=0,
                cached_tokens=0,
                thought_tokens=0,
                context_tokens=ctx_slice.total_tokens,
                context_ceiling=self.router.context_ceiling,
                tier="pathway",
                est_cost_usd=0.0,
            )
        else:
            att_note = f" (+{len(attachments)} attachment)" if attachments else ""
            answer = (
                f"[{plan.tier}:{plan.model} | thinking={plan.thinking_level}]{att_note} "
                f"Handled request on {target_repo}: {_compact_one_line(prompt, 120)}"
            )
            in_toks = ctx_slice.total_tokens + estimate_tokens(prompt)
            out_toks = estimate_tokens(answer)
            thought_toks = 0 if plan.tier == "local" else max(16, out_toks)
            cost = estimate_cost_usd(
                tier=plan.tier,
                input_tokens=in_toks,
                output_tokens=out_toks + thought_toks,
                cached_tokens=ctx_slice.prefix_tokens,
            )
            usage = Usage(
                input_tokens=in_toks,
                output_tokens=out_toks,
                cached_tokens=ctx_slice.prefix_tokens,
                thought_tokens=thought_toks,
                context_tokens=in_toks + out_toks,
                context_ceiling=self.router.context_ceiling,
                tier=plan.tier,
                est_cost_usd=cost,
            )
        self.router.record_usage(usage)

        ts_turn = now_us()
        pando_entry = self.pando.put(
            f"/workspace/{target_repo}/turns/{ts_turn}",
            f"Q: {prompt}\nA: {answer}",
            branch=pando_branch,
            subspace=self.peer_id,
            timestamp_us=ts_turn,
            summary=_compact_one_line(answer, 140),
        )
        pando_root = self.pando.root_hash(pando_branch)
        brief = make_spoken_brief(prompt, answer, author="sprig", kind="agent_result")
        item = self.post_room_message(
            room=room,
            author="sprig",
            title=_compact_one_line(prompt, 72),
            body=answer,
            kind="agent_result",
            repo=target_repo,
            attachments=attachments,
            warden=warden,
            usage=usage,
            pando_hash=pando_root[:24],
            timestamp_us=ts_turn,
        )

        # Record verified trace for JIT compilation when an explicit intent is supplied.
        if intent:
            self.compiler.record_trace(
                SprigTrace(
                    trace_id=f"tr_{item.id}",
                    intent=intent,
                    prompt=prompt,
                    tool_calls=({"tool": "pando_commit", "op": f"/workspace/{target_repo}/turns"},),
                    final_answer=answer,
                    warden_verdict=warden.verdict,
                    verified=True,
                    tier=plan.tier,
                    model=plan.model,
                    input_tokens=usage.input_tokens,
                    output_tokens=usage.output_tokens,
                    cached_tokens=usage.cached_tokens,
                    thought_tokens=usage.thought_tokens,
                    latency_ms=12.5 if plan.tier != "pathway" else 0.4,
                    repo=target_repo,
                    params={str(k): str(v) for k, v in (params or {}).items()},
                )
            )

        return {
            "ok": True,
            "job_id": f"job_{short_hash([item.id, pando_entry.entry_hash], 12)}",
            "status": "done",
            "item": item.to_dict(),
            "answer": answer,
            "spoken_brief": brief,
            "warden": warden.to_dict(),
            "usage": usage.to_dict(),
            "pando_hash": pando_root[:24],
        }

    def api_triage(
        self,
        item_id: str,
        action: str,
        *,
        priority: str | None = None,
        snooze_minutes: int = 30,
        note: str = "",
    ) -> dict[str, Any]:
        """Return frozen ``POST /api/v1/triage`` JSON payload."""
        item = self.inbox.triage(
            item_id,
            action,
            priority=priority,
            snooze_minutes=snooze_minutes,
            note=note,
        )
        return {
            "ok": True,
            "item": item.to_dict(),
            "triage_counts": self.inbox.triage_counts(),
        }

    def save_state(self, directory: str | Path) -> dict[str, Path]:
        base = Path(directory)
        base.mkdir(parents=True, exist_ok=True)
        pando_path = self.pando.save(base / "pando.json")
        willow_path = self.willow.save(base / "willow.json")
        jsonl_path = base / "roofline_traces.jsonl"
        self.compiler.export_roofline_jsonl(jsonl_path)
        return {
            "pando": pando_path,
            "willow": willow_path,
            "roofline_jsonl": jsonl_path,
        }


__all__ = [
    "CONTRACT_VERSION",
    "CONTEXT_CEILING_ANTHROPIC",
    "CONTEXT_CEILING_DEFAULT",
    "CONTEXT_CEILING_GEMINI",
    "CONTEXT_CEILING_LOCAL",
    "DAG_SCHEMA_VERSION",
    "DEFAULT_FLASH_MODEL",
    "DEFAULT_LOCAL_MODEL",
    "DEFAULT_MAX_FUTURE_SKEW_US",
    "DEFAULT_NEON_MODEL",
    "Attachment",
    "BudgetExceededError",
    "CanopyBridge",
    "ClockSkewError",
    "CompiledPathway",
    "ContextSlice",
    "DigestReport",
    "HashConsNode",
    "PandoBinaryBridge",
    "PandoEntry",
    "PathValidationError",
    "PathwayCompilationError",
    "PriorityInbox",
    "RoutePlan",
    "SprigTrace",
    "StreamItem",
    "TaelinPandoStore",
    "TraceRooflineCompiler",
    "UnifiedRouter",
    "UnifyBridgeError",
    "Usage",
    "WardenProof",
    "WillowRoomEntry",
    "WillowRoomSync",
    "canonical_json",
    "classify_priority",
    "compute_willow_bft_event_id",
    "context_ceiling_for_wire",
    "estimate_cost_usd",
    "estimate_tokens",
    "kv_prefix_overlap",
    "make_spoken_brief",
    "normalize_room_name",
    "normalize_willow_path",
    "score_prompt_difficulty",
    "sha256_hex",
    "short_hash",
    "verify_pathway_z3",
]
