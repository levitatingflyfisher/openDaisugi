"""Stdlib-only structural verifier for Pando R2 stores.

Checks the on-disk invariants shared by the Go, Rust, and Python Pando ports:

- Symlink hygiene across store components and day files.
- Valid ``store.json`` mode (``chat`` or ``corpus``) when present.
- Contiguous message IDs ``0..N-1`` and valid JSONL lines in ``main/``.
- Valid UTF-8, exact key casing (``l``, ``i``, ``text``, ``size``, optional ``h``),
  no lone UTF-16 surrogate escapes, and in-bounds indices in ``tree/``.
- Contiguous ``view.json`` coverage matching ``count <= N``.
"""

from __future__ import annotations

import json
import re
from dataclasses import dataclass, field
from pathlib import Path

from opendaisugi.pando.store import (
    _MAX_LEVEL,
    STORE_META_FILE,
    VALID_KINDS,
    _has_lone_surrogate,
    _store_links,
    valid_mode,
)

_DAY_FILE_RE = re.compile(r"^\d{4}-\d{2}-\d{2}\.jsonl$")
_TREE_REQUIRED = ("l", "i", "text", "size")
_TREE_CASED = ("l", "i", "text", "size", "h")


@dataclass(frozen=True)
class VerifyIssue:
    path: str
    message: str


@dataclass
class VerifyReport:
    ok: bool
    message_count: int = 0
    tree_node_count: int = 0
    view_count: int = 0
    mode: str = "chat"
    issues: list[VerifyIssue] = field(default_factory=list)


