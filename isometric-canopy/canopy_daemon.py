#!/usr/bin/env python3
"""
Canopy Pristine v8.5 Local Daemon & Static Snapshot Exporter.

Zero-external-dependency Python 3 ThreadingHTTPServer serving:
  - Static PWA files from isometric-canopy/web/ with strict
    fail-closed path-traversal rejection (Theorem T8)
  - Full CORS headers for :8090 / PWA / Tailscale remote origins
  - Progressive L0-L4 + v8.5 Pando R2 Memory Tree, Pluggable Harnesses, Voice & Multi-Lens REST API:
      GET  /api/health
      GET  /api/stack
      GET  /api/world            (alias: /api/manifest)
      GET  /api/sessions         (optional ?repo=<id>)
      GET  /api/focus
      POST /api/focus
      GET  /api/pando/status     (?store=work)
      GET  /api/pando/tree       (?branch=root&store=work)
      GET  /api/pando/node       (?branch=root&level=L&index=I&store=work)
      GET  /api/pando/leaf       (?branch=root&id=ID&store=work)
      GET  /api/pando/search     (?branch=root&q=...&limit=25&store=work)
      GET  /api/pando/zoom       (?key=<k>&depth=<d>&store=<work>)
      GET  /api/harnesses
      GET  /api/leads/stateless
      GET  /api/steward/state
      POST /api/steward/send
      POST /api/steward/run-once
      POST /api/setup/preview
      GET  /api/voice/status
      POST /api/voice/transcribe
      POST /api/voice/partial
      POST /api/chat             (sync 200 or async=true -> 202 job_id)
      GET  /api/chat/job/<id>
      GET  /api/chat/job/<id>/stream  (SSE real-time token stream)
      POST /api/chat/job/<id>/cancel
      GET  /api/chat/history     (optional ?limit=40&repo=<id>)
      POST /api/chat/clear
      GET  /api/colony           (optional ?view=leads|filesystem)
      GET  /api/kanban           (optional ?view=leads|filesystem)
"""

from __future__ import annotations

import argparse
import base64
import concurrent.futures
import gzip
import hashlib
import hmac
import json
import mimetypes
import os
import queue
import re
import secrets
import select
import socket
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Callable

# Ensure local package import works regardless of caller CWD.
SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from canopy_core import (  # noqa: E402
    CANOPY_VERSION,
    DEFAULT_CHATTERBOX_VOICE_ID,
    DEFAULT_KOKORO_URL,
    DEFAULT_VOICE_URL,
    DEFAULT_WARDEN_MODE,
    MAX_VOICE_AUDIO_BYTES,
    CanopyV1Engine,
    ChatHistoryStore,
    ChatJobManager,
    FocusStore,
    LocalTTSManager,
    build_colony_projection,
    build_gui_deeplink,
    build_kanban_projection,
    build_stack_wiring,
    discover_all_sessions,
    discover_sessions_for_repo,
    folder_in_root,
    handle_chat_turn,
    list_harnesses,
    normalize_warden_mode,
    pando_is_available,
    pando_leaf,
    pando_node,
    pando_search,
    pando_status,
    pando_tree,
    pando_zoom,
    preview_setup_action,
    probe_stateless_leads,
    probe_steward_state,
    probe_voice_status,
    proxy_voice_audio,
    resolve_safe_path,
    scan_world,
    scrub_recursive,
    steward_run_once,
    steward_send,
    strip_markdown_for_speech,
    summarize_harnesses,
    summarize_stateless_leads,
    utc_now_iso,
    verify_installed_harnesses,
    ws_accept_key,
    ws_encode_frame,
    ws_read_client_frame,
)

DEFAULT_WEB_DIR = SCRIPT_DIR / "web"
DEFAULT_SNAPSHOT_PATH = DEFAULT_WEB_DIR / "demo-snapshot.json"
MAX_HTTP_POST_BYTES = 65536
MAX_V1_MULTIMODAL_HTTP_BYTES = 14 * 1024 * 1024  # 14 MiB base64 JSON envelope
STRICT_CANOPY_CSP = (
    "default-src 'self'; "
    "script-src 'self'; "
    "style-src 'self'; "
    "img-src 'self' data: blob:; "
    "media-src 'self' data: blob:; "
    "connect-src 'self' ws: wss:; "
    "font-src 'self'; "
    "object-src 'none'; "
    "base-uri 'self'; "
    "frame-ancestors 'self'"
)

mimetypes.add_type("application/manifest+json", ".webmanifest")
mimetypes.add_type("application/javascript; charset=utf-8", ".js")
mimetypes.add_type("image/svg+xml", ".svg")
mimetypes.add_type("image/webp", ".webp")

COMPRESSIBLE_STATIC_SUFFIXES = frozenset(
    {".html", ".htm", ".js", ".css", ".svg", ".json", ".webmanifest", ".md", ".txt", ".xml"}
)
CACHEABLE_ASSET_SUFFIXES = frozenset({".webp", ".png", ".svg", ".jpg", ".jpeg", ".ico", ".woff2"})
GZIP_MIN_BYTES = 512

WILLOW_ROOM_NAME_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$")


def _willow_room_roots(
    *,
    home_dir: Path | None = None,
    extra_roots: list[Path] | None = None,
) -> list[Path]:
    """Return ordered, deduplicated local directories that may contain Willow rooms."""
    home = (home_dir.expanduser() if home_dir is not None else Path.home()).resolve(strict=False)
    candidates: list[Path] = []
    if extra_roots:
        for r in extra_roots:
            candidates.append(Path(r).expanduser())
    for env_key in ("COPPICE_DAISUGI_DATA_DIR", "OPENDAISUGI_HOME", "DAISUGI_DATA_DIR"):
        raw = os.environ.get(env_key, "").strip()
        if raw:
            candidates.append(Path(raw).expanduser() / "rooms")
    xdg = os.environ.get("XDG_DATA_HOME", "").strip()
    if xdg:
        candidates.append(Path(xdg).expanduser() / "opendaisugi" / "rooms")
    pando_dir = os.environ.get("PANDO_DATA_DIR", "").strip()
    if pando_dir:
        candidates.append(Path(pando_dir).expanduser() / "rooms")
    if xdg:
        candidates.append(Path(xdg).expanduser() / "pando" / "rooms")
    candidates.append(home / ".local" / "share" / "pando" / "rooms")
    candidates.append(home / ".local" / "share" / "opendaisugi" / "rooms")

    seen: set[str] = set()
    roots: list[Path] = []
    for c in candidates:
        resolved = c.resolve(strict=False)
        key = str(resolved)
        if key in seen:
            continue
        seen.add(key)
        roots.append(resolved)
    return roots


