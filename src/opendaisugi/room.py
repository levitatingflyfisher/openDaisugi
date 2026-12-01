"""Willow BFT hash-graph CRDT rooms for multi-human and multi-model sync.

Pure Python 3.12 standard library only. Each event and summary is stored as one
immutable content-addressed JSON file under ``<rooms_root>/<room_id>/``:

    <rooms_root>/<room_id>/
        room.json
        events/<event_id>.json
        summaries/<summary_id>.json

Canonical hashing rule (shared across Python, Go, and Rust clients):
    canonical_json(obj) = json.dumps(obj, sort_keys=True, separators=(",", ":"), ensure_ascii=False)
    id = sha256(canonical_json(fields).encode("utf-8")).hexdigest()[:24]

Every ingested event is checked for:
1. Content hash integrity (recomputed SHA-256 must match ``event_id`` and filename).
2. Required single-line summary tail (1..240 chars) for human, bot_reply, and system events.
3. Causal delivery (events with missing parents stay quarantined until parents arrive).
4. Kleppmann ``before(u)`` validity (``reply_to`` and lease ``prompt_id`` must appear
   in the transitive parent cone of ``u``).
"""

from __future__ import annotations

import hashlib
import heapq
import hmac
import http.client
import http.server
import json
import os
import re
import shlex
import shutil
import socket
import subprocess
import tempfile
import threading
import time
import urllib.parse
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path, PurePosixPath
from typing import Any

from opendaisugi.datahome import data_home, make_private_dirs, usable

ROOM_VERSION = 1
DEFAULT_MAX_VIEW_BYTES = 32_768
MIN_VIEW_BYTES = 256
MAX_HTTP_BODY_BYTES = 16 * 1024 * 1024
BLOB_INLINE_THRESHOLD_BYTES = 1_024
MAX_SUMMARY_CHARS = 240
DEFAULT_HTTP_BIND = "127.0.0.1:8097"

VALID_KINDS = frozenset({"human", "bot_reply", "system", "lease"})
SUMMARY_REQUIRED_KINDS = frozenset({"human", "bot_reply", "system"})
VALID_TRANSPORTS = frozenset({"git", "ssh", "http", "dir"})

SUMMARY_HINT = (
    "Include --summary '...' or end the message with "
    "<summary>one-line summary</summary> (1-240 chars)."
)
PANDO_MISSING_NOTICE = (
    "note: no local pando store found (willow works standalone; "
    "run 'daisugi pando --help' to enable personal memory recall)."
)

_ROOM_NAME_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$")
_HEX24_RE = re.compile(r"^[0-9a-f]{24}$")
_HEX_PREFIX_RE = re.compile(r"^[0-9a-f]{4,24}$")
_BRANCH_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$")
_SSH_HOST_RE = re.compile(r"^[a-zA-Z0-9][a-zA-Z0-9._@+-]{0,254}$")
_INLINE_SUMMARY_TAG_RE = re.compile(r"<summary>(.*?)</summary>\s*$", re.DOTALL | re.IGNORECASE)
_TRAILING_SUMMARY_LINE_RE = re.compile(
    r"(?:\r?\n)[ \t]*Summary:[ \t]*([^\r\n]*)[ \t]*$", re.IGNORECASE
)
_MD_PREFIX_RE = re.compile(r"^(?:#{1,6}\s+|[-*+]\s+|>\s+)+")
_MD_RULE_ONLY_RE = re.compile(r"^[-*_`~=#]{3,}$")
_HUMAN_SUMMARY_FALLBACK = "Human prompt"


_HTTP_USERINFO = re.compile(r"(?i)(https?://)[^\r\n/?#]*@")
_URL_PASSWORD = re.compile(r"(://[^\r\n/?#:@]*):[^\r\n/?#]*@")

INVITE_TOKEN_NOTE = (
    "note: the room's token is left out of this invite, so joining with it may fail. "
    "Add --show-token to include it."
)
INVITE_LOGIN_NOTE = (
    "note: the login in the remote's address is left out of this invite. "
    "Whoever joins needs their own."
)


def hide_url_secrets(text: str) -> str:
    """``text`` with the secrets cut out of every URL in it.

    An http URL loses everything before its ``@``, because a token is often the
    user name there. Any other URL loses only the password.
    It cuts too much rather than too little when a URL is malformed.
    """
    return _URL_PASSWORD.sub(r"\1@", _HTTP_USERINFO.sub(r"\1", text))


class RoomError(ValueError):
    """Base error for Willow room operations."""

    def __init__(
        self,
        message: str,
        *,
        code: str = "room_error",
        hint: str | None = None,
    ) -> None:
        # git and http errors quote the remote's URL.
        super().__init__(hide_url_secrets(message))
        self.code = code
        self.hint = hint

    def to_error_dict(self) -> dict[str, Any]:
        doc: dict[str, Any] = {"ok": False, "error": str(self), "code": self.code}
        if self.hint:
            doc["hint"] = self.hint
        return doc


class RoomTamperError(RoomError):
    """Raised when an event or summary fails content-hash, schema, or room checks."""


def canonical_json(obj: Any) -> str:
    """Serialize ``obj`` in canonical cross-language JSON form."""
    return json.dumps(obj, sort_keys=True, separators=(",", ":"), ensure_ascii=False)


def sha256_hex(text: str) -> str:
    """Return full 64-char lowercase SHA-256 hex digest of UTF-8 ``text``."""
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def sha256_hex24(text: str) -> str:
    """Return 24-char lowercase SHA-256 hex prefix of UTF-8 ``text``."""
    return sha256_hex(text)[:24]


def validate_room_name(name: str) -> str:
    """Validate a room identifier and fail closed against path traversal."""
    if not isinstance(name, str) or not _ROOM_NAME_RE.fullmatch(name):
        raise RoomError(
            f"invalid room name {name!r}: must match ^[a-zA-Z0-9][a-zA-Z0-9._-]{{0,63}}$",
            code="invalid_room_name",
        )
    if "/" in name or "\\" in name or ".." in name:
        raise RoomError(
            f"invalid room name {name!r}: path separators and '..' are not allowed",
            code="invalid_room_name",
        )
    return name


def _validate_hex24(value: str, label: str) -> str:
    if not isinstance(value, str) or not _HEX24_RE.fullmatch(value):
        raise RoomError(
            f"invalid {label} {value!r}: expected 24 lowercase hex chars",
            code="invalid_hash",
        )
    return value


def _validate_int_nonneg(value: Any, label: str) -> int:
    if isinstance(value, bool) or not isinstance(value, int) or value < 0:
        raise RoomError(
            f"invalid {label} {value!r}: expected non-negative integer",
            code="invalid_integer",
        )
    return value


def validate_summary_value(summary: Any, *, required: bool = True) -> str | None:
    """Validate an event ``payload['summary']`` string (1..240 chars, single-line trimmed)."""
    if summary is None:
        if required:
            raise RoomError(
                "missing required event summary",
                code="missing_summary",
                hint=SUMMARY_HINT,
            )
        return None
    if not isinstance(summary, str):
        raise RoomError(
            "event summary must be a string",
            code="invalid_summary",
            hint=SUMMARY_HINT,
        )
    if "\n" in summary or "\r" in summary:
        raise RoomError(
            "event summary must be a single line",
            code="invalid_summary",
            hint=SUMMARY_HINT,
        )
    trimmed = summary.strip()
    if not trimmed:
        raise RoomError(
            "event summary must be non-empty",
            code="missing_summary",
            hint=SUMMARY_HINT,
        )
    if summary != trimmed:
        raise RoomError(
            "event summary must be trimmed without leading or trailing whitespace",
            code="invalid_summary",
            hint=SUMMARY_HINT,
        )
    if len(trimmed) > MAX_SUMMARY_CHARS:
        raise RoomError(
            f"event summary exceeds {MAX_SUMMARY_CHARS} chars ({len(trimmed)} chars)",
            code="summary_too_long",
            hint=SUMMARY_HINT,
        )
    return trimmed


def derive_human_summary(text: str) -> str:
    """Synthesize a clean 1..240 char single-line summary from human prompt text.

    Picks the first non-empty meaningful line (skipping blank lines, fenced code
    delimiters, and horizontal rules), strips leading markdown heading, bullet,
    or quote markers, collapses whitespace to single spaces, and truncates
    cleanly at a word boundary with ``...`` when exceeding ``MAX_SUMMARY_CHARS``.
    Falls back to ``"Human prompt"`` when ``text`` has no usable characters.
    """
    if not isinstance(text, str):
        raise RoomError("event text must be a string", code="invalid_text")

    chosen = ""
    for raw_line in text.splitlines():
        collapsed = " ".join(raw_line.split())
        if not collapsed:
            continue
        if collapsed.startswith(("```", "~~~")) or _MD_RULE_ONLY_RE.fullmatch(collapsed):
            continue
        cleaned = _MD_PREFIX_RE.sub("", collapsed).strip()
        if cleaned:
            chosen = cleaned
            break

    if not chosen:
        return _HUMAN_SUMMARY_FALLBACK

    if len(chosen) <= MAX_SUMMARY_CHARS:
        return chosen

    limit = MAX_SUMMARY_CHARS - 3
    prefix = chosen[:limit]
    if chosen[limit].isspace():
        cut_text = prefix.rstrip()
    else:
        space_idx = prefix.rfind(" ")
        if space_idx >= 20:
            cut_text = prefix[:space_idx].rstrip()
        else:
            cut_text = prefix.rstrip()
    if not cut_text:
        cut_text = prefix
    return f"{cut_text}..."


def extract_summary_and_text(
    text: str,
    summary: str | None = None,
    *,
    allow_auto_summary: bool = False,
) -> tuple[str, str]:
    """Extract and validate ``(clean_text, clean_summary)`` for a posted event.

    Accepts either an explicit ``summary`` argument or an inline tail inside
    ``text`` using ``<summary>...</summary>`` or a trailing ``Summary: ...`` line.
    When ``allow_auto_summary=True`` (used for ``human`` posts) and no explicit
    or inline summary is supplied, synthesizes a 1..240 char single-line summary
    via :func:`derive_human_summary`. Otherwise raises ``RoomError`` fail-closed.
    """
    if not isinstance(text, str):
        raise RoomError("event text must be a string", code="invalid_text")
    if summary is not None:
        if not isinstance(summary, str):
            raise RoomError(
                "event summary must be a string",
                code="invalid_summary",
                hint=SUMMARY_HINT,
            )
        if "\n" in summary or "\r" in summary:
            raise RoomError(
                "event summary must be a single line",
                code="invalid_summary",
                hint=SUMMARY_HINT,
            )
        validated = validate_summary_value(summary.strip(), required=True)
        assert validated is not None
        return text, validated

    tag_match = _INLINE_SUMMARY_TAG_RE.search(text)
    if tag_match is not None:
        clean_sum = " ".join(tag_match.group(1).splitlines()).strip()
        validated = validate_summary_value(clean_sum, required=True)
        assert validated is not None
        clean_text = text[: tag_match.start()].rstrip()
        return clean_text, validated

    line_match = _TRAILING_SUMMARY_LINE_RE.search(text)
    if line_match is not None:
        clean_sum = line_match.group(1).strip()
        validated = validate_summary_value(clean_sum, required=True)
        assert validated is not None
        clean_text = text[: line_match.start()].rstrip()
        return clean_text, validated

    if allow_auto_summary:
        return text, derive_human_summary(text)

    raise RoomError(
        "missing required event summary",
        code="missing_summary",
        hint=SUMMARY_HINT,
    )


_URL_SCHEME = re.compile(r"[A-Za-z][A-Za-z0-9+.-]*")
_URL_AUTHORITY = re.compile(
    r"(?:[^@ \t]*@)?"
    r"(?:\[[0-9A-Fa-f:.]+(?:%25[A-Za-z0-9._~-]+)?\]|[^@:\[\] \t]+)"
    r"(?::[0-9]{1,5})?"
)
BAD_ADDRESS = (
    "refusing the remote's address, because a secret in it could be printed. "
    "Percent-encode any /, ?, # or @ in a user name or password, and any ?, # or @ in a path "
    "(write @ as %40). The port is a number, there is no query string, and an ssh address "
    "holds no password. Give a relay token with --auth-token."
)


def _check_remote_address(target: str) -> None:
    """Refuse an address whose secret ``hide_url_secrets`` could not find.

    Every remote passes here before it is saved, used or printed, so the
    refusal never quotes it.
    """
    scheme, url, rest = target.partition("://")
    if url:
        authority, _, path = rest.partition("/")
        ok = _URL_SCHEME.fullmatch(scheme) and "?" not in rest and "#" not in rest
        if scheme.lower() != "file" or authority:
            ok = ok and _URL_AUTHORITY.fullmatch(authority) and "@" not in path
    else:
        # user:password@host:/path reads as host "user" and a path.
        host, _, path = target.partition(":")
        ok = "/" in host or path.startswith("/") or "@" not in path
    if not ok:
        raise RoomError(BAD_ADDRESS, code="invalid_remote")


def _validate_git_url(repo_url_or_path: str) -> str:
    if not isinstance(repo_url_or_path, str) or not repo_url_or_path.strip():
        raise RoomError("git remote must be a non-empty URL or path", code="invalid_remote")
    trimmed = repo_url_or_path.strip()
    if trimmed.startswith("-"):
        raise RoomError(
            "refusing git remote: leading '-' is not allowed",
            code="invalid_remote",
        )
    low = trimmed.lower()
    if low.startswith(("ext::", "fd::")):
        raise RoomError(
            "refusing git remote: ext:: and fd:: transports are not allowed",
            code="invalid_remote",
        )
    if "\n" in trimmed or "\r" in trimmed or "\x00" in trimmed:
        raise RoomError("refusing git remote with control characters", code="invalid_remote")
    _check_remote_address(trimmed)
    candidate = Path(trimmed)
    if candidate.exists():
        return str(candidate.resolve())
    return trimmed


