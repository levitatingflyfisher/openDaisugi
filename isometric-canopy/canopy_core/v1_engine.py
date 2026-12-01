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
import concurrent.futures
import errno
import hashlib
import json
import os
import queue
import re
import shutil
import struct
import subprocess
import tempfile
import threading
import time
import urllib.parse
import uuid
import zlib
from pathlib import Path
from typing import Any, Callable

from .hygiene import (
    folder_in_root,
    read_jsonl_in_root,
    scrub_recursive,
    terminate_process_cleanly,
    utc_now_iso,
)
from .pando_tree import validate_branch, validate_store
from .world import is_auxiliary_workspace_dir, scan_world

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
_PANDO_FULL_SCAN_MAX_BYTES = 256 * 1024  # Full-read small/test stores; tail-seek huge stores
_PANDO_TAIL_READ_BYTES = 64 * 1024  # Bounded tail read per branch for huge JSONL stores
VALID_PROVENANCES = frozenset(
    {"warden-hook", "pane-poll", "dryrun", "canopy-worker", "pando-store", "git", "unknown"}
)
SUPPORTED_WIRES = ("gemini", "anthropic", "openai", "claude-code")
# A worker runs with nobody at a pane, and on most wires it costs money.
MAX_LIVE_WORKERS = 4
MAX_IMPORT_BYTES = 256 * 1024 * 1024
WORKER_TIMEOUT_SEC = 15 * 60.0
# What a worker gets from the daemon's environment, besides its wire's own key.
WORKER_ENV = frozenset(
    {
        "PATH",
        "HOME",
        "USER",
        "LOGNAME",
        "SHELL",
        "LANG",
        "TZ",
        "TERM",
        "TMPDIR",
        "XDG_RUNTIME_DIR",
        "XDG_DATA_HOME",
        "XDG_CONFIG_HOME",
        "XDG_CACHE_HOME",
        "XDG_STATE_HOME",
        "SSL_CERT_FILE",
        "SSL_CERT_DIR",
        "HTTP_PROXY",
        "HTTPS_PROXY",
        "NO_PROXY",
        "http_proxy",
        "https_proxy",
        "no_proxy",
        "OPENDAISUGI_HOME",
        "DAISUGI_SWARM_DIR",
        "DAISUGI_SWARM_WORKER",
        # The warden reads these: whether it is in a fence, and the model it asks.
        "DAISUGI_FENCED",
        "OPENDAISUGI_LLM_BACKEND",
        "OPENDAISUGI_LLM_CHECK_MODEL",
        "OPENDAISUGI_LLM_TIMEOUT",
    }
)
WIRE_ENV: dict[str, tuple[str, ...]] = {
    "gemini": ("GEMINI_API_KEY", "GOOGLE_API_KEY", "GEMINI_BASE_URL"),
    "anthropic": ("ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL"),
    "openai": ("OPENAI_API_KEY", "OPENAI_BASE_URL"),
    "claude-code": ("ANTHROPIC_API_KEY", "CLAUDE_CONFIG_DIR"),
}
WIRE_DEFAULT_MODELS: dict[str, str] = {
    "gemini": "gemini-4-neon",
    "anthropic": "claude-sonnet",
    "openai": "gpt-5-codex",
    "claude-code": "claude-sonnet",
}
LOCAL_OLLAMA_BASE_URL = "http://127.0.0.1:11434/v1"
LOCAL_DEFAULT_MODEL = "gemma4:e4b"
WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
_WILLOW_ROOM_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$")
_IMPORT_LOGGED_RE = re.compile(r"^logged: (\d+) message", re.MULTILINE)
_IMPORT_HAD_RE = re.compile(r"^already in the store: (\d+) message", re.MULTILINE)
_IMPORT_PIECES_RE = re.compile(r"^pieces: (\d+) \(new: (\d+)\)", re.MULTILINE)


def normalize_wire_spec(
    raw_wire: str | None,
    *,
    model: str | None = None,
    base_url: str | None = None,
    default_wire: str = "gemini",
) -> tuple[str | None, str, str]:
    """Normalize a wire name, base_url, and default model. Returns (None, '', '') on invalid wire."""
    w = (raw_wire or default_wire or "gemini").strip().lower()
    url = (base_url or "").strip()
    m = (model or "").strip()
    if w in ("local", "ollama"):
        w = "openai"
        if not url:
            url = LOCAL_OLLAMA_BASE_URL
        if not m:
            m = LOCAL_DEFAULT_MODEL
    elif w == "claude":
        w = "anthropic"
    elif w == "codex":
        w = "openai"
    if w not in SUPPORTED_WIRES:
        return None, "", ""
    if not m:
        if w == "openai" and url:
            m = LOCAL_DEFAULT_MODEL
        else:
            m = WIRE_DEFAULT_MODELS.get(w, "gemini-4-neon")
    return w, m, url


def _error(code: str, message: str) -> dict[str, Any]:
    return {"ok": False, "error": {"code": code, "message": message, "warden_verdict": None}}


def _is_loopback_url(url: str) -> bool:
    try:
        parsed = urllib.parse.urlsplit(url)
        return (
            parsed.scheme in ("http", "https")
            and parsed.username is None
            and parsed.hostname in ("localhost", "127.0.0.1", "::1")
        )
    except ValueError:
        return False


def warden_result(raw: Any, mode: str) -> dict[str, Any]:
    """What the warden said about a turn, and ``unknown`` when it said nothing.

    Sprig writes ``allow`` for a turn with no tool call too, so an allow counts
    only with at least one check behind it.
    """
    w = raw if isinstance(raw, dict) else {}
    verdict = str(w.get("verdict") or "").lower()
    checks = w.get("checks") if isinstance(w.get("checks"), int) else 0
    checked = verdict in ("ask", "deny") or (verdict == "allow" and checks > 0 and mode != "off")
    latency = w.get("latency_ms")
    return {
        "mode": mode,
        "verdict": verdict if checked else "unknown",
        "clause": "sprig-warden-verified" if checked else "not-checked",
        "latency_ms": float(latency) if isinstance(latency, (int, float)) else None,
        "ask_id": w.get("ask_id"),
    }


def context_ceiling_for_model(wire: str = "gemini", model: str = "gemini-4-neon") -> int:
    """Match harness/sprig/context_ceiling.go defaults across wires and models."""
    w = (wire or "").strip().lower()
    m = (model or "").strip().lower()
    if w == "gemini" or "gemini" in m or w == "agy":
        return 1_000_000
    if "anthropic" in w or (w != "claude-code" and "claude" in m):
        if "1m" in m or any(
            marker in m
            for marker in ("opus-4-6", "opus-4.6", "opus-4-7", "opus-4.7", "sonnet-5", "haiku-5")
        ):
            return 950_000
        return 180_000
    if w == "claude-code":
        return 180_000
    if w == "openai" or "gpt-" in m or "codex" in m:
        return 240_000
    return 150_000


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
    return (
        b"\x89PNG\r\n\x1a\n" + _chunk(b"IHDR", ihdr) + _chunk(b"IDAT", idat) + _chunk(b"IEND", b"")
    )


def _short_hash(seed: str) -> str:
    return hashlib.sha256(seed.encode("utf-8")).hexdigest()[:12]


def _pando_stat_sig(path: Path) -> tuple[int, int]:
    try:
        st = path.stat()
        return (st.st_mtime_ns, st.st_size)
    except OSError:
        return (0, 0)


def _pando_dir_jsonl_sig(directory: Path) -> tuple[int, tuple[tuple[str, int, int], ...]]:
    try:
        dir_mtime = directory.stat().st_mtime_ns
    except OSError:
        return (0, ())
    entries: list[tuple[str, int, int]] = []
    try:
        with os.scandir(directory) as it:
            for ent in it:
                if ent.name.endswith(".jsonl") and ent.is_file():
                    try:
                        st = ent.stat()
                        entries.append((ent.name, st.st_mtime_ns, st.st_size))
                    except OSError:
                        continue
    except OSError:
        return (dir_mtime, ())
    entries.sort(key=lambda item: item[0])
    return (dir_mtime, tuple(entries))


def _pando_branch_fingerprint(
    branch_dir: Path,
) -> tuple[
    tuple[int, int],
    tuple[int, tuple[tuple[str, int, int], ...]],
    tuple[int, tuple[tuple[str, int, int], ...]],
]:
    return (
        _pando_stat_sig(branch_dir / "view.json"),
        _pando_dir_jsonl_sig(branch_dir / "main"),
        _pando_dir_jsonl_sig(branch_dir / "tree"),
    )


def _read_tail_bytes(path: Path, max_bytes: int = _PANDO_TAIL_READ_BYTES) -> bytes:
    """Read at most the trailing `max_bytes` of `path` in O(1) via seek."""
    try:
        size = path.stat().st_size
        with path.open("rb") as fh:
            if size > max_bytes:
                fh.seek(size - max_bytes)
                raw = fh.read(max_bytes)
                # Drop partial leading line when seeking into the middle of a file.
                nl = raw.find(b"\n")
                return raw[nl + 1 :] if nl >= 0 else raw
            return fh.read(max_bytes)
    except OSError:
        return b""


def _plain_text(text: str) -> str:
    """One line of text without the Markdown marks a voice or a list row cannot show."""
    lines = (
        line.strip().lstrip("#*->` ")
        for line in (text or "").splitlines()
        if line.strip() and not line.strip().startswith("```")
    )
    # Neither part may hold its own opening mark, so a run of them is read once.
    plain = re.sub(r"\[([^\[\]]+)\]\([^()\s]+\)", r"\1", " ".join(lines))
    return plain.replace("**", "").replace("`", "").strip()