def _summarize_local_willow_room(room_dir: Path) -> dict[str, Any] | None:
    """Read-only summary of one local Willow room directory (room.json or events/*.json)."""
    meta_path = room_dir / "room.json"
    events_dir = room_dir / "events"
    summaries_dir = room_dir / "summaries"
    has_meta = meta_path.is_file()
    event_files: list[Path] = []
    if events_dir.is_dir():
        try:
            event_files = sorted(
                p for p in events_dir.iterdir() if p.is_file() and p.suffix == ".json"
            )
        except OSError:
            event_files = []
    if not has_meta and not event_files:
        return None

    meta: dict[str, Any] = {}
    if has_meta:
        try:
            parsed_meta = json.loads(meta_path.read_text(encoding="utf-8"))
            if isinstance(parsed_meta, dict):
                meta = parsed_meta
        except (OSError, ValueError):
            meta = {}

    name = str(meta.get("room_id") or room_dir.name).strip()
    if not WILLOW_ROOM_NAME_RE.match(name):
        return None

    parent_ids: set[str] = set()
    event_ids: set[str] = set()
    participants: set[str] = set()
    last_activity = 0
    latest_summary = ""
    raw_created = meta.get("created_ms")
    if isinstance(raw_created, int) and raw_created > 0:
        last_activity = raw_created

    for ev_path in event_files:
        try:
            ev = json.loads(ev_path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            continue
        if not isinstance(ev, dict):
            continue
        ev_id = str(ev.get("event_id") or ev_path.stem).strip()
        if ev_id:
            event_ids.add(ev_id)
        raw_parents = ev.get("parents")
        if isinstance(raw_parents, list):
            for p_id in raw_parents:
                if isinstance(p_id, str) and p_id:
                    parent_ids.add(p_id)
        author = str(ev.get("author") or "").strip()
        if author:
            participants.add(author)
        hlc_ms = ev.get("hlc_ms")
        ts = hlc_ms if isinstance(hlc_ms, int) and hlc_ms >= 0 else 0
        payload = ev.get("payload") if isinstance(ev.get("payload"), dict) else {}
        cand_summary = str(payload.get("summary") or "").strip()
        if not cand_summary:
            raw_text = str(payload.get("text") or "").strip()
            if raw_text:
                cand_summary = raw_text.splitlines()[0][:140]
        if ts >= last_activity:
            last_activity = ts
            if cand_summary:
                latest_summary = cand_summary

    heads = sorted(event_ids - parent_ids)
    summary_count = 0
    if summaries_dir.is_dir():
        try:
            summary_count = sum(
                1 for p in summaries_dir.iterdir() if p.is_file() and p.suffix == ".json"
            )
        except OSError:
            summary_count = 0

    remote = meta.get("remote") if isinstance(meta.get("remote"), dict) else None
    out: dict[str, Any] = {
        "name": name,
        "event_count": len(event_files),
        "summary_count": summary_count,
        "heads": heads,
        "has_remote": remote is not None,
        "last_activity": last_activity,
        "latest_summary": latest_summary,
        "participants": sorted(participants),
    }
    if remote and remote.get("transport"):
        out["remote_transport"] = str(remote.get("transport"))
    return out


def discover_local_willow_rooms(
    *,
    home_dir: Path | None = None,
    extra_roots: list[Path] | None = None,
) -> list[dict[str, Any]]:
    """Scan standard local Willow room roots and return deduplicated room summaries."""
    seen: set[str] = set()
    rooms: list[dict[str, Any]] = []
    for root in _willow_room_roots(home_dir=home_dir, extra_roots=extra_roots):
        if not root.is_dir():
            continue
        try:
            entries = sorted(root.iterdir(), key=lambda p: p.name)
        except OSError:
            continue
        for entry in entries:
            if entry.name.startswith(".") or entry.is_symlink() or not entry.is_dir():
                continue
            if not WILLOW_ROOM_NAME_RE.match(entry.name):
                continue
            info = _summarize_local_willow_room(entry)
            if not info:
                continue
            rname = info["name"]
            if rname in seen:
                continue
            seen.add(rname)
            rooms.append(info)
    rooms.sort(key=lambda r: (-int(r.get("last_activity") or 0), str(r.get("name") or "")))
    return rooms


def _host_name(netloc: str) -> str:
    """The lower-case host name of a Host header or an origin's netloc, or ""."""
    try:
        return (urllib.parse.urlsplit("//" + netloc.strip()).hostname or "").lower()
    except ValueError:
        return ""


# The POST routes a daemon in demo mode answers. None of them starts a program:
# the v1 chat answers from the demo engine. Every other POST is refused there,
# so a new route stays shut in demo mode until it is named here.
_DEMO_POSTS = frozenset(
    {
        "/api/v1/chat",
        "/api/v1/multimodal",
        "/api/v1/triage",
        "/api/v1/swarm",
        "/api/v1/dryrun",
        "/api/v1/notes",
        "/api/willow/room",
        "/api/focus",
        "/api/setup/preview",
        "/api/voice/tts",
        "/api/voice/tts/stream",
        "/api/voice/tts/unload",
        "/api/voice/transcribe",
        "/api/voice/partial",
        "/api/v1/voice/tts",
        "/api/v1/voice/tts/stream",
        "/api/v1/voice/tts/unload",
        "/api/v1/voice/transcribe",
        "/api/v1/voice/partial",
        "/api/chat/clear",
    }
)


def _demo_answers(route: str) -> bool:
    return route in _DEMO_POSTS or (
        route.startswith("/api/chat/job/") and route.endswith("/cancel")
    )


class CanopyThreadingHTTPServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True
    request_queue_size = 64

    def server_bind(self) -> None:
        # Skip blocking reverse-DNS socket.getfqdn() lookup (saves 5-10s offline/sandboxed).
        self.socket.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.socket.bind(self.server_address)
        host, port = self.server_address[:2]
        self.server_name = str(host or "127.0.0.1")
        self.server_port = int(self.socket.getsockname()[1])


class CanopyDaemonContext:
    """Shared read-only configuration and non-blocking TTL caches for HTTP threads."""

    def __init__(
        self,
        *,
        root_dir: Path,
        web_dir: Path,
        state_dir: Path | None = None,
        steward_state_dir: Path | None = None,
        home_dir: Path | None = None,
        base_url: str = "http://127.0.0.1:8096",
        voice_url: str = DEFAULT_VOICE_URL,
        kokoro_url: str = DEFAULT_KOKORO_URL,
        voice_token: str | None = None,
        chat_cmd: str | None = None,
        default_harness: str = "auto",
        warden_mode: str = DEFAULT_WARDEN_MODE,
        allow_live_ls: bool = False,
        enable_local_tts: bool = True,
        dry_run: bool = False,
        api_token: str | None = None,
        allowed_origins: list[str] | None = None,
        silent: bool = False,
        daisugi_bin: str | Path | None = None,
        pando_dir: str | Path | None = None,
        sprig_bin: str | Path | None = None,
    ) -> None:
        self.root_dir = root_dir.expanduser().resolve(strict=False)
        self.web_dir = web_dir.expanduser().resolve(strict=False)
        self.home_dir = home_dir
        self.steward_state_dir = steward_state_dir
        self.daisugi_bin = str(daisugi_bin).strip() if daisugi_bin else None
        self.pando_dir = Path(pando_dir).expanduser() if pando_dir else None
        self.sprig_bin = str(sprig_bin).strip() if sprig_bin else None
        self.focus_store = FocusStore(state_dir=state_dir, home_dir=home_dir)
        self.chat_history = ChatHistoryStore(self.focus_store.state_dir)
        self.chat_jobs = ChatJobManager()
        self.base_url = base_url.rstrip("/")
        self.voice_url = (voice_url or DEFAULT_VOICE_URL).rstrip("/")
        self.kokoro_url = (kokoro_url or DEFAULT_KOKORO_URL).rstrip("/")
        self.voice_token = voice_token
        self.chat_cmd = chat_cmd
        self.default_harness = str(default_harness or "auto").strip().lower() or "auto"
        self.warden_mode = normalize_warden_mode(warden_mode)
        self.allow_live_ls = bool(allow_live_ls)
        self.enable_local_tts = bool(enable_local_tts)
        self.dry_run = bool(dry_run)
        # Every /api and /ws request must carry this token.
        self.api_token = (api_token or "").strip() or secrets.token_urlsafe(24)
        self.allowed_origins: set[str] = {
            o.strip().rstrip("/").lower() for o in (allowed_origins or []) if o and o.strip()
        }
        # The names this daemon answers to. A website can point a name of its
        # own at this machine; the Host header then holds that name.
        self.host_names: set[str] = {"127.0.0.1", "localhost", "::1"}
        for url in (self.base_url, *self.allowed_origins):
            name = _host_name(urllib.parse.urlsplit(url).netloc)
            if name and name not in ("0.0.0.0", "::"):
                self.host_names.add(name)
        self.local_tts = LocalTTSManager(home_dir=home_dir)
        self.silent = silent
        host_label = urllib.parse.urlparse(self.base_url).netloc or "127.0.0.1:8096"
        self.v1 = CanopyV1Engine(
            root_dir=self.root_dir,
            host_label=host_label,
            dry_run=self.dry_run,
            warden_mode=self.warden_mode,
            world_provider=lambda: self.get_world(refresh=False, allow_stale=True),
            daisugi_bin=self.daisugi_bin,
            pando_dir=self.pando_dir,
            sprig_bin=self.sprig_bin,
            home_dir=self.home_dir,
        )
        self._lock = threading.Lock()
        self._bg_pool = concurrent.futures.ThreadPoolExecutor(
            max_workers=6,
            thread_name_prefix="canopy-bg",
        )
        self._bg_inflight: set[str] = set()
        self._bg_closed: bool = False
        self._world_cache: dict[str, Any] | None = None
        self._world_raw_bytes: bytes | None = None
        self._world_gzip_bytes: bytes | None = None
        self._world_etag: str = ""
        self._world_ts: float = 0.0
        self._world_refreshing: bool = False
        self._world_warmer_stop = threading.Event()
        self._world_warmer_thread: threading.Thread | None = None
        self._v1_state_bytes_cache: tuple[dict[str, Any], bytes, bytes, str] | None = None
        self._last_client_ts: float = time.monotonic()
        self._static_cache: dict[str, tuple[int, int, bytes, bytes | None, str]] = {}
        self._sessions_cache: dict[str, Any] | None = None
        self._sessions_ts: float = 0.0
        self._steward_cache: dict[str, Any] | None = None
        self._steward_ts: float = 0.0
        self._stateless_leads_cache: dict[str, Any] | None = None
        self._stateless_leads_ts: float = 0.0
        self._stack_cache: dict[str, Any] | None = None
        self._stack_ts: float = 0.0
        self._voice_status_cache: dict[str, Any] | None = None
        self._voice_status_key: tuple[str, str, str | None, bool] | None = None
        self._voice_status_ts: float = 0.0
        self._health_meta_cache: dict[str, Any] | None = None
        self._health_meta_ts: float = 0.0
        self._pando_cache: dict[str, tuple[float, Any]] = {}
        self._lens_cache: dict[str, tuple[float, dict[str, Any]]] = {}
        self._willow_rooms_cache: list[dict[str, Any]] | None = None
        self._willow_rooms_ts: float = 0.0
        self._willow_room: dict[str, Any] = {
            "room": "canopy-floor",
            "lease": {
                "active": False,
                "holder": "",
                "holder_type": "human",
                "epoch": 1,
                "acquired_at": None,
                "ttl_sec": 180,
            },
            "humans": [
                {
                    "id": "operator",
                    "name": "Operator (You)",
                    "role": "supervisor",
                    "status": "online",
                    "seen_at": utc_now_iso(),
                }
            ],
        }

    def _submit_bg_once(self, key: str, fn: Callable[[], None]) -> bool:
        """Schedule a single-flight background task on the bounded pool without blocking."""
        with self._lock:
            if self._bg_closed or key in self._bg_inflight:
                return False
            self._bg_inflight.add(key)

        def _runner() -> None:
            try:
                fn()
            except Exception:
                pass
            finally:
                with self._lock:
                    self._bg_inflight.discard(key)

        try:
            self._bg_pool.submit(_runner)
            return True
        except RuntimeError:
            with self._lock:
                self._bg_inflight.discard(key)
            return False

    def _compute_health_meta(self) -> dict[str, Any]:
        pando_avail = pando_is_available(home_dir=self.home_dir)
        lenses = ["city", "colony", "kanban"]
        if pando_avail:
            lenses.append("memory")
        meta = {
            "pando_available": pando_avail,
            "lenses": lenses,
            "stateless_leads": summarize_stateless_leads(home_dir=self.home_dir),
            "harnesses": summarize_harnesses(
                home_dir=self.home_dir,
                default_harness=self.default_harness,
                warden_mode=self.warden_mode,
            ),
        }
        with self._lock:
            self._health_meta_cache = meta
            self._health_meta_ts = time.monotonic()
        return meta

    def _finalize_world_payload(
        self, world: dict[str, Any]
    ) -> tuple[dict[str, Any], bytes, bytes, str]:
        world.setdefault("boxRoots", {})["localBridgeUrl"] = self.base_url
        with self._lock:
            hm = self._health_meta_cache
        if hm is None:
            hm = self._compute_health_meta()
        world["pando_available"] = hm["pando_available"]
        world["harnesses"] = hm["harnesses"]
        world["rooms"] = self.get_willow_rooms(refresh=False)
        raw = (json.dumps(world, ensure_ascii=False, separators=(",", ":")) + "\n").encode("utf-8")
        gz = gzip.compress(raw, compresslevel=5)
        etag = f'"{hashlib.sha256(raw).hexdigest()[:16]}"'
        return world, raw, gz, etag

    def _store_world_snapshot(
        self, world: dict[str, Any], *, stamp: float | None = None
    ) -> tuple[bytes, bytes, str]:
        world_obj, raw, gz, etag = self._finalize_world_payload(world)
        with self._lock:
            self._world_cache = world_obj
            self._world_raw_bytes = raw
            self._world_gzip_bytes = gz
            self._world_etag = etag
            self._world_ts = time.monotonic() if stamp is None else stamp
        return raw, gz, etag

    def _refresh_world_sync(self) -> None:
        world = scan_world(self.root_dir, include_git=True)
        self._store_world_snapshot(world)

    def _refresh_v1_state_sync(self) -> None:
        if not self.v1.dry_run:
            self.v1.refresh_live_pando_snapshot(store="work", ingest_willow=True)
        self.get_v1_state_bytes(refresh=False)

    def get_v1_state_bytes(self, *, refresh: bool = False) -> tuple[bytes, bytes, str]:
        """Return pre-serialized (raw_bytes, gzip_bytes, etag) for /api/v1/state in < 5 ms."""
        state = self.v1.get_state(refresh=refresh)
        cached = self._v1_state_bytes_cache
        if not refresh and cached is not None and cached[0] is state:
            return cached[1], cached[2], cached[3]
        raw = (json.dumps(state, ensure_ascii=False, separators=(",", ":")) + "\n").encode("utf-8")
        gz = gzip.compress(raw, compresslevel=5) if len(raw) >= GZIP_MIN_BYTES else b""
        etag = f'"{hashlib.sha256(raw).hexdigest()[:16]}"'
        self._v1_state_bytes_cache = (state, raw, gz, etag)
        return raw, gz, etag

    def _refresh_sessions_sync(self) -> dict[str, Any]:
        world = self.get_world(refresh=False, allow_stale=True)
        payload = discover_all_sessions(
            world_entries=world.get("entries", []),
            home_dir=self.home_dir,
            limit_per_harness=40,
        )
        with self._lock:
            self._sessions_cache = payload
            self._sessions_ts = time.monotonic()
            self._lens_cache.clear()
        return payload

    def _refresh_steward_sync(self) -> dict[str, Any]:
        payload = probe_steward_state(state_dir=self.steward_state_dir, home_dir=self.home_dir)
        with self._lock:
            self._steward_cache = payload
            self._steward_ts = time.monotonic()
            self._lens_cache.clear()
        return payload

    def _refresh_stateless_leads_sync(self) -> dict[str, Any]:
        payload = probe_stateless_leads(home_dir=self.home_dir)
        with self._lock:
            self._stateless_leads_cache = payload
            self._stateless_leads_ts = time.monotonic()
            self._lens_cache.clear()
        return payload

    def _refresh_stack_sync(self) -> dict[str, Any]:
        sessions = self.get_sessions(refresh=False)
        payload = build_stack_wiring(
            self.root_dir,
            home_dir=self.home_dir,
            steward_state_dir=self.steward_state_dir,
            session_counts=sessions.get("counts"),
        )
        with self._lock:
            self._stack_cache = payload
            self._stack_ts = time.monotonic()
        return payload

    def _refresh_voice_status_sync(self) -> dict[str, Any]:
        key = (self.voice_url, self.kokoro_url, self.voice_token, self.enable_local_tts)
        payload = probe_voice_status(
            voice_url=self.voice_url,
            kokoro_url=self.kokoro_url,
            voice_token=self.voice_token,
            home_dir=self.home_dir,
            enable_local_tts=self.enable_local_tts,
            local_tts_status=self.local_tts.status() if self.enable_local_tts else None,
        )
        with self._lock:
            self._voice_status_cache = payload
            self._voice_status_key = key
            self._voice_status_ts = time.monotonic()
        return payload

    def start_background_warmer(
        self, *, interval_sec: float = 25.0, seed_fast: bool = True
    ) -> None:
        """Pre-warm lightweight caches on startup and refresh v1/world on a low-CPU background loop.

        Heavy CLI probes (`/api/stack` -> `daisugi pando pending`, `/api/steward/state`,
        `/api/sessions`) stay on-demand stale-while-revalidate so idle CPU stays near 0%.
        """
        if self._health_meta_cache is None:
            try:
                self._compute_health_meta()
            except Exception:
                pass
        if seed_fast and self._world_cache is None:
            try:
                fast_world = scan_world(self.root_dir, include_git=False)
                self._store_world_snapshot(fast_world, stamp=time.monotonic() - 23.0)
            except Exception:
                pass

        # Warm world + v1 live state asynchronously so first /api/v1/state is < 5 ms.
        self._submit_bg_once("world", self._refresh_world_sync)
        self._submit_bg_once("v1_state", self._refresh_v1_state_sync)

        with self._lock:
            if self._world_warmer_thread is not None and self._world_warmer_thread.is_alive():
                return
            self._world_warmer_stop.clear()

            def _warmer_loop() -> None:
                tick = 0
                wait_sec = max(2.0, float(interval_sec))
                while not self._world_warmer_stop.wait(wait_sec):
                    tick += 1
                    self._submit_bg_once("v1_state", self._refresh_v1_state_sync)
                    active = (time.monotonic() - self._last_client_ts) < 120.0
                    if active or (tick % 3 == 0):
                        self._submit_bg_once("world", self._refresh_world_sync)
                    if tick % 3 == 0:
                        self._submit_bg_once("health_meta", self._compute_health_meta)

            t = threading.Thread(target=_warmer_loop, name="canopy-world-warmer", daemon=True)
            self._world_warmer_thread = t
            t.start()

    def stop_background_warmer(self) -> None:
        self._world_warmer_stop.set()
        with self._lock:
            self._bg_closed = True
        try:
            self.v1.shutdown()
        except Exception:
            pass
        try:
            self._bg_pool.shutdown(wait=False, cancel_futures=True)
        except TypeError:
            self._bg_pool.shutdown(wait=False)

    def get_static_cached(self, resolved: Path) -> tuple[bytes, bytes | None, str]:
        """Return (raw_bytes, gzip_bytes_or_None, etag) cached by (path, mtime_ns, size)."""
        st = resolved.stat()
        key = str(resolved)
        with self._lock:
            hit = self._static_cache.get(key)
            if hit is not None and hit[0] == st.st_mtime_ns and hit[1] == st.st_size:
                return hit[2], hit[3], hit[4]
        raw = resolved.read_bytes()
        etag = f'"{hashlib.sha256(raw).hexdigest()[:16]}"'
        gz: bytes | None = None
        if resolved.suffix.lower() in COMPRESSIBLE_STATIC_SUFFIXES and len(raw) >= GZIP_MIN_BYTES:
            gz = gzip.compress(raw, compresslevel=5)
        with self._lock:
            if len(self._static_cache) > 256:
                self._static_cache.clear()
            self._static_cache[key] = (st.st_mtime_ns, st.st_size, raw, gz, etag)
        return raw, gz, etag

    def invalidate_lens_cache(self) -> None:
        """Mark lens/session/steward caches stale without wiping values, then refresh in background."""
        with self._lock:
            self._sessions_ts = 0.0
            self._steward_ts = 0.0
            self._stateless_leads_ts = 0.0
            self._stack_ts = 0.0
            self._health_meta_ts = 0.0
            self._lens_cache.clear()
        self._submit_bg_once("sessions", self._refresh_sessions_sync)
        self._submit_bg_once("steward", self._refresh_steward_sync)
        self._submit_bg_once("stateless_leads", self._refresh_stateless_leads_sync)
        self._submit_bg_once("health_meta", self._compute_health_meta)

    def get_stateless_leads(self, *, refresh: bool = False) -> dict[str, Any]:
        now = time.monotonic()
        with self._lock:
            cached = self._stateless_leads_cache
            age = now - self._stateless_leads_ts
        if not refresh and cached is not None:
            if age >= 30.0:
                self._submit_bg_once("stateless_leads", self._refresh_stateless_leads_sync)
            return cached
        return self._refresh_stateless_leads_sync()

    def get_sessions(self, *, repo_q: str = "", refresh: bool = False) -> dict[str, Any]:
        now = time.monotonic()
        with self._lock:
            cached = self._sessions_cache
            age = now - self._sessions_ts
        if not refresh and cached is not None:
            if age >= 30.0:
                self._submit_bg_once("sessions", self._refresh_sessions_sync)
            if not repo_q:
                return cached
            low = repo_q.strip().lower()
            items = cached.get("sessions") if isinstance(cached.get("sessions"), list) else []
            world = self.get_world(refresh=False, allow_stale=True)
            target_path = ""
            target_name = ""
            for e in world.get("entries", []):
                eid = str(e.get("id") or e.get("jdId") or "")
                ename = str(e.get("name") or "")
                epath = str(e.get("path") or "")
                if low in (eid.lower(), ename.lower(), epath.lower()):
                    target_path = epath.rstrip("/")
                    target_name = ename.lower()
                    break
            matched = []
            for s in items:
                if not isinstance(s, dict):
                    continue
                rpath = str(s.get("repo_path") or "").rstrip("/")
                if (
                    str(s.get("repo_id") or "").lower() == low
                    or (target_name and str(s.get("repo_name") or "").lower() == target_name)
                    or (
                        target_path
                        and rpath
                        and (rpath == target_path or rpath.startswith(target_path + "/"))
                    )
                    or low in rpath.lower()
                    or low in str(s.get("repo_name") or "").lower()
                    or low in str(s.get("title") or "").lower()
                ):
                    matched.append(s)
            counts: dict[str, int] = {}
            for s in matched:
                h = str(s.get("harness") or "unknown")
                counts[h] = counts.get(h, 0) + 1
            return {
                "ok": True,
                "readonly": True,
                "write_ops": 0,
                "lock_acquired": False,
                "repo": repo_q,
                "total": len(matched),
                "counts": counts,
                "sessions": matched,
                "diagnostics": cached.get("diagnostics", {}),
                "cached": True,
                "scanned_at": cached.get("scanned_at") or utc_now_iso(),
            }
        if repo_q:
            world = self.get_world(refresh=False, allow_stale=True)
            return discover_sessions_for_repo(
                repo_q, world_entries=world.get("entries", []), home_dir=self.home_dir
            )
        return self._refresh_sessions_sync()

    def get_steward_state(self, *, refresh: bool = False) -> dict[str, Any]:
        now = time.monotonic()
        with self._lock:
            cached = self._steward_cache
            age = now - self._steward_ts
        if not refresh and cached is not None:
            if age >= 30.0:
                self._submit_bg_once("steward", self._refresh_steward_sync)
            return cached
        return self._refresh_steward_sync()

    def get_voice_status(self, *, refresh: bool = False) -> dict[str, Any]:
        now = time.monotonic()
        key = (self.voice_url, self.kokoro_url, self.voice_token, self.enable_local_tts)
        with self._lock:
            cached = self._voice_status_cache if self._voice_status_key == key else None
            age = now - self._voice_status_ts
        if not refresh and cached is not None:
            if age >= 15.0:
                self._submit_bg_once("voice_status", self._refresh_voice_status_sync)
            return cached
        return self._refresh_voice_status_sync()

    def get_pando_cached(
        self,
        cache_key: str,
        fetcher: Callable[[], Any],
        *,
        ttl_sec: float = 12.0,
        refresh: bool = False,
    ) -> Any:
        now = time.monotonic()
        with self._lock:
            hit = self._pando_cache.get(cache_key)
        if not refresh and hit is not None:
            ts, val = hit
            if (now - ts) >= ttl_sec:

                def _bg_pando() -> None:
                    fresh = fetcher()
                    with self._lock:
                        if len(self._pando_cache) > 96:
                            self._pando_cache.clear()
                        self._pando_cache[cache_key] = (time.monotonic(), fresh)

                self._submit_bg_once(f"pando:{cache_key}", _bg_pando)
            return val
        fresh = fetcher()
        with self._lock:
            if len(self._pando_cache) > 96:
                self._pando_cache.clear()
            self._pando_cache[cache_key] = (time.monotonic(), fresh)
        return fresh

    def get_willow_rooms(self, *, refresh: bool = False) -> list[dict[str, Any]]:
        now = time.monotonic()
        with self._lock:
            cached = self._willow_rooms_cache
            age = now - self._willow_rooms_ts
        if not refresh and cached is not None and age < 5.0:
            return [dict(r) for r in cached]
        extra_roots = [self.pando_dir / "rooms"] if self.pando_dir is not None else None
        discovered = discover_local_willow_rooms(home_dir=self.home_dir, extra_roots=extra_roots)
        with self._lock:
            self._willow_rooms_cache = discovered
            self._willow_rooms_ts = time.monotonic()
        return [dict(r) for r in discovered]

    def get_snapshot(self, *, refresh: bool = False) -> dict[str, Any]:
        world = self.get_world(refresh=refresh, allow_stale=not refresh)
        sessions = self.get_sessions(refresh=refresh)
        rooms = self.get_willow_rooms(refresh=refresh)
        return {
            "ok": True,
            "canopyVersion": CANOPY_VERSION,
            "generatedAt": utc_now_iso(),
            "world": world,
            "sessions": sessions,
            "rooms": rooms,
            "willow": self.get_willow_room(),
        }

    def get_willow_room(self) -> dict[str, Any]:
        now_iso = utc_now_iso()
        local_rooms = self.get_willow_rooms(refresh=False)
        with self._lock:
            room = {
                "ok": True,
                "room": self._willow_room["room"],
                "lease": dict(self._willow_room["lease"]),
                "humans": [dict(h) for h in self._willow_room["humans"]],
                "rooms": local_rooms,
                "timestamp": now_iso,
            }
            leads_cache = self._stateless_leads_cache
        bots: list[dict[str, Any]] = []
        if leads_cache and isinstance(leads_cache.get("leads"), list):
            for ld in leads_cache["leads"][:10]:
                if isinstance(ld, dict):
                    bots.append(
                        {
                            "id": str(ld.get("id") or "lead"),
                            "name": str(ld.get("label") or ld.get("id") or "Lead"),
                            "harness": str(ld.get("harness") or "sprig"),
                            "status": "active"
                            if int(ld.get("inbox_pending") or 0) > 0
                            else "standby",
                            "pando_branch": str(ld.get("pando_branch") or "root"),
                        }
                    )
        room["bots"] = bots
        return room

    def update_willow_room(self, body: dict[str, Any]) -> dict[str, Any]:
        action = str(body.get("action") or "heartbeat").strip().lower()
        actor = (
            str(body.get("actor") or body.get("holder") or "Operator (You)").strip()[:64]
            or "Operator (You)"
        )
        actor_type = str(body.get("actor_type") or "human").strip().lower()
        if actor_type not in ("human", "bot"):
            actor_type = "human"
        now_iso = utc_now_iso()
        with self._lock:
            lease = self._willow_room["lease"]
            if action == "acquire":
                lease["active"] = True
                lease["holder"] = actor
                lease["holder_type"] = actor_type
                lease["epoch"] = int(lease.get("epoch") or 0) + 1
                lease["acquired_at"] = now_iso
            elif action == "release":
                if not lease["active"] or lease["holder"] == actor or body.get("force"):
                    lease["active"] = False
                    lease["holder"] = ""
                    lease["epoch"] = int(lease.get("epoch") or 0) + 1
                    lease["acquired_at"] = None
            elif action == "join" or action == "heartbeat":
                found = False
                for h in self._willow_room["humans"]:
                    if h.get("name") == actor:
                        h["seen_at"] = now_iso
                        h["status"] = "online"
                        found = True
                        break
                if not found and len(self._willow_room["humans"]) < 16:
                    self._willow_room["humans"].append(
                        {
                            "id": actor.lower().replace(" ", "-"),
                            "name": actor,
                            "role": "collaborator",
                            "status": "online",
                            "seen_at": now_iso,
                        }
                    )
        return self.get_willow_room()

    def _trigger_bg_world_refresh(self) -> None:
        self._submit_bg_once("world", self._refresh_world_sync)

    def get_world(self, *, refresh: bool = False, allow_stale: bool = True) -> dict[str, Any]:
        now = time.monotonic()
        with self._lock:
            cached = self._world_cache
            age = now - self._world_ts
        if not refresh and cached is not None:
            if age < 20.0:
                return cached
            if allow_stale:
                self._submit_bg_once("world", self._refresh_world_sync)
                return cached
        world = scan_world(self.root_dir, include_git=True)
        self._store_world_snapshot(world)
        return self._world_cache  # type: ignore[return-value]

    def get_world_bytes(
        self, *, refresh: bool = False, allow_stale: bool = True
    ) -> tuple[bytes, bytes, str]:
        """Return pre-serialized (raw_bytes, gzip_bytes, etag) in < 2 ms when cached."""
        now = time.monotonic()
        with self._lock:
            raw_hit = self._world_raw_bytes
            gz_hit = self._world_gzip_bytes
            etag_hit = self._world_etag
            age = now - self._world_ts
        if not refresh and raw_hit is not None and gz_hit is not None:
            if age < 20.0:
                return raw_hit, gz_hit, etag_hit
            if allow_stale:
                self._submit_bg_once("world", self._refresh_world_sync)
                return raw_hit, gz_hit, etag_hit
        world = scan_world(self.root_dir, include_git=True)
        return self._store_world_snapshot(world)

    def get_health(self) -> dict[str, Any]:
        """Zero-blocking health check (< 2 ms): reads cached metadata and refreshes in background."""
        now = time.monotonic()
        with self._lock:
            hm = self._health_meta_cache
            age = now - self._health_meta_ts
        if hm is None:
            hm = self._compute_health_meta()
        elif age >= 10.0:
            self._submit_bg_once("health_meta", self._compute_health_meta)
        return {
            "ok": True,
            "service": "canopy-daemon",
            "version": CANOPY_VERSION,
            "mode": "live-local-daemon",
            "stateless_steward": True,
            "stateless_leads": hm["stateless_leads"],
            "voice_api": True,
            "chat_api": True,
            "willow_api": True,
            "non_blocking_pool": True,
            "pando_available": hm["pando_available"],
            "harnesses": hm["harnesses"],
            "default_harness": self.default_harness,
            "warden_mode": self.warden_mode,
            "lenses": list(hm["lenses"]),
            "root_dir": str(self.root_dir),
            "web_dir": str(self.web_dir),
            "focus_path": str(self.focus_store.focus_path),
            "chat_history_path": str(self.chat_history.history_path),
            "timestamp": utc_now_iso(),
        }

    def get_stack(self, *, refresh: bool = False) -> dict[str, Any]:
        now = time.monotonic()
        with self._lock:
            cached = self._stack_cache
            age = now - self._stack_ts
        if not refresh and cached is not None:
            if age >= 60.0:
                self._submit_bg_once("stack", self._refresh_stack_sync)
            return cached
        return self._refresh_stack_sync()

    def _collect_lens_inputs(
        self, *, refresh: bool = False
    ) -> tuple[dict[str, Any], dict[str, Any], dict[str, Any]]:
        world = self.get_world(refresh=refresh, allow_stale=not refresh)
        sessions = self.get_sessions(refresh=refresh)
        steward = self.get_steward_state(refresh=refresh)
        return world, sessions, steward

    def get_colony(self, *, view_mode: str | None = None, refresh: bool = False) -> dict[str, Any]:
        key = f"colony:{view_mode or 'default'}"
        now = time.monotonic()
        if not refresh:
            with self._lock:
                hit = self._lens_cache.get(key)
            if hit is not None and (now - hit[0]) < 10.0:
                return hit[1]
        world, sessions, steward = self._collect_lens_inputs(refresh=refresh)
        stateless_leads = self.get_stateless_leads(refresh=refresh)
        payload = build_colony_projection(
            world,
            sessions,
            steward,
            steward.get("warden"),
            view_mode=view_mode,
            stateless_leads_payload=stateless_leads,
        )
        with self._lock:
            self._lens_cache[key] = (time.monotonic(), payload)
        return payload

    def get_kanban(self, *, view_mode: str | None = None, refresh: bool = False) -> dict[str, Any]:
        key = f"kanban:{view_mode or 'default'}"
        now = time.monotonic()
        if not refresh:
            with self._lock:
                hit = self._lens_cache.get(key)
            if hit is not None and (now - hit[0]) < 10.0:
                return hit[1]
        world, sessions, steward = self._collect_lens_inputs(refresh=refresh)
        stateless_leads = self.get_stateless_leads(refresh=refresh)
        payload = build_kanban_projection(
            world,
            sessions,
            steward,
            steward.get("warden"),
            view_mode=view_mode,
            stateless_leads_payload=stateless_leads,
        )
        with self._lock:
            self._lens_cache[key] = (time.monotonic(), payload)
        return payload


def make_handler_class(ctx: CanopyDaemonContext) -> type[BaseHTTPRequestHandler]:
    class CanopyRequestHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def setup(self) -> None:
            super().setup()
            try:
                self.connection.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
                self.connection.settimeout(30.0)
            except OSError:
                pass

        def log_message(self, format: str, *args: Any) -> None:
            if ctx.silent or os.environ.get("CANOPY_DAEMON_SILENT") == "1":
                return
            sys.stderr.write(f"[canopy-daemon] {self.address_string()} - {format % args}\n")

        def _origin_is_ours(self, origin: str) -> bool:
            """True for the daemon's own page and the origins named with
            --allow-origin. Another port on this machine is another site."""
            origin = origin.strip().rstrip("/").lower()
            host = (self.headers.get("Host") or "").strip().lower()
            return origin in ctx.allowed_origins or origin in (f"http://{host}", f"https://{host}")

        def _send_cors_headers(self) -> None:
            origin = (self.headers.get("Origin") or "").strip().rstrip("/")
            if origin and self._origin_is_ours(origin):
                self.send_header("Access-Control-Allow-Origin", origin)
                self.send_header("Vary", "Origin")
            self.send_header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
            self.send_header(
                "Access-Control-Allow-Headers",
                "Content-Type, Accept, Authorization, X-Requested-With, Last-Event-ID",
            )

        def _refuse(self, status: int, code: str, message: str) -> bool:
            # The body was not read, so this connection cannot serve another request.
            self.close_connection = True
            self._send_json(
                status,
                {"ok": False, "error": {"code": code, "message": message, "warden_verdict": None}},
            )
            return False

        def _admit(self, route: str) -> bool:
            """Every request passes here first: its Host must be this daemon's,
            its Origin (a browser's word for the page that asks) ours, and an
            /api or /ws request must carry the token."""
            hosts = self.headers.get_all("Host") or []
            if len(hosts) != 1 or _host_name(hosts[0]) not in ctx.host_names:
                return self._refuse(
                    HTTPStatus.FORBIDDEN,
                    "unknown_host",
                    "This daemon does not answer to that host name. Name it with --allow-origin.",
                )
            if not all(self._origin_is_ours(o) for o in self.headers.get_all("Origin") or []):
                return self._refuse(
                    HTTPStatus.FORBIDDEN,
                    "origin_not_allowed",
                    "Requests from that site are not allowed. Name it with --allow-origin.",
                )
            if self.command == "OPTIONS" or not route.startswith(("/api/", "/ws/")):
                return True
            if hmac.compare_digest(
                self._token(route).encode("utf-8"), ctx.api_token.encode("utf-8")
            ):
                return True
            return self._refuse(
                HTTPStatus.UNAUTHORIZED,
                "unauthorized",
                "Valid Authorization: Bearer <token> required. Open the link the daemon printed when it started.",
            )

        def _token(self, route: str) -> str:
            """The request's token: its bearer header, or on a WebSocket, where
            a page cannot set a header, the canopy.token.<hex> subprotocol."""
            auth = (self.headers.get("Authorization") or "").strip()
            if auth[:7].lower() == "bearer ":
                return auth[7:].strip()
            if route.startswith("/ws/"):
                for offer in (self.headers.get("Sec-WebSocket-Protocol") or "").split(","):
                    offer = offer.strip()
                    if offer.startswith("canopy.token."):
                        try:
                            return bytes.fromhex(offer[len("canopy.token.") :]).decode("utf-8")
                        except ValueError:
                            return ""
            return ""

        def _folder_is_ours(self, body: dict[str, Any]) -> bool:
            """Refuse a folder outside the workspace root at once, before a
            job is queued. The turn itself checks its final folder again."""
            if folder_in_root(ctx.root_dir, body.get("repo_path")) is not None:
                return True
            self._send_json(
                HTTPStatus.BAD_REQUEST,
                {
                    "ok": False,
                    "error": "repo_path is not a folder in the workspace root.",
                    "timestamp": utc_now_iso(),
                },
            )
            return False

        def _stream_chat_job_sse(self, job_id: str, query: dict[str, list[str]]) -> None:
            code, err_msg = ctx.chat_jobs.has_job(job_id)
            if code != 200:
                self._send_json(
                    code,
                    {
                        "ok": False,
                        "error": err_msg or "Chat job unavailable.",
                        "timestamp": utc_now_iso(),
                    },
                )
                return

            last_seq = 0
            raw_last = self.headers.get("Last-Event-ID") or query.get("since", ["0"])[0]
            try:
                last_seq = max(0, int(str(raw_last).strip()))
            except ValueError:
                last_seq = 0

            self.send_response(HTTPStatus.OK)
            self._send_cors_headers()
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Connection", "keep-alive")
            self.send_header("X-Accel-Buffering", "no")
            self.end_headers()
            # Set AFTER send_header("Connection", "keep-alive") (which resets close_connection=False in stdlib)
            # so HTTP/1.1 closes the socket cleanly once `event: done` flushes.
            self.close_connection = True
            try:
                self.connection.settimeout(None)
            except OSError:
                pass
            try:
                self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError, OSError):
                return

            for ev_name, payload in ctx.chat_jobs.iter_stream_events(
                job_id, last_seq=last_seq, keepalive_sec=10.0
            ):
                try:
                    if ev_name == "keepalive":
                        frame = b": keepalive\n\n"
                    elif ev_name in ("delta", "status") and isinstance(payload, dict):
                        seq_val = payload.get("seq")
                        prefix = f"id: {seq_val}\n" if seq_val is not None else ""
                        frame = (
                            f"{prefix}event: {ev_name}\n"
                            f"data: {json.dumps(payload, ensure_ascii=False)}\n\n"
                        ).encode("utf-8")
                    elif ev_name == "done" and isinstance(payload, dict):
                        frame = (
                            f"event: done\ndata: {json.dumps(payload, ensure_ascii=False)}\n\n"
                        ).encode("utf-8")
                    else:
                        continue
                    self.wfile.write(frame)
                    self.wfile.flush()
                except (BrokenPipeError, ConnectionResetError, OSError):
                    break

        def _accepts_gzip(self) -> bool:
            enc = (self.headers.get("Accept-Encoding") or "").lower()
            return "gzip" in enc

        def _send_json(self, status: int, payload: dict[str, Any]) -> None:
            raw = (json.dumps(payload, ensure_ascii=False, separators=(",", ":")) + "\n").encode(
                "utf-8"
            )
            use_gzip = len(raw) >= GZIP_MIN_BYTES and self._accepts_gzip()
            body = gzip.compress(raw, compresslevel=5) if use_gzip else raw
            self.send_response(status)
            self._send_cors_headers()
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            if use_gzip:
                self.send_header("Content-Encoding", "gzip")
                self.send_header("Vary", "Accept-Encoding")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def _send_bytes(
            self,
            status: int,
            data: bytes,
            content_type: str,
            cache_control: str = "no-cache",
            *,
            etag: str | None = None,
            content_encoding: str | None = None,
            vary_encoding: bool = False,
            extra_headers: dict[str, str] | None = None,
        ) -> None:
            self.send_response(status)
            self._send_cors_headers()
            self.send_header("Content-Type", content_type)
            self.send_header("Cache-Control", cache_control)
            if etag:
                self.send_header("ETag", etag)
            if content_encoding:
                self.send_header("Content-Encoding", content_encoding)
            if vary_encoding:
                self.send_header("Vary", "Accept-Encoding")
            if extra_headers:
                for hk, hv in extra_headers.items():
                    self.send_header(hk, hv)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def _stream_v1_sse(self, query: dict[str, list[str]]) -> None:
            raw_since = self.headers.get("Last-Event-ID") or query.get("since", ["0"])[0]
            try:
                since = max(0, int(str(raw_since).strip()))
            except ValueError:
                since = 0
            room = query.get("room", [""])[0]
            repo = query.get("repo", [""])[0]
            priority = query.get("priority", [""])[0]
            status_f = query.get("status", [""])[0]
            once = query.get("once", ["0"])[0].lower() in ("1", "true", "yes")

            sub_id, q = ctx.v1.subscribe()
            try:
                self.send_response(HTTPStatus.OK)
                self._send_cors_headers()
                self.send_header("Content-Type", "text/event-stream; charset=utf-8")
                self.send_header("Cache-Control", "no-cache")
                self.send_header("Connection", "keep-alive")
                self.send_header("X-Accel-Buffering", "no")
                self.end_headers()
                self.close_connection = True
                try:
                    self.connection.settimeout(None)
                except OSError:
                    pass

                initial = ctx.v1.get_stream(
                    room=room, repo=repo, priority=priority, status=status_f, since=since, limit=50
                )
                for it in initial.get("items", []):
                    frame = (
                        f"id: {it['seq']}\n"
                        f"event: stream_item\n"
                        f"data: {json.dumps(it, ensure_ascii=False)}\n\n"
                    ).encode("utf-8")
                    self.wfile.write(frame)
                self.wfile.flush()
                if once:
                    return

                while True:
                    try:
                        ev = q.get(timeout=15.0)
                    except queue.Empty:
                        self.wfile.write(b": heartbeat\n\n")
                        self.wfile.flush()
                        continue
                    ev_type = str(ev.get("type") or "stream_item")
                    seq = ev.get("seq", 0)
                    frame = (
                        f"id: {seq}\n"
                        f"event: {ev_type}\n"
                        f"data: {json.dumps(ev, ensure_ascii=False)}\n\n"
                    ).encode("utf-8")
                    self.wfile.write(frame)
                    self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError, OSError):
                return
            finally:
                ctx.v1.unsubscribe(sub_id)

        def _handle_v1_websocket(self) -> None:
            ws_key = (self.headers.get("Sec-WebSocket-Key") or "").strip()
            upgrade = (self.headers.get("Upgrade") or "").strip().lower()
            if upgrade != "websocket" or not ws_key:
                self._send_json(
                    HTTPStatus.UPGRADE_REQUIRED,
                    {
                        "ok": False,
                        "error": {
                            "code": "websocket_upgrade_required",
                            "message": "Expected WebSocket upgrade headers; use GET /api/v1/stream?sse=1 for SSE fallback.",
                            "warden_verdict": None,
                        },
                    },
                )
                return

            accept = ws_accept_key(ws_key)
            offers = [
                o.strip() for o in (self.headers.get("Sec-WebSocket-Protocol") or "").split(",")
            ]
            chosen = "Sec-WebSocket-Protocol: canopy.v1\r\n" if "canopy.v1" in offers else ""
            resp = (
                "HTTP/1.1 101 Switching Protocols\r\n"
                "Upgrade: websocket\r\n"
                "Connection: Upgrade\r\n"
                f"{chosen}"
                f"Sec-WebSocket-Accept: {accept}\r\n\r\n"
            ).encode("ascii")
            self.wfile.write(resp)
            self.wfile.flush()
            self.close_connection = True

            sub_id, q = ctx.v1.subscribe()
            try:
                # Emit initial state_delta immediately on connect
                init_frame = {
                    "v": 1,
                    "type": "state_delta",
                    "seq": ctx.v1.get_stream(limit=1)["head_seq"],
                    "ts": utc_now_iso(),
                    "payload": ctx.v1.get_state(),
                }
                self.wfile.write(
                    ws_encode_frame(json.dumps(init_frame, ensure_ascii=False).encode("utf-8"))
                )
                self.wfile.flush()

                sock = self.connection
                last_ping = time.monotonic()
                while True:
                    # Drain outbound event queue
                    while True:
                        try:
                            ev = q.get_nowait()
                        except queue.Empty:
                            break
                        self.wfile.write(
                            ws_encode_frame(json.dumps(ev, ensure_ascii=False).encode("utf-8"))
                        )
                        self.wfile.flush()

                    # Poll inbound socket briefly
                    readable, _, _ = select.select([sock], [], [], 0.15)
                    if readable:
                        frame = ws_read_client_frame(self.rfile)
                        if frame is None:
                            break
                        opcode, payload = frame
                        if opcode == 0x8:  # Close
                            self.wfile.write(ws_encode_frame(b"", opcode=0x8))
                            self.wfile.flush()
                            break
                        if opcode == 0x9:  # Ping -> Pong
                            self.wfile.write(ws_encode_frame(payload, opcode=0xA))
                            self.wfile.flush()
                            continue
                        if opcode == 0x1:  # Client JSON frame
                            try:
                                msg = json.loads(payload.decode("utf-8"))
                            except Exception:
                                msg = {}
                            mtype = str(msg.get("type") or "").lower()
                            if mtype == "ping":
                                hb = {
                                    "v": 1,
                                    "type": "heartbeat",
                                    "seq": ctx.v1.get_stream(limit=1)["head_seq"],
                                    "ts": utc_now_iso(),
                                    "payload": {"pong": True},
                                }
                                self.wfile.write(ws_encode_frame(json.dumps(hb).encode("utf-8")))
                                self.wfile.flush()
                            elif mtype == "subscribe":
                                since_v = int(msg.get("since") or 0)
                                backlog = ctx.v1.get_stream(since=since_v, limit=50)
                                for it in backlog.get("items", []):
                                    ev = {
                                        "v": 1,
                                        "type": "stream_item",
                                        "seq": it["seq"],
                                        "ts": it["ts"],
                                        "payload": it,
                                    }
                                    self.wfile.write(
                                        ws_encode_frame(
                                            json.dumps(ev, ensure_ascii=False).encode("utf-8")
                                        )
                                    )
                                self.wfile.flush()
                            elif mtype == "focus" and msg.get("repo"):
                                ctx.focus_store.update(repo_id=str(msg["repo"]), source="gui")

                    now = time.monotonic()
                    if now - last_ping >= 20.0:
                        last_ping = now
                        hb = {
                            "v": 1,
                            "type": "heartbeat",
                            "seq": ctx.v1.get_stream(limit=1)["head_seq"],
                            "ts": utc_now_iso(),
                            "payload": {"alive": True},
                        }
                        self.wfile.write(ws_encode_frame(json.dumps(hb).encode("utf-8")))
                        self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError, OSError):
                return
            finally:
                ctx.v1.unsubscribe(sub_id)

        def _read_chunked_body(
            self, max_bytes: int
        ) -> tuple[bytes | None, tuple[int, dict[str, Any]] | None]:
            out = bytearray()
            while True:
                size_line = self.rfile.readline(65536)
                if not size_line:
                    self.close_connection = True
                    return None, (
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": "Incomplete chunked HTTP body."},
                    )
                size_token = size_line.split(b";", 1)[0].strip()
                try:
                    chunk_size = int(size_token, 16)
                except ValueError:
                    self.close_connection = True
                    return None, (
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": "Invalid chunked transfer size."},
                    )
                if chunk_size < 0:
                    self.close_connection = True
                    return None, (
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": "Negative chunked transfer size."},
                    )
                if chunk_size == 0:
                    while True:
                        trailer = self.rfile.readline(65536)
                        if not trailer or trailer in (b"\r\n", b"\n"):
                            break
                    break
                if len(out) + chunk_size > max_bytes:
                    self.close_connection = True
                    return None, (
                        HTTPStatus.REQUEST_ENTITY_TOO_LARGE,
                        {"ok": False, "error": f"HTTP body exceeds {max_bytes} bytes cap."},
                    )
                chunk = self.rfile.read(chunk_size)
                if len(chunk) < chunk_size:
                    self.close_connection = True
                    return None, (
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": "Truncated chunked HTTP body."},
                    )
                out.extend(chunk)
                crlf = self.rfile.read(2)
                if crlf not in (b"\r\n", b"\n"):
                    self.close_connection = True
                    return None, (
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": "Malformed chunk terminator."},
                    )
            return bytes(out), None

        def _read_raw_body(
            self, max_bytes: int
        ) -> tuple[bytes | None, tuple[int, dict[str, Any]] | None]:
            te = (self.headers.get("Transfer-Encoding") or "").lower()
            if "chunked" in te:
                return self._read_chunked_body(max_bytes)
            try:
                length = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                return None, (
                    HTTPStatus.BAD_REQUEST,
                    {"ok": False, "error": "Invalid Content-Length header."},
                )
            if length < 0:
                return None, (
                    HTTPStatus.BAD_REQUEST,
                    {"ok": False, "error": "Negative Content-Length header."},
                )
            if length > max_bytes:
                self.close_connection = True
                return None, (
                    HTTPStatus.REQUEST_ENTITY_TOO_LARGE,
                    {"ok": False, "error": f"HTTP body exceeds {max_bytes} bytes cap."},
                )
            raw = self.rfile.read(length) if length > 0 else b""
            return raw, None

        def _read_json_body(
            self, max_bytes: int = MAX_HTTP_POST_BYTES
        ) -> tuple[dict[str, Any] | None, tuple[int, dict[str, Any]] | None]:
            raw, err = self._read_raw_body(max_bytes)
            if err is not None:
                return None, err
            assert raw is not None
            if self.headers.get_content_type() != "application/json":
                return None, (
                    HTTPStatus.UNSUPPORTED_MEDIA_TYPE,
                    {"ok": False, "error": "Content-Type must be application/json."},
                )
            if not raw:
                raw = b"{}"
            try:
                parsed = json.loads(raw.decode("utf-8"))
                if not isinstance(parsed, dict):
                    return None, (
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": "JSON body must be an object."},
                    )
                return parsed, None
            except Exception as exc:
                return None, (
                    HTTPStatus.BAD_REQUEST,
                    {"ok": False, "error": f"Invalid JSON body: {exc}"},
                )

        def _serve_static(self, raw_path: str) -> None:
            # Strict fail-closed traversal guard BEFORE touching filesystem.
            if "\x00" in raw_path or "\\" in raw_path:
                self._send_json(HTTPStatus.FORBIDDEN, {"ok": False, "error": "Forbidden path."})
                return

            rel = raw_path if raw_path not in ("", "/") else "/index.html"
            resolved = resolve_safe_path(ctx.web_dir, rel)
            if resolved is None:
                self._send_json(
                    HTTPStatus.FORBIDDEN, {"ok": False, "error": "Path traversal denied."}
                )
                return

            if resolved.is_dir():
                resolved = resolve_safe_path(ctx.web_dir, rel.rstrip("/") + "/index.html")
                if resolved is None:
                    self._send_json(
                        HTTPStatus.FORBIDDEN, {"ok": False, "error": "Path traversal denied."}
                    )
                    return

            if not resolved.is_file():
                self._send_json(
                    HTTPStatus.NOT_FOUND, {"ok": False, "error": "Static asset not found."}
                )
                return

            # Re-verify realpath after following symlinks to prevent symlink escapes.
            try:
                resolved.resolve(strict=True).relative_to(ctx.web_dir.resolve(strict=False))
            except Exception:
                self._send_json(
                    HTTPStatus.FORBIDDEN, {"ok": False, "error": "Symlink escape denied."}
                )
                return

            try:
                raw_data, gz_data, etag = ctx.get_static_cached(resolved)
            except OSError:
                self._send_json(
                    HTTPStatus.FORBIDDEN, {"ok": False, "error": "Unable to read file."}
                )
                return

            ctype, _ = mimetypes.guess_type(str(resolved))
            if not ctype:
                ctype = "application/octet-stream"
            elif ctype.startswith("text/"):
                ctype = f"{ctype}; charset=utf-8"
            suffix = resolved.suffix.lower()
            cache = "public, max-age=3600" if suffix in CACHEABLE_ASSET_SUFFIXES else "no-cache"

            if_none_match = (self.headers.get("If-None-Match") or "").strip()
            if if_none_match and etag and (if_none_match == etag or if_none_match == "*"):
                self.send_response(HTTPStatus.NOT_MODIFIED)
                self._send_cors_headers()
                self.send_header("Cache-Control", cache)
                self.send_header("ETag", etag)
                if suffix in COMPRESSIBLE_STATIC_SUFFIXES:
                    self.send_header("Vary", "Accept-Encoding")
                self.send_header("Content-Length", "0")
                self.end_headers()
                return

            use_gzip = gz_data is not None and self._accepts_gzip()
            body = gz_data if use_gzip and gz_data is not None else raw_data
            extra_hdrs: dict[str, str] | None = None
            if resolved.name == "index.html":
                extra_hdrs = {
                    "Content-Security-Policy": STRICT_CANOPY_CSP,
                    "X-Content-Type-Options": "nosniff",
                    "Referrer-Policy": "no-referrer",
                }
            self._send_bytes(
                HTTPStatus.OK,
                body,
                ctype,
                cache_control=cache,
                etag=etag,
                content_encoding="gzip" if use_gzip else None,
                vary_encoding=(suffix in COMPRESSIBLE_STATIC_SUFFIXES),
                extra_headers=extra_hdrs,
            )

        def do_OPTIONS(self) -> None:
            if not self._admit(urllib.parse.urlparse(self.path).path):
                return
            self.send_response(HTTPStatus.NO_CONTENT)
            self._send_cors_headers()
            self.send_header("Content-Length", "0")
            self.end_headers()

        def do_GET(self) -> None:
            parsed = urllib.parse.urlparse(self.path)
            route = parsed.path
            query = urllib.parse.parse_qs(parsed.query)

            if not self._admit(route):
                return
            if route.startswith("/api/"):
                ctx._last_client_ts = time.monotonic()

            # --- Canonical openDaisugi v1 Contract Routes ---
            if route == "/ws/v1/events":
                self._handle_v1_websocket()
                return

            if route == "/api/v1/state":
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                raw_s, gz_s, etag_s = ctx.get_v1_state_bytes(refresh=refresh)
                use_gzip = bool(gz_s) and self._accepts_gzip()
                self._send_bytes(
                    HTTPStatus.OK,
                    gz_s if use_gzip else raw_s,
                    "application/json; charset=utf-8",
                    cache_control="no-store",
                    etag=etag_s,
                    content_encoding="gzip" if use_gzip else None,
                    vary_encoding=True,
                )
                return

            if route == "/api/v1/stream":
                accept_hdr = (self.headers.get("Accept") or "").lower()
                want_sse = (
                    query.get("sse", ["0"])[0].lower() in ("1", "true", "yes")
                    or "text/event-stream" in accept_hdr
                )
                if want_sse:
                    self._stream_v1_sse(query)
                    return
                try:
                    since_v = int(query.get("since", ["0"])[0])
                    limit_v = int(query.get("limit", ["50"])[0])
                except ValueError:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST,
                        {
                            "ok": False,
                            "error": {
                                "code": "invalid_query",
                                "message": "Invalid since or limit.",
                                "warden_verdict": None,
                            },
                        },
                    )
                    return
                payload = ctx.v1.get_stream(
                    room=query.get("room", [""])[0],
                    repo=query.get("repo", [""])[0],
                    priority=query.get("priority", [""])[0],
                    status=query.get("status", [""])[0],
                    since=since_v,
                    limit=limit_v,
                )
                self._send_json(HTTPStatus.OK, payload)
                return

            if route.startswith("/api/v1/multimodal/"):
                att_id = route[len("/api/v1/multimodal/") :].strip("/")
                hit = ctx.v1.get_attachment_bytes(att_id) if att_id and "/" not in att_id else None
                if hit is None:
                    self._send_json(
                        HTTPStatus.NOT_FOUND,
                        {
                            "ok": False,
                            "error": {
                                "code": "attachment_not_found",
                                "message": "Attachment not found.",
                                "warden_verdict": None,
                            },
                        },
                    )
                    return
                raw_att, mime_att = hit
                self._send_bytes(
                    HTTPStatus.OK,
                    raw_att,
                    mime_att,
                    cache_control="private, max-age=3600",
                    extra_headers={"X-Content-Type-Options": "nosniff"},
                )
                return

            if route == "/api/v1/swarm":
                try:
                    since_v = int(query.get("since", ["0"])[0])
                except ValueError:
                    since_v = 0
                room_q = query.get("room", ["#swarm"])[0]
                self._send_json(HTTPStatus.OK, ctx.v1.get_swarm(room=room_q, since=since_v))
                return

            if route == "/api/v1/dryrun":
                self._send_json(HTTPStatus.OK, ctx.v1.get_dryrun())
                return

            if route == "/api/v1/notes":
                self._send_json(HTTPStatus.OK, ctx.v1.get_notes(repo=query.get("repo", [""])[0]))
                return

            if route == "/api/health":
                self._send_json(HTTPStatus.OK, ctx.get_health())
                return

            if route == "/api/stack":
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                self._send_json(HTTPStatus.OK, ctx.get_stack(refresh=refresh))
                return

            if route in ("/api/world", "/api/manifest"):
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                raw_w, gz_w, etag_w = ctx.get_world_bytes(refresh=refresh, allow_stale=not refresh)
                use_gzip = self._accepts_gzip()
                self._send_bytes(
                    HTTPStatus.OK,
                    gz_w if use_gzip else raw_w,
                    "application/json; charset=utf-8",
                    cache_control="no-store",
                    etag=etag_w,
                    content_encoding="gzip" if use_gzip else None,
                    vary_encoding=True,
                )
                return

            if route == "/api/sessions":
                repo_q = query.get("repo", [""])[0]
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = ctx.get_sessions(repo_q=repo_q, refresh=refresh)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route == "/api/snapshot":
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                self._send_json(HTTPStatus.OK, ctx.get_snapshot(refresh=refresh))
                return

            if route == "/api/willow/rooms":
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                self._send_json(
                    HTTPStatus.OK, {"ok": True, "rooms": ctx.get_willow_rooms(refresh=refresh)}
                )
                return

            if route == "/api/willow/room":
                self._send_json(HTTPStatus.OK, ctx.get_willow_room())
                return

            if route == "/api/focus":
                focus = ctx.focus_store.read()
                self._send_json(
                    HTTPStatus.OK,
                    {
                        "ok": True,
                        "focus": focus,
                        "gui_deeplink": build_gui_deeplink(focus, ctx.base_url),
                    },
                )
                return

            if route == "/api/pando/status":
                store = query.get("store", ["work"])[0]
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = ctx.get_pando_cached(
                    f"status:{store}",
                    lambda: pando_status(store=store, home_dir=ctx.home_dir),
                    ttl_sec=12.0,
                    refresh=refresh,
                )
                status = HTTPStatus.OK if payload.get("ok") else HTTPStatus.BAD_REQUEST
                self._send_json(status, payload)
                return

            if route == "/api/pando/tree":
                branch = query.get("branch", ["root"])[0]
                store = query.get("store", ["work"])[0]
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = dict(
                    ctx.get_pando_cached(
                        f"tree:{store}:{branch}",
                        lambda: pando_tree(branch=branch, store=store, home_dir=ctx.home_dir),
                        ttl_sec=12.0,
                        refresh=refresh,
                    )
                )
                status = (
                    HTTPStatus.OK
                    if payload.get("ok")
                    else int(payload.pop("status_code", HTTPStatus.BAD_REQUEST))
                )
                self._send_json(status, payload)
                return

            if route == "/api/pando/node":
                branch = query.get("branch", ["root"])[0]
                store = query.get("store", ["work"])[0]
                lvl_raw = query.get("level", ["0"])[0]
                idx_raw = query.get("index", ["0"])[0]
                try:
                    lvl_val = int(lvl_raw)
                    idx_val = int(idx_raw)
                except ValueError:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": "Invalid level or index parameter."},
                    )
                    return
                payload = pando_node(
                    branch=branch, level=lvl_val, index=idx_val, store=store, home_dir=ctx.home_dir
                )
                status = (
                    HTTPStatus.OK
                    if payload.get("ok")
                    else int(payload.pop("status_code", HTTPStatus.BAD_REQUEST))
                )
                self._send_json(status, payload)
                return

            if route == "/api/pando/leaf":
                branch = query.get("branch", ["root"])[0]
                store = query.get("store", ["work"])[0]
                id_raw = query.get("id", [""])[0]
                try:
                    leaf_val = int(id_raw)
                except ValueError:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid leaf id parameter."}
                    )
                    return
                payload = pando_leaf(
                    branch=branch, leaf_id=leaf_val, store=store, home_dir=ctx.home_dir
                )
                status = (
                    HTTPStatus.OK
                    if payload.get("ok")
                    else int(payload.pop("status_code", HTTPStatus.BAD_REQUEST))
                )
                self._send_json(status, payload)
                return

            if route == "/api/pando/search":
                branch = query.get("branch", ["root"])[0]
                store = query.get("store", ["work"])[0]
                q_str = query.get("q", [""])[0]
                lim_raw = query.get("limit", ["25"])[0]
                try:
                    lim_val = int(lim_raw)
                except ValueError:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid limit parameter."}
                    )
                    return
                payload = pando_search(
                    branch=branch, query=q_str, limit=lim_val, store=store, home_dir=ctx.home_dir
                )
                status = (
                    HTTPStatus.OK
                    if payload.get("ok")
                    else int(payload.pop("status_code", HTTPStatus.BAD_REQUEST))
                )
                self._send_json(status, payload)
                return

            if route == "/api/harnesses":
                wait_v = query.get("verify", ["0"])[0].lower() in ("1", "true", "yes")
                payload = list_harnesses(
                    home_dir=ctx.home_dir,
                    default_harness=ctx.default_harness,
                    warden_mode=ctx.warden_mode,
                    wait_for_verify=wait_v,
                )
                self._send_json(HTTPStatus.OK, payload)
                return

            if route == "/api/leads/stateless":
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = ctx.get_stateless_leads(refresh=refresh)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route == "/api/pando/zoom":
                key = query.get("key", [""])[0]
                depth_raw = query.get("depth", ["1"])[0]
                store = query.get("store", ["work"])[0]
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                try:
                    depth_val = int(depth_raw)
                except ValueError:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid depth parameter."}
                    )
                    return
                status, payload = ctx.get_pando_cached(
                    f"zoom:{store}:{key}:{depth_val}",
                    lambda: pando_zoom(key, depth=depth_val, store=store),
                    ttl_sec=12.0,
                    refresh=refresh,
                )
                self._send_json(status, payload)
                return

            if route == "/api/steward/state":
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = ctx.get_steward_state(refresh=refresh)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route in ("/api/voice/status", "/api/v1/voice/status"):
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = ctx.get_voice_status(refresh=refresh)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route.startswith("/api/chat/job/") and route.endswith("/stream"):
                job_id = route[len("/api/chat/job/") : -len("/stream")].strip("/")
                if "/" in job_id or not job_id:
                    self._send_json(
                        HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown API route: {route}"}
                    )
                    return
                self._stream_chat_job_sse(job_id, query)
                return

            if route.startswith("/api/chat/job/"):
                job_id = route[len("/api/chat/job/") :].strip("/")
                if "/" in job_id or not job_id:
                    self._send_json(
                        HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown API route: {route}"}
                    )
                    return
                status, payload = ctx.chat_jobs.get_job(job_id)
                self._send_json(status, payload)
                return

            if route == "/api/chat/history":
                limit_raw = query.get("limit", ["40"])[0]
                repo_filter = query.get("repo", [""])[0] or None
                try:
                    limit_val = int(limit_raw)
                except ValueError:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid limit parameter."}
                    )
                    return
                payload = ctx.chat_history.read(limit=limit_val, repo_id=repo_filter)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route == "/api/colony":
                view_q = query.get("view", [""])[0] or None
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = ctx.get_colony(view_mode=view_q, refresh=refresh)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route == "/api/kanban":
                view_q = query.get("view", [""])[0] or None
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = ctx.get_kanban(view_mode=view_q, refresh=refresh)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route.startswith("/api/"):
                self._send_json(
                    HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown API route: {route}"}
                )
                return

            self._serve_static(route)

        def do_POST(self) -> None:
            parsed = urllib.parse.urlparse(self.path)
            route = parsed.path

            if not self._admit(route):
                return
            if ctx.v1.dry_run and not _demo_answers(route):
                self._refuse(
                    HTTPStatus.CONFLICT,
                    "demo_mode",
                    "This daemon is in demo mode, and that would start a program. Use live mode for it.",
                )
                return

            # --- Canonical openDaisugi v1 Contract Routes ---
            if route == "/api/v1/chat":
                body, err = self._read_json_body(max_bytes=MAX_V1_MULTIMODAL_HTTP_BYTES)
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                status, payload = ctx.v1.handle_chat(body)
                self._send_json(status, payload)
                return

            if route == "/api/v1/multimodal":
                body, err = self._read_json_body(max_bytes=MAX_V1_MULTIMODAL_HTTP_BYTES)
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                status, payload = ctx.v1.upload_multimodal(body)
                self._send_json(status, payload)
                return

            if route == "/api/v1/triage":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                status, payload = ctx.v1.handle_triage(body)
                self._send_json(status, payload)
                return

            if route == "/api/v1/swarm":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                status, payload = ctx.v1.handle_swarm(body)
                self._send_json(status, payload)
                return

            if route == "/api/v1/pando/import":
                body, err = self._read_json_body(max_bytes=4 * 1024 * 1024)
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                status, payload = ctx.v1.handle_pando_import(body)
                self._send_json(status, payload)
                return

            if route == "/api/v1/dryrun":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                status, payload = ctx.v1.handle_dryrun(body)
                self._send_json(status, payload)
                return

            if route == "/api/v1/notes":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                self._send_json(HTTPStatus.OK, ctx.v1.upsert_note(body))
                return

            if route == "/api/willow/room":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                self._send_json(HTTPStatus.OK, ctx.update_willow_room(body))
                return

            if route == "/api/focus":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                src = str(body.get("source") or "gui").lower()
                if src not in ("gui", "tui"):
                    src = "gui"
                updated = ctx.focus_store.update(
                    repo_id=body.get("repo_id"),
                    repo_path=body.get("repo_path"),
                    harness=body.get("harness"),
                    session_id=body.get("session_id"),
                    pando_key=body.get("pando_key"),
                    source=src,
                )
                self._send_json(
                    HTTPStatus.OK,
                    {
                        "ok": True,
                        "focus": updated,
                        "gui_deeplink": build_gui_deeplink(updated, ctx.base_url),
                    },
                )
                return

            if route == "/api/steward/send":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                status, payload = steward_send(body, state_dir=ctx.steward_state_dir)
                ctx.invalidate_lens_cache()
                self._send_json(status, payload)
                return

            if route == "/api/steward/run-once":
                status, payload = steward_run_once(
                    state_dir=ctx.steward_state_dir, home_dir=ctx.home_dir
                )
                ctx.invalidate_lens_cache()
                self._send_json(status, payload)
                return

            if route == "/api/setup/preview":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                mod_id = str(body.get("module_id") or body.get("module") or "l0_world")
                payload = preview_setup_action(mod_id, ctx.root_dir, home_dir=ctx.home_dir)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route in ("/api/voice/tts", "/api/v1/voice/tts"):
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                raw_text = str(body.get("text") or body.get("input") or "").strip()
                spoken = strip_markdown_for_speech(raw_text)
                if not spoken:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST,
                        {
                            "ok": False,
                            "error": "No speakable text provided.",
                            "browser_fallback": True,
                        },
                    )
                    return
                if not ctx.enable_local_tts or not ctx.local_tts.available():
                    self._send_json(
                        HTTPStatus.SERVICE_UNAVAILABLE,
                        {
                            "ok": False,
                            "offline": True,
                            "browser_fallback": True,
                            "error": "Built-in local TTS is unavailable on this host.",
                            "timestamp": utc_now_iso(),
                        },
                    )
                    return
                voice_id = str(body.get("voice") or "").strip() or None
                speed_val = body.get("speed", 1.05)
                engine_override = str(body.get("engine") or "").strip() or None
                audio_fmt = str(body.get("format") or "wav").strip().lower()
                exag = body.get("exaggeration")
                cfg_w = body.get("cfg_weight")
                temp = body.get("temperature")
                try:
                    audio_bytes, meta = ctx.local_tts.synthesize(
                        spoken,
                        voice=voice_id,
                        speed=speed_val,
                        engine=engine_override,
                        audio_format=audio_fmt,
                        exaggeration=exag,
                        cfg_weight=cfg_w,
                        temperature=temp,
                    )
                except Exception as exc:
                    self._send_json(
                        HTTPStatus.SERVICE_UNAVAILABLE,
                        {
                            "ok": False,
                            "offline": True,
                            "browser_fallback": True,
                            "error": f"Local TTS synthesis failed: {str(exc)[:220]}",
                            "timestamp": utc_now_iso(),
                        },
                    )
                    return
                self.send_response(HTTPStatus.OK)
                self._send_cors_headers()
                self.send_header("Content-Type", str(meta.get("mime") or "audio/wav"))
                self.send_header("Cache-Control", "no-store")
                self.send_header(
                    "X-Canopy-TTS-Engine", str(meta.get("engine") or "chatterbox-500m")
                )
                self.send_header(
                    "X-Canopy-TTS-Voice",
                    str(meta.get("voice") or voice_id or DEFAULT_CHATTERBOX_VOICE_ID),
                )
                self.send_header("X-Canopy-TTS-Device", str(meta.get("device") or "cpu"))
                self.send_header("X-Canopy-TTS-Ms", str(meta.get("synth_ms") or 0))
                self.send_header(
                    "X-Canopy-TTS-TTFA-Ms", str(meta.get("ttfa_ms") or meta.get("synth_ms") or 0)
                )
                self.send_header("X-Canopy-TTS-RTF", str(meta.get("rtf") or 0))
                self.send_header("X-Canopy-TTS-LUFS", str(meta.get("lufs") or -16.0))
                self.send_header("Content-Length", str(len(audio_bytes)))
                self.end_headers()
                self.wfile.write(audio_bytes)
                return

            if route in ("/api/voice/tts/stream", "/api/v1/voice/tts/stream"):
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                raw_text = str(body.get("text") or body.get("input") or "").strip()
                spoken = strip_markdown_for_speech(raw_text)
                if not spoken:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST,
                        {
                            "ok": False,
                            "error": "No speakable text provided.",
                            "browser_fallback": True,
                        },
                    )
                    return
                if not ctx.enable_local_tts or not ctx.local_tts.available():
                    self._send_json(
                        HTTPStatus.SERVICE_UNAVAILABLE,
                        {
                            "ok": False,
                            "offline": True,
                            "browser_fallback": True,
                            "error": "Built-in local TTS is unavailable on this host.",
                            "timestamp": utc_now_iso(),
                        },
                    )
                    return
                voice_id = str(body.get("voice") or "").strip() or None
                speed_val = body.get("speed", 1.05)
                engine_override = str(body.get("engine") or "").strip() or None
                audio_fmt = str(body.get("format") or "wav").strip().lower()
                exag = body.get("exaggeration")
                cfg_w = body.get("cfg_weight")
                temp = body.get("temperature")

                self.send_response(HTTPStatus.OK)
                self._send_cors_headers()
                self.send_header("Content-Type", "application/x-ndjson; charset=utf-8")
                self.send_header("Cache-Control", "no-store")
                self.send_header("X-Accel-Buffering", "no")
                self.send_header("Connection", "close")
                self.end_headers()

                cancel_ev = threading.Event()
                t_start = time.perf_counter()
                ttfa_ms = 0.0
                total_dur = 0.0
                chunk_count = 0
                try:
                    for ev in ctx.local_tts.synthesize_stream(
                        spoken,
                        voice=voice_id,
                        speed=speed_val,
                        engine=engine_override,
                        audio_format=audio_fmt,
                        exaggeration=exag,
                        cfg_weight=cfg_w,
                        temperature=temp,
                        cancel_event=cancel_ev,
                    ):
                        if ev.get("type") == "chunk":
                            chunk_count += 1
                            meta = ev.get("meta") or {}
                            if ev.get("index") == 0:
                                ttfa_ms = round((time.perf_counter() - t_start) * 1000.0, 1)
                            total_dur += float(meta.get("duration_sec") or 0.0)
                            out_line = {
                                "type": "chunk",
                                "index": ev["index"],
                                "total": ev["total"],
                                "text": ev["text"],
                                "mime": ev["mime"],
                                "format": ev["format"],
                                "engine": meta.get("engine") or "chatterbox-500m",
                                "voice": meta.get("voice")
                                or voice_id
                                or DEFAULT_CHATTERBOX_VOICE_ID,
                                "device": meta.get("device") or "cuda",
                                "sample_rate": int(meta.get("sample_rate") or 24000),
                                "duration_sec": float(meta.get("duration_sec") or 0.0),
                                "synth_ms": float(meta.get("synth_ms") or 0.0),
                                "rtf": float(meta.get("rtf") or 0.0),
                                "lufs": float(meta.get("lufs") or -16.0),
                                "clipped_samples": int(meta.get("clipped_samples") or 0),
                                "audio_b64": base64.b64encode(ev["audio_bytes"]).decode("ascii"),
                            }
                        else:
                            out_line = ev
                        raw_line = (json.dumps(out_line, ensure_ascii=False) + "\n").encode("utf-8")
                        self.wfile.write(raw_line)
                        self.wfile.flush()
                    done_line = {
                        "type": "done",
                        "chunks": chunk_count,
                        "ttfa_ms": ttfa_ms,
                        "total_duration_sec": round(total_dur, 3),
                        "total_ms": round((time.perf_counter() - t_start) * 1000.0, 1),
                    }
                    self.wfile.write(
                        (json.dumps(done_line, ensure_ascii=False) + "\n").encode("utf-8")
                    )
                    self.wfile.flush()
                except (BrokenPipeError, ConnectionResetError, OSError):
                    cancel_ev.set()
                finally:
                    cancel_ev.set()
                    self.close_connection = True
                return

            if route in ("/api/voice/tts/unload", "/api/v1/voice/tts/unload"):
                res = ctx.local_tts.unload()
                ctx._voice_status_cache = None
                self._send_json(HTTPStatus.OK, res)
                return

            if route in (
                "/api/voice/transcribe",
                "/api/voice/partial",
                "/api/v1/voice/transcribe",
                "/api/v1/voice/partial",
            ):
                raw_body, err = self._read_raw_body(MAX_VOICE_AUDIO_BYTES)
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert raw_body is not None
                kind = "partial" if route.endswith("/partial") else "transcribe"
                ctype = (self.headers.get("Content-Type") or "application/octet-stream").strip()
                post_query = urllib.parse.parse_qs(urllib.parse.urlsplit(self.path).query)
                want_cleanup = post_query.get("cleanup", ["1"])[0].strip().lower() not in (
                    "0",
                    "false",
                    "no",
                )
                raw_audio = raw_body
                client_prior_turns: list[Any] = []
                if "application/json" in ctype.lower() or raw_body.lstrip()[:1] == b"{":
                    try:
                        parsed_voice = json.loads(raw_body.decode("utf-8", errors="replace"))
                    except Exception:
                        self._send_json(
                            HTTPStatus.BAD_REQUEST,
                            {"ok": False, "error": "Invalid JSON voice payload."},
                        )
                        return
                    if not isinstance(parsed_voice, dict):
                        self._send_json(
                            HTTPStatus.BAD_REQUEST,
                            {"ok": False, "error": "JSON voice payload must be an object."},
                        )
                        return
                    b64_val = parsed_voice.get("audio_b64") or parsed_voice.get("audio")
                    if not isinstance(b64_val, str) or not b64_val.strip():
                        self._send_json(
                            HTTPStatus.BAD_REQUEST,
                            {
                                "ok": False,
                                "error": "JSON voice payload must include base64 field 'audio_b64'.",
                            },
                        )
                        return
                    try:
                        raw_audio = base64.b64decode("".join(b64_val.split()), validate=True)
                    except Exception:
                        self._send_json(
                            HTTPStatus.BAD_REQUEST,
                            {"ok": False, "error": "Invalid base64 in 'audio_b64'."},
                        )
                        return
                    ctype = (
                        str(parsed_voice.get("content_type") or "audio/wav").strip() or "audio/wav"
                    )
                    if "cleanup" in parsed_voice:
                        want_cleanup = bool(parsed_voice["cleanup"])
                    raw_turns = parsed_voice.get("prior_turns")
                    if isinstance(raw_turns, list):
                        for turn in raw_turns:
                            if isinstance(turn, dict):
                                client_prior_turns.append(turn)
                            elif isinstance(turn, str) and turn.strip():
                                client_prior_turns.append({"text": turn.strip()})
                if not raw_audio:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": "Empty audio payload."},
                    )
                    return
                prior_turns: list[Any] = []
                if kind == "transcribe" and want_cleanup:
                    try:
                        hist = ctx.chat_history.read(limit=6)
                        prior_turns.extend(hist.get("turns") or [])
                    except Exception:
                        pass
                    try:
                        v1_items = ctx.v1.get_stream(limit=6).get("items") or []
                        for it in v1_items[-6:]:
                            if isinstance(it, dict):
                                txt = str(it.get("body") or it.get("summary") or "").strip()
                                if txt:
                                    prior_turns.append({"text": txt})
                    except Exception:
                        pass
                    if client_prior_turns:
                        prior_turns.extend(client_prior_turns)
                status, payload = proxy_voice_audio(
                    kind,
                    raw_audio,
                    ctype,
                    voice_url=ctx.voice_url,
                    voice_token=ctx.voice_token,
                    home_dir=ctx.home_dir,
                    prior_turns=prior_turns,
                    cleanup=want_cleanup,
                )
                self._send_json(status, payload)
                return

            if route == "/api/chat":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                if not self._folder_is_ours(body):
                    return
                if bool(body.get("async")):
                    cached_world = ctx._world_cache
                    status, payload = ctx.chat_jobs.submit(
                        body,
                        root_dir=ctx.root_dir,
                        history_store=ctx.chat_history,
                        world=cached_world,
                        steward_state_dir=ctx.steward_state_dir,
                        home_dir=ctx.home_dir,
                        chat_cmd=ctx.chat_cmd,
                        allow_live_ls=ctx.allow_live_ls,
                        default_harness=ctx.default_harness,
                        default_warden=ctx.warden_mode,
                        on_complete=ctx.invalidate_lens_cache,
                    )
                    self._send_json(status, payload)
                    return
                world = ctx.get_world(refresh=False, allow_stale=True)
                status, payload = handle_chat_turn(
                    body,
                    root_dir=ctx.root_dir,
                    history_store=ctx.chat_history,
                    world=world,
                    steward_state_dir=ctx.steward_state_dir,
                    home_dir=ctx.home_dir,
                    chat_cmd=ctx.chat_cmd,
                    allow_live_ls=ctx.allow_live_ls,
                    default_harness=ctx.default_harness,
                    default_warden=ctx.warden_mode,
                )
                ctx.invalidate_lens_cache()
                self._send_json(status, payload)
                return

            if route.startswith("/api/chat/job/") and route.endswith("/cancel"):
                inner = route[len("/api/chat/job/") : -len("/cancel")].strip("/")
                if "/" in inner or not inner:
                    self._send_json(
                        HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown POST route: {route}"}
                    )
                    return
                status, payload = ctx.chat_jobs.cancel_job(inner)
                self._send_json(status, payload)
                return

            if route == "/api/chat/clear":
                payload = ctx.chat_history.clear()
                self._send_json(HTTPStatus.OK, payload)
                return

            self._send_json(
                HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown POST route: {route}"}
            )

    return CanopyRequestHandler