def _validate_branch(branch: str) -> str:
    if (
        not isinstance(branch, str)
        or not _BRANCH_RE.fullmatch(branch)
        or ".." in branch
        or branch.endswith(".lock")
        or branch.endswith("/")
        or "//" in branch
    ):
        raise RoomError(f"invalid git branch name {branch!r}", code="invalid_branch")
    return branch


def resolve_data_dir(
    data_dir: Path | str | None = None,
    *,
    env: Mapping[str, str] | None = None,
    home: Path | str | None = None,
) -> Path:
    """Resolve the active openDaisugi data directory.

    Honors explicit ``data_dir``, then ``OPENDAISUGI_HOME``, then
    ``DAISUGI_DATA_DIR``, then ``opendaisugi.datahome.data_home()``.
    """
    if data_dir is not None:
        return Path(data_dir)
    environ = os.environ if env is None else env
    home_path = Path.home() if home is None else Path(home)
    if usable(environ.get("OPENDAISUGI_HOME"), home_path) is not None:
        return data_home(env=environ, home=home_path)
    custom = usable(environ.get("DAISUGI_DATA_DIR"), home_path)
    return custom if custom is not None else data_home(env=environ, home=home_path)


def detect_pando_status(
    data_dir: Path | str | None = None,
    *,
    env: Mapping[str, str] | None = None,
    home: Path | str | None = None,
) -> dict[str, Any]:
    """Check whether any local Pando store exists under ``<data_dir>/pando/``."""
    base = resolve_data_dir(data_dir, env=env, home=home)
    pando_root = base / "pando"
    count = 0
    if pando_root.is_dir() and not pando_root.is_symlink():
        try:
            for entry in pando_root.iterdir():
                if not entry.is_symlink() and entry.is_dir() and not entry.name.startswith("."):
                    count += 1
        except OSError:
            count = 0
    return {
        "pando_detected": count > 0,
        "pando_stores": count,
    }


def default_rooms_root(
    root: Path | str | None = None,
    *,
    env: Mapping[str, str] | None = None,
    home: Path | str | None = None,
) -> Path:
    """Resolve the rooms directory.

    When ``root`` is supplied, use it directly. Otherwise use
    ``<data_dir>/rooms`` where ``data_dir`` honors ``OPENDAISUGI_HOME``, then
    ``DAISUGI_DATA_DIR``, then ``opendaisugi.datahome.data_home()``.
    """
    if root is not None:
        return Path(root)
    return resolve_data_dir(None, env=env, home=home) / "rooms"


def room_dir(
    name: str,
    *,
    root: Path | str | None = None,
    env: Mapping[str, str] | None = None,
    home: Path | str | None = None,
) -> Path:
    """Resolve and containment-check the directory for room ``name``."""
    valid = validate_room_name(name)
    base = default_rooms_root(root, env=env, home=home).resolve()
    target = (base / valid).resolve()
    if target.parent != base:
        raise RoomError(f"room path escaped root directory: {name!r}", code="invalid_room_name")
    return target


def compute_event_id(
    room_id: str,
    author: str,
    kind: str,
    payload: dict[str, Any],
    parents: Sequence[str],
    hlc_ms: int,
) -> str:
    """Compute the deterministic 24-hex SHA-256 event identifier."""
    body = canonical_json(
        {
            "room_id": room_id,
            "author": author,
            "kind": kind,
            "payload": payload,
            "parents": sorted(set(parents)),
            "hlc_ms": hlc_ms,
        }
    )
    return sha256_hex24(body)


def compute_summary_id(
    room_id: str,
    span_hashes: Sequence[str],
    level: int,
    model_id: str,
    summary_text: str,
    hlc_ms: int,
    author: str,
) -> str:
    """Compute the deterministic 24-hex SHA-256 summary identifier."""
    body = canonical_json(
        {
            "room_id": room_id,
            "span_hashes": sorted(set(span_hashes)),
            "level": level,
            "model_id": model_id,
            "summary_text": summary_text,
            "hlc_ms": hlc_ms,
            "author": author,
        }
    )
    return sha256_hex24(body)


@dataclass(frozen=True)
class RoomEvent:
    """Immutable content-addressed event in a Willow hash-graph room."""

    room_id: str
    author: str
    kind: str
    payload: dict[str, Any]
    parents: tuple[str, ...]
    hlc_ms: int
    event_id: str = field(init=False)

    def __post_init__(self) -> None:
        validate_room_name(self.room_id)
        if not isinstance(self.author, str) or not self.author.strip():
            raise RoomError(
                "event author must be a non-empty string",
                code="invalid_author",
                hint="Provide a non-empty author string (for example 'alice' or 'bot-claude').",
            )
        if self.kind not in VALID_KINDS:
            raise RoomError(
                f"invalid event kind {self.kind!r}: expected one of {sorted(VALID_KINDS)}",
                code="invalid_kind",
                hint=f"Use one of: {', '.join(sorted(VALID_KINDS))}.",
            )
        if not isinstance(self.payload, dict):
            raise RoomError("event payload must be a JSON object", code="invalid_payload")
        validate_summary_value(
            self.payload.get("summary"),
            required=self.kind in SUMMARY_REQUIRED_KINDS,
        )
        _validate_int_nonneg(self.hlc_ms, "hlc_ms")
        clean_parents = tuple(sorted({_validate_hex24(p, "parent") for p in self.parents}))
        object.__setattr__(self, "parents", clean_parents)
        eid = compute_event_id(
            self.room_id,
            self.author,
            self.kind,
            self.payload,
            clean_parents,
            self.hlc_ms,
        )
        object.__setattr__(self, "event_id", eid)

    def to_dict(self) -> dict[str, Any]:
        return {
            "event_id": self.event_id,
            "room_id": self.room_id,
            "author": self.author,
            "kind": self.kind,
            "payload": self.payload,
            "parents": list(self.parents),
            "hlc_ms": self.hlc_ms,
        }

    @classmethod
    def from_dict(
        cls,
        data: Any,
        *,
        expected_room_id: str | None = None,
        expected_event_id: str | None = None,
    ) -> RoomEvent:
        if not isinstance(data, dict):
            raise RoomTamperError("event record must be a JSON object", code="invalid_json")
        required = ("event_id", "room_id", "author", "kind", "payload", "parents", "hlc_ms")
        for key in required:
            if key not in data:
                raise RoomTamperError(
                    f"event record missing required field {key!r}",
                    code="missing_field",
                )
        raw_parents = data["parents"]
        if not isinstance(raw_parents, list) or not all(isinstance(p, str) for p in raw_parents):
            raise RoomTamperError(
                "event parents must be a list of strings",
                code="invalid_parents",
            )
        claimed_id = data["event_id"]
        if not isinstance(claimed_id, str):
            raise RoomTamperError("event_id must be a string", code="invalid_event_id")
        if expected_room_id is not None and data["room_id"] != expected_room_id:
            raise RoomTamperError(
                f"event room mismatch: expected {expected_room_id!r}, got {data['room_id']!r}",
                code="room_mismatch",
            )
        try:
            ev = cls(
                room_id=data["room_id"],
                author=data["author"],
                kind=data["kind"],
                payload=data["payload"],
                parents=tuple(raw_parents),
                hlc_ms=data["hlc_ms"],
            )
        except RoomError as exc:
            raise RoomTamperError(str(exc), code=exc.code, hint=exc.hint) from exc
        if ev.event_id != claimed_id:
            raise RoomTamperError(
                f"event hash mismatch: claimed {claimed_id!r}, computed {ev.event_id!r}",
                code="hash_mismatch",
                hint="Recompute event_id from canonical JSON over (room_id, author, kind, payload, parents, hlc_ms).",
            )
        if expected_event_id is not None and ev.event_id != expected_event_id:
            raise RoomTamperError(
                f"event filename mismatch: expected {expected_event_id!r}, got {ev.event_id!r}",
                code="filename_mismatch",
            )
        return ev


@dataclass(frozen=True)
class SummaryNode:
    """Immutable content-addressed summary node in a monotonic G-Set."""

    room_id: str
    span_hashes: tuple[str, ...]
    level: int
    model_id: str
    summary_text: str
    hlc_ms: int
    author: str
    summary_id: str = field(init=False)

    def __post_init__(self) -> None:
        validate_room_name(self.room_id)
        if not self.span_hashes:
            raise RoomError("summary span_hashes must be non-empty", code="invalid_summary")
        clean_span = tuple(sorted({_validate_hex24(h, "span hash") for h in self.span_hashes}))
        object.__setattr__(self, "span_hashes", clean_span)
        _validate_int_nonneg(self.level, "level")
        _validate_int_nonneg(self.hlc_ms, "hlc_ms")
        if not isinstance(self.model_id, str) or not self.model_id.strip():
            raise RoomError("summary model_id must be a non-empty string", code="invalid_summary")
        if not isinstance(self.summary_text, str):
            raise RoomError("summary_text must be a string", code="invalid_summary")
        if not isinstance(self.author, str) or not self.author.strip():
            raise RoomError("summary author must be a non-empty string", code="invalid_author")
        sid = compute_summary_id(
            self.room_id,
            clean_span,
            self.level,
            self.model_id,
            self.summary_text,
            self.hlc_ms,
            self.author,
        )
        object.__setattr__(self, "summary_id", sid)

    @property
    def span_key(self) -> str:
        return f"L{self.level}:{sha256_hex24(canonical_json(list(self.span_hashes)))}"

    def to_dict(self) -> dict[str, Any]:
        return {
            "summary_id": self.summary_id,
            "room_id": self.room_id,
            "span_hashes": list(self.span_hashes),
            "level": self.level,
            "model_id": self.model_id,
            "summary_text": self.summary_text,
            "hlc_ms": self.hlc_ms,
            "author": self.author,
        }

    @classmethod
    def from_dict(
        cls,
        data: Any,
        *,
        expected_room_id: str | None = None,
        expected_summary_id: str | None = None,
    ) -> SummaryNode:
        if not isinstance(data, dict):
            raise RoomTamperError("summary record must be a JSON object", code="invalid_json")
        required = (
            "summary_id",
            "room_id",
            "span_hashes",
            "level",
            "model_id",
            "summary_text",
            "hlc_ms",
            "author",
        )
        for key in required:
            if key not in data:
                raise RoomTamperError(
                    f"summary record missing required field {key!r}",
                    code="missing_field",
                )
        raw_span = data["span_hashes"]
        if not isinstance(raw_span, list) or not all(isinstance(h, str) for h in raw_span):
            raise RoomTamperError(
                "summary span_hashes must be a list of strings",
                code="invalid_summary",
            )
        claimed_id = data["summary_id"]
        if not isinstance(claimed_id, str):
            raise RoomTamperError("summary_id must be a string", code="invalid_summary")
        if expected_room_id is not None and data["room_id"] != expected_room_id:
            raise RoomTamperError(
                f"summary room mismatch: expected {expected_room_id!r}, got {data['room_id']!r}",
                code="room_mismatch",
            )
        try:
            node = cls(
                room_id=data["room_id"],
                span_hashes=tuple(raw_span),
                level=data["level"],
                model_id=data["model_id"],
                summary_text=data["summary_text"],
                hlc_ms=data["hlc_ms"],
                author=data["author"],
            )
        except RoomError as exc:
            raise RoomTamperError(str(exc), code=exc.code, hint=exc.hint) from exc
        if node.summary_id != claimed_id:
            raise RoomTamperError(
                f"summary hash mismatch: claimed {claimed_id!r}, computed {node.summary_id!r}",
                code="hash_mismatch",
            )
        if expected_summary_id is not None and node.summary_id != expected_summary_id:
            raise RoomTamperError(
                f"summary filename mismatch: expected {expected_summary_id!r}, got {node.summary_id!r}",
                code="filename_mismatch",
            )
        return node


def _blob_pointer(room_id: str, event_id: str, text_bytes: int) -> str:
    return (
        f"[blob: {text_bytes} bytes; run 'daisugi willow show {room_id} {event_id}' for full text]"
    )


def _compact_event_entry(room_id: str, ev: RoomEvent) -> tuple[dict[str, Any], int]:
    """Build a compact event dict preserving summary while replacing text with a blob pointer."""
    entry = ev.to_dict()
    text = str(ev.payload.get("text", ""))
    text_bytes = len(text.encode("utf-8"))
    compact_payload = dict(ev.payload)
    compact_payload["text"] = _blob_pointer(room_id, ev.event_id, text_bytes)
    compact_payload["blob_bytes"] = text_bytes
    compact_payload["compacted"] = True
    entry["payload"] = compact_payload
    return entry, text_bytes