def _make_spoken_brief(title: str, body: str) -> str:
    """The title and the first two sentences of the body. A full stop ends a
    sentence only before a space, so 9.25 and v1.py stay whole."""
    title = _plain_text(title)
    first = " ".join(re.split(r"(?<=[.!?])\s+", _plain_text(body))[:2])
    if not first:
        return title or "Update ready in Canopy."
    if len(first) > 220:
        first = first[:217].rstrip() + "..."
    elif first[-1] not in ".!?":
        first += "."
    if not title or title.lower() in first.lower():
        return first
    return f"{title}{'' if title[-1] in '.!?' else '.'} {first}"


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
        daisugi_bin: str | Path | None = None,
        pando_dir: str | Path | None = None,
        sprig_bin: str | Path | None = None,
        home_dir: Path | None = None,
        state_ttl_sec: float = 20.0,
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
        self._explicit_daisugi_bin = str(daisugi_bin).strip() if daisugi_bin else None
        # Where a request may send a worker, besides this machine.
        self._started_base_urls = {
            os.environ.get(k, "").strip().rstrip("/")
            for k in ("GEMINI_BASE_URL", "ANTHROPIC_BASE_URL", "OPENAI_BASE_URL")
        } - {""}
        self._explicit_pando_dir = Path(pando_dir).expanduser() if pando_dir else None
        self._explicit_sprig_bin = str(sprig_bin).strip() if sprig_bin else None
        self._home_dir = Path(home_dir).expanduser() if home_dir else None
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
        self._worker_procs: dict[str, subprocess.Popen[str]] = {}
        self._worker_killed: set[int] = set()
        self._ingested_willow_events: set[str] = set()
        self._direct_world_cache: tuple[float, dict[str, Any]] | None = None
        self._state_ttl_sec = max(1.0, float(state_ttl_sec))
        self._pando_io_lock = threading.Lock()
        self._pando_branch_cache: dict[str, tuple[Any, dict[str, Any], str]] = {}
        self._live_pando_cache: dict[str, Any] | None = None
        self._live_pando_ts: float = 0.0
        self._live_pando_version: int = 0
        self._live_pando_refreshing: bool = False
        self._live_pando_ready = threading.Event()
        self._state_mut_version: int = 0
        self._state_snapshot: tuple[tuple[Any, ...], dict[str, Any]] | None = None
        self._v1_bg_closed: bool = False
        self._v1_bg_pool = concurrent.futures.ThreadPoolExecutor(
            max_workers=1,
            thread_name_prefix="canopy-v1-bg",
        )
        self._kaggle: dict[str, Any] = {
            "run_id": None,
            "round": 1,
            "max_rounds": 4,
            "win_threshold": 9.0,
            "status": "idle",
            "leaderboard": [],
        }
        self._pando_tree: list[dict[str, Any]] = []
        self._pando_root_hash = _short_hash("pando-root-initial") if self.dry_run else ""
        self._pando_nodes = 42 if self.dry_run else 0
        self._compiled_pathways = 12 if self.dry_run else 0
        self._cache_hit_pct = 87.55 if self.dry_run else 0.0
        self._seeded_count = 0
        self._repos: list[dict[str, Any]] = _build_default_repos() if self.dry_run else []
        self._rooms_meta: dict[str, dict[str, Any]] = (
            {
                "#main": {
                    "id": "#main",
                    "kind": "singleplayer",
                    "peers": 1,
                    "label": "Main Stream",
                },
                "#swarm": {"id": "#swarm", "kind": "swarm", "peers": 4, "label": "Swarm Board"},
                "#family": {
                    "id": "#family",
                    "kind": "multiplayer",
                    "peers": 2,
                    "label": "Shared Room",
                },
            }
            if self.dry_run
            else {
                "#main": {
                    "id": "#main",
                    "kind": "singleplayer",
                    "peers": 1,
                    "label": "Main Stream",
                },
                "#swarm": {"id": "#swarm", "kind": "swarm", "peers": 1, "label": "Swarm Board"},
            }
        )
        if self.dry_run:
            self._seed_initial_state()

    def shutdown(self) -> None:
        """Terminate any live background swarm worker process groups cleanly."""
        with self._pando_io_lock:
            self._v1_bg_closed = True
        try:
            self._v1_bg_pool.shutdown(wait=False, cancel_futures=True)
        except TypeError:
            self._v1_bg_pool.shutdown(wait=False)
        with self._lock:
            procs = list(self._worker_procs.values())
            for p in procs:
                if getattr(p, "pid", None) is not None:
                    self._worker_killed.add(int(p.pid))
            self._worker_procs.clear()
        for p in procs:
            terminate_process_cleanly(p, grace_sec=0.5)

    def _next_seq_unlocked(self) -> int:
        self._seq += 1
        return self._seq

    def _broadcast_unlocked(
        self, ev_type: str, payload: dict[str, Any], seq: int | None = None
    ) -> None:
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
                "verdict": "unknown",
                "clause": "not-checked",
                "latency_ms": None,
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
                "input_tokens": 1240 if self.dry_run else 0,
                "output_tokens": 310 if self.dry_run else 0,
                "cached_tokens": 1085 if self.dry_run else 0,
                "thought_tokens": 140 if self.dry_run else 0,
                "context_tokens": 14800 if self.dry_run else 0,
                "context_ceiling": DEFAULT_CONTEXT_CEILING,
                "tier": "neon",
                "est_cost_usd": 0.0,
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
            self._compiled_pathways = 12
            self._cache_hit_pct = 87.55
            self._repos = _build_default_repos()
            self._rooms_meta = {
                "#main": {
                    "id": "#main",
                    "kind": "singleplayer",
                    "peers": 1,
                    "label": "Main Stream",
                },
                "#swarm": {"id": "#swarm", "kind": "swarm", "peers": 4, "label": "Swarm Board"},
                "#family": {
                    "id": "#family",
                    "kind": "multiplayer",
                    "peers": 2,
                    "label": "Shared Room",
                },
            }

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
                    "wire": "dryrun",
                    "model": "gemini-4-neon",
                    "repo": "sprig",
                    "pando_hash": _short_hash("w-sprig"),
                    "last_seq": 3,
                    "task": "Direct Gemini tool loop & multimodal inlineData",
                },
                {
                    "name": "pando-willow-bridge",
                    "state": "waiting",
                    "wire": "dryrun",
                    "model": "gemini-4-neon",
                    "repo": "pando",
                    "pando_hash": _short_hash("w-pando"),
                    "last_seq": 4,
                    "task": "Hash-consed Pando tree & Willow LWW room sync",
                },
                {
                    "name": "warden-spec-auditor",
                    "state": "done",
                    "wire": "dryrun",
                    "model": "gemini-4-neon",
                    "repo": "warden-spec",
                    "pando_hash": _short_hash("w-warden"),
                    "last_seq": 5,
                    "task": "Tri-language Z3 policy fixture verification",
                },
                {
                    "name": "coppice-socket-verifier",
                    "state": "working",
                    "wire": "dryrun",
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
                        "dq_reasons": ["exceeded the 140ms p95 latency limit"],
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
                author="peer:mobile",
                kind="chat",
                priority="P1",
                status="unread",
                title="Offline Willow snapshot synced cleanly from mobile peer",
                body=(
                    "Merged 12 encrypted chunk frames over Willow room `#family`. "
                    "Prefix-pruning and epoch verification passed with zero conflicts."
                ),
                spoken_brief="Mobile peer synced an offline Willow snapshot with zero conflicts.",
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
                    "- Candidate C: DQ (exceeded the 140ms latency limit)\n\n"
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
                    '+ allow_read: ["./src/**", "./tests/**"]\n'
                    '+ deny_write: [".env", "~/.ssh/**"]\n'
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

    def _effective_home(self) -> Path:
        if self._home_dir is not None:
            return self._home_dir.resolve(strict=False)
        return Path.home().resolve(strict=False)

    @staticmethod
    def _is_python_typer_daisugi(path: Path) -> bool:
        """True when ``path`` is the read-only Python Typer CLI wrapper, which lacks ``pando --data-dir ... import``."""
        try:
            with path.open("rb") as fh:
                head = fh.read(512)
        except OSError:
            return False
        if not head.startswith(b"#!"):
            return False
        return b"opendaisugi.cli" in head or (b"opendaisugi" in head and b"console_scripts" in head)

    def _iter_executable_candidates(self, name: str) -> list[str]:
        candidates: list[str] = []
        seen: set[str] = set()
        for raw_dir in os.environ.get("PATH", "").split(os.pathsep):
            if not raw_dir:
                continue
            cand = Path(raw_dir) / name
            if cand.is_file() and os.access(cand, os.X_OK):
                key = str(cand.resolve(strict=False))
                if key not in seen:
                    seen.add(key)
                    candidates.append(str(cand))
        local_cand = self._effective_home() / ".local" / "bin" / name
        if local_cand.is_file() and os.access(local_cand, os.X_OK):
            key = str(local_cand.resolve(strict=False))
            if key not in seen:
                seen.add(key)
                candidates.append(str(local_cand))
        return candidates

    def _discover_daisugi_bin(self) -> str | None:
        if self._explicit_daisugi_bin:
            resolved = shutil.which(str(Path(self._explicit_daisugi_bin).expanduser()))
            if not resolved:
                return None
            if not self._is_python_typer_daisugi(Path(resolved)):
                return resolved
            for cand in self._iter_executable_candidates("daisugi"):
                if not self._is_python_typer_daisugi(Path(cand)):
                    return cand
            return None
        for cand in self._iter_executable_candidates("daisugi"):
            if not self._is_python_typer_daisugi(Path(cand)):
                return cand
        return None

    def _discover_pando_import_prefix(self) -> list[str] | None:
        daisugi = self._discover_daisugi_bin()
        if daisugi:
            return [daisugi, "pando"]
        for cand in self._iter_executable_candidates("pando"):
            if not self._is_python_typer_daisugi(Path(cand)):
                return [cand]
        return None

    @staticmethod
    def _dir_has_pando_store(path: Path) -> bool:
        if not path.is_dir():
            return False
        return any((path / marker).exists() for marker in ("main", "tree", "view.json", "branches"))

    def _resolve_pando_locations(self, store: str = "work") -> tuple[Path, Path, bool]:
        """(data home, store folder, whether the store exists), as ``daisugi pando`` finds them."""
        clean_store = validate_store(store) or "work"
        if self._explicit_pando_dir is not None:
            base = self._explicit_pando_dir
        else:
            from .datahome_compat import resolve_data_home

            base = resolve_data_home(home=self._effective_home())
        base = base.resolve(strict=False)
        store_dir = base / "pando" / clean_store
        return base, store_dir, self._dir_has_pando_store(store_dir)

    def _scan_pando_branch_dir(
        self,
        branch_dir: Path,
        *,
        store: str,
        branch_name: str,
        provenance: str,
    ) -> tuple[dict[str, Any], str]:
        """Read real Pando R2 main/*.jsonl, tree/*.jsonl, and view.json with O(1) mtime caching."""
        fp = _pando_branch_fingerprint(branch_dir)
        cache_key = f"{store}:{branch_name}:{branch_dir}"
        with self._pando_io_lock:
            cached = self._pando_branch_cache.get(cache_key)
            if cached is not None and cached[0] == fp:
                return cached[1], cached[2]

        view_sig, main_sig, tree_sig = fp
        hasher = hashlib.sha256()
        hasher.update(f"{store}:{branch_name}:{view_sig!r}".encode("utf-8"))

        view_count = 0
        view_lines_count = 0
        view_path = branch_dir / "view.json"
        if view_path.is_file():
            try:
                raw_view = view_path.read_text(encoding="utf-8", errors="replace")
                hasher.update(raw_view.encode("utf-8", errors="replace"))
                vobj = json.loads(raw_view)
                if isinstance(vobj, dict):
                    if isinstance(vobj.get("count"), int):
                        view_count = max(0, vobj["count"])
                    if isinstance(vobj.get("lines"), list):
                        view_lines_count = len(vobj["lines"])
            except (OSError, ValueError):
                pass

        leaf_count = 0
        recent_leaves: list[dict[str, Any]] = []
        main_dir = branch_dir / "main"
        main_entries = main_sig[1]
        total_main_bytes = sum(sz for _, _, sz in main_entries)
        if main_entries and main_dir.is_dir():
            for fname, mtime_ns, fsize in main_entries:
                hasher.update(f"m:{fname}:{mtime_ns}:{fsize}\n".encode("utf-8"))
            if total_main_bytes <= _PANDO_FULL_SCAN_MAX_BYTES:
                for fname, _, _ in main_entries:
                    fpath = main_dir / fname
                    try:
                        with fpath.open("r", encoding="utf-8", errors="replace") as fh:
                            for raw_line in fh:
                                line = raw_line.strip()
                                if not line:
                                    continue
                                hasher.update(line.encode("utf-8", errors="replace"))
                                hasher.update(b"\n")
                                leaf_count += 1
                                try:
                                    obj = json.loads(line)
                                except json.JSONDecodeError:
                                    obj = {"text": line}
                                if isinstance(obj, dict):
                                    txt = str(
                                        obj.get("text")
                                        or obj.get("content")
                                        or obj.get("summary")
                                        or ""
                                    ).strip()
                                    idx = obj.get("i", leaf_count - 1)
                                    recent_leaves.append(
                                        {"index": idx, "text": txt, "day": fpath.stem}
                                    )
                                    if len(recent_leaves) > 12:
                                        recent_leaves.pop(0)
                    except OSError:
                        continue
            else:
                # Bounded O(1) tail seek for large multi-megabyte Pando stores.
                max_leaf_idx = -1
                for fname, _, _ in reversed(main_entries[-2:]):
                    fpath = main_dir / fname
                    tail_raw = _read_tail_bytes(fpath, _PANDO_TAIL_READ_BYTES)
                    if not tail_raw:
                        continue
                    hasher.update(tail_raw)
                    tail_lines = [
                        ln.strip()
                        for ln in tail_raw.decode("utf-8", errors="replace").splitlines()
                        if ln.strip()
                    ]
                    parsed_tail: list[dict[str, Any]] = []
                    for line in tail_lines[-12:]:
                        try:
                            obj = json.loads(line)
                        except json.JSONDecodeError:
                            obj = {"text": line}
                        if isinstance(obj, dict):
                            txt = str(
                                obj.get("text") or obj.get("content") or obj.get("summary") or ""
                            ).strip()
                            idx = obj.get("i")
                            if isinstance(idx, int) and idx > max_leaf_idx:
                                max_leaf_idx = idx
                            parsed_tail.append(
                                {
                                    "index": idx if isinstance(idx, int) else len(parsed_tail),
                                    "text": txt,
                                    "day": fpath.stem,
                                }
                            )
                    if parsed_tail:
                        recent_leaves = (parsed_tail + recent_leaves)[-12:]
                        if len(recent_leaves) >= 12 and max_leaf_idx >= 0:
                            break
                leaf_count = max(view_count, max_leaf_idx + 1, len(recent_leaves))

        summary_nodes: dict[tuple[int, int], dict[str, Any]] = {}
        tree_dir = branch_dir / "tree"
        tree_entries = tree_sig[1]
        total_tree_bytes = sum(sz for _, _, sz in tree_entries)
        if tree_entries and tree_dir.is_dir():
            for fname, mtime_ns, fsize in tree_entries:
                hasher.update(f"t:{fname}:{mtime_ns}:{fsize}\n".encode("utf-8"))
            if total_tree_bytes <= _PANDO_FULL_SCAN_MAX_BYTES:
                for fname, _, _ in tree_entries:
                    fpath = tree_dir / fname
                    try:
                        with fpath.open("r", encoding="utf-8", errors="replace") as fh:
                            for raw_line in fh:
                                line = raw_line.strip()
                                if not line:
                                    continue
                                hasher.update(line.encode("utf-8", errors="replace"))
                                hasher.update(b"\n")
                                try:
                                    obj = json.loads(line)
                                except json.JSONDecodeError:
                                    continue
                                if not isinstance(obj, dict):
                                    continue
                                lvl = obj.get("l")
                                idx = obj.get("i")
                                if (
                                    isinstance(lvl, int)
                                    and isinstance(idx, int)
                                    and lvl >= 0
                                    and idx >= 0
                                ):
                                    txt = str(obj.get("text") or "").strip()
                                    summary_nodes[(lvl, idx)] = {
                                        "level": lvl,
                                        "index": idx,
                                        "text": txt,
                                        "day": fpath.stem,
                                    }
                    except OSError:
                        continue
            else:
                for fname, _, _ in tree_entries[-2:]:
                    fpath = tree_dir / fname
                    tail_raw = _read_tail_bytes(fpath, _PANDO_TAIL_READ_BYTES)
                    if not tail_raw:
                        continue
                    hasher.update(tail_raw)
                    for raw_line in tail_raw.decode("utf-8", errors="replace").splitlines():
                        line = raw_line.strip()
                        if not line:
                            continue
                        try:
                            obj = json.loads(line)
                        except json.JSONDecodeError:
                            continue
                        if not isinstance(obj, dict):
                            continue
                        lvl = obj.get("l")
                        idx = obj.get("i")
                        if isinstance(lvl, int) and isinstance(idx, int) and lvl >= 0 and idx >= 0:
                            txt = str(obj.get("text") or "").strip()
                            summary_nodes[(lvl, idx)] = {
                                "level": lvl,
                                "index": idx,
                                "text": txt,
                                "day": fpath.stem,
                            }

        branch_hash = hasher.hexdigest()[:12]
        children: list[dict[str, Any]] = []
        if summary_nodes:
            ordered_summaries = sorted(
                summary_nodes.values(), key=lambda n: (-n["level"], -n["index"])
            )[:8]
            for sn in ordered_summaries:
                children.append(
                    {
                        "path": f"/pando/{store}/{branch_name}/L{sn['level']}-{sn['index']}",
                        "hash": _short_hash(
                            f"{branch_hash}:L{sn['level']}:{sn['index']}:{sn['text']}"
                        ),
                        "nodes": 1 << min(sn["level"], 20),
                        "summary": sn["text"][:240]
                        or f"Summary node L{sn['level']}[{sn['index']}]",
                        "provenance": provenance,
                    }
                )
        elif recent_leaves:
            for lf in reversed(recent_leaves[-6:]):
                children.append(
                    {
                        "path": f"/pando/{store}/{branch_name}/leaf-{lf['index']}",
                        "hash": _short_hash(f"{branch_hash}:leaf:{lf['index']}:{lf['text']}"),
                        "nodes": 1,
                        "summary": lf["text"][:240] or f"Leaf {lf['index']}",
                        "provenance": provenance,
                    }
                )

        total_nodes = max(view_count, leaf_count)
        summaries_count = max(len(summary_nodes), view_lines_count)
        top_summary = (
            children[0]["summary"]
            if children
            else f"{leaf_count} verbatim leaves, {summaries_count} summary nodes"
        )
        node_entry = {
            "path": f"/pando/{store}/{branch_name}",
            "branch": branch_name,
            "hash": branch_hash,
            "nodes": total_nodes,
            "leaves": leaf_count,
            "summaries": summaries_count,
            "summary": top_summary,
            "provenance": provenance,
            "children": children,
        }
        with self._pando_io_lock:
            if len(self._pando_branch_cache) > 256:
                self._pando_branch_cache.clear()
            self._pando_branch_cache[cache_key] = (fp, node_entry, branch_hash)
        return node_entry, branch_hash

    def _scan_live_willow_rooms(self, data_dir: Path, store_dir: Path) -> list[dict[str, Any]]:
        """Read real Willow room directories (room.json + events/*.json) under the active Pando data dir."""
        roots = [data_dir / "rooms"]

        seen_roots: set[str] = set()
        seen_rooms: set[str] = set()
        rooms: list[dict[str, Any]] = []
        for root in roots:
            rkey = str(root.resolve(strict=False))
            if rkey in seen_roots or not root.is_dir():
                continue
            seen_roots.add(rkey)
            try:
                entries = sorted(root.iterdir(), key=lambda p: p.name)
            except OSError:
                continue
            for entry in entries:
                if entry.name.startswith(".") or entry.is_symlink() or not entry.is_dir():
                    continue
                if not _WILLOW_ROOM_RE.match(entry.name):
                    continue
                meta_path = entry / "room.json"
                events_dir = entry / "events"
                event_files: list[Path] = []
                if events_dir.is_dir():
                    try:
                        event_files = sorted(
                            p for p in events_dir.iterdir() if p.is_file() and p.suffix == ".json"
                        )
                    except OSError:
                        event_files = []
                if not meta_path.is_file() and not event_files:
                    continue
                meta: dict[str, Any] = {}
                if meta_path.is_file():
                    try:
                        parsed = json.loads(meta_path.read_text(encoding="utf-8", errors="replace"))
                        if isinstance(parsed, dict):
                            meta = parsed
                    except (OSError, ValueError):
                        pass
                room_name = str(meta.get("room_id") or entry.name).strip()
                if not _WILLOW_ROOM_RE.match(room_name) or room_name in seen_rooms:
                    continue
                seen_rooms.add(room_name)

                participants: set[str] = set()
                parsed_events: list[dict[str, Any]] = []
                latest_summary = ""
                last_activity = (
                    int(meta.get("created_ms") or 0)
                    if isinstance(meta.get("created_ms"), int)
                    else 0
                )
                rhash = hashlib.sha256(room_name.encode("utf-8"))
                for ev_path in event_files[-40:]:
                    try:
                        raw_ev = ev_path.read_text(encoding="utf-8", errors="replace")
                        rhash.update(raw_ev.encode("utf-8", errors="replace"))
                        ev = json.loads(raw_ev)
                    except (OSError, ValueError):
                        continue
                    if not isinstance(ev, dict):
                        continue
                    ev_id = str(ev.get("event_id") or ev_path.stem).strip()
                    author = str(ev.get("author") or "peer").strip()
                    if author:
                        participants.add(author)
                    hlc_ms = ev.get("hlc_ms") if isinstance(ev.get("hlc_ms"), int) else 0
                    payload = ev.get("payload") if isinstance(ev.get("payload"), dict) else {}
                    summary = str(payload.get("summary") or "").strip()
                    text = str(payload.get("text") or summary or "").strip()
                    if not summary and text:
                        summary = text.splitlines()[0][:140]
                    if hlc_ms >= last_activity:
                        last_activity = hlc_ms
                        if summary:
                            latest_summary = summary
                    parsed_events.append(
                        {
                            "event_id": ev_id,
                            "author": author,
                            "hlc_ms": hlc_ms,
                            "summary": summary,
                            "text": text,
                        }
                    )
                rooms.append(
                    {
                        "name": room_name,
                        "id": f"#{room_name}",
                        "event_count": len(event_files),
                        "peers": max(1, len(participants)),
                        "participants": sorted(participants),
                        "latest_summary": latest_summary,
                        "last_activity": last_activity,
                        "hash": rhash.hexdigest()[:12],
                        "events": parsed_events[-12:],
                    }
                )
        rooms.sort(key=lambda r: (-int(r.get("last_activity") or 0), str(r.get("name") or "")))
        return rooms

    def _read_live_pando_state(
        self, *, store: str = "work", ingest_willow: bool = True
    ) -> dict[str, Any]:
        """Read REAL live Pando summary trees and Willow room events; never returns fake demo nodes."""
        clean_store = validate_store(store) or "work"
        data_dir, store_dir, store_exists = self._resolve_pando_locations(clean_store)

        base_provenance = "pando-store"
        tree: list[dict[str, Any]] = []
        branches: list[str] = []
        total_nodes = 0
        root_hasher = hashlib.sha256()
        root_hasher.update(f"pando-live:{clean_store}".encode("utf-8"))
        has_real_content = False

        if store_exists:
            root_entry, rhash = self._scan_pando_branch_dir(
                store_dir, store=clean_store, branch_name="root", provenance=base_provenance
            )
            if root_entry["nodes"] > 0 or root_entry["summaries"] > 0 or root_entry["leaves"] > 0:
                tree.append(root_entry)
                branches.append("root")
                total_nodes += int(root_entry["nodes"])
                root_hasher.update(rhash.encode("utf-8"))
                has_real_content = True

            branches_dir = store_dir / "branches"
            if branches_dir.is_dir():
                try:
                    subdirs = sorted(
                        (p for p in branches_dir.iterdir() if p.is_dir()), key=lambda p: p.name
                    )
                except OSError:
                    subdirs = []
                for bdir in subdirs:
                    bname = validate_branch(bdir.name)
                    if not bname or bname == "root":
                        continue
                    b_entry, bhash = self._scan_pando_branch_dir(
                        bdir, store=clean_store, branch_name=bname, provenance=base_provenance
                    )
                    branches.append(bname)
                    tree.append(b_entry)
                    total_nodes += int(b_entry["nodes"])
                    root_hasher.update(bhash.encode("utf-8"))
                    if b_entry["nodes"] > 0 or b_entry["summaries"] > 0:
                        has_real_content = True

        # Scan real Willow rooms and optionally ingest real room events into the live stream.
        willow_rooms = self._scan_live_willow_rooms(data_dir, store_dir)
        for wr in willow_rooms:
            has_real_content = True
            total_nodes += int(wr.get("event_count") or 0)
            root_hasher.update(str(wr.get("hash") or "").encode("utf-8"))
            tree.append(
                {
                    "path": f"/rooms/{wr['name']}",
                    "hash": wr["hash"],
                    "nodes": int(wr["event_count"]),
                    "summary": wr.get("latest_summary")
                    or f"Willow room #{wr['name']} ({wr['event_count']} events)",
                    "provenance": "pando-store",
                    "children": [
                        {
                            "path": f"/rooms/{wr['name']}/{ev['event_id'][:12]}",
                            "hash": _short_hash(ev["event_id"]),
                            "nodes": 1,
                            "summary": ev["summary"] or ev["text"][:160],
                            "provenance": "pando-store",
                        }
                        for ev in wr.get("events", [])[-6:]
                    ],
                }
            )
            if ingest_willow and wr.get("events"):
                with self._lock:
                    for ev in wr.get("events", []):
                        ev_key = f"{wr['name']}:{ev['event_id']}"
                        if ev_key in self._ingested_willow_events:
                            continue
                        self._ingested_willow_events.add(ev_key)
                        self._add_item_unlocked(
                            room=f"#{wr['name']}",
                            repo="pando",
                            author=f"peer:{ev['author']}",
                            kind="chat",
                            priority="P1",
                            status="unread",
                            title=ev["summary"] or f"Willow event in #{wr['name']}",
                            body=ev["text"] or ev["summary"] or f"Event {ev['event_id']}",
                            broadcast=False,
                        )

        initialized = bool(has_real_content)
        root_hash = root_hasher.hexdigest()[:12] if initialized else ""
        return {
            "store": clean_store,
            "data_dir": str(data_dir),
            "store_dir": str(store_dir),
            "initialized": initialized,
            "status": "ready" if initialized else "uninitialized",
            "provenance": base_provenance if initialized else "unknown",
            "root_hash": root_hash,
            "nodes": total_nodes,
            "branches": branches,
            "tree": tree,
            "willow_rooms": [
                {
                    "id": wr["id"],
                    "name": wr["name"],
                    "peers": wr["peers"],
                    "event_count": wr["event_count"],
                    "latest_summary": wr["latest_summary"],
                    "hash": wr["hash"],
                }
                for wr in willow_rooms
            ],
        }

    def _extract_transcript_entries_from_obj(
        self, obj: Any, *, source_label: str
    ) -> list[dict[str, str]]:
        """Normalize one JSONL transcript object (Antigravity/Sprig/Claude/generic) into verbatim entries."""
        if not isinstance(obj, dict):
            return []
        entries: list[dict[str, str]] = []
        ts = str(obj.get("ts") or obj.get("timestamp") or obj.get("created_at") or utc_now_iso())

        # Claude / Anthropic conversation JSONL (`{"type": "user"|"assistant", "message": {"role": ..., "content": ...}}`)
        msg = obj.get("message")
        if isinstance(msg, dict):
            role = str(msg.get("role") or obj.get("type") or "user").strip().lower()
            content = msg.get("content")
            if isinstance(content, str) and content.strip():
                entries.append(
                    {
                        "role": role,
                        "kind": role,
                        "text": content.strip(),
                        "ts": ts,
                        "source": source_label,
                    }
                )
            elif isinstance(content, list):
                parts: list[str] = []
                for block in content:
                    if isinstance(block, str) and block.strip():
                        parts.append(block.strip())
                    elif isinstance(block, dict):
                        btxt = str(block.get("text") or block.get("content") or "").strip()
                        if btxt:
                            parts.append(btxt)
                if parts:
                    entries.append(
                        {
                            "role": role,
                            "kind": role,
                            "text": "\n".join(parts),
                            "ts": ts,
                            "source": source_label,
                        }
                    )
            if entries:
                return entries

        # Prompt + answer turn record (e.g., sprig/canopy turn log)
        if obj.get("prompt") or obj.get("answer"):
            p_txt = str(obj.get("prompt") or "").strip()
            a_txt = str(obj.get("answer") or "").strip()
            if p_txt:
                entries.append(
                    {
                        "role": "user",
                        "kind": "user",
                        "text": p_txt,
                        "ts": ts,
                        "source": source_label,
                    }
                )
            if a_txt:
                entries.append(
                    {
                        "role": "assistant",
                        "kind": "assistant",
                        "text": a_txt,
                        "ts": ts,
                        "source": source_label,
                    }
                )
            if entries:
                return entries

        # Standard role + text/content (Sprig / Antigravity / OpenAI / Pando JSONL)
        text = obj.get("text")
        if text is None:
            text = obj.get("content")
        if text is None:
            text = obj.get("body")
        if isinstance(text, list):
            text = "\n".join(
                str(b.get("text") if isinstance(b, dict) else b).strip()
                for b in text
                if (isinstance(b, dict) and str(b.get("text") or "").strip())
                or (isinstance(b, str) and b.strip())
            )
        text_s = str(text or "").strip()
        if text_s:
            role = (
                str(obj.get("role") or obj.get("author") or obj.get("kind") or "note")
                .strip()
                .lower()
            )
            entries.append(
                {"role": role, "kind": role, "text": text_s, "ts": ts, "source": source_label}
            )
        return entries

    def _import_path(self, raw: str) -> Path | None:
        """The file or folder a request may name: inside the root, links followed."""
        if "\x00" in raw:
            return None
        path = Path(raw).expanduser()
        try:
            path = (path if path.is_absolute() else self.root_dir / path).resolve(strict=True)
            root = self.root_dir.resolve(strict=True)
        except (OSError, RuntimeError):
            return None
        return path if path.is_relative_to(root) else None

    def _pieces_from(self, lines: list[Any], session: str) -> list[dict[str, str]]:
        """Transcript lines as the pieces that ``daisugi pando import --pieces`` reads."""
        pieces: list[dict[str, str]] = []
        for line in lines:
            if isinstance(line, str):
                try:
                    line = json.loads(line)
                except ValueError:
                    continue
            for entry in self._extract_transcript_entries_from_obj(line, source_label=session):
                kind = re.sub(r"[^a-z0-9-]+", "-", entry["kind"]).strip("-")[:32]
                pieces.append(
                    {
                        "kind": kind if kind[:1].isalpha() else "note",
                        "ts": entry["ts"],
                        "session": session,
                        "text": entry["text"],
                    }
                )
        return pieces

    def handle_pando_import(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        """Import a transcript with ``daisugi pando import``, which holds the store's lock.

        The text comes in the request or from inside the root. The daemon writes
        nothing to the store itself.
        """
        if self.dry_run:
            return 409, _error(
                "demo_mode",
                "Pando import is disabled in sandbox mode. Run Canopy in live mode to import transcripts.",
            )
        source = str(body.get("from") or body.get("source") or "jsonl").strip().lower()
        if source not in ("jsonl", "claude"):
            return 400, _error(
                "invalid_import_source",
                f"Unsupported import source '{source}'. Use jsonl or claude.",
            )
        store = validate_store(str(body.get("store") or "work"))
        if store is None:
            return 400, _error("invalid_store", "Invalid Pando store name.")
        branch = validate_branch(str(body.get("branch") or "root"))
        if branch is None:
            return 400, _error("invalid_branch", "Invalid Pando branch name.")

        raw_path = str(body.get("dir") or body.get("path") or body.get("file") or "").strip()
        lines: list[Any] = list(body["lines"]) if isinstance(body.get("lines"), list) else []
        if isinstance(body.get("content"), str):
            lines.extend(body["content"].splitlines())
        target: Path | None = None
        if raw_path:
            target = self._import_path(raw_path)
            if target is None:
                return 400, _error(
                    "path_outside_root", "The import path must exist inside the workspace folder."
                )
        elif not lines:
            return 400, _error(
                "missing_import_source",
                "Provide a path in the workspace, or the transcript's text.",
            )
        if source == "claude" and (target is None or not target.is_dir()):
            return 400, _error(
                "invalid_path",
                "A claude import needs a folder of Claude Code chats in the workspace.",
            )
        if source == "claude" and branch != "root":
            return 400, _error("invalid_branch", "Only a jsonl import can go to a branch.")

        cmd_prefix = self._discover_pando_import_prefix()
        if not cmd_prefix:
            return 503, _error(
                "pando_unavailable",
                "The compiled daisugi or pando binary was not found (Python .venv/bin/daisugi cannot run pando import). Install the Go binary, or start Canopy with --daisugi-bin.",
            )
        data_dir, _, _ = self._resolve_pando_locations(store)
        argv = [*cmd_prefix, "--data-dir", str(data_dir), "--store", store, "import"]
        files: list[tuple[Path, bytes]] = []
        if target is not None:
            try:
                files = read_jsonl_in_root(
                    self.root_dir.resolve(strict=True),
                    target,
                    # Claude Code keeps a chat at most one folder down.
                    max_depth=1 if source == "claude" else 32,
                    max_bytes=MAX_IMPORT_BYTES,
                )
            except OSError as exc:
                if exc.errno == errno.EFBIG:
                    limit = MAX_IMPORT_BYTES // (1024 * 1024)
                    return 413, _error(
                        "import_too_large",
                        f"The transcripts are over {limit} MiB. Import a smaller folder.",
                    )
                return 400, _error("unreadable_path", f"Cannot read the transcript: {exc.strerror}")
        # The folder is private to this user. The importer reads only what is in it.
        with tempfile.TemporaryDirectory(prefix="canopy-import-") as tmp:
            if source == "claude":
                if not files:
                    return 400, _error("empty_import", "No chats were found in the folder.")
                # A chat that names no project takes its folder's name.
                copy = Path(tmp) / (target.name or "chats")
                for rel, data in files:
                    (copy / rel).parent.mkdir(parents=True, exist_ok=True)
                    (copy / rel).write_bytes(data)
                argv += ["--from", "claude", "--dir", str(copy)]
            else:
                pieces = self._pieces_from(lines, "inline")
                for rel, data in files:
                    pieces += self._pieces_from(
                        data.decode("utf-8", errors="replace").splitlines(), rel.name
                    )
                if not pieces:
                    return 400, _error("empty_import", "No messages were found in the transcript.")
                pieces_file = Path(tmp) / "pieces.jsonl"
                pieces_file.write_text(
                    "".join(json.dumps(p) + "\n" for p in pieces), encoding="utf-8"
                )
                argv += ["--pieces", str(pieces_file), "--json"]
                if branch != "root":
                    argv += ["--branch", branch]
            try:
                proc = subprocess.run(
                    argv,
                    stdin=subprocess.DEVNULL,
                    capture_output=True,
                    text=True,
                    timeout=60,
                    check=False,
                )
            except subprocess.TimeoutExpired:
                return 504, _error(
                    "pando_import_timeout",
                    "The Pando import took more than 60 seconds. Run it again: it goes on where it stopped.",
                )
            except OSError as exc:
                return 503, _error(
                    "pando_unavailable", f"Cannot run the daisugi program: {exc.strerror}"
                )
        if proc.returncode != 0:
            why = (
                proc.stderr or proc.stdout
            ).strip() or f"daisugi pando import exited {proc.returncode}"
            return 502, _error("pando_import_failed", why[:320])

        out = proc.stdout
        imported = 0
        skipped = 0
        parsed_json = None
        for ln in reversed(out.splitlines()):
            s = ln.strip()
            if s.startswith("{") and s.endswith("}"):
                try:
                    cand = json.loads(s)
                    if isinstance(cand, dict) and "logged" in cand:
                        parsed_json = cand
                        break
                except ValueError:
                    pass
        if parsed_json is not None:
            imported = int(parsed_json.get("logged") or 0)
            skipped = int(parsed_json.get("already") or 0)
        else:
            logged = _IMPORT_LOGGED_RE.search(out)
            had = _IMPORT_HAD_RE.search(out)
            counted = _IMPORT_PIECES_RE.search(out)
            imported = int(logged.group(1)) if logged else 0
            skipped = int(had.group(1)) if had else 0
            if counted:
                skipped = int(counted.group(1)) - int(counted.group(2))
        after = self.refresh_live_pando_snapshot(store=store, ingest_willow=False)
        with self._lock:
            item = self._add_item_unlocked(
                room="#main",
                repo="pando",
                author="pando",
                kind="pando_commit",
                priority="P2",
                status="unread",
                title=f"Imported {imported} messages into Pando ({store}/{branch})",
                body=(
                    f"{imported} messages were added and {skipped} were already there.\n\n"
                    f"- Store: `{store}` (`{branch}`)\n"
                    f"- Messages in the store: {after['nodes']}"
                ),
            )
            self._state_mut_version += 1
        state_snap = self.get_state()
        with self._lock:
            self._broadcast_unlocked("state_delta", state_snap, seq=item["seq"])
        return 200, {
            "ok": True,
            "imported": imported,
            "skipped": skipped,
            "root_hash": after["root_hash"],
            "nodes": after["nodes"],
            "store": store,
            "branch": branch,
            "source": source,
            "provenance": after["provenance"],
            "pando": after,
            "item": item,
        }

    def _live_repos_unlocked(self) -> list[dict[str, Any]]:
        if self.dry_run:
            return [dict(r) for r in self._repos]
        try:
            world: dict[str, Any] | None = None
            if self._world_provider is not None:
                world = self._world_provider()
            else:
                now = time.monotonic()
                if (
                    self._direct_world_cache is not None
                    and (now - self._direct_world_cache[0]) < 5.0
                ):
                    world = self._direct_world_cache[1]
                else:
                    world = scan_world(self.root_dir, include_git=True)
                    self._direct_world_cache = (now, world)
            entries = world.get("entries") if isinstance(world, dict) else None
            if not isinstance(entries, list) or not entries:
                return []
            filtered_entries = [
                e
                for e in entries
                if isinstance(e, dict)
                and not is_auxiliary_workspace_dir(str(e.get("name") or e.get("id") or ""))
            ]
            git_filtered = [
                e
                for e in filtered_entries
                if bool(
                    (e.get("git") if isinstance(e.get("git"), dict) else {}).get("isGitRepo")
                    or e.get("kind") == "git-repo"
                )
            ]
            active_entries = git_filtered or filtered_entries
            repos: list[dict[str, Any]] = []
            styles = ("timber-hall", "library", "ledger-house", "tea-house", "atelier", "gatehouse")
            cols = 3
            for idx, e in enumerate(active_entries[:24]):
                if not isinstance(e, dict):
                    continue
                rid = str(e.get("name") or e.get("id") or f"repo-{idx + 1}")
                git_info = e.get("git") if isinstance(e.get("git"), dict) else {}
                is_git = bool(git_info.get("isGitRepo") or e.get("kind") == "git-repo")
                dirty = bool(
                    git_info.get("isDirty")
                    if "isDirty" in git_info
                    else (e.get("dirty") or e.get("gitDirty"))
                )
                branch = str(
                    git_info.get("branch")
                    or e.get("branch")
                    or e.get("gitBranch")
                    or ("HEAD" if is_git else "untracked")
                )
                live_workers = sum(
                    1
                    for w in self._workers
                    if str(w.get("repo") or "").lower() == rid.lower()
                    and w.get("state") == "working"
                )
                agents = max(int(e.get("activeAgents") or e.get("sessionCount") or 0), live_workers)
                raw_prov = str(e.get("provenance") or e.get("status_source") or "").strip().lower()
                if raw_prov in ("warden-hook", "pane-poll"):
                    provenance = raw_prov
                    raw_status = str(e.get("status") or "").strip().lower()
                    status = (
                        raw_status
                        if raw_status in ("idle", "working", "blocked", "done", "unknown")
                        else ("working" if agents > 0 else "idle")
                    )
                elif live_workers > 0:
                    provenance = "canopy-worker"
                    status = "working"
                elif is_git:
                    provenance = "git"
                    status = "working" if dirty else "idle"
                else:
                    # Never guess live status when provenance is absent.
                    provenance = "unknown"
                    status = "unknown"
                gx = (idx % cols) - 1
                gy = idx // cols
                repos.append(
                    {
                        "id": rid,
                        "path": str(e.get("path") or str(self.root_dir / rid)),
                        "branch": branch,
                        "dirty": dirty,
                        "active_agents": agents,
                        "status": status,
                        "provenance": provenance,
                        "x": gx,
                        "y": gy,
                        "pavilion": styles[idx % len(styles)],
                        "summary": str(
                            e.get("summary")
                            or e.get("subtitle")
                            or e.get("kind")
                            or "Local repository"
                        ),
                    }
                )
            return repos
        except Exception:
            return []

    def refresh_live_pando_snapshot(
        self, *, store: str = "work", ingest_willow: bool = True
    ) -> dict[str, Any]:
        """Refresh the cached live Pando/Willow snapshot outside self._lock."""
        payload = self._read_live_pando_state(store=store, ingest_willow=ingest_willow)
        if (validate_store(store) or "work") == "work":
            with self._pando_io_lock:
                self._live_pando_cache = payload
                self._live_pando_ts = time.monotonic()
                self._live_pando_version += 1
                self._live_pando_ready.set()
        return payload

    def trigger_live_pando_refresh_async(self) -> bool:
        """Schedule at most one background live Pando/Willow refresh (never overlapping)."""
        with self._pando_io_lock:
            if self._v1_bg_closed or self._live_pando_refreshing:
                return False
            self._live_pando_refreshing = True

        def _worker() -> None:
            try:
                self.refresh_live_pando_snapshot(store="work", ingest_willow=True)
            except Exception:
                pass
            finally:
                with self._pando_io_lock:
                    self._live_pando_refreshing = False

        try:
            self._v1_bg_pool.submit(_worker)
            return True
        except RuntimeError:
            with self._pando_io_lock:
                self._live_pando_refreshing = False
            return False

    def get_live_pando_cached(
        self, *, allow_stale: bool = True, refresh: bool = False
    ) -> dict[str, Any]:
        """Stale-while-revalidate read of the live Pando/Willow snapshot."""
        now = time.monotonic()
        with self._pando_io_lock:
            cached = self._live_pando_cache
            age = now - self._live_pando_ts
            refreshing = self._live_pando_refreshing
        if not refresh and cached is not None:
            if age >= self._state_ttl_sec:
                self.trigger_live_pando_refresh_async()
            return cached
        if not refresh and allow_stale and refreshing:
            if self._live_pando_ready.wait(timeout=0.5):
                with self._pando_io_lock:
                    if self._live_pando_cache is not None:
                        return self._live_pando_cache
        return self.refresh_live_pando_snapshot(store="work", ingest_willow=True)

    def state_revision(self) -> tuple[Any, ...]:
        """Cheap revision token that changes whenever `/api/v1/state` output could differ."""
        with self._pando_io_lock:
            pando_ver = self._live_pando_version
        with self._lock:
            worker_sig = tuple(
                (str(w.get("name") or ""), str(w.get("state") or ""), str(w.get("repo") or ""))
                for w in self._workers
            )
            return (
                self.dry_run,
                self.warden_mode,
                self._seq,
                self._state_mut_version,
                pando_ver,
                worker_sig,
            )

    def get_state(self, *, refresh: bool = False) -> dict[str, Any]:
        is_dry = self.dry_run
        pando_payload: dict[str, Any] | None = None
        if not is_dry:
            # Never hold self._lock while reading Pando/Willow snapshots from disk.
            pando_payload = self.get_live_pando_cached(allow_stale=not refresh, refresh=refresh)

        world_ref: dict[str, Any] | None = None
        if not is_dry and self._world_provider is not None:
            try:
                world_ref = self._world_provider()
            except Exception:
                world_ref = None

        with self._pando_io_lock:
            pando_ver = self._live_pando_version

        with self._lock:
            worker_sig = tuple(
                (str(w.get("name") or ""), str(w.get("state") or ""), str(w.get("repo") or ""))
                for w in self._workers
            )
            world_sig = id(world_ref) if world_ref is not None else 0
            cache_key = (
                self.dry_run,
                self.warden_mode,
                self._seq,
                self._state_mut_version,
                pando_ver if not self.dry_run else -1,
                world_sig,
                worker_sig,
            )
            snap = self._state_snapshot
            if not refresh and snap is not None and snap[0] == cache_key:
                return snap[1]

            if self.dry_run:
                pando_view: dict[str, Any] = {
                    "store": "work",
                    "initialized": True,
                    "status": "sandbox",
                    "provenance": "dryrun",
                    "root_hash": self._pando_root_hash,
                    "nodes": self._pando_nodes,
                    "branches": ["root", "kyoto-floor", "sprig-wire"],
                    "tree": self._pando_tree,
                    "willow_rooms": [],
                }
                rooms_meta_view = dict(self._rooms_meta)
            else:
                if pando_payload is None:
                    pando_payload = self.get_live_pando_cached(
                        allow_stale=not refresh, refresh=refresh
                    )
                pando_view = pando_payload
                rooms_meta_view = dict(self._rooms_meta)
                for wr in pando_view.get("willow_rooms", []):
                    rid = str(wr.get("id") or "")
                    if rid and rid not in rooms_meta_view:
                        rooms_meta_view[rid] = {
                            "id": rid,
                            "kind": "multiplayer",
                            "peers": int(wr.get("peers") or 1),
                            "label": f"Willow {wr.get('name', rid.lstrip('#'))}",
                            "event_count": int(wr.get("event_count") or 0),
                            "provenance": pando_view.get("provenance", "pando-store"),
                        }

            rooms_out = []
            for room_id, meta in rooms_meta_view.items():
                unread = sum(
                    1
                    for it in self._items
                    if it.get("room") == room_id and it.get("status") == "unread"
                )
                room_entry: dict[str, Any] = {
                    "id": room_id,
                    "label": meta["label"],
                    "unread": unread,
                    "peers": meta["peers"],
                    "kind": meta["kind"],
                }
                if "event_count" in meta:
                    room_entry["event_count"] = meta["event_count"]
                if "provenance" in meta:
                    room_entry["provenance"] = meta["provenance"]
                rooms_out.append(room_entry)

            repos_out = self._live_repos_unlocked()
            result = scrub_recursive(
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
                    "pando": pando_view,
                    "router": {
                        "active_tier": "neon",
                        "compiled_pathways": self._compiled_pathways,
                        "cache_hit_pct": self._cache_hit_pct,
                        "context_ceiling": DEFAULT_CONTEXT_CEILING,
                    },
                    "triage_counts": self._compute_triage_counts_unlocked(),
                }
            )
            self._state_snapshot = (cache_key, result)
            return result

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
                    "x": max(
                        8, min(420, int(body.get("x") or (24 + (len(self._notes) * 34) % 240)))
                    ),
                    "y": max(
                        8, min(260, int(body.get("y") or (20 + (len(self._notes) * 28) % 160)))
                    ),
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
                "error": {
                    "code": "empty_attachment",
                    "message": "Missing data_b64 payload.",
                    "warden_verdict": None,
                },
            }
        try:
            raw, mime = _parse_data_b64(raw_b64, fallback_mime=mime_hint)
        except Exception as exc:
            return 400, {
                "ok": False,
                "error": {
                    "code": "invalid_base64",
                    "message": f"Unable to decode base64: {exc}",
                    "warden_verdict": None,
                },
            }
        if not raw:
            return 400, {
                "ok": False,
                "error": {
                    "code": "empty_attachment",
                    "message": "Decoded attachment is empty.",
                    "warden_verdict": None,
                },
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
                "error": {
                    "code": "unsupported_mime",
                    "message": f"Unsupported MIME type: {mime}",
                    "warden_verdict": None,
                },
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
            prompt = (
                str(body.get("prompt") or "").strip() or f"Inspect attached {mime} ({filename})."
            )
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

    def _locate_sprig_bin(self) -> str | None:
        if self._explicit_sprig_bin:
            cand = Path(self._explicit_sprig_bin).expanduser()
            if cand.is_file() and os.access(cand, os.X_OK):
                return str(cand)
            return shutil.which(self._explicit_sprig_bin)
        found = shutil.which("sprig")
        if found:
            return found
        repo_root_candidates = [
            self.root_dir / "harness" / "sprig" / "build" / "sprig",
            self.root_dir / "harness" / "sprig" / "sprig",
            Path(__file__).resolve().parents[2] / "harness" / "sprig" / "build" / "sprig",
        ]
        for cand in repo_root_candidates:
            if cand.is_file() and os.access(cand, os.X_OK):
                return str(cand)
        return None

    def _validate_wire_prereqs(
        self,
        wire: str,
        *,
        base_url: str = "",
        sprig_dry_run: bool = False,
    ) -> tuple[str | None, str | None, str | None]:
        """Validate wire prerequisites fail-closed. Returns (sprig_bin, err_code, err_message)."""
        sprig_bin = self._locate_sprig_bin()
        if not sprig_bin:
            return (
                None,
                "binary_not_found",
                "Live sprig binary not found on PATH or harness/sprig/build/sprig. Install sprig or enable --dry-run.",
            )
        if wire == "gemini":
            if not sprig_dry_run and not os.environ.get("GEMINI_API_KEY", "").strip():
                return (
                    sprig_bin,
                    "missing_api_key",
                    "GEMINI_API_KEY is not set for wire 'gemini'. Export GEMINI_API_KEY or switch wire.",
                )
        elif wire == "anthropic":
            if not os.environ.get("ANTHROPIC_API_KEY", "").strip():
                return (
                    sprig_bin,
                    "missing_api_key",
                    "ANTHROPIC_API_KEY is not set for wire 'anthropic'. Export ANTHROPIC_API_KEY or switch wire to gemini/local.",
                )
        elif wire == "openai":
            has_base_url = bool(base_url.strip() or os.environ.get("OPENAI_BASE_URL", "").strip())
            if not has_base_url and not os.environ.get("OPENAI_API_KEY", "").strip():
                return (
                    sprig_bin,
                    "missing_api_key",
                    "OPENAI_API_KEY is not set and no base_url is configured for wire 'openai'. Export OPENAI_API_KEY, provide base_url for local Ollama, or switch wire.",
                )
        elif wire == "claude-code":
            if not shutil.which("claude"):
                return (
                    sprig_bin,
                    "binary_not_found",
                    "CLI binary 'claude' not found on PATH for wire 'claude-code'. Install Claude Code CLI or switch wire.",
                )
        else:
            return sprig_bin, "invalid_wire", f"Unsupported wire '{wire}'."
        return sprig_bin, None, None

    def _refuse_base_url(self, url: str) -> dict[str, Any] | None:
        """A worker's prompt holds repo content, so a request cannot pick where it goes."""
        if not url or _is_loopback_url(url) or url.rstrip("/") in self._started_base_urls:
            return None
        return _error(
            "base_url_not_allowed",
            "base_url must be on this machine, or the one the daemon was started with "
            "(GEMINI_BASE_URL, ANTHROPIC_BASE_URL or OPENAI_BASE_URL).",
        )

    def _build_worker_env(self, wire: str) -> dict[str, str]:
        """The environment of a live sprig: a short list of names, and its own wire's key."""
        names = WORKER_ENV | set(WIRE_ENV.get(wire, ()))
        env = {k: v for k, v in os.environ.items() if k in names or k.startswith("LC_")}
        env["PYTHONUNBUFFERED"] = "1"
        env["NO_COLOR"] = "1"
        if self._explicit_pando_dir is not None:
            pdir = str(self._explicit_pando_dir.expanduser().resolve(strict=False))
            env["OPENDAISUGI_HOME"] = pdir
        return env

    @staticmethod
    def _classify_worker_error(returncode: int, stdout: str, stderr: str) -> tuple[str, str]:
        combined = f"{stderr}\n{stdout}".strip()
        low = combined.lower()
        snippet = (stderr or stdout or f"sprig exited with code {returncode}").strip()[:360]
        if returncode == 3 or ("warden" in low and ("deny" in low or "denied" in low)):
            return "warden_denied", snippet or "Action denied by Warden."
        if any(
            tok in low
            for tok in (
                "429",
                "quota",
                "rate limit",
                "rate_limit",
                "resource_exhausted",
                "too many requests",
            )
        ):
            return "quota_exceeded", snippet or "Provider quota or rate limit exceeded."
        if any(
            tok in low
            for tok in (
                "missing_api_key",
                "api key",
                "api_key",
                "unauthorized",
                "401",
                "authentication_error",
                "invalid x-api-key",
            )
        ):
            return "missing_api_key", snippet or "Missing or rejected provider API key."
        if (
            returncode == 127
            or ("executable file not found" in low)
            or ("no such file" in low and "binary" in low)
        ):
            return "binary_not_found", snippet or "Required CLI binary not found."
        return "worker_failed", snippet or f"Worker exited with code {returncode}."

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
        """Invoke live `sprig --wire <wire>` fail-closed; never fabricates allow on error."""
        norm_wire, norm_model, norm_base = normalize_wire_spec(
            wire, model=model, default_wire="gemini"
        )
        if norm_wire is None:
            return 400, {
                "ok": False,
                "error": {
                    "code": "invalid_wire",
                    "message": f"Unsupported wire '{wire}'. Use one of: {', '.join(SUPPORTED_WIRES)}.",
                    "warden_verdict": None,
                },
            }
        sprig_bin, err_code, err_msg = self._validate_wire_prereqs(
            norm_wire, base_url=norm_base, sprig_dry_run=False
        )
        if err_code is not None or not sprig_bin:
            return 503, {
                "ok": False,
                "error": {
                    "code": "sprig_unavailable"
                    if (err_code == "binary_not_found" and not sprig_bin)
                    else (err_code or "sprig_unavailable"),
                    "message": err_msg or "Live sprig binary unavailable.",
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
                norm_wire,
                "--model",
                norm_model,
                "--thinking-level",
                thinking_level,
                "--warden",
                self.live_warden,
                "--pando-store",
                pando_store or "work",
                "--json",
            ]
            if norm_base and norm_wire in ("gemini", "anthropic", "openai"):
                argv.extend(["--base-url", norm_base])
            if skills_dir.is_dir():
                argv.extend(["--skill-dir", str(skills_dir)])
            # The swarm's file-ownership hook denies every write when no swarm
            # is set, so it runs only with one.
            in_swarm = os.environ.get("DAISUGI_SWARM_DIR") and os.environ.get(
                "DAISUGI_SWARM_WORKER"
            )
            if in_swarm and hooks_cfg.is_file():
                argv.extend(["--hooks-config", str(hooks_cfg)])
            for meta, raw in attachments[:4]:
                ext = (
                    ".png"
                    if "png" in meta["mime_type"]
                    else (".wav" if "wav" in meta["mime_type"] else ".bin")
                )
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
                env=self._build_worker_env(norm_wire),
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
                        "message": (
                            proc.stderr or proc.stdout or "Action denied by Warden."
                        ).strip()[:320],
                        "warden_verdict": "deny",
                    },
                }
            if proc.returncode != 0 or not proc.stdout.strip():
                return 502, {
                    "ok": False,
                    "error": {
                        "code": "sprig_failed",
                        "message": (
                            proc.stderr or f"sprig exited with code {proc.returncode}"
                        ).strip()[:320],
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
            if (
                str(w_obj.get("verdict") or "").lower() == "deny"
                or int(w_obj.get("denies") or 0) > 0
            ):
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
        model = str(body.get("model") or "").strip()
        if not model:
            model = (
                normalize_wire_spec(wire_req, default_wire="gemini")[1]
                if wire_req not in ("gemini", "dryrun")
                else ""
            )
        model = model or self.default_model
        thinking_level = str(body.get("thinking_level") or "high").strip().lower()
        if thinking_level not in ("low", "medium", "high", "xhigh"):
            thinking_level = "high"
        pando_store = str(body.get("pando_store") or "work").strip() or "work"
        use_dry = self.dry_run or bool(body.get("dry_run") or body.get("sprig_dry_run"))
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
                        raw, mime = _parse_data_b64(
                            str(att["data_b64"]), str(att.get("mime_type") or "image/png")
                        )
                        if (
                            raw
                            and len(raw) <= MAX_MULTIMODAL_BYTES
                            and mime in ALLOWED_MULTIMODAL_MIMES
                        ):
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
                "error": {
                    "code": "empty_prompt",
                    "message": "Provide a prompt or attachment.",
                    "warden_verdict": None,
                },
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
                "cached_tokens": int(
                    raw_usage.get("cache_read_input_tokens") or raw_usage.get("cached_tokens") or 0
                ),
                "thought_tokens": int(raw_usage.get("thought_tokens") or 0),
                "context_tokens": int(raw_usage.get("input_tokens") or 0),
                "context_ceiling": int(
                    raw_usage.get("context_ceiling") or context_ceiling_for_model(wire_req, model)
                ),
                "tier": "neon" if "neon" in model else "flash",
                "est_cost_usd": float(raw_usage.get("est_cost_usd") or 0.0),
            }
            w_raw = live_out.get("warden") if isinstance(live_out.get("warden"), dict) else {}
            warden = warden_result(w_raw, self.warden_mode)
            reply_title = f"{repo} · {model}"
            kind = "agent_result"
            prio = "P1"
        else:
            # Explicit --dry-run sandbox simulation (always labeled mode="dryrun", clause="simulated-dryrun")
            att_summary_lines = []
            for a in resolved_atts:
                dim_note = (
                    f", {a['width']}x{a['height']}px" if a.get("width") and a.get("height") else ""
                )
                att_summary_lines.append(
                    f"- Received `{a['filename']}` (`{a['mime_type']}`, {a['size_bytes']:,} bytes{dim_note})"
                )
            lower_p = prompt.lower()
            is_demo_ask = any(
                tok in lower_p
                for tok in ("rm -rf", "force push", "drop table", "delete prod", "deploy prod")
            )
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
                        f"- Two worker slices are ready under frozen holdout checks (`win_threshold >= 9.0`).\n"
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
                    "verdict": "allow" if use_dry else "unknown",
                    "clause": "simulated-dryrun" if use_dry else "operator-input",
                    "latency_ms": 0.4 if use_dry else None,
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
        if not item_id or action not in (
            "reprioritize",
            "read",
            "unread",
            "snooze",
            "archive",
            "approve",
            "deny",
        ):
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
                    "error": {
                        "code": "item_not_found",
                        "message": f"Stream item not found: {item_id}",
                        "warden_verdict": None,
                    },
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

            self._state_mut_version += 1
            counts = self._compute_triage_counts_unlocked()
            updated = dict(item)
            self._broadcast_unlocked("triage_update", {"item": updated, "triage_counts": counts})
            return 200, {"ok": True, "item": updated, "triage_counts": counts}

    def _kill_worker_proc_unlocked(self, name: str) -> tuple[bool, int | None]:
        """Stop and reap a live background worker process group (caller holds self._lock)."""
        proc = self._worker_procs.pop(name, None)
        if proc is None:
            return False, None
        pid = getattr(proc, "pid", None)
        if pid is not None:
            self._worker_killed.add(int(pid))
        # Terminate outside lock if possible? No, terminate_process_cleanly is fast (0.5s cap) and we do it cleanly.
        stopped = terminate_process_cleanly(proc, grace_sec=0.4)
        return stopped, int(pid) if pid is not None else None

    def _stop_workers_unlocked(self) -> None:
        """Stop every live worker and take it off the list: sandbox mode runs none."""
        names = set(self._worker_procs)
        for name in names:
            self._kill_worker_proc_unlocked(name)
        self._workers = [w for w in self._workers if w["name"] not in names]

    def _record_worker_error_unlocked(
        self,
        *,
        name: str,
        repo: str,
        room: str,
        wire: str,
        model: str,
        base_url: str,
        brief: str,
        pando_store: str,
        sprig_dry_run: bool,
        state_val: str,
        err_code: str,
        err_msg: str,
        exit_code: int | None = None,
    ) -> tuple[dict[str, Any], dict[str, Any], dict[str, Any]]:
        worker = {
            "name": name,
            "state": state_val,
            "wire": wire,
            "model": model,
            "base_url": base_url,
            "repo": repo,
            "room": room,
            "pando_store": pando_store,
            "pando_hash": _short_hash(f"{name}:{err_code}:{time.time()}"),
            "last_seq": self._seq + 1,
            "task": brief[:160],
            "brief": brief,
            "pid": None,
            "exit_code": exit_code,
            "error_code": err_code,
            "error_message": err_msg,
            "sprig_dry_run": bool(sprig_dry_run),
            "updated_at": utc_now_iso(),
        }
        self._workers = [w for w in self._workers if w["name"] != name] + [worker]
        warden_info = {
            "mode": self.warden_mode,
            "verdict": "deny" if err_code == "warden_denied" else "unknown",
            "clause": err_code,
            "latency_ms": 0.2,
            "ask_id": None,
        }
        item = self._add_item_unlocked(
            room=room,
            repo=repo,
            author=f"swarm:{name}",
            kind="swarm_error",
            priority="P0",
            status="unread",
            title=f"[{err_code}] Worker {name} failed on {wire} ({model})",
            body=(
                f"{err_msg}\n\n"
                f"- Worker: `{name}`\n"
                f"- Wire: `{wire}` (`{model}`)\n"
                f"- Error code: `{err_code}`\n"
                f"- Action: Switch wire or retry once prerequisites are fixed."
            ),
            spoken_brief=f"Urgent swarm alert. Worker {name} failed on {wire} with {err_code.replace('_', ' ')}.",
            warden=warden_info,
        )
        worker["last_seq"] = item["seq"]
        swarm_state = self.get_swarm(room=room)
        self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
        return dict(worker), item, swarm_state

    def _monitor_worker_process(
        self,
        *,
        name: str,
        proc: subprocess.Popen[str],
        room: str,
        repo: str,
        wire: str,
        model: str,
        base_url: str,
        brief: str,
        pando_store: str,
        sprig_dry_run: bool,
    ) -> None:
        """Background thread capturing live sprig worker stdout/stderr into the Willow stream."""
        pid = int(proc.pid)
        timed_out = False
        try:
            try:
                stdout, stderr = proc.communicate(timeout=WORKER_TIMEOUT_SEC)
            except subprocess.TimeoutExpired:
                timed_out = True
                terminate_process_cleanly(proc, grace_sec=0.5)
                stdout, stderr = proc.communicate(timeout=5)
        except Exception as exc:
            stdout, stderr = "", str(exc)
        rc = proc.returncode if proc.returncode is not None else 1

        with self._lock:
            if pid in self._worker_killed:
                self._worker_killed.discard(pid)
                if self._worker_procs.get(name) is proc:
                    self._worker_procs.pop(name, None)
                return
            current = self._worker_procs.get(name)
            if current is not proc:
                return
            self._worker_procs.pop(name, None)

            if timed_out:
                self._record_worker_error_unlocked(
                    name=name,
                    repo=repo,
                    room=room,
                    wire=wire,
                    model=model,
                    base_url=base_url,
                    brief=brief,
                    pando_store=pando_store,
                    sprig_dry_run=sprig_dry_run,
                    state_val="error",
                    err_code="worker_timeout",
                    err_msg=f"The worker was stopped after {WORKER_TIMEOUT_SEC / 60:g} minutes.",
                    exit_code=rc,
                )
                return

            if rc == 0:
                answer = ""
                usage: dict[str, Any] | None = None
                warden: dict[str, Any] | None = None
                out_text = (stdout or "").strip()
                parsed: dict[str, Any] | None = None
                if out_text:
                    for line in reversed(out_text.splitlines()):
                        cand = line.strip()
                        if cand.startswith("{") and cand.endswith("}"):
                            try:
                                obj = json.loads(cand)
                                if isinstance(obj, dict):
                                    parsed = obj
                                    break
                            except ValueError:
                                continue
                if parsed is not None:
                    w_raw = parsed.get("warden") if isinstance(parsed.get("warden"), dict) else {}
                    if (
                        str(w_raw.get("verdict") or "").lower() == "deny"
                        or int(w_raw.get("denies") or 0) > 0
                    ):
                        self._record_worker_error_unlocked(
                            name=name,
                            repo=repo,
                            room=room,
                            wire=wire,
                            model=model,
                            base_url=base_url,
                            brief=brief,
                            pando_store=pando_store,
                            sprig_dry_run=sprig_dry_run,
                            state_val="denied",
                            err_code="warden_denied",
                            err_msg=str(parsed.get("answer") or "Action denied by Warden."),
                            exit_code=3,
                        )
                        return
                    answer = str(parsed.get("answer") or "").strip() or out_text[:1200]
                    raw_usage = parsed.get("usage") if isinstance(parsed.get("usage"), dict) else {}
                    if raw_usage:
                        usage = {
                            "input_tokens": int(raw_usage.get("input_tokens") or 0),
                            "output_tokens": int(raw_usage.get("output_tokens") or 0),
                            "cached_tokens": int(
                                raw_usage.get("cache_read_input_tokens")
                                or raw_usage.get("cached_tokens")
                                or 0
                            ),
                            "thought_tokens": int(raw_usage.get("thought_tokens") or 0),
                            "context_tokens": int(raw_usage.get("input_tokens") or 0),
                            "context_ceiling": int(
                                raw_usage.get("context_ceiling")
                                or context_ceiling_for_model(wire, model)
                            ),
                            "tier": "neon" if "neon" in model else "flash",
                            "est_cost_usd": float(raw_usage.get("est_cost_usd") or 0.0),
                        }
                    warden = warden_result(w_raw, self.warden_mode)
                else:
                    answer = (
                        out_text[:1600]
                        if out_text
                        else f"Worker {name} completed cleanly with exit code 0."
                    )

                item = self._add_item_unlocked(
                    room=room,
                    repo=repo,
                    author=f"swarm:{name}",
                    kind="swarm_post",
                    priority="P1",
                    status="unread",
                    title=f"{name} ({wire}/{model}) completed on {repo}",
                    body=answer,
                    warden=warden,
                    usage=usage,
                )
                for w in self._workers:
                    if w["name"] == name:
                        w["state"] = "done"
                        w["pid"] = None
                        w["exit_code"] = 0
                        w["error_code"] = None
                        w["error_message"] = None
                        w["last_seq"] = item["seq"]
                        w["pando_hash"] = item["pando_hash"]
                        w["updated_at"] = utc_now_iso()
                        break
                swarm_state = self.get_swarm(room=room)
                self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
                return

            err_code, err_msg = self._classify_worker_error(rc, stdout or "", stderr or "")
            state_val = "denied" if (rc == 3 or err_code == "warden_denied") else "error"
            self._record_worker_error_unlocked(
                name=name,
                repo=repo,
                room=room,
                wire=wire,
                model=model,
                base_url=base_url,
                brief=brief,
                pando_store=pando_store,
                sprig_dry_run=sprig_dry_run,
                state_val=state_val,
                err_code=err_code,
                err_msg=err_msg,
                exit_code=rc,
            )

    def _launch_live_worker_unlocked(
        self,
        *,
        name: str,
        brief: str,
        repo: str,
        room: str,
        wire: str,
        model: str,
        base_url: str,
        pando_store: str,
        sprig_dry_run: bool,
        action_label: str = "Spawned",
    ) -> tuple[int, dict[str, Any]]:
        """Validate prerequisites fail-closed and spawn a real background sprig worker."""
        if sprig_dry_run and wire != "gemini":
            return 400, _error(
                "dry_run_unsupported",
                f"Wire '{wire}' has no dry run: it would be a real run. Use gemini.",
            )
        refused = self._refuse_base_url(base_url)
        if refused is not None:
            return 400, refused
        if name not in self._worker_procs and len(self._worker_procs) >= MAX_LIVE_WORKERS:
            return 429, _error(
                "too_many_workers",
                f"{MAX_LIVE_WORKERS} workers are running. Wait for one to end, or stop one.",
            )
        self._kill_worker_proc_unlocked(name)
        sprig_bin, err_code, err_msg = self._validate_wire_prereqs(
            wire, base_url=base_url, sprig_dry_run=sprig_dry_run
        )
        if err_code is not None or not sprig_bin:
            worker, item, swarm_state = self._record_worker_error_unlocked(
                name=name,
                repo=repo,
                room=room,
                wire=wire,
                model=model,
                base_url=base_url,
                brief=brief,
                pando_store=pando_store,
                sprig_dry_run=sprig_dry_run,
                state_val="denied" if err_code == "warden_denied" else "error",
                err_code=err_code or "binary_not_found",
                err_msg=err_msg or "Wire prerequisites missing.",
                exit_code=None,
            )
            return 503, {
                "ok": False,
                "error": {
                    "code": err_code or "binary_not_found",
                    "message": err_msg or "Wire prerequisites missing.",
                    "warden_verdict": None,
                },
                "worker": worker,
                "seq": item["seq"],
                "item": item,
                "swarm": swarm_state,
            }

        repo_cwd = self._resolve_repo_cwd(repo)
        project_root = Path(__file__).resolve().parents[2]
        skills_dir = project_root / "skills"
        default_hooks_cfg = project_root / "skills" / "daisugi-swarm" / "hooks.json"

        argv = [
            sprig_bin,
            "--wire",
            wire,
            "--model",
            model,
            "--warden",
            self.live_warden,
            "--pando-store",
            pando_store or "work",
            "--json",
        ]
        if base_url and wire in ("gemini", "anthropic", "openai"):
            argv.extend(["--base-url", base_url])
        if sprig_dry_run and wire == "gemini":
            argv.append("--dry-run")
        if skills_dir.is_dir():
            argv.extend(["--skill-dir", str(skills_dir)])
        in_swarm = os.environ.get("DAISUGI_SWARM_DIR") and os.environ.get("DAISUGI_SWARM_WORKER")
        if in_swarm and default_hooks_cfg.is_file():
            argv.extend(["--hooks-config", str(default_hooks_cfg)])
        argv.extend(["--", brief])

        worker_env = self._build_worker_env(wire)
        try:
            proc = subprocess.Popen(
                argv,
                cwd=str(repo_cwd),
                env=worker_env,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                shell=False,
                start_new_session=(os.name == "posix"),
            )
        except (FileNotFoundError, PermissionError, OSError) as exc:
            worker, item, swarm_state = self._record_worker_error_unlocked(
                name=name,
                repo=repo,
                room=room,
                wire=wire,
                model=model,
                base_url=base_url,
                brief=brief,
                pando_store=pando_store,
                sprig_dry_run=sprig_dry_run,
                state_val="error",
                err_code="binary_not_found",
                err_msg=f"Failed to launch sprig worker: {exc}",
                exit_code=127,
            )
            return 503, {
                "ok": False,
                "error": {
                    "code": "binary_not_found",
                    "message": f"Failed to launch sprig worker: {exc}",
                    "warden_verdict": None,
                },
                "worker": worker,
                "seq": item["seq"],
                "item": item,
                "swarm": swarm_state,
            }

        self._worker_procs[name] = proc
        worker = {
            "name": name,
            "state": "working",
            "wire": wire,
            "model": model,
            "base_url": base_url,
            "repo": repo,
            "room": room,
            "pando_store": pando_store,
            "pando_hash": _short_hash(f"{name}:{proc.pid}:{time.time()}"),
            "last_seq": self._seq + 1,
            "task": brief[:160],
            "brief": brief,
            "pid": proc.pid,
            "exit_code": None,
            "error_code": None,
            "error_message": None,
            "sprig_dry_run": bool(sprig_dry_run),
            "updated_at": utc_now_iso(),
        }
        self._workers = [w for w in self._workers if w["name"] != name] + [worker]
        item = self._add_item_unlocked(
            room=room,
            repo=repo,
            author=f"swarm:{name}",
            kind="swarm_post",
            priority="P1",
            status="unread",
            title=f"{action_label} {name} on {repo} ({wire} / {model})",
            body=brief,
        )
        worker["last_seq"] = item["seq"]
        swarm_state = self.get_swarm(room=room)
        self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])

        monitor = threading.Thread(
            target=self._monitor_worker_process,
            kwargs={
                "name": name,
                "proc": proc,
                "room": room,
                "repo": repo,
                "wire": wire,
                "model": model,
                "base_url": base_url,
                "brief": brief,
                "pando_store": pando_store,
                "sprig_dry_run": sprig_dry_run,
            },
            name=f"canopy-worker-{name}",
            daemon=True,
        )
        monitor.start()
        return 200, {
            "ok": True,
            "seq": item["seq"],
            "worker": dict(worker),
            "item": item,
            "swarm": swarm_state,
        }

    def get_swarm(self, *, room: str = "#swarm", since: int = 0) -> dict[str, Any]:
        with self._lock:
            room_norm = room if room.startswith("#") else f"#{room}"
            msgs = [dict(it) for it in self._items if it["room"] == room_norm and it["seq"] > since]
            return {
                "ok": True,
                "room": room_norm,
                "supported_wires": list(SUPPORTED_WIRES),
                "workers": [dict(w) for w in self._workers],
                "messages": msgs[-40:],
                "kaggle": json.loads(json.dumps(self._kaggle)),
            }

    def handle_swarm(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        action = str(body.get("action") or "post").strip().lower()
        room = str(body.get("room") or "#swarm").strip() or "#swarm"
        if not room.startswith("#"):
            room = "#" + room
        if body.get("hooks_config"):
            # Sprig runs that file's commands without asking the warden.
            return 400, _error("hooks_config_not_allowed", "A request cannot name a hooks file.")
        if action in ("start_kaggle", "start_dryrun_swarm") and not self.dry_run:
            return 409, _error(
                "demo_only", "This round is simulated. Turn on sandbox mode to run it."
            )

        with self._lock:
            if action == "post":
                text = str(body.get("text") or "").strip()
                if not text:
                    return 400, {
                        "ok": False,
                        "error": {
                            "code": "empty_post",
                            "message": "Provide text to post to the swarm board.",
                            "warden_verdict": None,
                        },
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
                name = (
                    str(body.get("name") or f"worker-{len(self._workers) + 1}")
                    .strip()
                    .lower()
                    .replace(" ", "-")[:24]
                )
                brief = str(
                    body.get("brief") or "Investigate workspace tests and report back."
                ).strip()
                repo = str(body.get("repo") or "openDaisugi").strip()
                raw_wire = (
                    str(body.get("wire") or ("dryrun" if self.dry_run else "gemini"))
                    .strip()
                    .lower()
                )
                raw_model = str(body.get("model") or "").strip()
                raw_base = str(body.get("base_url") or "").strip()
                pando_store = str(body.get("pando_store") or "work").strip() or "work"
                sprig_dry = bool(body.get("sprig_dry_run") or body.get("dry_run"))

                if self.dry_run:
                    wire_label = raw_wire if raw_wire in (*SUPPORTED_WIRES, "dryrun") else "dryrun"
                    model_label = raw_model or WIRE_DEFAULT_MODELS.get(
                        wire_label, self.default_model
                    )
                    worker = {
                        "name": name,
                        "state": "working",
                        "wire": wire_label,
                        "model": model_label,
                        "base_url": raw_base,
                        "repo": repo,
                        "room": room,
                        "pando_hash": _short_hash(f"{name}:{time.time()}"),
                        "last_seq": self._seq + 1,
                        "task": brief[:160],
                        "brief": brief,
                        "error_code": None,
                        "error_message": None,
                        "updated_at": utc_now_iso(),
                    }
                    self._workers = [w for w in self._workers if w["name"] != name] + [worker]
                    item = self._add_item_unlocked(
                        room=room,
                        repo=repo,
                        author=f"swarm:{name}",
                        kind="swarm_post",
                        priority="P1",
                        status="unread",
                        title=f"Spawned {name} on {repo} ({wire_label} / {model_label})",
                        body=brief,
                    )
                    worker["last_seq"] = item["seq"]
                    swarm_state = self.get_swarm(room=room)
                    self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
                    return 200, {
                        "ok": True,
                        "seq": item["seq"],
                        "worker": dict(worker),
                        "item": item,
                        "swarm": swarm_state,
                    }

                wire, model, base_url = normalize_wire_spec(
                    raw_wire, model=raw_model, base_url=raw_base, default_wire="gemini"
                )
                if wire is None:
                    return 400, {
                        "ok": False,
                        "error": {
                            "code": "invalid_wire",
                            "message": f"Unsupported wire '{raw_wire}'. Use one of: {', '.join(SUPPORTED_WIRES)}, local.",
                            "warden_verdict": None,
                        },
                    }
                return self._launch_live_worker_unlocked(
                    name=name,
                    brief=brief,
                    repo=repo,
                    room=room,
                    wire=wire,
                    model=model,
                    base_url=base_url,
                    pando_store=pando_store,
                    sprig_dry_run=sprig_dry,
                    action_label="Spawned",
                )

            if action in ("switch_wire", "retry"):
                name = str(body.get("name") or "").strip()
                existing = next((w for w in self._workers if w["name"] == name), None)
                if existing is None:
                    return 404, {
                        "ok": False,
                        "error": {
                            "code": "worker_not_found",
                            "message": f"Worker not found: {name or '(empty)'}",
                            "warden_verdict": None,
                        },
                    }
                repo = str(body.get("repo") or existing.get("repo") or "openDaisugi").strip()
                target_room = (
                    str(body.get("room") or existing.get("room") or room).strip() or "#swarm"
                )
                if not target_room.startswith("#"):
                    target_room = "#" + target_room
                brief = str(
                    body.get("brief")
                    or existing.get("brief")
                    or existing.get("task")
                    or "Continue assigned task."
                ).strip()
                pando_store = (
                    str(body.get("pando_store") or existing.get("pando_store") or "work").strip()
                    or "work"
                )

                if action == "switch_wire":
                    raw_wire = str(body.get("wire") or "").strip().lower()
                    if not raw_wire:
                        return 400, {
                            "ok": False,
                            "error": {
                                "code": "missing_wire",
                                "message": "Provide target wire for switch_wire.",
                                "warden_verdict": None,
                            },
                        }
                    raw_model = str(body.get("model") or "").strip()
                    raw_base = str(body.get("base_url") or "").strip()
                    sprig_dry = bool(body.get("sprig_dry_run") or body.get("dry_run"))
                else:
                    raw_wire = (
                        str(body.get("wire") or existing.get("wire") or "gemini").strip().lower()
                    )
                    raw_model = str(body.get("model") or existing.get("model") or "").strip()
                    raw_base = str(
                        body.get("base_url")
                        if body.get("base_url") is not None
                        else (existing.get("base_url") or "")
                    ).strip()
                    sprig_dry = bool(
                        body.get("sprig_dry_run")
                        if body.get("sprig_dry_run") is not None
                        else (
                            body.get("dry_run")
                            if body.get("dry_run") is not None
                            else existing.get("sprig_dry_run")
                        )
                    )

                if self.dry_run:
                    wire_n, model_n, base_n = normalize_wire_spec(
                        raw_wire, model=raw_model, base_url=raw_base, default_wire="gemini"
                    )
                    if wire_n is None:
                        return 400, {
                            "ok": False,
                            "error": {
                                "code": "invalid_wire",
                                "message": f"Unsupported wire '{raw_wire}'.",
                                "warden_verdict": None,
                            },
                        }
                    existing["wire"] = wire_n
                    existing["model"] = model_n
                    existing["base_url"] = base_n
                    existing["state"] = "working"
                    existing["error_code"] = None
                    existing["error_message"] = None
                    existing["updated_at"] = utc_now_iso()
                    item = self._add_item_unlocked(
                        room=target_room,
                        repo=repo,
                        author=f"swarm:{name}",
                        kind="swarm_post",
                        priority="P1",
                        status="unread",
                        title=f"{'Switched wire for' if action == 'switch_wire' else 'Retried'} {name} -> {wire_n}/{model_n}",
                        body=brief,
                    )
                    existing["last_seq"] = item["seq"]
                    swarm_state = self.get_swarm(room=target_room)
                    self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
                    return 200, {
                        "ok": True,
                        "seq": item["seq"],
                        "worker": dict(existing),
                        "item": item,
                        "swarm": swarm_state,
                    }

                wire, model, base_url = normalize_wire_spec(
                    raw_wire, model=raw_model, base_url=raw_base, default_wire="gemini"
                )
                if wire is None:
                    return 400, {
                        "ok": False,
                        "error": {
                            "code": "invalid_wire",
                            "message": f"Unsupported wire '{raw_wire}'. Use one of: {', '.join(SUPPORTED_WIRES)}, local.",
                            "warden_verdict": None,
                        },
                    }
                return self._launch_live_worker_unlocked(
                    name=name,
                    brief=brief,
                    repo=repo,
                    room=target_room,
                    wire=wire,
                    model=model,
                    base_url=base_url,
                    pando_store=pando_store,
                    sprig_dry_run=sprig_dry,
                    action_label="Switched wire for" if action == "switch_wire" else "Retried",
                )

            if action == "kill":
                name = str(body.get("name") or "").strip()
                killed_live, killed_pid = self._kill_worker_proc_unlocked(name)
                self._workers = [w for w in self._workers if w["name"] != name]
                pid_note = (
                    f" (process group pgid={killed_pid} terminated)"
                    if killed_live and killed_pid
                    else ""
                )
                item = self._add_item_unlocked(
                    room=room,
                    repo="openDaisugi",
                    author="system",
                    kind="swarm_post",
                    priority="P2",
                    status="read",
                    title=f"Retired worker {name or 'unknown'}",
                    body=f"Worker `{name}` was terminated and cleaned up{pid_note}.",
                )
                swarm_state = self.get_swarm(room=room)
                self._broadcast_unlocked("swarm_update", swarm_state, seq=item["seq"])
                return 200, {
                    "ok": True,
                    "killed_live": killed_live,
                    "killed_pid": killed_pid,
                    "seq": item["seq"],
                    "item": item,
                    "swarm": swarm_state,
                }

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
                next_round = min(
                    int(self._kaggle.get("max_rounds") or 4),
                    int(self._kaggle.get("round") or 1) + 1,
                )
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
                "error": {
                    "code": "unknown_swarm_action",
                    "message": f"Unknown swarm action: {action}",
                    "warden_verdict": None,
                },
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
                want = (
                    bool(body["enabled"]) if body.get("enabled") is not None else not self.dry_run
                )
                if self.started_dry and not want:
                    return 409, {
                        "ok": False,
                        "error": {
                            "code": "started_in_sandbox",
                            "message": "This daemon was started with --dry-run. Start it without --dry-run for live turns.",
                            "warden_verdict": None,
                        },
                    }
                if want:
                    self._stop_workers_unlocked()
                self.dry_run = want
                self.wire = "dryrun" if self.dry_run else "gemini"
                self.warden_mode = "dryrun" if self.dry_run else self.live_warden
                if self.dry_run and not self._items:
                    self._seed_initial_state()
                elif not self.dry_run:
                    self._workers = [w for w in self._workers if w.get("wire") != "dryrun"]
            elif action in ("reset", "seed_demo"):
                self._stop_workers_unlocked()
                self.dry_run = True
                self.wire = "dryrun"
                self.warden_mode = "dryrun"
                self._seed_initial_state()
                emitted_seq = self._seq
            elif action.startswith("inject_") and not self.dry_run:
                return 409, _error(
                    "demo_only", "This event is simulated. Turn on sandbox mode to add it."
                )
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

            self._state_mut_version += 1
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
