"""Stdlib-only Pando R2 writer with POSIX flock parity to Go and Rust.

Writes the exact on-disk layout shared with ``clients/go/pando`` and
``clients/rust/pando``:

- ``main/YYYY-MM-DD.jsonl``: verbatim message log with fsync durability.
- ``tree/YYYY-MM-DD.jsonl``: binary summary tree nodes.
- ``view.json``: atomic view snapshot (``{"count": N, "batch": false, "lines": [[l, i], ...]}``).
- ``store.json``: atomic store mode metadata (``{"mode": "chat" | "corpus"}``).
- ``lock``: exclusive POSIX ``flock(LOCK_EX | LOCK_NB)`` lock file matching
  Go's ``lock_unix.go`` and Rust's ``sys.rs``.

Kept separate from :class:`opendaisugi.pando.store.PandoStore` so the read-only
oracle contract on ``PandoStore`` remains strictly enforced (ADR-0023, PD-R-10).
"""

from __future__ import annotations

import datetime
import errno
import fcntl
import json
import os
import tempfile
from collections.abc import Callable
from pathlib import Path
from typing import Any

from opendaisugi.pando.store import (
    DEFAULT_NODE_BYTES,
    MODE_CHAT,
    MODE_CORPUS,
    STORE_META_FILE,
    VALID_KINDS,
    Message,
    PandoStore,
    _clean,
    _no_link,
    _store_links,
    chain_for_message,
    reply_line,
    store_mode,
    valid_mode,
)

DATE_LAYOUT = "%Y-%m-%dT%H:%M:%SZ"
DIR_MODE = 0o700
FILE_MODE = 0o600


class PandoLockError(OSError):
    """Another process holds the Pando store lock (matches Go ErrLocked)."""


def _encode_line(obj: dict[str, Any]) -> bytes:
    return (json.dumps(obj, ensure_ascii=False, separators=(",", ":")) + "\n").encode("utf-8")


def _write_atomic(path: Path, data: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    if path.is_symlink():
        raise ValueError(f"pando: {path} is a symbolic link; refusing atomic write")
    fd, tmp_name = tempfile.mkstemp(prefix=".tmp-", dir=str(path.parent))
    try:
        os.chmod(tmp_name, FILE_MODE)
        with os.fdopen(fd, "wb") as fh:
            fh.write(data)
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp_name, path)
    except Exception:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def _append_line(path: Path, line: bytes, *, fsync: bool = True) -> int:
    path.parent.mkdir(parents=True, exist_ok=True)
    if path.is_symlink():
        raise ValueError(f"pando: {path} is a symbolic link; refusing append")
    flags = os.O_WRONLY | os.O_CREAT | os.O_APPEND
    if hasattr(os, "O_NOFOLLOW"):
        flags |= os.O_NOFOLLOW
    fd = os.open(str(path), flags, FILE_MODE)
    try:
        offset = os.lseek(fd, 0, os.SEEK_END)
        view = memoryview(line)
        written = 0
        while written < len(view):
            n = os.write(fd, view[written:])
            if n <= 0:
                raise OSError("short write appending pando line")
            written += n
        if fsync:
            os.fsync(fd)
        return offset
    finally:
        os.close(fd)


def _clip_utf8(text: str, limit: int) -> str:
    raw = text.encode("utf-8")
    if len(raw) <= limit:
        return text
    n = limit
    while n > 0 and (raw[n] & 0xC0) == 0x80:
        n -= 1
    return raw[:n].decode("utf-8", errors="ignore")


def set_store_mode(path: Path | str, mode: str) -> None:
    """Write ``mode`` (``chat`` or ``corpus``) atomically to ``<path>/store.json``."""
    m = mode.strip()
    if not valid_mode(m):
        raise ValueError(f"pando: unknown mode {m!r}: use {MODE_CHAT} or {MODE_CORPUS}")
    d = Path(path)
    d.mkdir(parents=True, exist_ok=True)
    _no_link(d, STORE_META_FILE)
    _write_atomic(d / STORE_META_FILE, _encode_line({"mode": m}))


class StoreLock:
    """Exclusive POSIX ``flock`` on ``<store>/lock`` matching Go ``lockDir``."""

    def __init__(self, store_path: Path | str, *, blocking: bool = False) -> None:
        self.store_path = Path(store_path)
        self.lock_path = self.store_path / "lock"
        self.blocking = blocking
        self._fd: int | None = None

    def acquire(self) -> None:
        self.store_path.mkdir(parents=True, exist_ok=True)
        _no_link(self.store_path, "lock")
        flags = os.O_RDWR | os.O_CREAT
        if hasattr(os, "O_NOFOLLOW"):
            flags |= os.O_NOFOLLOW
        fd = os.open(str(self.lock_path), flags, FILE_MODE)
        op = fcntl.LOCK_EX if self.blocking else (fcntl.LOCK_EX | fcntl.LOCK_NB)
        try:
            fcntl.flock(fd, op)
        except OSError as exc:
            os.close(fd)
            if exc.errno in (errno.EWOULDBLOCK, errno.EAGAIN):
                raise PandoLockError("another process has this pando store open") from exc
            raise
        self._fd = fd

    def release(self) -> None:
        if self._fd is not None:
            try:
                fcntl.flock(self._fd, fcntl.LOCK_UN)
            finally:
                os.close(self._fd)
                self._fd = None

    def __enter__(self) -> StoreLock:
        self.acquire()
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        self.release()