class WillowRoom:
    """In-memory BFT hash-graph CRDT replica for a single Willow room."""

    def __init__(self, room_id: str) -> None:
        self.room_id = validate_room_name(room_id)
        self.delivered: dict[str, RoomEvent] = {}
        self.quarantine: dict[str, RoomEvent] = {}
        self.rejected: dict[str, str] = {}
        self.summaries: dict[str, SummaryNode] = {}
        self.rejected_summaries: dict[str, str] = {}

    def _before(self, ev: RoomEvent) -> set[str]:
        """Compute transitive causal closure before(u) over delivered DAG."""
        seen: set[str] = set()
        stack = list(ev.parents)
        while stack:
            parent_id = stack.pop()
            if parent_id in seen:
                continue
            seen.add(parent_id)
            parent_ev = self.delivered.get(parent_id)
            if parent_ev is not None:
                stack.extend(parent_ev.parents)
        return seen

    def _validate_before(self, ev: RoomEvent) -> tuple[bool, str]:
        """Kleppmann before(u) check: depends only on ev and before(u)."""
        reply_to = ev.payload.get("reply_to")
        if reply_to is not None:
            if not isinstance(reply_to, str) or not reply_to:
                return False, "reply_to must be a non-empty event_id string"
            if reply_to not in self._before(ev):
                return False, f"reply_to {reply_to!r} not in causal before(u)"
        if ev.kind == "lease":
            prompt_id = ev.payload.get("prompt_id") or reply_to
            if not isinstance(prompt_id, str) or prompt_id not in self._before(ev):
                return False, f"lease prompt_id {prompt_id!r} not in causal before(u)"
        return True, "ok"

    def ingest_event(self, ev: RoomEvent) -> bool:
        """Ingest one verified ``RoomEvent`` (idempotent, order-independent)."""
        if ev.event_id in self.delivered or ev.event_id in self.rejected:
            return False
        if ev.room_id != self.room_id:
            self.rejected[ev.event_id] = (
                f"room mismatch: expected {self.room_id!r}, got {ev.room_id!r}"
            )
            return False
        recomputed = compute_event_id(
            ev.room_id, ev.author, ev.kind, ev.payload, ev.parents, ev.hlc_ms
        )
        if recomputed != ev.event_id:
            self.rejected[ev.event_id] = f"event hash mismatch: recomputed {recomputed!r}"
            return False
        for parent in ev.parents:
            if parent in self.rejected:
                self.rejected[ev.event_id] = f"parent {parent!r} was rejected"
                return False
        if not all(parent in self.delivered for parent in ev.parents):
            self.quarantine[ev.event_id] = ev
            return False

        ok, reason = self._validate_before(ev)
        if not ok:
            self.rejected[ev.event_id] = reason
            self._reject_dependents(ev.event_id)
            return False

        self.delivered[ev.event_id] = ev
        self.quarantine.pop(ev.event_id, None)
        self._drain_quarantine()
        return True

    def _reject_dependents(self, rejected_id: str) -> None:
        changed = True
        rejected_set = {rejected_id}
        while changed:
            changed = False
            for qid, qev in list(self.quarantine.items()):
                if any(p in rejected_set for p in qev.parents):
                    self.quarantine.pop(qid, None)
                    self.rejected[qid] = f"parent {rejected_id!r} was rejected"
                    rejected_set.add(qid)
                    changed = True

    def _drain_quarantine(self) -> None:
        progressed = True
        while progressed:
            progressed = False
            ready = [
                qev
                for qev in self.quarantine.values()
                if all(p in self.delivered for p in qev.parents)
            ]
            ready.sort(key=lambda e: e.event_id)
            for qev in ready:
                self.quarantine.pop(qev.event_id, None)
                if self.ingest_event(qev):
                    progressed = True

    def ingest_raw_event(
        self, raw: Any, *, expected_event_id: str | None = None
    ) -> tuple[bool, str]:
        """Parse, hash-verify, and ingest a raw JSON event dict."""
        fallback_id = expected_event_id
        if fallback_id is None and isinstance(raw, dict) and isinstance(raw.get("event_id"), str):
            fallback_id = raw["event_id"]
        fallback_id = fallback_id or "invalid"
        try:
            ev = RoomEvent.from_dict(
                raw, expected_room_id=self.room_id, expected_event_id=expected_event_id
            )
        except RoomTamperError as exc:
            self.rejected[fallback_id] = str(exc)
            return False, str(exc)
        if ev.event_id in self.delivered:
            return False, "duplicate"
        accepted = self.ingest_event(ev)
        if accepted:
            return True, "delivered"
        if ev.event_id in self.quarantine:
            return False, "quarantined"
        return False, self.rejected.get(ev.event_id, "rejected")

    def ingest_summary(self, node: SummaryNode) -> bool:
        """Ingest one verified ``SummaryNode`` into the monotonic G-Set."""
        if node.summary_id in self.summaries:
            return False
        if node.room_id != self.room_id:
            self.rejected_summaries[node.summary_id] = (
                f"room mismatch: expected {self.room_id!r}, got {node.room_id!r}"
            )
            return False
        recomputed = compute_summary_id(
            node.room_id,
            node.span_hashes,
            node.level,
            node.model_id,
            node.summary_text,
            node.hlc_ms,
            node.author,
        )
        if recomputed != node.summary_id:
            self.rejected_summaries[node.summary_id] = (
                f"summary hash mismatch: recomputed {recomputed!r}"
            )
            return False
        self.summaries[node.summary_id] = node
        return True

    def ingest_raw_summary(
        self, raw: Any, *, expected_summary_id: str | None = None
    ) -> tuple[bool, str]:
        """Parse, hash-verify, and ingest a raw JSON summary dict."""
        fallback_id = expected_summary_id
        if fallback_id is None and isinstance(raw, dict) and isinstance(raw.get("summary_id"), str):
            fallback_id = raw["summary_id"]
        fallback_id = fallback_id or "invalid"
        try:
            node = SummaryNode.from_dict(
                raw, expected_room_id=self.room_id, expected_summary_id=expected_summary_id
            )
        except RoomTamperError as exc:
            self.rejected_summaries[fallback_id] = str(exc)
            return False, str(exc)
        if node.summary_id in self.summaries:
            return False, "duplicate"
        accepted = self.ingest_summary(node)
        return accepted, "delivered" if accepted else self.rejected_summaries.get(
            node.summary_id, "rejected"
        )

    def get_event(self, event_id_or_prefix: str) -> RoomEvent:
        """Return a delivered event by exact 24-hex id or unambiguous hex prefix."""
        if not isinstance(event_id_or_prefix, str):
            raise RoomError("event_id must be a string", code="invalid_event_id")
        key = event_id_or_prefix.strip().lower()
        if key in self.delivered:
            return self.delivered[key]
        if _HEX_PREFIX_RE.fullmatch(key):
            matches = [ev for eid, ev in self.delivered.items() if eid.startswith(key)]
            if len(matches) == 1:
                return matches[0]
            if len(matches) > 1:
                raise RoomError(
                    f"ambiguous event_id prefix {key!r}: matches {len(matches)} events",
                    code="ambiguous_event_id",
                )
        raise RoomError(
            f"event {event_id_or_prefix!r} not found in room {self.room_id!r}",
            code="event_not_found",
        )

    def heads(self) -> list[str]:
        """Sorted event IDs that have no delivered children."""
        cited: set[str] = set()
        for ev in self.delivered.values():
            cited.update(ev.parents)
        return sorted(eid for eid in self.delivered if eid not in cited)

    def canonical_summaries(self) -> list[SummaryNode]:
        """Deterministic winning summary per span_key."""
        best: dict[str, SummaryNode] = {}
        for node in self.summaries.values():
            cur = best.get(node.span_key)
            if cur is None or (node.hlc_ms, node.summary_id) > (cur.hlc_ms, cur.summary_id):
                best[node.span_key] = node
        return sorted(best.values(), key=lambda n: (n.level, n.hlc_ms, n.summary_id))

    def latest_summary(self) -> str | None:
        """Return the newest canonical summary text or newest event summary."""
        canon = self.canonical_summaries()
        if canon:
            return canon[-1].summary_text
        ordered = self.ordered_events()
        for ev in reversed(ordered):
            summary = ev.payload.get("summary")
            if isinstance(summary, str) and summary.strip():
                return summary.strip()
        return None

    def digest(self) -> str:
        """Order-independent SHA-256 over all delivered events and summaries."""
        payload = {
            "room_id": self.room_id,
            "events": sorted(self.delivered.keys()),
            "summaries": sorted(self.summaries.keys()),
        }
        return sha256_hex(canonical_json(payload))

    def manifest(self) -> dict[str, Any]:
        """Lightweight room manifest (< 1 KB typical) for delta sync."""
        return {
            "room_id": self.room_id,
            "digest": self.digest(),
            "heads": self.heads(),
            "event_ids": sorted(self.delivered.keys()),
            "summary_ids": sorted(self.summaries.keys()),
        }

    def ordered_events(self) -> list[RoomEvent]:
        """Deterministic causal topological order (tie-broken by hlc_ms, event_id)."""
        in_degree: dict[str, int] = {}
        children: dict[str, list[str]] = {eid: [] for eid in self.delivered}
        for eid, ev in self.delivered.items():
            deg = 0
            for parent in ev.parents:
                if parent in self.delivered:
                    deg += 1
                    children[parent].append(eid)
            in_degree[eid] = deg

        heap: list[tuple[int, str]] = [
            (self.delivered[eid].hlc_ms, eid) for eid, deg in in_degree.items() if deg == 0
        ]
        heapq.heapify(heap)
        out: list[RoomEvent] = []
        while heap:
            _, eid = heapq.heappop(heap)
            out.append(self.delivered[eid])
            for child_id in children[eid]:
                in_degree[child_id] -= 1
                if in_degree[child_id] == 0:
                    heapq.heappush(heap, (self.delivered[child_id].hlc_ms, child_id))
        return out

    def elect_responder(
        self,
        prompt_event_id: str,
        candidates: Sequence[str] = (),
        *,
        epoch: int = 0,
    ) -> str | None:
        """Deterministically elect one responder for ``prompt_event_id``.

        Uses lowest SHA-256 priority hash so multiple bots observing the same
        prompt agree on a single responder without central coordination.
        """
        if prompt_event_id not in self.delivered:
            return None
        _validate_int_nonneg(epoch, "epoch")
        clean_candidates = sorted(
            {c.strip() for c in candidates if isinstance(c, str) and c.strip()}
        )
        if clean_candidates:
            return min(
                clean_candidates,
                key=lambda bot: (
                    sha256_hex(f"{self.room_id}:{prompt_event_id}:{epoch}:{bot}"),
                    bot,
                ),
            )
        claims: list[tuple[int, str, str, str]] = []
        for ev in self.delivered.values():
            if ev.kind != "lease":
                continue
            target = ev.payload.get("prompt_id") or ev.payload.get("reply_to")
            if target != prompt_event_id:
                continue
            ev_epoch = ev.payload.get("epoch", 0)
            if isinstance(ev_epoch, bool) or not isinstance(ev_epoch, int) or ev_epoch < 0:
                continue
            prio = sha256_hex(f"{self.room_id}:{prompt_event_id}:{ev_epoch}:{ev.author}")
            claims.append((ev_epoch, prio, ev.event_id, ev.author))
        if not claims:
            return None
        max_epoch = max(c[0] for c in claims)
        in_epoch = [c for c in claims if c[0] == max_epoch]
        winner = min(in_epoch, key=lambda c: (c[1], c[2]))
        return winner[3]

    def max_hlc_ms(self) -> int:
        top = 0
        for ev in self.delivered.values():
            if ev.hlc_ms > top:
                top = ev.hlc_ms
        for node in self.summaries.values():
            if node.hlc_ms > top:
                top = node.hlc_ms
        return top

    def render_view(self, max_bytes: int = DEFAULT_MAX_VIEW_BYTES) -> dict[str, Any]:
        """Render a deterministic room view strictly ``<= max_bytes`` UTF-8 JSON.

        Events whose text exceeds ``BLOB_INLINE_THRESHOLD_BYTES`` (1,024 UTF-8 bytes),
        or older events trimmed to fit ``max_bytes``, keep their required ``summary``
        intact while replacing bulky text with a ``daisugi willow show`` pointer.
        """
        if max_bytes < MIN_VIEW_BYTES:
            raise RoomError(f"max_bytes must be >= {MIN_VIEW_BYTES}, got {max_bytes}")

        def _encoded_len(obj: dict[str, Any]) -> int:
            return len(canonical_json(obj).encode("utf-8"))

        heads_all = self.heads()
        view: dict[str, Any] = {
            "room_id": self.room_id,
            "digest": self.digest(),
            "event_count": len(self.delivered),
            "summary_count": len(self.summaries),
            "heads": list(heads_all),
            "truncated": False,
            "summaries": [],
            "events": [],
        }

        while view["heads"] and _encoded_len(view) > max_bytes:
            view["heads"].pop()
            view["truncated"] = True

        summary_budget = max(0, int((max_bytes - _encoded_len(view)) * 0.4))
        summary_limit = _encoded_len(view) + summary_budget
        canon_summaries = self.canonical_summaries()
        kept_summaries: list[dict[str, Any]] = []
        for node in reversed(canon_summaries):
            entry = {
                "summary_id": node.summary_id,
                "level": node.level,
                "model_id": node.model_id,
                "author": node.author,
                "hlc_ms": node.hlc_ms,
                "summary_text": node.summary_text,
            }
            candidate = dict(view, summaries=[entry, *kept_summaries])
            if _encoded_len(candidate) <= summary_limit:
                kept_summaries.insert(0, entry)
            else:
                view["truncated"] = True
                break
        view["summaries"] = kept_summaries

        ordered = self.ordered_events()
        all_inline_sized = all(
            len(str(ev.payload.get("text", "")).encode("utf-8")) <= BLOB_INLINE_THRESHOLD_BYTES
            for ev in ordered
        )
        if all_inline_sized:
            full_all = [ev.to_dict() for ev in ordered]
            if _encoded_len(dict(view, events=full_all)) <= max_bytes:
                view["events"] = full_all
                if len(kept_summaries) < len(canon_summaries):
                    view["truncated"] = True
                    while view["events"] and _encoded_len(view) > max_bytes:
                        view["events"].pop(0)
                return view

        base_used = _encoded_len(view)
        full_limit = base_used + int(max(0, max_bytes - base_used) * 0.75)
        kept_events: list[dict[str, Any]] = []
        compact_mode = False
        total_events = len(ordered)
        for idx, ev in enumerate(reversed(ordered)):
            compact_entry, text_bytes = _compact_event_entry(self.room_id, ev)
            has_older = idx + 1 < total_events
            force_compact = compact_mode or text_bytes > BLOB_INLINE_THRESHOLD_BYTES

            if not force_compact:
                full_entry = ev.to_dict()
                candidate = dict(view, events=[full_entry, *kept_events])
                cand_len = _encoded_len(candidate)
                if cand_len <= max_bytes and (idx == 0 or not has_older or cand_len <= full_limit):
                    kept_events.insert(0, full_entry)
                    continue
                compact_mode = True

            # Compact: keep summary intact and swap bulky body for pointer.
            candidate_compact = dict(view, truncated=True, events=[compact_entry, *kept_events])
            if _encoded_len(candidate_compact) <= max_bytes:
                kept_events.insert(0, compact_entry)
                view["truncated"] = True
                continue

            if idx == 0:
                clipped = _clip_event_to_fit(view, compact_entry, max_bytes)
                if clipped is not None:
                    kept_events.insert(0, clipped)
            view["truncated"] = True
            break

        view["events"] = kept_events
        if len(kept_events) < len(ordered) or len(kept_summaries) < len(canon_summaries):
            view["truncated"] = True
        while view["events"] and _encoded_len(view) > max_bytes:
            view["events"].pop(0)
            view["truncated"] = True
        while view["summaries"] and _encoded_len(view) > max_bytes:
            view["summaries"].pop(0)
            view["truncated"] = True
        return view

    def render_markdown(self, max_bytes: int = DEFAULT_MAX_VIEW_BYTES) -> str:
        """Render a bounded markdown view strictly ``<= max_bytes`` UTF-8 bytes."""
        if max_bytes < MIN_VIEW_BYTES:
            raise RoomError(f"max_bytes must be >= {MIN_VIEW_BYTES}, got {max_bytes}")

        heads_list = self.heads()
        heads_preview = ", ".join(h[:8] for h in heads_list[:8])
        if len(heads_list) > 8:
            heads_preview += f", +{len(heads_list) - 8} more"
        header_lines = [
            f"# Willow Room: {self.room_id}",
            f"- Digest: `{self.digest()}`",
            f"- Events: {len(self.delivered)} | Summaries: {len(self.summaries)} | Heads: {heads_preview or 'none'}",
        ]
        header = "\n".join(header_lines) + "\n"

        ordered = self.ordered_events()
        canon_summaries = self.canonical_summaries()
        summary_lines = [
            f"- [L{n.level} | {n.model_id} | {n.author}] {_single_line(n.summary_text)}"
            for n in canon_summaries
        ]

        omitted_note = f"_(older events omitted to stay within {max_bytes} bytes)_\n"

        def _assemble(s_lines: list[str], e_lines: list[str], truncated: bool) -> str:
            parts = [header]
            if s_lines:
                parts.append("\n## Summaries\n" + "\n".join(s_lines) + "\n")
            if e_lines or truncated:
                parts.append("\n## Recent Events\n")
                if truncated:
                    parts.append(omitted_note)
                if e_lines:
                    parts.append("\n".join(e_lines) + "\n")
            return "".join(parts)

        kept_summaries: list[str] = []
        summary_cap = max(len(header.encode("utf-8")), int(max_bytes * 0.4))
        truncated = False
        for line in reversed(summary_lines):
            trial = _assemble([line, *kept_summaries], [], False)
            if len(trial.encode("utf-8")) <= summary_cap:
                kept_summaries.insert(0, line)
            else:
                truncated = True
                break

        total_events = len(ordered)
        all_inline_sized = all(
            len(str(ev.payload.get("text", "")).encode("utf-8")) <= BLOB_INLINE_THRESHOLD_BYTES
            for ev in ordered
        )
        if all_inline_sized:
            all_lines = [_format_event_md_line(self.room_id, ev, compact=False) for ev in ordered]
            full_doc = _assemble(kept_summaries, all_lines, truncated)
            if len(full_doc.encode("utf-8")) <= max_bytes:
                return full_doc

        base_md_len = len(_assemble(kept_summaries, [], True).encode("utf-8"))
        full_md_limit = base_md_len + int(max(0, max_bytes - base_md_len) * 0.75)
        kept_events: list[str] = []
        compact_mode = False
        for idx, ev in enumerate(reversed(ordered)):
            text_bytes = len(str(ev.payload.get("text", "")).encode("utf-8"))
            has_more = idx + 1 < total_events
            force_compact = compact_mode or text_bytes > BLOB_INLINE_THRESHOLD_BYTES

            if not force_compact:
                full_line = _format_event_md_line(self.room_id, ev, compact=False)
                trial = _assemble(kept_summaries, [full_line, *kept_events], truncated or has_more)
                trial_len = len(trial.encode("utf-8"))
                if trial_len <= max_bytes and (
                    idx == 0 or not has_more or trial_len <= full_md_limit
                ):
                    kept_events.insert(0, full_line)
                    continue
                compact_mode = True

            compact_line = _format_event_md_line(self.room_id, ev, compact=True)
            trial_compact = _assemble(
                kept_summaries, [compact_line, *kept_events], truncated or has_more
            )
            if len(trial_compact.encode("utf-8")) <= max_bytes:
                kept_events.insert(0, compact_line)
                continue

            if idx == 0:
                base_len = len(_assemble(kept_summaries, [], True).encode("utf-8"))
                avail = max_bytes - base_len - 8
                if avail > 24:
                    kept_events.insert(0, _utf8_truncate(compact_line, avail) + "...")
            truncated = True
            break

        result = _assemble(
            kept_summaries,
            kept_events,
            truncated or len(kept_events) < total_events,
        )
        if len(result.encode("utf-8")) > max_bytes:
            result = _utf8_truncate(result, max_bytes)
        return result