def verify_store(path: Path | str) -> VerifyReport:
    """Verify a Pando R2 store directory against the Go/Rust wire contract."""
    root = Path(path)
    issues: list[VerifyIssue] = []

    if not root.is_dir():
        return VerifyReport(
            ok=False,
            issues=[VerifyIssue(str(root), "store directory does not exist")],
        )

    try:
        _store_links(root)
    except ValueError as exc:
        issues.append(VerifyIssue(str(root), str(exc)))

    mode = "chat"
    meta_path = root / STORE_META_FILE
    if meta_path.exists():
        if meta_path.is_symlink():
            issues.append(VerifyIssue(str(meta_path), "store.json must not be a symlink"))
        else:
            try:
                meta_obj = json.loads(meta_path.read_text(encoding="utf-8"))
                if not isinstance(meta_obj, dict):
                    issues.append(VerifyIssue(str(meta_path), "store.json must be a JSON object"))
                else:
                    raw_mode = str(meta_obj.get("mode", "")).strip()
                    if raw_mode and not valid_mode(raw_mode):
                        issues.append(
                            VerifyIssue(str(meta_path), f"invalid store mode {raw_mode!r}")
                        )
                    elif raw_mode:
                        mode = raw_mode
            except (ValueError, OSError) as exc:
                issues.append(VerifyIssue(str(meta_path), f"unreadable store.json: {exc}"))

    # Verify main/*.jsonl
    seen_ids: set[int] = set()
    main_dir = root / "main"
    if not main_dir.is_dir():
        issues.append(VerifyIssue(str(main_dir), "missing main/ directory"))
    else:
        for f in sorted(main_dir.glob("*.jsonl")):
            if f.is_symlink():
                issues.append(VerifyIssue(str(f), "main day file must not be a symlink"))
                continue
            if not _DAY_FILE_RE.match(f.name):
                issues.append(VerifyIssue(str(f), "unexpected main filename format"))
            raw_bytes = f.read_bytes()
            if raw_bytes and not raw_bytes.endswith(b"\n"):
                issues.append(VerifyIssue(str(f), "torn final line without trailing newline"))
            for lineno, raw_line in enumerate(raw_bytes.splitlines(), start=1):
                if not raw_line.strip():
                    continue
                try:
                    obj = json.loads(raw_line.decode("utf-8"))
                except (UnicodeDecodeError, ValueError) as exc:
                    issues.append(VerifyIssue(f"{f}:{lineno}", f"invalid JSON line: {exc}"))
                    continue
                if not isinstance(obj, dict):
                    issues.append(VerifyIssue(f"{f}:{lineno}", "main line must be a JSON object"))
                    continue
                msg_i = obj.get("i")
                if not isinstance(msg_i, int) or isinstance(msg_i, bool) or msg_i < 0:
                    issues.append(VerifyIssue(f"{f}:{lineno}", f"invalid message id {msg_i!r}"))
                    continue
                if msg_i in seen_ids:
                    issues.append(VerifyIssue(f"{f}:{lineno}", f"duplicate message id {msg_i}"))
                seen_ids.add(msg_i)
                kind = obj.get("kind", "")
                if kind not in VALID_KINDS and kind != "foreman":
                    issues.append(VerifyIssue(f"{f}:{lineno}", f"unknown message kind {kind!r}"))

    expected_n = len(seen_ids)
    for k in range(expected_n):
        if k not in seen_ids:
            issues.append(VerifyIssue(str(main_dir), f"missing contiguous message id {k}"))
            break

    # Verify tree/*.jsonl
    tree_nodes: set[tuple[int, int]] = set()
    tree_dir = root / "tree"
    if tree_dir.is_dir():
        for f in sorted(tree_dir.glob("*.jsonl")):
            if f.is_symlink():
                issues.append(VerifyIssue(str(f), "tree day file must not be a symlink"))
                continue
            raw_bytes = f.read_bytes()
            if raw_bytes and not raw_bytes.endswith(b"\n"):
                issues.append(VerifyIssue(str(f), "torn final tree line without trailing newline"))
            for lineno, raw_line in enumerate(raw_bytes.splitlines(), start=1):
                if not raw_line.strip():
                    continue
                if _has_lone_surrogate(raw_line):
                    issues.append(VerifyIssue(f"{f}:{lineno}", "tree line contains lone surrogate"))
                    continue
                try:
                    obj = json.loads(raw_line.decode("utf-8"))
                except (UnicodeDecodeError, ValueError) as exc:
                    issues.append(VerifyIssue(f"{f}:{lineno}", f"invalid JSON tree line: {exc}"))
                    continue
                if not isinstance(obj, dict):
                    issues.append(VerifyIssue(f"{f}:{lineno}", "tree line must be a JSON object"))
                    continue
                if any(k not in obj or obj[k] is None for k in _TREE_REQUIRED):
                    issues.append(VerifyIssue(f"{f}:{lineno}", "tree line missing required key"))
                    continue
                bad_case = [k for k in obj if any(k != w and k.lower() == w for w in _TREE_CASED)]
                if bad_case:
                    issues.append(
                        VerifyIssue(f"{f}:{lineno}", f"tree line has wrong key case: {bad_case}")
                    )
                    continue
                lv, ix = obj["l"], obj["i"]
                if (
                    not isinstance(lv, int)
                    or isinstance(lv, bool)
                    or not isinstance(ix, int)
                    or isinstance(ix, bool)
                    or lv < 0
                    or lv > _MAX_LEVEL
                    or ix < 0
                ):
                    issues.append(
                        VerifyIssue(f"{f}:{lineno}", f"invalid node coordinates ({lv}, {ix})")
                    )
                    continue
                if ((ix + 1) << lv) > expected_n:
                    issues.append(
                        VerifyIssue(
                            f"{f}:{lineno}",
                            f"node {ix << lv}+{1 << lv} exceeds message count {expected_n}",
                        )
                    )
                    continue
                tree_nodes.add((lv, ix))

    # Verify view.json
    view_count = 0
    view_path = root / "view.json"
    if view_path.exists():
        if view_path.is_symlink():
            issues.append(VerifyIssue(str(view_path), "view.json must not be a symlink"))
        else:
            try:
                doc = json.loads(view_path.read_text(encoding="utf-8"))
                if not isinstance(doc, dict):
                    issues.append(VerifyIssue(str(view_path), "view.json must be a JSON object"))
                else:
                    view_count = int(doc.get("count", -1))
                    raw_lines = doc.get("lines")
                    if not isinstance(raw_lines, list):
                        issues.append(VerifyIssue(str(view_path), "view.json lines must be a list"))
                    else:
                        nxt = 0
                        for idx, pair in enumerate(raw_lines):
                            if (
                                not isinstance(pair, list)
                                or len(pair) != 2
                                or not isinstance(pair[0], int)
                                or not isinstance(pair[1], int)
                            ):
                                issues.append(
                                    VerifyIssue(str(view_path), f"view line {idx} is not [l, i]")
                                )
                                break
                            lv, ix = pair[0], pair[1]
                            if lv < 0 or lv > _MAX_LEVEL or ix < 0:
                                issues.append(
                                    VerifyIssue(str(view_path), f"view line {idx} out of range")
                                )
                                break
                            first = ix << lv
                            if first != nxt:
                                issues.append(
                                    VerifyIssue(
                                        str(view_path),
                                        f"view line {idx} starts at {first}, want {nxt}",
                                    )
                                )
                                break
                            nxt = (ix + 1) << lv
                        else:
                            if nxt != view_count or view_count > expected_n:
                                issues.append(
                                    VerifyIssue(
                                        str(view_path),
                                        f"view covers {nxt} messages, declares {view_count}, log has {expected_n}",
                                    )
                                )
            except (ValueError, TypeError, OSError) as exc:
                issues.append(VerifyIssue(str(view_path), f"unreadable view.json: {exc}"))

    return VerifyReport(
        ok=len(issues) == 0,
        message_count=expected_n,
        tree_node_count=len(tree_nodes),
        view_count=view_count,
        mode=mode,
        issues=issues,
    )


__all__ = ["VerifyIssue", "VerifyReport", "verify_store"]
