"""Shared constants, typography hygiene, safe path checks, and argv-only subprocess helpers."""

from __future__ import annotations

import datetime as dt
import errno
import json
import os
import re
import signal
import stat
import subprocess
import threading
import time
import urllib.parse
from pathlib import Path
from typing import Any, Callable

CANOPY_VERSION = "8.7.0"
HARD_STEWARD_CAP_BYTES = 7168
MAX_SEND_BYTES = 7000  # Strict margin under Pure Steward's 7168-byte limit.

_EM_DASH = chr(0x2014)
_EM_ENTITY = "&" + "mdash;"
_LEGACY_NAME = "cock" + "pit"
_BANNED_ADJ = "qu" + "iet"
_BANNED_ADV = "qu" + "ietly"


def folder_in_root(root: Path, raw: object) -> Path | None:
    """The folder a turn may run in: ``raw`` when it is a folder inside
    ``root``, ``root`` itself when nothing is named, else None."""
    try:
        base = Path(root).expanduser().resolve(strict=False)
        path = Path(str(raw)).expanduser().resolve(strict=False) if raw else base
        return path if path.is_relative_to(base) and path.is_dir() else None
    except (OSError, RuntimeError, ValueError):
        return None


def utc_now_iso() -> str:
    return dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def scrub_stream_delta(text: str) -> str:
    """Apply Canopy typography hygiene while preserving whitespace, newlines, and indentation."""
    if not text:
        return ""
    out = text.replace(_EM_DASH, " - ").replace(_EM_ENTITY, " - ")
    out = re.sub(rf"\b{_LEGACY_NAME}\b", "Canopy", out, flags=re.IGNORECASE)
    out = re.sub(rf"\b{_BANNED_ADV}\b", "calmly", out, flags=re.IGNORECASE)
    out = re.sub(rf"\b{_BANNED_ADJ}\b", "serene", out, flags=re.IGNORECASE)
    return out


def scrub_markdown(text: str) -> str:
    """Apply Canopy typography hygiene while preserving multi-line Markdown formatting."""
    return scrub_stream_delta(text).strip()


def scrub_text(text: str) -> str:
    """Enforce Canopy Pristine typography and naming hygiene for single-line text."""
    if not text:
        return ""
    out = scrub_stream_delta(text)
    out = re.sub(r"[ \t]{2,}", " ", out)
    return out.strip()


def scrub_recursive(obj: Any) -> Any:
    if isinstance(obj, str):
        return scrub_text(obj)
    if isinstance(obj, list):
        return [scrub_recursive(item) for item in obj]
    if isinstance(obj, dict):
        return {k: scrub_recursive(v) for k, v in obj.items()}
    return obj


def parse_json_safe(raw: str) -> tuple[Any, str | None]:
    text = (raw or "").strip()
    if not text:
        return None, None
    try:
        return json.loads(text), None
    except json.JSONDecodeError as exc:
        return None, f"json decode error: {exc}"


def is_safe_subpath(root: Path, candidate: Path) -> bool:
    """Verify candidate resolves strictly within root (fail-closed)."""
    try:
        root_real = root.resolve(strict=False)
        cand_real = candidate.resolve(strict=False)
        cand_real.relative_to(root_real)
        return True
    except Exception:
        return False


def resolve_safe_path(root: Path, raw_rel_path: str) -> Path | None:
    """
    Resolve an untrusted URL or relative path strictly within `root`.
    Rejects null bytes, encoded traversal (%2e%2e), backslashes, absolute paths,
    and symlink escapes outside `root`. Returns None on any violation.
    """
    if not isinstance(raw_rel_path, str):
        return None
    if "\x00" in raw_rel_path:
        return None

    # Iteratively unquote up to 3 rounds to block double-encoded traversal.
    decoded = raw_rel_path
    for _ in range(3):
        nxt = urllib.parse.unquote(decoded)
        if nxt == decoded:
            break
        decoded = nxt

    if "\x00" in decoded or "\\" in decoded:
        return None

    stripped = decoded.lstrip("/")
    if not stripped:
        rel_parts: list[str] = []
    else:
        rel_parts = stripped.split("/")

    clean_parts: list[str] = []
    for part in rel_parts:
        if part in ("", "."):
            continue
        if part == ".." or ".." in part and part.strip(".") == "":
            return None
        if "/" in part or "\\" in part or "\x00" in part:
            return None
        clean_parts.append(part)

    try:
        root_real = root.resolve(strict=False)
        candidate = root_real.joinpath(*clean_parts) if clean_parts else root_real
        resolved = candidate.resolve(strict=False)
        resolved.relative_to(root_real)
        return resolved
    except Exception:
        return None


