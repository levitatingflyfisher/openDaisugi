"""Read a Pando R2 store: the log, the tree and the saved view.

This follows the Go package ``clients/go/pando`` (the oracle for this part).
It opens a store read only, takes no lock and repairs nothing. A last line a
writer has half written is skipped.
"""

from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass
from pathlib import Path

DEFAULT_STORE = "work"
DEFAULT_NODE_BYTES = 512
ZOOM_PAGE_BYTES = 32 * 1024
UNBUILT = "(not summarized yet: zoom it)"
ALL_REFUSED = "one store at a time: pando stores are separate on purpose."
READ_ONLY = "the Python package reads pando stores; coppice or daisugi (Go or Rust) writes them."
MODE_CHAT = "chat"
MODE_CORPUS = "corpus"
STORE_META_FILE = "store.json"
BRANCHES_DIR = "branches"
VALID_KINDS = frozenset({"user", "steward", "work", "past", "note", "tool"})
_STORE_RE = re.compile(r"^[a-z][a-z0-9-]{0,31}$")
_CHILD_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")
CHILDREN_DIR = "children"
_MAX_LEVEL = 62
_LINE_OPEN = "<pando-line>"
_LINE_CLOSE = "</pando-line>"


def valid_mode(mode: str) -> bool:
    """True when ``mode`` is ``chat`` or ``corpus``."""
    return mode in (MODE_CHAT, MODE_CORPUS)


def store_mode(path: Path | str) -> str:
    """Return the mode in ``<path>/store.json``, defaulting to ``chat``."""
    p = Path(path)
    try:
        _no_link(p, STORE_META_FILE)
    except ValueError:
        return MODE_CHAT
    meta = p / STORE_META_FILE
    if not meta.is_file():
        return MODE_CHAT
    try:
        doc = json.loads(meta.read_text(encoding="utf-8"))
    except (ValueError, OSError):
        return MODE_CHAT
    if isinstance(doc, dict):
        m = str(doc.get("mode", "")).strip()
        if valid_mode(m):
            return m
    return MODE_CHAT


def reply_line(text: str) -> str:
    """Extract the last ``<pando-line>...</pando-line>`` self-summary, or ``""``."""
    end = text.rfind(_LINE_CLOSE)
    if end < 0:
        return ""
    start = text.rfind(_LINE_OPEN, 0, end)
    if start < 0:
        return ""
    return text[start + len(_LINE_OPEN) : end].strip()


def chain_for_message(msg_index: int) -> list[tuple[int, int]]:
    """Binary-carry node chain ``(level, idx)`` completed by message ``msg_index``."""
    level = 0
    idx = msg_index
    out: list[tuple[int, int]] = []
    while True:
        out.append((level, idx))
        if idx % 2 == 0 or level >= _MAX_LEVEL:
            return out
        level += 1
        idx //= 2


def _has_lone_surrogate(raw: bytes) -> bool:
    """True when raw JSON bytes carry an unpaired ``\\uD800..\\uDFFF`` escape."""
    i = 0
    n = len(raw)
    while i < n:
        if raw[i] != 0x5C:  # backslash
            i += 1
            continue
        if i + 6 <= n and raw[i + 1] == 0x75:  # \uXXXX
            try:
                v = int(raw[i + 2 : i + 6].decode("ascii"), 16)
            except (UnicodeDecodeError, ValueError):
                i += 2
                continue
            if 0xD800 <= v <= 0xDBFF:
                if i + 12 <= n and raw[i + 6] == 0x5C and raw[i + 7] == 0x75:
                    try:
                        lo = int(raw[i + 8 : i + 12].decode("ascii"), 16)
                    except (UnicodeDecodeError, ValueError):
                        return True
                    if 0xDC00 <= lo <= 0xDFFF:
                        i += 12
                        continue
                return True
            if 0xDC00 <= v <= 0xDFFF:
                return True
            i += 6
            continue
        i += 2
    return False


def valid_store(name: str) -> bool:
    """A store name: a letter, then letters, digits and dashes, 32 at most."""
    return bool(_STORE_RE.match(name))


def store_dir(data_dir: Path | str, store: str) -> Path:
    """``<data_dir>/pando/<store>``. ``all`` and bad names raise ValueError."""
    if store == "all":
        raise ValueError(ALL_REFUSED)
    if not valid_store(store):
        raise ValueError(
            f"bad store name {store!r}: use a-z, 0-9 and -, 1 to 32 letters, starting with a letter"
        )
    _no_link(Path(data_dir), "pando", store)
    return Path(data_dir) / "pando" / store


