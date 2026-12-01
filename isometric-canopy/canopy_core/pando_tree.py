"""
Canopy v8.5 Read-Only Pando R2 Summary Tree & Verbatim Leaf Reader.

Pure stdlib Python module that reads Pando R2 on-disk files directly
(`~/.opendaisugi/pando/<store>/` and `branches/<branch>/`) with zero mutations,
zero locks acquired, strict branch/store sanitization, and an in-memory
mtime-validated index per branch.

Binary tree invariants (Pando R2):
  - Summary node `(l, i)` in `tree/*.jsonl` covers message span `[i * 2^l, (i + 1) * 2^l)`.
  - Later occurrences of `(l, i)` supersede earlier ones (redo/rebuild), preserving
    the exact `source_file` and 1-based `line_no` of the winning record.
  - Verbatim leaf `i` in `main/*.jsonl` stores `{"i", "kind", "text", "size", ...}`
    along with `source_file`, 1-based `line_no`, and `day` (`YYYY-MM-DD`).
  - Parent of `(l, i)` is `(l + 1, i // 2)`.
  - Children of `(l, i)` (for `l > 0`) are `(l - 1, 2 * i)` and `(l - 1, 2 * i + 1)`.
  - At `l == 0`, `(0, i)` is the L0 summary of verbatim leaf `i`.
"""

from __future__ import annotations

import json
import os
import re
import shutil
import threading
import time
from pathlib import Path
from typing import Any

from .datahome_compat import resolve_data_home
from .hygiene import is_safe_subpath, parse_json_safe, run_cmd, utc_now_iso

MAX_LEAF_TEXT_BYTES = 32 * 1024  # 32 KiB verbatim text cap per leaf response
MAX_ROOT_NODES = 200
MAX_SEARCH_LIMIT = 100

_STORE_RE = re.compile(r"^[a-z0-9][a-z0-9-]{0,63}$")
_BRANCH_RE = re.compile(r"^[a-z0-9._-]+$")
_DATE_STEM_RE = re.compile(r"^\d{4}-\d{2}-\d{2}$")

_CACHE_LOCK = threading.RLock()
_INDEX_CACHE: dict[str, tuple[Any, "_BranchIndex"]] = {}
_BRANCH_META_CACHE: dict[str, tuple[float, float, dict[str, dict[str, Any]]]] = {}


def validate_store(store: str | None) -> str | None:
    """Strictly validate a Pando store name (`^[a-z0-9][a-z0-9-]{0,63}$`)."""
    raw = str(store if store is not None else "work").strip().lower()
    if not raw:
        raw = "work"
    if not _STORE_RE.fullmatch(raw):
        return None
    return raw


def validate_branch(branch: str | None) -> str | None:
    """
    Strictly validate a Pando branch name (`"root"` or `^[a-z0-9._-]+$`).
    Fail-closed against path traversal (`..`, leading `.`, slashes, null bytes).
    """
    raw = str(branch if branch is not None else "root").strip()
    if not raw or raw == "root":
        return "root"
    if len(raw) > 128 or "\x00" in raw or "/" in raw or "\\" in raw:
        return None
    if ".." in raw or raw.startswith("."):
        return None
    if not _BRANCH_RE.fullmatch(raw):
        return None
    return raw


def _which_daisugi(env: dict[str, str] | None = None) -> str | None:
    path_val = env.get("PATH") if env is not None else os.environ.get("PATH")
    found = shutil.which("daisugi", path=path_val)
    if found:
        return found
    for fallback in (Path.home() / ".local" / "bin" / "daisugi", Path("/usr/local/bin/daisugi")):
        if fallback.is_file() and os.access(fallback, os.X_OK):
            return str(fallback)
    return None


def resolve_pando_paths(
    *,
    store: str = "work",
    home_dir: Path | str | None = None,
    data_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
) -> tuple[str | None, Path | None, Path | None]:
    """Return `(clean_store, data_root, store_dir)` or `(None, None, None)` if store invalid."""
    clean_store = validate_store(store)
    if clean_store is None:
        return None, None, None
    if data_dir is not None:
        data_root = Path(data_dir).expanduser()
    else:
        base_home = Path(home_dir).expanduser() if home_dir is not None else None
        data_root = resolve_data_home(env=env, home=base_home)
    store_dir = data_root / "pando" / clean_store
    return clean_store, data_root, store_dir


def resolve_branch_dir(store_dir: Path, branch: str) -> Path | None:
    """Resolve root or branch directory strictly inside `store_dir` (fail-closed)."""
    clean_branch = validate_branch(branch)
    if clean_branch is None:
        return None
    if clean_branch == "root":
        return store_dir
    branches_root = store_dir / "branches"
    candidate = branches_root / clean_branch
    if not is_safe_subpath(branches_root, candidate):
        return None
    return candidate


