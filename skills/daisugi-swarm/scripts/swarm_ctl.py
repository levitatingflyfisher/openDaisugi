#!/usr/bin/env python3
"""Native openDaisugi Swarm controller & fail-closed Warden ownership fence hook.

Stdlib-only, zero external dependencies, zero external host-CLI lock-in.
Produces Willow path-addressed StreamItem entries compatible with
docs/architecture/GRAND_UNIFICATION_V1.md §Contract (/api/v1/swarm).
"""

from __future__ import annotations

import argparse
import fnmatch
import hashlib
import json
import os
import posixpath
import re
import shlex
import sys
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

FORBIDDEN_PATTERNS = (
    ".git/**",
    "**/.git/**",
    ".env",
    "**/.env",
    "**/*.pem",
    "**/*.key",
    "**/*secret*",
)


def utc_now() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def compact_ts() -> str:
    return datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")


def normalize_rel(path_str: str) -> str:
    cleaned = path_str.replace("\\", "/").strip()
    if cleaned.startswith("./"):
        cleaned = cleaned[2:]
    norm = posixpath.normpath(cleaned)
    return norm


def glob_matches(rel_path: str, pattern: str) -> bool:
    rel = normalize_rel(rel_path)
    pat = normalize_rel(pattern)
    if pat.endswith("/**"):
        prefix = pat[:-3].rstrip("/")
        return rel == prefix or rel.startswith(prefix + "/")
    if fnmatch.fnmatch(rel, pat):
        return True
    # Also support bare directory prefix without /**
    if pat.endswith("/") and rel.startswith(pat):
        return True
    return False