def _sanitize_session_for_snapshot(sess: dict[str, Any]) -> dict[str, Any]:
    """Strip sensitive/noisy user paths or long transcripts for safe static demo-snapshot.json."""
    out = dict(sess)
    preview = str(out.get("preview") or "")
    if len(preview) > 140:
        preview = preview[:137].rstrip() + "..."
    out["preview"] = preview
    home_str = str(Path.home())
    if out.get("source_path"):
        out["source_path"] = str(out["source_path"]).replace(home_str, "~")
    return out


def export_demo_snapshot(
    root_dir: Path,
    out_path: Path = DEFAULT_SNAPSHOT_PATH,
    *,
    home_dir: Path | None = None,
) -> dict[str, Any]:
    """
    Export a fresh static preview snapshot (`web/demo-snapshot.json`) containing:
      - real scanned world (entries, quarters, workshopLeads, developable parcels, sprites)
      - real detected modular stack wiring (L0..L4 + 7 harnesses + coppice)
      - sanitized real discovered session examples (capped cleanly)
      - canonical Colony & Kanban projections computed from the exact same world/sessions
      - explicit offline badge metadata: `Static Preview · Local Daemon Offline`
    """
    world = scan_world(root_dir, include_git=True)
    sess_bundle = discover_all_sessions(
        world_entries=world.get("entries", []),
        home_dir=home_dir,
        limit_per_harness=15,
    )
    stack = build_stack_wiring(
        root_dir,
        home_dir=home_dir,
        session_counts=sess_bundle.get("counts"),
    )

    by_h: dict[str, list[dict[str, Any]]] = {}
    for s in sess_bundle.get("sessions", []):
        h = s.get("harness", "other")
        bucket = by_h.setdefault(h, [])
        if len(bucket) < 8:
            bucket.append(_sanitize_session_for_snapshot(s))
    sample_sessions: list[dict[str, Any]] = []
    for h_list in by_h.values():
        sample_sessions.extend(h_list)
    sample_sessions.sort(key=lambda s: str(s.get("updated_at") or ""), reverse=True)

    sanitized_sess_payload = {
        "sessions": sample_sessions[:40],
        "counts": sess_bundle.get("counts", {}),
    }
    colony_proj = build_colony_projection(world, sanitized_sess_payload)
    kanban_proj = build_kanban_projection(world, sanitized_sess_payload)
    discovered_rooms = discover_local_willow_rooms(home_dir=home_dir)

    snapshot = scrub_recursive(
        {
            "schemaVersion": "7.0.0",
            "canopyVersion": CANOPY_VERSION,
            "generatedAt": utc_now_iso(),
            "previewMode": "static_preview_daemon_offline",
            "previewBadge": "Static Preview · Local Daemon Offline",
            "world": world,
            "rooms": discovered_rooms,
            "stack": stack,
            "colony": colony_proj,
            "kanban": kanban_proj,
            "voice": {
                "ok": True,
                "stt_local": False,
                "stt_engine": "browser-webspeech",
                "partial_streaming": False,
                "tts_local": False,
                "tts_engine": "browser-speech-synthesis",
                "tts_url": DEFAULT_KOKORO_URL,
                "browser_fallback": True,
                "setup_hint": "daisugi voice serve",
            },
            "sessions": {
                "total": len(sample_sessions),
                "counts": sess_bundle.get("counts", {}),
                "items": sample_sessions[:40],
                "diagnostics": sess_bundle.get("diagnostics", {}),
            },
        }
    )

    out_path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = out_path.with_suffix(".json.tmp")
    tmp_path.write_text(json.dumps(snapshot, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    os.replace(tmp_path, out_path)
    return snapshot


def main() -> int:
    default_root = Path.cwd()
    parser = argparse.ArgumentParser(description="Canopy Pristine v8.5 Local Daemon.")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8096)
    parser.add_argument(
        "--root",
        default=str(default_root),
        help="Workspace folder to scan (any plain folder works)",
    )
    parser.add_argument(
        "--state-dir", default=None, help="Directory for atomic focus.json and chat_history.jsonl"
    )
    parser.add_argument("--web-dir", default=str(DEFAULT_WEB_DIR), help="Static PWA directory")
    parser.add_argument(
        "--steward-state-dir", default=None, help="Optional Steward state dir override"
    )
    parser.add_argument(
        "--voice-url",
        default=os.environ.get("CANOPY_VOICE_URL", DEFAULT_VOICE_URL),
        help="Local daisugi voice server URL",
    )
    parser.add_argument(
        "--kokoro-url",
        default=os.environ.get("CANOPY_KOKORO_URL", DEFAULT_KOKORO_URL),
        help="Optional local Kokoro TTS URL",
    )
    parser.add_argument(
        "--voice-token", default=None, help="Optional bearer token for local daisugi voice server"
    )
    parser.add_argument(
        "--chat-cmd",
        default=None,
        help="Optional argv-only command for live /api/chat forwarding (shell=False)",
    )
    parser.add_argument(
        "--default-harness",
        default=os.environ.get("CANOPY_DEFAULT_HARNESS", "auto"),
        help="Default /api/chat harness: auto (the first installed) | claude | codex | pi | omp | opencode | steward",
    )
    parser.add_argument(
        "--warden",
        choices=("audit", "enforce", "off"),
        default=os.environ.get("CANOPY_WARDEN", DEFAULT_WARDEN_MODE),
        help="Warden mode for live turns: enforce (default) | audit | off. A request may ask for a stricter mode, never a weaker one",
    )
    parser.add_argument(
        "--token",
        default=os.environ.get("CANOPY_TOKEN"),
        help="Bearer token that every /api/* and /ws/* request must carry (default: a new one each start)",
    )
    parser.add_argument(
        "--allow-origin",
        action="append",
        default=[],
        help="Another origin whose pages may call the daemon, such as https://your-host; its host name is also accepted",
    )
    parser.add_argument(
        "--daisugi-bin",
        default=os.environ.get("CANOPY_DAISUGI_BIN"),
        help="The daisugi program that imports into Pando (default: daisugi on PATH)",
    )
    parser.add_argument(
        "--pando-dir",
        default=os.environ.get("CANOPY_PANDO_DIR"),
        help="The data home that holds pando/<store> and rooms (default: $OPENDAISUGI_HOME or ~/.opendaisugi)",
    )
    parser.add_argument(
        "--sprig-bin",
        default=os.environ.get("CANOPY_SPRIG_BIN") or os.environ.get("SPRIG_BIN"),
        help="Optional path to the sprig CLI binary for live chat and multi-wire swarm workers",
    )
    parser.add_argument(
        "--dry-run",
        "--sandbox",
        dest="dry_run",
        action="store_true",
        help="Run in zero-API-cost simulated sandbox mode with seeded Kyoto workshop stream, swarm, and multimodal responses",
    )
    parser.add_argument(
        "--live-agy",
        action="store_true",
        help="Enable live Antigravity ConversationService / agy forwarding when ANTIGRAVITY_LS_ADDRESS is present",
    )
    parser.add_argument(
        "--warm-tts",
        action="store_true",
        help="Pre-warm built-in local TTS worker (Chatterbox 500M / Kokoro) on startup",
    )
    parser.add_argument(
        "--verify-harnesses",
        action="store_true",
        help="Verify real installed harness binaries (--help) against build_harness_argv flag contracts and exit",
    )
    parser.add_argument(
        "--export-snapshot",
        nargs="?",
        const=str(DEFAULT_SNAPSHOT_PATH),
        default=None,
        help="Export static preview demo-snapshot.json and exit",
    )
    args = parser.parse_args()
    if args.token and not (args.token.isascii() and args.token.isprintable()):
        parser.error(
            "--token / CANOPY_TOKEN must be plain printable ASCII: an HTTP header cannot carry the rest"
        )

    root_path = Path(args.root).expanduser()
    web_path = Path(args.web_dir).expanduser()

    if args.export_snapshot:
        snap = export_demo_snapshot(root_path, Path(args.export_snapshot).expanduser())
        print(
            f"[ok] exported {args.export_snapshot} "
            f"(entries={len(snap['world']['entries'])}, sessions={snap['sessions']['total']}, "
            f"active_levels={snap['stack']['active_levels']})"
        )
        return 0

    if args.verify_harnesses:
        report = verify_installed_harnesses(use_cache=False)
        print(json.dumps(report, ensure_ascii=False, indent=2))
        return 0 if report.get("ok") else 1

    allow_live_ls = bool(args.live_agy or os.environ.get("ANTIGRAVITY_LS_ADDRESS"))

    ctx = CanopyDaemonContext(
        root_dir=root_path,
        web_dir=web_path,
        state_dir=Path(args.state_dir).expanduser() if args.state_dir else None,
        steward_state_dir=Path(args.steward_state_dir).expanduser()
        if args.steward_state_dir
        else None,
        base_url=f"http://{args.host}:{args.port}",
        voice_url=args.voice_url,
        kokoro_url=args.kokoro_url,
        voice_token=args.voice_token,
        chat_cmd=args.chat_cmd,
        default_harness=args.default_harness,
        warden_mode=args.warden,
        allow_live_ls=allow_live_ls,
        dry_run=bool(args.dry_run),
        api_token=args.token,
        allowed_origins=list(args.allow_origin or []),
        daisugi_bin=args.daisugi_bin,
        pando_dir=args.pando_dir,
        sprig_bin=args.sprig_bin,
    )
    if not args.dry_run:
        ctx.start_background_warmer(interval_sec=25.0, seed_fast=True)
    if args.warm_tts:
        ctx.local_tts.warm_async()
    server = CanopyThreadingHTTPServer((args.host, args.port), make_handler_class(ctx))
    mode_tag = "sandbox (--dry-run)" if args.dry_run else "live"
    print(f"Canopy daemon ({mode_tag}) listening on http://{args.host}:{args.port}/")
    page_host = "127.0.0.1" if args.host in ("0.0.0.0", "::") else args.host
    print(
        f"Open:           http://{page_host}:{args.port}/#token={urllib.parse.quote(ctx.api_token, safe='')}"
    )
    print(f"Workspace root: {ctx.root_dir}")
    print(f"Static PWA dir: {ctx.web_dir}")
    print(f"Focus state:    {ctx.focus_store.focus_path}")
    print(f"Chat history:   {ctx.chat_history.history_path}")
    print(f"Harness/Warden: default={ctx.default_harness}, warden={ctx.warden_mode}")
    tts_stat = ctx.local_tts.status()
    print(
        f"Local TTS:      {tts_stat.get('engine', 'browser-fallback')} (configured={tts_stat.get('configured_engine', 'auto')}, warm_on_boot={bool(args.warm_tts)})"
    )
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        print("\nShutting down Canopy daemon.")
    finally:
        ctx.stop_background_warmer()
        ctx.local_tts.shutdown()
        server.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