def _single_line(text: str) -> str:
    return " ".join(text.splitlines()).strip()


def _format_event_md_line(room_id: str, ev: RoomEvent, *, compact: bool = False) -> str:
    meta_parts = [ev.kind]
    if ev.payload.get("model"):
        meta_parts.append(f"model={ev.payload['model']}")
    if ev.payload.get("reply_to"):
        meta_parts.append(f"reply_to={str(ev.payload['reply_to'])[:8]}")
    raw_text = str(ev.payload.get("text", ""))
    text_bytes = len(raw_text.encode("utf-8"))
    summary = str(ev.payload.get("summary", "")).strip()
    if compact:
        pointer = _blob_pointer(room_id, ev.event_id, text_bytes)
        body = f"{summary} {pointer}".strip() if summary else pointer
        return f"- [{ev.event_id[:8]}] {ev.author} ({' '.join(meta_parts)}): {body}"
    text = _single_line(raw_text)
    if summary and summary != text:
        body = f"{text} | summary: {summary}" if text else summary
    else:
        body = text or summary
    return f"- [{ev.event_id[:8]}] {ev.author} ({' '.join(meta_parts)}): {body}"


def _utf8_truncate(text: str, max_bytes: int) -> str:
    encoded = text.encode("utf-8")
    if len(encoded) <= max_bytes:
        return text
    if max_bytes <= 0:
        return ""
    return encoded[:max_bytes].decode("utf-8", errors="ignore")


def _clip_event_to_fit(
    base_view: dict[str, Any], entry: dict[str, Any], max_bytes: int
) -> dict[str, Any] | None:
    text = str(entry["payload"].get("text", ""))
    lo, hi = 0, len(text)
    best: dict[str, Any] | None = None
    while lo <= hi:
        mid = (lo + hi) // 2
        trimmed_payload = dict(entry["payload"], text=text[:mid] + "...")
        cand_entry = dict(entry, payload=trimmed_payload)
        cand_view = dict(base_view, truncated=True, events=[cand_entry])
        if len(canonical_json(cand_view).encode("utf-8")) <= max_bytes:
            best = cand_entry
            lo = mid + 1
        else:
            hi = mid - 1
    return best


def _atomic_write_json(path: Path, data: dict[str, Any], *, mode: int | None = None) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    content = canonical_json(data) + "\n"
    fd, tmp_name = tempfile.mkstemp(prefix=".tmp-", suffix=".json", dir=str(path.parent))
    try:
        if mode is not None:
            os.fchmod(fd, mode)
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(content)
        os.replace(tmp_name, path)
    except Exception:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def validate_remote_config(
    transport: str,
    target: str,
    *,
    branch: str | None = None,
    auth_token: str | None = None,
) -> dict[str, str]:
    """Validate and normalize a room remote configuration dict."""
    if not isinstance(transport, str) or transport not in VALID_TRANSPORTS:
        raise RoomError(
            f"invalid transport {transport!r}: expected one of {sorted(VALID_TRANSPORTS)}",
            code="invalid_transport",
        )
    if not isinstance(target, str) or not target.strip():
        raise RoomError("remote target must be a non-empty string", code="invalid_remote")
    if "\n" in target or "\r" in target or "\x00" in target:
        raise RoomError("remote target must not contain control characters", code="invalid_remote")

    cfg: dict[str, str] = {"transport": transport}
    if transport == "git":
        cfg["target"] = _validate_git_url(target)
        cfg["branch"] = _validate_branch(branch or "main")
    elif transport == "ssh":
        parse_ssh_target(target)
        cfg["target"] = target.strip()
    elif transport == "http":
        cfg["target"] = _validate_http_url(target)
        if auth_token is not None and auth_token != "":
            if not isinstance(auth_token, str) or "\n" in auth_token or "\r" in auth_token:
                raise RoomError("invalid auth_token", code="invalid_auth_token")
            cfg["auth_token"] = auth_token
    else:
        raw_dir = target.strip()
        if raw_dir.startswith("-"):
            raise RoomError("invalid dir target", code="invalid_remote")
        if "://" in raw_dir:
            _check_remote_address(raw_dir)
        cfg["target"] = raw_dir
    return cfg


def init_room(
    name: str,
    *,
    root: Path | str | None = None,
    created_ms: int | None = None,
) -> Path:
    """Create a Willow room directory layout (idempotent)."""
    valid = validate_room_name(name)
    rdir = room_dir(valid, root=root)
    make_private_dirs(rdir)
    (rdir / "events").mkdir(exist_ok=True)
    (rdir / "summaries").mkdir(exist_ok=True)
    meta_path = rdir / "room.json"
    if meta_path.exists():
        meta = json.loads(meta_path.read_text(encoding="utf-8"))
        if meta.get("room_id") != valid:
            raise RoomTamperError(
                f"existing room.json has room_id={meta.get('room_id')!r}, expected {valid!r}",
                code="room_mismatch",
            )
        return rdir
    ts = (
        int(time.time() * 1000)
        if created_ms is None
        else _validate_int_nonneg(created_ms, "created_ms")
    )
    _atomic_write_json(
        meta_path,
        {
            "version": ROOM_VERSION,
            "room_id": valid,
            "created_ms": ts,
        },
    )
    return rdir