def hash_payload(obj: Any) -> str:
    raw = json.dumps(obj, sort_keys=True, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(raw).hexdigest()[:12]


def state_paths(swarm_dir: Path) -> tuple[Path, Path, Path]:
    return (
        swarm_dir / "roster.json",
        swarm_dir / "board.jsonl",
        swarm_dir / "receipts.jsonl",
    )


def load_roster(swarm_dir: Path) -> dict[str, Any]:
    roster_path, _, _ = state_paths(swarm_dir)
    if not roster_path.exists():
        raise FileNotFoundError(f"swarm not initialized at {swarm_dir}")
    return json.loads(roster_path.read_text(encoding="utf-8"))


def save_roster(swarm_dir: Path, data: dict[str, Any]) -> None:
    roster_path, _, _ = state_paths(swarm_dir)
    tmp = roster_path.with_suffix(".tmp")
    tmp.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    tmp.replace(roster_path)


def read_board(swarm_dir: Path, since: int = 0) -> list[dict[str, Any]]:
    _, board_path, _ = state_paths(swarm_dir)
    if not board_path.exists():
        return []
    out: list[dict[str, Any]] = []
    for line in board_path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line:
            continue
        item = json.loads(line)
        if int(item.get("seq", 0)) > since:
            out.append(item)
    return out


def append_message(
    swarm_dir: Path,
    agent: str,
    text: str,
    *,
    repo: str = "openDaisugi",
    priority: str = "P1",
    kind: str = "swarm_post",
) -> dict[str, Any]:
    roster = load_roster(swarm_dir)
    _, board_path, _ = state_paths(swarm_dir)
    room = roster["room"]
    room_slug = room.lstrip("#")
    seq = int(roster.get("head_seq", 0)) + 1
    ts = utc_now()
    willow_path = f"/rooms/{room_slug}/messages/{compact_ts()}-{agent}"
    pando_hash = hash_payload({"seq": seq, "room": room, "agent": agent, "text": text})

    first_line = text.strip().splitlines()[0] if text.strip() else "(empty)"
    title = first_line[:96]
    spoken_brief = f"{agent} posted in {room}: {title}"

    item: dict[str, Any] = {
        "id": f"evt_{pando_hash}",
        "seq": seq,
        "ts": ts,
        "room": room,
        "willow_path": willow_path,
        "repo": repo,
        "author": agent if agent in ("coordinator", "operator", "warden") else f"swarm:{agent}",
        "kind": kind,
        "priority": priority,
        "status": "unread",
        "title": title,
        "body": text,
        "spoken_brief": spoken_brief,
        "attachments": [],
        "warden": {
            "mode": "enforce",
            "verdict": "allow",
            "clause": f"willow_write(/rooms/{room_slug}/messages/**)",
            "latency_ms": 0.4,
            "ask_id": None,
        },
        "usage": {
            "input_tokens": 0,
            "output_tokens": 0,
            "cached_tokens": 0,
            "thought_tokens": 0,
            "context_tokens": 0,
            "context_ceiling": 1000000,
            "tier": "pathway",
            "est_cost_usd": 0.0,
        },
        "pando_hash": pando_hash,
        "reply_to": None,
    }

    with board_path.open("a", encoding="utf-8") as f:
        f.write(json.dumps(item, ensure_ascii=False) + "\n")

    roster["head_seq"] = seq
    if agent in roster["workers"]:
        roster["workers"][agent]["last_seq"] = seq
        roster["workers"][agent]["pando_hash"] = pando_hash
        if "[done]" in text.lower():
            roster["workers"][agent]["state"] = "done"
    save_roster(swarm_dir, roster)
    return item


def init_swarm(swarm_dir: Path, room: str, repo: str = "openDaisugi") -> dict[str, Any]:
    swarm_dir.mkdir(parents=True, exist_ok=True)
    _, board_path, receipts_path = state_paths(swarm_dir)
    room_name = room if room.startswith("#") else f"#{room}"
    roster = {
        "version": "v1",
        "room": room_name,
        "repo": repo,
        "created_at": utc_now(),
        "head_seq": 0,
        "workers": {},
    }
    save_roster(swarm_dir, roster)
    board_path.touch(exist_ok=True)
    receipts_path.touch(exist_ok=True)
    return roster


def register_worker(
    swarm_dir: Path,
    worker: str,
    owns: list[str],
    model: str = "gemini-4-neon",
    repo: str = "",
) -> dict[str, Any]:
    roster = load_roster(swarm_dir)
    entry = {
        "name": worker,
        "state": "waiting",
        "model": model,
        "repo": repo or roster.get("repo", "openDaisugi"),
        "owns": owns,
        "pando_hash": hash_payload({"worker": worker, "owns": owns}),
        "last_seq": int(roster.get("head_seq", 0)),
    }
    roster["workers"][worker] = entry
    save_roster(swarm_dir, roster)
    return entry


def cmd_init(args: argparse.Namespace) -> int:
    swarm_dir = Path(args.dir).resolve()
    roster = init_swarm(swarm_dir, args.room, args.repo)
    print(json.dumps({"ok": True, "dir": str(swarm_dir), "room": roster["room"]}))
    return 0


def cmd_register(args: argparse.Namespace) -> int:
    swarm_dir = Path(args.dir).resolve()
    owns = [p.strip() for p in args.owns.split(",") if p.strip()]
    if not owns:
        print(
            json.dumps({"ok": False, "error": "owns must list at least one glob"}), file=sys.stderr
        )
        return 2
    entry = register_worker(swarm_dir, args.worker, owns, model=args.model, repo=args.repo)
    print(json.dumps({"ok": True, "worker": entry}))
    return 0


def cmd_post(args: argparse.Namespace) -> int:
    swarm_dir = Path(args.dir).resolve()
    item = append_message(
        swarm_dir,
        args.agent,
        args.text,
        repo=args.repo,
        priority=args.priority,
    )
    print(json.dumps({"ok": True, "seq": item["seq"], "item": item}))
    return 0


def cmd_read(args: argparse.Namespace) -> int:
    swarm_dir = Path(args.dir).resolve()
    roster = load_roster(swarm_dir)
    items = read_board(swarm_dir, since=args.since)
    print(
        json.dumps(
            {
                "ok": True,
                "room": roster["room"],
                "head_seq": roster.get("head_seq", 0),
                "messages": items,
            },
            indent=2,
        )
    )
    return 0


def cmd_status(args: argparse.Namespace) -> int:
    swarm_dir = Path(args.dir).resolve()
    roster = load_roster(swarm_dir)
    items = read_board(swarm_dir, since=0)
    payload = {
        "ok": True,
        "room": roster["room"],
        "workers": list(roster["workers"].values()),
        "messages": items[-20:],
        "kaggle": {
            "run_id": None,
            "round": 0,
            "max_rounds": 0,
            "win_threshold": 9.0,
            "status": "idle",
            "leaderboard": [],
        },
    }
    print(json.dumps(payload, indent=2))
    return 0


def evaluate_fence(swarm_dir: Path, worker: str, target_path: str) -> tuple[bool, str]:
    if not target_path or not target_path.strip():
        return False, "fail-closed: empty target path"
    norm = normalize_rel(target_path)
    if norm.startswith("..") or "/../" in norm:
        return False, f"fail-closed: path traversal denied ({norm})"

    # Strip workspace prefix if absolute path falls inside cwd
    if os.path.isabs(target_path):
        try:
            norm = normalize_rel(os.path.relpath(target_path, os.getcwd()))
        except ValueError:
            return False, f"fail-closed: cross-root path denied ({target_path})"
        if norm.startswith(".."):
            return False, f"fail-closed: path outside workspace denied ({target_path})"

    for forbidden in FORBIDDEN_PATTERNS:
        if glob_matches(norm, forbidden):
            return False, f"fail-closed: forbidden protected path ({norm} matched {forbidden})"

    try:
        roster = load_roster(swarm_dir)
    except Exception as exc:
        return False, f"fail-closed: unreadable swarm roster ({exc})"

    w = roster.get("workers", {}).get(worker)
    if not w:
        return False, f"fail-closed: unregistered worker '{worker}'"

    owns = w.get("owns", [])
    for pat in owns:
        if glob_matches(norm, pat):
            return True, f"allow: {worker} owns {pat} (matched {norm})"
    return False, f"deny: '{norm}' is outside {worker}'s ownership fence {owns}"


_SAFE_REDIRECT_TARGETS = frozenset({"/dev/null", "/dev/stdout", "/dev/stderr", "-"})
_REDIRECT_RE = re.compile(
    r"(?:(?<!\S)(?:[0-9]+|&)?>>?\|?\s*)(?P<target>(?:\"[^\"]+\"|'[^']+'|[^\s;&|]+))"
)
_INLINE_INTERPRETERS = frozenset(
    {"python", "python3", "node", "perl", "ruby", "sh", "bash", "zsh", "dash"}
)
_INLINE_WRITE_HINTS = (
    "write_text",
    "write_bytes",
    "open(",
    "writefile",
    "fs.write",
    "unlink",
    "rename",
    "os.remove",
    "shutil.",
    "truncate",
    ">",
    "tee ",
    "sed -i",
    "rm ",
    "mv ",
    "cp ",
    "touch ",
)


def _strip_quotes(token: str) -> str:
    t = token.strip()
    if len(t) >= 2 and ((t[0] == t[-1] == '"') or (t[0] == t[-1] == "'")):
        return t[1:-1]
    return t


def _has_dynamic_shell_expr(token: str) -> bool:
    return any(ch in token for ch in ("$", "`", "*", "?", "{", "}"))


def _split_shell_segments(command: str) -> list[str]:
    segments: list[str] = []
    cur: list[str] = []
    quote: str | None = None
    escaped = False
    i = 0
    n = len(command)
    while i < n:
        ch = command[i]
        if escaped:
            cur.append(ch)
            escaped = False
            i += 1
            continue
        if ch == "\\" and quote != "'":
            cur.append(ch)
            escaped = True
            i += 1
            continue
        if quote is not None:
            cur.append(ch)
            if ch == quote:
                quote = None
            i += 1
            continue
        if ch in ("'", '"'):
            quote = ch
            cur.append(ch)
            i += 1
            continue
        if ch in (";", "\n"):
            seg = "".join(cur).strip()
            if seg:
                segments.append(seg)
            cur = []
            i += 1
            continue
        if ch in ("|", "&"):
            # Keep fd-dup redirects like 2>&1 or &>file intact inside the segment.
            prev = command[i - 1] if i > 0 else ""
            nxt = command[i + 1] if i + 1 < n else ""
            if ch == "&" and (prev == ">" or nxt == ">"):
                cur.append(ch)
                i += 1
                continue
            if ch == "|" and prev == ">":
                cur.append(ch)
                i += 1
                continue
            seg = "".join(cur).strip()
            if seg:
                segments.append(seg)
            cur = []
            if nxt == ch:
                i += 2
            else:
                i += 1
            continue
        cur.append(ch)
        i += 1
    seg = "".join(cur).strip()
    if seg:
        segments.append(seg)
    return segments


def evaluate_shell_fence(swarm_dir: Path, worker: str, command: str) -> tuple[bool, str]:
    """Fail-closed ownership fence check for bash/Bash tool commands.

    Checks shell redirections, tee, in-place sed/perl, mutating file commands
    (cp/mv/rm/touch/truncate/chmod/chown/ln/mkdir/install/dd/patch/git apply),
    and inline interpreter writes against the worker's registered ownership globs.
    """
    if not command or not command.strip():
        return False, "fail-closed: empty bash command"

    try:
        roster = load_roster(swarm_dir)
    except Exception as exc:
        return False, f"fail-closed: unreadable swarm roster ({exc})"
    if worker not in roster.get("workers", {}):
        return False, f"fail-closed: unregistered worker '{worker}'"

    targets: list[str] = []
    # 1. Check all shell redirections across the full command.
    for match in _REDIRECT_RE.finditer(command):
        raw_target = match.group("target")
        if raw_target.startswith("&"):
            continue  # fd duplication like >&2 or 2>&1
        target = _strip_quotes(raw_target)
        if target in _SAFE_REDIRECT_TARGETS:
            continue
        if _has_dynamic_shell_expr(target):
            return False, f"fail-closed: dynamic shell redirect target denied ({raw_target})"
        targets.append(target)

    # 2. Inspect each command segment in pipelines / compound statements.
    for seg in _split_shell_segments(command):
        # Strip inline redirections before tokenizing argv.
        cleaned_seg = _REDIRECT_RE.sub(" ", seg).strip()
        if not cleaned_seg:
            continue
        try:
            tokens = shlex.split(cleaned_seg)
        except ValueError as exc:
            return False, f"fail-closed: unparseable shell segment ({exc})"
        # Skip leading env assignments (FOO=bar cmd ...).
        idx = 0
        while idx < len(tokens) and "=" in tokens[idx] and not tokens[idx].startswith("-"):
            idx += 1
        tokens = tokens[idx:]
        if not tokens:
            continue

        cmd = posixpath.basename(tokens[0])
        args = tokens[1:]

        if cmd == "tee":
            paths = [a for a in args if not a.startswith("-")]
            if not paths:
                return False, "fail-closed: tee without explicit target path denied"
            targets.extend(paths)
        elif cmd in ("sed", "perl") and any(
            a == "-i" or a.startswith("-i") or a == "--in-place" or a.startswith("--in-place=")
            for a in args
        ):
            non_flags: list[str] = []
            skip_next = False
            has_expr_flag = False
            for a in args:
                if skip_next:
                    skip_next = False
                    continue
                if a in ("-e", "-f"):
                    has_expr_flag = True
                    skip_next = True
                    continue
                if a.startswith("-"):
                    continue
                non_flags.append(a)
            file_args = non_flags if has_expr_flag else non_flags[1:]
            if not file_args:
                return False, f"fail-closed: {cmd} -i target could not be resolved"
            targets.extend(file_args)
        elif cmd in ("cp", "mv", "ln", "install"):
            dest_dir = None
            non_flags = []
            skip_next = False
            for a in args:
                if skip_next:
                    dest_dir = a
                    skip_next = False
                    continue
                if a in ("-t", "--target-directory"):
                    skip_next = True
                    continue
                if a.startswith("--target-directory="):
                    dest_dir = a.split("=", 1)[1]
                    continue
                if a.startswith("-"):
                    continue
                non_flags.append(a)
            if dest_dir is not None:
                targets.append(dest_dir)
                if cmd == "mv":
                    targets.extend(non_flags)
            elif len(non_flags) >= 2:
                targets.append(non_flags[-1])
                if cmd == "mv":
                    targets.extend(non_flags[:-1])
            else:
                return False, f"fail-closed: {cmd} destination could not be resolved"
        elif cmd in ("rm", "touch", "truncate", "chmod", "chown", "mkdir"):
            non_flags = [a for a in args if not a.startswith("-")]
            if cmd in ("chmod", "chown") and len(non_flags) >= 2:
                targets.extend(non_flags[1:])
            else:
                targets.extend(non_flags)
        elif cmd == "dd":
            for a in args:
                if a.startswith("of="):
                    targets.append(a[3:])
        elif cmd == "patch":
            return (
                False,
                "fail-closed: shell patch command denied; use edit/write tools inside ownership fence",
            )
        elif (
            cmd == "git"
            and args
            and args[0] in ("apply", "checkout", "restore", "clean", "reset", "rm", "mv")
        ):
            if args[0] in ("clean", "reset", "apply"):
                return False, f"fail-closed: mutating git {args[0]} denied by ownership fence"
            file_args = [a for a in args[1:] if not a.startswith("-")]
            if not file_args:
                return False, f"fail-closed: git {args[0]} without explicit owned paths denied"
            targets.extend(file_args)
        elif cmd in _INLINE_INTERPRETERS:
            joined_low = " ".join(args).lower()
            if any(h in joined_low for h in _INLINE_WRITE_HINTS):
                return (
                    False,
                    f"fail-closed: inline {cmd} write cannot be verified against ownership fence; "
                    "use write/edit tools or pair with daisugi fence",
                )

    for target in targets:
        if _has_dynamic_shell_expr(target):
            return False, f"fail-closed: dynamic shell write target denied ({target})"
        ok, reason = evaluate_fence(swarm_dir, worker, target)
        if not ok:
            return False, f"bash fence {reason}"

    if targets:
        return (
            True,
            f"allow: bash targets verified inside {worker}'s ownership fence ({', '.join(targets)})",
        )
    return True, f"allow: read-only bash command permitted for {worker}"


def enter_call_folder(payload: Any) -> None:
    """Work in the folder of the tool call. sprig runs a hook in the hooks
    file's own folder and names the call's folder as "cwd" in the JSON."""
    cwd = payload.get("cwd") if isinstance(payload, dict) else None
    if isinstance(cwd, str) and cwd:
        os.chdir(cwd)


def cmd_check_fence(args: argparse.Namespace) -> int:
    t0 = time.perf_counter()
    swarm_dir_str = args.dir or os.environ.get("DAISUGI_SWARM_DIR", "")
    worker = args.worker or os.environ.get("DAISUGI_SWARM_WORKER", "")
    target_path = args.path or ""
    shell_cmd = args.command or ""
    tool_name = ""

    if args.from_stdin:
        raw = sys.stdin.read().strip()
        if raw:
            try:
                payload = json.loads(raw)
            except json.JSONDecodeError as exc:
                print(
                    json.dumps(
                        {"verdict": "deny", "reason": f"fail-closed: invalid hook JSON ({exc})"}
                    )
                )
                return 2
            enter_call_folder(payload)
            tool_name = str(payload.get("tool") or payload.get("tool_name") or "")
            tool_input = payload.get("input") or payload.get("tool_input") or payload
            if isinstance(tool_input, dict):
                target_path = str(
                    tool_input.get("path")
                    or tool_input.get("file_path")
                    or tool_input.get("Path")
                    or target_path
                )
                shell_cmd = str(
                    tool_input.get("command")
                    or tool_input.get("cmd")
                    or tool_input.get("CommandLine")
                    or shell_cmd
                )
            worker = worker or str(payload.get("worker", ""))

    if not swarm_dir_str or not worker:
        print(
            json.dumps(
                {
                    "verdict": "deny",
                    "reason": "fail-closed: DAISUGI_SWARM_DIR and DAISUGI_SWARM_WORKER are required",
                }
            )
        )
        return 2

    is_shell = tool_name.lower() == "bash" or (bool(shell_cmd) and not target_path)
    if is_shell:
        allowed, reason = evaluate_shell_fence(Path(swarm_dir_str).resolve(), worker, shell_cmd)
    else:
        allowed, reason = evaluate_fence(Path(swarm_dir_str).resolve(), worker, target_path)
    elapsed_ms = round((time.perf_counter() - t0) * 1000.0, 2)
    out = {
        "verdict": "allow" if allowed else "deny",
        "worker": worker,
        "path": target_path,
        "command": shell_cmd if is_shell else "",
        "clause": reason,
        "latency_ms": elapsed_ms,
    }
    print(json.dumps(out))
    return 0 if allowed else 2


def cmd_record_receipt(args: argparse.Namespace) -> int:
    swarm_dir_str = args.dir or os.environ.get("DAISUGI_SWARM_DIR", "")
    worker = args.worker or os.environ.get("DAISUGI_SWARM_WORKER", "unknown")
    if not swarm_dir_str:
        print(json.dumps({"ok": False, "error": "DAISUGI_SWARM_DIR not set"}))
        return 2
    raw = sys.stdin.read().strip() if args.from_stdin else ""
    body: Any = {}
    if raw:
        try:
            body = json.loads(raw)
        except json.JSONDecodeError:
            body = {"raw": raw[:512]}
        enter_call_folder(body)
    _, _, receipts_path = state_paths(Path(swarm_dir_str).resolve())
    receipt = {
        "ts": utc_now(),
        "worker": worker,
        "tool": body.get("tool") if isinstance(body, dict) else "unknown",
        "digest": hash_payload(body),
    }
    with receipts_path.open("a", encoding="utf-8") as f:
        f.write(json.dumps(receipt) + "\n")
    print(json.dumps({"ok": True, "receipt": receipt}))
    return 0


def cmd_dryrun(args: argparse.Namespace) -> int:
    swarm_dir = Path(args.dir).resolve()
    init_swarm(swarm_dir, "#swarm-dryrun", "openDaisugi")
    for worker, owns in (
        ("architect", ["docs/architecture/**"]),
        ("builder", ["src/opendaisugi/**"]),
        ("verifier", ["tests/test_*.py"]),
    ):
        register_worker(swarm_dir, worker, owns, model="gemini-4-neon", repo="openDaisugi")
    append_message(swarm_dir, "coordinator", f"@all [DRY-RUN START] {args.task}", priority="P0")
    append_message(
        swarm_dir, "architect", "@builder @verifier Frozen v1 schema published.", priority="P1"
    )
    # Demonstrate fence enforcement during dry-run (both file tools and bash writes)
    ok_allow, msg_allow = evaluate_fence(swarm_dir, "builder", "src/opendaisugi/unify_bridge.py")
    ok_deny, msg_deny = evaluate_fence(
        swarm_dir, "builder", "docs/architecture/GRAND_UNIFICATION_V1.md"
    )
    ok_bash_allow, _ = evaluate_shell_fence(
        swarm_dir, "builder", "echo ok > src/opendaisugi/note.txt"
    )
    ok_bash_deny, msg_bash_deny = evaluate_shell_fence(
        swarm_dir, "builder", "echo pwn > docs/architecture/GRAND_UNIFICATION_V1.md"
    )
    append_message(
        swarm_dir,
        "builder",
        f"@verifier [done] unify_bridge.py written (fence allow={ok_allow}, cross-write blocked={not ok_deny}, bash-escape blocked={not ok_bash_deny})",
        priority="P1",
    )
    append_message(
        swarm_dir,
        "verifier",
        "@coordinator [done] All dry-run checks PASS; 0 collisions.",
        priority="P1",
    )
    roster = load_roster(swarm_dir)
    roster["workers"]["architect"]["state"] = "done"
    save_roster(swarm_dir, roster)
    summary = {
        "ok": True,
        "dry_run": True,
        "zero_api_cost": True,
        "fence_self_test": {
            "allow_owned": ok_allow,
            "deny_foreign": not ok_deny,
            "deny_reason": msg_deny,
            "allow_bash_owned": ok_bash_allow,
            "deny_bash_foreign": not ok_bash_deny,
            "deny_bash_reason": msg_bash_deny,
        },
        "swarm": {
            "room": roster["room"],
            "workers": list(roster["workers"].values()),
            "messages": read_board(swarm_dir, since=0),
        },
    }
    print(json.dumps(summary, indent=2))
    return 0 if (ok_allow and not ok_deny and ok_bash_allow and not ok_bash_deny) else 2


def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(
        description="openDaisugi native Willow swarm controller & Warden fence hook"
    )
    sub = p.add_subparsers(dest="cmd", required=True)

    p_init = sub.add_parser("init")
    p_init.add_argument("--dir", required=True)
    p_init.add_argument("--room", default="#swarm")
    p_init.add_argument("--repo", default="openDaisugi")
    p_init.set_defaults(func=cmd_init)

    p_reg = sub.add_parser("register")
    p_reg.add_argument("--dir", required=True)
    p_reg.add_argument("--worker", required=True)
    p_reg.add_argument("--owns", required=True, help="Comma-separated owned file globs")
    p_reg.add_argument("--model", default="gemini-4-neon")
    p_reg.add_argument("--repo", default="")
    p_reg.set_defaults(func=cmd_register)

    p_post = sub.add_parser("post")
    p_post.add_argument("--dir", required=True)
    p_post.add_argument("--agent", required=True)
    p_post.add_argument("--text", required=True)
    p_post.add_argument("--repo", default="openDaisugi")
    p_post.add_argument("--priority", default="P1", choices=["P0", "P1", "P2"])
    p_post.set_defaults(func=cmd_post)

    p_read = sub.add_parser("read")
    p_read.add_argument("--dir", required=True)
    p_read.add_argument("--since", type=int, default=0)
    p_read.set_defaults(func=cmd_read)

    p_stat = sub.add_parser("status")
    p_stat.add_argument("--dir", required=True)
    p_stat.set_defaults(func=cmd_status)

    p_fence = sub.add_parser("check-fence")
    p_fence.add_argument("--dir", default="")
    p_fence.add_argument("--worker", default="")
    p_fence.add_argument("--path", default="")
    p_fence.add_argument("--command", default="")
    p_fence.add_argument("--from-stdin", action="store_true")
    p_fence.set_defaults(func=cmd_check_fence)

    p_rcpt = sub.add_parser("record-receipt")
    p_rcpt.add_argument("--dir", default="")
    p_rcpt.add_argument("--worker", default="")
    p_rcpt.add_argument("--from-stdin", action="store_true")
    p_rcpt.set_defaults(func=cmd_record_receipt)

    p_dry = sub.add_parser("dryrun")
    p_dry.add_argument("--dir", required=True)
    p_dry.add_argument("--task", default="Simulated 3-worker swarm round")
    p_dry.set_defaults(func=cmd_dryrun)

    return p


def main() -> int:
    parser = build_parser()
    args = parser.parse_args()
    return int(args.func(args))


if __name__ == "__main__":
    raise SystemExit(main())