def _no_link(base: Path, *parts: str) -> None:
    """Check each part below base in turn and refuse a symbolic link: a link
    in a store or child path could reach another store. base itself may be
    a link. A part that does not exist ends the check."""
    p = base
    for part in parts:
        p = p / part
        if not os.path.lexists(p):
            return
        if p.is_symlink():
            raise ValueError(f"pando: {p} is a symbolic link; a store path may hold none")


def _store_links(path: Path) -> None:
    for part in (
        "main",
        "tree",
        "view.json",
        "import.json",
        CHILDREN_DIR,
        BRANCHES_DIR,
        "lock",
        STORE_META_FILE,
    ):
        _no_link(path, part)


def child_dir(store_path: Path | str, label: str) -> Path:
    """``<store>/children/<label>``: a worker's child store. A bad label or
    a link raises ValueError."""
    if not _CHILD_RE.match(label) or label == "..":
        raise ValueError(
            f"bad worker label {label!r}: use letters, digits, dot, dash and underscore, "
            "1 to 64, starting with a letter or digit"
        )
    _no_link(Path(store_path), CHILDREN_DIR, label)
    return Path(store_path) / CHILDREN_DIR / label


def list_stores(data_dir: Path | str) -> list[str]:
    """The stores under a data home: dirs of ``pando/`` that hold ``main/``."""
    root = Path(data_dir) / "pando"
    if not root.is_dir():
        return []
    return sorted(
        p.name
        for p in root.iterdir()
        if not p.is_symlink() and p.is_dir() and valid_store(p.name) and (p / "main").is_dir()
    )


@dataclass(frozen=True)
class Message:
    i: int
    kind: str
    text: str
    size: int
    date: str
    act: str | None = None
    src: str | None = None
    chat: str | None = None
    who: str | None = None
    line: str | None = None


# The Unicode 15 format (Cf) characters, as Go's pando/o42.go formatRanges:
# one table in all three, so every port strips the same characters (O42).
_FORMAT_RANGES = (
    (0x00AD, 0x00AD),
    (0x0600, 0x0605),
    (0x061C, 0x061C),
    (0x06DD, 0x06DD),
    (0x070F, 0x070F),
    (0x0890, 0x0891),
    (0x08E2, 0x08E2),
    (0x180E, 0x180E),
    (0x200B, 0x200F),
    (0x202A, 0x202E),
    (0x2060, 0x2064),
    (0x2066, 0x206F),
    (0xFEFF, 0xFEFF),
    (0xFFF9, 0xFFFB),
    (0x110BD, 0x110BD),
    (0x110CD, 0x110CD),
    (0x13430, 0x1343F),
    (0x1BCA0, 0x1BCA3),
    (0x1D173, 0x1D17A),
    (0xE0001, 0xE0001),
    (0xE0020, 0xE007F),
)


def _dropped(c: str) -> bool:
    r = ord(c)
    if c in "\t\n":
        return False
    if r < 0x20 or 0x7F <= r <= 0x9F or r in (0x2028, 0x2029):
        return True
    return any(lo <= r <= hi for lo, hi in _FORMAT_RANGES)


def _clean(s: str) -> str:
    """Go's cleanText: CR and CRLF become a newline; control, line and
    paragraph separator and format characters are dropped; tab and newline
    stay."""
    s = s.replace("\r\n", "\n").replace("\r", "\n")
    return "".join(c for c in s if not _dropped(c))


def _shown(o: dict) -> str:
    """A node as a reader sees it: the header made from its source by
    rule (``h``), then the line. A node built before headers has none."""
    text = o.get("text", "")
    h = o.get("h") or ""
    return f"{h} {text}" if isinstance(h, str) and h else text


def _flat(s: str) -> str:
    """Go's flat: one line, "|" shown as "¦" so a text cannot pass for the
    next line of the view, then cleaned (O42)."""
    s = s.replace("\r\n", " ").replace("\n", " ").replace("\r", " ").replace("|", "\u00a6")
    return _clean(s)