def pando_is_available(
    *,
    store: str = "work",
    home_dir: Path | str | None = None,
    data_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
) -> bool:
    """Fast O(1) availability check for `/api/health` and `/api/world` (never parses JSONL)."""
    clean_store, _data_root, store_dir = resolve_pando_paths(
        store=store, home_dir=home_dir, data_dir=data_dir
    )
    if clean_store is None or store_dir is None:
        return False
    if store_dir.is_dir():
        return True
    return bool(_which_daisugi(env=env))


def _stat_sig(path: Path) -> tuple[int, int]:
    try:
        st = path.stat()
        return (st.st_mtime_ns, st.st_size)
    except OSError:
        return (0, 0)


def _dir_jsonl_sig(directory: Path) -> tuple[int, tuple[tuple[str, int, int], ...]]:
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


def _branch_fingerprint(branch_dir: Path) -> tuple[Any, ...]:
    return (
        _stat_sig(branch_dir / "view.json"),
        _dir_jsonl_sig(branch_dir / "main"),
        _dir_jsonl_sig(branch_dir / "tree"),
    )


def _extract_day(path: Path, fallback_date: str = "") -> str:
    stem = path.stem
    if _DATE_STEM_RE.fullmatch(stem):
        return stem
    if fallback_date and len(fallback_date) >= 10 and _DATE_STEM_RE.fullmatch(fallback_date[:10]):
        return fallback_date[:10]
    return stem


def _truncate_utf8(text: str, max_bytes: int) -> tuple[str, bool]:
    raw = text.encode("utf-8", errors="replace")
    if len(raw) <= max_bytes:
        return text, False
    return raw[:max_bytes].decode("utf-8", errors="ignore"), True


