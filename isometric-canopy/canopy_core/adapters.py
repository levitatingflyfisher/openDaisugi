"""
Level 1-4 Read-Only Auto-Discovery & Stateless Action Adapters for Canopy Pristine v5.0.

Guarantees:
  - Strictly read-only against ALL harness stores:
      * SQLite DBs opened exclusively via URI `?mode=ro&immutable=1` (zero locks, zero WAL writes).
      * Transcript/JSONL files read with bounded head+tail byte caps (never OOM on 50MB logs).
  - Supports ALL 7 harnesses (`agy`, `omp`, `pi`, `claude`, `codex`, `opencode`, `tmux`) plus `coppice`.
  - Optional L2 (`daisugi warden`), L3 (`daisugi pando`), and L4 (`daisugi steward`) degrade
    gracefully when absent, with argv-only execution (`shell=False`) and `< 7168` byte caps.
"""

from __future__ import annotations

import concurrent.futures
import datetime as dt
import json
import os
import re
import shutil
import sqlite3
import threading
import time
import urllib.parse
import uuid
from pathlib import Path
from typing import Any

from .hygiene import (
    HARD_STEWARD_CAP_BYTES,
    MAX_SEND_BYTES,
    parse_json_safe,
    run_cmd,
    scrub_text,
    utc_now_iso,
)

HARNESS_NAMES = ("agy", "omp", "pi", "claude", "codex", "opencode", "tmux", "coppice")
_MAX_HEAD_BYTES = 32768
_MAX_TAIL_BYTES = 16384


def _which(binary: str, env: dict[str, str] | None = None) -> str | None:
    path_str = env.get("PATH") if env is not None else os.environ.get("PATH")
    found = shutil.which(binary, path=path_str)
    if found:
        return found
    # Only fall back to ~/.local/bin when no custom restricted env PATH was passed.
    if env is None:
        cand = Path.home() / ".local" / "bin" / binary
        if cand.is_file() and os.access(cand, os.X_OK):
            return str(cand)
    return None