def _lines(path: Path):
    """The JSON objects of one file. A torn last line (no newline) is skipped."""
    data = path.read_bytes()
    if not data:
        return
    parts = data.split(b"\n")
    if parts and parts[-1] == b"":
        parts.pop()
    else:
        parts.pop()  # no final newline: a writer is part way through it
    for raw in parts:
        if not raw.strip():
            continue
        try:
            yield json.loads(raw)
        except ValueError:
            continue


class PandoStore:
    """A store opened read only. It has no ``append``."""

    def __init__(self, path: Path) -> None:
        self.path = path
        self._msgs: list[Message] = []
        self._nodes: dict[tuple[int, int], str] = {}
        self._view: list[tuple[int, int]] = []
        self._load()

    @classmethod
    def open(cls, path: Path | str) -> PandoStore:
        p = Path(path)
        if not p.is_dir():
            raise FileNotFoundError(f"no store {p.name} at {p}")
        _store_links(p)
        return cls(p)

    def _view_count(self) -> int | None:
        """The message count the saved view covers, or None when there is no
        usable view. The messages past it are not in the view yet; a reader
        still reads them, as Go's read only open does."""
        view = self.path / "view.json"
        if not view.is_file():
            return None
        try:
            return int(json.loads(view.read_text(encoding="utf-8"))["count"])
        except (ValueError, TypeError, KeyError, OSError):
            return None

    def _load(self) -> None:
        self._view_n = self._view_count() or 0
        by_i: dict[int, Message] = {}
        main = self.path / "main"
        for f in sorted(main.glob("*.jsonl")) if main.is_dir() else []:
            if f.is_symlink():  # a link could be another store's log
                continue
            for o in _lines(f):
                if not isinstance(o, dict) or "i" not in o:
                    continue
                try:
                    msg_i = int(o["i"])
                    size = int(o.get("size", 0))
                except (ValueError, TypeError):
                    continue
                m = Message(
                    i=msg_i,
                    kind=str(o.get("kind", "")),
                    text=str(o.get("text", "")),
                    size=size,
                    date=str(o.get("date", "")),
                    act=o.get("act"),
                    src=o.get("src"),
                    chat=o.get("chat"),
                    who=o.get("who"),
                    line=o.get("line"),
                )
                by_i[m.i] = m
        n = 0
        while n in by_i:
            n += 1
        self._msgs = [by_i[k] for k in range(n)]
        tree = self.path / "tree"
        for f in sorted(tree.glob("*.jsonl")) if tree.is_dir() else []:
            if f.is_symlink():
                continue
            raw_bytes = f.read_bytes()
            if not raw_bytes:
                continue
            parts = raw_bytes.split(b"\n")
            if parts:
                parts.pop()
            for raw in parts:
                if not raw.strip() or _has_lone_surrogate(raw):
                    continue
                try:
                    o = json.loads(raw.decode("utf-8"))
                except (UnicodeDecodeError, ValueError):
                    continue
                if not isinstance(o, dict):
                    continue
                if any(k not in o or o[k] is None for k in ("l", "i", "text", "size")):
                    continue
                try:
                    lv = int(o["l"])
                    ix = int(o["i"])
                except (ValueError, TypeError):
                    continue
                if lv < 0 or lv > _MAX_LEVEL or ix < 0:
                    continue
                self._nodes[(lv, ix)] = _shown(o)
        view = self.path / "view.json"
        if view.is_file():
            try:
                doc = json.loads(view.read_text(encoding="utf-8"))
                self._view = [(int(a), int(b)) for a, b in doc.get("lines", [])]
            except (ValueError, TypeError):
                self._view = []

    @property
    def mode(self) -> str:
        """The store's mode (``chat`` or ``corpus``) from ``store.json``."""
        return store_mode(self.path)

    @property
    def count(self) -> int:
        return len(self._msgs)

    @property
    def not_in_view(self) -> int:
        """The messages past the saved view: logged, not in the view yet."""
        return max(len(self._msgs) - self._view_n, 0)

    def pending_ids(self) -> list[tuple[int, int]]:
        """Nodes queued by the log that are not written into ``tree/`` yet."""
        out: list[tuple[int, int]] = []
        for msg_i in range(len(self._msgs)):
            for node_id in chain_for_message(msg_i):
                if node_id not in self._nodes:
                    out.append(node_id)
        return out

    @property
    def pending(self) -> int:
        """Number of pending summary nodes not yet written to ``tree/``."""
        return len(self.pending_ids())

    def verify(self):
        """Run structural verification over this store directory."""
        from opendaisugi.pando.verifier import verify_store

        return verify_store(self.path)

    def zoom_child(self, label: str, id: int, n: int, offset: int = 0, size: int = 0) -> str:
        """zoom inside a worker's child store of this store. The label goes
        through child_dir, so it cannot leave the children dir."""
        d = child_dir(self.path, label)
        if not d.is_dir():
            raise FileNotFoundError(f"no worker transcript is named {label!r}")
        return PandoStore.open(d).zoom(id, n, offset, size)

    def message(self, i: int) -> Message:
        if i < 0 or i >= len(self._msgs):
            raise ValueError(f"pando: no message {i}")
        return self._msgs[i]

    def date(self, i: int) -> str:
        return self.message(i).date

    def day(self, day: str) -> list[Message]:
        if not re.match(r"^\d{4}-\d{2}-\d{2}$", day):
            raise ValueError(f"pando: {day!r} is not a day like 2026-10-08")
        return [m for m in self._msgs if m.date.startswith(day)]

    def _line(self, level: int, idx: int) -> str:
        text = self._nodes.get((level, idx), UNBUILT)
        return f"{idx << level}+{1 << level}|{_flat(text)}\n"

    def roots(self) -> list[tuple[int, int]]:
        out, first = [], 0
        for lvl in range(_MAX_LEVEL, -1, -1):
            if (len(self._msgs) >> lvl) & 1:
                out.append((lvl, first >> lvl))
                first += 1 << lvl
        return out

    def _root_hint(self) -> str:
        roots = self.roots()
        if not roots:
            return " The chat is empty."
        return " The root nodes are " + ", ".join(f"{i << lv}+{1 << lv}" for lv, i in roots) + "."

    def _zoom_text(self, id_: int, n: int) -> str:
        if id_ < 0 or n <= 0 or n & (n - 1):
            raise ValueError(
                f"node {id_}+{n}: n must be a power of two and id at least 0" + self._root_hint()
            )
        level = n.bit_length() - 1
        if level > _MAX_LEVEL or id_ % n:
            raise ValueError(f"node {id_}+{n}: id must be a multiple of n" + self._root_hint())
        if id_ + n - 1 >= len(self._msgs):
            raise ValueError(
                f"pando: node {id_}+{n}: no such node; the chat has {len(self._msgs)} messages"
                + self._root_hint()
            )
        if level == 0:
            # A row stored before the cleaner is cleaned when shown (O42).
            return _clean(self.message(id_).text)
        idx = id_ // n
        return self._line(level - 1, 2 * idx) + self._line(level - 1, 2 * idx + 1)

    def zoom(self, id: int, n: int, offset: int = 0, size: int = 0) -> str:
        """Open a node (``n`` = 1 is the message word for word), by pages."""
        text = self._zoom_text(id, n)
        if offset < 0 or size < 0:
            raise ValueError("pando: offset and size must not be negative")
        if size == 0 or size > ZOOM_PAGE_BYTES:
            size = ZOOM_PAGE_BYTES
        raw = text.encode("utf-8")
        if offset == 0 and len(raw) <= size:
            return text
        offset = min(offset, len(raw))
        start = offset
        while start < len(raw) and (raw[start] & 0xC0) == 0x80:
            start += 1
        if offset != 0 and start >= len(raw):
            raise ValueError(f"pando: the offset is past the end: the node has {len(raw)} bytes")
        end = start + size
        if end >= len(raw):
            end = len(raw)
        else:
            while end > start and (raw[end] & 0xC0) == 0x80:
                end -= 1
            if end == start:
                end = start + 1
                while end < len(raw) and (raw[end] & 0xC0) == 0x80:
                    end += 1
        page = raw[start:end].decode("utf-8", errors="replace")
        tail = "End." if end >= len(raw) else f"More: offset {end}"
        return f"{page}\n[bytes {start}-{end} of {len(raw)}. {tail}]"

    def view_lines(self) -> list[tuple[str, str]]:
        """The saved view as ``(node name, one-line text)``, oldest first."""
        return [
            (f"{i << lv}+{1 << lv}", _flat(self._nodes.get((lv, i), UNBUILT)))
            for lv, i in self._view
        ]

    def recall(self, query: str, k: int = 8):
        from opendaisugi.pando.recall import recall

        return recall(self, query, k)
