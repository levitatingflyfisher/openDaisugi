#!/usr/bin/env python3
"""
Canopy Pristine v5.0 - Coppice Terminal Shadow (`coppice_shadow.py`).

Razor-sharp, keyboard-first Swiss-terminal shadow of Canopy that shares the
exact canonical data model and stateless `focus.json` contract with the
2.5D Isometric Desktop/PWA GUI (`canopy_daemon.py` + `canopy_core`).

Design Laws:
  - Zero Lock-In (L0-L4): Instant value on any plain folder of git repos with
    ZERO external lock-in, ZERO Johnny Decimal, and ZERO daisugi needed.
  - Strictly Read-Only Probes: Never mutates git repos, harness DBs (SQLite
    opened via `?mode=ro&immutable=1`), Pando stores, or Steward inboxes
    unless the user explicitly invokes Stateless Steward Send (`s` / CLI).
  - Pure Stateless Transport: All subprocesses use argv-only exec (never
    shell mode), bounded timeouts, and strict payload bounds (<= 7168 B).
  - Lossless GUI <-> TUI Sync: Atomic temp-file + fsync + os.replace writes to
    `<state_dir>/focus.json` plus optional HTTP sync with `canopy_daemon.py`.
"""

from __future__ import annotations

import argparse
import curses
import datetime as dt
import json
import os
import re
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import unicodedata
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path
from typing import Any

VERSION = "5.0.0"
DEFAULT_DAEMON_URL = "http://127.0.0.1:8096"
MAX_STEWARD_BYTES = 7168
SAFE_STEWARD_MARGIN = 7000
MAX_READ_BYTES = 262_144  # 256 KiB cap prevents OOM on huge transcript logs.
HARNESS_ORDER = ("agy", "omp", "pi", "claude", "codex", "opencode", "tmux", "coppice")

# Ensure sibling `canopy_core` package is importable when invoked from anywhere.
_SCRIPT_DIR = Path(__file__).resolve().parent
if str(_SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(_SCRIPT_DIR))


# ---------------------------------------------------------------------------
# Time, String Hygiene, Display Width & Path Safety Helpers
# ---------------------------------------------------------------------------


def utc_now_iso() -> str:
    return dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def relative_age(ts_iso: str | float | int | None) -> str:
    if not ts_iso:
        return "-"
    try:
        if isinstance(ts_iso, (int, float)):
            epoch = float(ts_iso)
            if epoch > 1e12:
                epoch /= 1000.0
            when = dt.datetime.fromtimestamp(epoch, tz=dt.timezone.utc)
        else:
            raw = str(ts_iso).strip()
            if raw.endswith("Z"):
                raw = raw[:-1] + "+00:00"
            when = dt.datetime.fromisoformat(raw)
            if when.tzinfo is None:
                when = when.replace(tzinfo=dt.timezone.utc)
        delta = max(0, int((dt.datetime.now(dt.timezone.utc) - when).total_seconds()))
        if delta < 60:
            return f"{delta}s"
        if delta < 3600:
            return f"{delta // 60}m"
        if delta < 86400:
            return f"{delta // 3600}h"
        if delta < 86400 * 30:
            return f"{delta // 86400}d"
        return f"{delta // (86400 * 30)}mo"
    except Exception:
        return "-"


_ANSI_RE = re.compile(r"\x1b\[[0-9;?]*[A-Za-z]")


def strip_ansi(text: str) -> str:
    return _ANSI_RE.sub("", text)


def char_width(ch: str) -> int:
    if not ch or ord(ch) < 32 or ord(ch) == 127:
        return 0
    if unicodedata.combining(ch):
        return 0
    ea = unicodedata.east_asian_width(ch)
    return 2 if ea in ("W", "F") else 1


def display_width(text: str) -> int:
    return sum(char_width(ch) for ch in strip_ansi(text))


def sanitize_cell(text: Any) -> str:
    """Strip control bytes and line breaks so terminal layout never corrupts."""
    s = "" if text is None else str(text)
    s = s.replace("\r", " ").replace("\n", " ").replace("\t", " ")
    return "".join(ch for ch in s if ord(ch) >= 32 and ord(ch) != 127)


def clip_text(text: Any, max_w: int) -> str:
    """Clip plain text to exact maximum display width with single-char ellipsis."""
    if max_w <= 0:
        return ""
    s = sanitize_cell(text)
    if display_width(s) <= max_w:
        return s
    if max_w == 1:
        return "."
    target = max_w - 1
    out: list[str] = []
    used = 0
    for ch in s:
        w = char_width(ch)
        if used + w > target:
            break
        out.append(ch)
        used += w
    return "".join(out) + "~"


def pad_text(text: Any, width: int, align: str = "left") -> str:
    clipped = clip_text(text, width)
    gap = max(0, width - display_width(clipped))
    if align == "right":
        return (" " * gap) + clipped
    if align == "center":
        left = gap // 2
        return (" " * left) + clipped + (" " * (gap - left))
    return clipped + (" " * gap)


def slugify_repo_id(name: str, fallback: str = "repo") -> str:
    clean = re.sub(r"[^a-zA-Z0-9._-]+", "-", name.strip()).strip("-").lower()
    return clean or fallback


def is_safe_subpath(root: Path, candidate: Path) -> bool:
    """Fail-closed containment check preventing path traversal and symlink escape."""
    try:
        raw_str = str(candidate)
        if "\x00" in raw_str:
            return False
        resolved_root = root.resolve(strict=False)
        resolved_cand = candidate.resolve(strict=False)
        resolved_cand.relative_to(resolved_root)
        return True
    except Exception:
        return False


def run_argv(
    argv: list[str],
    *,
    timeout: float = 3.0,
    cwd: str | None = None,
) -> dict[str, Any]:
    """Run one fresh argv-only subprocess (never shell mode) with bounded timeout."""
    try:
        proc = subprocess.run(
            argv,
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            timeout=timeout,
            cwd=cwd,
            check=False,
        )
        return {
            "ok": proc.returncode == 0,
            "returncode": proc.returncode,
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "timed_out": False,
        }
    except subprocess.TimeoutExpired as exc:
        return {
            "ok": False,
            "returncode": -1,
            "stdout": (
                exc.stdout.decode("utf-8", "replace")
                if isinstance(exc.stdout, bytes)
                else (exc.stdout or "")
            ),
            "stderr": (
                exc.stderr.decode("utf-8", "replace")
                if isinstance(exc.stderr, bytes)
                else (exc.stderr or "")
            ),
            "timed_out": True,
            "error": f"timed out after {timeout:.1f}s",
        }
    except FileNotFoundError as exc:
        return {
            "ok": False,
            "returncode": 127,
            "stdout": "",
            "stderr": str(exc),
            "timed_out": False,
            "error": f"binary not found: {argv[0]}",
        }
    except Exception as exc:
        return {
            "ok": False,
            "returncode": 1,
            "stdout": "",
            "stderr": str(exc),
            "timed_out": False,
            "error": str(exc),
        }


def find_binary(name: str) -> str | None:
    found = shutil.which(name)
    if found:
        return found
    # Only check standard user bin fallback if PATH was not intentionally restricted to empty.
    env_path = os.environ.get("PATH", "")
    if not env_path.strip():
        return None
    local_candidate = Path.home() / ".local" / "bin" / name
    if local_candidate.is_file() and os.access(local_candidate, os.X_OK):
        return str(local_candidate)
    return None


def default_root_dir() -> Path:
    env_root = os.environ.get("CANOPY_ROOT", "").strip()
    if env_root:
        return Path(env_root).expanduser()
    code_dir = Path.home() / "code"
    if code_dir.is_dir():
        return code_dir
    return Path.cwd()


def default_state_dir() -> Path:
    env_state = os.environ.get("CANOPY_STATE_DIR", "").strip()
    if env_state:
        return Path(env_state).expanduser()
    xdg = os.environ.get("XDG_STATE_HOME", "").strip()
    if xdg:
        return Path(xdg).expanduser() / "canopy"
    return Path.home() / ".local" / "state" / "canopy"


# ---------------------------------------------------------------------------
# Canonical Lossless Focus Contract (GUI <-> Coppice Terminal Shadow)
# ---------------------------------------------------------------------------


def normalize_focus_dict(raw: Any, default_source: str = "tui") -> dict[str, Any]:
    if not isinstance(raw, dict):
        raw = {}
    src = str(raw.get("source") or default_source).strip().lower()
    if src not in ("gui", "tui"):
        src = default_source
    return {
        "version": 1,
        "repo_id": str(raw.get("repo_id") or "").strip(),
        "repo_path": str(raw.get("repo_path") or "").strip(),
        "harness": str(raw.get("harness") or "").strip(),
        "session_id": str(raw.get("session_id") or "").strip(),
        "pando_key": str(raw.get("pando_key") or "").strip(),
        "source": src,
        "updated_at": str(raw.get("updated_at") or utc_now_iso()).strip(),
    }


def build_gui_deep_link(
    focus: dict[str, Any],
    base_url: str = DEFAULT_DAEMON_URL,
) -> str:
    base = (base_url or DEFAULT_DAEMON_URL).rstrip("/") + "/"
    params: list[tuple[str, str]] = []
    if focus.get("repo_id"):
        params.append(("focus", str(focus["repo_id"])))
    if focus.get("session_id"):
        params.append(("session", str(focus["session_id"])))
    if focus.get("harness"):
        params.append(("harness", str(focus["harness"])))
    if focus.get("pando_key"):
        params.append(("pando", str(focus["pando_key"])))
    if not params:
        return base
    return f"{base}?{urllib.parse.urlencode(params)}"


def read_focus_file(state_dir: Path) -> dict[str, Any]:
    """Read focus.json safely, recovering cleanly from missing or corrupt files."""
    path = state_dir / "focus.json"
    if not path.is_file():
        return normalize_focus_dict({"updated_at": ""}, default_source="gui")
    try:
        raw_bytes = path.read_bytes()[:MAX_READ_BYTES]
        data = json.loads(raw_bytes.decode("utf-8", "replace"))
        return normalize_focus_dict(data, default_source="gui")
    except Exception:
        return normalize_focus_dict({"updated_at": ""}, default_source="gui")


def write_focus_file(state_dir: Path, payload: dict[str, Any]) -> dict[str, Any]:
    """Atomically persist focus.json via temp file + fsync + os.replace."""
    norm = normalize_focus_dict(payload, default_source=str(payload.get("source") or "tui"))
    norm["updated_at"] = utc_now_iso()
    state_dir.mkdir(parents=True, exist_ok=True)
    target = state_dir / "focus.json"
    serialized = json.dumps(norm, indent=2, ensure_ascii=False) + "\n"
    fd, tmp_name = tempfile.mkstemp(prefix=".focus.", suffix=".tmp", dir=str(state_dir))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            fh.write(serialized)
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp_name, target)
    except Exception:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise
    return norm


# ---------------------------------------------------------------------------
# Standalone L0-L4 Fallback Engine (Used if `canopy_core` is unavailable)
# ---------------------------------------------------------------------------