def _mtime_iso(path: Path) -> str:
    try:
        ts = path.stat().st_mtime
        return dt.datetime.fromtimestamp(ts, tz=dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    except OSError:
        return utc_now_iso()


def _epoch_to_iso(val: Any) -> str:
    if val is None:
        return ""
    if isinstance(val, str):
        s = val.strip()
        if not s:
            return ""
        if re.match(r"^\d{4}-\d{2}-\d{2}T", s):
            return s
        try:
            num = float(s)
        except ValueError:
            return s
    elif isinstance(val, (int, float)):
        num = float(val)
    else:
        return ""
    # Handle millisecond timestamps (> year 3000 in seconds).
    if num > 10_000_000_000:
        num = num / 1000.0
    if num <= 0:
        return ""
    try:
        return dt.datetime.fromtimestamp(num, tz=dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    except (OverflowError, OSError, ValueError):
        return ""


def _read_head_tail(
    path: Path, head_bytes: int = _MAX_HEAD_BYTES, tail_bytes: int = _MAX_TAIL_BYTES
) -> tuple[str, str]:
    """
    Bounded read of the beginning and end of a file.
    Prevents OOM or stalls on 50 MB+ transcript files or single giant lines.
    """
    try:
        size = path.stat().st_size
        with path.open("rb") as fh:
            head_raw = fh.read(head_bytes)
            tail_raw = b""
            if size > head_bytes:
                seek_pos = max(head_bytes, size - tail_bytes)
                fh.seek(seek_pos)
                tail_raw = fh.read(tail_bytes)
        return (
            head_raw.decode("utf-8", errors="replace"),
            tail_raw.decode("utf-8", errors="replace"),
        )
    except OSError:
        return "", ""


def _open_sqlite_readonly(db_path: Path) -> sqlite3.Connection | None:
    """
    Open SQLite database strictly read-only with `immutable=1` so we NEVER
    create -wal/-shm files, NEVER acquire write locks, and NEVER mutate state.
    """
    if not db_path.is_file():
        return None
    try:
        encoded = urllib.parse.quote(str(db_path), safe="/:")
        uri = f"file:{encoded}?mode=ro&immutable=1"
        conn = sqlite3.connect(uri, uri=True, timeout=0.5)
        conn.text_factory = lambda raw: (
            raw.decode("utf-8", errors="replace")
            if isinstance(raw, (bytes, bytearray))
            else str(raw)
        )
        conn.row_factory = sqlite3.Row
        return conn
    except (sqlite3.Error, OSError):
        return None


def _decode_encoded_dir_path(encoded_name: str, known_paths: list[str] | None = None) -> str:
    """
    Decode harness-encoded folder names like:
      - Claude: `-home-user-code-my-web-app`
      - Pi/OMP: `--home-user-Work--`
    Uses known workspace paths first, then filesystem-aware prefix matching so
    hyphens inside directory names are preserved accurately.
    """
    raw = encoded_name.strip()
    if raw.startswith("--") and raw.endswith("--") and len(raw) > 4:
        raw = raw[2:-2]
    elif raw.startswith("-"):
        raw = raw[1:]
    if not raw:
        return ""

    # 1. Exact normalized match against known repo paths.
    if known_paths:
        target_norm = re.sub(r"[^A-Za-z0-9]+", "-", raw).strip("-").lower()
        for kp in known_paths:
            kp_norm = re.sub(r"[^A-Za-z0-9]+", "-", kp.lstrip("/")).strip("-").lower()
            if kp_norm == target_norm:
                return kp

    # 2. Filesystem-aware greedy reconstruction from `/`.
    parts = [p for p in raw.split("-") if p]
    if not parts:
        return ""
    cur = Path("/")
    idx = 0
    while idx < len(parts):
        matched = False
        # Try longest hyphenated segment first (handles `my-web-app`, `isometric-canopy`).
        max_span = min(len(parts) - idx, 8)
        for span in range(max_span, 0, -1):
            seg = "-".join(parts[idx : idx + span])
            cand = cur / seg
            if cand.exists():
                cur = cand
                idx += span
                matched = True
                break
            # Also try dot-prefixed hidden dir (e.g. `.local`).
            if span == 1:
                dot_cand = cur / f".{seg}"
                if dot_cand.exists():
                    cur = dot_cand
                    idx += 1
                    matched = True
                    break
        if not matched:
            cur = cur / parts[idx]
            idx += 1
    return str(cur)


def _clean_snippet(text: str, max_len: int = 180) -> str:
    if not text:
        return ""
    # Strip XML wrapper tags common in Antigravity prompts.
    cleaned = re.sub(r"</?(?:USER_REQUEST|SYSTEM_MESSAGE|ADDITIONAL_METADATA)[^>]*>", " ", text)
    cleaned = re.sub(r"\s+", " ", cleaned).strip()
    cleaned = scrub_text(cleaned)
    if len(cleaned) > max_len:
        return cleaned[: max_len - 3].rstrip() + "..."
    return cleaned


def _extract_workspace_path_from_text(text: str, known_paths: list[str]) -> str:
    """Match the most specific repo/workspace path mentioned inside a transcript snippet."""
    if not text:
        return ""
    # Prefer longest known repo path match first.
    for kp in sorted(known_paths, key=len, reverse=True):
        if kp and kp in text:
            return kp
    # Fallback regex for Unix paths under /home/ or /Users/ or /workspace/ or /tmp/.
    m = re.search(
        r"(/(?:home|Users|workspace|mnt|srv)/[A-Za-z0-9._/@+-]+(?:/[A-Za-z0-9._/@+-]+){1,4})", text
    )
    if m:
        return m.group(1).rstrip(".,:;)'\"")
    return ""


def _build_session_record(
    *,
    harness: str,
    session_id: str,
    title: str,
    preview: str,
    repo_path: str,
    updated_at: str,
    resume_command: str,
    resume_uri: str = "",
    source_path: str = "",
    extra: dict[str, Any] | None = None,
) -> dict[str, Any]:
    rec: dict[str, Any] = {
        "harness": harness,
        "session_id": str(session_id)[:256],
        "title": _clean_snippet(title or session_id, 100),
        "preview": _clean_snippet(preview, 220),
        "repo_path": str(repo_path or ""),
        "repo_id": "",
        "repo_name": "",
        "updated_at": updated_at or "",
        "resume_command": resume_command,
        "resume_uri": resume_uri,
        "source_path": source_path,
        "readonly": True,
    }
    if extra:
        rec["meta"] = extra
    return rec


def discover_agy_sessions(
    *,
    home_dir: Path | None = None,
    known_paths: list[str] | None = None,
    limit: int = 40,
) -> list[dict[str, Any]]:
    """
    Read-only Antigravity CLI (`agy`) discovery scanning `~/.gemini/antigravity-cli/brain/*`.
    Caps reads per transcript file to avoid loading multi-MB logs.
    """
    base_home = home_dir if home_dir is not None else Path.home()
    brain_root = base_home / ".gemini" / "antigravity-cli" / "brain"
    if not brain_root.is_dir():
        return []

    kpaths = known_paths or []
    try:
        dirs = [p for p in brain_root.iterdir() if p.is_dir() and not p.name.startswith(".")]
    except OSError:
        return []

    def _safe_mtime(p: Path) -> float:
        try:
            tr = p / ".system_generated" / "logs" / "transcript.jsonl"
            if tr.is_file():
                return tr.stat().st_mtime
            return p.stat().st_mtime
        except OSError:
            return 0.0

    dirs.sort(key=_safe_mtime, reverse=True)
    sessions: list[dict[str, Any]] = []

    for convo_dir in dirs[:limit]:
        convo_id = convo_dir.name
        transcript = convo_dir / ".system_generated" / "logs" / "transcript.jsonl"
        if not transcript.is_file():
            alt = convo_dir / ".system_generated" / "logs" / "transcript_full.jsonl"
            transcript = alt if alt.is_file() else transcript

        title = ""
        preview = ""
        repo_path = ""
        updated_at = _mtime_iso(transcript if transcript.is_file() else convo_dir)
        model = ""

        # Check optional metadata.json if present.
        meta_file = convo_dir / "metadata.json"
        if meta_file.is_file():
            head_meta, _ = _read_head_tail(meta_file, 8192, 0)
            mdata, _ = parse_json_safe(head_meta)
            if isinstance(mdata, dict):
                title = str(mdata.get("title") or mdata.get("summary") or "")
                repo_path = str(mdata.get("workspace") or mdata.get("cwd") or "")
                if mdata.get("updated_at"):
                    updated_at = _epoch_to_iso(mdata.get("updated_at")) or updated_at

        if transcript.is_file():
            head_txt, tail_txt = _read_head_tail(transcript)
            head_lines = [ln for ln in head_txt.splitlines() if ln.strip()]
            for ln in head_lines[:15]:
                if len(ln) > 20000:
                    ln = ln[:20000]
                obj, _ = parse_json_safe(ln)
                if not isinstance(obj, dict):
                    continue
                if obj.get("model") and not model:
                    model = str(obj.get("model"))
                if obj.get("type") == "USER_INPUT" or obj.get("source") == "USER_EXPLICIT":
                    content = str(obj.get("content") or "")
                    if content:
                        if not title:
                            # First meaningful line after stripping tags.
                            first_line = _clean_snippet(content, 96)
                            title = first_line
                        if not preview:
                            preview = _clean_snippet(content, 200)
                        if not repo_path:
                            repo_path = _extract_workspace_path_from_text(content, kpaths)
                    if obj.get("created_at") and not updated_at:
                        updated_at = str(obj.get("created_at"))
            # Check tail for freshest timestamp & workspace path hint.
            tail_lines = [ln for ln in tail_txt.splitlines() if ln.strip()]
            for ln in reversed(tail_lines[-10:]):
                if len(ln) > 20000:
                    continue
                obj, _ = parse_json_safe(ln)
                if isinstance(obj, dict):
                    ts = obj.get("created_at") or obj.get("timestamp")
                    if ts:
                        updated_at = str(ts)
                        break
            if not repo_path:
                repo_path = _extract_workspace_path_from_text(head_txt + "\n" + tail_txt, kpaths)

        sessions.append(
            _build_session_record(
                harness="agy",
                session_id=convo_id,
                title=title or f"Antigravity {convo_id[:8]}",
                preview=preview or f"Antigravity conversation {convo_id}",
                repo_path=repo_path,
                updated_at=updated_at,
                resume_command=f"agy --resume {convo_id}",
                resume_uri=f"conversation://{convo_id}",
                source_path=str(transcript if transcript.is_file() else convo_dir),
                extra={"model": model} if model else None,
            )
        )

    return sessions


def discover_omp_sessions(
    *,
    home_dir: Path | None = None,
    known_paths: list[str] | None = None,
    limit: int = 40,
) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    """
    Read-only oh-my-pi (`omp`) discovery:
      1. Inspects `~/.omp/agent/agent.db` strictly with `?mode=ro&immutable=1`.
         Supports both real v19.2.1 tables (`model_usage`, `command_usage`,
         `usage_history`, `clients`, `settings`, `model_perf`) and any
         `sessions`/`threads` table if present.
      2. Scans `~/.omp/agent/sessions/` for JSONL session transcripts.
    Returns (sessions, db_diagnostics).
    """
    base_home = home_dir if home_dir is not None else Path.home()
    omp_agent_dir = base_home / ".omp" / "agent"
    db_path = omp_agent_dir / "agent.db"
    sessions_dir = omp_agent_dir / "sessions"
    kpaths = known_paths or []

    sessions: list[dict[str, Any]] = []
    diag: dict[str, Any] = {
        "db_path": str(db_path),
        "db_present": db_path.is_file(),
        "tables": [],
        "sessions_dir_present": sessions_dir.is_dir(),
        "readonly_immutable": True,
    }

    # 1. Read-only SQLite inspection of agent.db.
    conn = _open_sqlite_readonly(db_path)
    if conn is not None:
        try:
            cur = conn.execute("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name;")
            tables = [str(row[0]) for row in cur.fetchall()]
            diag["tables"] = tables

            # Check for explicit sessions/threads table (e.g., newer omp or synthetic test DB).
            for tbl in ("sessions", "threads", "agent_sessions"):
                if tbl in tables:
                    cols_info = conn.execute(f'PRAGMA table_info("{tbl}")').fetchall()
                    col_names = {str(r[1]) for r in cols_info}
                    id_col = next((c for c in ("id", "session_id", "uuid") if c in col_names), None)
                    cwd_col = next(
                        (
                            c
                            for c in ("cwd", "repo_path", "directory", "workspace", "path")
                            if c in col_names
                        ),
                        None,
                    )
                    title_col = next(
                        (
                            c
                            for c in ("title", "name", "summary", "first_message", "preview")
                            if c in col_names
                        ),
                        None,
                    )
                    ts_col = next(
                        (
                            c
                            for c in ("updated_at", "last_used_at", "created_at", "timestamp")
                            if c in col_names
                        ),
                        None,
                    )
                    if id_col:
                        sel = [id_col]
                        if cwd_col:
                            sel.append(cwd_col)
                        if title_col:
                            sel.append(title_col)
                        if ts_col:
                            sel.append(ts_col)
                        order_clause = f' ORDER BY "{ts_col}" DESC' if ts_col else ""
                        q = f'SELECT {", ".join(f""" "{c}" """.strip() for c in sel)} FROM "{tbl}"{order_clause} LIMIT {int(limit)}'
                        for row in conn.execute(q).fetchall():
                            sid = str(row[id_col] or "").strip()
                            if not sid:
                                continue
                            rpath = str(row[cwd_col] or "") if cwd_col else ""
                            rtitle = (
                                str(row[title_col] or "")
                                if title_col
                                else f"omp session {sid[:10]}"
                            )
                            rts = _epoch_to_iso(row[ts_col]) if ts_col else _mtime_iso(db_path)
                            sessions.append(
                                _build_session_record(
                                    harness="omp",
                                    session_id=sid,
                                    title=rtitle,
                                    preview=f"omp SQLite session ({tbl}) in {rpath or 'workspace'}",
                                    repo_path=rpath,
                                    updated_at=rts,
                                    resume_command=f"omp --resume={sid}",
                                    source_path=str(db_path),
                                    extra={"table": tbl},
                                )
                            )

            # Inspect real omp v19.2.1 tables cleanly for diagnostics/telemetry.
            if "model_usage" in tables:
                rows = conn.execute(
                    "SELECT model_key, last_used_at FROM model_usage ORDER BY last_used_at DESC LIMIT 5"
                ).fetchall()
                diag["recent_models"] = [
                    {"model": str(r[0]), "last_used_at": _epoch_to_iso(r[1])} for r in rows
                ]
            if "command_usage" in tables:
                rows = conn.execute(
                    "SELECT name, count, last_used_at FROM command_usage ORDER BY last_used_at DESC LIMIT 5"
                ).fetchall()
                recent_cmds = []
                for r in rows:
                    try:
                        cnt_val = int(r[1])
                    except (TypeError, ValueError):
                        cnt_val = 0
                    recent_cmds.append(
                        {"name": str(r[0]), "count": cnt_val, "last_used_at": _epoch_to_iso(r[2])}
                    )
                diag["recent_commands"] = recent_cmds
            if "clients" in tables:
                rows = conn.execute(
                    "SELECT install_id, hostname, last_seen FROM clients ORDER BY last_seen DESC LIMIT 3"
                ).fetchall()
                diag["clients"] = [
                    {
                        "install_id": str(r[0]),
                        "hostname": str(r[1] or ""),
                        "last_seen": _epoch_to_iso(r[2]),
                    }
                    for r in rows
                ]
        except (sqlite3.Error, UnicodeDecodeError, ValueError, TypeError, OSError) as exc:
            diag["sqlite_error"] = str(exc)
        finally:
            try:
                conn.close()
            except Exception:
                pass
    elif db_path.is_file():
        diag["sqlite_error"] = "failed to open read-only"

    # 2. File-backed JSONL sessions in ~/.omp/agent/sessions/.
    if sessions_dir.is_dir():
        sessions.extend(
            _scan_pi_style_sessions_dir(
                sessions_dir, harness="omp", known_paths=kpaths, limit=limit
            )
        )

    diag["telemetry_only"] = bool(diag["db_present"] and not sessions and not sessions_dir.is_dir())

    # Deduplicate by session_id while keeping order.
    deduped: list[dict[str, Any]] = []
    seen: set[str] = set()
    for s in sessions:
        key = s["session_id"]
        if key not in seen:
            seen.add(key)
            deduped.append(s)
    return deduped[:limit], diag


def _scan_pi_style_sessions_dir(
    sessions_dir: Path,
    *,
    harness: str,
    known_paths: list[str],
    limit: int = 40,
) -> list[dict[str, Any]]:
    """
    Shared read-only JSONL scanner for both `pi` (`~/.pi/agent/sessions/`)
    and `omp` (`~/.omp/agent/sessions/`). Handles `--encoded-path--/*.jsonl`
    and direct `*.jsonl` files cleanly.
    """
    if not sessions_dir.is_dir():
        return []

    candidates: list[tuple[float, Path, str]] = []
    try:
        for entry in sessions_dir.iterdir():
            if entry.is_file() and entry.suffix in (".jsonl", ".json"):
                try:
                    candidates.append((entry.stat().st_mtime, entry, ""))
                except OSError:
                    pass
            elif entry.is_dir():
                dir_decoded = _decode_encoded_dir_path(entry.name, known_paths)
                try:
                    for child in entry.iterdir():
                        if child.is_file() and child.suffix in (".jsonl", ".json"):
                            try:
                                candidates.append((child.stat().st_mtime, child, dir_decoded))
                            except OSError:
                                pass
                except OSError:
                    continue
    except OSError:
        return []

    candidates.sort(key=lambda item: item[0], reverse=True)
    results: list[dict[str, Any]] = []

    for _mtime, fpath, fallback_cwd in candidates[:limit]:
        head_txt, tail_txt = _read_head_tail(fpath)
        sid = fpath.stem
        cwd = fallback_cwd
        title = ""
        preview = ""
        updated_at = _mtime_iso(fpath)

        for ln in head_txt.splitlines()[:25]:
            if not ln.strip() or len(ln) > 20000:
                continue
            obj, _ = parse_json_safe(ln)
            if not isinstance(obj, dict):
                continue
            if obj.get("id") and obj.get("type") in ("session", "meta", "session_start", None):
                sid = str(obj["id"])
            if obj.get("sessionId"):
                sid = str(obj["sessionId"])
            if obj.get("cwd") and not cwd:
                cwd = str(obj["cwd"])
            if obj.get("title") and not title:
                title = str(obj["title"])
            if obj.get("timestamp"):
                updated_at = _epoch_to_iso(obj["timestamp"]) or updated_at
            # Extract first user message as title/preview.
            msg = obj.get("message") if isinstance(obj.get("message"), dict) else obj
            role = str(msg.get("role") or obj.get("role") or "")
            if role == "user" and not preview:
                content = msg.get("content")
                if isinstance(content, str):
                    preview = content
                elif isinstance(content, list):
                    for part in content:
                        if isinstance(part, dict) and isinstance(part.get("text"), str):
                            preview = part["text"]
                            break
                if preview and not title:
                    title = preview

        for ln in reversed(tail_txt.splitlines()[-10:]):
            if not ln.strip() or len(ln) > 20000:
                continue
            obj, _ = parse_json_safe(ln)
            if isinstance(obj, dict) and obj.get("timestamp"):
                ts = _epoch_to_iso(obj["timestamp"])
                if ts:
                    updated_at = ts
                    break

        resume_cmd = f"pi --session {fpath}" if harness == "pi" else f"omp --restore {fpath}"
        results.append(
            _build_session_record(
                harness=harness,
                session_id=sid,
                title=title or f"{harness} session {sid[:12]}",
                preview=preview or f"{harness} transcript in {cwd or fpath.parent.name}",
                repo_path=cwd,
                updated_at=updated_at,
                resume_command=resume_cmd,
                source_path=str(fpath),
            )
        )
    return results


def discover_pi_sessions(
    *,
    home_dir: Path | None = None,
    known_paths: list[str] | None = None,
    limit: int = 40,
) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    base_home = home_dir if home_dir is not None else Path.home()
    pi_dir = base_home / ".pi" / "agent"
    sessions_dir = pi_dir / "sessions"
    kpaths = known_paths or []

    workspace_dirs: list[str] = []
    if sessions_dir.is_dir():
        try:
            for d in sorted(sessions_dir.iterdir()):
                if d.is_dir():
                    workspace_dirs.append(_decode_encoded_dir_path(d.name, kpaths))
        except OSError:
            pass

    sessions = _scan_pi_style_sessions_dir(
        sessions_dir, harness="pi", known_paths=kpaths, limit=limit
    )
    diag = {
        "sessions_dir": str(sessions_dir),
        "sessions_dir_present": sessions_dir.is_dir(),
        "workspace_dirs": workspace_dirs,
        "session_count": len(sessions),
    }
    return sessions, diag


def discover_claude_sessions(
    *,
    home_dir: Path | None = None,
    known_paths: list[str] | None = None,
    limit: int = 60,
) -> list[dict[str, Any]]:
    """
    Read-only Claude Code discovery scanning `~/.claude/projects/*/*.jsonl`.
    Extracts exact `sessionId`, `cwd`, `customTitle`/`agentName`, and builds `claude --resume <id>`.
    """
    base_home = home_dir if home_dir is not None else Path.home()
    proj_root = base_home / ".claude" / "projects"
    if not proj_root.is_dir():
        return []

    kpaths = known_paths or []
    files: list[tuple[float, Path, str]] = []
    try:
        for proj_dir in proj_root.iterdir():
            if not proj_dir.is_dir():
                continue
            try:
                for child in proj_dir.iterdir():
                    if child.is_file() and child.suffix == ".jsonl":
                        try:
                            files.append((child.stat().st_mtime, child, proj_dir.name))
                        except OSError:
                            continue
            except OSError:
                continue
    except OSError:
        return []

    files.sort(key=lambda item: item[0], reverse=True)
    sessions: list[dict[str, Any]] = []

    for _mtime, fpath, encoded_dir in files[:limit]:
        head_txt, tail_txt = _read_head_tail(fpath, 24576, 12288)
        sid = fpath.stem
        cwd = ""
        title = ""
        preview = ""
        branch = ""
        updated_at = _mtime_iso(fpath)

        for ln in head_txt.splitlines()[:35]:
            if not ln.strip() or len(ln) > 20000:
                continue
            obj, _ = parse_json_safe(ln)
            if not isinstance(obj, dict):
                continue
            if obj.get("sessionId"):
                sid = str(obj["sessionId"])
            if obj.get("cwd") and not cwd:
                cwd = str(obj["cwd"])
            if obj.get("gitBranch") and not branch:
                branch = str(obj["gitBranch"])
            if obj.get("customTitle") and not title:
                title = str(obj["customTitle"])
            elif obj.get("agentName") and not title:
                title = str(obj["agentName"])
            if obj.get("type") == "user" and not preview:
                msg = obj.get("message")
                if isinstance(msg, dict):
                    content = msg.get("content")
                    if isinstance(content, str):
                        preview = content
                    elif isinstance(content, list):
                        for p in content:
                            if isinstance(p, dict) and isinstance(p.get("text"), str):
                                preview = p["text"]
                                break

        for ln in reversed(tail_txt.splitlines()[-10:]):
            if not ln.strip() or len(ln) > 20000:
                continue
            obj, _ = parse_json_safe(ln)
            if isinstance(obj, dict):
                if obj.get("timestamp"):
                    ts = _epoch_to_iso(obj["timestamp"])
                    if ts:
                        updated_at = ts
                        break

        if not cwd:
            cwd = _decode_encoded_dir_path(encoded_dir, kpaths)

        sessions.append(
            _build_session_record(
                harness="claude",
                session_id=sid,
                title=title or preview or f"Claude {sid[:8]}",
                preview=preview or f"Claude Code session in {cwd}",
                repo_path=cwd,
                updated_at=updated_at,
                resume_command=f"claude --resume {sid}",
                source_path=str(fpath),
                extra={"branch": branch} if branch else None,
            )
        )

    return sessions


def discover_codex_sessions(
    *,
    home_dir: Path | None = None,
    limit: int = 40,
) -> list[dict[str, Any]]:
    """Read-only Codex CLI discovery via `~/.codex/state_*.sqlite` (`?mode=ro&immutable=1`)."""
    base_home = home_dir if home_dir is not None else Path.home()
    codex_dir = base_home / ".codex"
    if not codex_dir.is_dir():
        return []

    sessions: list[dict[str, Any]] = []
    db_candidates = sorted(codex_dir.glob("state_*.sqlite"), reverse=True)
    for db_path in db_candidates[:2]:
        conn = _open_sqlite_readonly(db_path)
        if conn is None:
            continue
        try:
            tables = {
                str(r[0])
                for r in conn.execute(
                    "SELECT name FROM sqlite_master WHERE type='table'"
                ).fetchall()
            }
            if "threads" not in tables:
                continue
            cols = {str(r[1]) for r in conn.execute("PRAGMA table_info(threads)").fetchall()}
            if not {"id", "cwd"}.issubset(cols):
                continue
            sel = ["id", "cwd"]
            for opt in (
                "title",
                "preview",
                "first_user_message",
                "git_branch",
                "updated_at",
                "created_at",
                "archived",
            ):
                if opt in cols:
                    sel.append(opt)
            order = "ORDER BY updated_at DESC" if "updated_at" in cols else ""
            q = f"SELECT {', '.join(sel)} FROM threads {order} LIMIT {int(limit)}"
            for row in conn.execute(q).fetchall():
                sid = str(row["id"] or "").strip()
                if not sid:
                    continue
                title = str(row["title"] or "") if "title" in cols else ""
                prev = ""
                if "preview" in cols and row["preview"]:
                    prev = str(row["preview"])
                elif "first_user_message" in cols and row["first_user_message"]:
                    prev = str(row["first_user_message"])
                ts = _epoch_to_iso(row["updated_at"]) if "updated_at" in cols else ""
                sessions.append(
                    _build_session_record(
                        harness="codex",
                        session_id=sid,
                        title=title or prev or f"Codex {sid[:8]}",
                        preview=prev or f"Codex thread in {row['cwd']}",
                        repo_path=str(row["cwd"] or ""),
                        updated_at=ts,
                        resume_command=f"codex resume {sid}",
                        source_path=str(db_path),
                    )
                )
        except (sqlite3.Error, UnicodeDecodeError, ValueError, TypeError, OSError):
            pass
        finally:
            try:
                conn.close()
            except Exception:
                pass
    return sessions[:limit]


def discover_opencode_sessions(
    *,
    home_dir: Path | None = None,
    limit: int = 40,
) -> list[dict[str, Any]]:
    """Read-only OpenCode discovery via `~/.local/share/opencode/opencode.db` (`?mode=ro&immutable=1`)."""
    base_home = home_dir if home_dir is not None else Path.home()
    db_path = base_home / ".local" / "share" / "opencode" / "opencode.db"
    conn = _open_sqlite_readonly(db_path)
    if conn is None:
        return []

    sessions: list[dict[str, Any]] = []
    try:
        tables = {
            str(r[0])
            for r in conn.execute("SELECT name FROM sqlite_master WHERE type='table'").fetchall()
        }
        target_tbl = (
            "session_v2" if "session_v2" in tables else ("session" if "session" in tables else None)
        )
        if not target_tbl:
            return []
        cols = {str(r[1]) for r in conn.execute(f'PRAGMA table_info("{target_tbl}")').fetchall()}
        if "id" not in cols:
            return []
        sel = ["id"]
        for opt in (
            "title",
            "slug",
            "directory",
            "model",
            "agent",
            "time_updated",
            "time_created",
            "tokens_input",
            "tokens_output",
        ):
            if opt in cols:
                sel.append(opt)
        # Use B-tree primary tail (ORDER BY rowid DESC) to avoid full-table scans on large unindexed session_v2 DBs.
        fetch_cap = max(int(limit) * 4, 160)
        q = f'SELECT {", ".join(sel)} FROM "{target_tbl}" ORDER BY rowid DESC LIMIT {fetch_cap}'
        rows = conn.execute(q).fetchall()
        if "time_updated" in cols:
            rows = sorted(rows, key=lambda r: int(r["time_updated"] or 0), reverse=True)
        for row in rows[: int(limit)]:
            sid = str(row["id"] or "").strip()
            if not sid:
                continue
            rdir = str(row["directory"] or "") if "directory" in cols else ""
            title = str(row["title"] or "") if "title" in cols else ""
            slug = str(row["slug"] or "") if "slug" in cols else ""
            ts = _epoch_to_iso(row["time_updated"]) if "time_updated" in cols else ""
            extra_meta: dict[str, Any] = {}
            if "model" in cols and row["model"]:
                extra_meta["model"] = str(row["model"])
            if "tokens_input" in cols or "tokens_output" in cols:
                t_in = int(row["tokens_input"] or 0) if "tokens_input" in cols else 0
                t_out = int(row["tokens_output"] or 0) if "tokens_output" in cols else 0
                if t_in or t_out:
                    extra_meta["tokens_total"] = t_in + t_out
            sessions.append(
                _build_session_record(
                    harness="opencode",
                    session_id=sid,
                    title=title or slug or f"OpenCode {sid[:10]}",
                    preview=f"OpenCode session in {rdir or 'workspace'}",
                    repo_path=rdir,
                    updated_at=ts,
                    resume_command=f"opencode --session {sid}",
                    source_path=str(db_path),
                    extra=extra_meta or None,
                )
            )
    except (sqlite3.Error, UnicodeDecodeError, ValueError, TypeError, OSError):
        pass
    finally:
        try:
            conn.close()
        except Exception:
            pass
    return sessions


def discover_tmux_panes(
    *, env: dict[str, str] | None = None
) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    """Read-only `tmux list-panes` probe with graceful fallback when no server is running."""
    tmux_bin = _which("tmux", env=env)
    if not tmux_bin:
        return [], {"installed": False, "running": False}
    fmt = "#{session_name}\t#{window_index}\t#{pane_index}\t#{pane_id}\t#{pane_current_path}\t#{pane_current_command}\t#{pane_title}"
    res = run_cmd([tmux_bin, "list-panes", "-a", "-F", fmt], timeout=2.0, env=env)
    if not res["ok"]:
        return [], {
            "installed": True,
            "running": False,
            "note": scrub_text(res["stderr"].strip() or "no active tmux server"),
        }
    sessions: list[dict[str, Any]] = []
    now = utc_now_iso()
    for line in res["stdout"].splitlines():
        parts = line.split("\t")
        if len(parts) < 6:
            continue
        sess_name, win_idx, pane_idx, pane_id, cwd, cmd = parts[:6]
        pane_title = parts[6] if len(parts) > 6 else ""
        sessions.append(
            _build_session_record(
                harness="tmux",
                session_id=f"{sess_name}:{win_idx}.{pane_idx}",
                title=f"tmux {sess_name}:{win_idx}.{pane_idx} ({cmd})",
                preview=pane_title or f"Running `{cmd}` in {cwd}",
                repo_path=cwd,
                updated_at=now,
                resume_command=f"tmux attach -t {sess_name}",
                source_path=f"tmux://{pane_id}",
                extra={"pane_id": pane_id, "command": cmd},
            )
        )
    return sessions, {"installed": True, "running": True, "pane_count": len(sessions)}


def discover_coppice_panes(
    *, env: dict[str, str] | None = None
) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    """Read-only `coppice pane list` probe with graceful timeout/fallback."""
    coppice_bin = _which("coppice", env=env)
    if not coppice_bin:
        return [], {"installed": False, "running": False}
    res = run_cmd([coppice_bin, "pane", "list"], timeout=2.5, env=env)
    if not res["ok"]:
        return [], {
            "installed": True,
            "running": False,
            "note": scrub_text(res["stderr"].strip() or "coppice server not running"),
        }
    sessions: list[dict[str, Any]] = []
    now = utc_now_iso()
    for line in res["stdout"].splitlines():
        stripped = line.strip()
        if not stripped or not re.match(r"^w\d+:p\d+\b", stripped):
            continue
        cols = stripped.split()
        if len(cols) < 5:
            continue
        pane_id, kind, state, src, label = cols[0], cols[1], cols[2], cols[3], cols[4]
        sessions.append(
            _build_session_record(
                harness="coppice",
                session_id=pane_id,
                title=f"{label} ({pane_id} · {state})",
                preview=f"Coppice {kind} pane ({src}), state={state}",
                repo_path="",
                updated_at=now,
                resume_command=f"coppice pane read {pane_id}",
                source_path=f"coppice://{pane_id}",
                extra={"label": label, "state": state, "kind": kind, "source": src},
            )
        )
    return sessions, {
        "installed": True,
        "running": len(sessions) > 0 or res["ok"],
        "pane_count": len(sessions),
    }


def _attach_repo_matches(
    sessions: list[dict[str, Any]], world_entries: list[dict[str, Any]]
) -> None:
    """Link discovered sessions to matching Canopy world entries by path, name, or lead."""
    if not world_entries:
        return
    # Build sorted list of (resolved_path, entry) longest-first for precise containment.
    path_pairs: list[tuple[str, dict[str, Any]]] = []
    by_name: dict[str, dict[str, Any]] = {}
    by_lead: dict[str, dict[str, Any]] = {}
    for e in world_entries:
        epath = str(e.get("path") or "").rstrip("/")
        if epath:
            path_pairs.append((epath, e))
        ename = str(e.get("name") or "").lower()
        if ename:
            by_name[ename] = e
        lead_raw = str(e.get("lead") or "")
        for tok in re.findall(r"[A-Za-z][A-Za-z0-9_-]{2,}", lead_raw):
            tlow = tok.lower()
            if tlow not in ("owner", "and", "the", "lead", "team"):
                by_lead.setdefault(tlow, e)
    path_pairs.sort(key=lambda item: len(item[0]), reverse=True)

    for s in sessions:
        rpath = str(s.get("repo_path") or "").rstrip("/")
        matched: dict[str, Any] | None = None
        if rpath:
            for epath, entry in path_pairs:
                if rpath == epath or rpath.startswith(epath + "/"):
                    matched = entry
                    break
            # Also match worktree siblings like `openDaisugi-worktrees/...` -> `openDaisugi`.
            if matched is None:
                low_path = rpath.lower()
                for ename, entry in by_name.items():
                    if len(ename) >= 4 and f"/{ename}" in low_path:
                        matched = entry
                        break
        if matched is None:
            # Match coppice label or title keywords against repo names or lead names.
            meta_label = str((s.get("meta") or {}).get("label") or "").lower()
            if meta_label and meta_label in by_name:
                matched = by_name[meta_label]
            elif meta_label and meta_label in by_lead:
                matched = by_lead[meta_label]
        if matched is None:
            haystack = f"{s.get('title', '')} {s.get('preview', '')}".lower()
            for ename, entry in by_name.items():
                if len(ename) >= 5 and re.search(rf"\b{re.escape(ename)}\b", haystack):
                    matched = entry
                    break
        if matched is not None:
            s["repo_id"] = str(matched.get("id") or matched.get("jdId") or "")
            s["repo_name"] = str(matched.get("name") or "")
            if not s["repo_path"] and matched.get("path"):
                s["repo_path"] = str(matched["path"])


def discover_all_sessions(
    *,
    world_entries: list[dict[str, Any]] | None = None,
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
    limit_per_harness: int = 40,
) -> dict[str, Any]:
    """
    Run read-only session discovery across ALL 7 harnesses + coppice.
    Returns structured payload with `sessions`, `by_harness`, and `diagnostics`.
    """
    entries = world_entries or []
    known_paths = [str(e.get("path")) for e in entries if e.get("path")]

    # Run subprocess probes (tmux, coppice) concurrently with fast local file/SQLite reads.
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        f_tmux = pool.submit(discover_tmux_panes, env=env)
        f_coppice = pool.submit(discover_coppice_panes, env=env)
        f_claude = pool.submit(
            discover_claude_sessions,
            home_dir=home_dir,
            known_paths=known_paths,
            limit=limit_per_harness,
        )
        f_opencode = pool.submit(
            discover_opencode_sessions, home_dir=home_dir, limit=limit_per_harness
        )

        agy_sessions = discover_agy_sessions(
            home_dir=home_dir, known_paths=known_paths, limit=limit_per_harness
        )
        omp_sessions, omp_diag = discover_omp_sessions(
            home_dir=home_dir, known_paths=known_paths, limit=limit_per_harness
        )
        pi_sessions, pi_diag = discover_pi_sessions(
            home_dir=home_dir, known_paths=known_paths, limit=limit_per_harness
        )
        codex_sessions = discover_codex_sessions(home_dir=home_dir, limit=limit_per_harness)

        claude_sessions = f_claude.result()
        opencode_sessions = f_opencode.result()
        tmux_sessions, tmux_diag = f_tmux.result()
        coppice_sessions, coppice_diag = f_coppice.result()

    all_sessions = (
        agy_sessions
        + omp_sessions
        + pi_sessions
        + claude_sessions
        + codex_sessions
        + opencode_sessions
        + tmux_sessions
        + coppice_sessions
    )
    _attach_repo_matches(all_sessions, entries)
    all_sessions.sort(key=lambda s: str(s.get("updated_at") or ""), reverse=True)

    counts = {h: 0 for h in HARNESS_NAMES}
    for s in all_sessions:
        h = s.get("harness", "")
        counts[h] = counts.get(h, 0) + 1

    return {
        "ok": True,
        "readonly": True,
        "write_ops": 0,
        "lock_acquired": False,
        "scanned_at": utc_now_iso(),
        "total": len(all_sessions),
        "counts": counts,
        "sessions": all_sessions,
        "diagnostics": {
            "omp": omp_diag,
            "pi": pi_diag,
            "tmux": tmux_diag,
            "coppice": coppice_diag,
        },
    }


def discover_sessions_for_repo(
    repo_query: str,
    *,
    world_entries: list[dict[str, Any]] | None = None,
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
) -> dict[str, Any]:
    """Filter read-only discovered sessions for a specific repo ID, name, or path."""
    full = discover_all_sessions(world_entries=world_entries, home_dir=home_dir, env=env)
    q = (repo_query or "").strip()
    if not q:
        return full

    q_low = q.lower()
    target_path = ""
    target_name = ""
    for e in world_entries or []:
        eid = str(e.get("id") or e.get("jdId") or "")
        ename = str(e.get("name") or "")
        epath = str(e.get("path") or "")
        if q_low in (eid.lower(), ename.lower(), epath.lower()):
            target_path = epath.rstrip("/")
            target_name = ename.lower()
            break

    filtered: list[dict[str, Any]] = []
    for s in full["sessions"]:
        if s.get("repo_id", "").lower() == q_low:
            filtered.append(s)
            continue
        if target_name and s.get("repo_name", "").lower() == target_name:
            filtered.append(s)
            continue
        spath = str(s.get("repo_path") or "").rstrip("/")
        if target_path and spath and (spath == target_path or spath.startswith(target_path + "/")):
            filtered.append(s)
            continue
        if q_low in spath.lower() or q_low in str(s.get("title", "")).lower():
            filtered.append(s)

    return {
        "ok": True,
        "readonly": True,
        "repo_query": q,
        "scanned_at": full["scanned_at"],
        "total": len(filtered),
        "sessions": filtered,
        "all_counts": full["counts"],
    }


# ---------------------------------------------------------------------------
# Optional L2 (Warden), L3 (Pando R2), and L4 (Pure Steward) Adapters
# ---------------------------------------------------------------------------


def probe_warden(
    *,
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
    timeout: float = 2.0,
) -> dict[str, Any]:
    """
    Read-only L2 Warden status probe.
    Runs `daisugi warden status --json` with bounded timeout; if the socket
    probe times out (e.g. inside a sandbox), falls back to read-only inspection
    of `~/.opendaisugi/warden/` so Canopy never hangs and never fakes data.
    """
    base_home = home_dir if home_dir is not None else Path.home()
    warden_dir = base_home / ".opendaisugi" / "warden"
    daisugi_bin = _which("daisugi", env=env)

    dir_info: dict[str, Any] = {
        "warden_dir": str(warden_dir),
        "dir_present": warden_dir.is_dir(),
        "disarmed_marker": (warden_dir / "disarmed").exists() if warden_dir.is_dir() else False,
        "envelopes_count": 0,
        "proposals_count": 0,
    }
    if warden_dir.is_dir():
        try:
            env_dir = warden_dir / "envelopes"
            if env_dir.is_dir():
                dir_info["envelopes_count"] = sum(1 for _ in env_dir.iterdir())
            prop_dir = warden_dir / "proposals"
            if prop_dir.is_dir():
                dir_info["proposals_count"] = sum(1 for _ in prop_dir.iterdir())
        except OSError:
            pass

    if not daisugi_bin:
        return {
            "ok": False,
            "installed": False,
            "wired": False,
            "mode": "unavailable",
            "dir_info": dir_info,
        }

    res = run_cmd([daisugi_bin, "warden", "status", "--json"], timeout=timeout, env=env)
    parsed, _ = parse_json_safe(res["stdout"])
    if res["ok"] and parsed is not None:
        return {
            "ok": True,
            "installed": True,
            "wired": True,
            "probe_mode": "cli_json",
            "elapsed_ms": res["elapsed_ms"],
            "data": parsed,
            "dir_info": dir_info,
        }

    # Graceful read-only directory fallback if socket/CLI timed out.
    wired = dir_info["dir_present"] and (
        dir_info["envelopes_count"] > 0 or (warden_dir / "audit").is_dir()
    )
    return {
        "ok": wired,
        "installed": True,
        "wired": wired,
        "probe_mode": "readonly_dir_fallback" if res["timed_out"] else "cli_non_zero",
        "timed_out": res["timed_out"],
        "elapsed_ms": res["elapsed_ms"],
        "armed": (not dir_info["disarmed_marker"]) if wired else False,
        "dir_info": dir_info,
        "note": (
            "daisugi warden status exceeded probe timeout; reporting read-only directory state."
            if res["timed_out"]
            else scrub_text(res["stderr"].strip() or "warden not initialized")
        ),
    }


_PANDO_PROBE_LOCK = threading.Lock()
_PANDO_PROBE_CACHE: dict[tuple[str, str, str], tuple[float, dict[str, Any]]] = {}
_PANDO_PROBE_INFLIGHT: dict[tuple[str, str, str], threading.Event] = {}


def probe_pando(
    *,
    store: str = "work",
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
    data_dir: str | Path | None = None,
    ttl_sec: float = 30.0,
) -> dict[str, Any]:
    """Read-only L3 Pando R2 status & pending counts probe (single-flight + TTL cached)."""
    base_home = home_dir if home_dir is not None else Path.home()
    pando_root = Path(data_dir) / "pando" if data_dir else (base_home / ".opendaisugi" / "pando")
    store_dir = pando_root / store
    daisugi_bin = _which("daisugi", env=env)

    if not daisugi_bin:
        return {
            "ok": False,
            "installed": False,
            "wired": False,
            "store": store,
            "store_present": store_dir.is_dir(),
        }

    cache_key = (store, str(store_dir), str(daisugi_bin))
    now = time.monotonic()
    wait_ev: threading.Event | None = None
    stale_val: dict[str, Any] | None = None
    with _PANDO_PROBE_LOCK:
        hit = _PANDO_PROBE_CACHE.get(cache_key)
        if hit is not None:
            if ttl_sec > 0 and (now - hit[0]) < ttl_sec:
                return dict(hit[1])
            stale_val = hit[1]
        if cache_key in _PANDO_PROBE_INFLIGHT:
            wait_ev = _PANDO_PROBE_INFLIGHT[cache_key]
        else:
            my_ev = threading.Event()
            _PANDO_PROBE_INFLIGHT[cache_key] = my_ev

    if wait_ev is not None:
        if stale_val is not None:
            return dict(stale_val)
        wait_ev.wait(timeout=6.0)
        with _PANDO_PROBE_LOCK:
            after = _PANDO_PROBE_CACHE.get(cache_key)
            if after is not None:
                return dict(after[1])
        return {
            "ok": False,
            "installed": True,
            "wired": False,
            "store": store,
            "store_present": store_dir.is_dir(),
            "status": {},
            "pending_total": 0,
            "branches": [],
            "elapsed_ms": 0.0,
        }

    try:
        base_args = [daisugi_bin, "pando", "--store", store]
        if data_dir:
            base_args.extend(["--data-dir", str(data_dir)])

        st_res = run_cmd(base_args + ["--json", "status"], timeout=5.0, env=env)
        st_json, _ = parse_json_safe(st_res["stdout"])

        branches: list[dict[str, Any]] = []
        total_pending = 0
        pend_ok = False
        if st_res["ok"] and not st_res.get("timed_out"):
            pend_res = run_cmd(base_args + ["pending"], timeout=5.0, env=env)
            pend_ok = bool(pend_res["ok"])
            if pend_ok:
                for ln in pend_res["stdout"].splitlines():
                    m = re.match(
                        r"^\s*([^:]+):\s*(\d+)\s+pending,\s*(\d+)\s+leaves\s+and\s+(\d+)\s+parents",
                        ln,
                    )
                    if m:
                        name, pend, leaves, parents = (
                            m.group(1).strip(),
                            int(m.group(2)),
                            int(m.group(3)),
                            int(m.group(4)),
                        )
                        if name == "total":
                            total_pending = pend
                        else:
                            branches.append(
                                {
                                    "name": name,
                                    "pending": pend,
                                    "leaves_ready": leaves,
                                    "parents_ready": parents,
                                }
                            )

        wired = st_res["ok"] and isinstance(st_json, dict)
        result: dict[str, Any] = {
            "ok": wired,
            "installed": True,
            "wired": wired,
            "store": store,
            "store_present": store_dir.is_dir(),
            "status": st_json if isinstance(st_json, dict) else {},
            "pending_total": total_pending
            if pend_ok
            else (st_json.get("pending", 0) if isinstance(st_json, dict) else 0),
            "branches": branches,
            "elapsed_ms": st_res["elapsed_ms"],
        }
        with _PANDO_PROBE_LOCK:
            if len(_PANDO_PROBE_CACHE) > 32:
                _PANDO_PROBE_CACHE.clear()
            _PANDO_PROBE_CACHE[cache_key] = (time.monotonic(), result)
        return dict(result)
    finally:
        with _PANDO_PROBE_LOCK:
            ev = _PANDO_PROBE_INFLIGHT.pop(cache_key, None)
            if ev is not None:
                ev.set()


def pando_zoom(
    key: str,
    *,
    depth: int = 1,
    store: str = "work",
    env: dict[str, str] | None = None,
    data_dir: str | Path | None = None,
) -> tuple[int, dict[str, Any]]:
    """
    Read-only L3 `daisugi pando zoom <ID> <DEPTH>` drill-down.
    Strictly validates key and depth and runs argv-only (`shell=False`).
    """
    clean_key = str(key or "").strip()
    if not clean_key or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._:/-]{0,63}", clean_key):
        return 400, {
            "ok": False,
            "error": "Invalid Pando node key. Expected alphanumeric node ID (e.g. 1 or L0.42).",
            "timestamp": utc_now_iso(),
        }
    try:
        d_int = int(depth)
    except (TypeError, ValueError):
        return 400, {"ok": False, "error": "Invalid depth integer.", "timestamp": utc_now_iso()}
    if d_int < 1 or d_int > 16:
        return 400, {
            "ok": False,
            "error": "Depth must be between 1 and 16.",
            "timestamp": utc_now_iso(),
        }

    clean_store = re.sub(r"[^a-z0-9-]", "", str(store or "work").lower()) or "work"
    daisugi_bin = _which("daisugi", env=env)
    if not daisugi_bin:
        return 503, {
            "ok": False,
            "error": "daisugi CLI is not installed. Wire L3 Pando R2 in Stack Wiring to enable zoom.",
            "timestamp": utc_now_iso(),
        }

    cmd = [daisugi_bin, "pando", "--store", clean_store]
    if data_dir:
        cmd.extend(["--data-dir", str(data_dir)])
    cmd.extend(["zoom", clean_key, str(d_int)])
    res = run_cmd(cmd, timeout=6.0, env=env)
    return (200 if res["ok"] else 404), {
        "ok": res["ok"],
        "key": clean_key,
        "depth": d_int,
        "store": clean_store,
        "content": res["stdout"],
        "stderr": res["stderr"].strip(),
        "elapsed_ms": res["elapsed_ms"],
        "readonly": True,
        "timestamp": utc_now_iso(),
    }


def inspect_steward_config(
    state_dir: Path | None = None, *, home_dir: Path | None = None
) -> dict[str, Any]:
    """Read-only inspection of Pure Steward config.json readiness."""
    base_home = home_dir if home_dir is not None else Path.home()
    sdir = Path(state_dir) if state_dir is not None else (base_home / ".opendaisugi" / "steward")
    cfg_path = sdir / "config.json"
    db_path = sdir / "steward.db"
    info: dict[str, Any] = {
        "state_dir": str(sdir),
        "db_present": db_path.is_file(),
        "config_path": str(cfg_path),
        "config_present": cfg_path.is_file(),
        "run_once_ready": False,
        "missing_keys": [],
    }
    if not cfg_path.is_file():
        info["missing_keys"] = ["workspace", "envelope"]
        info["note"] = (
            f"{cfg_path} is not created yet. Stateless send/inbox/ledger/cost work immediately; "
            "run-once requires workspace and envelope in config.json."
        )
        return info

    try:
        cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
        if not isinstance(cfg, dict):
            raise ValueError("config.json root must be a JSON object")
    except Exception as exc:
        info["note"] = f"config.json exists but could not be parsed: {exc}"
        return info

    missing = [k for k in ("workspace", "envelope") if not cfg.get(k)]
    info["missing_keys"] = missing
    info["model"] = cfg.get("model", "sonnet")
    info["pando_store"] = cfg.get("pando_store", "work")
    info["view_bytes"] = cfg.get("view_bytes", 65536)
    info["run_once_ready"] = len(missing) == 0
    info["note"] = (
        "config.json defines workspace and envelope for stateless run-once turns."
        if not missing
        else f"config.json is missing required run-once keys: {', '.join(missing)}."
    )
    return info


def probe_steward_state(
    *,
    state_dir: str | Path | None = None,
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
) -> dict[str, Any]:
    """
    Execute fresh stateless CLI calls for inbox, ledger, cost, and warden status.
    Zero in-memory session state; gracefully reports unavailable when daisugi is absent.
    """
    cfg = inspect_steward_config(Path(state_dir) if state_dir else None, home_dir=home_dir)
    daisugi_bin = _which("daisugi", env=env)
    if not daisugi_bin:
        return {
            "ok": False,
            "installed": False,
            "stateless": True,
            "timestamp": utc_now_iso(),
            "inbox": [],
            "ledger": [],
            "cost": {},
            "warden": {"ok": False, "installed": False, "wired": False},
            "config": cfg,
            "note": "daisugi CLI is not installed; L4 Pure Steward is optional.",
        }

    state_flags = ["--state", str(state_dir)] if state_dir else []
    commands = {
        "inbox": ([daisugi_bin, "steward", "inbox", "--all", "--json"] + state_flags, 6.0),
        "ledger": ([daisugi_bin, "steward", "ledger", "--all", "--json"] + state_flags, 6.0),
        "cost": ([daisugi_bin, "steward", "cost", "--json"] + state_flags, 6.0),
    }

    results: dict[str, dict[str, Any]] = {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        futs = {
            name: pool.submit(run_cmd, argv, timeout=to, env=env)
            for name, (argv, to) in commands.items()
        }
        warden_fut = pool.submit(probe_warden, home_dir=home_dir, env=env, timeout=2.0)
        for name, fut in futs.items():
            results[name] = fut.result()
        warden_info = warden_fut.result()

    inbox_data, inbox_err = parse_json_safe(results["inbox"]["stdout"])
    ledger_data, ledger_err = parse_json_safe(results["ledger"]["stdout"])
    cost_data, cost_err = parse_json_safe(results["cost"]["stdout"])

    ok_core = results["inbox"]["ok"] and results["ledger"]["ok"] and results["cost"]["ok"]
    return {
        "ok": ok_core,
        "installed": True,
        "stateless": True,
        "timestamp": utc_now_iso(),
        "inbox": inbox_data if isinstance(inbox_data, list) else [],
        "ledger": ledger_data if isinstance(ledger_data, list) else [],
        "cost": cost_data if isinstance(cost_data, dict) else {},
        "warden": warden_info,
        "config": cfg,
        "parse_errors": {
            k: v for k, v in (("inbox", inbox_err), ("ledger", ledger_err), ("cost", cost_err)) if v
        },
        "commands_executed": {
            k: {
                "command": v["command"],
                "returncode": v["returncode"],
                "elapsed_ms": v["elapsed_ms"],
                "timed_out": v["timed_out"],
                "shell_exec": False,
            }
            for k, v in results.items()
        },
    }


def sanitize_request_id(raw_id: Any, project_id: str = "") -> str:
    if raw_id is not None and str(raw_id).strip():
        cleaned = re.sub(r"[^A-Za-z0-9._-]", "-", str(raw_id).strip())[:80]
        cleaned = cleaned.lstrip("-")
        if cleaned:
            return cleaned
    slug = re.sub(r"[^A-Za-z0-9._-]", "-", str(project_id or "city"))[:24].strip("-") or "city"
    ts = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    return f"canopy-{slug}-{ts}-{uuid.uuid4().hex[:6]}"


def build_steward_payload(body: dict[str, Any]) -> tuple[str, str]:
    """
    Validate and format a stateless Pure Steward message payload.
    Enforces strict UTF-8 byte cap (< 7168 bytes; MAX_SEND_BYTES = 7000).
    """
    if not isinstance(body, dict):
        raise ValueError("Request body must be a JSON object.")
    raw_msg = body.get("message")
    if not isinstance(raw_msg, str):
        raise ValueError("Field 'message' is required and must be a string.")
    if "\x00" in raw_msg:
        raise ValueError("Field 'message' must not contain null bytes.")
    message = raw_msg.strip()
    if not message:
        raise ValueError("Field 'message' is required and must be non-empty.")

    project_id = (
        str(body.get("project_id") or body.get("repo_id") or "").replace("\x00", "").strip()[:64]
    )
    project_name = str(body.get("project_name") or "").replace("\x00", "").strip()[:120]
    proj_path = str(body.get("path") or "").replace("\x00", "").strip()[:512]

    header_parts = ["Canopy"]
    if project_id:
        header_parts.append(project_id)
    if project_name:
        header_parts.append(project_name)
    header = "[" + " | ".join(header_parts) + "]"
    if proj_path:
        header += f" (path: {proj_path})"

    payload = f"{header}\n{message}"
    payload_bytes = len(payload.encode("utf-8"))
    if payload_bytes >= HARD_STEWARD_CAP_BYTES or payload_bytes > MAX_SEND_BYTES:
        raise ValueError(
            f"Payload is {payload_bytes} bytes, exceeding Pure Steward's < 7168-byte cap "
            f"(enforced limit: {MAX_SEND_BYTES} bytes). Save longer context to a workspace file and send its path."
        )

    req_id = sanitize_request_id(body.get("request_id"), project_id)
    return payload, req_id


def steward_send(
    body: dict[str, Any],
    *,
    state_dir: str | Path | None = None,
    env: dict[str, str] | None = None,
) -> tuple[int, dict[str, Any]]:
    """
    Idempotent stateless `daisugi steward send --from canopy --source owner --request-id <id> -- <payload>`.
    Strictly argv-only (`shell=False`) and enforces `< 7168` bytes cap BEFORE executing.
    """
    try:
        payload, req_id = build_steward_payload(body)
    except ValueError as exc:
        return 400, {
            "ok": False,
            "error": str(exc),
            "max_bytes": MAX_SEND_BYTES,
            "hard_cap_bytes": HARD_STEWARD_CAP_BYTES,
            "timestamp": utc_now_iso(),
        }

    daisugi_bin = _which("daisugi", env=env)
    if not daisugi_bin:
        return 503, {
            "ok": False,
            "error": "daisugi CLI is not installed. Wire L4 Pure Steward in Stack Wiring to enable send.",
            "request_id": req_id,
            "timestamp": utc_now_iso(),
        }

    cmd = [
        daisugi_bin,
        "steward",
        "send",
        "--from",
        "canopy",
        "--source",
        "owner",
        "--request-id",
        req_id,
    ]
    if state_dir:
        cmd.extend(["--state", str(state_dir)])
    # `--` terminates flag parsing so payload can NEVER be interpreted as a flag!
    cmd.extend(["--", payload])

    res = run_cmd(cmd, timeout=10.0, env=env)
    stdout_clean = res["stdout"].strip()
    is_duplicate = stdout_clean.startswith("duplicate ")
    return (200 if res["ok"] else 500), {
        "ok": res["ok"],
        "duplicate": is_duplicate,
        "stdout": stdout_clean,
        "stderr": res["stderr"].strip(),
        "returncode": res["returncode"],
        "request_id": req_id,
        "payload_bytes": len(payload.encode("utf-8")),
        "shell_exec": False,
        "command": cmd[:-1] + ["<payload>"],
        "timestamp": utc_now_iso(),
    }


def steward_run_once(
    *,
    state_dir: str | Path | None = None,
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
) -> tuple[int, dict[str, Any]]:
    """Explicit stateless `daisugi steward run-once` trigger."""
    cfg = inspect_steward_config(Path(state_dir) if state_dir else None, home_dir=home_dir)
    daisugi_bin = _which("daisugi", env=env)
    if not daisugi_bin:
        return 503, {
            "ok": False,
            "error": "daisugi CLI is not installed.",
            "config": cfg,
            "timestamp": utc_now_iso(),
        }

    cmd = [daisugi_bin, "steward", "run-once"]
    if state_dir:
        cmd.extend(["--state", str(state_dir)])
    res = run_cmd(cmd, timeout=120.0, env=env)

    hint = None
    if not res["ok"]:
        combined = f"{res['stdout']}\n{res['stderr']}".lower()
        if (
            not cfg["config_present"]
            or not cfg["run_once_ready"]
            or "workspace" in combined
            or "envelope" in combined
        ):
            hint = (
                "Pure Steward run-once requires ~/.opendaisugi/steward/config.json with valid "
                "workspace and envelope paths. Stateless queuing via steward send still works immediately."
            )

    return 200, {
        "ok": res["ok"],
        "returncode": res["returncode"],
        "stdout": res["stdout"].strip(),
        "stderr": res["stderr"].strip(),
        "timed_out": res["timed_out"],
        "elapsed_ms": res["elapsed_ms"],
        "config": cfg,
        "hint": hint,
        "shell_exec": False,
        "command": cmd,
        "timestamp": utc_now_iso(),
    }