class PandoWriter:
    """Transactional writer over a Pando R2 store directory with ``flock``."""

    def __init__(
        self,
        path: Path | str,
        *,
        mode: str | None = None,
        node_bytes: int = DEFAULT_NODE_BYTES,
        harness_read_only: bool = False,
        fsync: bool = True,
        now: Callable[[], datetime.datetime] | None = None,
        blocking_lock: bool = False,
    ) -> None:
        self.path = Path(path)
        self.node_bytes = node_bytes if node_bytes > 0 else DEFAULT_NODE_BYTES
        self.fsync = fsync
        self._now = now or (lambda: datetime.datetime.now(datetime.timezone.utc))
        self._lock = StoreLock(self.path, blocking=blocking_lock)
        self._closed = False

        self.path.mkdir(parents=True, exist_ok=True)
        (self.path / "main").mkdir(parents=True, exist_ok=True)
        (self.path / "tree").mkdir(parents=True, exist_ok=True)
        _store_links(self.path)
        self._lock.acquire()
        try:
            self._truncate_torn_tails()
            if mode is not None:
                set_store_mode(self.path, mode)
            self._mode = store_mode(self.path)
            self.read_only = harness_read_only or (self._mode == MODE_CORPUS and harness_read_only)
            self._store = PandoStore.open(self.path)
            self._acts: dict[str, int] = {m.act: m.i for m in self._store._msgs if m.act}
        except Exception:
            self._lock.release()
            raise

    def _truncate_torn_tails(self) -> None:
        """Truncate any half-written final line (bytes after the last '\\n')
        in ``main/*.jsonl`` and ``tree/*.jsonl`` under the store lock before
        opening or appending, matching Go ``chat.go`` torn-tail recovery.
        """
        stamp = self._utc_now().strftime("%Y%m%dT%H%M%SZ")
        for sub, backup in (("main", False), ("tree", True)):
            d = self.path / sub
            if not d.is_dir():
                continue
            for entry in sorted(d.iterdir()):
                if entry.suffix != ".jsonl" or entry.is_symlink() or not entry.is_file():
                    continue
                raw = entry.read_bytes()
                if not raw or raw.endswith(b"\n"):
                    continue
                cut = raw.rfind(b"\n") + 1
                if backup:
                    broken = entry.with_name(f"{entry.name}.broken-{stamp}")
                    if not broken.exists():
                        _write_atomic(broken, raw)
                flags = os.O_RDWR
                if hasattr(os, "O_NOFOLLOW"):
                    flags |= os.O_NOFOLLOW
                fd = os.open(str(entry), flags)
                try:
                    os.ftruncate(fd, cut)
                    if self.fsync:
                        os.fsync(fd)
                finally:
                    os.close(fd)

    @property
    def mode(self) -> str:
        return self._mode

    @property
    def count(self) -> int:
        return self._store.count

    @property
    def pending(self) -> int:
        return self._store.pending

    def pending_ids(self) -> list[tuple[int, int]]:
        return self._store.pending_ids()

    def close(self) -> None:
        if not self._closed:
            self._lock.release()
            self._closed = True

    def __enter__(self) -> PandoWriter:
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        self.close()

    def _require_open(self) -> None:
        if self._closed:
            raise ValueError("pando: writer is closed")

    def _utc_now(self, at: datetime.datetime | None = None) -> datetime.datetime:
        ts = at or self._now()
        if ts.tzinfo is None:
            ts = ts.replace(tzinfo=datetime.timezone.utc)
        return ts.astimezone(datetime.timezone.utc)

    def append(
        self,
        kind: str,
        text: str,
        *,
        act: str | None = None,
        src: str | None = None,
        chat: str | None = None,
        who: str | None = None,
        line: str | None = None,
        at: datetime.datetime | None = None,
        harness: bool = False,
    ) -> Message:
        """Append one message to ``main/YYYY-MM-DD.jsonl`` and settle free tree nodes."""
        self._require_open()
        if harness and (self.read_only or self._mode == MODE_CORPUS):
            raise PermissionError("pando: corpus-mode or read-only store refuses harness writes")
        if kind not in VALID_KINDS:
            raise ValueError(f"pando: invalid message kind {kind!r}")
        if act and act in self._acts:
            return self._store.message(self._acts[act])

        cleaned = _clean(text)
        extracted_line = line if line is not None else reply_line(cleaned)
        if extracted_line:
            extracted_line = _clean(extracted_line)

        ts = self._utc_now(at)
        day = ts.strftime("%Y-%m-%d")
        date_str = ts.strftime(DATE_LAYOUT)
        idx = self._store.count
        size = len(cleaned.encode("utf-8"))

        row: dict[str, Any] = {
            "i": idx,
            "kind": kind,
            "text": cleaned,
            "size": size,
            "date": date_str,
        }
        if act:
            row["act"] = act
        if src:
            row["src"] = src
        if chat:
            row["chat"] = chat
        if who:
            row["who"] = who
        if extracted_line:
            row["line"] = extracted_line

        _append_line(self.path / "main" / f"{day}.jsonl", _encode_line(row), fsync=self.fsync)
        msg = Message(
            i=idx,
            kind=kind,
            text=cleaned,
            size=size,
            date=date_str,
            act=act or None,
            src=src or None,
            chat=chat or None,
            who=who or None,
            line=extracted_line or None,
        )
        self._store._msgs.append(msg)
        if act:
            self._acts[act] = idx

        # Settle zero-model nodes along the binary carry chain for message idx.
        self._settle_free_nodes(idx, ts)
        return msg

    def _settle_free_nodes(self, msg_index: int, ts: datetime.datetime) -> None:
        day = ts.strftime("%Y-%m-%d")
        for level, node_idx in chain_for_message(msg_index):
            if (level, node_idx) in self._store._nodes:
                continue
            if level == 0:
                m = self._store.message(node_idx)
                raw_len = len(m.text.encode("utf-8"))
                if raw_len <= self.node_bytes:
                    self._write_node_raw(level, node_idx, m.text, "", day)
                elif m.line and len(m.line.encode("utf-8")) <= self.node_bytes:
                    self._write_node_raw(level, node_idx, m.line, "", day)
                else:
                    break
            else:
                left = self._store._nodes.get((level - 1, 2 * node_idx))
                right = self._store._nodes.get((level - 1, 2 * node_idx + 1))
                if left is None or right is None:
                    break
                joined = f"{left}\n{right}"
                if len(joined.encode("utf-8")) <= self.node_bytes:
                    self._write_node_raw(level, node_idx, joined, "", day)
                else:
                    break
        self._advance_view()

    def _write_node_raw(self, level: int, node_idx: int, text: str, header: str, day: str) -> None:
        cleaned = _clip_utf8(_clean(text), self.node_bytes)
        row: dict[str, Any] = {
            "l": level,
            "i": node_idx,
            "text": cleaned,
            "size": len(cleaned.encode("utf-8")),
        }
        if header:
            row["h"] = header
        _append_line(self.path / "tree" / f"{day}.jsonl", _encode_line(row), fsync=self.fsync)
        shown = f"{header} {cleaned}" if header else cleaned
        self._store._nodes[(level, node_idx)] = shown

    def write_node(
        self,
        level: int,
        node_idx: int,
        text: str,
        *,
        header: str = "",
        at: datetime.datetime | None = None,
    ) -> None:
        """Write one summary node to ``tree/YYYY-MM-DD.jsonl`` and advance ``view.json``."""
        self._require_open()
        if level < 0 or node_idx < 0:
            raise ValueError("pando: level and index must be non-negative")
        span = 1 << level
        if (node_idx + 1) * span > self._store.count:
            raise ValueError(
                f"pando: node {node_idx << level}+{span} exceeds message count {self._store.count}"
            )
        ts = self._utc_now(at)
        self._write_node_raw(level, node_idx, text, header, ts.strftime("%Y-%m-%d"))
        self._advance_view()

    def _complete(self, msg_index: int) -> bool:
        return all((lv, ix) in self._store._nodes for lv, ix in chain_for_message(msg_index))

    def _advance_view(self) -> None:
        moved = False
        count = self._store._view_n
        lines = list(self._store._view)
        while count < self._store.count and self._complete(count):
            lines.append((0, count))
            count += 1
            moved = True
        if not moved:
            return
        self._store._view_n = count
        self._store._view = lines
        doc = {
            "count": count,
            "batch": False,
            "lines": [[lv, ix] for lv, ix in lines],
        }
        _write_atomic(self.path / "view.json", _encode_line(doc))

    def snapshot(self) -> PandoStore:
        """Return a fresh read-only :class:`PandoStore` over this store."""
        return PandoStore.open(self.path)


__all__ = [
    "PandoLockError",
    "PandoWriter",
    "StoreLock",
    "set_store_mode",
]
