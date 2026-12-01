"""
Canopy v1 Unified Stream, Multimodal, Triage, Swarm, Dry-Run & WebSocket Engine.

Zero external dependencies (Python 3.12+ stdlib only).
Implements the canonical openDaisugi v1 wire contract:
  - GET  /api/v1/state
  - GET  /api/v1/stream       (JSON or SSE when sse=1 / Accept: text/event-stream)
  - POST /api/v1/chat         (fail-closed live sprig --wire gemini, or explicit --dry-run sandbox)
  - POST /api/v1/multimodal   (+ GET /api/v1/multimodal/<id>)
  - POST /api/v1/triage       (reprioritize|read|unread|snooze|archive|approve|deny)
  - GET/POST /api/v1/swarm    (live swarm board + blind evaluation leaderboard + dry-run runner)
  - GET/POST /api/v1/dryrun   (sandbox toggle, reset, scenario injectors)
  - GET/POST /api/v1/notes    (Focus spatial pinboard notes)
  - GET  /ws/v1/events        (RFC 6455 WebSocket live event stream)
"""

from __future__ import annotations

import base64
import hashlib
import json
import os
import queue
import shutil
import struct
import subprocess
import tempfile
import threading
import time
import uuid
import zlib
from pathlib import Path
from typing import Any, Callable

from .hygiene import folder_in_root, scrub_recursive, utc_now_iso

ALLOWED_MULTIMODAL_MIMES = frozenset(
    {
        "image/png",
        "image/jpeg",
        "image/webp",
        "audio/wav",
        "audio/ogg",
        "audio/mp3",
        "audio/mpeg",
        "audio/m4a",
        "audio/mp4",
    }
)
MAX_MULTIMODAL_BYTES = 10 * 1024 * 1024  # 10 MiB decoded attachment cap
MAX_STORED_ATTACHMENTS = 48
DEFAULT_CONTEXT_CEILING = 1000000
VALID_PROVENANCES = frozenset({"warden-hook", "pane-poll", "dryrun", "unknown"})
WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"


def context_ceiling_for_model(wire: str = "gemini", model: str = "gemini-4-neon") -> int:
    w = (wire or "").strip().lower()
    m = (model or "").strip().lower()
    if "anthropic" in w or "claude" in m:
        return 180000
    return DEFAULT_CONTEXT_CEILING


def _make_demo_png_bytes(width: int = 240, height: int = 140) -> bytes:
    """Generate a crisp warm Kyoto-palette architectural diagram PNG with stdlib zlib only."""
    raw = bytearray()
    for y in range(height):
        raw.append(0)
        for x in range(width):
            r, g, b = 244, 239, 229
            if y < 38:
                t = y / 38.0
                r = int(235 + (244 - 235) * t)
                g = int(218 + (239 - 218) * t)
                b = int(192 + (229 - 192) * t)
            if 58 <= x <= 148 and 46 <= y <= 92:
                r, g, b = 228, 217, 198
                if y <= 54 or (x in (58, 148) or y == 92):
                    r, g, b = 82, 62, 46
                elif 74 <= x <= 132 and 60 <= y <= 84:
                    r, g, b = 247, 214, 146
            if 44 <= x <= 162 and 32 <= y <= 46:
                slope = abs(x - 103) * 0.22
                if y >= 32 + slope:
                    r, g, b = 62, 66, 70
            if 158 <= x <= 224 and 86 <= y <= 122:
                dx = (x - 191) / 33.0
                dy = (y - 104) / 18.0
                if dx * dx + dy * dy <= 1.0:
                    r, g, b = 122, 162, 164
                    if (y % 6 == 0) and abs(x - 191) < 18:
                        r, g, b = 198, 220, 214
            if 18 <= x <= 32 and 106 <= y <= 120:
                r, g, b = 184, 59, 40
            raw.extend((r, g, b))

    def _chunk(tag: bytes, data: bytes) -> bytes:
        crc = zlib.crc32(tag + data) & 0xFFFFFFFF
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", crc)

    ihdr = struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)
    idat = zlib.compress(bytes(raw), level=6)
    return b"\x89PNG\r\n\x1a\n" + _chunk(b"IHDR", ihdr) + _chunk(b"IDAT", idat) + _chunk(b"IEND", b"")


def _short_hash(seed: str) -> str:
    return hashlib.sha256(seed.encode("utf-8")).hexdigest()[:12]


def _make_spoken_brief(title: str, body: str) -> str:
    clean_body = " ".join(
        line.strip().lstrip("#*-`> ")
        for line in (body or "").splitlines()
        if line.strip() and not line.strip().startswith("```")
    )
    parts = [p.strip() for p in clean_body.replace("!", ".").replace("?", ".").split(".") if p.strip()]
    if parts:
        first = ". ".join(parts[:2])
        if len(first) > 220:
            first = first[:217].rstrip() + "..."
        return f"{title}. {first}." if title and title.lower() not in first.lower() else f"{first}."
    return title or "Update ready in Canopy."


def _parse_data_b64(raw_b64: str, fallback_mime: str = "image/png") -> tuple[bytes, str]:
    text = (raw_b64 or "").strip()
    mime = (fallback_mime or "image/png").strip().lower()
    if text.startswith("data:") and "," in text:
        header, payload = text.split(",", 1)
        meta = header[5:].split(";")[0].strip().lower()
        if meta:
            mime = meta
        text = payload.strip()
    if mime == "audio/mpeg":
        mime = "audio/mp3"
    elif mime == "audio/mp4":
        mime = "audio/m4a"
    raw = base64.b64decode(text, validate=False)
    return raw, mime


def _inspect_png_dims(raw: bytes) -> tuple[int, int] | None:
    if len(raw) >= 24 and raw[:8] == b"\x89PNG\r\n\x1a\n" and raw[12:16] == b"IHDR":
        w, h = struct.unpack(">II", raw[16:24])
        return int(w), int(h)
    return None


def _build_default_repos() -> list[dict[str, Any]]:
    """Neutral public OSS demo workspaces for dry-run sandbox mode."""
    return [
        {
            "id": "openDaisugi",
            "path": "~/workspace/openDaisugi",
            "branch": "main",
            "dirty": True,
            "active_agents": 2,
            "status": "working",
            "provenance": "dryrun",
            "x": 0,
            "y": 0,
            "pavilion": "timber-hall",
            "summary": "Runtime assurance, Z3 Warden, and Canopy stream workspace",
        },
        {
            "id": "pando",
            "path": "~/workspace/pando",
            "branch": "main",
            "dirty": False,
            "active_agents": 1,
            "status": "done",
            "provenance": "dryrun",
            "x": 1,
            "y": 0,
            "pavilion": "library",
            "summary": "Reversible summary trees, Meadowcap capabilities, and Willow rooms",
        },
        {
            "id": "sprig",
            "path": "~/workspace/sprig",
            "branch": "gemini-wire",
            "dirty": True,
            "active_agents": 1,
            "status": "blocked",
            "provenance": "dryrun",
            "x": 0,
            "y": 1,
            "pavilion": "ledger-house",
            "summary": "Stateless agent loop, direct Gemini REST wire, and lazy skills",
        },
        {
            "id": "coppice",
            "path": "~/workspace/coppice",
            "branch": "main",
            "dirty": False,
            "active_agents": 1,
            "status": "working",
            "provenance": "dryrun",
            "x": 1,
            "y": 1,
            "pavilion": "tea-house",
            "summary": "Terminal session router, operator socket, and peer isolation",
        },
        {
            "id": "warden-spec",
            "path": "~/workspace/warden-spec",
            "branch": "envelope-v2",
            "dirty": False,
            "active_agents": 0,
            "status": "idle",
            "provenance": "dryrun",
            "x": -1,
            "y": 1,
            "pavilion": "atelier",
            "summary": "Formal Z3 policy envelopes and tri-language verification fixtures",
        },
        {
            "id": "willow-relay",
            "path": "~/workspace/willow-relay",
            "branch": "main",
            "dirty": False,
            "active_agents": 0,
            "status": "done",
            "provenance": "dryrun",
            "x": -1,
            "y": 0,
            "pavilion": "gatehouse",
            "summary": "Opaque 4 MiB encrypted chunk relay and offline CRDT room sync",
        },
    ]