def read_jsonl_in_root(
    root: Path, target: Path, *, max_depth: int, max_bytes: int
) -> list[tuple[Path, bytes]]:
    """The .jsonl files at or under target, as (path below target, bytes).

    Every step below root is opened from the folder before it and no link is
    followed, so a name that changes meanwhile cannot lead outside. target is
    a resolved path under root. Raises OSError, with EFBIG past max_bytes.
    """
    out: list[tuple[Path, bytes]] = []
    left = max_bytes

    def read(name: str, dir_fd: int, rel: Path) -> None:
        nonlocal left
        fd = os.open(
            name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=dir_fd
        )
        with os.fdopen(fd, "rb") as fh:
            if not stat.S_ISREG(os.fstat(fd).st_mode):
                return
            data = fh.read(left + 1)
        if len(data) > left:
            raise OSError(errno.EFBIG, os.strerror(errno.EFBIG))
        left -= len(data)
        out.append((rel, data))

    folder = os.O_RDONLY | os.O_DIRECTORY | os.O_CLOEXEC
    fd = os.open(root, folder)
    try:
        parts = target.relative_to(root).parts
        for i, part in enumerate(parts):
            if i == len(parts) - 1 and not stat.S_ISDIR(
                os.stat(part, dir_fd=fd, follow_symlinks=False).st_mode
            ):
                read(part, fd, Path(part))
                return out
            step = os.open(part, folder | os.O_NOFOLLOW, dir_fd=fd)
            os.close(fd)
            fd = step
        for here, dirs, names, here_fd in os.fwalk(".", dir_fd=fd, follow_symlinks=False):
            rel = Path(here)
            dirs[:] = sorted(dirs) if len(rel.parts) < max_depth else []
            for name in sorted(names):
                if name.endswith(".jsonl") and not stat.S_ISLNK(
                    os.stat(name, dir_fd=here_fd, follow_symlinks=False).st_mode
                ):
                    read(name, here_fd, rel / name)
        return out
    finally:
        os.close(fd)


def terminate_process_cleanly(
    proc: subprocess.Popen[Any] | None, *, grace_sec: float = 0.8
) -> bool:
    """Terminate a spawned subprocess (and its process group if started in a new session)."""
    if proc is None:
        return False
    try:
        if proc.poll() is not None:
            return False
    except Exception:
        return False

    pid = getattr(proc, "pid", None)
    if pid is not None and os.name == "posix":
        try:
            pgid = os.getpgid(pid)
            if pgid == pid:
                os.killpg(pgid, signal.SIGTERM)
            else:
                proc.terminate()
        except Exception:
            try:
                proc.terminate()
            except Exception:
                pass
    else:
        try:
            proc.terminate()
        except Exception:
            pass

    deadline = time.monotonic() + max(0.05, float(grace_sec))
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            return True
        time.sleep(0.04)

    if pid is not None and os.name == "posix":
        try:
            pgid = os.getpgid(pid)
            if pgid == pid:
                os.killpg(pgid, signal.SIGKILL)
            else:
                proc.kill()
        except Exception:
            try:
                proc.kill()
            except Exception:
                pass
    else:
        try:
            proc.kill()
        except Exception:
            pass
    try:
        proc.wait(timeout=0.5)
    except Exception:
        pass
    return True


