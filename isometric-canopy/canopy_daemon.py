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
import tempfile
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
    DEFAULT_KOKORO_URL,
    DEFAULT_TURN_TIMEOUT_SEC,
    DEFAULT_VOICE_URL,
    DEFAULT_WARDEN_MODE,
    MAX_MULTIMODAL_BYTES,
    MAX_VOICE_AUDIO_BYTES,
    AgyStreamParser,
    CanopyV1Engine,
    ChatHistoryStore,
    ChatJobManager,
    FocusStore,
    LocalKokoroWorker,
    build_colony_projection,
    build_gui_deeplink,
    build_kanban_projection,
    build_stack_wiring,
    discover_all_sessions,
    discover_sessions_for_repo,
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
    run_cmd,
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
            event_files = sorted(p for p in events_dir.iterdir() if p.is_file() and p.suffix == ".json")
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
            summary_count = sum(1 for p in summaries_dir.iterdir() if p.is_file() and p.suffix == ".json")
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


def _is_loopback_host(host: str) -> bool:
    h = (host or "").strip().lower().strip("[]")
    return h in ("127.0.0.1", "localhost", "::1")


def _origin_is_allowed(origin: str, allowed_origins: set[str]) -> bool:
    orig = (origin or "").strip().rstrip("/")
    if not orig:
        return False
    if orig in allowed_origins:
        return True
    try:
        parsed = urllib.parse.urlparse(orig)
    except Exception:
        return False
    if parsed.scheme not in ("http", "https"):
        return False
    return _is_loopback_host(parsed.hostname or "")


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
        require_auth: bool = False,
        allowed_origins: list[str] | None = None,
        silent: bool = False,
    ) -> None:
        self.root_dir = root_dir.expanduser().resolve(strict=False)
        self.web_dir = web_dir.expanduser().resolve(strict=False)
        self.home_dir = home_dir
        self.steward_state_dir = steward_state_dir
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
        self.api_token = (api_token or "").strip() or None
        self.require_auth = bool(require_auth or self.api_token)
        self.allowed_origins: set[str] = {
            o.strip().rstrip("/") for o in (allowed_origins or []) if o and o.strip()
        }
        self.local_tts = LocalKokoroWorker()
        self.silent = silent
        host_label = urllib.parse.urlparse(self.base_url).netloc or "127.0.0.1:8096"
        self.v1 = CanopyV1Engine(
            root_dir=self.root_dir,
            host_label=host_label,
            dry_run=self.dry_run,
            warden_mode=self.warden_mode,
            world_provider=lambda: self.get_world(refresh=False, allow_stale=True),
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
                {"id": "operator", "name": "Operator (You)", "role": "supervisor", "status": "online", "seen_at": utc_now_iso()}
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

    def _finalize_world_payload(self, world: dict[str, Any]) -> tuple[dict[str, Any], bytes, bytes, str]:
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

    def _store_world_snapshot(self, world: dict[str, Any], *, stamp: float | None = None) -> tuple[bytes, bytes, str]:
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

    def start_background_warmer(self, *, interval_sec: float = 20.0, seed_fast: bool = True) -> None:
        """Pre-warm all caches immediately (fast non-blocking seed + 20s background live refresh)."""
        if self._health_meta_cache is None:
            try:
                self._compute_health_meta()
            except Exception:
                pass
        if seed_fast and self._world_cache is None:
            try:
                fast_world = scan_world(self.root_dir, include_git=False)
                self._store_world_snapshot(fast_world, stamp=time.monotonic() - 18.0)
            except Exception:
                pass

        # Kick off initial async warmers on the bounded pool so first UI requests are <10ms.
        self._submit_bg_once("sessions", self._refresh_sessions_sync)
        self._submit_bg_once("steward", self._refresh_steward_sync)
        self._submit_bg_once("stateless_leads", self._refresh_stateless_leads_sync)
        self._submit_bg_once("voice_status", self._refresh_voice_status_sync)

        with self._lock:
            if self._world_warmer_thread is not None and self._world_warmer_thread.is_alive():
                return
            self._world_warmer_stop.clear()

            def _warmer_loop() -> None:
                while not self._world_warmer_stop.is_set():
                    self._submit_bg_once("health_meta", self._compute_health_meta)
                    self._submit_bg_once("world", self._refresh_world_sync)
                    self._submit_bg_once("sessions", self._refresh_sessions_sync)
                    self._submit_bg_once("steward", self._refresh_steward_sync)
                    self._submit_bg_once("stateless_leads", self._refresh_stateless_leads_sync)
                    self._submit_bg_once("stack", self._refresh_stack_sync)
                    if self._world_warmer_stop.wait(max(2.0, float(interval_sec))):
                        break

            t = threading.Thread(target=_warmer_loop, name="canopy-world-warmer", daemon=True)
            self._world_warmer_thread = t
            t.start()

    def stop_background_warmer(self) -> None:
        self._world_warmer_stop.set()
        with self._lock:
            self._bg_closed = True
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
            if age >= 15.0:
                self._submit_bg_once("stateless_leads", self._refresh_stateless_leads_sync)
            return cached
        return self._refresh_stateless_leads_sync()

    def get_sessions(self, *, repo_q: str = "", refresh: bool = False) -> dict[str, Any]:
        now = time.monotonic()
        with self._lock:
            cached = self._sessions_cache
            age = now - self._sessions_ts
        if not refresh and cached is not None:
            if age >= 12.0:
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
                    or (target_path and rpath and (rpath == target_path or rpath.startswith(target_path + "/")))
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
            return discover_sessions_for_repo(repo_q, world_entries=world.get("entries", []), home_dir=self.home_dir)
        return self._refresh_sessions_sync()

    def get_steward_state(self, *, refresh: bool = False) -> dict[str, Any]:
        now = time.monotonic()
        with self._lock:
            cached = self._steward_cache
            age = now - self._steward_ts
        if not refresh and cached is not None:
            if age >= 12.0:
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
        discovered = discover_local_willow_rooms(home_dir=self.home_dir)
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
                            "status": "active" if int(ld.get("inbox_pending") or 0) > 0 else "standby",
                            "pando_branch": str(ld.get("pando_branch") or "root"),
                        }
                    )
        room["bots"] = bots
        return room

    def update_willow_room(self, body: dict[str, Any]) -> dict[str, Any]:
        action = str(body.get("action") or "heartbeat").strip().lower()
        actor = str(body.get("actor") or body.get("holder") or "Operator (You)").strip()[:64] or "Operator (You)"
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
                        {"id": actor.lower().replace(" ", "-"), "name": actor, "role": "collaborator", "status": "online", "seen_at": now_iso}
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

    def get_world_bytes(self, *, refresh: bool = False, allow_stale: bool = True) -> tuple[bytes, bytes, str]:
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
            if age >= 15.0:
                self._submit_bg_once("stack", self._refresh_stack_sync)
            return cached
        return self._refresh_stack_sync()

    def _collect_lens_inputs(self, *, refresh: bool = False) -> tuple[dict[str, Any], dict[str, Any], dict[str, Any]]:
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

        def _send_cors_headers(self) -> None:
            origin = (self.headers.get("Origin") or "").strip().rstrip("/")
            if origin and _origin_is_allowed(origin, ctx.allowed_origins):
                self.send_header("Access-Control-Allow-Origin", origin)
                self.send_header("Vary", "Origin")
            self.send_header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
            self.send_header(
                "Access-Control-Allow-Headers",
                "Content-Type, Accept, Authorization, X-Requested-With, Last-Event-ID",
            )

        def _check_bearer_auth(self, query: dict[str, list[str]] | None = None) -> bool:
            if not ctx.require_auth:
                return True
            expected = ctx.api_token or ""
            if not expected:
                return False
            auth_hdr = (self.headers.get("Authorization") or "").strip()
            candidate = ""
            if auth_hdr.lower().startswith("bearer "):
                candidate = auth_hdr[7:].strip()
            elif query and query.get("token"):
                candidate = str(query["token"][0] or "").strip()
            if candidate and hmac.compare_digest(candidate, expected):
                return True
            self._send_json(
                HTTPStatus.UNAUTHORIZED,
                {
                    "ok": False,
                    "error": {
                        "code": "unauthorized",
                        "message": "Valid Authorization: Bearer <token> required.",
                        "warden_verdict": None,
                    },
                },
            )
            return False

        def _stream_chat_job_sse(self, job_id: str, query: dict[str, list[str]]) -> None:
            code, err_msg = ctx.chat_jobs.has_job(job_id)
            if code != 200:
                self._send_json(code, {"ok": False, "error": err_msg or "Chat job unavailable.", "timestamp": utc_now_iso()})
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

            for ev_name, payload in ctx.chat_jobs.iter_stream_events(job_id, last_seq=last_seq, keepalive_sec=10.0):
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
                            f"event: done\n"
                            f"data: {json.dumps(payload, ensure_ascii=False)}\n\n"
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
            raw = (json.dumps(payload, ensure_ascii=False, separators=(",", ":")) + "\n").encode("utf-8")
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
            resp = (
                "HTTP/1.1 101 Switching Protocols\r\n"
                "Upgrade: websocket\r\n"
                "Connection: Upgrade\r\n"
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
                self.wfile.write(ws_encode_frame(json.dumps(init_frame, ensure_ascii=False).encode("utf-8")))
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
                        self.wfile.write(ws_encode_frame(json.dumps(ev, ensure_ascii=False).encode("utf-8")))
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
                                hb = {"v": 1, "type": "heartbeat", "seq": ctx.v1.get_stream(limit=1)["head_seq"], "ts": utc_now_iso(), "payload": {"pong": True}}
                                self.wfile.write(ws_encode_frame(json.dumps(hb).encode("utf-8")))
                                self.wfile.flush()
                            elif mtype == "subscribe":
                                since_v = int(msg.get("since") or 0)
                                backlog = ctx.v1.get_stream(since=since_v, limit=50)
                                for it in backlog.get("items", []):
                                    ev = {"v": 1, "type": "stream_item", "seq": it["seq"], "ts": it["ts"], "payload": it}
                                    self.wfile.write(ws_encode_frame(json.dumps(ev, ensure_ascii=False).encode("utf-8")))
                                self.wfile.flush()
                            elif mtype == "focus" and msg.get("repo"):
                                ctx.focus_store.update(repo_id=str(msg["repo"]), source="gui")

                    now = time.monotonic()
                    if now - last_ping >= 20.0:
                        last_ping = now
                        hb = {"v": 1, "type": "heartbeat", "seq": ctx.v1.get_stream(limit=1)["head_seq"], "ts": utc_now_iso(), "payload": {"alive": True}}
                        self.wfile.write(ws_encode_frame(json.dumps(hb).encode("utf-8")))
                        self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError, OSError):
                return
            finally:
                ctx.v1.unsubscribe(sub_id)

        def _read_raw_body(self, max_bytes: int) -> tuple[bytes | None, tuple[int, dict[str, Any]] | None]:
            try:
                length = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                return None, (HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid Content-Length header."})
            if length < 0:
                return None, (HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Negative Content-Length header."})
            if length > max_bytes:
                return None, (
                    HTTPStatus.REQUEST_ENTITY_TOO_LARGE,
                    {"ok": False, "error": f"HTTP body exceeds {max_bytes} bytes cap."},
                )
            raw = self.rfile.read(length) if length > 0 else b""
            return raw, None

        def _read_json_body(self, max_bytes: int = MAX_HTTP_POST_BYTES) -> tuple[dict[str, Any] | None, tuple[int, dict[str, Any]] | None]:
            raw, err = self._read_raw_body(max_bytes)
            if err is not None:
                return None, err
            assert raw is not None
            if not raw:
                raw = b"{}"
            try:
                parsed = json.loads(raw.decode("utf-8"))
                if not isinstance(parsed, dict):
                    return None, (HTTPStatus.BAD_REQUEST, {"ok": False, "error": "JSON body must be an object."})
                return parsed, None
            except Exception as exc:
                return None, (HTTPStatus.BAD_REQUEST, {"ok": False, "error": f"Invalid JSON body: {exc}"})

        def _serve_static(self, raw_path: str) -> None:
            # Strict fail-closed traversal guard BEFORE touching filesystem.
            if "\x00" in raw_path or "\\" in raw_path:
                self._send_json(HTTPStatus.FORBIDDEN, {"ok": False, "error": "Forbidden path."})
                return

            rel = raw_path if raw_path not in ("", "/") else "/index.html"
            resolved = resolve_safe_path(ctx.web_dir, rel)
            if resolved is None:
                self._send_json(HTTPStatus.FORBIDDEN, {"ok": False, "error": "Path traversal denied."})
                return

            if resolved.is_dir():
                resolved = resolve_safe_path(ctx.web_dir, rel.rstrip("/") + "/index.html")
                if resolved is None:
                    self._send_json(HTTPStatus.FORBIDDEN, {"ok": False, "error": "Path traversal denied."})
                    return

            if not resolved.is_file():
                self._send_json(HTTPStatus.NOT_FOUND, {"ok": False, "error": "Static asset not found."})
                return

            # Re-verify realpath after following symlinks to prevent symlink escapes.
            try:
                resolved.resolve(strict=True).relative_to(ctx.web_dir.resolve(strict=False))
            except Exception:
                self._send_json(HTTPStatus.FORBIDDEN, {"ok": False, "error": "Symlink escape denied."})
                return

            try:
                raw_data, gz_data, etag = ctx.get_static_cached(resolved)
            except OSError:
                self._send_json(HTTPStatus.FORBIDDEN, {"ok": False, "error": "Unable to read file."})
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
            self.send_response(HTTPStatus.NO_CONTENT)
            self._send_cors_headers()
            self.send_header("Content-Length", "0")
            self.end_headers()

        def do_GET(self) -> None:
            parsed = urllib.parse.urlparse(self.path)
            route = parsed.path
            query = urllib.parse.parse_qs(parsed.query)

            if route.startswith("/api/") or route.startswith("/ws/"):
                if not self._check_bearer_auth(query):
                    return

            # --- Canonical openDaisugi v1 Contract Routes ---
            if route == "/ws/v1/events":
                self._handle_v1_websocket()
                return

            if route == "/api/v1/state":
                self._send_json(HTTPStatus.OK, ctx.v1.get_state())
                return

            if route == "/api/v1/stream":
                accept_hdr = (self.headers.get("Accept") or "").lower()
                want_sse = query.get("sse", ["0"])[0].lower() in ("1", "true", "yes") or "text/event-stream" in accept_hdr
                if want_sse:
                    self._stream_v1_sse(query)
                    return
                try:
                    since_v = int(query.get("since", ["0"])[0])
                    limit_v = int(query.get("limit", ["50"])[0])
                except ValueError:
                    self._send_json(
                        HTTPStatus.BAD_REQUEST,
                        {"ok": False, "error": {"code": "invalid_query", "message": "Invalid since or limit.", "warden_verdict": None}},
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
                        {"ok": False, "error": {"code": "attachment_not_found", "message": "Attachment not found.", "warden_verdict": None}},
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
                self._send_json(HTTPStatus.OK, {"ok": True, "rooms": ctx.get_willow_rooms(refresh=refresh)})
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
                status = HTTPStatus.OK if payload.get("ok") else int(payload.pop("status_code", HTTPStatus.BAD_REQUEST))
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
                    self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid level or index parameter."})
                    return
                payload = pando_node(branch=branch, level=lvl_val, index=idx_val, store=store, home_dir=ctx.home_dir)
                status = HTTPStatus.OK if payload.get("ok") else int(payload.pop("status_code", HTTPStatus.BAD_REQUEST))
                self._send_json(status, payload)
                return

            if route == "/api/pando/leaf":
                branch = query.get("branch", ["root"])[0]
                store = query.get("store", ["work"])[0]
                id_raw = query.get("id", [""])[0]
                try:
                    leaf_val = int(id_raw)
                except ValueError:
                    self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid leaf id parameter."})
                    return
                payload = pando_leaf(branch=branch, leaf_id=leaf_val, store=store, home_dir=ctx.home_dir)
                status = HTTPStatus.OK if payload.get("ok") else int(payload.pop("status_code", HTTPStatus.BAD_REQUEST))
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
                    self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid limit parameter."})
                    return
                payload = pando_search(branch=branch, query=q_str, limit=lim_val, store=store, home_dir=ctx.home_dir)
                status = HTTPStatus.OK if payload.get("ok") else int(payload.pop("status_code", HTTPStatus.BAD_REQUEST))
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
                    self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid depth parameter."})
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

            if route == "/api/voice/status":
                refresh = query.get("refresh", ["0"])[0].lower() in ("1", "true", "yes")
                payload = ctx.get_voice_status(refresh=refresh)
                self._send_json(HTTPStatus.OK, payload)
                return

            if route.startswith("/api/chat/job/") and route.endswith("/stream"):
                job_id = route[len("/api/chat/job/") : -len("/stream")].strip("/")
                if "/" in job_id or not job_id:
                    self._send_json(HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown API route: {route}"})
                    return
                self._stream_chat_job_sse(job_id, query)
                return

            if route.startswith("/api/chat/job/"):
                job_id = route[len("/api/chat/job/") :].strip("/")
                if "/" in job_id or not job_id:
                    self._send_json(HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown API route: {route}"})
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
                    self._send_json(HTTPStatus.BAD_REQUEST, {"ok": False, "error": "Invalid limit parameter."})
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
                self._send_json(HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown API route: {route}"})
                return

            self._serve_static(route)

        def do_POST(self) -> None:
            parsed = urllib.parse.urlparse(self.path)
            route = parsed.path
            query = urllib.parse.parse_qs(parsed.query)

            if route.startswith("/api/") or route.startswith("/ws/"):
                if not self._check_bearer_auth(query):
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
                status, payload = steward_run_once(state_dir=ctx.steward_state_dir, home_dir=ctx.home_dir)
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

            if route == "/api/voice/tts":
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
                        {"ok": False, "error": "No speakable text provided.", "browser_fallback": True},
                    )
                    return
                if not ctx.enable_local_tts or not ctx.local_tts.available():
                    self._send_json(
                        HTTPStatus.SERVICE_UNAVAILABLE,
                        {
                            "ok": False,
                            "offline": True,
                            "browser_fallback": True,
                            "error": "Built-in local Kokoro TTS is unavailable on this host.",
                            "timestamp": utc_now_iso(),
                        },
                    )
                    return
                voice_id = str(body.get("voice") or "af_heart")
                speed_val = body.get("speed", 1.05)
                try:
                    wav_bytes, meta = ctx.local_tts.synthesize(spoken, voice=voice_id, speed=speed_val)
                except Exception as exc:
                    self._send_json(
                        HTTPStatus.SERVICE_UNAVAILABLE,
                        {
                            "ok": False,
                            "offline": True,
                            "browser_fallback": True,
                            "error": f"Local Kokoro synthesis failed: {str(exc)[:220]}",
                            "timestamp": utc_now_iso(),
                        },
                    )
                    return
                self.send_response(HTTPStatus.OK)
                self._send_cors_headers()
                self.send_header("Content-Type", "audio/wav")
                self.send_header("Cache-Control", "no-store")
                self.send_header("X-Canopy-TTS-Engine", str(meta.get("engine") or "kokoro-82m-builtin"))
                self.send_header("X-Canopy-TTS-Voice", str(meta.get("voice") or voice_id))
                self.send_header("X-Canopy-TTS-Device", str(meta.get("device") or "cpu"))
                self.send_header("X-Canopy-TTS-Ms", str(meta.get("synth_ms") or 0))
                self.send_header("Content-Length", str(len(wav_bytes)))
                self.end_headers()
                self.wfile.write(wav_bytes)
                return

            if route in ("/api/voice/transcribe", "/api/voice/partial"):
                raw_audio, err = self._read_raw_body(MAX_VOICE_AUDIO_BYTES)
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert raw_audio is not None
                kind = "partial" if route.endswith("/partial") else "transcribe"
                ctype = self.headers.get("Content-Type", "application/octet-stream")
                status, payload = proxy_voice_audio(
                    kind,
                    raw_audio,
                    ctype,
                    voice_url=ctx.voice_url,
                    voice_token=ctx.voice_token,
                    home_dir=ctx.home_dir,
                )
                self._send_json(status, payload)
                return

            if route == "/api/chat":
                body, err = self._read_json_body()
                if err is not None:
                    self._send_json(err[0], err[1])
                    return
                assert body is not None
                if bool(body.get("async")):
                    cached_world = ctx._world_cache
                    status, payload = ctx.chat_jobs.submit(
                        body,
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
                    self._send_json(HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown POST route: {route}"})
                    return
                status, payload = ctx.chat_jobs.cancel_job(inner)
                self._send_json(status, payload)
                return

            if route == "/api/chat/clear":
                payload = ctx.chat_history.clear()
                self._send_json(HTTPStatus.OK, payload)
                return

            self._send_json(HTTPStatus.NOT_FOUND, {"ok": False, "error": f"Unknown POST route: {route}"})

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

    sanitized_sess_payload = {"sessions": sample_sessions[:40], "counts": sess_bundle.get("counts", {})}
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


def _start_mock_voice_server(expected_token: str) -> tuple[ThreadingHTTPServer, str]:
    """Spin up an ephemeral loopback mock `daisugi voice serve` for self-test proxy verification."""

    class MockVoiceHandler(BaseHTTPRequestHandler):
        def log_message(self, format: str, *args: Any) -> None:
            return

        def _reply(self, code: int, obj: dict[str, Any]) -> None:
            raw = json.dumps(obj).encode("utf-8")
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def do_GET(self) -> None:
            if self.path == "/status":
                self._reply(
                    200,
                    {"ok": True, "engine": "parakeet-v2-mock", "partial_streaming": True},
                )
                return
            self._reply(404, {"ok": False})

        def do_POST(self) -> None:
            auth = self.headers.get("Authorization", "")
            if expected_token and auth != f"Bearer {expected_token}":
                self._reply(401, {"ok": False, "error": "missing bearer token"})
                return
            length = int(self.headers.get("Content-Length", "0"))
            blob = self.rfile.read(length) if length > 0 else b""
            if self.path == "/transcribe":
                self._reply(200, {"text": f"transcribed {len(blob)} bytes", "engine": "parakeet-v2-mock"})
                return
            if self.path == "/partial":
                self._reply(200, {"text": f"partial {len(blob)} bytes", "engine": "parakeet-v2-mock"})
                return
            self._reply(404, {"ok": False})

    srv = ThreadingHTTPServer(("127.0.0.1", 0), MockVoiceHandler)
    port = srv.server_address[1]
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    return srv, f"http://127.0.0.1:{port}"


def run_self_test(root_dir: Path, web_dir: Path) -> int:
    """
    Comprehensive read-only self-test:
      - Zero mutation to real Steward inbox, real Pando store, real focus.json,
        or real chat_history.jsonl (uses isolated temporary state directory).
      - Verifies L0 world scan, parcel injectivity, all 7 harness adapters + coppice,
        L0-L4 stack wiring, HTTP API routes, focus round-trip, path-traversal denial,
        >7 KiB Steward/Chat rejection, dry-run setup preview, voice status/proxy
        (offline + live mock), ongoing chat turn + history, `--chat-cmd` argv-only,
        and Colony/Kanban canonical lens projections.
    """
    print(f"[self-test] Canopy Pristine v{CANOPY_VERSION} daemon self-test")
    print(f"[self-test] root={root_dir}")

    with tempfile.TemporaryDirectory(prefix="canopy-selftest-") as tmp_str:
        tmp_dir = Path(tmp_str)
        state_dir = tmp_dir / "state"
        isolated_steward = tmp_dir / "isolated_steward"
        fake_web = tmp_dir / "web"
        fake_web.mkdir(parents=True, exist_ok=True)
        (fake_web / "index.html").write_text(
            "<!doctype html><title>Canopy</title>\n" + ("<!-- canopy gzip padding -->\n" * 60),
            encoding="utf-8",
        )
        (fake_web / "sample.webp").write_bytes(b"RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00\x00\x00\x00\x00")

        # Point voice/kokoro at guaranteed-closed loopback ports first to test fast offline fallback.
        ctx = CanopyDaemonContext(
            root_dir=root_dir,
            web_dir=fake_web,
            state_dir=state_dir,
            steward_state_dir=isolated_steward,
            voice_url="http://127.0.0.1:1",
            kokoro_url="http://127.0.0.1:1",
            allow_live_ls=False,
            enable_local_tts=False,
            silent=True,
        )
        server = CanopyThreadingHTTPServer(("127.0.0.1", 0), make_handler_class(ctx))
        port = server.server_address[1]
        ctx.base_url = f"http://127.0.0.1:{port}"
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()

        try:
            base = ctx.base_url

            # 1. GET /api/health
            with urllib.request.urlopen(f"{base}/api/health", timeout=6.0) as resp:
                health = json.loads(resp.read().decode("utf-8"))
                assert health["ok"] is True
                assert health["voice_api"] is True and health["chat_api"] is True
                assert resp.headers.get("Access-Control-Allow-Origin") == "*"
                print(f"[self-test OK] GET /api/health -> version={health['version']}")

            # 2. GET /api/world + parcel injectivity check
            with urllib.request.urlopen(f"{base}/api/world", timeout=45.0) as resp:
                world = json.loads(resp.read().decode("utf-8"))
                entries = world.get("entries", [])
                coords = [(e["gx"], e["gy"]) for e in entries]
                assert len(coords) == len(set(coords)), "Parcel coordinate collision detected!"
                print(
                    f"[self-test OK] GET /api/world -> mode={world['worldMode']}, "
                    f"entries={len(entries)}, git_repos={world['stats']['totalGitRepos']}, "
                    f"dirty={world['stats']['dirtyGitRepos']}, unique_parcels={len(set(coords))}"
                )

            # 3. GET /api/sessions (all harnesses read-only)
            with urllib.request.urlopen(f"{base}/api/sessions", timeout=35.0) as resp:
                sess = json.loads(resp.read().decode("utf-8"))
                assert sess["ok"] is True and sess["readonly"] is True
                assert sess["write_ops"] == 0 and sess["lock_acquired"] is False
                print(f"[self-test OK] GET /api/sessions -> total={sess['total']}, counts={sess['counts']}")

            # 4. GET /api/stack
            with urllib.request.urlopen(f"{base}/api/stack", timeout=45.0) as resp:
                stack = json.loads(resp.read().decode("utf-8"))
                assert stack["ok"] is True and stack["l0_ready"] is True
                print(
                    f"[self-test OK] GET /api/stack -> active_levels={stack['active_levels']}, "
                    f"highest={stack['highest_active_level']}"
                )

            # 5. POST /api/focus -> GET /api/focus round-trip
            focus_body = json.dumps(
                {
                    "repo_id": entries[0]["id"] if entries else "demo-repo",
                    "repo_path": entries[0]["path"] if entries else str(root_dir),
                    "harness": "agy",
                    "session_id": "test-session-123",
                    "pando_key": "1",
                    "source": "tui",
                }
            ).encode("utf-8")
            req = urllib.request.Request(
                f"{base}/api/focus",
                data=focus_body,
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            with urllib.request.urlopen(req, timeout=5.0) as resp:
                fres = json.loads(resp.read().decode("utf-8"))
                assert fres["ok"] is True and fres["focus"]["source"] == "tui"
            with urllib.request.urlopen(f"{base}/api/focus", timeout=5.0) as resp:
                fget = json.loads(resp.read().decode("utf-8"))
                assert fget["focus"]["session_id"] == "test-session-123"
                assert fget["focus"]["pando_key"] == "1"
                print(f"[self-test OK] POST/GET /api/focus -> deeplink={fget['gui_deeplink']}")

            # 6. POST /api/setup/preview (dry-run)
            prev_req = urllib.request.Request(
                f"{base}/api/setup/preview",
                data=json.dumps({"module_id": "l4_steward"}).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            with urllib.request.urlopen(prev_req, timeout=5.0) as resp:
                prev = json.loads(resp.read().decode("utf-8"))
                assert prev["ok"] is True and prev["dry_run"] is True
                print(f"[self-test OK] POST /api/setup/preview -> {prev['title']}")

            # 7. POST /api/steward/send > 7 KiB guard (must return 400 BEFORE touching store!)
            big_req = urllib.request.Request(
                f"{base}/api/steward/send",
                data=json.dumps({"project_id": "test", "message": "x" * 7200}).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            try:
                urllib.request.urlopen(big_req, timeout=5.0)
                print("[self-test FAIL] oversized steward payload was not rejected!")
                return 1
            except urllib.error.HTTPError as err:
                assert err.code == 400, f"expected 400, got {err.code}"
                print("[self-test OK] POST /api/steward/send rejects >7 KiB payload with HTTP 400")

            # 8. Strict path-traversal rejection check
            for bad_path in ("/../../etc/passwd", "/%2e%2e/%2e%2e/etc/passwd"):
                try:
                    urllib.request.urlopen(f"{base}{bad_path}", timeout=5.0)
                    print(f"[self-test FAIL] path traversal allowed for {bad_path}")
                    return 1
                except urllib.error.HTTPError as err:
                    assert err.code == 403, f"expected 403 for {bad_path}, got {err.code}"
            print("[self-test OK] Strict path-traversal rejection returns HTTP 403")

            # 9. GET /api/steward/state (isolated steward dir, read-only)
            with urllib.request.urlopen(f"{base}/api/steward/state", timeout=30.0) as resp:
                st = json.loads(resp.read().decode("utf-8"))
                assert st["stateless"] is True
                print(f"[self-test OK] GET /api/steward/state -> installed={st['installed']}, ok={st['ok']}")

            # 10. Verify static root serves index.html
            with urllib.request.urlopen(f"{base}/", timeout=5.0) as resp:
                html = resp.read().decode("utf-8")
                assert "Canopy" in html
                print("[self-test OK] Static index.html served cleanly")

            # 11. GET /api/voice/status (offline fast probe)
            t0 = time.monotonic()
            with urllib.request.urlopen(f"{base}/api/voice/status", timeout=5.0) as resp:
                vstat = json.loads(resp.read().decode("utf-8"))
                elapsed = time.monotonic() - t0
                assert vstat["ok"] is True
                assert vstat["stt_local"] is False and vstat["tts_local"] is False
                assert vstat["browser_fallback"] is True
                assert elapsed < 2.0, f"voice status probe too slow: {elapsed:.2f}s"
                print(
                    f"[self-test OK] GET /api/voice/status (offline) -> stt_local={vstat['stt_local']}, "
                    f"tts_local={vstat['tts_local']}, browser_fallback={vstat['browser_fallback']} ({elapsed*1000:.0f}ms)"
                )

            # 12. POST /api/voice/transcribe & /api/voice/partial (offline 503 with setup hint + live mock proxy!)
            for vroute in ("/api/voice/transcribe", "/api/voice/partial"):
                vreq = urllib.request.Request(
                    f"{base}{vroute}",
                    data=b"RIFF\x00\x00\x00\x00WAVEfmt ",
                    headers={"Content-Type": "audio/wav"},
                    method="POST",
                )
                try:
                    urllib.request.urlopen(vreq, timeout=5.0)
                    print(f"[self-test FAIL] {vroute} should return 503 when voice server is offline")
                    return 1
                except urllib.error.HTTPError as err:
                    assert err.code == 503, f"expected 503 for {vroute}, got {err.code}"
                    epay = json.loads(err.read().decode("utf-8"))
                    assert epay["offline"] is True and epay["browser_fallback"] is True
                    assert "daisugi voice serve" in epay.get("setup_hint", "")

            mock_tok = "canopy-selftest-token"
            mock_srv, mock_url = _start_mock_voice_server(mock_tok)
            try:
                ctx.voice_url = mock_url
                ctx.voice_token = mock_tok
                with urllib.request.urlopen(f"{base}/api/voice/status", timeout=5.0) as resp:
                    vstat_live = json.loads(resp.read().decode("utf-8"))
                    assert vstat_live["stt_local"] is True
                    assert vstat_live["stt_engine"] == "parakeet-v2-mock"
                    assert vstat_live["partial_streaming"] is True
                for vroute, expect_pfx in (("/api/voice/transcribe", "transcribed"), ("/api/voice/partial", "partial")):
                    vreq = urllib.request.Request(
                        f"{base}{vroute}",
                        data=b"fake-audio-12345",
                        headers={"Content-Type": "audio/webm"},
                        method="POST",
                    )
                    with urllib.request.urlopen(vreq, timeout=5.0) as resp:
                        vres = json.loads(resp.read().decode("utf-8"))
                        assert vres["ok"] is True and vres["text"].startswith(expect_pfx)
                print("[self-test OK] /api/voice/status + /transcribe + /partial (offline fallback + live token proxy)")
            finally:
                mock_srv.shutdown()
                mock_srv.server_close()
                ctx.voice_url = "http://127.0.0.1:1"
                ctx.voice_token = None

            # 13. POST /api/chat (strict < 7168 cap + isolated Steward queue + spoken/typed parity)
            big_chat_req = urllib.request.Request(
                f"{base}/api/chat",
                data=json.dumps({"target_type": "steward", "message": "z" * 7200, "spoken": True}).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            try:
                urllib.request.urlopen(big_chat_req, timeout=5.0)
                print("[self-test FAIL] oversized /api/chat payload was not rejected!")
                return 1
            except urllib.error.HTTPError as err:
                assert err.code == 400, f"expected 400 for oversized chat, got {err.code}"

            target_repo = entries[0]["id"] if entries else "demo-repo"
            chat_req = urllib.request.Request(
                f"{base}/api/chat",
                data=json.dumps(
                    {
                        "target_type": "steward",
                        "harness": "steward",
                        "repo_id": target_repo,
                        "message": "Status check from Canopy v8.5 self-test",
                        "spoken": True,
                        "request_id": "selftest-chat-1",
                    }
                ).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            with urllib.request.urlopen(chat_req, timeout=30.0) as resp:
                cres = json.loads(resp.read().decode("utf-8"))
                assert cres["ok"] is True
                assert cres["mode"] in ("steward-queued", "local-log-only")
                assert cres["speak"] is True
                assert cres["request_id"] == "selftest-chat-1"
                assert "reply_text" in cres and len(cres["reply_text"]) > 0
                print(f"[self-test OK] POST /api/chat -> mode={cres['mode']}, speak={cres['speak']}")

            # 14. POST /api/chat with --chat-cmd (argv-only, shell=False, typed -> speak=False)
            ctx.chat_cmd = f"{sys.executable} -c \"import os, sys; print('echo:' + sys.argv[-1] + ':' + os.environ.get('CANOPY_CHAT_TARGET',''))\""
            cmd_chat_req = urllib.request.Request(
                f"{base}/api/chat",
                data=json.dumps(
                    {
                        "target_type": "repo",
                        "repo_id": target_repo,
                        "message": "hello $(echo no_shell_injection); rm -rf /",
                        "spoken": False,
                        "request_id": "selftest-cmd-2",
                    }
                ).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            with urllib.request.urlopen(cmd_chat_req, timeout=10.0) as resp:
                cmd_res = json.loads(resp.read().decode("utf-8"))
                assert cmd_res["ok"] is True
                assert cmd_res["mode"] == "chat-cmd"
                assert cmd_res["speak"] is False
                assert "hello $(echo no_shell_injection); rm -rf /:repo" in cmd_res["reply_text"]
                assert cmd_res["receipt"]["shell_exec"] is False
                print("[self-test OK] POST /api/chat (--chat-cmd argv-only, zero shell expansion)")
            ctx.chat_cmd = None

            # 15. GET /api/chat/history?limit=40
            with urllib.request.urlopen(f"{base}/api/chat/history?limit=40", timeout=5.0) as resp:
                hist = json.loads(resp.read().decode("utf-8"))
                assert hist["ok"] is True
                assert hist["total"] == 2
                assert len(hist["turns"]) == 2
                assert len(hist["messages"]) == 4
                print(f"[self-test OK] GET /api/chat/history -> turns={len(hist['turns'])}, messages={len(hist['messages'])}")

            # 16. GET /api/colony & GET /api/kanban (canonical stateless lens projections)
            with urllib.request.urlopen(f"{base}/api/colony", timeout=45.0) as resp:
                colony = json.loads(resp.read().decode("utf-8"))
                assert colony["ok"] is True and colony["lens"] == "colony" and colony["stateless"] is True
                group_ids = [g["id"] for g in colony["groups"]]
                assert group_ids == ["needs_input", "active_agents", "dirty_repos", "calm"]
                assert colony["groups"][0]["pinned"] is True
                ranks = [it["priority_rank"] for it in colony["items"]]
                assert ranks == sorted(ranks), "Colony items not monotonically ordered by OG Law #1!"
                print(f"[self-test OK] GET /api/colony -> view={colony['view_mode']}, counts={colony['counts']}")

            with urllib.request.urlopen(f"{base}/api/kanban", timeout=45.0) as resp:
                kanban = json.loads(resp.read().decode("utf-8"))
                assert kanban["ok"] is True and kanban["lens"] == "kanban" and kanban["stateless"] is True
                col_ids = [c["id"] for c in kanban["columns"]]
                assert col_ids == ["needs_input", "active", "dirty_queued", "clean_done"]
                card_ids = [c["id"] for c in kanban["cards"]]
                assert len(card_ids) == len(set(card_ids)), "Duplicate card across Kanban columns!"
                assert kanban["counts"]["total"] == colony["counts"]["total"]
                print(f"[self-test OK] GET /api/kanban -> view={kanban['view_mode']}, counts={kanban['counts']}")

            # 17. Real-binary --verify-harnesses + GET /api/harnesses flag_contract_ok + dry-run selection
            vreport = verify_installed_harnesses(use_cache=False)
            assert vreport["ok"] is True, f"verify_installed_harnesses failed: {json.dumps(vreport, indent=2)}"
            if vreport["harnesses"].get("agy", {}).get("installed"):
                assert vreport["harnesses"]["agy"]["print_attached_value_ok"] is True
            print(
                f"[self-test OK] --verify-harnesses -> passed={vreport['passed_count']}/{vreport['checked_count']} installed harnesses"
            )

            with urllib.request.urlopen(f"{base}/api/harnesses", timeout=15.0) as resp:
                hinfo = json.loads(resp.read().decode("utf-8"))
                assert hinfo["ok"] is True
                assert hinfo["warden_mode"] == "off"
                assert hinfo["flag_contract_ok"] is True
                assert hinfo["flag_contract_source"] == "binary-help"
                h_ids = {h["id"] for h in hinfo["harnesses"]}
                assert {"agy", "claude", "codex", "pi", "omp", "opencode", "steward"}.issubset(h_ids)
                for hrow in hinfo["harnesses"]:
                    if hrow["installed"] and hrow["id"] != "steward":
                        assert hrow["flag_contract_ok"] is True, (
                            f"Flag contract failed for {hrow['id']}: missing={hrow.get('missing_flags')}"
                        )
                print(
                    f"[self-test OK] GET /api/harnesses -> default={hinfo['default_harness']}, "
                    f"resolved={hinfo['resolved_default']}, installed={hinfo['installed_ids']}, "
                    f"flag_contract_ok={hinfo['flag_contract_ok']}"
                )

            for req_h in ("auto", "agy", "claude", "codex", "pi", "omp", "opencode"):
                dry_req = urllib.request.Request(
                    f"{base}/api/chat",
                    data=json.dumps(
                        {
                            "target_type": "repo",
                            "repo_id": target_repo,
                            "harness": req_h,
                            "branch": "root",
                            "message": f"Dry-run stateless test for {req_h}",
                            "dry_run": True,
                            "include_pando_view": False,
                            "request_id": f"selftest-dry-{req_h}",
                        }
                    ).encode("utf-8"),
                    headers={"Content-Type": "application/json"},
                    method="POST",
                )
                with urllib.request.urlopen(dry_req, timeout=5.0) as resp:
                    dres = json.loads(resp.read().decode("utf-8"))
                    assert dres["ok"] is True and dres["mode"] == "stateless-dry-run"
                    assert dres["warden_mode"] == "off"
                    assert dres["receipt"]["shell_exec"] is False
                    assert dres["receipt"]["dry_run"] is True
                    if req_h != "auto":
                        assert dres["harness"] == req_h
            st_bin = SCRIPT_DIR / "bin" / "stateless-turn"
            st_cli = run_cmd(
                [str(st_bin), "--dry-run", "--no-pando-view", "--harness", "auto", "Selftest CLI dry-run"],
                timeout=8.0,
            )
            assert st_cli["ok"] is True, f"bin/stateless-turn --dry-run failed: {st_cli['stderr']}"
            st_cli_json = json.loads(st_cli["stdout"])
            assert st_cli_json["ok"] is True and st_cli_json["receipt"]["warden_mode"] == "off"
            assert st_cli_json["receipt"]["shell_exec"] is False
            print("[self-test OK] Pluggable stateless harnesses + bin/stateless-turn --dry-run (warden=off)")

            # 18. Isolated synthetic Pando R2 tree/node/leaf/search + branch traversal guard
            fake_home = tmp_dir / "fake_home"
            pando_root = fake_home / ".opendaisugi" / "pando" / "work"
            (pando_root / "main").mkdir(parents=True, exist_ok=True)
            (pando_root / "tree").mkdir(parents=True, exist_ok=True)
            (pando_root / "branches" / "demo-branch" / "main").mkdir(parents=True, exist_ok=True)
            (pando_root / "branches" / "demo-branch" / "tree").mkdir(parents=True, exist_ok=True)
            (pando_root / "view.json").write_text(
                json.dumps({"count": 4, "batch": False, "lines": [[2, 0]]}),
                encoding="utf-8",
            )
            (pando_root / "main" / "2026-11-28.jsonl").write_text(
                "\n".join(
                    [
                        json.dumps({"i": 0, "kind": "user", "text": "Alpha verbatim leaf zero", "size": 24}),
                        json.dumps({"i": 1, "kind": "steward", "text": "Bravo verbatim leaf one", "size": 23}),
                        json.dumps({"i": 2, "kind": "user", "text": "Charlie verbatim leaf two", "size": 25}),
                        json.dumps({"i": 3, "kind": "note", "text": "Delta unbuilt summary leaf", "size": 26}),
                    ]
                )
                + "\n",
                encoding="utf-8",
            )
            (pando_root / "tree" / "2026-11-28.jsonl").write_text(
                "\n".join(
                    [
                        json.dumps({"l": 0, "i": 0, "text": "Old superseded L0-0", "size": 19}),
                        json.dumps({"l": 0, "i": 0, "text": "Fresh L0 summary zero", "size": 21}),
                        json.dumps({"l": 0, "i": 1, "text": "Fresh L0 summary one", "size": 20}),
                        json.dumps({"l": 1, "i": 0, "text": "L1 summary covering 0..1", "size": 24}),
                        json.dumps({"l": 2, "i": 0, "text": "L2 root summary covering 0..3", "size": 29}),
                    ]
                )
                + "\n",
                encoding="utf-8",
            )
            (pando_root / "branches" / "demo-branch" / "branch.json").write_text(
                json.dumps({"path": "demo-branch", "state": "open"}),
                encoding="utf-8",
            )
            (pando_root / "branches" / "demo-branch" / "view.json").write_text(
                json.dumps({"count": 1, "batch": False, "lines": [[0, 0]]}),
                encoding="utf-8",
            )
            (pando_root / "branches" / "demo-branch" / "main" / "2026-11-28.jsonl").write_text(
                json.dumps({"i": 0, "kind": "note", "text": "Branch verbatim entry", "size": 21}) + "\n",
                encoding="utf-8",
            )

            orig_home = ctx.home_dir
            ctx.home_dir = fake_home
            try:
                with urllib.request.urlopen(f"{base}/api/pando/status?store=work", timeout=5.0) as resp:
                    pst = json.loads(resp.read().decode("utf-8"))
                    assert pst["ok"] is True and pst["installed"] is True
                    assert pst["message_count"] == 4
                    bnames = [b["name"] for b in pst["branches"]]
                    assert bnames == ["root", "demo-branch"]

                with urllib.request.urlopen(f"{base}/api/pando/tree?branch=root&store=work", timeout=5.0) as resp:
                    ptree = json.loads(resp.read().decode("utf-8"))
                    assert ptree["ok"] is True and ptree["count"] == 4 and ptree["max_level"] == 2
                    assert len(ptree["frontier"]) == 1 and ptree["frontier"][0]["level"] == 2
                    assert len(ptree["root_nodes"]) == 1 and ptree["root_nodes"][0]["level"] == 2

                # Check L2 -> children includes built L1[0] AND synthesized unbuilt stub L1[1]
                with urllib.request.urlopen(f"{base}/api/pando/node?branch=root&level=2&index=0&store=work", timeout=5.0) as resp:
                    pn2 = json.loads(resp.read().decode("utf-8"))
                    assert pn2["ok"] is True and len(pn2["children"]) == 2
                    assert pn2["children"][0]["built"] is True and pn2["children"][1]["built"] is False

                # Check L0[0] supersedes old line (line_no == 2), has exact leaf + top-down ancestors [L2, L1]
                with urllib.request.urlopen(f"{base}/api/pando/node?branch=root&level=0&index=0&store=work", timeout=5.0) as resp:
                    pn0 = json.loads(resp.read().decode("utf-8"))
                    assert pn0["ok"] is True
                    assert pn0["node"]["text"] == "Fresh L0 summary zero"
                    assert pn0["node"]["line_no"] == 2
                    assert [a["level"] for a in pn0["ancestors"]] == [2, 1]
                    assert pn0["leaf"]["text"] == "Alpha verbatim leaf zero"
                    assert pn0["leaf"]["line_no"] == 1 and pn0["leaf"]["day"] == "2026-11-28"

                with urllib.request.urlopen(f"{base}/api/pando/leaf?branch=root&id=0&store=work", timeout=5.0) as resp:
                    pleaf = json.loads(resp.read().decode("utf-8"))
                    assert pleaf["ok"] is True
                    assert pleaf["leaf"]["text"] == "Alpha verbatim leaf zero"
                    assert pleaf["l0_summary"]["text"] == "Fresh L0 summary zero"
                    assert [a["level"] for a in pleaf["ancestors"]] == [2, 1]

                with urllib.request.urlopen(f"{base}/api/pando/search?branch=root&q=verbatim&limit=10&store=work", timeout=5.0) as resp:
                    psrch = json.loads(resp.read().decode("utf-8"))
                    assert psrch["ok"] is True and len(psrch["results"]) >= 3
                    assert psrch["results"][0]["kind"] == "leaf"

                # Strict branch path traversal must be rejected with HTTP 400
                try:
                    urllib.request.urlopen(f"{base}/api/pando/tree?branch=../etc&store=work", timeout=5.0)
                    print("[self-test FAIL] Pando branch traversal was not rejected!")
                    return 1
                except urllib.error.HTTPError as err:
                    assert err.code == 400, f"expected 400 for branch traversal, got {err.code}"
                print("[self-test OK] /api/pando/{status,tree,node,leaf,search} + branch traversal guard")
            finally:
                ctx.home_dir = orig_home

            # 19. GET /api/leads/stateless + stateless lead chat injection + bin/lead-turn --dry-run
            with urllib.request.urlopen(f"{base}/api/leads/stateless", timeout=30.0) as resp:
                sleads = json.loads(resp.read().decode("utf-8"))
                assert sleads["ok"] is True
                assert sleads["total_leads"] > 0 and sleads["stateless_count"] == sleads["total_leads"], (
                    f"Expected all stateless leads active, got {sleads.get('migrated_ratio')}"
                )
                assert all(ld["mode"] == "stateless" and ld["legacy_pane_parked"] is True for ld in sleads["leads"])
                print(f"[self-test OK] GET /api/leads/stateless -> {sleads['migrated_ratio']} leads stateless")
                sample_lead = sleads["leads"][0]
                sample_id = sample_lead["id"]
                sample_branch = sample_lead.get("pando_branch") or "root"

            lead_chat_req = urllib.request.Request(
                f"{base}/api/chat",
                data=json.dumps(
                    {
                        "target_type": "repo",
                        "lead_id": sample_id,
                        "harness": "auto",
                        "message": "Verify stateless lead rules injection",
                        "dry_run": True,
                        "include_pando_view": False,
                        "request_id": f"selftest-lead-{sample_id}",
                    }
                ).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            with urllib.request.urlopen(lead_chat_req, timeout=5.0) as resp:
                lcres = json.loads(resp.read().decode("utf-8"))
                assert lcres["ok"] is True and lcres["stateless_lead"] is True
                assert lcres["lead_id"] == sample_id and lcres["branch"] == sample_branch
                assert lcres["workspace"]
                assert lcres["receipt"]["lead_rules_bytes"] > 0
                assert lcres["receipt"]["warden_mode"] == "off"
                assert lcres["receipt"]["shell_exec"] is False

            lt_bin = SCRIPT_DIR / "bin" / "lead-turn"
            lt_cli = run_cmd(
                [str(lt_bin), sample_id, "--dry-run", "--no-pando-view", "Selftest lead-turn dry-run"],
                timeout=8.0,
            )
            assert lt_cli["ok"] is True, f"bin/lead-turn --dry-run failed: {lt_cli['stderr']}"
            lt_json = json.loads(lt_cli["stdout"])
            assert lt_json["ok"] is True and lt_json["lead_id"] == sample_id
            assert lt_json["pando_branch"] == sample_branch
            assert lt_json["receipt"]["lead_rules_bytes"] > 0
            assert lt_json["receipt"]["warden_mode"] == "off"
            assert lt_json["receipt"]["shell_exec"] is False
            print("[self-test OK] stateless lead chat injection + bin/lead-turn --dry-run")

            # 20. Async non-aborting chat job queue: 202 submit + byte cap + poll to done + clean subprocess cancel
            assert DEFAULT_TURN_TIMEOUT_SEC >= 600.0, f"Expected >=600s timeout, got {DEFAULT_TURN_TIMEOUT_SEC}"

            # 20a. Async oversized payload MUST be rejected synchronously with HTTP 400
            big_async_req = urllib.request.Request(
                f"{base}/api/chat",
                data=json.dumps({"async": True, "message": "x" * 7200}).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            try:
                urllib.request.urlopen(big_async_req, timeout=5.0)
                print("[self-test FAIL] oversized async /api/chat payload was not rejected!")
                return 1
            except urllib.error.HTTPError as err:
                assert err.code == 400, f"expected 400 for oversized async chat, got {err.code}"

            # 20b. Async job submit -> immediate HTTP 202 -> poll GET /api/chat/job/<id> to done
            ctx.chat_cmd = f"{sys.executable} -c \"import sys, time; time.sleep(0.25); print('async-done:' + sys.argv[-1])\""
            async_req = urllib.request.Request(
                f"{base}/api/chat",
                data=json.dumps(
                    {
                        "async": True,
                        "target_type": "repo",
                        "repo_id": target_repo,
                        "message": "Async job completion contract check",
                        "spoken": False,
                        "request_id": "selftest-async-done",
                    }
                ).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            t_submit = time.monotonic()
            with urllib.request.urlopen(async_req, timeout=5.0) as resp:
                assert resp.status == 202, f"expected HTTP 202, got {resp.status}"
                ares = json.loads(resp.read().decode("utf-8"))
                submit_ms = (time.monotonic() - t_submit) * 1000.0
                assert ares["ok"] is True and ares["status"] == "running" and ares.get("job_id")
                assert submit_ms < 2000.0, f"async submit took too long: {submit_ms:.1f}ms"
                done_job_id = ares["job_id"]

            final_job = None
            poll_deadline = time.monotonic() + 10.0
            while time.monotonic() < poll_deadline:
                with urllib.request.urlopen(f"{base}/api/chat/job/{done_job_id}", timeout=5.0) as resp:
                    jdata = json.loads(resp.read().decode("utf-8"))
                    assert jdata["ok"] is True and jdata["job_id"] == done_job_id
                    if jdata["status"] != "running":
                        final_job = jdata
                        break
                time.sleep(0.08)
            assert final_job is not None and final_job["status"] == "done", f"async job did not finish: {final_job}"
            assert final_job["result"]["ok"] is True
            assert "async-done:Async job completion contract check" in final_job["result"]["reply_text"]

            # 20c. Async job cancellation terminates running subprocess cleanly by PID
            ctx.chat_cmd = f"{sys.executable} -c \"import time; time.sleep(30)\""
            cancel_req = urllib.request.Request(
                f"{base}/api/chat",
                data=json.dumps(
                    {
                        "async": True,
                        "target_type": "repo",
                        "repo_id": target_repo,
                        "message": "Long running task to cancel",
                        "request_id": "selftest-async-cancel",
                    }
                ).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            with urllib.request.urlopen(cancel_req, timeout=5.0) as resp:
                assert resp.status == 202
                cres_async = json.loads(resp.read().decode("utf-8"))
                cancel_job_id = cres_async["job_id"]

            # Wait briefly for subprocess PID to spawn before cancelling
            wait_pid_deadline = time.monotonic() + 4.0
            while time.monotonic() < wait_pid_deadline:
                with urllib.request.urlopen(f"{base}/api/chat/job/{cancel_job_id}", timeout=5.0) as resp:
                    jchk = json.loads(resp.read().decode("utf-8"))
                    if jchk.get("pid"):
                        break
                time.sleep(0.05)

            do_cancel = urllib.request.Request(
                f"{base}/api/chat/job/{cancel_job_id}/cancel",
                data=b"{}",
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            with urllib.request.urlopen(do_cancel, timeout=5.0) as resp:
                assert resp.status == 200
                can_res = json.loads(resp.read().decode("utf-8"))
                assert can_res["ok"] is True and can_res["status"] == "cancelled" and can_res["cancelled"] is True
            with urllib.request.urlopen(f"{base}/api/chat/job/{cancel_job_id}", timeout=5.0) as resp:
                after_can = json.loads(resp.read().decode("utf-8"))
                assert after_can["status"] == "cancelled"
            ctx.chat_cmd = None
            print(
                f"[self-test OK] Async /api/chat 202 + poll + cancel (submit={submit_ms:.0f}ms, timeout={DEFAULT_TURN_TIMEOUT_SEC:.0f}s)"
            )

            # 21. v8.7 Concurrent Non-Blocking Streaming (3 concurrent HTTP 202 + SSE delta/done + agy stream-json parser)
            stream_script = (
                "import sys, time; msg = sys.argv[-1]; "
                "print('### Streamed ' + msg, flush=True); time.sleep(0.08); "
                "print('- first token chunk', flush=True); time.sleep(0.08); "
                "print('- final token chunk', flush=True)"
            )
            ctx.chat_cmd = f'{sys.executable} -c "{stream_script}"'
            t_burst = time.monotonic()
            burst_job_ids: list[str] = []
            for idx in range(1, 4):
                breq = urllib.request.Request(
                    f"{base}/api/chat",
                    data=json.dumps(
                        {
                            "async": True,
                            "target_type": "repo",
                            "repo_id": target_repo,
                            "message": f"Concurrent burst #{idx}",
                            "spoken": False,
                            "request_id": f"selftest-concurrent-{idx}",
                        }
                    ).encode("utf-8"),
                    headers={"Content-Type": "application/json"},
                    method="POST",
                )
                with urllib.request.urlopen(breq, timeout=5.0) as resp:
                    assert resp.status == 202, f"burst #{idx} expected HTTP 202, got {resp.status}"
                    bres = json.loads(resp.read().decode("utf-8"))
                    assert bres["ok"] is True and bres["status"] == "running" and bres.get("job_id")
                    burst_job_ids.append(bres["job_id"])
            burst_ms = (time.monotonic() - t_burst) * 1000.0
            assert len(set(burst_job_ids)) == 3, "Expected 3 distinct concurrent job IDs"
            assert burst_ms < 2500.0, f"3 concurrent submits blocked too long: {burst_ms:.1f}ms"

            # Stream SSE concurrently from all 3 jobs and verify delta -> done events!
            def _consume_sse(jid: str) -> dict[str, Any]:
                events: list[tuple[str, dict[str, Any]]] = []
                with urllib.request.urlopen(f"{base}/api/chat/job/{jid}/stream", timeout=15.0) as resp:
                    assert resp.status == 200
                    assert "text/event-stream" in (resp.headers.get("Content-Type") or "")
                    assert "no-cache" in (resp.headers.get("Cache-Control") or "")
                    assert resp.headers.get("X-Accel-Buffering") == "no"
                    cur_event = ""
                    cur_data: list[str] = []
                    for raw_b in resp:
                        line = raw_b.decode("utf-8", errors="replace").rstrip("\r\n")
                        if not line:
                            if cur_event and cur_data:
                                events.append((cur_event, json.loads("\n".join(cur_data))))
                            cur_event = ""
                            cur_data = []
                            continue
                        if line.startswith(":"):
                            continue
                        if line.startswith("event:"):
                            cur_event = line.split(":", 1)[1].strip()
                        elif line.startswith("data:"):
                            cur_data.append(line.split(":", 1)[1].strip())
                    if cur_event and cur_data:
                        events.append((cur_event, json.loads("\n".join(cur_data))))
                return {"job_id": jid, "events": events}

            import concurrent.futures as _cf

            with _cf.ThreadPoolExecutor(max_workers=3) as sse_pool:
                sse_results = list(sse_pool.map(_consume_sse, burst_job_ids))

            for idx, sres in enumerate(sse_results, start=1):
                evs = sres["events"]
                delta_evs = [d for ev, d in evs if ev == "delta"]
                done_evs = [d for ev, d in evs if ev == "done"]
                assert len(delta_evs) >= 2, f"Expected >=2 delta events for burst #{idx}, got {len(delta_evs)}"
                assert len(done_evs) == 1, f"Expected 1 done event for burst #{idx}, got {len(done_evs)}"
                done_snap = done_evs[0]
                assert done_snap["status"] == "done"
                assert f"### Streamed Concurrent burst #{idx}" in done_snap["result"]["reply_text"]
                assert "- final token chunk" in done_snap["result"]["reply_text"]
                assert "partial_text" in done_snap and "status_line" in done_snap

            # Verify polling GET /api/chat/job/<id> also exposes partial_text + status_line
            with urllib.request.urlopen(f"{base}/api/chat/job/{burst_job_ids[0]}", timeout=5.0) as resp:
                polled = json.loads(resp.read().decode("utf-8"))
                assert polled["ok"] is True and polled["status"] == "done"
                assert "### Streamed Concurrent burst #1" in polled.get("partial_text", "")
                assert polled.get("status_line") == "Completed"
            ctx.chat_cmd = None

            # Unit test `agy --output-format stream-json` NDJSON parser against real captured format
            agy_sample_lines = [
                "warning: --mode auto is not available in this session, using default",
                json.dumps(
                    {
                        "event": "step_update",
                        "step_update": {
                            "step_index": 0,
                            "state": "ACTIVE",
                            "step_type": "tool_call",
                            "text_delta": "",
                        },
                    }
                ),
                json.dumps(
                    {
                        "event": "step_update",
                        "step_update": {
                            "step_index": 1,
                            "state": "ACTIVE",
                            "step_type": "agent_response",
                            "text_delta": "Hello ",
                        },
                    }
                ),
                json.dumps(
                    {
                        "event": "step_update",
                        "step_update": {
                            "step_index": 1,
                            "state": "DONE",
                            "step_type": "agent_response",
                            "text_delta": "**Canopy**!",
                        },
                    }
                ),
                json.dumps(
                    {
                        "event": "result",
                        "result": {
                            "status": "SUCCESS",
                            "response": "Hello **Canopy**!\n\n- Streaming ready",
                            "num_turns": 1,
                            "usage": {"input_tokens": 42, "output_tokens": 12},
                        },
                    }
                ),
            ]
            seen_deltas: list[str] = []
            seen_statuses: list[str] = []
            agy_p = AgyStreamParser()
            for raw_ln in agy_sample_lines:
                agy_p.feed_line(raw_ln, on_delta=seen_deltas.append, on_status=seen_statuses.append)
            assert agy_p.ignored_lines == 1, f"Expected 1 ignored warning line, got {agy_p.ignored_lines}"
            assert seen_deltas == ["Hello ", "**Canopy**!"], f"Unexpected agy deltas: {seen_deltas}"
            assert seen_statuses == ["Running tool_call..."], f"Unexpected agy statuses: {seen_statuses}"
            assert agy_p.final_text() == "Hello **Canopy**!\n\n- Streaming ready"
            assert agy_p.num_turns == 1 and agy_p.usage.get("output_tokens") == 12
            print(
                f"[self-test OK] 3 concurrent async 202 ({burst_ms:.0f}ms) + SSE delta/done + agy stream-json parser"
            )

            # 22. v8.8 100x Load Speed + Markdown Speech Scrubbing + Built-in Kokoro TTS Contract
            # 22a. strip_markdown_for_speech unit tests: ZERO '#', '*', '`', '|', or raw URLs reach TTS!
            md_samples = [
                "### Canopy Status Report\n\nHere is **bold clarity**, *warm cadence*, _italic_, ~~old~~, and `stream-json`.",
                "- First bullet item\n* Second bullet item\n1. Numbered step with [Canopy Docs](https://docs.example.com/guide)",
                "Visit https://www.example.com/some/deep/path?x=1 and http://canopy.local:8096/world for details.",
                "```python\ndef secret_code():\n    return {'a': 1, 'b': [2, 3]}\n```\n| Col A | Col B |\n|---|---|\n| 1 | 2 |",
                "Issue #42 fixed!! Wait... really?? {\"ok\": true}",
            ]
            for sample in md_samples:
                spoken_out = strip_markdown_for_speech(sample)
                assert spoken_out, f"Expected non-empty spoken text for: {sample}"
                for forbidden in ("#", "*", "`", "|", "http://", "https://"):
                    assert forbidden not in spoken_out, (
                        f"Forbidden token {forbidden!r} leaked into spoken TTS: {spoken_out!r}"
                    )
            assert "Code snippet shown on screen." in strip_markdown_for_speech(md_samples[3])
            assert "Canopy Status Report." in strip_markdown_for_speech(md_samples[0])
            assert "example dot com" in strip_markdown_for_speech(md_samples[2])
            assert "Canopy Docs" in strip_markdown_for_speech(md_samples[1])
            assert "number 42" in strip_markdown_for_speech(md_samples[4])
            print("[self-test OK] strip_markdown_for_speech unit tests (zero #, *, `, |, or raw URLs)")

            # 22b. Gzip HTTP compression + ETag + 304 Not Modified + Cache-Control + <10ms cached /api/world
            gz_world_req = urllib.request.Request(f"{base}/api/world", headers={"Accept-Encoding": "gzip"})
            t_cw0 = time.perf_counter()
            with urllib.request.urlopen(gz_world_req, timeout=5.0) as resp:
                assert resp.headers.get("Content-Encoding") == "gzip", "Expected gzip on /api/world"
                gz_world_bytes = resp.read()
            cached_world_ms = (time.perf_counter() - t_cw0) * 1000.0
            decompressed_w = json.loads(gzip.decompress(gz_world_bytes).decode("utf-8"))
            assert len(decompressed_w.get("entries", [])) == len(entries)
            assert cached_world_ms < 25.0, f"Cached /api/world too slow: {cached_world_ms:.2f}ms"

            gz_html_req = urllib.request.Request(f"{base}/", headers={"Accept-Encoding": "gzip"})
            with urllib.request.urlopen(gz_html_req, timeout=5.0) as resp:
                assert resp.headers.get("Content-Encoding") == "gzip", "Expected gzip on index.html"
                html_etag = resp.headers.get("ETag")
                assert html_etag, "Expected ETag on static asset"
                assert "Canopy" in gzip.decompress(resp.read()).decode("utf-8")

            not_mod_req = urllib.request.Request(f"{base}/", headers={"If-None-Match": html_etag})
            try:
                urllib.request.urlopen(not_mod_req, timeout=5.0)
                print("[self-test FAIL] Expected HTTP 304 for matching ETag")
                return 1
            except urllib.error.HTTPError as err:
                assert err.code == 304, f"Expected 304, got {err.code}"

            with urllib.request.urlopen(f"{base}/sample.webp", timeout=5.0) as resp:
                assert resp.headers.get("Content-Type") == "image/webp"
                assert "max-age=3600" in (resp.headers.get("Cache-Control") or "")
                assert resp.headers.get("ETag")

            # Verify real web_dir WebP assets exist alongside PNGs and shrink transfer size >= 3x
            real_sprites_dir = web_dir / "assets" / "sprites"
            if real_sprites_dir.is_dir():
                png_list = sorted(real_sprites_dir.glob("b*.png"))
                assert len(png_list) >= 14, f"Expected >=14 Villa sprites, got {len(png_list)}"
                png_tot = 0
                webp_tot = 0
                for pp in png_list:
                    wp = pp.with_suffix(".webp")
                    assert wp.is_file(), f"Missing WebP sprite: {wp}"
                    png_tot += pp.stat().st_size
                    webp_tot += wp.stat().st_size
                assert webp_tot * 3 < png_tot, f"WebP compression ratio too weak: {png_tot} -> {webp_tot}"
            print(
                f"[self-test OK] gzip + ETag/304 + Cache-Control + cached /api/world ({cached_world_ms:.2f}ms) + WebP sprites"
            )

            # 22c. /api/voice/tts offline 503 + enabled kokoro-82m-builtin status + audio/wav contract
            tts_off_req = urllib.request.Request(
                f"{base}/api/voice/tts",
                data=json.dumps({"text": "### Hello **world**", "voice": "af_heart", "speed": 1.05}).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            try:
                urllib.request.urlopen(tts_off_req, timeout=5.0)
                print("[self-test FAIL] /api/voice/tts should return 503 when local TTS is disabled")
                return 1
            except urllib.error.HTTPError as err:
                assert err.code == 503, f"expected 503 when local TTS disabled, got {err.code}"
                ep = json.loads(err.read().decode("utf-8"))
                assert ep.get("browser_fallback") is True

            # Verify empty/symbol-only text returns 400
            tts_empty_req = urllib.request.Request(
                f"{base}/api/voice/tts",
                data=json.dumps({"text": "### *** ``` ```"}).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            # Note: fenced block produces "Code snippet shown on screen.", whereas bare symbols become empty -> 400
            tts_sym_req = urllib.request.Request(
                f"{base}/api/voice/tts",
                data=json.dumps({"text": "### *** |||"}).encode("utf-8"),
                headers={"Content-Type": "application/json"},
                method="POST",
            )
            try:
                urllib.request.urlopen(tts_sym_req, timeout=5.0)
                print("[self-test FAIL] symbol-only /api/voice/tts should return 400")
                return 1
            except urllib.error.HTTPError as err:
                assert err.code == 400, f"expected 400 for symbol-only TTS text, got {err.code}"

            # Enable built-in local Kokoro status + contract check with deterministic WAV synthesizer
            orig_local_tts = ctx.local_tts
            seen_tts_calls: list[tuple[str, str, float]] = []

            class _StubLocalKokoro:
                def available(self) -> bool:
                    return True

                def is_running(self) -> bool:
                    return True

                def status(self) -> dict[str, Any]:
                    return {
                        "available": True,
                        "engine": "kokoro-82m-builtin",
                        "warmed": True,
                        "device": "cuda",
                    }

                def synthesize(self, text: str, *, voice: str = "af_heart", speed: float = 1.05) -> tuple[bytes, dict[str, Any]]:
                    seen_tts_calls.append((text, voice, float(speed)))
                    wav_stub = b"RIFF$\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\xc0]\x00\x00\x80\xbb\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00"
                    return wav_stub, {
                        "ok": True,
                        "engine": "kokoro-82m-builtin",
                        "voice": voice,
                        "speed": speed,
                        "device": "cuda",
                        "synth_ms": 180.0,
                    }

                def shutdown(self) -> None:
                    return

            ctx.enable_local_tts = True
            ctx.local_tts = _StubLocalKokoro()  # type: ignore[assignment]
            try:
                with urllib.request.urlopen(f"{base}/api/voice/status", timeout=5.0) as resp:
                    vs_on = json.loads(resp.read().decode("utf-8"))
                    assert vs_on["tts_local"] is True
                    assert vs_on["tts_engine"] == "kokoro-82m-builtin"
                    assert vs_on["tts_endpoint"] == "/api/voice/tts"

                tts_ok_req = urllib.request.Request(
                    f"{base}/api/voice/tts",
                    data=json.dumps(
                        {
                            "text": "### Update\n\nCheck **Canopy** at https://example.com/status and `git status`.",
                            "voice": "am_michael",
                            "speed": 1.25,
                        }
                    ).encode("utf-8"),
                    headers={"Content-Type": "application/json"},
                    method="POST",
                )
                with urllib.request.urlopen(tts_ok_req, timeout=5.0) as resp:
                    assert resp.status == 200
                    assert resp.headers.get("Content-Type") == "audio/wav"
                    assert resp.headers.get("X-Canopy-TTS-Engine") == "kokoro-82m-builtin"
                    wav_out = resp.read()
                    assert wav_out.startswith(b"RIFF") and b"WAVE" in wav_out[:16]

                assert len(seen_tts_calls) == 1
                spoken_sent, used_voice, used_speed = seen_tts_calls[0]
                assert used_voice == "am_michael" and abs(used_speed - 1.25) < 0.01
                for bad_tok in ("#", "*", "`", "https://"):
                    assert bad_tok not in spoken_sent, f"Bad token {bad_tok!r} reached TTS worker: {spoken_sent!r}"
                assert "example dot com" in spoken_sent
                print("[self-test OK] GET /api/voice/status (kokoro-82m-builtin) + POST /api/voice/tts (audio/wav + scrubbed)")
            finally:
                ctx.local_tts = orig_local_tts
                ctx.enable_local_tts = False

        finally:
            server.shutdown()
            server.server_close()

    print(f"[self-test PASS] All Canopy Pristine v{CANOPY_VERSION} daemon checks passed with zero real-store mutations.")
    return 0


def main() -> int:
    default_root = Path.cwd()
    parser = argparse.ArgumentParser(description="Canopy Pristine v8.5 Local Daemon.")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8096)
    parser.add_argument("--root", default=str(default_root), help="Workspace folder to scan (any plain folder works)")
    parser.add_argument("--state-dir", default=None, help="Directory for atomic focus.json and chat_history.jsonl")
    parser.add_argument("--web-dir", default=str(DEFAULT_WEB_DIR), help="Static PWA directory")
    parser.add_argument("--steward-state-dir", default=None, help="Optional Steward state dir override")
    parser.add_argument("--voice-url", default=os.environ.get("CANOPY_VOICE_URL", DEFAULT_VOICE_URL), help="Local daisugi voice server URL")
    parser.add_argument("--kokoro-url", default=os.environ.get("CANOPY_KOKORO_URL", DEFAULT_KOKORO_URL), help="Optional local Kokoro TTS URL")
    parser.add_argument("--voice-token", default=None, help="Optional bearer token for local daisugi voice server")
    parser.add_argument("--chat-cmd", default=None, help="Optional argv-only command for live /api/chat forwarding (shell=False)")
    parser.add_argument(
        "--default-harness",
        default=os.environ.get("CANOPY_DEFAULT_HARNESS", "auto"),
        help="Default /api/chat harness: auto (the first installed) | claude | codex | pi | omp | opencode | steward",
    )
    parser.add_argument(
        "--warden",
        choices=("audit", "enforce", "off"),
        default=os.environ.get("CANOPY_WARDEN", DEFAULT_WARDEN_MODE),
        help="Default Warden mode for stateless harness turns: audit (default) | enforce | off",
    )
    parser.add_argument("--token", default=os.environ.get("CANOPY_TOKEN"), help="Bearer token for /api/* and /ws/* (auto-generated and required on non-loopback hosts)")
    parser.add_argument("--allow-origin", action="append", default=[], help="Additional allowed CORS origin (loopback origins are always allowed; wildcard * is disabled)")
    parser.add_argument("--dry-run", "--sandbox", dest="dry_run", action="store_true", help="Run in zero-API-cost simulated sandbox mode with seeded Kyoto workshop stream, swarm, and multimodal responses")
    parser.add_argument("--live-agy", action="store_true", help="Enable live Antigravity ConversationService / agy forwarding when ANTIGRAVITY_LS_ADDRESS is present")
    parser.add_argument("--warm-tts", action="store_true", help="Pre-warm built-in local Kokoro-82M TTS worker on startup")
    parser.add_argument("--verify-harnesses", action="store_true", help="Verify real installed harness binaries (--help) against build_harness_argv flag contracts and exit")
    parser.add_argument("--self-test", action="store_true", help="Run read-only self-test and exit")
    parser.add_argument(
        "--export-snapshot",
        nargs="?",
        const=str(DEFAULT_SNAPSHOT_PATH),
        default=None,
        help="Export static preview demo-snapshot.json and exit",
    )
    args = parser.parse_args()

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

    if args.self_test:
        return run_self_test(root_path, web_path)

    allow_live_ls = bool(args.live_agy or os.environ.get("ANTIGRAVITY_LS_ADDRESS"))
    is_loopback = _is_loopback_host(args.host)
    api_token = (args.token or "").strip() or None
    require_auth = bool(api_token) or (not is_loopback)
    if require_auth and not api_token:
        api_token = secrets.token_urlsafe(24)
        print("Notice: non-loopback bind requires bearer auth; generated ephemeral CANOPY_TOKEN for this session.")

    ctx = CanopyDaemonContext(
        root_dir=root_path,
        web_dir=web_path,
        state_dir=Path(args.state_dir).expanduser() if args.state_dir else None,
        steward_state_dir=Path(args.steward_state_dir).expanduser() if args.steward_state_dir else None,
        base_url=f"http://{args.host}:{args.port}",
        voice_url=args.voice_url,
        kokoro_url=args.kokoro_url,
        voice_token=args.voice_token,
        chat_cmd=args.chat_cmd,
        default_harness=args.default_harness,
        warden_mode=args.warden,
        allow_live_ls=allow_live_ls,
        dry_run=bool(args.dry_run),
        api_token=api_token,
        require_auth=require_auth,
        allowed_origins=list(args.allow_origin or []),
    )
    if not args.dry_run:
        ctx.start_background_warmer(interval_sec=20.0, seed_fast=True)
    if args.warm_tts:
        ctx.local_tts.warm_async()
    server = CanopyThreadingHTTPServer((args.host, args.port), make_handler_class(ctx))
    mode_tag = "sandbox (--dry-run)" if args.dry_run else "live"
    print(f"Canopy daemon ({mode_tag}) listening on http://{args.host}:{args.port}/")
    print(f"Workspace root: {ctx.root_dir}")
    print(f"Static PWA dir: {ctx.web_dir}")
    print(f"Focus state:    {ctx.focus_store.focus_path}")
    print(f"Chat history:   {ctx.chat_history.history_path}")
    print(f"Harness/Warden: default={ctx.default_harness}, warden={ctx.warden_mode}")
    print(f"Local TTS:      {'kokoro-82m-builtin' if ctx.local_tts.available() else 'browser-fallback'} (warm_on_boot={bool(args.warm_tts)})")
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