def _make_snippet(text: str, query_lower: str, max_chars: int = 220) -> str:
    clean = " ".join((text or "").split())
    if not clean:
        return ""
    if not query_lower:
        return clean[:max_chars] + ("..." if len(clean) > max_chars else "")
    low = clean.lower()
    pos = low.find(query_lower)
    if pos < 0 or len(clean) <= max_chars:
        return clean[:max_chars] + ("..." if len(clean) > max_chars else "")
    half = max(40, (max_chars - len(query_lower)) // 2)
    start = max(0, pos - half)
    end = min(len(clean), start + max_chars)
    prefix = "..." if start > 0 else ""
    suffix = "..." if end < len(clean) else ""
    return f"{prefix}{clean[start:end].strip()}{suffix}"


class _BranchIndex:
    """In-memory read-only index of one Pando store root or branch."""

    __slots__ = (
        "branch_dir",
        "nodes",
        "leaves",
        "view_count",
        "view_lines",
        "count",
        "max_level",
        "levels_present",
        "leaf_ids_desc",
        "node_keys_recent",
        "loaded_at",
    )

    def __init__(self, branch_dir: Path) -> None:
        self.branch_dir = branch_dir
        self.nodes: dict[tuple[int, int], dict[str, Any]] = {}
        self.leaves: dict[int, dict[str, Any]] = {}
        self.view_count: int = 0
        self.view_lines: list[tuple[int, int]] = []
        self.count: int = 0
        self.max_level: int = 0
        self.levels_present: list[int] = []
        self.leaf_ids_desc: list[int] = []
        self.node_keys_recent: list[tuple[int, int]] = []
        self.loaded_at: float = time.monotonic()
        self._load()

    def _load(self) -> None:
        # 1. Parse view.json (active frontier + message count)
        view_path = self.branch_dir / "view.json"
        if view_path.is_file():
            try:
                vobj = json.loads(view_path.read_text(encoding="utf-8", errors="replace"))
                if isinstance(vobj, dict):
                    raw_count = vobj.get("count")
                    if isinstance(raw_count, int) and raw_count >= 0:
                        self.view_count = raw_count
                    raw_lines = vobj.get("lines")
                    if isinstance(raw_lines, list):
                        for item in raw_lines:
                            if (
                                isinstance(item, list)
                                and len(item) == 2
                                and isinstance(item[0], int)
                                and isinstance(item[1], int)
                                and item[0] >= 0
                                and item[1] >= 0
                            ):
                                self.view_lines.append((item[0], item[1]))
            except (OSError, json.JSONDecodeError, ValueError):
                pass

        # 2. Parse tree/*.jsonl (chronological order; later lines supersede earlier (l, i))
        tree_dir = self.branch_dir / "tree"
        if tree_dir.is_dir():
            tree_files = sorted(
                (p for p in tree_dir.iterdir() if p.is_file() and p.suffix == ".jsonl"),
                key=lambda p: p.name,
            )
            for fpath in tree_files:
                fstr = str(fpath)
                day = _extract_day(fpath)
                try:
                    with fpath.open("r", encoding="utf-8", errors="replace") as fh:
                        for line_no, raw_line in enumerate(fh, start=1):
                            if not raw_line.strip():
                                continue
                            try:
                                obj = json.loads(raw_line)
                            except json.JSONDecodeError:
                                continue
                            if not isinstance(obj, dict):
                                continue
                            lvl = obj.get("l")
                            idx = obj.get("i")
                            if (
                                not isinstance(lvl, int)
                                or not isinstance(idx, int)
                                or lvl < 0
                                or idx < 0
                            ):
                                continue
                            txt = obj.get("text")
                            if not isinstance(txt, str):
                                txt = "" if txt is None else str(txt)
                            sz = obj.get("size")
                            if not isinstance(sz, int):
                                sz = len(txt.encode("utf-8", errors="replace"))
                            self.nodes[(lvl, idx)] = {
                                "level": lvl,
                                "index": idx,
                                "text": txt,
                                "size": sz,
                                "source_file": fstr,
                                "line_no": line_no,
                                "day": day,
                            }
                except OSError:
                    continue

        # 3. Parse main/*.jsonl (verbatim leaves with exact file path, 1-based line_no, day)
        main_dir = self.branch_dir / "main"
        if main_dir.is_dir():
            main_files = sorted(
                (p for p in main_dir.iterdir() if p.is_file() and p.suffix == ".jsonl"),
                key=lambda p: p.name,
            )
            for fpath in main_files:
                fstr = str(fpath)
                file_day = _extract_day(fpath)
                try:
                    with fpath.open("r", encoding="utf-8", errors="replace") as fh:
                        for line_no, raw_line in enumerate(fh, start=1):
                            if not raw_line.strip():
                                continue
                            try:
                                obj = json.loads(raw_line)
                            except json.JSONDecodeError:
                                continue
                            if not isinstance(obj, dict):
                                continue
                            lid = obj.get("i")
                            if not isinstance(lid, int) or lid < 0:
                                continue
                            txt = obj.get("text")
                            if not isinstance(txt, str):
                                txt = "" if txt is None else str(txt)
                            sz = obj.get("size")
                            if not isinstance(sz, int):
                                sz = len(txt.encode("utf-8", errors="replace"))
                            date_str = str(obj.get("date") or "")
                            day = (
                                file_day
                                if _DATE_STEM_RE.fullmatch(file_day)
                                else _extract_day(fpath, date_str)
                            )
                            self.leaves[lid] = {
                                "id": lid,
                                "kind": str(obj.get("kind") or "message"),
                                "text": txt,
                                "size": sz,
                                "date": date_str,
                                "src": str(obj.get("src") or ""),
                                "who": str(obj.get("who") or ""),
                                "chat": str(obj.get("chat") or ""),
                                "source_file": fstr,
                                "line_no": line_no,
                                "day": day,
                            }
                except OSError:
                    continue

        # 4. Derive counts, levels, and descending search orders
        max_leaf = max(self.leaves.keys()) + 1 if self.leaves else 0
        self.count = max(self.view_count, max_leaf)

        levels = sorted({lvl for (lvl, _idx) in self.nodes.keys()})
        self.levels_present = levels
        self.max_level = levels[-1] if levels else 0

        self.leaf_ids_desc = sorted(self.leaves.keys(), reverse=True)
        self.node_keys_recent = sorted(
            self.nodes.keys(),
            key=lambda key: ((key[1] + 1) << key[0], key[0]),
            reverse=True,
        )


def _get_branch_index(branch_dir: Path) -> _BranchIndex:
    cache_key = str(branch_dir.resolve(strict=False))
    fp = _branch_fingerprint(branch_dir)
    with _CACHE_LOCK:
        cached = _INDEX_CACHE.get(cache_key)
        if cached is not None and cached[0] == fp:
            return cached[1]
    # Build outside lock so concurrent readers of other branches aren't blocked.
    idx = _BranchIndex(branch_dir)
    with _CACHE_LOCK:
        _INDEX_CACHE[cache_key] = (fp, idx)
    return idx


def clear_pando_cache() -> None:
    """Clear in-memory Pando indexes (useful for tests)."""
    with _CACHE_LOCK:
        _INDEX_CACHE.clear()
        _BRANCH_META_CACHE.clear()


def _format_leaf(leaf: dict[str, Any]) -> dict[str, Any]:
    text, truncated = _truncate_utf8(leaf["text"], MAX_LEAF_TEXT_BYTES)
    return {
        "id": leaf["id"],
        "kind": leaf["kind"],
        "text": text,
        "size": leaf["size"],
        "source_file": leaf["source_file"],
        "line_no": leaf["line_no"],
        "day": leaf["day"],
        "date": leaf["date"],
        "src": leaf["src"],
        "who": leaf["who"],
        "truncated": truncated,
    }


def _find_sample_leaf_in_span(idx: _BranchIndex, start: int, end: int) -> dict[str, Any] | None:
    upper = min(end, idx.count)
    if start >= upper:
        return None
    if start in idx.leaves:
        return idx.leaves[start]
    if (upper - 1) in idx.leaves:
        return idx.leaves[upper - 1]
    # Bounded probe of first few positions, then fallback scan of leaf ids
    for cand in range(start + 1, min(upper, start + 16)):
        if cand in idx.leaves:
            return idx.leaves[cand]
    for lid in idx.leaf_ids_desc:
        if start <= lid < upper:
            return idx.leaves[lid]
    return None


def _format_node(idx: _BranchIndex, level: int, index: int) -> dict[str, Any] | None:
    span = 1 << level
    start = index * span
    end = start + span
    built_node = idx.nodes.get((level, index))
    if built_node is not None:
        return {
            "level": level,
            "index": index,
            "start": start,
            "end": end,
            "span": span,
            "text": built_node["text"],
            "size": built_node["size"],
            "has_children": level > 0,
            "has_leaf": level == 0 and (index in idx.leaves),
            "built": True,
            "source_file": built_node["source_file"],
            "line_no": built_node["line_no"],
            "day": built_node["day"],
        }

    # Unbuilt / pending node fallback so digging down never hits a dead end.
    if level == 0:
        leaf = idx.leaves.get(index)
        if leaf is None:
            return None
        preview = _make_snippet(leaf["text"], "", max_chars=360)
        return {
            "level": 0,
            "index": index,
            "start": index,
            "end": index + 1,
            "span": 1,
            "text": f"[pending L0 summary] {preview}",
            "size": leaf["size"],
            "has_children": False,
            "has_leaf": True,
            "built": False,
            "source_file": leaf["source_file"],
            "line_no": leaf["line_no"],
            "day": leaf["day"],
        }

    if start >= idx.count:
        return None

    clamped_end = min(end, idx.count)
    sample = _find_sample_leaf_in_span(idx, start, clamped_end)
    sample_preview = _make_snippet(sample["text"], "", max_chars=240) if sample else ""
    msg_count = max(0, clamped_end - start)
    stub_text = f"[pending L{level} summary · {msg_count} msg(s) #{start}–{clamped_end - 1}]"
    if sample_preview:
        stub_text = f"{stub_text} {sample_preview}"
    return {
        "level": level,
        "index": index,
        "start": start,
        "end": end,
        "span": span,
        "text": stub_text,
        "size": len(stub_text.encode("utf-8")),
        "has_children": True,
        "has_leaf": False,
        "built": False,
        "source_file": sample["source_file"] if sample else "",
        "line_no": sample["line_no"] if sample else 0,
        "day": sample["day"] if sample else "",
    }


def _collect_ancestors(idx: _BranchIndex, level: int, index: int) -> list[dict[str, Any]]:
    """Return ancestors top-down from highest built level down to direct parent."""
    chain: list[dict[str, Any]] = []
    cur_l = level + 1
    cur_i = index // 2
    while cur_l <= idx.max_level:
        if (cur_l, cur_i) in idx.nodes:
            formatted = _format_node(idx, cur_l, cur_i)
            if formatted is not None:
                chain.append(formatted)
        cur_l += 1
        cur_i //= 2
    chain.reverse()
    return chain


def _read_fast_branch_stats(branch_dir: Path) -> tuple[int, str]:
    """Quick O(1) message count & newest snippet without loading full JSONL history."""
    msg_count = 0
    view_path = branch_dir / "view.json"
    if view_path.is_file():
        try:
            vobj = json.loads(view_path.read_text(encoding="utf-8", errors="replace"))
            if isinstance(vobj, dict) and isinstance(vobj.get("count"), int):
                msg_count = vobj["count"]
        except (OSError, json.JSONDecodeError, ValueError):
            pass

    newest = ""
    # Always peek newest main/*.jsonl tail so message_count reflects live appends beyond view.json
    main_dir = branch_dir / "main"
    if main_dir.is_dir():
        main_files = sorted(
            (p for p in main_dir.iterdir() if p.is_file() and p.suffix == ".jsonl"),
            key=lambda p: p.name,
            reverse=True,
        )
        for fpath in main_files[:2]:
            try:
                size = fpath.stat().st_size
                if size <= 0:
                    continue
                with fpath.open("rb") as fh:
                    fh.seek(max(0, size - 16384))
                    tail = fh.read().decode("utf-8", errors="replace")
                found_main = False
                for ln in reversed(tail.splitlines()):
                    if not ln.strip():
                        continue
                    obj, _ = parse_json_safe(ln)
                    if isinstance(obj, dict):
                        if isinstance(obj.get("i"), int):
                            msg_count = max(msg_count, obj["i"] + 1)
                            found_main = True
                        if not newest and isinstance(obj.get("text"), str) and obj["text"].strip():
                            newest = _make_snippet(obj["text"], "", max_chars=200)
                        if found_main:
                            break
                if found_main:
                    break
            except OSError:
                continue

    # Prefer newest summary line for display snippet if tree/*.jsonl exists
    tree_dir = branch_dir / "tree"
    if tree_dir.is_dir():
        tree_files = sorted(
            (p for p in tree_dir.iterdir() if p.is_file() and p.suffix == ".jsonl"),
            key=lambda p: p.name,
            reverse=True,
        )
        for fpath in tree_files[:2]:
            try:
                size = fpath.stat().st_size
                if size <= 0:
                    continue
                with fpath.open("rb") as fh:
                    fh.seek(max(0, size - 8192))
                    tail = fh.read().decode("utf-8", errors="replace")
                for ln in reversed(tail.splitlines()):
                    if not ln.strip():
                        continue
                    obj, _ = parse_json_safe(ln)
                    if (
                        isinstance(obj, dict)
                        and isinstance(obj.get("text"), str)
                        and obj["text"].strip()
                    ):
                        newest = _make_snippet(obj["text"], "", max_chars=200)
                        break
                if newest:
                    break
            except OSError:
                continue

    return msg_count, newest


def _probe_cli_branches_cached(
    store: str,
    data_root: Path,
    store_dir: Path,
    *,
    env: dict[str, str] | None = None,
) -> dict[str, dict[str, Any]]:
    """Fetch cached `daisugi pando --json branches` metadata, falling back to {} cleanly."""
    branches_dir = store_dir / "branches"
    try:
        dir_mtime = branches_dir.stat().st_mtime
    except OSError:
        dir_mtime = 0.0
    cache_key = f"{data_root}:{store}"
    now = time.monotonic()
    with _CACHE_LOCK:
        cached = _BRANCH_META_CACHE.get(cache_key)
        if cached is not None and cached[0] == dir_mtime and (now - cached[1]) < 30.0:
            return cached[2]

    daisugi_bin = _which_daisugi(env=env)
    result_map: dict[str, dict[str, Any]] = {}
    if daisugi_bin and store_dir.is_dir():
        cmd = [
            daisugi_bin,
            "pando",
            "--store",
            store,
            "--data-dir",
            str(data_root),
            "--json",
            "branches",
        ]
        res = run_cmd(cmd, timeout=4.0, env=env)
        if res["ok"]:
            parsed, _ = parse_json_safe(res["stdout"])
            if isinstance(parsed, list):
                for item in parsed:
                    if isinstance(item, dict) and item.get("path"):
                        result_map[str(item["path"])] = item

    with _CACHE_LOCK:
        _BRANCH_META_CACHE[cache_key] = (dir_mtime, now, result_map)
    return result_map


def pando_status(
    store: str = "work",
    home_dir: Path | str | None = None,
    *,
    data_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
) -> dict[str, Any]:
    """Return Pando installation status, root message count, and branch metadata."""
    clean_store, data_root, store_dir = resolve_pando_paths(
        store=store, home_dir=home_dir, data_dir=data_dir
    )
    if clean_store is None or data_root is None or store_dir is None:
        return {
            "ok": False,
            "installed": False,
            "error": "Invalid Pando store name.",
            "timestamp": utc_now_iso(),
        }

    daisugi_bin = _which_daisugi(env=env)
    store_present = store_dir.is_dir()
    installed = bool(store_present or daisugi_bin)

    if not store_present:
        return {
            "ok": True,
            "installed": installed,
            "store_present": False,
            "store": clean_store,
            "store_dir": str(store_dir),
            "message_count": 0,
            "branch_count": 0,
            "branches": [],
            "timestamp": utc_now_iso(),
        }

    root_count, root_newest = _read_fast_branch_stats(store_dir)
    branches: list[dict[str, Any]] = [
        {
            "name": "root",
            "label": f"Main Floor ({clean_store})",
            "messages": root_count,
            "folder": "",
            "state": "open",
            "newest": root_newest,
        }
    ]

    cli_meta = _probe_cli_branches_cached(clean_store, data_root, store_dir, env=env)
    branches_dir = store_dir / "branches"
    seen_names: set[str] = set()
    if branches_dir.is_dir():
        try:
            subdirs = sorted(
                (p for p in branches_dir.iterdir() if p.is_dir()), key=lambda p: p.name
            )
        except OSError:
            subdirs = []
        for bdir in subdirs:
            bname = validate_branch(bdir.name)
            if bname is None or bname == "root":
                continue
            seen_names.add(bname)
            meta = cli_meta.get(bname, {})

            # Read filesystem fallbacks (`branch.json`, `folder`, `view.json`)
            state = str(meta.get("state") or "")
            if not state:
                bjson = bdir / "branch.json"
                if bjson.is_file():
                    try:
                        bobj = json.loads(bjson.read_text(encoding="utf-8", errors="replace"))
                        if isinstance(bobj, dict) and bobj.get("state"):
                            state = str(bobj["state"])
                    except (OSError, json.JSONDecodeError, ValueError):
                        pass
            if not state:
                state = "open"

            folder = str(meta.get("folder") or "")
            if not folder:
                fpath = bdir / "folder"
                if fpath.is_file():
                    try:
                        folder = fpath.read_text(encoding="utf-8", errors="replace").strip()
                    except OSError:
                        folder = ""

            if isinstance(meta.get("messages"), int) and isinstance(meta.get("newest"), str):
                bcount = int(meta["messages"])
                bnewest = str(meta["newest"])
            else:
                bcount, bnewest = _read_fast_branch_stats(bdir)
                if isinstance(meta.get("messages"), int):
                    bcount = max(bcount, int(meta["messages"]))
                if meta.get("newest"):
                    bnewest = str(meta["newest"])

            branches.append(
                {
                    "name": bname,
                    "label": bname,
                    "messages": bcount,
                    "folder": folder,
                    "state": state,
                    "newest": bnewest,
                }
            )

    return {
        "ok": True,
        "installed": installed,
        "store_present": True,
        "store": clean_store,
        "store_dir": str(store_dir),
        "message_count": root_count,
        "branch_count": len(branches),
        "named_branch_count": len(seen_names),
        "branches": branches,
        "readonly": True,
        "timestamp": utc_now_iso(),
    }


def _compute_root_nodes(idx: _BranchIndex) -> list[dict[str, Any]]:
    """
    Compute top-down root nodes: every maximal built node `(l, i)` whose parent
    `(l + 1, i // 2)` is not built. Sorted chronologically by start ascending.
    """
    if not idx.nodes:
        # Unbuilt branch fallback: surface newest leaves as L0 stubs
        out: list[dict[str, Any]] = []
        for lid in idx.leaf_ids_desc[:MAX_ROOT_NODES]:
            node = _format_node(idx, 0, lid)
            if node is not None:
                out.append(node)
        out.reverse()
        return out

    maximal: list[tuple[int, int]] = []
    for lvl, i in idx.nodes.keys():
        if (lvl + 1, i // 2) not in idx.nodes:
            maximal.append((lvl, i))

    if len(maximal) > MAX_ROOT_NODES:
        # Prefer highest-level nodes + most recent maximal nodes when a branch has many unmerged leaves.
        top_only = [k for k in maximal if k[0] == idx.max_level]
        others = sorted(
            (k for k in maximal if k[0] < idx.max_level),
            key=lambda k: ((k[1] + 1) << k[0], k[0]),
            reverse=True,
        )
        budget = max(0, MAX_ROOT_NODES - len(top_only))
        maximal = top_only + others[:budget]

    maximal.sort(key=lambda k: (k[1] << k[0], -k[0]))
    result: list[dict[str, Any]] = []
    for lvl, i in maximal:
        node = _format_node(idx, lvl, i)
        if node is not None:
            result.append(node)
    return result


def pando_tree(
    branch: str = "root",
    store: str = "work",
    home_dir: Path | str | None = None,
    *,
    data_dir: Path | str | None = None,
) -> dict[str, Any]:
    """Return active view frontier and top-down root nodes for a Pando store/branch."""
    clean_store, _data_root, store_dir = resolve_pando_paths(
        store=store, home_dir=home_dir, data_dir=data_dir
    )
    if clean_store is None or store_dir is None:
        return {"ok": False, "error": "Invalid Pando store name.", "status_code": 400}

    clean_branch = validate_branch(branch)
    if clean_branch is None:
        return {"ok": False, "error": "Invalid Pando branch name.", "status_code": 400}

    branch_dir = resolve_branch_dir(store_dir, clean_branch)
    if branch_dir is None or not branch_dir.is_dir():
        return {
            "ok": False,
            "error": f"Pando branch '{clean_branch}' not found in store '{clean_store}'.",
            "branch": clean_branch,
            "store": clean_store,
            "status_code": 404,
        }

    idx = _get_branch_index(branch_dir)
    root_nodes = _compute_root_nodes(idx)

    frontier: list[dict[str, Any]] = []
    if idx.view_lines:
        for lvl, i in idx.view_lines:
            node = _format_node(idx, lvl, i)
            if node is not None:
                frontier.append(node)
    if not frontier:
        frontier = list(root_nodes)

    return {
        "ok": True,
        "branch": clean_branch,
        "store": clean_store,
        "count": idx.count,
        "node_count": len(idx.nodes),
        "leaf_count": len(idx.leaves),
        "max_level": idx.max_level,
        "levels_present": idx.levels_present,
        "frontier": frontier,
        "root_nodes": root_nodes,
        "readonly": True,
        "timestamp": utc_now_iso(),
    }


def pando_node(
    branch: str = "root",
    level: int = 0,
    index: int = 0,
    store: str = "work",
    home_dir: Path | str | None = None,
    *,
    data_dir: Path | str | None = None,
) -> dict[str, Any]:
    """
    Inspect a single Pando summary node `(level, index)` along with:
      - `children` (synthesizing unbuilt stubs cleanly when `level > 0` so drilling never hits a dead end)
      - `ancestors` (top-down from highest built level to direct parent)
      - `leaf` (exact verbatim leaf record when `level == 0`, else `None`)
    """
    clean_store, _data_root, store_dir = resolve_pando_paths(
        store=store, home_dir=home_dir, data_dir=data_dir
    )
    if clean_store is None or store_dir is None:
        return {"ok": False, "error": "Invalid Pando store name.", "status_code": 400}

    clean_branch = validate_branch(branch)
    if clean_branch is None:
        return {"ok": False, "error": "Invalid Pando branch name.", "status_code": 400}

    if not isinstance(level, int) or isinstance(level, bool) or level < 0 or level > 30:
        return {"ok": False, "error": "Invalid level (must be integer 0..30).", "status_code": 400}
    if not isinstance(index, int) or isinstance(index, bool) or index < 0:
        return {
            "ok": False,
            "error": "Invalid index (must be non-negative integer).",
            "status_code": 400,
        }

    branch_dir = resolve_branch_dir(store_dir, clean_branch)
    if branch_dir is None or not branch_dir.is_dir():
        return {
            "ok": False,
            "error": f"Pando branch '{clean_branch}' not found in store '{clean_store}'.",
            "status_code": 404,
        }

    idx = _get_branch_index(branch_dir)
    node = _format_node(idx, level, index)
    if node is None:
        return {
            "ok": False,
            "error": f"Pando node L{level}[{index}] not found in '{clean_branch}'.",
            "branch": clean_branch,
            "store": clean_store,
            "status_code": 404,
        }

    children: list[dict[str, Any]] = []
    if level > 0:
        child_level = level - 1
        for child_idx in (2 * index, 2 * index + 1):
            cnode = _format_node(idx, child_level, child_idx)
            if cnode is not None:
                children.append(cnode)

    ancestors = _collect_ancestors(idx, level, index)
    leaf: dict[str, Any] | None = None
    if level == 0 and index in idx.leaves:
        leaf = _format_leaf(idx.leaves[index])

    return {
        "ok": True,
        "branch": clean_branch,
        "store": clean_store,
        "node": node,
        "children": children,
        "ancestors": ancestors,
        "leaf": leaf,
        "readonly": True,
        "timestamp": utc_now_iso(),
    }


def pando_leaf(
    branch: str = "root",
    leaf_id: int = 0,
    store: str = "work",
    home_dir: Path | str | None = None,
    *,
    data_dir: Path | str | None = None,
) -> dict[str, Any]:
    """Return verbatim leaf `leaf_id`, its L0 summary `(0, leaf_id)` (or None), and full ancestors chain."""
    clean_store, _data_root, store_dir = resolve_pando_paths(
        store=store, home_dir=home_dir, data_dir=data_dir
    )
    if clean_store is None or store_dir is None:
        return {"ok": False, "error": "Invalid Pando store name.", "status_code": 400}

    clean_branch = validate_branch(branch)
    if clean_branch is None:
        return {"ok": False, "error": "Invalid Pando branch name.", "status_code": 400}

    if not isinstance(leaf_id, int) or isinstance(leaf_id, bool) or leaf_id < 0:
        return {
            "ok": False,
            "error": "Invalid leaf id (must be non-negative integer).",
            "status_code": 400,
        }

    branch_dir = resolve_branch_dir(store_dir, clean_branch)
    if branch_dir is None or not branch_dir.is_dir():
        return {
            "ok": False,
            "error": f"Pando branch '{clean_branch}' not found in store '{clean_store}'.",
            "status_code": 404,
        }

    idx = _get_branch_index(branch_dir)
    raw_leaf = idx.leaves.get(leaf_id)
    if raw_leaf is None:
        return {
            "ok": False,
            "error": f"Verbatim leaf #{leaf_id} not found in '{clean_branch}'.",
            "branch": clean_branch,
            "store": clean_store,
            "status_code": 404,
        }

    l0_summary = _format_node(idx, 0, leaf_id) if (0, leaf_id) in idx.nodes else None
    ancestors = _collect_ancestors(idx, 0, leaf_id)

    return {
        "ok": True,
        "branch": clean_branch,
        "store": clean_store,
        "leaf": _format_leaf(raw_leaf),
        "l0_summary": l0_summary,
        "ancestors": ancestors,
        "readonly": True,
        "timestamp": utc_now_iso(),
    }


def pando_search(
    branch: str = "root",
    query: str = "",
    limit: int = 25,
    store: str = "work",
    home_dir: Path | str | None = None,
    *,
    data_dir: Path | str | None = None,
) -> dict[str, Any]:
    """Fast case-insensitive search across summary nodes and verbatim leaves, most recent first."""
    clean_store, _data_root, store_dir = resolve_pando_paths(
        store=store, home_dir=home_dir, data_dir=data_dir
    )
    if clean_store is None or store_dir is None:
        return {"ok": False, "error": "Invalid Pando store name.", "status_code": 400}

    clean_branch = validate_branch(branch)
    if clean_branch is None:
        return {"ok": False, "error": "Invalid Pando branch name.", "status_code": 400}

    branch_dir = resolve_branch_dir(store_dir, clean_branch)
    if branch_dir is None or not branch_dir.is_dir():
        return {
            "ok": False,
            "error": f"Pando branch '{clean_branch}' not found in store '{clean_store}'.",
            "status_code": 404,
        }

    safe_limit = max(1, min(MAX_SEARCH_LIMIT, int(limit) if isinstance(limit, int) else 25))
    q = str(query or "").strip()
    if not q:
        return {
            "ok": True,
            "branch": clean_branch,
            "store": clean_store,
            "query": "",
            "results": [],
            "readonly": True,
            "timestamp": utc_now_iso(),
        }

    idx = _get_branch_index(branch_dir)
    q_low = q.lower()

    summary_hits: list[tuple[int, dict[str, Any]]] = []
    for key in idx.node_keys_recent:
        node = idx.nodes[key]
        if q_low in node["text"].lower():
            lvl, i = key
            span = 1 << lvl
            start = i * span
            end = start + span
            summary_hits.append(
                (
                    end,
                    {
                        "kind": "summary",
                        "level": lvl,
                        "index": i,
                        "id": None,
                        "start": start,
                        "end": end,
                        "day": node["day"],
                        "snippet": _make_snippet(node["text"], q_low),
                        "source_file": node["source_file"],
                        "line_no": node["line_no"],
                    },
                )
            )
            if len(summary_hits) >= safe_limit:
                break

    leaf_hits: list[tuple[int, dict[str, Any]]] = []
    for lid in idx.leaf_ids_desc:
        leaf = idx.leaves[lid]
        if q_low in leaf["text"].lower():
            leaf_hits.append(
                (
                    lid + 1,
                    {
                        "kind": "leaf",
                        "level": 0,
                        "index": lid,
                        "id": lid,
                        "start": lid,
                        "end": lid + 1,
                        "day": leaf["day"],
                        "snippet": _make_snippet(leaf["text"], q_low),
                        "source_file": leaf["source_file"],
                        "line_no": leaf["line_no"],
                    },
                )
            )
            if len(leaf_hits) >= safe_limit:
                break

    combined = summary_hits + leaf_hits
    combined.sort(
        key=lambda pair: (pair[0], 1 if pair[1]["kind"] == "summary" else 0), reverse=True
    )
    results = [item for _rank, item in combined[:safe_limit]]

    return {
        "ok": True,
        "branch": clean_branch,
        "store": clean_store,
        "query": q,
        "total_returned": len(results),
        "results": results,
        "readonly": True,
        "timestamp": utc_now_iso(),
    }