class CanopyV1Engine:
    """Thread-safe unified state, stream, multimodal, triage, swarm, and event fan-out engine."""

    def __init__(
        self,
        *,
        root_dir: Path,
        host_label: str = "127.0.0.1:8096",
        dry_run: bool = False,
        warden_mode: str = "enforce",
        default_model: str = "gemini-4-neon",
        world_provider: Callable[[], dict[str, Any]] | None = None,
    ) -> None:
        self.root_dir = root_dir
        self.host_label = host_label
        self.dry_run = bool(dry_run)
        # What the operator started. A request may switch demo mode on, and may
        # switch it off again only in a daemon that was started live.
        self.started_dry = self.dry_run
        self.live_warden = warden_mode if warden_mode in ("enforce", "audit", "off") else "enforce"
        self.warden_mode = "dryrun" if dry_run else self.live_warden
        self.default_model = default_model or "gemini-4-neon"
        self.wire = "dryrun" if dry_run else "gemini"
        self._world_provider = world_provider
        self._lock = threading.RLock()
        self._seq = 0
        self._items: list[dict[str, Any]] = []
        self._items_by_id: dict[str, dict[str, Any]] = {}
        self._live_ask_records: dict[str, dict[str, Any]] = {}
        self._attachments: dict[str, dict[str, Any]] = {}
        self._attachment_order: list[str] = []
        self._subscribers: dict[str, queue.Queue[dict[str, Any]]] = {}
        self._notes: list[dict[str, Any]] = []
        self._workers: list[dict[str, Any]] = []
        self._kaggle: dict[str, Any] = {
            "run_id": None,
            "round": 1,
            "max_rounds": 4,
            "win_threshold": 9.0,
            "status": "idle",
            "leaderboard": [],
        }
        self._pando_tree: list[dict[str, Any]] = []
        self._pando_root_hash = _short_hash("pando-root-initial")
        self._pando_nodes = 42
        self._compiled_pathways = 12
        self._cache_hit_pct = 87.55
        self._seeded_count = 0
        self._repos: list[dict[str, Any]] = _build_default_repos()
        self._rooms_meta: dict[str, dict[str, Any]] = {
            "#main": {"id": "#main", "kind": "singleplayer", "peers": 1, "label": "Main Stream"},
            "#swarm": {"id": "#swarm", "kind": "swarm", "peers": 4, "label": "Swarm Board"},
            "#family": {"id": "#family", "kind": "multiplayer", "peers": 2, "label": "Shared Room"},
        }
        if self.dry_run:
            self._seed_initial_state()

    def _next_seq_unlocked(self) -> int:
        self._seq += 1
        return self._seq

    def _broadcast_unlocked(self, ev_type: str, payload: dict[str, Any], seq: int | None = None) -> None:
        frame = {
            "v": 1,
            "type": ev_type,
            "seq": seq if seq is not None else self._seq,
            "ts": utc_now_iso(),
            "payload": payload,
        }
        dead: list[str] = []
        for sub_id, q in self._subscribers.items():
            try:
                q.put_nowait(frame)
            except queue.Full:
                try:
                    q.get_nowait()
                    q.put_nowait(frame)
                except Exception:
                    dead.append(sub_id)
        for d in dead:
            self._subscribers.pop(d, None)

    def subscribe(self) -> tuple[str, queue.Queue[dict[str, Any]]]:
        sub_id = f"sub_{uuid.uuid4().hex[:10]}"
        q: queue.Queue[dict[str, Any]] = queue.Queue(maxsize=256)
        with self._lock:
            self._subscribers[sub_id] = q
        return sub_id, q

    def unsubscribe(self, sub_id: str) -> None:
        with self._lock:
            self._subscribers.pop(sub_id, None)

    def register_live_ask(self, ask_id: str, record: dict[str, Any]) -> None:
        """Register a verified live Warden ask record (e.g., from coppice or warden ask file)."""
        with self._lock:
            self._live_ask_records[str(ask_id)] = dict(record)

    def _store_attachment_unlocked(
        self,
        *,
        raw: bytes,
        mime_type: str,
        filename: str,
        caption: str | None = None,
        att_id: str | None = None,
    ) -> dict[str, Any]:
        aid = att_id or f"att_{uuid.uuid4().hex[:10]}"
        dims = _inspect_png_dims(raw) if mime_type == "image/png" else None
        meta = {
            "id": aid,
            "mime_type": mime_type,
            "filename": filename[:120] or "attachment.bin",
            "size_bytes": len(raw),
            "caption": caption,
            "preview_url": f"/api/v1/multimodal/{aid}",
            "width": dims[0] if dims else None,
            "height": dims[1] if dims else None,
        }
        self._attachments[aid] = {"meta": meta, "raw": raw}
        self._attachment_order.append(aid)
        while len(self._attachment_order) > MAX_STORED_ATTACHMENTS:
            oldest = self._attachment_order.pop(0)
            self._attachments.pop(oldest, None)
        return dict(meta)

    def _add_item_unlocked(
        self,
        *,
        room: str,
        repo: str,
        author: str,
        kind: str,
        priority: str,
        status: str,
        title: str,
        body: str,
        spoken_brief: str | None = None,
        attachments: list[dict[str, Any]] | None = None,
        warden: dict[str, Any] | None = None,
        usage: dict[str, Any] | None = None,
        reply_to: str | None = None,
        broadcast: bool = True,
    ) -> dict[str, Any]:
        seq = self._next_seq_unlocked()
        ts = utc_now_iso()
        room_norm = room if room.startswith("#") else f"#{room}"
        room_slug = room_norm.lstrip("#")
        safe_author = author.replace(":", "-").replace(" ", "-").lower()
        pando_hash = _short_hash(f"{seq}:{room_norm}:{repo}:{title}:{ts}")
        self._pando_root_hash = _short_hash(f"{self._pando_root_hash}:{pando_hash}")
        self._pando_nodes += 1

        default_warden = (
            {
                "mode": "dryrun",
                "verdict": "allow",
                "clause": "simulated-dryrun",
                "latency_ms": 2.4,
                "ask_id": None,
            }
            if self.dry_run
            else {
                "mode": self.warden_mode,
                "verdict": "allow",
                "clause": "verified",
                "latency_ms": 2.4,
                "ask_id": None,
            }
        )

        item_id = f"evt_{seq:04d}_{pando_hash[:6]}"
        item = {
            "id": item_id,
            "seq": seq,
            "ts": ts,
            "room": room_norm,
            "willow_path": f"/rooms/{room_slug}/messages/{seq:06d}-{safe_author}",
            "repo": repo or "openDaisugi",
            "author": author,
            "kind": kind,
            "priority": priority if priority in ("P0", "P1", "P2") else "P1",
            "status": status,
            "title": title,
            "body": body,
            "spoken_brief": spoken_brief or _make_spoken_brief(title, body),
            "attachments": list(attachments or []),
            "warden": warden or default_warden,
            "usage": usage
            or {
                "input_tokens": 1240,
                "output_tokens": 310,
                "cached_tokens": 1085,
                "thought_tokens": 140,
                "context_tokens": 14800,
                "context_ceiling": DEFAULT_CONTEXT_CEILING,
                "tier": "neon",
                "est_cost_usd": 0.0 if self.dry_run else 0.0024,
            },
            "pando_hash": pando_hash,
            "reply_to": reply_to,
        }
        self._items.append(item)
        self._items_by_id[item_id] = item
        if len(self._items) > 400:
            dropped = self._items.pop(0)
            self._items_by_id.pop(dropped["id"], None)
        if broadcast:
            ev_kind = "warden_ask" if kind == "warden_ask" else "stream_item"
            self._broadcast_unlocked(ev_kind, item, seq=seq)
        return dict(item)

    def _seed_initial_state(self) -> None:
        with self._lock:
            self._items.clear()
            self._items_by_id.clear()
            self._seq = 0
            self._pando_nodes = 36
            self._pando_root_hash = _short_hash("kyoto-workshop-root")

            demo_png = _make_demo_png_bytes()
            demo_att = self._store_attachment_unlocked(
                raw=demo_png,
                mime_type="image/png",
                filename="courtyard-layout-check.png",
                caption="Golden-hour courtyard elevation check",
                att_id="att_demo_courtyard",
            )

            self._pando_tree = [
                {
                    "path": "/workspace/openDaisugi",
                    "hash": _short_hash("/workspace/openDaisugi"),
                    "nodes": 18,
                    "summary": "Sprig direct Gemini wire, Warden Z3 envelopes, and Canopy stream UI",
                    "children": [
                        {
                            "path": "/workspace/openDaisugi/sprig",
                            "hash": _short_hash("/workspace/openDaisugi/sprig"),
                            "nodes": 7,
                            "summary": "Direct Gemini REST tool loop, multimodal inlineData, lazy skill headers",
                        },
                        {
                            "path": "/workspace/openDaisugi/canopy",
                            "hash": _short_hash("/workspace/openDaisugi/canopy"),
                            "nodes": 11,
                            "summary": "Three-pane stream layout, Kyoto courtyard floor, voice read-aloud",
                        },
                    ],
                },
                {
                    "path": "/workspace/pando",
                    "hash": _short_hash("/workspace/pando"),
                    "nodes": 11,
                    "summary": "Reversible summary trees, Meadowcap capabilities, and encrypted Willow sync",
                    "children": [],
                },
                {
                    "path": "/workspace/coppice",
                    "hash": _short_hash("/workspace/coppice"),
                    "nodes": 8,
                    "summary": "Unix socket operator controls, process placement, and terminal focus sync",
                    "children": [],
                },
                {
                    "path": "/rooms/family",
                    "hash": _short_hash("/rooms/family"),
                    "nodes": 5,
                    "summary": "Shared peer notes, Willow sync heads, and offline CRDT digests",
                    "children": [],
                },
            ]

            self._notes = [
                {
                    "id": "note_1",
                    "repo": "openDaisugi",
                    "title": "Prefix Cache Invariant",
                    "body": "Keep tool declarations and system prompt byte-stable across turns so KV reuse stays high.",
                    "x": 18,
                    "y": 16,
                    "tone": "ivory",
                },
                {
                    "id": "note_2",
                    "repo": "sprig",
                    "title": "Warden Ask Policy",
                    "body": "Confirm policy envelope scope before promoting any compiled pathway to automated runs.",
                    "x": 248,
                    "y": 28,
                    "tone": "ochre",
                },
                {
                    "id": "note_3",
                    "repo": "pando",
                    "title": "Willow Sync Queue",
                    "body": "Verify causal epoch rekey and prefix pruning before pushing snapshot heads to relay.",
                    "x": 96,
                    "y": 136,
                    "tone": "sage",
                },
            ]

            self._workers = [
                {
                    "name": "sprig-native-gemini",
                    "state": "working",
                    "model": "gemini-4-neon",
                    "repo": "sprig",
                    "pando_hash": _short_hash("w-sprig"),
                    "last_seq": 3,
                    "task": "Direct Gemini tool loop & multimodal inlineData",
                },
                {
                    "name": "pando-willow-bridge",
                    "state": "waiting",
                    "model": "gemini-4-neon",
                    "repo": "pando",
                    "pando_hash": _short_hash("w-pando"),
                    "last_seq": 4,
                    "task": "Hash-consed Pando tree & Willow LWW room sync",
                },
                {
                    "name": "warden-spec-auditor",
                    "state": "done",
                    "model": "gemini-4-neon",
                    "repo": "warden-spec",
                    "pando_hash": _short_hash("w-warden"),
                    "last_seq": 5,
                    "task": "Tri-language Z3 policy fixture verification",
                },
                {
                    "name": "coppice-socket-verifier",
                    "state": "working",
                    "model": "gemini-4-flash",
                    "repo": "coppice",
                    "pando_hash": _short_hash("w-coppice"),
                    "last_seq": 2,
                    "task": "Operator peer credential & focus sync check",
                },
            ]

            self._kaggle = {
                "run_id": "kg_kyoto_01",
                "round": 2,
                "max_rounds": 4,
                "win_threshold": 9.0,
                "status": "running",
                "leaderboard": [
                    {
                        "candidate": "Candidate A",
                        "competitor": "hidden",
                        "score": 8.9,
                        "dq": False,
                        "dq_reasons": [],
                        "round": 2,
                    },
                    {
                        "candidate": "Candidate B",
                        "competitor": "hidden",
                        "score": 8.4,
                        "dq": False,
                        "dq_reasons": [],
                        "round": 2,
                    },
                    {
                        "candidate": "Candidate C",
                        "competitor": "hidden",
                        "score": 7.6,
                        "dq": True,
                        "dq_reasons": ["exceeded 140ms p95 latency gate"],
                        "round": 2,
                    },
                ],
            }

            # Seed realistic neutral dry-run stream items (oldest P2 first -> newest multimodal & P0 ask at top)
            self._add_item_unlocked(
                room="#main",
                repo="warden-spec",
                author="sprig",
                kind="agent_result",
                priority="P2",
                status="read",
                title="Z3 envelope fixture check passed with 0 disagreements",
                body=(
                    "Verified all path-traversal and shell-redirection clauses against the golden matrix. "
                    "Zero disagreements between Python, Go, and Rust reference fixtures."
                ),
                spoken_brief="Warden spec envelope check passed with zero disagreements across all fixtures.",
                warden={
                    "mode": "dryrun",
                    "verdict": "allow",
                    "clause": "simulated-dryrun",
                    "latency_ms": 2.4,
                    "ask_id": None,
                },
                broadcast=False,
            )

            self._add_item_unlocked(
                room="#main",
                repo="pando",
                author="sprig",
                kind="pando_commit",
                priority="P2",
                status="read",
                title="Pando snapshot pruned stale scratch leaves on branch root",
                body=(
                    "Compacted 6 intermediate tool outputs into a single immutable summary node under `/workspace/pando`. "
                    "Saved 4,820 tokens for subsequent sessions without losing any file references."
                ),
                spoken_brief="Pando compacted six scratch leaves, saving nearly five thousand tokens.",
                warden={
                    "mode": "dryrun",
                    "verdict": "allow",
                    "clause": "simulated-dryrun",
                    "latency_ms": 1.9,
                    "ask_id": None,
                },
                usage={
                    "input_tokens": 410,
                    "output_tokens": 120,
                    "cached_tokens": 390,
                    "thought_tokens": 40,
                    "context_tokens": 6200,
                    "context_ceiling": DEFAULT_CONTEXT_CEILING,
                    "tier": "pathway",
                    "est_cost_usd": 0.0,
                },
                broadcast=False,
            )

            self._add_item_unlocked(
                room="#family",
                repo="willow-relay",
                author="peer:alex",
                kind="chat",
                priority="P1",
                status="unread",
                title="Offline Willow snapshot synced cleanly from mobile peer",
                body=(
                    "Merged 12 encrypted chunk frames over Willow room `#family`. "
                    "Prefix-pruning and epoch verification passed with zero conflicts."
                ),
                spoken_brief="Alex synced an offline Willow snapshot from mobile with zero conflicts.",
                warden={
                    "mode": "dryrun",
                    "verdict": "allow",
                    "clause": "simulated-dryrun",
                    "latency_ms": 2.2,
                    "ask_id": None,
                },
                broadcast=False,
            )

            self._add_item_unlocked(
                room="#swarm",
                repo="pando",
                author="swarm:warden-spec-auditor",
                kind="kaggle_round",
                priority="P1",
                status="unread",
                title="Round 2 blind judging: Candidate A leads at 8.9 / 10",
                body=(
                    "Frozen holdout evaluation finished across 120 benchmark tasks.\n\n"
                    "- Candidate A: 8.9 / 10 (0 DQ, 94ms p95 latency)\n"
                    "- Candidate B: 8.4 / 10 (0 DQ, 112ms p95 latency)\n"
                    "- Candidate C: DQ (exceeded 140ms latency gate)\n\n"
                    "One nudge round remaining to clear the 9.0 threshold."
                ),
                spoken_brief="Blind evaluation round two finished. Candidate A leads at eight point nine out of ten with zero disqualifications.",
                warden={
                    "mode": "dryrun",
                    "verdict": "allow",
                    "clause": "simulated-dryrun",
                    "latency_ms": 2.4,
                    "ask_id": None,
                },
                broadcast=False,
            )

            self._add_item_unlocked(
                room="#swarm",
                repo="openDaisugi",
                author="swarm:sprig-native-gemini",
                kind="swarm_post",
                priority="P1",
                status="unread",
                title="Direct Gemini wire passed race suite with multimodal inlineData",
                body=(
                    "Completed tool-call round-trips behind Warden fail-closed checks and verified PNG/WAV `inlineData` attachments "
                    "in offline dry-run mode. Native 1,000,000-token context window stays active with optional Pando handoff."
                ),
                spoken_brief="Swarm update on openDaisugi. The direct Gemini wire passed race testing with image and audio attachments enabled.",
                warden={
                    "mode": "dryrun",
                    "verdict": "allow",
                    "clause": "simulated-dryrun",
                    "latency_ms": 2.4,
                    "ask_id": None,
                },
                broadcast=False,
            )

            self._add_item_unlocked(
                room="#main",
                repo="openDaisugi",
                author="sprig",
                kind="agent_result",
                priority="P1",
                status="unread",
                title="Courtyard elevation and multimodal inspection ready",
                body=(
                    "Captured the latest golden-hour Kyoto workshop render and checked typography contrast across light and night surfaces.\n\n"
                    "- Pavilion roofs cast directional 35-degree shadows onto the gravel courtyard\n"
                    "- Shoji interiors glow warmly for active agents and calm down when idle\n"
                    "- Prefix cache reuse held steady across consecutive tool turns"
                ),
                spoken_brief="Sprig finished the openDaisugi layout check with an attached courtyard preview. Contrast and directional shadows passed.",
                attachments=[demo_att],
                warden={
                    "mode": "dryrun",
                    "verdict": "allow",
                    "clause": "simulated-dryrun",
                    "latency_ms": 2.1,
                    "ask_id": None,
                },
                broadcast=False,
            )

            self._add_item_unlocked(
                room="#main",
                repo="sprig",
                author="warden",
                kind="warden_ask",
                priority="P0",
                status="unread",
                title="Approve policy write for sprig default envelope update",
                body=(
                    "Warden paused `sprig policy write envelopes/default.json` because the target path modifies an "
                    "active runtime policy envelope.\n\n"
                    "```diff\n"
                    "+ allow_read: [\"./src/**\", \"./tests/**\"]\n"
                    "+ deny_write: [\".env\", \"~/.ssh/**\"]\n"
                    "```\n\n"
                    "Z3 subsumption check confirmed the proposed policy is strictly narrower than the ceiling. Approve to commit or deny to keep dry-run only."
                ),
                spoken_brief="Urgent Warden check in sprig. A narrower default policy envelope is ready to write. Approve when ready.",
                warden={
                    "mode": "dryrun",
                    "verdict": "ask",
                    "clause": "simulated-dryrun",
                    "latency_ms": 1.8,
                    "ask_id": "ask_sprig_policy_01",
                },
                broadcast=False,
            )

            self._seeded_count = len(self._items)

    def _compute_triage_counts_unlocked(self) -> dict[str, int]:
        counts = {"P0": 0, "P1": 0, "P2": 0}
        for item in self._items:
            if item.get("status") in ("archived", "denied"):
                continue
            p = item.get("priority", "P1")
            if p in counts:
                counts[p] += 1
        return counts

    def _live_repos_unlocked(self) -> list[dict[str, Any]]:
        if self.dry_run or self._world_provider is None:
            return [dict(r) for r in self._repos]
        try:
            world = self._world_provider()
            entries = world.get("entries") if isinstance(world, dict) else None
            if not isinstance(entries, list) or not entries:
                return []
            repos: list[dict[str, Any]] = []
            styles = ("timber-hall", "library", "ledger-house", "tea-house", "atelier", "gatehouse")
            cols = 3
            for idx, e in enumerate(entries[:12]):
                if not isinstance(e, dict):
                    continue
                rid = str(e.get("name") or e.get("id") or f"repo-{idx+1}")
                dirty = bool(e.get("dirty") or e.get("gitDirty"))
                agents = int(e.get("activeAgents") or e.get("sessionCount") or 0)
                raw_prov = str(e.get("provenance") or e.get("status_source") or "").strip().lower()
                if raw_prov in ("warden-hook", "pane-poll"):
                    provenance = raw_prov
                    raw_status = str(e.get("status") or "").strip().lower()
                    status = raw_status if raw_status in ("idle", "working", "blocked", "done", "unknown") else (
                        "working" if agents > 0 else "idle"
                    )
                else:
                    # Law L5 / VISION.md: never guess live status when provenance is absent.
                    provenance = "unknown"
                    status = "unknown"
                gx = (idx % cols) - 1
                gy = idx // cols
                repos.append(
                    {
                        "id": rid,
                        "path": str(e.get("path") or f"~/workspace/{rid}"),
                        "branch": str(e.get("branch") or e.get("gitBranch") or "main"),
                        "dirty": dirty,
                        "active_agents": agents,
                        "status": status,
                        "provenance": provenance,
                        "x": gx,
                        "y": gy,
                        "pavilion": styles[idx % len(styles)],
                        "summary": str(e.get("subtitle") or e.get("kind") or "Local repository"),
                    }
                )
            return repos
        except Exception:
            return []

    def get_state(self) -> dict[str, Any]:
        with self._lock:
            rooms_out = []
            for room_id, meta in self._rooms_meta.items():
                unread = sum(
                    1
                    for it in self._items
                    if it.get("room") == room_id and it.get("status") == "unread"
                )
                rooms_out.append(
                    {
                        "id": room_id,
                        "label": meta["label"],
                        "unread": unread,
                        "peers": meta["peers"],
                        "kind": meta["kind"],
                    }
                )
            repos_out = self._live_repos_unlocked()
            return scrub_recursive(
                {
                    "ok": True,
                    "version": "v1",
                    "dry_run": self.dry_run,
                    "mode": "dryrun" if self.dry_run else "live",
                    "wire": "dryrun" if self.dry_run else "gemini",
                    "default_model": self.default_model,
                    "warden_mode": self.warden_mode,
                    "host": self.host_label,
                    "rooms": rooms_out,
                    "repos": repos_out,
                    "pando": {
                        "store": "work",
                        "root_hash": self._pando_root_hash,
                        "nodes": self._pando_nodes,
                        "branches": ["root", "kyoto-floor", "sprig-wire"],
                        "tree": self._pando_tree,
                    },
                    "router": {
                        "active_tier": "neon",
                        "compiled_pathways": self._compiled_pathways,
                        "cache_hit_pct": self._cache_hit_pct,
                        "context_ceiling": DEFAULT_CONTEXT_CEILING,
                    },
                    "triage_counts": self._compute_triage_counts_unlocked(),
                }
            )

    def get_stream(
        self,
        *,
        room: str = "",
        repo: str = "",
        priority: str = "",
        status: str = "",
        since: int = 0,
        limit: int = 50,
    ) -> dict[str, Any]:
        with self._lock:
            out: list[dict[str, Any]] = []
            room_q = room.strip()
            if room_q and not room_q.startswith("#"):
                room_q = "#" + room_q
            repo_q = repo.strip().lower()
            prio_q = priority.strip().upper()
            status_q = status.strip().lower()
            for it in self._items:
                if it["seq"] <= since:
                    continue
                if room_q and it["room"] != room_q:
                    continue
                if repo_q and it["repo"].lower() != repo_q:
                    continue
                if prio_q and it["priority"] != prio_q:
                    continue
                if status_q:
                    if status_q == "active":
                        if it["status"] in ("archived", "denied"):
                            continue
                    elif it["status"] != status_q:
                        continue
                out.append(dict(it))
            if limit > 0 and len(out) > limit:
                out = out[-limit:]
            return {
                "ok": True,
                "head_seq": self._seq,
                "items": out,
            }

    def get_notes(self, repo: str = "") -> dict[str, Any]:
        with self._lock:
            repo_q = repo.strip().lower()
            notes = [
                dict(n)
                for n in self._notes
                if not repo_q or str(n.get("repo") or "").lower() == repo_q
            ]
            return {"ok": True, "notes": notes}

    def upsert_note(self, body: dict[str, Any]) -> dict[str, Any]:
        action = str(body.get("action") or "upsert").strip().lower()
        note_id = str(body.get("id") or "").strip()
        with self._lock:
            if action == "delete" and note_id:
                self._notes = [n for n in self._notes if n.get("id") != note_id]
                return {"ok": True, "notes": [dict(n) for n in self._notes]}
            if not note_id:
                note_id = f"note_{uuid.uuid4().hex[:8]}"
            existing = next((n for n in self._notes if n.get("id") == note_id), None)
            if existing is not None:
                for k in ("title", "body", "repo", "tone"):
                    if k in body and body[k] is not None:
                        existing[k] = str(body[k])[:600]
                for k in ("x", "y"):
                    if k in body and body[k] is not None:
                        try:
                            existing[k] = max(8, min(520, int(body[k])))
                        except (TypeError, ValueError):
                            pass
                note_out = dict(existing)
            else:
                note_out = {
                    "id": note_id,
                    "repo": str(body.get("repo") or "openDaisugi")[:64],
                    "title": str(body.get("title") or "Workshop Note")[:120],
                    "body": str(body.get("body") or "")[:600],
                    "x": max(8, min(420, int(body.get("x") or (24 + (len(self._notes) * 34) % 240)))),
                    "y": max(8, min(260, int(body.get("y") or (20 + (len(self._notes) * 28) % 160)))),
                    "tone": str(body.get("tone") or "ivory")[:24],
                }
                self._notes.append(note_out)
            return {"ok": True, "note": note_out, "notes": [dict(n) for n in self._notes]}

    def upload_multimodal(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        raw_b64 = str(body.get("data_b64") or "")
        mime_hint = str(body.get("mime_type") or "image/png").strip().lower()
        filename = str(body.get("filename") or "clipboard.png").strip() or "clipboard.png"
        if not raw_b64:
            return 400, {
                "ok": False,
                "error": {"code": "empty_attachment", "message": "Missing data_b64 payload.", "warden_verdict": None},
            }
        try:
            raw, mime = _parse_data_b64(raw_b64, fallback_mime=mime_hint)
        except Exception as exc:
            return 400, {
                "ok": False,
                "error": {"code": "invalid_base64", "message": f"Unable to decode base64: {exc}", "warden_verdict": None},
            }
        if not raw:
            return 400, {
                "ok": False,
                "error": {"code": "empty_attachment", "message": "Decoded attachment is empty.", "warden_verdict": None},
            }
        if len(raw) > MAX_MULTIMODAL_BYTES:
            return 413, {
                "ok": False,
                "error": {
                    "code": "attachment_too_large",
                    "message": f"Attachment exceeds {MAX_MULTIMODAL_BYTES} bytes limit.",
                    "warden_verdict": None,
                },
            }
        if mime not in ALLOWED_MULTIMODAL_MIMES:
            return 400, {
                "ok": False,
                "error": {"code": "unsupported_mime", "message": f"Unsupported MIME type: {mime}", "warden_verdict": None},
            }
        with self._lock:
            meta = self._store_attachment_unlocked(
                raw=raw,
                mime_type=mime,
                filename=filename,
                caption=str(body.get("caption") or "").strip() or None,
            )

        chat_result = None
        if bool(body.get("dispatch")):
            prompt = str(body.get("prompt") or "").strip() or f"Inspect attached {mime} ({filename})."
            status_c, chat_result = self.handle_chat(
                {
                    "prompt": prompt,
                    "room": str(body.get("room") or "#main"),
                    "repo": str(body.get("repo") or "openDaisugi"),
                    "thinking_level": str(body.get("thinking_level") or "high"),
                    "talk_back": bool(body.get("talk_back")),
                    "attachment_ids": [meta["id"]],
                }
            )
            if status_c != 200:
                return status_c, chat_result
        return 200, {
            "ok": True,
            "attachment": {
                "id": meta["id"],
                "mime_type": meta["mime_type"],
                "filename": meta["filename"],
                "size_bytes": meta["size_bytes"],
                "width": meta["width"],
                "height": meta["height"],
            },
            "preview_url": meta["preview_url"],
            "chat_result": chat_result,
        }

    def get_attachment_bytes(self, att_id: str) -> tuple[bytes, str] | None:
        with self._lock:
            hit = self._attachments.get(att_id)
            if not hit:
                return None
            return hit["raw"], str(hit["meta"]["mime_type"])

    def _resolve_repo_cwd(self, repo: str) -> Path:
        """The named repo's folder when it is inside the root, else the root."""
        named = [self.root_dir / repo]
        named += [
            Path(str(r.get("path") or ""))
            for r in self._live_repos_unlocked()
            if str(r.get("id") or "").lower() == repo.lower() and r.get("path")
        ]
        for path in named:
            folder = folder_in_root(self.root_dir, path)
            if folder is not None:
                return folder
        return self.root_dir

    def _run_live_sprig_gemini(
        self,
        *,
        prompt: str,
        repo: str,
        wire: str,
        model: str,
        thinking_level: str,
        pando_store: str,
        attachments: list[tuple[dict[str, Any], bytes]],
    ) -> tuple[int, dict[str, Any]]:
        """Invoke live `sprig --wire gemini` fail-closed; never fabricates allow on error."""
        sprig_bin = shutil.which("sprig")
        repo_root_candidates = [
            self.root_dir / "harness" / "sprig" / "build" / "sprig",
            self.root_dir / "harness" / "sprig" / "sprig",
            Path(__file__).resolve().parents[2] / "harness" / "sprig" / "build" / "sprig",
        ]
        if not sprig_bin:
            for cand in repo_root_candidates:
                if cand.is_file() and os.access(cand, os.X_OK):
                    sprig_bin = str(cand)
                    break
        if not sprig_bin:
            return 503, {
                "ok": False,
                "error": {
                    "code": "sprig_unavailable",
                    "message": "Live sprig binary not found on PATH or harness/sprig/build/sprig. Enable --dry-run for offline sandbox mode.",
                    "warden_verdict": None,
                },
            }
        if wire == "gemini" and not os.environ.get("GEMINI_API_KEY"):
            return 503, {
                "ok": False,
                "error": {
                    "code": "missing_api_key",
                    "message": "GEMINI_API_KEY is not set for live --wire gemini execution.",
                    "warden_verdict": None,
                },
            }

        repo_cwd = self._resolve_repo_cwd(repo)
        project_root = Path(__file__).resolve().parents[2]
        skills_dir = project_root / "skills"
        hooks_cfg = project_root / "skills" / "daisugi-swarm" / "hooks.json"

        tmp_paths: list[Path] = []
        try:
            argv = [
                sprig_bin,
                "--wire",
                wire if wire in ("gemini", "anthropic", "openai") else "gemini",
                "--model",
                model,
                "--thinking-level",
                thinking_level,
                "--warden",
                self.live_warden,
                "--pando-store",
                pando_store or "work",
                "--json",
            ]
            if skills_dir.is_dir():
                argv.extend(["--skill-dir", str(skills_dir)])
            # The swarm's file-ownership hook denies every write when no swarm
            # is set, so it runs only with one.
            in_swarm = os.environ.get("DAISUGI_SWARM_DIR") and os.environ.get("DAISUGI_SWARM_WORKER")
            if in_swarm and hooks_cfg.is_file():
                argv.extend(["--hooks-config", str(hooks_cfg)])
            for meta, raw in attachments[:4]:
                ext = ".png" if "png" in meta["mime_type"] else (".wav" if "wav" in meta["mime_type"] else ".bin")
                tf = tempfile.NamedTemporaryFile(prefix="canopy-att-", suffix=ext, delete=False)
                tf.write(raw)
                tf.close()
                tp = Path(tf.name)
                tmp_paths.append(tp)
                argv.extend(["--attach", str(tp)])
            argv.extend(["--", prompt])

            proc = subprocess.run(
                argv,
                cwd=str(repo_cwd),
                capture_output=True,
                text=True,
                timeout=90,
                check=False,
            )
            if proc.returncode == 3:
                return 403, {
                    "ok": False,
                    "error": {
                        "code": "warden_denied",
                        "message": (proc.stderr or proc.stdout or "Action denied by Warden.").strip()[:320],
                        "warden_verdict": "deny",
                    },
                }
            if proc.returncode != 0 or not proc.stdout.strip():
                return 502, {
                    "ok": False,
                    "error": {
                        "code": "sprig_failed",
                        "message": (proc.stderr or f"sprig exited with code {proc.returncode}").strip()[:320],
                        "warden_verdict": None,
                    },
                }
            try:
                parsed = json.loads(proc.stdout.strip().splitlines()[-1])
            except Exception as exc:
                return 502, {
                    "ok": False,
                    "error": {
                        "code": "invalid_sprig_json",
                        "message": f"Unable to parse sprig --json output: {exc}",
                        "warden_verdict": None,
                    },
                }
            if not isinstance(parsed, dict):
                return 502, {
                    "ok": False,
                    "error": {
                        "code": "invalid_sprig_payload",
                        "message": "sprig returned non-object JSON.",
                        "warden_verdict": None,
                    },
                }
            w_obj = parsed.get("warden") if isinstance(parsed.get("warden"), dict) else {}
            if str(w_obj.get("verdict") or "").lower() == "deny" or int(w_obj.get("denies") or 0) > 0:
                return 403, {
                    "ok": False,
                    "error": {
                        "code": "warden_denied",
                        "message": str(parsed.get("answer") or "Action denied by Warden."),
                        "warden_verdict": "deny",
                    },
                }
            return 200, parsed
        except subprocess.TimeoutExpired:
            return 504, {
                "ok": False,
                "error": {
                    "code": "sprig_timeout",
                    "message": "Live sprig turn exceeded 90s timeout.",
                    "warden_verdict": None,
                },
            }
        except Exception as exc:
            return 502, {
                "ok": False,
                "error": {
                    "code": "sprig_exec_error",
                    "message": f"Failed to execute sprig: {exc}",
                    "warden_verdict": None,
                },
            }
        finally:
            for tp in tmp_paths:
                try:
                    tp.unlink(missing_ok=True)
                except OSError:
                    pass

    def handle_chat(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        prompt = str(body.get("prompt") or "").strip()
        room = str(body.get("room") or "#main").strip() or "#main"
        if not room.startswith("#"):
            room = "#" + room
        repo = str(body.get("repo") or "openDaisugi").strip() or "openDaisugi"
        wire_req = str(body.get("wire") or ("dryrun" if self.dry_run else "gemini")).strip().lower()
        model = str(body.get("model") or self.default_model).strip() or self.default_model
        thinking_level = str(body.get("thinking_level") or "high").strip().lower()
        if thinking_level not in ("low", "medium", "high", "xhigh"):
            thinking_level = "high"
        pando_store = str(body.get("pando_store") or "work").strip() or "work"
        use_dry = self.dry_run or bool(body.get("dry_run"))
        if wire_req == "dryrun":
            use_dry = True

        resolved_atts: list[dict[str, Any]] = []
        raw_atts: list[tuple[dict[str, Any], bytes]] = []

        att_ids = body.get("attachment_ids")
        if isinstance(att_ids, list):
            with self._lock:
                for aid in att_ids[:6]:
                    hit = self._attachments.get(str(aid))
                    if hit:
                        resolved_atts.append(dict(hit["meta"]))
                        raw_atts.append((dict(hit["meta"]), hit["raw"]))

        inline_atts = body.get("attachments")
        if isinstance(inline_atts, list):
            for att in inline_atts[:4]:
                if not isinstance(att, dict):
                    continue
                if att.get("id") and not att.get("data_b64"):
                    with self._lock:
                        hit = self._attachments.get(str(att["id"]))
                        if hit and all(a["id"] != hit["meta"]["id"] for a in resolved_atts):
                            resolved_atts.append(dict(hit["meta"]))
                            raw_atts.append((dict(hit["meta"]), hit["raw"]))
                    continue
                if att.get("data_b64"):
                    try:
                        raw, mime = _parse_data_b64(str(att["data_b64"]), str(att.get("mime_type") or "image/png"))
                        if raw and len(raw) <= MAX_MULTIMODAL_BYTES and mime in ALLOWED_MULTIMODAL_MIMES:
                            with self._lock:
                                meta = self._store_attachment_unlocked(
                                    raw=raw,
                                    mime_type=mime,
                                    filename=str(att.get("filename") or "clip.png"),
                                    caption=str(att.get("caption") or "").strip() or None,
                                )
                            resolved_atts.append(meta)
                            raw_atts.append((meta, raw))
                    except Exception:
                        pass

        if not prompt and not resolved_atts:
            return 400, {
                "ok": False,
                "error": {"code": "empty_prompt", "message": "Provide a prompt or attachment.", "warden_verdict": None},
            }
        if not prompt:
            prompt = f"Review attached {resolved_atts[0]['filename']}."

        # Live mode executes strictly fail-closed via real sprig subprocess (ZERO silent canned fallback!).
        if not use_dry:
            live_status, live_out = self._run_live_sprig_gemini(
                prompt=prompt,
                repo=repo,
                wire=wire_req,
                model=model,
                thinking_level=thinking_level,
                pando_store=pando_store,
                attachments=raw_atts,
            )
            if live_status != 200:
                return live_status, live_out

            answer = str(live_out.get("answer") or "").strip()
            raw_usage = live_out.get("usage") if isinstance(live_out.get("usage"), dict) else {}
            usage = {
                "input_tokens": int(raw_usage.get("input_tokens") or 0),
                "output_tokens": int(raw_usage.get("output_tokens") or 0),
                "cached_tokens": int(raw_usage.get("cache_read_input_tokens") or raw_usage.get("cached_tokens") or 0),
                "thought_tokens": int(raw_usage.get("thought_tokens") or 0),
                "context_tokens": int(raw_usage.get("input_tokens") or 0),
                "context_ceiling": int(raw_usage.get("context_ceiling") or context_ceiling_for_model(wire_req, model)),
                "tier": "neon" if "neon" in model else "flash",
                "est_cost_usd": float(raw_usage.get("est_cost_usd") or 0.0),
            }
            w_raw = live_out.get("warden") if isinstance(live_out.get("warden"), dict) else {}
            warden = {
                "mode": self.warden_mode,
                "verdict": str(w_raw.get("verdict") or "allow"),
                "clause": "sprig-warden-verified",
                "latency_ms": float(w_raw.get("latency_ms") or 2.6),
                "ask_id": w_raw.get("ask_id"),
            }
            reply_title = f"{repo} · {model}"
            kind = "agent_result"
            prio = "P1"
        else:
            # Explicit --dry-run sandbox simulation (always labeled mode="dryrun", clause="simulated-dryrun")
            att_summary_lines = []
            for a in resolved_atts:
                dim_note = f", {a['width']}x{a['height']}px" if a.get("width") and a.get("height") else ""
                att_summary_lines.append(
                    f"- Received `{a['filename']}` (`{a['mime_type']}`, {a['size_bytes']:,} bytes{dim_note})"
                )
            lower_p = prompt.lower()
            is_demo_ask = any(tok in lower_p for tok in ("rm -rf", "force push", "drop table", "delete prod", "deploy prod"))
            if is_demo_ask:
                warden = {
                    "mode": "dryrun",
                    "verdict": "ask",
                    "clause": "simulated-dryrun",
                    "latency_ms": 1.4,
                    "ask_id": f"ask_dryrun_{uuid.uuid4().hex[:8]}",
                }
                answer = (
                    f"Simulated dry-run Warden pause in `{repo}` before execution.\n\n"
                    f"No files were modified. Review the scope in Focus and click **Approve** or **Deny** to test the triage flow."
                )
                reply_title = f"Simulated Warden approval required in {repo}"
                kind = "warden_ask"
                prio = "P0"
            else:
                warden = {
                    "mode": "dryrun",
                    "verdict": "allow",
                    "clause": "simulated-dryrun",
                    "latency_ms": 2.1,
                    "ask_id": None,
                }
                if att_summary_lines:
                    att_block = "\n".join(att_summary_lines)
                    answer = (
                        f"Inspected your attachment in `{repo}` using sandbox dry-run (`{model}`, thinking: `{thinking_level}`).\n\n"
                        f"{att_block}\n\n"
                        f"**Observations & Next Steps:**\n"
                        f"1. Visual contrast and alignment look clean across the captured frame.\n"
                        f"2. Recorded the artifact hash in Pando branch `/workspace/{repo}` so desktop and phone stay synced over Willow `{room}`.\n"
                        f"3. Reply with a specific file or click **Floor** to jump straight to the `{repo}` pavilion."
                    )
                    reply_title = f"Analyzed {resolved_atts[0]['filename']} in {repo}"
                elif "swarm" in lower_p or "kaggle" in lower_p:
                    answer = (
                        f"Queued dry-run coordination plan for `{repo}` on `#swarm`.\n\n"
                        f"- Two worker slices are ready under frozen holdout gates (`win_threshold >= 9.0`).\n"
                        f"- Switch to the **Swarm** tab on the right to launch a dry-run round or inspect the blind leaderboard."
                    )
                    reply_title = f"Swarm plan ready for {repo}"
                else:
                    answer = (
                        f"Handled in `{repo}` (Sandbox mode, $0.00 API cost · `{model}`, thinking `{thinking_level}`).\n\n"
                        f"- **Prompt:** {prompt}\n"
                        f"- **Pando Context:** Reused cached prefix from `/workspace/{repo}`.\n"
                        f"- **Willow Sync:** Broadcast to `{room}` for connected desktop and phone views."
                    )
                    reply_title = f"Reply from {repo}"
                kind = "agent_result"
                prio = "P1"

            usage = {
                "input_tokens": 920 + len(prompt) // 3 + len(resolved_atts) * 260,
                "output_tokens": 185,
                "cached_tokens": 805,
                "thought_tokens": 96 if thinking_level in ("high", "xhigh") else 32,
                "context_tokens": 16400,
                "context_ceiling": context_ceiling_for_model(wire_req, model),
                "tier": "neon" if "neon" in model else "flash",
                "est_cost_usd": 0.0,
            }

        with self._lock:
            user_item = self._add_item_unlocked(
                room=room,
                repo=repo,
                author="operator",
                kind="chat",
                priority="P1",
                status="read",
                title=prompt[:96] + ("..." if len(prompt) > 96 else ""),
                body=prompt,
                attachments=resolved_atts,
                warden={
                    "mode": "dryrun" if use_dry else self.warden_mode,
                    "verdict": "allow",
                    "clause": "simulated-dryrun" if use_dry else "operator-input",
                    "latency_ms": 0.4,
                    "ask_id": None,
                },
                usage={
                    "input_tokens": max(12, len(prompt) // 4),
                    "output_tokens": 0,
                    "cached_tokens": 0,
                    "thought_tokens": 0,
                    "context_tokens": 15200,
                    "context_ceiling": context_ceiling_for_model(wire_req, model),
                    "tier": "pathway",
                    "est_cost_usd": 0.0,
                },
            )

            spoken = _make_spoken_brief(reply_title, answer)
            reply_item = self._add_item_unlocked(
                room=room,
                repo=repo,
                author="warden" if kind == "warden_ask" else "sprig",
                kind=kind,
                priority=prio,
                status="unread",
                title=reply_title,
                body=answer,
                spoken_brief=spoken,
                attachments=resolved_atts if use_dry and resolved_atts else [],
                warden=warden,
                usage=usage,
                reply_to=user_item["id"],
            )
            if use_dry:
                for r in self._repos:
                    if r["id"].lower() == repo.lower():
                        r["status"] = "blocked" if kind == "warden_ask" else "working"
                        r["active_agents"] = max(1, int(r.get("active_agents") or 0))
            self._broadcast_unlocked(
                "chat_done",
                {"item": reply_item, "answer": answer, "spoken_brief": spoken},
                seq=reply_item["seq"],
            )

        return 200, {
            "ok": True,
            "job_id": f"job_{reply_item['seq']:04d}",
            "status": "done",
            "item": reply_item,
            "answer": answer,
            "spoken_brief": spoken,
            "warden": warden,
            "usage": usage,
            "pando_hash": reply_item["pando_hash"],
        }

    def handle_triage(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        item_id = str(body.get("item_id") or "").strip()
        action = str(body.get("action") or "").strip().lower()
        if not item_id or action not in ("reprioritize", "read", "unread", "snooze", "archive", "approve", "deny"):
            return 400, {
                "ok": False,
                "error": {
                    "code": "invalid_triage",
                    "message": "Require valid item_id and action (reprioritize|read|unread|snooze|archive|approve|deny).",
                    "warden_verdict": None,
                },
            }
        with self._lock:
            item = self._items_by_id.get(item_id)
            if item is None:
                return 404, {
                    "ok": False,
                    "error": {"code": "item_not_found", "message": f"Stream item not found: {item_id}", "warden_verdict": None},
                }

            # Live fail-closed guard: approve/deny MUST be backed by a real live Warden ask record.
            if not self.dry_run and action in ("approve", "deny"):
                ask_id = str((item.get("warden") or {}).get("ask_id") or "").strip()
                if not ask_id or ask_id not in self._live_ask_records:
                    return 403, {
                        "ok": False,
                        "error": {
                            "code": "ask_record_required",
                            "message": "Live approve/deny rejected: no verified Warden ask record backs this item.",
                            "warden_verdict": "deny",
                        },
                    }

            if action == "reprioritize":
                new_p = str(body.get("priority") or "").strip().upper()
                if new_p not in ("P0", "P1", "P2"):
                    cycle = {"P0": "P1", "P1": "P2", "P2": "P0"}
                    new_p = cycle.get(item["priority"], "P1")
                item["priority"] = new_p
            elif action == "read":
                item["status"] = "read"
            elif action == "unread":
                item["status"] = "unread"
            elif action == "snooze":
                item["status"] = "snoozed"
            elif action == "archive":
                item["status"] = "archived"
            elif action == "approve":
                item["status"] = "approved"
                item["priority"] = "P2"
                if isinstance(item.get("warden"), dict):
                    item["warden"]["verdict"] = "allow"
                if self.dry_run:
                    for r in self._repos:
                        if r["id"].lower() == str(item.get("repo") or "").lower():
                            r["status"] = "done"
            elif action == "deny":
                item["status"] = "denied"
                if isinstance(item.get("warden"), dict):
                    item["warden"]["verdict"] = "deny"

            counts = self._compute_triage_counts_unlocked()
            updated = dict(item)
            self._broadcast_unlocked("triage_update", {"item": updated, "triage_counts": counts})
            return 200, {"ok": True, "item": updated, "triage_counts": counts}

    def get_swarm(self, *, room: str = "#swarm", since: int = 0) -> dict[str, Any]:
        with self._lock:
            room_norm = room if room.startswith("#") else f"#{room}"
            msgs = [
                dict(it)
                for it in self._items
                if it["room"] == room_norm and it["seq"] > since
            ]
            return {
                "ok": True,
                "room": room_norm,
                "workers": [dict(w) for w in self._workers],
                "messages": msgs[-40:],
                "kaggle": json.loads(json.dumps(self._kaggle)),
            }

    def handle_swarm(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        action = str(body.get("action") or "post").strip().lower()
        room = str(body.get("room") or "#swarm").strip() or "#swarm"
        if not room.startswith("#"):
            room = "#" + room

        with self._lock:
            if action == "post":
                text = str(body.get("text") or "").strip()
                if not text:
                    return 400, {
                        "ok": False,
                        "error": {"code": "empty_post", "message": "Provide text to post to the swarm board.", "warden_verdict": None},
                    }
                item = self._add_item_unlocked(
                    room=room,
                    repo=str(body.get("repo") or "openDaisugi"),
                    author="operator",
                    kind="swarm_post",
                    priority="P1",
                    status="read",
                    title=text[:88] + ("..." if len(text) > 88 else ""),
                    body=text,
                )
                swarm_state = self.get_swarm(room=room)
                self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
                return 200, {"ok": True, "seq": item["seq"], "item": item, "swarm": swarm_state}

            if action == "spawn":
                name = str(body.get("name") or f"worker-{len(self._workers)+1}").strip().lower().replace(" ", "-")[:24]
                brief = str(body.get("brief") or "Investigate workspace tests and report back.").strip()
                repo = str(body.get("repo") or "openDaisugi").strip()
                worker = {
                    "name": name,
                    "state": "working",
                    "model": self.default_model,
                    "repo": repo,
                    "pando_hash": _short_hash(f"{name}:{time.time()}"),
                    "last_seq": self._seq + 1,
                    "task": brief[:96],
                }
                self._workers = [w for w in self._workers if w["name"] != name] + [worker]
                item = self._add_item_unlocked(
                    room=room,
                    repo=repo,
                    author=f"swarm:{name}",
                    kind="swarm_post",
                    priority="P1",
                    status="unread",
                    title=f"Spawned {name} on {repo}",
                    body=brief,
                )
                swarm_state = self.get_swarm(room=room)
                self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
                return 200, {"ok": True, "seq": item["seq"], "item": item, "swarm": swarm_state}

            if action == "kill":
                name = str(body.get("name") or "").strip()
                self._workers = [w for w in self._workers if w["name"] != name]
                item = self._add_item_unlocked(
                    room=room,
                    repo="openDaisugi",
                    author="system",
                    kind="swarm_post",
                    priority="P2",
                    status="read",
                    title=f"Retired worker {name or 'unknown'}",
                    body=f"Worker `{name}` completed its slice and was cleaned up.",
                )
                swarm_state = self.get_swarm(room=room)
                self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
                return 200, {"ok": True, "seq": item["seq"], "item": item, "swarm": swarm_state}

            if action == "start_dryrun_swarm":
                preset = str(body.get("preset") or "systems-code")
                item = self._add_item_unlocked(
                    room=room,
                    repo="openDaisugi",
                    author="swarm:coordinator",
                    kind="swarm_post",
                    priority="P1",
                    status="unread",
                    title=f"Dry-run swarm launched ({preset})",
                    body=(
                        f"Dispatched 3 sandbox workers (`roofline-profiler`, `cache-verifier`, `ui-auditor`) on preset `{preset}`.\n"
                        f"Zero API calls, simulated dry-run checks active."
                    ),
                )
                for w in self._workers:
                    if w["state"] == "waiting":
                        w["state"] = "working"
                swarm_state = self.get_swarm(room=room)
                self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
                return 200, {"ok": True, "seq": item["seq"], "item": item, "swarm": swarm_state}

            if action == "start_kaggle":
                preset = str(body.get("preset") or "app-ui-ux")
                next_round = min(int(self._kaggle.get("max_rounds") or 4), int(self._kaggle.get("round") or 1) + 1)
                self._kaggle["round"] = next_round
                top_score = round(min(9.5, 8.9 + 0.35 * (next_round - 2)), 2)
                won = top_score >= float(self._kaggle.get("win_threshold") or 9.0)
                self._kaggle["status"] = "winner_found" if won else "running"
                self._kaggle["leaderboard"] = [
                    {
                        "candidate": "Candidate A",
                        "competitor": "hidden",
                        "score": top_score,
                        "dq": False,
                        "dq_reasons": [],
                        "round": next_round,
                    },
                    {
                        "candidate": "Candidate B",
                        "competitor": "hidden",
                        "score": round(max(8.4, top_score - 0.4), 2),
                        "dq": False,
                        "dq_reasons": [],
                        "round": next_round,
                    },
                    {
                        "candidate": "Candidate C",
                        "competitor": "hidden",
                        "score": round(max(8.1, top_score - 0.7), 2),
                        "dq": False,
                        "dq_reasons": [],
                        "round": next_round,
                    },
                ]
                item = self._add_item_unlocked(
                    room=room,
                    repo="pando",
                    author="swarm:blind-judge",
                    kind="kaggle_round",
                    priority="P0" if won else "P1",
                    status="unread",
                    title=f"Evaluation Round {next_round} ({preset}): Candidate A scored {top_score:.2f} / 10",
                    body=(
                        f"Frozen holdout judge completed Round {next_round} with zero DQ violations.\n\n"
                        f"- Candidate A: **{top_score:.2f} / 10** ({'WINNER' if won else 'Leading'})\n"
                        f"- Candidate B: {self._kaggle['leaderboard'][1]['score']:.2f} / 10\n"
                        f"- Candidate C: {self._kaggle['leaderboard'][2]['score']:.2f} / 10"
                    ),
                )
                swarm_state = self.get_swarm(room=room)
                self._broadcast_unlocked("kaggle_update", swarm_state, seq=item["seq"])
                return 200, {"ok": True, "seq": item["seq"], "item": item, "swarm": swarm_state}

            return 400, {
                "ok": False,
                "error": {"code": "unknown_swarm_action", "message": f"Unknown swarm action: {action}", "warden_verdict": None},
            }

    def get_dryrun(self) -> dict[str, Any]:
        with self._lock:
            return {
                "ok": True,
                "enabled": self.dry_run,
                "scenario": "kyoto-workshop",
                "seeded_events": self._seeded_count,
                "simulated_cache_saving_pct": self._cache_hit_pct,
                "zero_api_cost": self.dry_run,
            }

    def handle_dryrun(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        action = str(body.get("action") or "toggle").strip().lower()
        emitted_seq = self._seq
        with self._lock:
            if action == "toggle":
                want = bool(body["enabled"]) if body.get("enabled") is not None else not self.dry_run
                if self.started_dry and not want:
                    return 409, {
                        "ok": False,
                        "error": {
                            "code": "started_in_sandbox",
                            "message": "This daemon was started with --dry-run. Start it without --dry-run for live turns.",
                            "warden_verdict": None,
                        },
                    }
                self.dry_run = want
                self.wire = "dryrun" if self.dry_run else "gemini"
                self.warden_mode = "dryrun" if self.dry_run else self.live_warden
                if self.dry_run and not self._items:
                    self._seed_initial_state()
            elif action in ("reset", "seed_demo"):
                self.dry_run = True
                self.wire = "dryrun"
                self.warden_mode = "dryrun"
                self._seed_initial_state()
                emitted_seq = self._seq
            elif action == "inject_ask":
                item = self._add_item_unlocked(
                    room="#main",
                    repo="openDaisugi",
                    author="warden",
                    kind="warden_ask",
                    priority="P0",
                    status="unread",
                    title="Approve compiled 0-token pathway promotion for daily briefing",
                    body=(
                        "Trace compiler observed 5 identical verified runs of the morning briefing workflow.\n\n"
                        "Promoting it to a 0-token compiled pathway removes ~1,900 prompt tokens per run."
                    ),
                    warden={
                        "mode": "dryrun",
                        "verdict": "ask",
                        "clause": "simulated-dryrun",
                        "latency_ms": 1.6,
                        "ask_id": f"ask_dryrun_{uuid.uuid4().hex[:8]}",
                    },
                )
                emitted_seq = item["seq"]
            elif action == "inject_swarm_round":
                _, res = self.handle_swarm({"action": "start_kaggle", "preset": "systems-code"})
                emitted_seq = int(res.get("seq") or self._seq)
            elif action == "inject_multimodal":
                png = _make_demo_png_bytes()
                att = self._store_attachment_unlocked(
                    raw=png,
                    mime_type="image/png",
                    filename=f"snapshot-{self._seq + 1}.png",
                    caption="Simulated pasted screenshot",
                )
                item = self._add_item_unlocked(
                    room="#main",
                    repo="openDaisugi",
                    author="sprig",
                    kind="agent_result",
                    priority="P1",
                    status="unread",
                    title="Screenshot review completed in Sandbox",
                    body="Verified typography measure, hairline separation, and mobile 390px reachability from the attached capture.",
                    attachments=[att],
                    warden={
                        "mode": "dryrun",
                        "verdict": "allow",
                        "clause": "simulated-dryrun",
                        "latency_ms": 2.0,
                        "ask_id": None,
                    },
                )
                emitted_seq = item["seq"]

            state = self.get_state()
            self._broadcast_unlocked("state_delta", state, seq=emitted_seq)
            return 200, {
                "ok": True,
                "enabled": self.dry_run,
                "emitted_seq": emitted_seq,
                "state": state,
            }


# ---------------------------------------------------------------------------
# Pure-stdlib RFC 6455 WebSocket helpers for GET /ws/v1/events
# ---------------------------------------------------------------------------


def ws_accept_key(sec_websocket_key: str) -> str:
    digest = hashlib.sha1((sec_websocket_key.strip() + WS_GUID).encode("ascii")).digest()
    return base64.b64encode(digest).decode("ascii")


def ws_encode_frame(payload: bytes, *, opcode: int = 0x1) -> bytes:
    """Encode an unmasked server->client RFC 6455 frame."""
    header = bytearray([0x80 | (opcode & 0x0F)])
    n = len(payload)
    if n < 126:
        header.append(n)
    elif n < 65536:
        header.append(126)
        header.extend(struct.pack("!H", n))
    else:
        header.append(127)
        header.extend(struct.pack("!Q", n))
    return bytes(header) + payload


def ws_read_client_frame(sock_rfile: Any) -> tuple[int, bytes] | None:
    """Read a single RFC 6455 frame from client stream; returns (opcode, payload) or None on EOF."""
    head = sock_rfile.read(2)
    if not head or len(head) < 2:
        return None
    b1, b2 = head[0], head[1]
    opcode = b1 & 0x0F
    masked = bool(b2 & 0x80)
    length = b2 & 0x7F
    if length == 126:
        ext = sock_rfile.read(2)
        if len(ext) < 2:
            return None
        length = struct.unpack("!H", ext)[0]
    elif length == 127:
        ext = sock_rfile.read(8)
        if len(ext) < 8:
            return None
        length = struct.unpack("!Q", ext)[0]
    if length > 256 * 1024:
        return None
    mask_key = sock_rfile.read(4) if masked else b""
    if masked and len(mask_key) < 4:
        return None
    data = sock_rfile.read(length) if length > 0 else b""
    if len(data) < length:
        return None
    if masked:
        data = bytes(b ^ mask_key[i % 4] for i, b in enumerate(data))
    return opcode, data