def _read_room_meta(rdir: Path) -> dict[str, Any]:
    meta_path = rdir / "room.json"
    if not meta_path.is_file():
        raise RoomError(f"no Willow room at {rdir}: missing room.json", code="room_not_found")
    try:
        meta = json.loads(meta_path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise RoomError(
            f"unreadable room.json at {meta_path}: {exc}", code="invalid_room_meta"
        ) from exc
    if not isinstance(meta, dict):
        raise RoomError(
            f"invalid room.json at {meta_path}: expected JSON object", code="invalid_room_meta"
        )
    validate_room_name(meta.get("room_id"))
    return meta


def _read_room_id(rdir: Path) -> str:
    return str(_read_room_meta(rdir)["room_id"])


def read_room_remote(rdir: Path | str) -> dict[str, str] | None:
    """Read and validate the saved ``remote`` config from ``room.json``, if any."""
    meta = _read_room_meta(Path(rdir))
    raw_remote = meta.get("remote")
    if raw_remote is None:
        return None
    if not isinstance(raw_remote, dict):
        raise RoomError("invalid 'remote' field in room.json", code="invalid_remote")
    return validate_remote_config(
        str(raw_remote.get("transport", "")),
        str(raw_remote.get("target", "")),
        branch=raw_remote.get("branch"),
        auth_token=raw_remote.get("auth_token"),
    )


def _target_has_embedded_credentials(target: str) -> bool:
    if "://" not in target:
        return False
    try:
        parsed = urllib.parse.urlsplit(target)
    except ValueError:
        return "@" in target
    return bool(parsed.username is not None or parsed.password is not None or "@" in parsed.netloc)


def save_room_remote(
    rdir: Path | str,
    transport: str,
    target: str,
    *,
    branch: str | None = None,
    auth_token: str | None = None,
) -> dict[str, str]:
    """Persist validated default ``remote`` configuration into ``room.json``.

    When ``auth_token`` is present or ``target`` embeds URL credentials,
    writes ``room.json`` with strict ``0600`` mode.
    """
    path = Path(rdir)
    meta = _read_room_meta(path)
    cfg = validate_remote_config(transport, target, branch=branch, auth_token=auth_token)
    updated = dict(meta)
    updated["remote"] = cfg
    needs_private_mode = bool(cfg.get("auth_token")) or _target_has_embedded_credentials(
        cfg["target"]
    )
    mode = 0o600 if needs_private_mode else None
    _atomic_write_json(path / "room.json", updated, mode=mode)
    return cfg


def build_invite_uri(
    room_id: str,
    transport: str,
    target: str,
    *,
    branch: str | None = None,
    auth_token: str | None = None,
) -> str:
    """Build a copy-pasteable ``willow://<transport>/<room_id>?...`` invite URI.

    A login inside ``target`` belongs to the person, not to the room, so it is
    never part of an invite.
    """
    rid = validate_room_name(room_id)
    cfg = validate_remote_config(transport, target, branch=branch, auth_token=auth_token)
    params: list[tuple[str, str]] = [("target", hide_url_secrets(cfg["target"]))]
    if cfg["transport"] == "git" and cfg.get("branch"):
        params.append(("branch", cfg["branch"]))
    if cfg.get("auth_token"):
        params.append(("token", cfg["auth_token"]))
    query = urllib.parse.urlencode(params, quote_via=urllib.parse.quote)
    return f"willow://{cfg['transport']}/{rid}?{query}"


def parse_invite_uri(uri: str) -> dict[str, str]:
    """Parse and fail-closed validate a ``willow://<transport>/<room_id>?...`` URI."""
    if not isinstance(uri, str) or not uri.strip():
        raise RoomError("invite URI must be a non-empty string", code="invalid_invite_uri")
    raw = uri.strip()
    if "\n" in raw or "\r" in raw or "\x00" in raw:
        raise RoomError("invite URI must not contain control characters", code="invalid_invite_uri")
    try:
        parsed = urllib.parse.urlsplit(raw)
    except ValueError:
        raise RoomError("invalid invite URI", code="invalid_invite_uri") from None
    if parsed.scheme != "willow":
        raise RoomError(
            f"invalid invite URI scheme {parsed.scheme!r}: expected 'willow://'",
            code="invalid_invite_uri",
        )
    transport = parsed.netloc
    if transport not in VALID_TRANSPORTS:
        raise RoomError(
            f"invalid invite transport {transport!r}: expected one of {sorted(VALID_TRANSPORTS)}",
            code="invalid_transport",
        )
    room_path = parsed.path.lstrip("/")
    if not room_path or "/" in room_path:
        raise RoomError(
            f"invalid invite URI room path {parsed.path!r}: expected willow://<transport>/<room_id>?...",
            code="invalid_invite_uri",
        )
    rid = validate_room_name(room_path)
    qs = urllib.parse.parse_qs(parsed.query, keep_blank_values=False)
    target_list = qs.get("target")
    if not target_list or not target_list[0].strip():
        raise RoomError(
            "invite URI missing required 'target' query parameter",
            code="invalid_invite_uri",
        )
    target = target_list[0]
    branch = qs.get("branch", [None])[0]
    token = qs.get("token", qs.get("auth_token", [None]))[0]
    cfg = validate_remote_config(transport, target, branch=branch, auth_token=token)
    return {"room_id": rid, **cfg}


def load_room(rdir: Path | str) -> WillowRoom:
    """Load and verify a Willow room from disk."""
    path = Path(rdir)
    rid = _read_room_id(path)
    room = WillowRoom(rid)

    events_dir = path / "events"
    if events_dir.is_dir():
        for file_path in sorted(events_dir.glob("*.json")):
            try:
                raw = json.loads(file_path.read_text(encoding="utf-8"))
            except (OSError, json.JSONDecodeError) as exc:
                room.rejected[file_path.stem] = f"invalid JSON: {exc}"
                continue
            room.ingest_raw_event(raw, expected_event_id=file_path.stem)

    summaries_dir = path / "summaries"
    if summaries_dir.is_dir():
        for file_path in sorted(summaries_dir.glob("*.json")):
            try:
                raw = json.loads(file_path.read_text(encoding="utf-8"))
            except (OSError, json.JSONDecodeError) as exc:
                room.rejected_summaries[file_path.stem] = f"invalid JSON: {exc}"
                continue
            room.ingest_raw_summary(raw, expected_summary_id=file_path.stem)

    return room


def persist_event(rdir: Path, ev: RoomEvent) -> Path:
    """Write an immutable verified event file if not already on disk."""
    target = rdir / "events" / f"{ev.event_id}.json"
    if not target.exists():
        _atomic_write_json(target, ev.to_dict())
    return target


def persist_summary(rdir: Path, node: SummaryNode) -> Path:
    """Write an immutable verified summary file if not already on disk."""
    target = rdir / "summaries" / f"{node.summary_id}.json"
    if not target.exists():
        _atomic_write_json(target, node.to_dict())
    return target


def post_event(
    rdir: Path | str,
    *,
    author: str,
    text: str,
    summary: str | None = None,
    kind: str = "human",
    reply_to: str | None = None,
    model: str | None = None,
    hlc_ms: int | None = None,
) -> RoomEvent:
    """Append a new causal event to ``rdir`` citing all current heads."""
    path = Path(rdir)
    room = load_room(path)
    if kind not in VALID_KINDS:
        raise RoomError(
            f"invalid event kind {kind!r}: expected one of {sorted(VALID_KINDS)}",
            code="invalid_kind",
            hint=f"Use one of: {', '.join(sorted(VALID_KINDS))}.",
        )
    if reply_to is not None and reply_to not in room.delivered:
        raise RoomError(
            f"reply_to {reply_to!r} is not a delivered event in room {room.room_id!r}",
            code="invalid_before_u",
        )

    if kind in SUMMARY_REQUIRED_KINDS:
        clean_text, clean_summary = extract_summary_and_text(
            text,
            summary,
            allow_auto_summary=(kind == "human"),
        )
        payload: dict[str, Any] = {"text": clean_text, "summary": clean_summary}
    else:
        payload = {"text": text}
        if summary is not None:
            clean_text, clean_summary = extract_summary_and_text(text, summary)
            payload["text"] = clean_text
            payload["summary"] = clean_summary
        else:
            try:
                clean_text, clean_summary = extract_summary_and_text(text, None)
                payload["text"] = clean_text
                payload["summary"] = clean_summary
            except RoomError:
                auto_sum = f"Lease claim by {author}".strip()[:MAX_SUMMARY_CHARS]
                if auto_sum:
                    payload["summary"] = auto_sum

    if reply_to is not None:
        payload["reply_to"] = reply_to
    if model is not None:
        payload["model"] = model
    if kind == "lease" and reply_to is not None:
        payload["prompt_id"] = reply_to

    ts = (
        max(int(time.time() * 1000), room.max_hlc_ms() + 1)
        if hlc_ms is None
        else _validate_int_nonneg(hlc_ms, "hlc_ms")
    )
    ev = RoomEvent(
        room_id=room.room_id,
        author=author,
        kind=kind,
        payload=payload,
        parents=tuple(room.heads()),
        hlc_ms=ts,
    )
    if not room.ingest_event(ev):
        reason = room.rejected.get(ev.event_id, "event failed causal validation")
        raise RoomError(reason, code="invalid_before_u")
    persist_event(path, ev)
    return ev


def post_summary(
    rdir: Path | str,
    *,
    author: str,
    model_id: str,
    summary_text: str,
    span_hashes: Sequence[str],
    level: int = 0,
    hlc_ms: int | None = None,
) -> SummaryNode:
    """Append an immutable summary node to ``rdir``."""
    path = Path(rdir)
    room = load_room(path)
    ts = (
        max(int(time.time() * 1000), room.max_hlc_ms() + 1)
        if hlc_ms is None
        else _validate_int_nonneg(hlc_ms, "hlc_ms")
    )
    node = SummaryNode(
        room_id=room.room_id,
        span_hashes=tuple(span_hashes),
        level=level,
        model_id=model_id,
        summary_text=summary_text,
        hlc_ms=ts,
        author=author,
    )
    room.ingest_summary(node)
    persist_summary(path, node)
    return node


@dataclass(frozen=True)
class SyncResult:
    """Counts and converged state returned by any room sync transport."""

    room_id: str
    transport: str
    pulled_events: int
    pushed_events: int
    pulled_summaries: int
    pushed_summaries: int
    rejected_events: int
    rejected_summaries: int
    quarantined_events: int
    digest: str
    heads: list[str]

    def to_dict(self) -> dict[str, Any]:
        return {
            "room_id": self.room_id,
            "transport": self.transport,
            "pulled_events": self.pulled_events,
            "pushed_events": self.pushed_events,
            "pulled_summaries": self.pulled_summaries,
            "pushed_summaries": self.pushed_summaries,
            "rejected_events": self.rejected_events,
            "rejected_summaries": self.rejected_summaries,
            "quarantined_events": self.quarantined_events,
            "digest": self.digest,
            "heads": self.heads,
        }


def sync_dir(local_room_dir: Path | str, remote_room_dir: Path | str) -> SyncResult:
    """Bidirectional sync between two room directories with full BFT validation."""
    local_path = Path(local_room_dir)
    remote_path = Path(remote_room_dir)

    local_room = load_room(local_path)
    rid = local_room.room_id

    (remote_path / "events").mkdir(parents=True, exist_ok=True)
    (remote_path / "summaries").mkdir(parents=True, exist_ok=True)
    remote_meta = remote_path / "room.json"
    if remote_meta.exists():
        remote_rid = _read_room_id(remote_path)
        if remote_rid != rid:
            raise RoomError(
                f"remote room_id {remote_rid!r} does not match local {rid!r}",
                code="room_mismatch",
            )
    else:
        local_meta = _read_room_meta(local_path)
        # Never leak local remote/auth_token secrets into a shared directory's room.json.
        public_meta = {
            "version": local_meta.get("version", ROOM_VERSION),
            "room_id": rid,
            "created_ms": local_meta.get("created_ms", int(time.time() * 1000)),
        }
        _atomic_write_json(remote_meta, public_meta)

    before_events = set(local_room.delivered.keys())
    before_summaries = set(local_room.summaries.keys())
    before_rej_ev = set(local_room.rejected.keys())
    before_rej_sum = set(local_room.rejected_summaries.keys())

    remote_events_dir = remote_path / "events"
    for file_path in sorted(remote_events_dir.glob("*.json")):
        if file_path.stem in local_room.delivered:
            continue
        try:
            raw = json.loads(file_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            local_room.rejected[file_path.stem] = f"invalid JSON: {exc}"
            continue
        local_room.ingest_raw_event(raw, expected_event_id=file_path.stem)

    pulled_events = 0
    for eid in sorted(set(local_room.delivered.keys()) - before_events):
        persist_event(local_path, local_room.delivered[eid])
        pulled_events += 1

    remote_summaries_dir = remote_path / "summaries"
    for file_path in sorted(remote_summaries_dir.glob("*.json")):
        if file_path.stem in local_room.summaries:
            continue
        try:
            raw = json.loads(file_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            local_room.rejected_summaries[file_path.stem] = f"invalid JSON: {exc}"
            continue
        local_room.ingest_raw_summary(raw, expected_summary_id=file_path.stem)

    pulled_summaries = 0
    for sid in sorted(set(local_room.summaries.keys()) - before_summaries):
        persist_summary(local_path, local_room.summaries[sid])
        pulled_summaries += 1

    pushed_events = 0
    for eid, ev in sorted(local_room.delivered.items()):
        target = remote_events_dir / f"{eid}.json"
        if not target.exists():
            _atomic_write_json(target, ev.to_dict())
            pushed_events += 1

    pushed_summaries = 0
    for sid, node in sorted(local_room.summaries.items()):
        target = remote_summaries_dir / f"{sid}.json"
        if not target.exists():
            _atomic_write_json(target, node.to_dict())
            pushed_summaries += 1

    return SyncResult(
        room_id=rid,
        transport="dir",
        pulled_events=pulled_events,
        pushed_events=pushed_events,
        pulled_summaries=pulled_summaries,
        pushed_summaries=pushed_summaries,
        rejected_events=len(set(local_room.rejected.keys()) - before_rej_ev),
        rejected_summaries=len(set(local_room.rejected_summaries.keys()) - before_rej_sum),
        quarantined_events=len(local_room.quarantine),
        digest=local_room.digest(),
        heads=local_room.heads(),
    )


def _clean_git_env(ceiling_dir: Path | None = None) -> dict[str, str]:
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
    env["GIT_ALLOW_PROTOCOL"] = "https:http:ssh:git:file"
    env["GIT_TERMINAL_PROMPT"] = "0"
    env["GIT_SSH_COMMAND"] = "ssh -o BatchMode=yes"
    if ceiling_dir is not None:
        env["GIT_CEILING_DIRECTORIES"] = str(ceiling_dir.resolve())
    return env


_GIT_LOGIN_HELPER = (
    '!f() { test "$1" = get || return 0; '
    'printf "username=%s\\npassword=%s\\n" "$WILLOW_GIT_USER" "$WILLOW_GIT_PASSWORD"; }; f'
)


def _split_git_login(remote: str) -> tuple[str, dict[str, str]]:
    """Take the login out of a git address: the clean address, and git's environment.

    Git repeats its remote's address on the command line of the programs it
    starts, and any user of the machine can read a command line. The login goes
    through the environment, and only to the host that the address names.
    """
    scheme, url, rest = remote.partition("://")
    authority, slash, path = rest.partition("/")
    login, at, host = authority.rpartition("@")
    if not url or not at:
        return remote, {}
    user, colon, password = login.partition(":")
    if scheme.lower() not in ("http", "https"):
        # ssh takes no password from an address.
        return f"{scheme}://{user}@{host}{slash}{path}", {}
    user, password = (os.fsdecode(urllib.parse.unquote_to_bytes(s)) for s in (user, password))
    if any(c < " " or c == "\x7f" for c in user + password):
        raise RoomError(BAD_ADDRESS, code="invalid_remote")
    base = f"{scheme}://{host}"
    clean = base + slash + path
    if not colon:
        return clean, {
            "GIT_CONFIG_COUNT": "1",
            "GIT_CONFIG_KEY_0": f"credential.{base}.username",
            "GIT_CONFIG_VALUE_0": user,
        }
    return clean, {
        "GIT_CONFIG_COUNT": "2",
        # An empty helper drops the ones from the person's own git settings.
        "GIT_CONFIG_KEY_0": f"credential.{base}.helper",
        "GIT_CONFIG_VALUE_0": "",
        "GIT_CONFIG_KEY_1": f"credential.{base}.helper",
        "GIT_CONFIG_VALUE_1": _GIT_LOGIN_HELPER,
        "WILLOW_GIT_USER": user,
        "WILLOW_GIT_PASSWORD": password,
    }


def _run_git(
    cwd: Path | None,
    args: Sequence[str],
    *,
    check: bool = True,
    ceiling_dir: Path | None = None,
    login: Mapping[str, str] | None = None,
) -> subprocess.CompletedProcess[str]:
    cmd = ["git"]
    if cwd is not None:
        cmd.extend(["-C", str(cwd)])
    cmd.extend(args)
    return subprocess.run(
        cmd,
        capture_output=True,
        text=True,
        check=check,
        env={**_clean_git_env(ceiling_dir), **(login or {})},
    )


def _git_identity_args(cache_dir: Path, ceiling_dir: Path) -> list[str]:
    name = _run_git(cache_dir, ["config", "user.name"], check=False, ceiling_dir=ceiling_dir)
    email = _run_git(cache_dir, ["config", "user.email"], check=False, ceiling_dir=ceiling_dir)
    args: list[str] = []
    if name.returncode != 0 or not name.stdout.strip():
        args.extend(["-c", "user.name=openDaisugi Room"])
    if email.returncode != 0 or not email.stdout.strip():
        args.extend(["-c", "user.email=room@opendaisugi.local"])
    return args


def sync_git(
    local_room_dir: Path | str,
    repo_url_or_path: str,
    *,
    branch: str = "main",
    max_push_retries: int = 4,
) -> SyncResult:
    """Sync a Willow room over any Git remote (GitHub, GitLab, bare repo)."""
    local_path = Path(local_room_dir).resolve()
    rid = _read_room_id(local_path)
    remote, login = _split_git_login(_validate_git_url(repo_url_or_path))
    br = _validate_branch(branch)

    cache_dir = local_path / ".sync-git"
    ceiling = local_path

    if not (cache_dir / ".git").exists():
        cache_dir.mkdir(parents=True, exist_ok=True)
        clone = _run_git(
            None,
            ["clone", "--origin", "origin", "--", remote, str(cache_dir)],
            check=False,
            login=login,
        )
        if clone.returncode != 0:
            raise RoomError(f"git clone failed: {clone.stderr.strip() or clone.stdout.strip()}")
    else:
        _run_git(
            cache_dir,
            ["remote", "set-url", "origin", "--", remote],
            check=True,
            ceiling_dir=ceiling,
        )

    def _clean_worktree_except_git() -> None:
        for entry in cache_dir.iterdir():
            if entry.name == ".git":
                continue
            if entry.is_symlink() or not entry.is_dir():
                entry.unlink()
            else:
                shutil.rmtree(entry)

    def _checkout_remote_or_orphan() -> bool:
        fetch = _run_git(
            cache_dir,
            ["fetch", "origin", "--", br],
            check=False,
            ceiling_dir=ceiling,
            login=login,
        )
        remote_branch_exists = fetch.returncode == 0
        if not remote_branch_exists:
            ls_remote = _run_git(
                cache_dir,
                ["ls-remote", "--heads", "origin", f"refs/heads/{br}"],
                check=False,
                ceiling_dir=ceiling,
                login=login,
            )
            if ls_remote.returncode != 0:
                err_msg = (
                    fetch.stderr.strip()
                    or fetch.stdout.strip()
                    or ls_remote.stderr.strip()
                    or f"exit status {fetch.returncode}"
                )
                raise RoomError(f"git fetch failed: {err_msg}")
            if ls_remote.stdout.strip():
                if "couldn't find remote ref" in fetch.stderr.lower():
                    retry_fetch = _run_git(
                        cache_dir,
                        ["fetch", "origin", "--", br],
                        check=False,
                        ceiling_dir=ceiling,
                        login=login,
                    )
                    if retry_fetch.returncode == 0:
                        remote_branch_exists = True
                    else:
                        err_msg = (
                            retry_fetch.stderr.strip()
                            or retry_fetch.stdout.strip()
                            or f"exit status {retry_fetch.returncode}"
                        )
                        raise RoomError(f"git fetch failed: {err_msg}")
                else:
                    err_msg = (
                        fetch.stderr.strip()
                        or fetch.stdout.strip()
                        or f"exit status {fetch.returncode}"
                    )
                    raise RoomError(f"git fetch failed: {err_msg}")

        if remote_branch_exists:
            ref = f"refs/remotes/origin/{br}"
            has_ref = _run_git(
                cache_dir, ["rev-parse", "--verify", ref], check=False, ceiling_dir=ceiling
            )
            if has_ref.returncode != 0:
                has_fh = _run_git(
                    cache_dir,
                    ["rev-parse", "--verify", "FETCH_HEAD"],
                    check=False,
                    ceiling_dir=ceiling,
                )
                if has_fh.returncode != 0:
                    raise RoomError(f"git fetch succeeded but ref {ref} is missing")
                ref = "FETCH_HEAD"
            co = _run_git(
                cache_dir, ["checkout", "-f", "-B", br, ref], check=False, ceiling_dir=ceiling
            )
            if co.returncode != 0:
                raise RoomError(f"git checkout failed: {co.stderr.strip() or co.stdout.strip()}")
            return True

        _run_git(
            cache_dir,
            ["update-ref", "-d", f"refs/remotes/origin/{br}"],
            check=False,
            ceiling_dir=ceiling,
        )
        _run_git(
            cache_dir,
            ["update-ref", "-d", f"refs/heads/{br}"],
            check=False,
            ceiling_dir=ceiling,
        )
        orphan = _run_git(cache_dir, ["checkout", "--orphan", br], check=False, ceiling_dir=ceiling)
        if orphan.returncode != 0:
            raise RoomError(
                f"git checkout --orphan failed: {orphan.stderr.strip() or orphan.stdout.strip()}"
            )
        rm_cached = _run_git(
            cache_dir,
            ["rm", "-rf", "--cached", "--ignore-unmatch", "."],
            check=False,
            ceiling_dir=ceiling,
        )
        if rm_cached.returncode != 0:
            raise RoomError(
                f"git rm --cached failed: {rm_cached.stderr.strip() or rm_cached.stdout.strip()}"
            )
        _clean_worktree_except_git()
        return False

    _checkout_remote_or_orphan()

    total_pulled_ev = 0
    total_pushed_ev = 0
    total_pulled_sum = 0
    total_pushed_sum = 0
    total_rej_ev = 0
    total_rej_sum = 0
    last_res: SyncResult | None = None

    for attempt in range(max_push_retries):
        git_room_path = cache_dir / "rooms" / rid
        res = sync_dir(local_path, git_room_path)
        last_res = res
        total_pulled_ev += res.pulled_events
        total_pulled_sum += res.pulled_summaries
        total_rej_ev += res.rejected_events
        total_rej_sum += res.rejected_summaries

        rel_room = f"rooms/{rid}"
        _run_git(cache_dir, ["add", "--", rel_room], check=True, ceiling_dir=ceiling)
        status = _run_git(
            cache_dir,
            ["status", "--porcelain", "--", rel_room],
            check=True,
            ceiling_dir=ceiling,
        )
        if not status.stdout.strip():
            total_pushed_ev = 0
            total_pushed_sum = 0
            break

        id_args = _git_identity_args(cache_dir, ceiling)
        msg = f"willow({rid}): sync {res.pushed_events} event(s), {res.pushed_summaries} summary(s)"
        commit = _run_git(
            cache_dir,
            [*id_args, "commit", "-m", msg],
            check=False,
            ceiling_dir=ceiling,
        )
        if commit.returncode != 0:
            raise RoomError(f"git commit failed: {commit.stderr.strip() or commit.stdout.strip()}")

        push = _run_git(
            cache_dir,
            ["push", "origin", f"HEAD:refs/heads/{br}"],
            check=False,
            ceiling_dir=ceiling,
            login=login,
        )
        if push.returncode == 0:
            total_pushed_ev = res.pushed_events
            total_pushed_sum = res.pushed_summaries
            break
        if attempt + 1 >= max_push_retries:
            raise RoomError(
                f"git push failed after {max_push_retries} attempts: "
                f"{push.stderr.strip() or push.stdout.strip()}"
            )
        _checkout_remote_or_orphan()

    final_room = load_room(local_path)
    return SyncResult(
        room_id=rid,
        transport="git",
        pulled_events=total_pulled_ev,
        pushed_events=total_pushed_ev,
        pulled_summaries=total_pulled_sum,
        pushed_summaries=total_pushed_sum,
        rejected_events=total_rej_ev,
        rejected_summaries=total_rej_sum,
        quarantined_events=last_res.quarantined_events if last_res else len(final_room.quarantine),
        digest=final_room.digest(),
        heads=final_room.heads(),
    )


def parse_ssh_target(ssh_target: str) -> tuple[str, str]:
    """Parse and strictly validate an ``[user@]host:/remote/path`` SSH target."""
    if not isinstance(ssh_target, str) or ":" not in ssh_target:
        raise RoomError(
            "invalid SSH target: expected [user@]host:/path",
            code="invalid_remote",
        )
    if "\n" in ssh_target or "\r" in ssh_target or "\x00" in ssh_target:
        raise RoomError(
            "invalid SSH target: control characters are not allowed",
            code="invalid_remote",
        )
    _check_remote_address(ssh_target)
    host_spec, remote_path = ssh_target.split(":", 1)
    if not _SSH_HOST_RE.fullmatch(host_spec):
        raise RoomError("invalid SSH host", code="invalid_remote")
    if not remote_path or remote_path.startswith("-"):
        raise RoomError("invalid SSH remote path", code="invalid_remote")
    if ".." in PurePosixPath(remote_path).parts:
        raise RoomError(
            "invalid SSH remote path: '..' is not allowed",
            code="invalid_remote",
        )
    return host_spec, remote_path


def build_ssh_mkdir_cmd(ssh_target: str, room_id: str) -> list[str]:
    """Build safe argv for creating remote room directories over SSH."""
    host_spec, remote_path = parse_ssh_target(ssh_target)
    rid = validate_room_name(room_id)
    base = f"{remote_path.rstrip('/')}/rooms/{rid}"
    remote_cmd = f"mkdir -p -- {shlex.quote(base + '/events')} {shlex.quote(base + '/summaries')}"
    return ["ssh", "-o", "BatchMode=yes", "--", host_spec, remote_cmd]


def build_rsync_pull_cmd(ssh_target: str, room_id: str, staging_dir: Path) -> list[str]:
    """Build safe argv for pulling remote room files into a staging directory."""
    host_spec, remote_path = parse_ssh_target(ssh_target)
    rid = validate_room_name(room_id)
    base = f"{remote_path.rstrip('/')}/rooms/{rid}"
    return [
        "rsync",
        "-az",
        "-e",
        "ssh -o BatchMode=yes",
        "--",
        f"{host_spec}:{base}/",
        f"{staging_dir}/",
    ]


def build_rsync_push_cmd(local_room_dir: Path, ssh_target: str, room_id: str) -> list[str]:
    """Build safe argv for pushing verified room files to an SSH remote."""
    host_spec, remote_path = parse_ssh_target(ssh_target)
    rid = validate_room_name(room_id)
    base = f"{remote_path.rstrip('/')}/rooms/{rid}"
    return [
        "rsync",
        "-az",
        "-e",
        "ssh -o BatchMode=yes",
        "--include=room.json",
        "--include=events/",
        "--include=events/*.json",
        "--include=summaries/",
        "--include=summaries/*.json",
        "--exclude=*",
        "--",
        f"{local_room_dir}/",
        f"{host_spec}:{base}/",
    ]


def sync_ssh(local_room_dir: Path | str, ssh_target: str) -> SyncResult:
    """Sync a Willow room over SSH + rsync with full BFT validation on ingest."""
    local_path = Path(local_room_dir).resolve()
    rid = _read_room_id(local_path)
    parse_ssh_target(ssh_target)

    mkdir_cmd = build_ssh_mkdir_cmd(ssh_target, rid)
    mk = subprocess.run(mkdir_cmd, capture_output=True, text=True, check=False)
    if mk.returncode != 0:
        raise RoomError(f"ssh mkdir failed: {mk.stderr.strip() or mk.stdout.strip()}")

    with tempfile.TemporaryDirectory(prefix="daisugi-room-ssh-") as tmp:
        staging = Path(tmp)
        pull = subprocess.run(
            build_rsync_pull_cmd(ssh_target, rid, staging),
            capture_output=True,
            text=True,
            check=False,
        )
        if pull.returncode != 0:
            raise RoomError(f"rsync pull failed: {pull.stderr.strip() or pull.stdout.strip()}")

        res = sync_dir(local_path, staging)

        push = subprocess.run(
            build_rsync_push_cmd(local_path, ssh_target, rid),
            capture_output=True,
            text=True,
            check=False,
        )
        if push.returncode != 0:
            raise RoomError(f"rsync push failed: {push.stderr.strip() or push.stdout.strip()}")

    return SyncResult(
        room_id=res.room_id,
        transport="ssh",
        pulled_events=res.pulled_events,
        pushed_events=res.pushed_events,
        pulled_summaries=res.pulled_summaries,
        pushed_summaries=res.pushed_summaries,
        rejected_events=res.rejected_events,
        rejected_summaries=res.rejected_summaries,
        quarantined_events=res.quarantined_events,
        digest=res.digest,
        heads=res.heads,
    )


def _validate_http_url(base_url: str) -> str:
    if not isinstance(base_url, str) or not base_url.strip():
        raise RoomError("HTTP URL must be non-empty", code="invalid_remote")
    raw = base_url.strip()
    if "\n" in raw or "\r" in raw or "\x00" in raw:
        raise RoomError("HTTP URL must not contain control characters", code="invalid_remote")
    _check_remote_address(raw)
    try:
        parsed = urllib.parse.urlparse(raw)
    except ValueError:
        # Its text can quote the address.
        raise RoomError(BAD_ADDRESS, code="invalid_remote") from None
    if parsed.scheme not in ("http", "https") or not parsed.netloc:
        raise RoomError(
            "invalid HTTP URL: expected http:// or https:// host:port",
            code="invalid_remote",
        )
    return raw.rstrip("/")


def parse_bind_address(bind: str) -> tuple[str, int]:
    """Parse ``host:port`` or ``[ipv6]:port`` into ``(host, port)``."""
    if not isinstance(bind, str) or ":" not in bind:
        raise RoomError(f"invalid bind address {bind!r}: expected host:port")
    raw = bind.strip()
    if raw.startswith("["):
        end = raw.find("]")
        if end == -1 or end + 2 > len(raw) or raw[end + 1] != ":":
            raise RoomError(f"invalid IPv6 bind address {bind!r}")
        host = raw[1:end]
        port_str = raw[end + 2 :]
    else:
        host, port_str = raw.rsplit(":", 1)
    if not host:
        raise RoomError(f"invalid bind host in {bind!r}")
    try:
        port = int(port_str)
    except ValueError as exc:
        raise RoomError(f"invalid bind port in {bind!r}") from exc
    if port < 0 or port > 65535:
        raise RoomError(f"bind port out of range: {port}")
    return host, port


class _PersistentJSONClient:
    """Reuses a single HTTP/1.1 connection with TCP_NODELAY for low-latency delta sync."""

    def __init__(self, base_url: str, *, token: str | None = None, timeout: float = 15.0) -> None:
        self.base_url = _validate_http_url(base_url)
        parsed = urllib.parse.urlsplit(self.base_url)
        self.scheme = parsed.scheme
        self.host = parsed.hostname or ""
        self.port = parsed.port or (443 if self.scheme == "https" else 80)
        self.base_path = parsed.path.rstrip("/")
        self.token = token
        self.timeout = timeout
        self._conn: http.client.HTTPConnection | None = None

    def _ensure_conn(self) -> http.client.HTTPConnection:
        if self._conn is None:
            if self.scheme == "https":
                self._conn = http.client.HTTPSConnection(self.host, self.port, timeout=self.timeout)
            else:
                self._conn = http.client.HTTPConnection(self.host, self.port, timeout=self.timeout)
            self._conn.connect()
            if self._conn.sock is not None:
                try:
                    self._conn.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
                except OSError:
                    pass
        return self._conn

    def close(self) -> None:
        if self._conn is not None:
            try:
                self._conn.close()
            except OSError:
                pass
            self._conn = None

    def __enter__(self) -> _PersistentJSONClient:
        return self

    def __exit__(self, *_exc: object) -> None:
        self.close()

    def request_json(
        self,
        path: str,
        *,
        method: str = "GET",
        payload: dict[str, Any] | None = None,
    ) -> tuple[int, dict[str, Any]]:
        full_path = f"{self.base_path}{path}"
        headers: dict[str, str] = {
            "Accept": "application/json",
            "Connection": "keep-alive",
        }
        if self.token:
            headers["Authorization"] = f"Bearer {self.token}"
        data: bytes | None = None
        if payload is not None:
            data = canonical_json(payload).encode("utf-8")
            headers["Content-Type"] = "application/json; charset=utf-8"

        last_exc: Exception | None = None
        for attempt in range(2):
            try:
                conn = self._ensure_conn()
                conn.request(method, full_path, body=data, headers=headers)
                resp = conn.getresponse()
                raw = resp.read(MAX_HTTP_BODY_BYTES + 1)
                status = resp.status
                if len(raw) > MAX_HTTP_BODY_BYTES:
                    raise RoomError(
                        "HTTP response exceeded 16 MiB size cap", code="payload_too_large"
                    )
                text = raw.decode("utf-8", errors="replace").strip()
                if not text:
                    return status, {}
                try:
                    parsed = json.loads(text)
                except json.JSONDecodeError as exc:
                    if status >= 400:
                        return status, {"ok": False, "error": text[:4096]}
                    raise RoomError(
                        f"invalid JSON response from {self.base_url}{path}: {exc}"
                    ) from exc
                if not isinstance(parsed, dict):
                    raise RoomError(f"expected JSON object from {self.base_url}{path}")
                return status, parsed
            except (
                http.client.RemoteDisconnected,
                http.client.CannotSendRequest,
                ConnectionResetError,
            ) as exc:
                self.close()
                last_exc = exc
                if attempt == 1:
                    break
            except OSError as exc:
                self.close()
                raise RoomError(f"HTTP connection error for {self.base_url}{path}: {exc}") from exc
        raise RoomError(f"HTTP connection error for {self.base_url}{path}: {last_exc}")


def _raise_for_http_error(url: str, status: int, doc: dict[str, Any]) -> None:
    msg = str(doc.get("error") or doc)
    code = str(doc.get("code") or f"http_{status}")
    hint = doc.get("hint") if isinstance(doc.get("hint"), str) else None
    raise RoomError(f"HTTP {status} from {url}: {msg}", code=code, hint=hint)


def sync_http(
    local_room_dir: Path | str,
    http_url: str,
    *,
    token: str | None = None,
    timeout: float = 15.0,
) -> SyncResult:
    """Sync a Willow room with a self-hosted ``daisugi willow serve`` relay.

    Uses persistent HTTP/1.1 ``GET /manifest`` + single-RTT ``POST /sync`` delta
    exchange so large blobs are never re-uploaded, falling back cleanly to
    legacy ``GET /events`` + ``POST /events`` when talking to older relays.
    """
    local_path = Path(local_room_dir).resolve()
    local_room = load_room(local_path)
    rid = local_room.room_id
    base = _validate_http_url(http_url)

    before_events = set(local_room.delivered.keys())
    before_summaries = set(local_room.summaries.keys())
    before_rej_ev = set(local_room.rejected.keys())
    before_rej_sum = set(local_room.rejected_summaries.keys())

    with _PersistentJSONClient(base, token=token, timeout=timeout) as client:
        status, manifest = client.request_json("/manifest", method="GET")
        if status == 200:
            remote_rid = manifest.get("room_id")
            if remote_rid is not None and remote_rid != rid:
                raise RoomError(
                    f"remote room_id {remote_rid!r} does not match local {rid!r}",
                    code="room_mismatch",
                )
            remote_digest = manifest.get("digest")
            if isinstance(remote_digest, str) and remote_digest == local_room.digest():
                return SyncResult(
                    room_id=rid,
                    transport="http",
                    pulled_events=0,
                    pushed_events=0,
                    pulled_summaries=0,
                    pushed_summaries=0,
                    rejected_events=0,
                    rejected_summaries=0,
                    quarantined_events=len(local_room.quarantine),
                    digest=local_room.digest(),
                    heads=local_room.heads(),
                )

            raw_eids = manifest.get("event_ids", [])
            raw_sids = manifest.get("summary_ids", [])
            if not isinstance(raw_eids, list) or not isinstance(raw_sids, list):
                raise RoomError(
                    "remote /manifest must contain list fields 'event_ids' and 'summary_ids'"
                )
            remote_eids = {str(x) for x in raw_eids}
            remote_sids = {str(x) for x in raw_sids}

            to_push_events = [
                ev.to_dict() for ev in local_room.ordered_events() if ev.event_id not in remote_eids
            ]
            to_push_summaries = [
                node.to_dict()
                for sid, node in sorted(local_room.summaries.items())
                if sid not in remote_sids
            ]

            sync_req = {
                "have_events": sorted(local_room.delivered.keys()),
                "have_summaries": sorted(local_room.summaries.keys()),
                "events": to_push_events,
                "summaries": to_push_summaries,
            }
            sync_status, sync_resp = client.request_json("/sync", method="POST", payload=sync_req)
            if sync_status != 200:
                _raise_for_http_error(f"{base}/sync", sync_status, sync_resp)

            missing_events = sync_resp.get("missing_events", [])
            missing_summaries = sync_resp.get("missing_summaries", [])
            if not isinstance(missing_events, list) or not isinstance(missing_summaries, list):
                raise RoomError(
                    "remote /sync response must contain 'missing_events' and 'missing_summaries'"
                )

            for item in missing_events:
                local_room.ingest_raw_event(item)
            pulled_events = 0
            for eid in sorted(set(local_room.delivered.keys()) - before_events):
                persist_event(local_path, local_room.delivered[eid])
                pulled_events += 1

            for item in missing_summaries:
                local_room.ingest_raw_summary(item)
            pulled_summaries = 0
            for sid in sorted(set(local_room.summaries.keys()) - before_summaries):
                persist_summary(local_path, local_room.summaries[sid])
                pulled_summaries += 1

            pushed_events = int(sync_resp.get("accepted_events", len(to_push_events)))
            pushed_summaries = int(sync_resp.get("accepted_summaries", len(to_push_summaries)))

            return SyncResult(
                room_id=rid,
                transport="http",
                pulled_events=pulled_events,
                pushed_events=pushed_events,
                pulled_summaries=pulled_summaries,
                pushed_summaries=pushed_summaries,
                rejected_events=len(set(local_room.rejected.keys()) - before_rej_ev),
                rejected_summaries=len(set(local_room.rejected_summaries.keys()) - before_rej_sum),
                quarantined_events=len(local_room.quarantine),
                digest=local_room.digest(),
                heads=local_room.heads(),
            )

        if status != 404:
            _raise_for_http_error(f"{base}/manifest", status, manifest)

        # Legacy fallback: GET /events + POST /events
        ev_status, remote_doc = client.request_json("/events", method="GET")
        if ev_status != 200:
            _raise_for_http_error(f"{base}/events", ev_status, remote_doc)
        remote_rid = remote_doc.get("room_id")
        if remote_rid is not None and remote_rid != rid:
            raise RoomError(
                f"remote room_id {remote_rid!r} does not match local {rid!r}",
                code="room_mismatch",
            )
        remote_events_raw = remote_doc.get("events", [])
        remote_summaries_raw = remote_doc.get("summaries", [])
        if not isinstance(remote_events_raw, list) or not isinstance(remote_summaries_raw, list):
            raise RoomError("remote /events must contain list fields 'events' and 'summaries'")

        remote_event_ids: set[str] = set()
        for item in remote_events_raw:
            if isinstance(item, dict) and isinstance(item.get("event_id"), str):
                remote_event_ids.add(item["event_id"])
            local_room.ingest_raw_event(item)
        pulled_events = 0
        for eid in sorted(set(local_room.delivered.keys()) - before_events):
            persist_event(local_path, local_room.delivered[eid])
            pulled_events += 1

        remote_summary_ids: set[str] = set()
        for item in remote_summaries_raw:
            if isinstance(item, dict) and isinstance(item.get("summary_id"), str):
                remote_summary_ids.add(item["summary_id"])
            local_room.ingest_raw_summary(item)
        pulled_summaries = 0
        for sid in sorted(set(local_room.summaries.keys()) - before_summaries):
            persist_summary(local_path, local_room.summaries[sid])
            pulled_summaries += 1

        pushed_events = 0
        for ev in local_room.ordered_events():
            if ev.event_id in remote_event_ids:
                continue
            p_status, p_doc = client.request_json("/events", method="POST", payload=ev.to_dict())
            if p_status != 200:
                _raise_for_http_error(f"{base}/events", p_status, p_doc)
            pushed_events += 1

        pushed_summaries = 0
        for sid, node in sorted(local_room.summaries.items()):
            if sid in remote_summary_ids:
                continue
            p_status, p_doc = client.request_json("/events", method="POST", payload=node.to_dict())
            if p_status != 200:
                _raise_for_http_error(f"{base}/events", p_status, p_doc)
            pushed_summaries += 1

    return SyncResult(
        room_id=rid,
        transport="http",
        pulled_events=pulled_events,
        pushed_events=pushed_events,
        pulled_summaries=pulled_summaries,
        pushed_summaries=pushed_summaries,
        rejected_events=len(set(local_room.rejected.keys()) - before_rej_ev),
        rejected_summaries=len(set(local_room.rejected_summaries.keys()) - before_rej_sum),
        quarantined_events=len(local_room.quarantine),
        digest=local_room.digest(),
        heads=local_room.heads(),
    )


def sync_with_remote(
    local_room_dir: Path | str,
    remote: Mapping[str, str],
    *,
    timeout: float = 15.0,
) -> SyncResult:
    """Dispatch room sync using a validated ``remote`` dict."""
    cfg = validate_remote_config(
        str(remote.get("transport", "")),
        str(remote.get("target", "")),
        branch=remote.get("branch"),
        auth_token=remote.get("auth_token"),
    )
    transport = cfg["transport"]
    if transport == "git":
        return sync_git(local_room_dir, cfg["target"], branch=cfg.get("branch", "main"))
    if transport == "ssh":
        return sync_ssh(local_room_dir, cfg["target"])
    if transport == "dir":
        return sync_dir(local_room_dir, cfg["target"])
    return sync_http(local_room_dir, cfg["target"], token=cfg.get("auth_token"), timeout=timeout)


def join_room(
    uri: str,
    *,
    root: Path | str | None = None,
    timeout: float = 15.0,
) -> tuple[Path, SyncResult, WillowRoom]:
    """Initialize a room from a ``willow://`` invite URI, save its remote, and sync."""
    parsed = parse_invite_uri(uri)
    rdir = init_room(parsed["room_id"], root=root)
    remote_cfg = save_room_remote(
        rdir,
        parsed["transport"],
        parsed["target"],
        branch=parsed.get("branch"),
        auth_token=parsed.get("auth_token"),
    )
    res = sync_with_remote(rdir, remote_cfg, timeout=timeout)
    room = load_room(rdir)
    return rdir, res, room


def _ingest_http_batch_atomic(
    room: WillowRoom,
    room_path: Path,
    events_in: list[Any],
    summaries_in: list[Any],
) -> tuple[list[str], list[str], list[str], list[dict[str, Any]]]:
    """Validate and ingest incoming HTTP objects without mutating ``room`` on rejected inputs.

    Returns ``(new_event_ids, new_summary_ids, new_quarantined_ids, rejected_details)``.
    """
    rejected_details: list[dict[str, Any]] = []
    parsed_events: list[RoomEvent] = []
    parsed_summaries: list[SummaryNode] = []

    for item in events_in:
        try:
            ev = RoomEvent.from_dict(item, expected_room_id=room.room_id)
        except RoomTamperError as exc:
            detail: dict[str, Any] = {"error": str(exc), "code": exc.code}
            if exc.hint:
                detail["hint"] = exc.hint
            rejected_details.append(detail)
            continue
        if ev.event_id not in room.delivered:
            parsed_events.append(ev)

    for item in summaries_in:
        try:
            node = SummaryNode.from_dict(item, expected_room_id=room.room_id)
        except RoomTamperError as exc:
            detail = {"error": str(exc), "code": exc.code}
            if exc.hint:
                detail["hint"] = exc.hint
            rejected_details.append(detail)
            continue
        if node.summary_id not in room.summaries:
            parsed_summaries.append(node)

    # Validate causal/before(u) rules on a shallow scratch copy so rejected probes never mutate state.
    scratch = WillowRoom(room.room_id)
    scratch.delivered = dict(room.delivered)
    scratch.quarantine = dict(room.quarantine)
    scratch.rejected = dict(room.rejected)

    for ev in parsed_events:
        scratch.ingest_event(ev)

    for ev in parsed_events:
        if ev.event_id in scratch.rejected and ev.event_id not in room.rejected:
            rejected_details.append(
                {
                    "event_id": ev.event_id,
                    "error": scratch.rejected[ev.event_id],
                    "code": "invalid_before_u",
                    "hint": "Ensure reply_to or lease prompt_id appears in causal ancestor parents (before(u)).",
                }
            )

    new_event_ids = sorted(set(scratch.delivered.keys()) - set(room.delivered.keys()))
    new_quarantined_ids = sorted(set(scratch.quarantine.keys()) - set(room.quarantine.keys()))
    new_summary_ids: list[str] = []
    seen_new_summaries: dict[str, SummaryNode] = {}
    for node in parsed_summaries:
        if node.summary_id not in room.summaries and node.summary_id not in seen_new_summaries:
            seen_new_summaries[node.summary_id] = node
            new_summary_ids.append(node.summary_id)
    new_summary_ids.sort()

    # Persist valid objects to disk first, then commit atomically to RAM.
    for eid in new_event_ids:
        persist_event(room_path, scratch.delivered[eid])
    for sid in new_summary_ids:
        persist_summary(room_path, seen_new_summaries[sid])

    for eid in new_event_ids:
        room.delivered[eid] = scratch.delivered[eid]
        room.quarantine.pop(eid, None)
    for qid in new_quarantined_ids:
        room.quarantine[qid] = scratch.quarantine[qid]
    for sid in new_summary_ids:
        room.summaries[sid] = seen_new_summaries[sid]

    return new_event_ids, new_summary_ids, new_quarantined_ids, rejected_details


class WillowHttpServer(http.server.ThreadingHTTPServer):
    """Zero-dependency in-memory resident JSON HTTP relay for one Willow room."""

    allow_reuse_address = True
    daemon_threads = True

    def __init__(
        self,
        server_address: tuple[str, int],
        room_path: Path,
        *,
        token: str | None = None,
    ) -> None:
        self.room_path = Path(room_path).resolve()
        self.lock = threading.RLock()
        self.room = load_room(self.room_path)
        self.room_id = self.room.room_id
        self.bearer_token = token
        super().__init__(server_address, _RoomRequestHandler)


# Backward-compatible alias.
RoomHTTPServer = WillowHttpServer


class _RoomRequestHandler(http.server.BaseHTTPRequestHandler):
    server: WillowHttpServer
    protocol_version = "HTTP/1.1"

    def setup(self) -> None:
        super().setup()
        try:
            self.connection.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            self.connection.settimeout(30.0)
        except OSError:
            pass

    def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
        return

    def _send_json(self, status: int, body: dict[str, Any]) -> None:
        raw = (canonical_json(body) + "\n").encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def _send_error_json(
        self,
        status: int,
        error: str,
        *,
        code: str = "bad_request",
        hint: str | None = None,
        rejected: list[dict[str, Any]] | None = None,
    ) -> None:
        body: dict[str, Any] = {"ok": False, "error": error, "code": code}
        if hint:
            body["hint"] = hint
        if rejected is not None:
            body["rejected"] = rejected
        self._send_json(status, body)

    def _send_text(self, status: int, text: str, content_type: str) -> None:
        raw = text.encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def _authorized(self) -> bool:
        expected = self.server.bearer_token
        if not expected:
            return True
        auth = self.headers.get("Authorization", "")
        if not auth.startswith("Bearer "):
            return False
        provided = auth[len("Bearer ") :]
        return hmac.compare_digest(provided.encode("utf-8"), expected.encode("utf-8"))

    def _read_json_object(self) -> dict[str, Any] | None:
        try:
            length = int(self.headers.get("Content-Length", "0"))
        except ValueError:
            self._send_error_json(400, "invalid Content-Length", code="invalid_content_length")
            return None
        if length < 0 or length > MAX_HTTP_BODY_BYTES:
            self._send_error_json(
                413,
                f"payload exceeds {MAX_HTTP_BODY_BYTES} byte limit",
                code="payload_too_large",
            )
            return None
        raw_bytes = self.rfile.read(length)
        try:
            body = json.loads(raw_bytes.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            self._send_error_json(
                400,
                f"invalid JSON: {exc}",
                code="invalid_json",
                hint="Send valid UTF-8 JSON.",
            )
            return None
        if not isinstance(body, dict):
            self._send_error_json(
                400,
                "body must be a JSON object",
                code="invalid_json",
                hint="Wrap payload in a JSON object.",
            )
            return None
        return body

    def do_GET(self) -> None:  # noqa: N802
        parsed = urllib.parse.urlsplit(self.path)
        if parsed.path == "/health":
            self._send_json(200, {"ok": True, "room_id": self.server.room_id})
            return
        if not self._authorized():
            self._send_error_json(401, "unauthorized", code="unauthorized")
            return

        with self.server.lock:
            room = self.server.room

            if parsed.path == "/manifest":
                self._send_json(200, room.manifest())
                return

            if parsed.path == "/status":
                self._send_json(
                    200,
                    {
                        "room_id": room.room_id,
                        "digest": room.digest(),
                        "events": len(room.delivered),
                        "summaries": len(room.summaries),
                        "heads": room.heads(),
                        "quarantined": len(room.quarantine),
                        "rejected": len(room.rejected) + len(room.rejected_summaries),
                    },
                )
                return

            if parsed.path == "/view":
                qs = urllib.parse.parse_qs(parsed.query)
                max_bytes = DEFAULT_MAX_VIEW_BYTES
                if "max_bytes" in qs:
                    try:
                        max_bytes = int(qs["max_bytes"][0])
                    except ValueError:
                        self._send_error_json(400, "invalid max_bytes", code="invalid_max_bytes")
                        return
                fmt = qs.get("format", ["json"])[0]
                try:
                    if fmt == "md":
                        self._send_text(
                            200, room.render_markdown(max_bytes), "text/markdown; charset=utf-8"
                        )
                    elif fmt == "json":
                        self._send_json(200, room.render_view(max_bytes))
                    else:
                        self._send_error_json(
                            400, f"unsupported format {fmt!r}", code="invalid_format"
                        )
                except RoomError as exc:
                    self._send_error_json(400, str(exc), code=exc.code, hint=exc.hint)
                return

            if parsed.path == "/events":
                all_summaries = sorted(
                    room.summaries.values(), key=lambda n: (n.level, n.hlc_ms, n.summary_id)
                )
                self._send_json(
                    200,
                    {
                        "room_id": room.room_id,
                        "events": [ev.to_dict() for ev in room.ordered_events()],
                        "summaries": [n.to_dict() for n in all_summaries],
                    },
                )
                return

            if parsed.path.startswith("/events/"):
                event_key = parsed.path[len("/events/") :]
                try:
                    ev = room.get_event(event_key)
                except RoomError as exc:
                    status = 409 if exc.code == "ambiguous_event_id" else 404
                    self._send_error_json(status, str(exc), code=exc.code)
                    return
                self._send_json(200, ev.to_dict())
                return

        self._send_error_json(404, "not found", code="not_found")

    def do_POST(self) -> None:  # noqa: N802
        parsed = urllib.parse.urlsplit(self.path)
        if not self._authorized():
            self._send_error_json(401, "unauthorized", code="unauthorized")
            return
        if parsed.path not in ("/events", "/sync"):
            self._send_error_json(404, "not found", code="not_found")
            return

        body = self._read_json_object()
        if body is None:
            return

        if parsed.path == "/sync":
            self._handle_post_sync(body)
            return
        self._handle_post_events(body)

    def _handle_post_sync(self, body: dict[str, Any]) -> None:
        have_events_raw = body.get("have_events", [])
        have_summaries_raw = body.get("have_summaries", [])
        events_in = body.get("events", [])
        summaries_in = body.get("summaries", [])

        for label, val in (
            ("have_events", have_events_raw),
            ("have_summaries", have_summaries_raw),
            ("events", events_in),
            ("summaries", summaries_in),
        ):
            if not isinstance(val, list):
                self._send_error_json(
                    400,
                    f"{label!r} must be a JSON list",
                    code="invalid_sync_request",
                    hint="Provide JSON lists for have_events, have_summaries, events, and summaries.",
                )
                return

        if not all(isinstance(x, str) for x in have_events_raw) or not all(
            isinstance(x, str) for x in have_summaries_raw
        ):
            self._send_error_json(
                400,
                "have_events and have_summaries must contain only string IDs",
                code="invalid_sync_request",
            )
            return

        have_events = set(have_events_raw)
        have_summaries = set(have_summaries_raw)

        with self.server.lock:
            room = self.server.room
            new_events, new_summaries, new_quarantined, rejected_details = (
                _ingest_http_batch_atomic(room, self.server.room_path, events_in, summaries_in)
            )
            if rejected_details and not new_events and not new_summaries and not new_quarantined:
                first = rejected_details[0]
                self._send_error_json(
                    400,
                    first["error"],
                    code=first.get("code", "rejected"),
                    hint=first.get("hint"),
                    rejected=rejected_details,
                )
                return

            client_known_ev = have_events | set(new_events)
            client_known_sum = have_summaries | set(new_summaries)
            missing_events = [
                ev.to_dict() for ev in room.ordered_events() if ev.event_id not in client_known_ev
            ]
            all_summaries = sorted(
                room.summaries.values(), key=lambda n: (n.level, n.hlc_ms, n.summary_id)
            )
            missing_summaries = [
                node.to_dict() for node in all_summaries if node.summary_id not in client_known_sum
            ]
            resp = {
                "ok": True,
                "room_id": room.room_id,
                "accepted_events": len(new_events),
                "accepted_summaries": len(new_summaries),
                "rejected": rejected_details,
                "missing_events": missing_events,
                "missing_summaries": missing_summaries,
                "digest": room.digest(),
                "heads": room.heads(),
            }

        self._send_json(200, resp)

    def _handle_post_events(self, body: dict[str, Any]) -> None:
        events_in: list[Any] = []
        summaries_in: list[Any] = []
        if "events" in body or "summaries" in body:
            if "events" in body:
                if not isinstance(body["events"], list):
                    self._send_error_json(400, "'events' must be a list", code="invalid_payload")
                    return
                events_in.extend(body["events"])
            if "summaries" in body:
                if not isinstance(body["summaries"], list):
                    self._send_error_json(400, "'summaries' must be a list", code="invalid_payload")
                    return
                summaries_in.extend(body["summaries"])
        elif "summary_id" in body:
            summaries_in.append(body)
        elif "event_id" in body:
            events_in.append(body)
        else:
            self._send_error_json(
                400,
                "expected event_id, summary_id, or events/summaries batch",
                code="invalid_payload",
                hint="POST a signed RoomEvent JSON object, a SummaryNode, or {'events': [...], 'summaries': [...]}.",
            )
            return

        with self.server.lock:
            room = self.server.room
            new_events, new_summaries, new_quarantined, rejected_details = (
                _ingest_http_batch_atomic(room, self.server.room_path, events_in, summaries_in)
            )
            if rejected_details and not new_events and not new_summaries and not new_quarantined:
                first = rejected_details[0]
                self._send_error_json(
                    400,
                    first["error"],
                    code=first.get("code", "rejected"),
                    hint=first.get("hint"),
                    rejected=rejected_details,
                )
                return

            digest = room.digest()
            heads = room.heads()

        self._send_json(
            200,
            {
                "ok": True,
                "accepted_events": len(new_events),
                "accepted_summaries": len(new_summaries),
                "rejected": rejected_details,
                "digest": digest,
                "heads": heads,
            },
        )


def make_room_server(
    rdir: Path | str,
    *,
    bind: str = DEFAULT_HTTP_BIND,
    token: str | None = None,
) -> WillowHttpServer:
    """Create a ``WillowHttpServer`` bound to ``bind`` for room directory ``rdir``."""
    host, port = parse_bind_address(bind)
    return WillowHttpServer((host, port), Path(rdir), token=token)