def run_cmd(
    argv: list[str],
    *,
    timeout: float = 8.0,
    cwd: str | None = None,
    env: dict[str, str] | None = None,
    cancel_event: threading.Event | None = None,
    on_proc: Callable[[subprocess.Popen[str]], None] | None = None,
    on_stdout_line: Callable[[str], None] | None = None,
    on_stderr_line: Callable[[str], None] | None = None,
) -> dict[str, Any]:
    """
    Execute one fresh stateless subprocess using argv-only execution
    (shell=False strictly enforced, stdin closed, bounded timeout,
    optional cancellation, and optional real-time line streaming).
    """
    if not argv or not isinstance(argv, list) or not all(isinstance(a, str) for a in argv):
        return {
            "ok": False,
            "returncode": -1,
            "stdout": "",
            "stderr": "invalid argv",
            "timed_out": False,
            "cancelled": False,
            "elapsed_ms": 0,
            "command": list(argv) if isinstance(argv, list) else [],
            "shell_exec": False,
        }

    t0 = dt.datetime.now(dt.timezone.utc)
    run_env = dict(env) if env is not None else os.environ.copy()

    if cancel_event is not None and cancel_event.is_set():
        return {
            "ok": False,
            "returncode": -15,
            "stdout": "",
            "stderr": "",
            "timed_out": False,
            "cancelled": True,
            "elapsed_ms": 0,
            "command": list(argv),
            "error": "command cancelled before start",
            "shell_exec": False,
        }

    if (
        cancel_event is not None
        or on_proc is not None
        or on_stdout_line is not None
        or on_stderr_line is not None
    ):
        if on_stdout_line is not None and "PYTHONUNBUFFERED" not in run_env:
            run_env["PYTHONUNBUFFERED"] = "1"
        try:
            proc = subprocess.Popen(
                argv,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                bufsize=1,
                cwd=cwd,
                env=run_env,
                shell=False,
                start_new_session=(os.name == "posix"),
            )
        except (FileNotFoundError, PermissionError, OSError) as exc:
            return {
                "ok": False,
                "returncode": 127,
                "stdout": "",
                "stderr": str(exc),
                "timed_out": False,
                "cancelled": False,
                "elapsed_ms": 0,
                "command": list(argv),
                "error": f"binary unavailable: {argv[0]}",
                "shell_exec": False,
            }

        if on_proc is not None:
            try:
                on_proc(proc)
            except Exception:
                pass

        stdout_chunks: list[str] = []
        stderr_chunks: list[str] = []

        def _drain_pipe(pipe: Any, sink: list[str], cb: Callable[[str], None] | None) -> None:
            if pipe is None:
                return
            try:
                for line in iter(pipe.readline, ""):
                    sink.append(line)
                    if cb is not None:
                        try:
                            cb(line)
                        except Exception:
                            pass
            except Exception:
                pass
            finally:
                try:
                    pipe.close()
                except Exception:
                    pass

        t_out = threading.Thread(
            target=_drain_pipe,
            args=(proc.stdout, stdout_chunks, on_stdout_line),
            name=f"canopy-stdout-{proc.pid}",
            daemon=True,
        )
        t_err = threading.Thread(
            target=_drain_pipe,
            args=(proc.stderr, stderr_chunks, on_stderr_line),
            name=f"canopy-stderr-{proc.pid}",
            daemon=True,
        )
        t_out.start()
        t_err.start()

        deadline = time.monotonic() + float(timeout)
        cancelled = False
        timed_out = False
        while True:
            if cancel_event is not None and cancel_event.is_set():
                cancelled = True
                terminate_process_cleanly(proc)
                break

            remaining = deadline - time.monotonic()
            if remaining <= 0:
                timed_out = True
                terminate_process_cleanly(proc)
                break

            try:
                proc.wait(timeout=min(0.15, remaining))
                break
            except subprocess.TimeoutExpired:
                continue

        join_timeout = 0.6 if (cancelled or timed_out) else 3.0
        t_out.join(timeout=join_timeout)
        t_err.join(timeout=join_timeout)

        stdout = "".join(stdout_chunks)
        stderr = "".join(stderr_chunks)
        elapsed_ms = int((dt.datetime.now(dt.timezone.utc) - t0).total_seconds() * 1000)

        if cancelled:
            return {
                "ok": False,
                "returncode": proc.returncode if proc.returncode is not None else -15,
                "stdout": stdout,
                "stderr": stderr,
                "timed_out": False,
                "cancelled": True,
                "elapsed_ms": elapsed_ms,
                "command": list(argv),
                "error": "command cancelled",
                "shell_exec": False,
            }

        if timed_out:
            return {
                "ok": False,
                "returncode": -1,
                "stdout": stdout,
                "stderr": stderr,
                "timed_out": True,
                "cancelled": False,
                "elapsed_ms": elapsed_ms,
                "command": list(argv),
                "error": f"command timed out after {timeout:.1f}s",
                "shell_exec": False,
            }

        return {
            "ok": proc.returncode == 0,
            "returncode": proc.returncode,
            "stdout": stdout,
            "stderr": stderr,
            "timed_out": False,
            "cancelled": False,
            "elapsed_ms": elapsed_ms,
            "command": list(argv),
            "shell_exec": False,
        }

    try:
        proc = subprocess.run(
            argv,
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            timeout=timeout,
            cwd=cwd,
            env=run_env,
            shell=False,
            check=False,
        )
        elapsed_ms = int((dt.datetime.now(dt.timezone.utc) - t0).total_seconds() * 1000)
        return {
            "ok": proc.returncode == 0,
            "returncode": proc.returncode,
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "timed_out": False,
            "cancelled": False,
            "elapsed_ms": elapsed_ms,
            "command": list(argv),
            "shell_exec": False,
        }
    except subprocess.TimeoutExpired as exc:
        elapsed_ms = int((dt.datetime.now(dt.timezone.utc) - t0).total_seconds() * 1000)
        stdout = (
            exc.stdout.decode("utf-8", "replace")
            if isinstance(exc.stdout, bytes)
            else (exc.stdout or "")
        )
        stderr = (
            exc.stderr.decode("utf-8", "replace")
            if isinstance(exc.stderr, bytes)
            else (exc.stderr or "")
        )
        return {
            "ok": False,
            "returncode": -1,
            "stdout": stdout,
            "stderr": stderr,
            "timed_out": True,
            "cancelled": False,
            "elapsed_ms": elapsed_ms,
            "command": list(argv),
            "error": f"command timed out after {timeout:.1f}s",
            "shell_exec": False,
        }
    except (FileNotFoundError, PermissionError, OSError) as exc:
        return {
            "ok": False,
            "returncode": 127,
            "stdout": "",
            "stderr": str(exc),
            "timed_out": False,
            "cancelled": False,
            "elapsed_ms": 0,
            "command": list(argv),
            "error": f"binary unavailable: {argv[0]}",
            "shell_exec": False,
        }