def _read_bounded_text(path: Path, limit: int = MAX_READ_BYTES) -> str:
    try:
        size = path.stat().st_size
        with path.open("rb") as fh:
            if size <= limit:
                return fh.read().decode("utf-8", "replace")
            head = fh.read(limit // 2)
            fh.seek(max(0, size - (limit // 2)))
            tail = fh.read(limit // 2)
            return (head + b"\n" + tail).decode("utf-8", "replace")
    except Exception:
        return ""


def _git_probe(repo_path: Path) -> dict[str, Any]:
    git_dir = repo_path / ".git"
    is_git = git_dir.exists()
    is_bare = False
    if not is_git and (repo_path / "HEAD").is_file() and (repo_path / "objects").is_dir():
        is_git = True
        is_bare = True
    if not is_git:
        return {
            "is_git": False,
            "is_bare": False,
            "branch": "",
            "dirty": False,
            "dirty_count": 0,
            "last_commit": "",
            "last_commit_subject": "",
            "last_commit_at": "",
        }
    if is_bare:
        head_txt = _read_bounded_text(repo_path / "HEAD", 512).strip()
        branch = head_txt.split("/")[-1] if "refs/heads/" in head_txt else "bare"
        return {
            "is_git": True,
            "is_bare": True,
            "branch": branch,
            "dirty": False,
            "dirty_count": 0,
            "last_commit": "",
            "last_commit_subject": "bare repository",
            "last_commit_at": "",
        }
    git_bin = find_binary("git")
    if not git_bin:
        return {
            "is_git": True,
            "is_bare": False,
            "branch": "unknown",
            "dirty": False,
            "dirty_count": 0,
            "last_commit": "",
            "last_commit_subject": "git binary not on PATH",
            "last_commit_at": "",
        }
    st = run_argv([git_bin, "-C", str(repo_path), "status", "--porcelain", "-b"], timeout=2.0)
    branch = "HEAD"
    dirty_count = 0
    if st["ok"]:
        lines = st["stdout"].splitlines()
        for idx, line in enumerate(lines):
            if idx == 0 and line.startswith("## "):
                b_raw = line[3:].split("...")[0].strip()
                if b_raw.startswith("No commits yet on "):
                    branch = b_raw.replace("No commits yet on ", "", 1).strip()
                else:
                    branch = b_raw or "HEAD"
            elif line.strip():
                dirty_count += 1
    log_res = run_argv(
        [git_bin, "-C", str(repo_path), "log", "-1", "--format=%h%x1f%cI%x1f%s"],
        timeout=2.0,
    )
    commit_hash, commit_at, commit_subj = "", "", ""
    if log_res["ok"] and log_res["stdout"].strip():
        parts = log_res["stdout"].strip().split("\x1f")
        if len(parts) >= 1:
            commit_hash = parts[0]
        if len(parts) >= 2:
            commit_at = parts[1]
        if len(parts) >= 3:
            commit_subj = parts[2]
    return {
        "is_git": True,
        "is_bare": False,
        "branch": branch,
        "dirty": dirty_count > 0,
        "dirty_count": dirty_count,
        "last_commit": commit_hash,
        "last_commit_subject": commit_subj,
        "last_commit_at": commit_at,
    }


def _classify_quarter(name: str, repo_path: Path) -> tuple[str, str]:
    """Assign balanced permanent quarters for plain L0 folders."""
    m = re.match(r"^(\d{2})[-_\s]", name)
    if m:
        decade = (int(m.group(1)) // 10) * 10
        qid = f"{decade:02d}-{decade + 9:02d}"
        return qid, f"Quarter {qid}"
    lower = name.lower()
    if any(k in lower for k in ("note", "doc", "book", "wiki", "research", "primer")):
        return "20-29", "Archive & Notes"
    if any(k in lower for k in ("site", "web", "pwa", "ui", "app", "mobile", "studio")):
        return "30-39", "Apps & Web"
    if any(k in lower for k in ("bench", "test", "fuzz", "script", "tool", "skill", "cli")):
        return "40-49", "Tools & Infra"
    if (
        (repo_path / "Cargo.toml").exists()
        or (repo_path / "go.mod").exists()
        or (repo_path / "pyproject.toml").exists()
    ):
        return "10-19", "Core Systems"
    return "50-59", "Workspace"


def _standalone_scan_world(root_dir: Path) -> dict[str, Any]:
    """L0 Universal zero-config filesystem & git scanner with injective parcels."""
    projects: list[dict[str, Any]] = []
    if not root_dir.exists() or not root_dir.is_dir():
        return {
            "root": str(root_dir),
            "mode": "plain",
            "quarters": [],
            "projects": [],
            "scanned_at": utc_now_iso(),
        }

    entries: list[Path] = []
    try:
        for child in sorted(root_dir.iterdir(), key=lambda p: p.name.lower()):
            if child.name.startswith("."):
                continue
            if not is_safe_subpath(root_dir, child):
                continue
            if child.is_dir():
                entries.append(child)
    except PermissionError:
        entries = []

    seen_ids: set[str] = set()
    quarter_buckets: dict[str, list[dict[str, Any]]] = {}
    quarter_names: dict[str, str] = {}

    for child in entries:
        git_info = _git_probe(child)
        qid, qname = _classify_quarter(child.name, child)
        quarter_names[qid] = qname
        base_id = slugify_repo_id(child.name)
        repo_id = base_id
        suffix = 2
        while repo_id in seen_ids:
            repo_id = f"{base_id}-{suffix}"
            suffix += 1
        seen_ids.add(repo_id)

        proj = {
            "id": repo_id,
            "name": child.name,
            "path": str(child.resolve(strict=False)),
            "quarter_id": qid,
            "quarter_name": qname,
            "gx": 0,
            "gy": 0,
            "session_count": 0,
            **git_info,
        }
        quarter_buckets.setdefault(qid, []).append(proj)

    # Deterministic injective isometric placement (minimum Manhattan spacing >= 2).
    quarters_out: list[dict[str, Any]] = []
    ordered_qids = sorted(quarter_buckets.keys())
    for q_idx, qid in enumerate(ordered_qids):
        items = quarter_buckets[qid]
        q_col = q_idx % 3
        q_row = q_idx // 3
        origin_x = q_col * 16
        origin_y = q_row * 16
        for i, proj in enumerate(items):
            local_x = (i % 5) * 3
            local_y = (i // 5) * 3
            proj["gx"] = origin_x + local_x
            proj["gy"] = origin_y + local_y
            projects.append(proj)
        quarters_out.append(
            {
                "id": qid,
                "name": quarter_names[qid],
                "count": len(items),
            }
        )

    return {
        "root": str(root_dir.resolve(strict=False)),
        "mode": "plain",
        "quarters": quarters_out,
        "projects": projects,
        "scanned_at": utc_now_iso(),
    }


def _match_path_to_project(path_str: str, projects: list[dict[str, Any]]) -> dict[str, Any] | None:
    if not path_str:
        return None
    norm = os.path.normpath(path_str)
    best: dict[str, Any] | None = None
    best_len = -1
    for proj in projects:
        ppath = os.path.normpath(str(proj.get("path") or ""))
        if not ppath:
            continue
        if norm == ppath or norm.startswith(ppath + os.sep):
            if len(ppath) > best_len:
                best = proj
                best_len = len(ppath)
    return best


def _standalone_discover_sessions(projects: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Strictly read-only L1 harness session discovery across all 7 harnesses + coppice."""
    sessions: list[dict[str, Any]] = []
    home = Path.home()

    # 1. Antigravity CLI (`agy`): ~/.gemini/antigravity-cli/brain/*
    brain_dir = home / ".gemini" / "antigravity-cli" / "brain"
    if brain_dir.is_dir():
        try:
            convo_dirs = sorted(
                (p for p in brain_dir.iterdir() if p.is_dir() and not p.name.startswith(".")),
                key=lambda p: p.stat().st_mtime,
                reverse=True,
            )[:40]
        except Exception:
            convo_dirs = []
        for cdir in convo_dirs:
            cid = cdir.name
            transcript = cdir / ".system_generated" / "logs" / "transcript.jsonl"
            text = _read_bounded_text(transcript, 65_536) if transcript.is_file() else ""
            matched_proj = None
            title = f"Antigravity thread {cid[:8]}"
            for proj in projects:
                ppath = str(proj.get("path") or "")
                if ppath and ppath in text:
                    matched_proj = proj
                    break
            if text:
                for line in text.splitlines()[:20]:
                    if '"USER_REQUEST"' in line or "MISSION" in line:
                        clean = sanitize_cell(line)
                        if len(clean) > 12:
                            title = clip_text(clean, 80)
                            break
            try:
                mtime = cdir.stat().st_mtime
                updated = dt.datetime.fromtimestamp(mtime, tz=dt.timezone.utc).strftime(
                    "%Y-%m-%dT%H:%M:%SZ"
                )
            except Exception:
                updated = ""
            sessions.append(
                {
                    "id": cid,
                    "harness": "agy",
                    "repo_id": matched_proj["id"] if matched_proj else "",
                    "repo_path": matched_proj["path"] if matched_proj else "",
                    "title": title,
                    "updated_at": updated,
                    "resume_cmd": f"agy --conversation {cid}",
                    "deep_ref": f"conversation://{cid}",
                    "state": "active",
                }
            )

    # 2. oh-my-pi (`omp`): ~/.omp/agent/agent.db (strictly read-only SQLite URI)
    omp_db = home / ".omp" / "agent" / "agent.db"
    if omp_db.is_file():
        con = None
        try:
            uri = f"file:{urllib.parse.quote(str(omp_db))}?mode=ro&immutable=1"
            con = sqlite3.connect(uri, uri=True, timeout=0.5)
            tables = {
                r[0] for r in con.execute("SELECT name FROM sqlite_master WHERE type='table'")
            }
            if "sessions" in tables:
                cols = [r[1] for r in con.execute("PRAGMA table_info(sessions)")]
                col_set = set(cols)
                id_col = "id" if "id" in col_set else cols[0]
                cwd_col = next(
                    (
                        c
                        for c in ("cwd", "workspace", "path", "project_path", "dir")
                        if c in col_set
                    ),
                    None,
                )
                title_col = next(
                    (c for c in ("title", "name", "summary", "prompt") if c in col_set), None
                )
                ts_col = next(
                    (c for c in ("updated_at", "created_at", "last_used_at", "ts") if c in col_set),
                    None,
                )
                sel = [id_col]
                if cwd_col:
                    sel.append(cwd_col)
                if title_col:
                    sel.append(title_col)
                if ts_col:
                    sel.append(ts_col)
                order = f" ORDER BY {ts_col} DESC" if ts_col else ""
                for row in con.execute(f"SELECT {', '.join(sel)} FROM sessions{order} LIMIT 50"):
                    sid = str(row[0])
                    idx = 1
                    cwd_val = str(row[idx]) if cwd_col else ""
                    if cwd_col:
                        idx += 1
                    title_val = str(row[idx]) if title_col else f"omp session {sid[:8]}"
                    if title_col:
                        idx += 1
                    ts_val = row[idx] if ts_col else ""
                    proj = _match_path_to_project(cwd_val, projects)
                    sessions.append(
                        {
                            "id": sid,
                            "harness": "omp",
                            "repo_id": proj["id"] if proj else "",
                            "repo_path": proj["path"] if proj else cwd_val,
                            "title": sanitize_cell(title_val) or f"omp session {sid[:8]}",
                            "updated_at": str(ts_val) if ts_val else "",
                            "resume_cmd": f"omp --resume {sid}",
                            "state": "idle",
                        }
                    )
        except Exception:
            pass
        finally:
            if con is not None:
                try:
                    con.close()
                except Exception:
                    pass

    # 3. `pi`: ~/.pi/agent/sessions/
    pi_dir = home / ".pi" / "agent" / "sessions"
    if pi_dir.is_dir():
        try:
            for folder in sorted(pi_dir.iterdir()):
                if not folder.is_dir():
                    continue
                decoded_path = "/" + folder.name.strip("-").replace("-", "/")
                proj = _match_path_to_project(decoded_path, projects)
                files = sorted(
                    (
                        f
                        for f in folder.iterdir()
                        if f.is_file() and f.suffix in (".jsonl", ".json")
                    ),
                    key=lambda p: p.stat().st_mtime,
                    reverse=True,
                )[:10]
                for sf in files:
                    sid = sf.stem
                    title = f"pi session {sid[:12]}"
                    snippet = _read_bounded_text(sf, 16_384)
                    cwd_from_file = ""
                    for line in snippet.splitlines()[:8]:
                        try:
                            obj = json.loads(line)
                            if isinstance(obj, dict):
                                if not cwd_from_file and obj.get("cwd"):
                                    cwd_from_file = str(obj["cwd"])
                                if obj.get("title"):
                                    title = str(obj["title"])
                        except Exception:
                            continue
                    matched = _match_path_to_project(cwd_from_file, projects) or proj
                    try:
                        updated = dt.datetime.fromtimestamp(
                            sf.stat().st_mtime, tz=dt.timezone.utc
                        ).strftime("%Y-%m-%dT%H:%M:%SZ")
                    except Exception:
                        updated = ""
                    sessions.append(
                        {
                            "id": sid,
                            "harness": "pi",
                            "repo_id": matched["id"] if matched else "",
                            "repo_path": matched["path"]
                            if matched
                            else (cwd_from_file or decoded_path),
                            "title": sanitize_cell(title),
                            "updated_at": updated,
                            "resume_cmd": f"pi --resume {sid}",
                            "state": "idle",
                        }
                    )
        except Exception:
            pass

    # 4. Claude Code (`claude`): ~/.claude/projects/
    claude_dir = home / ".claude" / "projects"
    if claude_dir.is_dir():
        try:
            for pdir in sorted(claude_dir.iterdir(), key=lambda p: p.stat().st_mtime, reverse=True)[
                :40
            ]:
                if not pdir.is_dir():
                    continue
                proj_match = None
                for proj in projects:
                    enc = str(proj.get("path") or "").replace("/", "-").replace("_", "-")
                    if pdir.name == enc or pdir.name.endswith("-" + proj["name"]):
                        proj_match = proj
                        break
                jsonls = sorted(
                    (f for f in pdir.iterdir() if f.is_file() and f.suffix == ".jsonl"),
                    key=lambda p: p.stat().st_mtime,
                    reverse=True,
                )[:5]
                for jf in jsonls:
                    sid = jf.stem
                    raw_head = _read_bounded_text(jf, 16_384)
                    cwd_found = ""
                    title = f"claude {sid[:8]}"
                    for line in raw_head.splitlines()[:10]:
                        try:
                            obj = json.loads(line)
                            if isinstance(obj, dict):
                                if not cwd_found and obj.get("cwd"):
                                    cwd_found = str(obj["cwd"])
                                if obj.get("summary"):
                                    title = str(obj["summary"])
                        except Exception:
                            continue
                    matched = _match_path_to_project(cwd_found, projects) or proj_match
                    try:
                        updated = dt.datetime.fromtimestamp(
                            jf.stat().st_mtime, tz=dt.timezone.utc
                        ).strftime("%Y-%m-%dT%H:%M:%SZ")
                    except Exception:
                        updated = ""
                    sessions.append(
                        {
                            "id": sid,
                            "harness": "claude",
                            "repo_id": matched["id"] if matched else "",
                            "repo_path": matched["path"] if matched else cwd_found,
                            "title": sanitize_cell(title),
                            "updated_at": updated,
                            "resume_cmd": f"claude --resume {sid}",
                            "state": "idle",
                        }
                    )
        except Exception:
            pass

    # 5. Live `tmux` panes (strictly read-only probe)
    tmux_bin = find_binary("tmux")
    if tmux_bin:
        res = run_argv(
            [
                tmux_bin,
                "list-panes",
                "-a",
                "-F",
                "#{session_name}:#{window_index}.#{pane_index}\t#{pane_current_path}\t#{pane_current_command}",
            ],
            timeout=1.5,
        )
        if res["ok"]:
            for line in res["stdout"].splitlines():
                parts = line.split("\t")
                if len(parts) < 2:
                    continue
                pane_id, pane_cwd = parts[0], parts[1]
                pane_cmd = parts[2] if len(parts) >= 3 else "shell"
                matched = _match_path_to_project(pane_cwd, projects)
                sessions.append(
                    {
                        "id": pane_id,
                        "harness": "tmux",
                        "repo_id": matched["id"] if matched else "",
                        "repo_path": matched["path"] if matched else pane_cwd,
                        "title": f"tmux {pane_id} ({pane_cmd})",
                        "updated_at": utc_now_iso(),
                        "resume_cmd": f"tmux attach -t {pane_id.split(':')[0]}",
                        "state": "working",
                    }
                )

    # 6. Live `coppice` panes (strictly read-only probe)
    coppice_bin = find_binary("coppice")
    if coppice_bin:
        res = run_argv([coppice_bin, "pane", "list", "--json"], timeout=1.5)
        if res["ok"] and res["stdout"].strip():
            try:
                parsed = json.loads(res["stdout"])
                rows = parsed if isinstance(parsed, list) else parsed.get("panes", [])
                for row in rows:
                    if not isinstance(row, dict):
                        continue
                    pid = str(row.get("id") or row.get("pane") or "")
                    pcwd = str(row.get("workspace") or row.get("cwd") or "")
                    matched = _match_path_to_project(pcwd, projects)
                    sessions.append(
                        {
                            "id": pid or "pane",
                            "harness": "coppice",
                            "repo_id": matched["id"] if matched else "",
                            "repo_path": matched["path"] if matched else pcwd,
                            "title": str(
                                row.get("label") or row.get("harness") or f"coppice {pid}"
                            ),
                            "updated_at": str(row.get("updated_at") or utc_now_iso()),
                            "resume_cmd": f"coppice attach {pid}" if pid else "coppice",
                            "state": str(row.get("state") or "unknown"),
                        }
                    )
            except Exception:
                pass

    return sessions


def _standalone_probe_stack(root_dir: Path, sessions: list[dict[str, Any]]) -> dict[str, Any]:
    """Probe L0..L4 modular stack wiring status + polite setup commands."""
    home = Path.home()
    daisugi_bin = find_binary("daisugi")
    coppice_bin = find_binary("coppice")

    harness_status: dict[str, dict[str, Any]] = {}
    session_counts: dict[str, int] = {}
    for s in sessions:
        h = str(s.get("harness") or "")
        session_counts[h] = session_counts.get(h, 0) + 1

    store_paths = {
        "agy": home / ".gemini" / "antigravity-cli" / "brain",
        "omp": home / ".omp" / "agent" / "agent.db",
        "pi": home / ".pi" / "agent" / "sessions",
        "claude": home / ".claude" / "projects",
        "codex": home / ".codex",
        "opencode": home / ".local" / "share" / "opencode",
        "tmux": None,
        "coppice": home / ".config" / "coppice",
    }
    for h in HARNESS_ORDER:
        b = find_binary(h)
        sp = store_paths.get(h)
        has_store = bool(sp and sp.exists())
        cnt = session_counts.get(h, 0)
        if cnt > 0 or (b and has_store):
            st = "active"
        elif b or has_store:
            st = "available_unwired"
        else:
            st = "not_installed"
        harness_status[h] = {
            "status": st,
            "binary": b or "",
            "sessions": cnt,
        }

    any_l1_active = any(v["status"] == "active" for v in harness_status.values())
    any_l1_avail = any(v["status"] == "available_unwired" for v in harness_status.values())
    l1_state = (
        "active" if any_l1_active else ("available_unwired" if any_l1_avail else "not_installed")
    )

    # L2 Warden, L3 Pando, L4 Steward
    warden_state = "not_installed"
    pando_state = "not_installed"
    steward_state = "not_installed"
    if daisugi_bin:
        w_res = run_argv([daisugi_bin, "warden", "status", "--json"], timeout=2.0)
        warden_state = "active" if w_res["ok"] else "available_unwired"
        p_res = run_argv([daisugi_bin, "pando", "pending", "--json"], timeout=2.0)
        pando_state = "active" if p_res["ok"] else "available_unwired"
        s_res = run_argv([daisugi_bin, "steward", "inbox", "--json"], timeout=2.0)
        steward_state = "active" if s_res["ok"] else "available_unwired"

    layers = [
        {
            "id": "L0",
            "name": "Folder & Git Atlas",
            "status": "active" if root_dir.is_dir() else "available_unwired",
            "why": "Zero-config spatial map of any folder of git repos with live branch and dirty state.",
            "setup_cmd": f"canopy-tui --root {root_dir}",
        },
        {
            "id": "L1",
            "name": "Agent Harnesses (pi/omp/agy/claude/codex/opencode/tmux)",
            "status": l1_state,
            "why": "Read-only session discovery and 1-key resume across every terminal and IDE agent.",
            "setup_cmd": "canopy-tui --sessions <repo>   # auto-detects installed harnesses",
        },
        {
            "id": "L2",
            "name": "Warden Safety Envelope",
            "status": warden_state,
            "why": "Declarative tool-call guard rails and live blocked-state provenance (never screen scraping).",
            "setup_cmd": f"daisugi warden init --workspace {root_dir} && daisugi install --only warden",
        },
        {
            "id": "L3",
            "name": "Pando R2 Logarithmic Memory",
            "status": pando_state,
            "why": "O(log N) rollup memory with verbatim leaf zoom so no context or decision is lost.",
            "setup_cmd": "daisugi pando follow --dry-run",
        },
        {
            "id": "L4",
            "name": "Pure Stateless Steward",
            "status": steward_state,
            "why": "Idempotent < 7 KiB request dispatch, inbox ledger, and explicit run-once orchestration.",
            "setup_cmd": "daisugi steward inbox --json",
        },
        {
            "id": "COPPICE",
            "name": "Coppice Pane Transport",
            "status": "active" if coppice_bin else "not_installed",
            "why": "Thin terminal multiplexer owning PTYs and warden state; Canopy stays a clean shadow.",
            "setup_cmd": "coppice pane list --json",
        },
    ]

    return {
        "layers": layers,
        "harnesses": harness_status,
        "daisugi_bin": daisugi_bin or "",
        "coppice_bin": coppice_bin or "",
        "probed_at": utc_now_iso(),
    }


# ---------------------------------------------------------------------------
# Unified Data Provider: HTTP Daemon -> canopy_core -> Standalone Fallback
# ---------------------------------------------------------------------------


def _http_json(
    url: str, *, method: str = "GET", body: dict[str, Any] | None = None, timeout: float = 2.0
) -> tuple[bool, Any]:
    data = None
    headers = {"Accept": "application/json"}
    token = os.environ.get("CANOPY_TOKEN", "").strip()
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read(2_000_000).decode("utf-8", "replace")
            return True, json.loads(raw) if raw.strip() else {}
    except Exception as exc:
        return False, {"error": str(exc)}


def _normalize_project(
    raw: dict[str, Any], quarter_lookup: dict[str, dict[str, Any]] | None = None
) -> dict[str, Any]:
    """Normalize schema variations between canopy_core (camelCase), daemon, and fallback."""
    pid = str(
        raw.get("id") or raw.get("repo_id") or slugify_repo_id(str(raw.get("name") or "repo"))
    )
    name = str(raw.get("name") or pid)
    path = str(raw.get("path") or raw.get("repo_path") or "")
    git_block = raw.get("git") if isinstance(raw.get("git"), dict) else {}
    dirty_count = int(
        raw.get("dirty_count", git_block.get("dirty_count", git_block.get("dirtyCount", 0))) or 0
    )
    dirty = bool(
        raw.get("dirty", git_block.get("dirty", git_block.get("isDirty", dirty_count > 0)))
    )
    is_git = bool(
        raw.get(
            "is_git",
            git_block.get(
                "is_git",
                git_block.get("isGitRepo", bool(raw.get("branch") or git_block.get("branch"))),
            ),
        )
    )
    is_bare = bool(raw.get("is_bare", git_block.get("is_bare", git_block.get("isBare", False))))
    branch = str(raw.get("branch") or git_block.get("branch") or "")
    commit = str(
        raw.get("last_commit")
        or git_block.get("commit")
        or git_block.get("last_commit")
        or git_block.get("lastCommitHash")
        or ""
    )
    subject = str(
        raw.get("last_commit_subject")
        or git_block.get("commitSubject")
        or git_block.get("subject")
        or git_block.get("last_commit_subject")
        or ""
    )
    parcel = raw.get("parcel") if isinstance(raw.get("parcel"), dict) else {}
    gx = int(raw.get("gx", parcel.get("gx", 0)) or 0)
    gy = int(raw.get("gy", parcel.get("gy", 0)) or 0)
    raw_qid = str(raw.get("quarterId") or raw.get("quarter_id") or raw.get("quarter") or "50-59")
    qinfo = (quarter_lookup or {}).get(raw_qid)
    qid = str((qinfo or {}).get("jdBand") or (qinfo or {}).get("id") or raw_qid)
    qname = str(raw.get("quarter_name") or (qinfo or {}).get("name") or raw_qid)
    scount = int(raw.get("session_count", raw.get("active_agents", 0)) or 0)
    return {
        "id": pid,
        "name": name,
        "path": path,
        "quarter_id": qid,
        "quarter_name": qname,
        "gx": gx,
        "gy": gy,
        "is_git": is_git,
        "is_bare": is_bare,
        "branch": branch,
        "dirty": dirty,
        "dirty_count": dirty_count,
        "last_commit": commit,
        "last_commit_subject": subject,
        "session_count": scount,
    }


def _normalize_session(raw: dict[str, Any]) -> dict[str, Any]:
    sid = str(raw.get("id") or raw.get("session_id") or "")
    harness = str(raw.get("harness") or raw.get("tool") or "unknown")
    return {
        "id": sid,
        "harness": harness,
        "repo_id": str(raw.get("repo_id") or raw.get("project_id") or ""),
        "repo_path": str(raw.get("repo_path") or raw.get("cwd") or raw.get("workspace") or ""),
        "title": sanitize_cell(
            raw.get("title") or raw.get("summary") or raw.get("preview") or f"{harness} {sid[:8]}"
        ),
        "updated_at": str(raw.get("updated_at") or raw.get("timestamp") or ""),
        "resume_cmd": str(
            raw.get("resume_cmd") or raw.get("resume_command") or raw.get("command") or ""
        ),
        "deep_ref": str(raw.get("deep_ref") or raw.get("uri") or ""),
        "state": str(raw.get("state") or "idle"),
    }


def _normalize_stack(raw: Any, root_dir: Path) -> dict[str, Any]:
    if not isinstance(raw, dict):
        return _standalone_probe_stack(root_dir, [])
    layers_raw = raw.get("layers") or raw.get("modules") or []
    layers: list[dict[str, Any]] = []
    if isinstance(layers_raw, dict):
        for k, v in layers_raw.items():
            if isinstance(v, dict):
                cmds = v.get("commands") or v.get("setup_commands") or []
                layers.append(
                    {
                        "id": str(v.get("level") or v.get("id") or k),
                        "module_id": str(v.get("id") or k),
                        "name": str(v.get("name") or k),
                        "status": str(v.get("status") or "not_installed"),
                        "summary": str(v.get("summary") or ""),
                        "why": str(
                            v.get("why_it_helps") or v.get("why") or v.get("description") or ""
                        ),
                        "setup_cmd": str(
                            v.get("setup_cmd")
                            or v.get("setup")
                            or (cmds[0] if isinstance(cmds, list) and cmds else "")
                        ),
                    }
                )
    elif isinstance(layers_raw, list):
        for item in layers_raw:
            if isinstance(item, dict):
                cmds = item.get("commands") or item.get("setup_commands") or []
                cmd_str = str(
                    item.get("setup_cmd")
                    or item.get("setup")
                    or (cmds[0] if isinstance(cmds, list) and cmds else "")
                )
                layers.append(
                    {
                        "id": str(item.get("level") or item.get("layer") or item.get("id") or "L?"),
                        "module_id": str(item.get("id") or item.get("level") or "layer"),
                        "name": str(
                            item.get("name") or item.get("title") or item.get("id") or "Layer"
                        ),
                        "status": str(item.get("status") or "not_installed"),
                        "summary": str(item.get("summary") or ""),
                        "why": str(
                            item.get("why_it_helps")
                            or item.get("why")
                            or item.get("description")
                            or ""
                        ),
                        "setup_cmd": cmd_str,
                    }
                )
    if not layers:
        return _standalone_probe_stack(root_dir, [])
    raw_harnesses = raw.get("harnesses")
    harnesses: dict[str, dict[str, Any]] = {}
    if isinstance(raw_harnesses, dict):
        harnesses = raw_harnesses
    elif isinstance(raw_harnesses, list):
        for hitem in raw_harnesses:
            if isinstance(hitem, dict):
                key = str(
                    hitem.get("binary") or hitem.get("harness") or hitem.get("id") or ""
                ).replace("harness_", "")
                if key:
                    harnesses[key] = {
                        "status": str(hitem.get("status") or "not_installed"),
                        "binary": str(hitem.get("binary") or ""),
                        "sessions": int(hitem.get("session_count", hitem.get("sessions", 0)) or 0),
                    }
    return {
        "layers": layers,
        "harnesses": harnesses,
        "daisugi_bin": str(raw.get("daisugi_bin") or find_binary("daisugi") or ""),
        "coppice_bin": str(raw.get("coppice_bin") or find_binary("coppice") or ""),
        "probed_at": str(raw.get("generated_at") or raw.get("probed_at") or utc_now_iso()),
    }


class CanopyDataProvider:
    """Shares canopy_core or HTTP canopy_daemon.py with graceful standalone fallback."""

    def __init__(
        self,
        *,
        root_dir: Path,
        state_dir: Path,
        daemon_url: str | None = None,
        gui_url: str | None = None,
        explicit_local: bool = False,
        offline: bool = False,
    ) -> None:
        self.root_dir = root_dir.expanduser()
        self.state_dir = state_dir.expanduser()
        self.daemon_url = daemon_url.rstrip("/") if daemon_url else None
        self.gui_url = (gui_url or daemon_url or DEFAULT_DAEMON_URL).rstrip("/")
        self.explicit_local = explicit_local
        self.offline = offline
        self.backend = "standalone"
        self._core_mods: dict[str, Any] = {}
        self._daemon_live = False

        self._load_canopy_core()
        self._probe_daemon()

    def _load_canopy_core(self) -> None:
        for mod_name in ("world", "adapters", "setup_wizard", "focus"):
            try:
                mod = __import__(f"canopy_core.{mod_name}", fromlist=[mod_name])
                self._core_mods[mod_name] = mod
            except Exception:
                continue
        if self._core_mods:
            self.backend = "canopy_core"

    def _probe_daemon(self) -> None:
        if self.offline:
            return
        # Only auto-probe default :8096 if user did not pass an isolated --root/--state-dir.
        candidate = self.daemon_url
        if not candidate and not self.explicit_local:
            candidate = DEFAULT_DAEMON_URL
        if not candidate:
            return
        ok, payload = _http_json(f"{candidate}/api/health", timeout=0.35)
        if ok and isinstance(payload, dict) and payload.get("ok", True):
            self.daemon_url = candidate
            self.gui_url = candidate
            self._daemon_live = True
            self.backend = "daemon"

    def load_world(self) -> dict[str, Any]:
        if self._daemon_live and self.daemon_url:
            ok, data = _http_json(f"{self.daemon_url}/api/world", timeout=3.0)
            if ok and isinstance(data, dict):
                return self._normalize_world(data)
            self._daemon_live = False
            self.backend = "canopy_core" if self._core_mods else "standalone"

        wmod = self._core_mods.get("world")
        if wmod is not None:
            for fn_name in ("scan_world", "build_world", "discover_world", "load_world"):
                fn = getattr(wmod, fn_name, None)
                if callable(fn):
                    try:
                        data = fn(self.root_dir)
                        if isinstance(data, dict):
                            return self._normalize_world(data)
                    except TypeError:
                        try:
                            data = fn(str(self.root_dir))
                            if isinstance(data, dict):
                                return self._normalize_world(data)
                        except Exception:
                            pass
                    except Exception:
                        pass

        return _standalone_scan_world(self.root_dir)

    def _normalize_world(self, raw: dict[str, Any]) -> dict[str, Any]:
        quarter_lookup: dict[str, dict[str, Any]] = {}
        quarters_map: dict[str, dict[str, Any]] = {}
        for q in raw.get("quarters") or []:
            if isinstance(q, dict) and q.get("id"):
                raw_qid = str(q["id"])
                band = str(q.get("jdBand") or raw_qid)
                quarter_lookup[raw_qid] = q
                quarters_map[band] = {
                    "id": band,
                    "name": str(q.get("name") or band),
                    "count": int(q.get("buildingCount", q.get("count", 0)) or 0),
                }
        raw_projects = (
            raw.get("entries")
            or raw.get("projects")
            or raw.get("buildings")
            or raw.get("repos")
            or []
        )
        projects = [
            _normalize_project(p, quarter_lookup) for p in raw_projects if isinstance(p, dict)
        ]
        for p in projects:
            qid = p["quarter_id"]
            if qid not in quarters_map:
                quarters_map[qid] = {"id": qid, "name": p["quarter_name"], "count": 0}
        for qid, qobj in quarters_map.items():
            qobj["count"] = sum(1 for item in projects if item["quarter_id"] == qid)
        return {
            "root": str(raw.get("rootDir") or raw.get("root") or self.root_dir),
            "mode": str(raw.get("worldMode") or raw.get("mode") or "plain"),
            "quarters": sorted(
                (q for q in quarters_map.values() if q["count"] > 0 or not projects),
                key=lambda x: x["id"],
            ),
            "projects": projects,
            "scanned_at": str(raw.get("generatedAt") or raw.get("scanned_at") or utc_now_iso()),
        }

    def load_sessions(
        self, projects: list[dict[str, Any]], repo_id: str | None = None
    ) -> list[dict[str, Any]]:
        if self._daemon_live and self.daemon_url:
            q = f"?repo={urllib.parse.quote(repo_id)}" if repo_id else ""
            ok, data = _http_json(f"{self.daemon_url}/api/sessions{q}", timeout=3.0)
            if ok:
                rows = (
                    data
                    if isinstance(data, list)
                    else (data.get("sessions", []) if isinstance(data, dict) else [])
                )
                return [_normalize_session(s) for s in rows if isinstance(s, dict)]

        amod = self._core_mods.get("adapters")
        if amod is not None:
            if repo_id and callable(getattr(amod, "discover_sessions_for_repo", None)):
                try:
                    proj = self.resolve_project(projects, repo_id)
                    res = amod.discover_sessions_for_repo(
                        proj["id"] if proj else repo_id,
                        world_entries=projects,
                    )
                    rows = (
                        res
                        if isinstance(res, list)
                        else (res.get("sessions", []) if isinstance(res, dict) else [])
                    )
                    return [_normalize_session(s) for s in rows if isinstance(s, dict)]
                except Exception:
                    pass
            for fn_name in (
                "discover_all_sessions",
                "discover_sessions",
                "list_sessions",
                "scan_sessions",
                "get_sessions",
            ):
                fn = getattr(amod, fn_name, None)
                if callable(fn):
                    for call_args in (
                        ((), {"world_entries": projects}),
                        ((), {"entries": projects}),
                        ((), {"projects": projects}),
                        ((projects,), {}),
                        ((), {}),
                    ):
                        try:
                            res = fn(*call_args[0], **call_args[1])
                            rows = (
                                res
                                if isinstance(res, list)
                                else (res.get("sessions", []) if isinstance(res, dict) else [])
                            )
                            norm = [_normalize_session(s) for s in rows if isinstance(s, dict)]
                            if repo_id:
                                norm = self._filter_sessions_for_repo(norm, projects, repo_id)
                            return norm
                        except TypeError:
                            continue
                        except Exception:
                            break

        all_sessions = _standalone_discover_sessions(projects)
        if repo_id:
            return self._filter_sessions_for_repo(all_sessions, projects, repo_id)
        return all_sessions

    def _filter_sessions_for_repo(
        self,
        sessions: list[dict[str, Any]],
        projects: list[dict[str, Any]],
        repo_query: str,
    ) -> list[dict[str, Any]]:
        proj = self.resolve_project(projects, repo_query)
        target_id = proj["id"].lower() if proj else repo_query.lower()
        target_path = os.path.normpath(proj["path"]) if (proj and proj.get("path")) else ""
        out: list[dict[str, Any]] = []
        for s in sessions:
            s_rid = str(s.get("repo_id") or "").lower()
            s_path = os.path.normpath(str(s.get("repo_path") or "")) if s.get("repo_path") else ""
            if s_rid == target_id or (
                target_path and (s_path == target_path or s_path.startswith(target_path + os.sep))
            ):
                out.append(s)
        return out

    def load_stack(self, sessions: list[dict[str, Any]]) -> dict[str, Any]:
        if self._daemon_live and self.daemon_url:
            ok, data = _http_json(f"{self.daemon_url}/api/stack", timeout=3.0)
            if ok and isinstance(data, dict):
                return _normalize_stack(data, self.root_dir)

        smod = self._core_mods.get("setup_wizard")
        if smod is not None:
            counts: dict[str, int] = {}
            for s in sessions:
                h = str(s.get("harness") or "")
                if h:
                    counts[h] = counts.get(h, 0) + 1
            for fn_name in (
                "build_stack_wiring",
                "probe_stack",
                "inspect_stack",
                "get_stack_wiring",
            ):
                fn = getattr(smod, fn_name, None)
                if callable(fn):
                    for call_args in (
                        ((self.root_dir,), {"session_counts": counts}),
                        ((self.root_dir,), {}),
                        ((), {}),
                    ):
                        try:
                            data = fn(*call_args[0], **call_args[1])
                            if isinstance(data, dict):
                                return _normalize_stack(data, self.root_dir)
                        except TypeError:
                            continue
                        except Exception:
                            break

        return _standalone_probe_stack(self.root_dir, sessions)

    def read_focus(self) -> dict[str, Any]:
        if self._daemon_live and self.daemon_url:
            ok, data = _http_json(f"{self.daemon_url}/api/focus", timeout=1.5)
            if ok and isinstance(data, dict):
                inner = data.get("focus") if isinstance(data.get("focus"), dict) else data
                if inner.get("repo_id") or inner.get("session_id"):
                    return normalize_focus_dict(inner, default_source="gui")

        fmod = self._core_mods.get("focus")
        if fmod is not None:
            store_cls = getattr(fmod, "FocusStore", None)
            if store_cls is not None:
                try:
                    data = store_cls(self.state_dir).read()
                    if isinstance(data, dict):
                        return normalize_focus_dict(data, default_source="gui")
                except Exception:
                    pass
            for fn_name in ("read_focus", "load_focus"):
                fn = getattr(fmod, fn_name, None)
                if callable(fn):
                    try:
                        data = fn(self.state_dir)
                        if isinstance(data, dict):
                            return normalize_focus_dict(data, default_source="gui")
                    except Exception:
                        pass

        return read_focus_file(self.state_dir)

    def write_focus(self, payload: dict[str, Any]) -> dict[str, Any]:
        written: dict[str, Any] | None = None
        fmod = self._core_mods.get("focus")
        if fmod is not None:
            store_cls = getattr(fmod, "FocusStore", None)
            if store_cls is not None:
                try:
                    res = store_cls(self.state_dir).write(
                        payload, source=str(payload.get("source") or "tui")
                    )
                    if isinstance(res, dict):
                        written = normalize_focus_dict(
                            res, default_source=str(payload.get("source") or "tui")
                        )
                except Exception:
                    pass
            if written is None:
                for fn_name in ("write_focus", "save_focus"):
                    fn = getattr(fmod, fn_name, None)
                    if callable(fn):
                        try:
                            res = fn(self.state_dir, payload)
                            if isinstance(res, dict):
                                written = normalize_focus_dict(
                                    res, default_source=str(payload.get("source") or "tui")
                                )
                                break
                        except Exception:
                            pass
        if written is None:
            written = write_focus_file(self.state_dir, payload)

        if self._daemon_live and self.daemon_url:
            _http_json(f"{self.daemon_url}/api/focus", method="POST", body=written, timeout=1.5)
        return written

    def pando_zoom(self, key: str, depth: int = 1) -> dict[str, Any]:
        clean_key = key.strip()
        if not clean_key:
            return {"ok": False, "error": "Pando key is required"}
        if self._daemon_live and self.daemon_url:
            q = urllib.parse.urlencode({"key": clean_key, "depth": max(0, int(depth))})
            ok, data = _http_json(f"{self.daemon_url}/api/pando/zoom?{q}", timeout=3.0)
            if ok and isinstance(data, dict):
                return data
        daisugi_bin = find_binary("daisugi")
        if not daisugi_bin:
            return {
                "ok": False,
                "unwired": True,
                "layer": "L3",
                "error": "Pando R2 is not installed on this machine (L3 optional).",
                "setup_cmd": "daisugi pando pending --json",
            }
        res = run_argv(
            [daisugi_bin, "pando", "zoom", "--key", clean_key, "--depth", str(max(0, int(depth)))],
            timeout=4.0,
        )
        return {
            "ok": res["ok"],
            "key": clean_key,
            "depth": max(0, int(depth)),
            "stdout": res["stdout"],
            "stderr": res["stderr"],
            "error": res.get("error", ""),
        }

    def steward_send(
        self,
        message: str,
        *,
        repo_id: str = "",
        request_id: str | None = None,
        dry_run: bool = False,
    ) -> dict[str, Any]:
        raw_bytes = message.encode("utf-8")
        if not message.strip():
            return {"ok": False, "error": "Message cannot be empty"}
        if len(raw_bytes) > MAX_STEWARD_BYTES:
            return {
                "ok": False,
                "rejected": True,
                "error": f"Payload {len(raw_bytes)} B exceeds strict {MAX_STEWARD_BYTES} B Pure Steward limit",
            }
        req_id = request_id or f"canopy-tui-{uuid.uuid4().hex[:12]}"
        body_text = f"[{repo_id}] {message}" if repo_id else message
        if len(body_text.encode("utf-8")) > MAX_STEWARD_BYTES:
            return {
                "ok": False,
                "rejected": True,
                "error": f"Prefixed payload exceeds strict {MAX_STEWARD_BYTES} B Pure Steward limit",
            }
        daisugi_bin = find_binary("daisugi")
        argv = [
            daisugi_bin or "daisugi",
            "steward",
            "send",
            "--from",
            "canopy",
            "--source",
            "owner",
            "--request-id",
            req_id,
            "--",
            body_text,
        ]
        if dry_run:
            return {
                "ok": True,
                "dry_run": True,
                "request_id": req_id,
                "bytes": len(body_text.encode("utf-8")),
                "command": argv,
            }
        if self._daemon_live and self.daemon_url:
            ok, data = _http_json(
                f"{self.daemon_url}/api/steward/send",
                method="POST",
                body={"text": body_text, "repo_id": repo_id, "request_id": req_id},
                timeout=5.0,
            )
            if ok and isinstance(data, dict):
                return data
        if not daisugi_bin:
            return {
                "ok": False,
                "unwired": True,
                "layer": "L4",
                "error": "Pure Steward is not installed on this machine (L4 optional).",
                "setup_cmd": "daisugi steward inbox --json",
            }
        res = run_argv(argv, timeout=5.0)
        return {
            "ok": res["ok"],
            "request_id": req_id,
            "bytes": len(body_text.encode("utf-8")),
            "stdout": res["stdout"],
            "stderr": res["stderr"],
            "error": res.get("error", ""),
        }

    @staticmethod
    def resolve_project(projects: list[dict[str, Any]], query: str) -> dict[str, Any] | None:
        q = query.strip()
        if not q:
            return None
        q_low = q.lower()
        q_norm = os.path.normpath(q)
        for p in projects:
            if (
                p["id"].lower() == q_low
                or p["name"].lower() == q_low
                or os.path.normpath(p["path"]) == q_norm
            ):
                return p
        for p in projects:
            if q_low in p["id"].lower() or q_low in p["name"].lower():
                return p
        return None


# ---------------------------------------------------------------------------
# Pure Layout & Swiss-Terminal Renderer (Shared by `--render-ansi` and TUI)
# ---------------------------------------------------------------------------


class ANSI:
    RESET = "\x1b[0m"
    BOLD = "\x1b[1m"
    DIM = "\x1b[2m"
    REVERSE = "\x1b[7m"
    FG_AMBER = "\x1b[38;5;214m"
    FG_GREEN = "\x1b[38;5;78m"
    FG_CYAN = "\x1b[38;5;81m"
    FG_MUTED = "\x1b[38;5;245m"
    FG_PAPER = "\x1b[38;5;252m"
    FG_ACCENT = "\x1b[38;5;180m"
    BG_HEADER = "\x1b[48;5;236m"
    BG_SELECT = "\x1b[48;5;238m"


class ShadowState:
    """In-memory UI state for interactive curses TUI and static ANSI snapshots."""

    def __init__(self, provider: CanopyDataProvider) -> None:
        self.provider = provider
        self.world: dict[str, Any] = {}
        self.projects: list[dict[str, Any]] = []
        self.sessions: list[dict[str, Any]] = []
        self.stack: dict[str, Any] = {}
        self.focus: dict[str, Any] = {}

        self.active_pane = 0  # 0=Projects, 1=Sessions, 2=Stack/Handoff
        self.search_query = ""
        self.searching = False
        self.selected_project_idx = 0
        self.selected_session_idx = 0
        self.selected_layer_idx = 0
        self.status_message = "Ready. Press g to hand off to Isometric GUI, w to wire L0-L4."
        self.overlay_mode: str | None = None  # None | 'wire' | 'pando' | 'steward' | 'help'
        self.pando_result: dict[str, Any] | None = None
        self.refresh()

    def refresh(self) -> None:
        self.world = self.provider.load_world()
        self.projects = list(self.world.get("projects") or [])
        self.sessions = self.provider.load_sessions(self.projects)
        # Attach live session counts onto each project using the exact same
        # matching rule as current_sessions() so left and center never disagree.
        for p in self.projects:
            pid = p["id"].lower()
            ppath = os.path.normpath(p["path"]) if p.get("path") else ""
            matched = sum(
                1
                for s in self.sessions
                if str(s.get("repo_id") or "").lower() == pid
                or (
                    ppath
                    and s.get("repo_path")
                    and os.path.normpath(str(s["repo_path"])).startswith(ppath)
                )
            )
            p["session_count"] = matched
        self.stack = self.provider.load_stack(self.sessions)
        self.focus = self.provider.read_focus()
        self._clamp_indices()

    def filtered_projects(self) -> list[dict[str, Any]]:
        if not self.search_query.strip():
            return self.projects
        q = self.search_query.strip().lower()
        return [
            p
            for p in self.projects
            if q in p["name"].lower()
            or q in p["id"].lower()
            or q in p["quarter_name"].lower()
            or q in p["branch"].lower()
        ]

    def current_project(self) -> dict[str, Any] | None:
        items = self.filtered_projects()
        if not items:
            return None
        idx = max(0, min(self.selected_project_idx, len(items) - 1))
        self.selected_project_idx = idx
        return items[idx]

    def current_sessions(self) -> list[dict[str, Any]]:
        proj = self.current_project()
        if not proj:
            return []
        pid = proj["id"].lower()
        ppath = os.path.normpath(proj["path"]) if proj.get("path") else ""
        matched = [
            s
            for s in self.sessions
            if str(s.get("repo_id") or "").lower() == pid
            or (
                ppath
                and s.get("repo_path")
                and os.path.normpath(str(s["repo_path"])).startswith(ppath)
            )
        ]
        return matched

    def current_session(self) -> dict[str, Any] | None:
        items = self.current_sessions()
        if not items:
            return None
        idx = max(0, min(self.selected_session_idx, len(items) - 1))
        self.selected_session_idx = idx
        return items[idx]

    def _clamp_indices(self) -> None:
        fprojs = self.filtered_projects()
        if fprojs:
            self.selected_project_idx = max(0, min(self.selected_project_idx, len(fprojs) - 1))
        else:
            self.selected_project_idx = 0
        csess = self.current_sessions()
        if csess:
            self.selected_session_idx = max(0, min(self.selected_session_idx, len(csess) - 1))
        else:
            self.selected_session_idx = 0
        layers = self.stack.get("layers") or []
        if layers:
            self.selected_layer_idx = max(0, min(self.selected_layer_idx, len(layers) - 1))

    def select_by_focus(self, focus: dict[str, Any]) -> bool:
        target_id = str(focus.get("repo_id") or "").strip()
        target_path = str(focus.get("repo_path") or "").strip()
        if not target_id and not target_path:
            return False
        self.search_query = ""
        found_idx = -1
        for i, p in enumerate(self.projects):
            if target_id and (
                p["id"].lower() == target_id.lower() or p["name"].lower() == target_id.lower()
            ):
                found_idx = i
                break
            if target_path and os.path.normpath(p["path"]) == os.path.normpath(target_path):
                found_idx = i
                break
        if found_idx < 0:
            return False
        self.selected_project_idx = found_idx
        self.selected_session_idx = 0
        sid = str(focus.get("session_id") or "").strip()
        if sid:
            for j, s in enumerate(self.current_sessions()):
                if s["id"] == sid:
                    self.selected_session_idx = j
                    break
        return True

    def handoff_to_gui(self) -> tuple[dict[str, Any], str]:
        proj = self.current_project()
        sess = self.current_session()
        payload = {
            "version": 1,
            "repo_id": proj["id"] if proj else "",
            "repo_path": proj["path"] if proj else "",
            "harness": sess["harness"] if sess else "",
            "session_id": sess["id"] if sess else "",
            "pando_key": str(self.focus.get("pando_key") or ""),
            "source": "tui",
        }
        self.focus = self.provider.write_focus(payload)
        link = build_gui_deep_link(self.focus, self.provider.gui_url)
        self.status_message = f"GUI handoff saved -> {link}"
        return self.focus, link

    def sync_from_gui(self) -> tuple[bool, dict[str, Any]]:
        self.focus = self.provider.read_focus()
        ok = self.select_by_focus(self.focus)
        if ok:
            sid_txt = f" [{self.focus['session_id'][:12]}]" if self.focus.get("session_id") else ""
            self.status_message = f"Synced from GUI -> {self.focus['repo_id']}{sid_txt}"
        else:
            self.status_message = "No matching focus in focus.json yet."
        return ok, self.focus


def _layer_badge(status: str) -> tuple[str, str]:
    if status == "active":
        return "✓", "active"
    if status == "available_unwired":
        return "○", "unwired"
    return "·", "optional"


def _build_box(
    title: str,
    lines: list[tuple[str, str]],
    width: int,
    height: int,
    *,
    focused: bool = False,
    use_color: bool = True,
) -> list[str]:
    """Render an exact width x height box with Swiss-terminal borders."""
    if width < 4 or height < 3:
        return [pad_text(title, max(1, width))] * max(1, height)
    inner_w = width - 2
    inner_h = height - 2
    tl, tr, bl, br, hz, vt = (
        ("┏", "┓", "┗", "┛", "━", "┃") if focused else ("┌", "┐", "└", "┘", "─", "│")
    )
    b_col = (
        (ANSI.FG_CYAN + ANSI.BOLD)
        if (focused and use_color)
        else (ANSI.FG_MUTED if use_color else "")
    )
    rst = ANSI.RESET if use_color else ""

    title_txt = clip_text(f" {title} ", max(0, inner_w - 2))
    rem = max(0, inner_w - display_width(title_txt))
    top_border = f"{b_col}{tl}{hz}{rst}{ANSI.BOLD if use_color else ''}{title_txt}{rst}{b_col}{hz * max(0, rem - 1)}{tr}{rst}"
    # Guard exact border width when rem == 0
    if rem == 0:
        top_border = f"{b_col}{tl}{rst}{clip_text(title, inner_w)}{b_col}{tr}{rst}"

    out = [top_border]
    for i in range(inner_h):
        if i < len(lines):
            raw_txt, style = lines[i]
            cell = pad_text(raw_txt, inner_w)
            if use_color and style:
                out.append(f"{b_col}{vt}{rst}{style}{cell}{rst}{b_col}{vt}{rst}")
            else:
                out.append(f"{b_col}{vt}{rst}{cell}{b_col}{vt}{rst}")
        else:
            out.append(f"{b_col}{vt}{rst}{' ' * inner_w}{b_col}{vt}{rst}")
    out.append(f"{b_col}{bl}{hz * inner_w}{br}{rst}")
    return out


def _compose_left_lines(
    state: ShadowState, inner_w: int, inner_h: int, use_color: bool
) -> list[tuple[str, str]]:
    lines: list[tuple[str, str]] = []
    search_prefix = (
        f"/{state.search_query}_"
        if state.searching
        else (f"Filter: {state.search_query}" if state.search_query else "Search: press /")
    )
    lines.append(
        (search_prefix, ANSI.FG_CYAN if (state.searching or state.search_query) else ANSI.FG_MUTED)
    )

    fprojs = state.filtered_projects()
    if not fprojs:
        lines.append(("(no matching projects)", ANSI.FG_MUTED))
        return lines

    # Group display with quarter headers while keeping selected project in view.
    rows: list[tuple[str, str, int]] = []  # (text, style, proj_idx or -1)
    last_q = None
    for idx, p in enumerate(fprojs):
        qkey = f"{p['quarter_id']} {p['quarter_name']}"
        if qkey != last_q:
            rows.append(
                (f"[{p['quarter_id']}] {p['quarter_name']}", ANSI.FG_ACCENT + ANSI.BOLD, -1)
            )
            last_q = qkey
        if p["is_git"]:
            dot = "●" if p["dirty"] else "✓"
            dot_style = ANSI.FG_AMBER if p["dirty"] else ANSI.FG_GREEN
        else:
            dot = "○"
            dot_style = ANSI.FG_MUTED
        sc = p.get("session_count", 0)
        badge = f" [{sc}]" if sc > 0 else ""
        cursor = ">" if idx == state.selected_project_idx else " "
        name_budget = max(4, inner_w - len(badge) - 4)
        row_txt = f"{cursor}{dot} {clip_text(p['name'], name_budget)}{badge}"
        style = (
            (ANSI.BG_SELECT + ANSI.BOLD + dot_style)
            if idx == state.selected_project_idx
            else dot_style
        )
        rows.append((row_txt, style, idx))

    avail = max(1, inner_h - len(lines))
    sel_row = next(
        (r_i for r_i, (_, _, pi) in enumerate(rows) if pi == state.selected_project_idx), 0
    )
    start = max(0, min(sel_row - avail // 2, max(0, len(rows) - avail)))
    for txt, st, _ in rows[start : start + avail]:
        lines.append((txt, st))
    return lines


def _compose_center_lines(
    state: ShadowState, inner_w: int, inner_h: int, use_color: bool
) -> list[tuple[str, str]]:
    lines: list[tuple[str, str]] = []
    proj = state.current_project()
    if not proj:
        lines.append(("Select a project to inspect sessions & memory.", ANSI.FG_MUTED))
        return lines

    # Project header block
    git_tag = (
        f"● dirty ({proj['dirty_count']})"
        if proj["dirty"]
        else ("✓ clean" if proj["is_git"] else "○ plain dir")
    )
    branch_str = proj["branch"] or "no-git"
    lines.append((f"{proj['name']}  parcel ({proj['gx']},{proj['gy']})", ANSI.BOLD + ANSI.FG_PAPER))
    lines.append(
        (
            f"git: {branch_str}  {git_tag}  {proj['last_commit']}",
            ANSI.FG_AMBER if proj["dirty"] else ANSI.FG_GREEN,
        )
    )
    if proj.get("last_commit_subject"):
        lines.append((f"tip: {proj['last_commit_subject']}", ANSI.FG_MUTED))
    lines.append((f"path: {proj['path']}", ANSI.FG_MUTED))
    lines.append(("-" * max(1, inner_w), ANSI.FG_MUTED))

    # Sessions section
    csess = state.current_sessions()
    lines.append(
        (f"Sessions ({len(csess)})  [r:resume  z:pando  s:steward]", ANSI.FG_CYAN + ANSI.BOLD)
    )
    if not csess:
        lines.append(("  No active L1 harness sessions for this repo.", ANSI.FG_MUTED))
        lines.append(("  L0 works standalone; wire pi/omp/agy/claude with w.", ANSI.FG_MUTED))
    else:
        max_rows = max(2, inner_h - len(lines) - 3)
        start = max(
            0, min(state.selected_session_idx - max_rows // 2, max(0, len(csess) - max_rows))
        )
        for idx in range(start, min(len(csess), start + max_rows)):
            s = csess[idx]
            cur = ">" if idx == state.selected_session_idx else " "
            age = relative_age(s.get("updated_at"))
            tag = f"[{s['harness']}]"
            title_budget = max(6, inner_w - len(tag) - len(age) - 5)
            row = f"{cur}{tag} {clip_text(s['title'], title_budget)} {age}"
            style = (
                (ANSI.BG_SELECT + ANSI.BOLD + ANSI.FG_CYAN)
                if idx == state.selected_session_idx
                else ANSI.FG_PAPER
            )
            lines.append((row, style))

        sel_s = state.current_session()
        if sel_s and len(lines) < inner_h - 1:
            lines.append(("-" * max(1, inner_w), ANSI.FG_MUTED))
            lines.append(
                (
                    f"Resume: {sel_s.get('resume_cmd') or sel_s.get('deep_ref') or sel_s['id']}",
                    ANSI.FG_ACCENT,
                )
            )
            if sel_s.get("deep_ref") and len(lines) < inner_h:
                lines.append((f"Ref:    {sel_s['deep_ref']}", ANSI.FG_MUTED))

    return lines


def _compose_right_lines(
    state: ShadowState, inner_w: int, inner_h: int, use_color: bool, compact: bool = False
) -> list[tuple[str, str]]:
    lines: list[tuple[str, str]] = []
    layers = state.stack.get("layers") or []
    if compact:
        # 80x24 bottom dock layout (ultra crisp 2-3 lines)
        pills: list[str] = []
        for lay in layers:
            icon, _ = _layer_badge(str(lay.get("status") or ""))
            pills.append(f"{lay['id']}:{icon}")
        lines.append(("Stack: " + "  ".join(pills) + "   [w:Setup Helper]", ANSI.FG_PAPER))
        link = build_gui_deep_link(
            {
                "repo_id": state.current_project()["id"]
                if state.current_project()
                else state.focus.get("repo_id", ""),
                "session_id": state.current_session()["id"]
                if state.current_session()
                else state.focus.get("session_id", ""),
            },
            state.provider.gui_url,
        )
        lines.append((f"GUI Handoff [g]: {link}", ANSI.FG_CYAN))
        return lines

    lines.append(("Modular Stack (L0..L4)  [w:Wire]", ANSI.FG_ACCENT + ANSI.BOLD))
    for idx, lay in enumerate(layers):
        icon, label = _layer_badge(str(lay.get("status") or ""))
        style = (
            ANSI.FG_GREEN
            if label == "active"
            else (ANSI.FG_AMBER if label == "unwired" else ANSI.FG_MUTED)
        )
        if state.active_pane == 2 and idx == state.selected_layer_idx:
            style = ANSI.BG_SELECT + ANSI.BOLD + style
        name_budget = max(4, inner_w - len(lay["id"]) - len(label) - 5)
        lines.append((f"{icon} {lay['id']} {clip_text(lay['name'], name_budget)} {label}", style))

    # Harness mini summary
    harnesses = state.stack.get("harnesses") or {}
    if harnesses and len(lines) < inner_h - 4:
        lines.append(("-" * max(1, inner_w), ANSI.FG_MUTED))
        active_h = [
            f"{k}({v.get('sessions', 0)})"
            for k, v in harnesses.items()
            if isinstance(v, dict) and v.get("status") == "active"
        ]
        avail_h = [
            k
            for k, v in harnesses.items()
            if isinstance(v, dict) and v.get("status") == "available_unwired"
        ]
        lines.append(
            (
                f"Active L1: {', '.join(active_h) or 'none'}",
                ANSI.FG_GREEN if active_h else ANSI.FG_MUTED,
            )
        )
        if avail_h and len(lines) < inner_h - 3:
            lines.append((f"Ready L1:  {', '.join(avail_h)}", ANSI.FG_AMBER))

    # Handoff block
    if len(lines) < inner_h - 2:
        lines.append(("-" * max(1, inner_w), ANSI.FG_MUTED))
        proj = state.current_project()
        sess = state.current_session()
        preview_focus = {
            "repo_id": proj["id"] if proj else state.focus.get("repo_id", ""),
            "session_id": sess["id"] if sess else state.focus.get("session_id", ""),
        }
        link = build_gui_deep_link(preview_focus, state.provider.gui_url)
        lines.append(("GUI Handoff [g] / Sync [y]", ANSI.FG_CYAN + ANSI.BOLD))
        lines.append((link, ANSI.FG_PAPER))
        if state.focus.get("repo_id") and len(lines) < inner_h:
            lines.append(
                (
                    f"Last focus ({state.focus.get('source', '-')}): {state.focus['repo_id']}",
                    ANSI.FG_MUTED,
                )
            )
    return lines


def render_ansi_frame(
    state: ShadowState,
    *,
    cols: int = 120,
    rows: int = 36,
    use_color: bool = True,
) -> str:
    """Render a crisp, exact cols x rows ANSI frame of the 3-pane Swiss-terminal TUI."""
    cols = max(60, int(cols))
    rows = max(16, int(rows))

    dirty_total = sum(1 for p in state.projects if p.get("dirty"))
    active_layers = [
        str(l.get("id")) for l in (state.stack.get("layers") or []) if l.get("status") == "active"
    ]
    layer_str = ",".join(active_layers) or "L0"

    # Line 1: Header Bar (compact at < 100 cols so title & version never clip)
    if cols >= 100:
        hdr_left = f" CANOPY SHADOW v{VERSION} | {state.world.get('root', state.provider.root_dir)}"
        hdr_right = f"[{state.provider.backend}] {len(state.projects)} repos ({dirty_total} dirty) | {len(state.sessions)} sess | {layer_str} "
    else:
        hdr_left = f" CANOPY v{VERSION} | {Path(str(state.world.get('root', state.provider.root_dir))).name}"
        hdr_right = f"{len(state.projects)}r {dirty_total}● {len(state.sessions)}s | {layer_str} "
    gap = max(1, cols - display_width(hdr_left) - display_width(hdr_right))
    if display_width(hdr_left) + display_width(hdr_right) + 1 > cols:
        hdr_left = clip_text(hdr_left, max(14, cols - display_width(hdr_right) - 1))
        gap = max(1, cols - display_width(hdr_left) - display_width(hdr_right))
    hdr_plain = clip_text(hdr_left + (" " * gap) + hdr_right, cols)
    hdr_line = (
        f"{ANSI.BG_HEADER}{ANSI.BOLD}{ANSI.FG_PAPER}{pad_text(hdr_plain, cols)}{ANSI.RESET}"
        if use_color
        else pad_text(hdr_plain, cols)
    )

    # Bottom 2 lines: Status feedback + Keybinding Ramp
    status_plain = pad_text(f" {state.status_message}", cols)
    status_line = f"{ANSI.FG_ACCENT}{status_plain}{ANSI.RESET}" if use_color else status_plain
    if cols >= 104:
        keys_raw = " j/k:nav  Tab:pane  /:search  r:resume  z:pando  s:steward  w:wire  g:GUI  y:sync  R:refresh  ?:help  q:quit"
    else:
        keys_raw = " j/k:nav Tab:pane /:find r:res z:pando s:send w:wire g:GUI y:sync q:quit"
    keys_plain = pad_text(keys_raw, cols)
    keys_line = (
        f"{ANSI.BG_HEADER}{ANSI.FG_PAPER}{keys_plain}{ANSI.RESET}" if use_color else keys_plain
    )

    body_h = max(8, rows - 3)
    body_lines: list[str] = []

    if cols >= 100:
        # Wide 3-column Swiss layout
        left_w = max(26, min(44, int(cols * 0.28)))
        right_w = max(30, min(46, int(cols * 0.29)))
        center_w = cols - left_w - right_w
        left_box = _build_box(
            f"Quarters & Projects ({len(state.filtered_projects())})",
            _compose_left_lines(state, left_w - 2, body_h - 2, use_color),
            left_w,
            body_h,
            focused=(state.active_pane == 0),
            use_color=use_color,
        )
        center_box = _build_box(
            "Sessions & Pando Zoom",
            _compose_center_lines(state, center_w - 2, body_h - 2, use_color),
            center_w,
            body_h,
            focused=(state.active_pane == 1),
            use_color=use_color,
        )
        right_box = _build_box(
            "Stack L0-L4 & Handoff",
            _compose_right_lines(state, right_w - 2, body_h - 2, use_color, compact=False),
            right_w,
            body_h,
            focused=(state.active_pane == 2),
            use_color=use_color,
        )
        for r_i in range(body_h):
            body_lines.append(left_box[r_i] + center_box[r_i] + right_box[r_i])
    else:
        # Compact 80x24 layout: 2 top panes + bottom Stack & Handoff dock
        dock_h = 4
        top_h = max(6, body_h - dock_h)
        left_w = max(24, int(cols * 0.36))
        center_w = cols - left_w
        left_box = _build_box(
            f"Projects ({len(state.filtered_projects())})",
            _compose_left_lines(state, left_w - 2, top_h - 2, use_color),
            left_w,
            top_h,
            focused=(state.active_pane == 0),
            use_color=use_color,
        )
        center_box = _build_box(
            "Sessions & Zoom",
            _compose_center_lines(state, center_w - 2, top_h - 2, use_color),
            center_w,
            top_h,
            focused=(state.active_pane == 1),
            use_color=use_color,
        )
        dock_box = _build_box(
            "Stack L0-L4 & GUI Handoff",
            _compose_right_lines(state, cols - 2, dock_h - 2, use_color, compact=True),
            cols,
            dock_h,
            focused=(state.active_pane == 2),
            use_color=use_color,
        )
        for r_i in range(top_h):
            body_lines.append(left_box[r_i] + center_box[r_i])
        body_lines.extend(dock_box)

    frame_lines = [hdr_line] + body_lines + [status_line, keys_line]
    return "\n".join(frame_lines[:rows])


# ---------------------------------------------------------------------------
# Clipboard Helper (Best-Effort, Never Fails)
# ---------------------------------------------------------------------------


def try_copy_clipboard(text: str) -> bool:
    for cmd in (
        ["wl-copy"],
        ["xclip", "-selection", "clipboard"],
        ["xsel", "--clipboard", "--input"],
    ):
        b = find_binary(cmd[0])
        if not b:
            continue
        try:
            proc = subprocess.run(
                [b] + cmd[1:],
                input=text,
                text=True,
                capture_output=True,
                timeout=1.0,
                check=False,
            )
            if proc.returncode == 0:
                return True
        except Exception:
            continue
    return False


# ---------------------------------------------------------------------------
# Interactive Curses TUI
# ---------------------------------------------------------------------------


def _curses_prompt(
    stdscr: Any, prompt: str, initial: str = "", byte_limit: int | None = None
) -> str | None:
    rows, cols = stdscr.getmaxyx()
    buf = list(initial)
    curses.curs_set(1)
    try:
        while True:
            text = "".join(buf)
            bcount = len(text.encode("utf-8"))
            suffix = f"  [{bcount}/{byte_limit} B]" if byte_limit is not None else ""
            line = pad_text(f" {prompt}{text}{suffix}", max(1, cols - 1))
            try:
                stdscr.addstr(max(0, rows - 2), 0, line, curses.A_REVERSE)
                stdscr.move(max(0, rows - 2), min(cols - 2, 1 + len(prompt) + len(text)))
                stdscr.refresh()
            except curses.error:
                pass
            ch = stdscr.getch()
            if ch in (27,):  # ESC
                return None
            if ch in (10, 13, curses.KEY_ENTER):
                return text
            if ch in (curses.KEY_BACKSPACE, 127, 8):
                if buf:
                    buf.pop()
            elif 32 <= ch <= 126:
                buf.append(chr(ch))
    finally:
        try:
            curses.curs_set(0)
        except curses.error:
            pass


def _curses_overlay(stdscr: Any, title: str, body_lines: list[str]) -> None:
    rows, cols = stdscr.getmaxyx()
    box_w = max(40, min(cols - 4, 100))
    box_h = max(8, min(rows - 4, len(body_lines) + 5))
    top = max(1, (rows - box_h) // 2)
    left = max(1, (cols - box_w) // 2)
    inner_w = box_w - 2
    border_top = (
        "┏━ "
        + clip_text(title, inner_w - 4)
        + " "
        + ("━" * max(0, inner_w - display_width(clip_text(title, inner_w - 4)) - 3))
        + "┓"
    )
    border_bot = "┗" + ("━" * inner_w) + "┛"
    try:
        stdscr.addstr(top, left, clip_text(border_top, box_w), curses.A_BOLD)
        for i in range(box_h - 2):
            if i < len(body_lines):
                content = pad_text(" " + body_lines[i], inner_w)
            elif i == box_h - 3:
                content = pad_text(" Press any key to close.", inner_w)
            else:
                content = " " * inner_w
            stdscr.addstr(top + 1 + i, left, "┃" + content + "┃")
        stdscr.addstr(top + box_h - 1, left, clip_text(border_bot, box_w), curses.A_BOLD)
        stdscr.refresh()
    except curses.error:
        pass
    stdscr.getch()


def _run_curses_loop(stdscr: Any, state: ShadowState) -> str | None:
    """Run interactive TUI; returns an optional resume command to print/run after exit."""
    curses.use_default_colors()
    try:
        curses.curs_set(0)
    except curses.error:
        pass
    stdscr.keypad(True)

    color_map = {}
    if curses.has_colors():
        curses.init_pair(1, curses.COLOR_CYAN, -1)
        curses.init_pair(2, curses.COLOR_YELLOW, -1)
        curses.init_pair(3, curses.COLOR_GREEN, -1)
        curses.init_pair(4, curses.COLOR_WHITE, curses.COLOR_BLUE)
        curses.init_pair(5, curses.COLOR_WHITE, -1)
        color_map = {"cyan": 1, "amber": 2, "green": 3, "hdr": 4, "paper": 5}

    while True:
        rows, cols = stdscr.getmaxyx()
        stdscr.erase()
        frame = render_ansi_frame(state, cols=max(60, cols), rows=max(16, rows), use_color=False)
        for r_idx, line in enumerate(frame.splitlines()[:rows]):
            attr = curses.A_NORMAL
            if r_idx == 0 or r_idx == rows - 1:
                attr = curses.A_REVERSE | curses.A_BOLD
            elif r_idx == rows - 2:
                attr = curses.color_pair(color_map.get("amber", 0)) | curses.A_BOLD
            elif line.lstrip().startswith(">"):
                attr = curses.A_BOLD | curses.color_pair(color_map.get("cyan", 0))
            try:
                stdscr.addnstr(r_idx, 0, line, max(1, cols - 1), attr)
            except curses.error:
                pass
        stdscr.refresh()

        ch = stdscr.getch()
        if ch in (ord("q"), ord("Q"), 3):
            return None
        if ch in (9,):  # Tab
            state.active_pane = (state.active_pane + 1) % 3
        elif ch in (ord("h"), curses.KEY_LEFT):
            state.active_pane = max(0, state.active_pane - 1)
        elif ch in (ord("l"), curses.KEY_RIGHT):
            state.active_pane = min(2, state.active_pane + 1)
        elif ch in (ord("j"), curses.KEY_DOWN):
            if state.active_pane == 0:
                state.selected_project_idx += 1
                state.selected_session_idx = 0
            elif state.active_pane == 1:
                state.selected_session_idx += 1
            else:
                state.selected_layer_idx += 1
            state._clamp_indices()
        elif ch in (ord("k"), curses.KEY_UP):
            if state.active_pane == 0:
                state.selected_project_idx -= 1
                state.selected_session_idx = 0
            elif state.active_pane == 1:
                state.selected_session_idx -= 1
            else:
                state.selected_layer_idx -= 1
            state._clamp_indices()
        elif ch == ord("/"):
            state.searching = True
            query = _curses_prompt(stdscr, "Filter repos: ", state.search_query)
            state.searching = False
            if query is not None:
                state.search_query = query
                state.selected_project_idx = 0
                state._clamp_indices()
                state.status_message = (
                    f"Filter: '{query}' ({len(state.filtered_projects())} matches)"
                    if query
                    else "Filter cleared."
                )
        elif ch == 27:  # ESC clears filter
            if state.search_query:
                state.search_query = ""
                state._clamp_indices()
                state.status_message = "Filter cleared."
        elif ch == ord("R"):
            state.refresh()
            state.status_message = (
                f"Refreshed {len(state.projects)} repos and {len(state.sessions)} sessions."
            )
        elif ch == ord("g"):
            _, link = state.handoff_to_gui()
            copied = try_copy_clipboard(link)
            suffix = " (copied to clipboard)" if copied else ""
            state.status_message = f"GUI handoff -> {link}{suffix}"
        elif ch == ord("y"):
            state.sync_from_gui()
        elif ch == ord("r"):
            sess = state.current_session()
            if not sess:
                state.status_message = (
                    "No session selected for this project. Press w to wire L1 harnesses."
                )
            else:
                cmd = sess.get("resume_cmd") or sess.get("deep_ref") or sess["id"]
                copied = try_copy_clipboard(cmd)
                state.handoff_to_gui()
                suffix = " (copied)" if copied else ""
                state.status_message = f"Resume [{sess['harness']}]: {cmd}{suffix}"
        elif ch == ord("w"):
            layers = state.stack.get("layers") or []
            lines = ["Modular Stack Wiring Helper (zero lock-in: wire only what you want):", ""]
            for lay in layers:
                icon, lbl = _layer_badge(str(lay.get("status") or ""))
                lines.append(f"{icon} {lay['id']} - {lay['name']} [{lbl}]")
                if lay.get("why"):
                    lines.append(f"    Why: {lay['why']}")
                if lay.get("setup_cmd"):
                    lines.append(f"    Run: {lay['setup_cmd']}")
                lines.append("")
            _curses_overlay(stdscr, "Modular Stack Wiring (L0..L4)", lines)
        elif ch == ord("z"):
            key = _curses_prompt(stdscr, "Pando zoom key: ", state.focus.get("pando_key", ""))
            if key:
                res = state.provider.pando_zoom(key, depth=1)
                if res.get("ok"):
                    out_lines = (res.get("stdout") or "(empty zoom response)").splitlines()[:24]
                    state.focus = state.provider.write_focus(
                        {**state.focus, "pando_key": key, "source": "tui"}
                    )
                    _curses_overlay(stdscr, f"Pando Zoom: {key}", out_lines)
                    state.status_message = f"Pando zoom loaded for {key}"
                else:
                    msg = [
                        res.get("error") or "Pando zoom unavailable.",
                        "",
                        f"Setup: {res.get('setup_cmd', 'daisugi pando pending --json')}",
                    ]
                    _curses_overlay(stdscr, "Pando R2 (L3 Optional)", msg)
                    state.status_message = res.get("error") or "Pando L3 not wired."
        elif ch == ord("s"):
            proj = state.current_project()
            repo_id = proj["id"] if proj else ""
            msg_text = _curses_prompt(
                stdscr, f"Steward send [{repo_id or 'global'}]: ", "", byte_limit=MAX_STEWARD_BYTES
            )
            if msg_text is not None:
                res = state.provider.steward_send(msg_text, repo_id=repo_id)
                if res.get("ok"):
                    state.status_message = (
                        f"Steward sent ({res.get('bytes', 0)} B, req={res.get('request_id', '')})"
                    )
                else:
                    state.status_message = f"Steward: {res.get('error', 'not wired')}"
        elif ch == ord("?"):
            help_lines = [
                "j / k / Arrows   Move selection in active pane",
                "Tab / h / l      Switch between Projects, Sessions, and Stack panes",
                "/                Live search filter across quarters & repos (Esc clears)",
                "r                Copy resume command for focused session & sync focus.json",
                "z                Pando R2 O(log N) verbatim zoom (L3 optional)",
                "s                Stateless Steward send (< 7168 B cap, L4 optional)",
                "w                Open Modular Stack Wiring Setup Helper (L0..L4)",
                "g                Switch to Isometric GUI (writes focus.json + deep-link)",
                "y                Sync from Isometric GUI (reads focus.json -> jumps here)",
                "R                Refresh git status, sessions, and stack probes",
                "q                Exit Coppice Terminal Shadow",
            ]
            _curses_overlay(stdscr, "Canopy Coppice Shadow - Keybindings", help_lines)


# ---------------------------------------------------------------------------
# Non-Interactive Scriptable CLI Output Formatters
# ---------------------------------------------------------------------------


def _use_stdout_color(no_color_flag: bool, force_ansi: bool = False) -> bool:
    if no_color_flag:
        return False
    if os.environ.get("NO_COLOR", "") != "":
        return False
    if os.environ.get("TERM", "") == "dumb" and not force_ansi:
        return False
    if force_ansi:
        return True
    return sys.stdout.isatty()


def _print_list_human(
    world: dict[str, Any], projects: list[dict[str, Any]], use_color: bool
) -> None:
    print(f"Canopy Atlas: {world.get('root')}  ({len(projects)} projects)")
    print(f"{'QUARTER':<10} {'PARCEL':<9} {'ST':<3} {'PROJECT':<28} {'BRANCH':<16} {'SESS':>4}")
    print("-" * 76)
    for p in projects:
        if p["is_git"]:
            dot = "●" if p["dirty"] else "✓"
            if use_color:
                dot = (
                    (ANSI.FG_AMBER + dot + ANSI.RESET)
                    if p["dirty"]
                    else (ANSI.FG_GREEN + dot + ANSI.RESET)
                )
        else:
            dot = "○"
        parcel = f"({p['gx']},{p['gy']})"
        branch = clip_text(p["branch"] or "-", 16)
        print(
            f"{p['quarter_id']:<10} {parcel:<9} {dot}  {clip_text(p['name'], 28):<28} {branch:<16} {p.get('session_count', 0):>4}"
        )


def _print_stack_human(stack: dict[str, Any], use_color: bool) -> None:
    print("Canopy Modular Stack Wiring (L0..L4, Zero Lock-In)")
    print("-" * 76)
    for lay in stack.get("layers") or []:
        icon, label = _layer_badge(str(lay.get("status") or ""))
        if use_color:
            col = (
                ANSI.FG_GREEN
                if label == "active"
                else (ANSI.FG_AMBER if label == "unwired" else ANSI.FG_MUTED)
            )
            tag = f"{col}{icon} {label:<8}{ANSI.RESET}"
        else:
            tag = f"{icon} {label:<8}"
        print(f"{lay['id']:<8} {tag}  {lay['name']}")
        if lay.get("why"):
            print(f"         Why:   {lay['why']}")
        if label != "active" and lay.get("setup_cmd"):
            print(f"         Setup: {lay['setup_cmd']}")
    harnesses = stack.get("harnesses") or {}
    if harnesses:
        print("-" * 76)
        parts = []
        for h in HARNESS_ORDER:
            info = harnesses.get(h)
            if isinstance(info, dict):
                icon, _ = _layer_badge(str(info.get("status") or ""))
                cnt = int(info.get("sessions", 0) or 0)
                parts.append(f"{h}:{icon}({cnt})")
        print("Harnesses: " + "  ".join(parts))


def _print_sessions_human(repo_query: str, sessions: list[dict[str, Any]]) -> None:
    print(f"Sessions for '{repo_query}' ({len(sessions)} found)")
    if not sessions:
        print("  (none discovered; L0 works standalone, run --stack to see L1 harness wiring)")
        return
    print(f"{'HARNESS':<10} {'AGE':<5} {'SESSION ID':<22} {'TITLE / RESUME'}")
    print("-" * 78)
    for s in sessions:
        age = relative_age(s.get("updated_at"))
        print(
            f"{s['harness']:<10} {age:<5} {clip_text(s['id'], 22):<22} {clip_text(s['title'], 38)}"
        )
        if s.get("resume_cmd"):
            print(f"           resume: {s['resume_cmd']}")


# ---------------------------------------------------------------------------
# Argument Parsing & Entrypoint
# ---------------------------------------------------------------------------


def build_arg_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="canopy-tui",
        description="Canopy Pristine v5.0 - Coppice Terminal Shadow (Swiss-terminal TUI + scriptable CLI).",
        epilog=(
            "Examples:\n"
            "  canopy-tui --root ~/work\n"
            "  canopy-tui --root ~/work --list --json\n"
            "  canopy-tui --stack --json\n"
            "  canopy-tui --focus openDaisugi --session abc123\n"
            "  canopy-tui --sync-from-gui --json\n"
            "  canopy-tui --render-ansi --cols 120 --rows 36"
        ),
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument(
        "--version", action="version", version=f"canopy-tui / coppice_shadow {VERSION}"
    )
    parser.add_argument(
        "--root",
        type=str,
        default=None,
        help="Workspace folder to scan (any plain folder of repos).",
    )
    parser.add_argument(
        "--state-dir", type=str, default=None, help="Isolated state directory for focus.json."
    )
    parser.add_argument(
        "--daemon",
        type=str,
        default=None,
        help="Running canopy_daemon.py URL (e.g. http://127.0.0.1:8096). Set CANOPY_TOKEN to the daemon's token.",
    )
    parser.add_argument(
        "--gui-url",
        type=str,
        default=None,
        help="Base GUI URL for deep-links (default http://127.0.0.1:8096).",
    )
    parser.add_argument(
        "--offline",
        action="store_true",
        help="Do not probe HTTP daemon; use direct canopy_core / standalone mode.",
    )
    parser.add_argument("--json", action="store_true", help="Emit machine-readable JSON on stdout.")
    parser.add_argument("--no-color", action="store_true", help="Disable ANSI color codes.")

    # Non-interactive scriptable modes (intentionally composable, never mutually exclusive).
    parser.add_argument(
        "--list",
        action="store_true",
        help="List discovered quarters, projects, git status, and parcels.",
    )
    parser.add_argument(
        "--stack",
        action="store_true",
        help="Show L0-L4 modular stack wiring status and setup suggestions.",
    )
    parser.add_argument(
        "--sessions",
        metavar="REPO",
        type=str,
        default=None,
        help="List discovered L1 harness sessions for REPO.",
    )
    parser.add_argument(
        "--focus",
        metavar="REPO",
        type=str,
        default=None,
        help="Atomically write focus.json for REPO and emit GUI deep-link.",
    )
    parser.add_argument(
        "--session", metavar="ID", type=str, default="", help="Session ID to pair with --focus."
    )
    parser.add_argument(
        "--harness",
        metavar="NAME",
        type=str,
        default="",
        help="Harness name (pi/omp/agy/claude/codex/opencode/tmux) for --focus.",
    )
    parser.add_argument(
        "--pando-key",
        metavar="KEY",
        type=str,
        default="",
        help="Optional Pando memory key for --focus.",
    )
    parser.add_argument(
        "--sync-from-gui",
        action="store_true",
        help="Read focus.json written by GUI and jump to that exact repo/session.",
    )
    parser.add_argument(
        "--render-ansi",
        action="store_true",
        help="Render static ANSI snapshot of the 3-pane TUI to stdout.",
    )
    parser.add_argument(
        "--cols",
        type=int,
        default=120,
        help="Column width for --render-ansi (default 120, supports 80+).",
    )
    parser.add_argument(
        "--rows",
        type=int,
        default=36,
        help="Row height for --render-ansi (default 36, supports 24+).",
    )
    parser.add_argument(
        "--pando-zoom",
        metavar="KEY",
        type=str,
        default=None,
        help="Run read-only Pando R2 verbatim zoom for KEY.",
    )
    parser.add_argument("--depth", type=int, default=1, help="Depth parameter for --pando-zoom.")
    parser.add_argument(
        "--steward-send",
        metavar="TEXT",
        type=str,
        default=None,
        help="Stateless Pure Steward send (strict <= 7168 B cap).",
    )
    parser.add_argument(
        "--request-id", type=str, default=None, help="Optional idempotency key for --steward-send."
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="Validate and print command without dispatching for --steward-send.",
    )
    parser.add_argument(
        "--interactive",
        action="store_true",
        help="Launch interactive TUI even after --sync-from-gui or --focus.",
    )
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_arg_parser()
    args = parser.parse_args(argv)

    explicit_local = (args.root is not None) or (args.state_dir is not None)
    root_dir = Path(args.root).expanduser() if args.root else default_root_dir()
    state_dir = Path(args.state_dir).expanduser() if args.state_dir else default_state_dir()

    provider = CanopyDataProvider(
        root_dir=root_dir,
        state_dir=state_dir,
        daemon_url=args.daemon,
        gui_url=args.gui_url,
        explicit_local=explicit_local,
        offline=args.offline,
    )

    non_interactive = any(
        [
            args.list,
            args.stack,
            args.sessions is not None,
            args.focus is not None,
            args.sync_from_gui,
            args.render_ansi,
            args.pando_zoom is not None,
            args.steward_send is not None,
        ]
    )

    if not non_interactive:
        state = ShadowState(provider)
        state.select_by_focus(state.focus)
        if not sys.stdin.isatty() or not sys.stdout.isatty():
            # Graceful non-TTY fallback instead of crashing curses!
            print(
                render_ansi_frame(
                    state,
                    cols=args.cols,
                    rows=args.rows,
                    use_color=_use_stdout_color(args.no_color, force_ansi=False),
                )
            )
            return 0
        curses.wrapper(_run_curses_loop, state)
        return 0

    # Shared state loaded lazily as needed
    world: dict[str, Any] | None = None
    sessions_all: list[dict[str, Any]] | None = None

    def ensure_world() -> dict[str, Any]:
        nonlocal world
        if world is None:
            world = provider.load_world()
        return world

    def ensure_sessions() -> list[dict[str, Any]]:
        nonlocal sessions_all
        if sessions_all is None:
            w = ensure_world()
            sessions_all = provider.load_sessions(w["projects"])
            counts: dict[str, int] = {}
            for s in sessions_all:
                rid = str(s.get("repo_id") or "")
                if rid:
                    counts[rid] = counts.get(rid, 0) + 1
            for p in w["projects"]:
                p["session_count"] = counts.get(p["id"], p.get("session_count", 0))
        return sessions_all

    # 1. --pando-zoom
    if args.pando_zoom is not None:
        res = provider.pando_zoom(args.pando_zoom, depth=args.depth)
        if args.json:
            print(json.dumps(res, indent=2, ensure_ascii=False))
        else:
            if res.get("ok"):
                print(res.get("stdout", ""))
            else:
                print(f"Pando Zoom: {res.get('error', 'failed')}", file=sys.stderr)
                if res.get("setup_cmd"):
                    print(f"Setup: {res['setup_cmd']}", file=sys.stderr)
        return 0 if res.get("ok") or res.get("unwired") else 1

    # 2. --steward-send
    if args.steward_send is not None:
        res = provider.steward_send(
            args.steward_send,
            repo_id=args.focus or "",
            request_id=args.request_id,
            dry_run=args.dry_run,
        )
        if args.json:
            print(json.dumps(res, indent=2, ensure_ascii=False))
        else:
            if res.get("ok"):
                print(f"Steward OK ({res.get('bytes', 0)} B, req={res.get('request_id', '')})")
            else:
                print(f"Steward Error: {res.get('error', 'failed')}", file=sys.stderr)
        return 0 if res.get("ok") else 1

    # 3. --focus
    if args.focus is not None:
        w = ensure_world()
        proj = provider.resolve_project(w["projects"], args.focus)
        repo_id = proj["id"] if proj else slugify_repo_id(args.focus, fallback=args.focus)
        repo_path = proj["path"] if proj else ""
        harness = args.harness
        if not harness and args.session:
            for s in ensure_sessions():
                if s["id"] == args.session:
                    harness = s["harness"]
                    break
        written = provider.write_focus(
            {
                "version": 1,
                "repo_id": repo_id,
                "repo_path": repo_path,
                "harness": harness,
                "session_id": args.session,
                "pando_key": args.pando_key,
                "source": "tui",
            }
        )
        deep_link = build_gui_deep_link(written, provider.gui_url)
        out = {
            "ok": True,
            "backend": provider.backend,
            "focus_file": str(state_dir / "focus.json"),
            "focus": written,
            "deep_link": deep_link,
            "tui_command": f"canopy-tui --root {root_dir} --state-dir {state_dir} --sync-from-gui",
        }
        if args.json:
            print(json.dumps(out, indent=2, ensure_ascii=False))
        else:
            print(
                f"Focused: {written['repo_id']}"
                + (f" (session {written['session_id']})" if written["session_id"] else "")
            )
            print(f"Deep-link: {deep_link}")
            print(f"State: {state_dir / 'focus.json'}")
        if args.interactive and sys.stdin.isatty() and sys.stdout.isatty():
            st = ShadowState(provider)
            st.select_by_focus(written)
            curses.wrapper(_run_curses_loop, st)
        return 0

    # 4. --sync-from-gui
    if args.sync_from_gui:
        w = ensure_world()
        focus = provider.read_focus()
        proj = provider.resolve_project(
            w["projects"], focus.get("repo_id") or focus.get("repo_path") or ""
        )
        sess_obj = None
        if proj and focus.get("session_id"):
            for s in provider.load_sessions(w["projects"], repo_id=proj["id"]):
                if s["id"] == focus["session_id"]:
                    sess_obj = s
                    break
        deep_link = build_gui_deep_link(focus, provider.gui_url)
        synced = bool(focus.get("repo_id") or focus.get("session_id"))
        out = {
            "ok": True,
            "synced": synced,
            "matched_project": proj is not None,
            "backend": provider.backend,
            "focus_file": str(state_dir / "focus.json"),
            "focus": focus,
            "project": proj,
            "session": sess_obj,
            "deep_link": deep_link,
        }
        if args.json:
            print(json.dumps(out, indent=2, ensure_ascii=False))
        else:
            if not synced:
                print(f"No focus recorded yet at {state_dir / 'focus.json'}")
            else:
                print(
                    f"Synced from {focus.get('source', 'gui')}: repo={focus.get('repo_id') or '-'}"
                    + (f" session={focus['session_id']}" if focus.get("session_id") else "")
                    + (f" harness={focus['harness']}" if focus.get("harness") else "")
                )
                if proj:
                    print(
                        f"Project: {proj['name']} ({proj['path']}) parcel=({proj['gx']},{proj['gy']})"
                    )
                if sess_obj and sess_obj.get("resume_cmd"):
                    print(f"Resume:  {sess_obj['resume_cmd']}")
                print(f"GUI URL: {deep_link}")
        if args.interactive and sys.stdin.isatty() and sys.stdout.isatty():
            st = ShadowState(provider)
            st.select_by_focus(focus)
            curses.wrapper(_run_curses_loop, st)
        return 0

    # 5. --sessions REPO
    if args.sessions is not None:
        w = ensure_world()
        proj = provider.resolve_project(w["projects"], args.sessions)
        repo_key = proj["id"] if proj else args.sessions
        sess_list = provider.load_sessions(w["projects"], repo_id=repo_key)
        out = {
            "ok": True,
            "backend": provider.backend,
            "repo": repo_key,
            "project": proj,
            "count": len(sess_list),
            "sessions": sess_list,
        }
        if args.json:
            print(json.dumps(out, indent=2, ensure_ascii=False))
        else:
            _print_sessions_human(repo_key, sess_list)
        return 0

    # 6. --stack (and optional --list / --render-ansi composition)
    if args.stack and not args.list and not args.render_ansi:
        sess = ensure_sessions()
        stack = provider.load_stack(sess)
        out = {
            "ok": True,
            "backend": provider.backend,
            "root": str(root_dir),
            **stack,
        }
        if args.json:
            print(json.dumps(out, indent=2, ensure_ascii=False))
        else:
            _print_stack_human(stack, _use_stdout_color(args.no_color))
        return 0

    # 7. --list and/or --render-ansi (cleanly composable!)
    if args.json:
        w = ensure_world()
        sess = ensure_sessions()
        payload: dict[str, Any] = {
            "ok": True,
            "backend": provider.backend,
            "root": w["root"],
            "mode": w["mode"],
            "quarters": w["quarters"],
            "count": len(w["projects"]),
            "projects": w["projects"],
        }
        if args.stack:
            payload["stack"] = provider.load_stack(sess)
        if args.render_ansi:
            st = ShadowState(provider)
            st.select_by_focus(st.focus)
            payload["ansi_frame"] = render_ansi_frame(
                st,
                cols=args.cols,
                rows=args.rows,
                use_color=_use_stdout_color(args.no_color, force_ansi=True),
            )
        print(json.dumps(payload, indent=2, ensure_ascii=False))
        return 0

    use_col = _use_stdout_color(args.no_color, force_ansi=False)
    if args.list:
        w = ensure_world()
        ensure_sessions()
        _print_list_human(w, w["projects"], use_col)
        if args.stack or args.render_ansi:
            print()
    if args.stack:
        sess = ensure_sessions()
        _print_stack_human(provider.load_stack(sess), use_col)
        if args.render_ansi:
            print()
    if args.render_ansi:
        st = ShadowState(provider)
        st.select_by_focus(st.focus)
        print(
            render_ansi_frame(
                st,
                cols=args.cols,
                rows=args.rows,
                use_color=_use_stdout_color(args.no_color, force_ansi=True),
            )
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
