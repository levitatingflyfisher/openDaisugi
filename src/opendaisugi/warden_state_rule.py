"""The warden's rule that no agent writes the warden's own state.

The warden root holds the disarm marker, the envelopes, the graft rules, the
asks and the audit logs. The data dir holds the files the meters and the
review queue trust. An envelope that grants writes everywhere must not
grant these, or an agent could disarm its own warden, rewrite its envelope,
or label its own task a pass. So the warden denies every write it can place
under them, before any envelope check, in every mode, and no operator ask
turns the deny. Reads stay allowed.

The protected paths (``protected_dirs``): the warden root in force, and under
each data dir its ``warden``, ``router`` (labels, delegations), ``journal``
(traces and their receipts, the index, rank's choices), ``tree`` (the
ledger), ``router`` (turns and answers), ``weave`` (run files a resume
reads) and ``envelope_cache.db`` (the envelopes a run reuses). The data
dirs are the default one (~/.opendaisugi) and the warden root's parent when
the warden root is named ``warden``. A warden root with another name, such as the
temporary one an agentic step gets, protects only itself, so its parent
(the temporary directory) is not a data dir. config.yaml has its own rule
(floor_config), which also denies reads.

A write is placed as the config rule places a path: ~, $HOME and the XDG
homes expanded, a relative path joined to the cwd, ``..`` and symlinks
followed, and both the typed and the resolved spelling checked. A write
hits when it lands under a protected path, or when a protected path lies
under it (``rm -r``, ``mv`` or ``chmod -R`` of the data dir or of a
directory above it; so ``cp x ~`` hits too, since cp may replace its
destination).

The writes of a tool call:

- a file_write record (Write, Edit, MultiEdit, NotebookEdit, each
  apply_patch path): its path;
- a shell line: the write paths ``write_paths`` reads (redirects and the
  operands of its 15 writing commands), and the sources of ``ln`` and of
  ``cp`` with a link flag, since a hard link or a symlink made now is a
  door to a later write. The shell is checked only when the line names a
  data dir (or a warden root not named ``warden``): a word placed under it, the
  path as text with a path boundary after it, or a cwd under it. On such a
  line, a write the warden cannot place denies: write paths ``write_paths``
  cannot read (a variable, a glob, a substitution, a cd before a relative
  write), a relative write with no cwd, and any simple command that is not
  one of the writing commands and not a known read-only command
  (``READ_ONLY``), such as ``python``, ``git``, ``tar``, ``chmod`` or
  ``sh -c``. A ``find`` with an action that writes or runs a command is
  not read-only;
- an MCP call: each string argument placed as a path from the cwd, and the
  cwd itself. An MCP tool's reads and writes look the same, so a read of
  the state through MCP is denied too. A directory above the state is not
  a hit here.

Any error in the check is a hit, so a broken check denies.
"""

from __future__ import annotations

import os
import shlex
from contextvars import ContextVar
from pathlib import Path
from typing import Any

from opendaisugi.datahome import guarded_data_dirs

# The persona folder of this call's --narrow envelope, as written, or None.
# The folder is protected as the warden's own state is: a run must not
# rewrite, move or delete the envelope that narrows it (security review,
# persona envelope low 2). Set by warden.warden_and_contract for one call.
NARROW_DIR: ContextVar[str | None] = ContextVar("NARROW_DIR", default=None)

# The paths under a data dir that hold the warden's state.
STATE_PARTS = ("warden", "router", "journal", "tree", "router", "weave", "envelope_cache.db")

# Commands that write nothing. A command outside this set and outside
# write_paths.WRITERS may write where the warden cannot see.
READ_ONLY = frozenset(
    {
        ":",
        "[",
        "b2sum",
        "basename",
        "cat",
        "cd",
        "cmp",
        "comm",
        "cut",
        "df",
        "diff",
        "dirname",
        "du",
        "echo",
        "egrep",
        "false",
        "fgrep",
        "find",
        "grep",
        "head",
        "hexdump",
        "jq",
        "ls",
        "md5sum",
        "nl",
        "od",
        "paste",
        "popd",
        "printf",
        "pushd",
        "pwd",
        "readlink",
        "realpath",
        "sha1sum",
        "sha256sum",
        "sha512sum",
        "stat",
        "strings",
        "tail",
        "test",
        "tr",
        "true",
        "wc",
    }
)

# find's words that write a file, delete one, or run a command.
FIND_ACTIONS = frozenset(
    {
        "-delete",
        "-exec",
        "-execdir",
        "-fls",
        "-fprint",
        "-fprint0",
        "-fprintf",
        "-ok",
        "-okdir",
    }
)

# The characters that end a path written as text.
_BOUNDARY = frozenset("/ \t\n\r'\"`;&|()<>:,")


def refusal(directory: str) -> str:
    if directory == NARROW_DIR.get():
        return (
            f"the persona's warden envelope is under {directory}; only the operator writes there."
        )
    return f"the warden's own state is under {directory}; only the operator writes there."


def data_dirs(root: Path | None) -> list[str]:
    """The data dirs, as written: the warden root's parent when the warden root
    is named warden, then the default one."""
    from opendaisugi.warden import _warden_root

    warden = _warden_root(root)
    out: list[str] = []
    for d in ([warden.parent] if warden.name == "warden" else []) + guarded_data_dirs():
        s = os.path.normpath(os.path.expanduser(str(d)))
        if s not in out:
            out.append(s)
    return out


def protected_dirs(root: Path | None) -> list[str]:
    """The protected paths, as written: the warden root in force, then each
    data dir's state paths."""
    from opendaisugi.warden import _warden_root

    out = [os.path.normpath(os.path.expanduser(str(_warden_root(root))))]
    for d in data_dirs(root):
        for part in STATE_PARTS:
            p = d + "/" + part
            if p not in out:
                out.append(p)
    nd = NARROW_DIR.get()
    if nd is not None and nd not in out:
        out.append(nd)
    return out


def _named_roots(root: Path | None) -> list[str]:
    """The paths a shell line must name for the shell check to run: the
    data dirs, and a warden root that is not named warden."""
    from opendaisugi.warden import _warden_root

    out = data_dirs(root)
    warden = os.path.normpath(os.path.expanduser(str(_warden_root(root))))
    if os.path.basename(warden) != "warden" and warden not in out:
        out.append(warden)
    nd = NARROW_DIR.get()
    if nd is not None and nd not in out:
        out.append(nd)
    return out


def _spell(path: str) -> list[str]:
    """A path as written and as the OS resolves it, once each."""
    out = [path]
    real = os.path.realpath(path)
    if real not in out:
        out.append(real)
    return out


def _under(path: str, top: str) -> bool:
    return path == top or path.startswith(top.rstrip("/") + "/")


def _placed(raw: str, cwd: str) -> list[str]:
    """A path's spellings as the config rule places it: as typed when
    absolute, as resolved from cwd, and as joined to cwd."""
    from opendaisugi.effects import _resolve
    from opendaisugi.floor_config import _expand_home

    word = _expand_home(raw)
    out: list[str] = []
    typed = os.path.normpath(os.path.expanduser(word))
    if os.path.isabs(typed):
        out.append(typed)
    base = cwd or os.getcwd()
    resolved = _resolve(word, base)
    if resolved is not None and resolved not in out:
        out.append(resolved)
    joined = os.path.normpath(os.path.join(base, os.path.expanduser(word)))
    if joined not in out:
        out.append(joined)
    return out


def _hit_of(spellings: list[str], entries: list[tuple[str, list[str]]], above: bool) -> str | None:
    """The first protected path a write's spellings land under, or, with
    above, lie above."""
    for name, forms in entries:
        for f in forms:
            for s in spellings:
                if _under(s, f) or (above and _under(f, s)):
                    return name
    return None


def _names_text(text: str, top: str) -> bool:
    """True when text holds top followed by a path boundary or the end."""
    start = 0
    while True:
        i = text.find(top, start)
        if i < 0:
            return False
        j = i + len(top)
        if j == len(text) or text[j] in _BOUNDARY:
            return True
        start = i + 1


def _names(command: str, cwd: str, forms: list[str], plain_here: bool = False) -> bool:
    """True when a shell line names a path by one of its spellings: as
    text, as a placed word or redirect, or by running from under it."""
    from opendaisugi.floor_config import (
        Guard,
        _expand_home,
        _line_rebinds_home,
        _shell_hit,
        path_in_floor,
    )
    from opendaisugi.shell_decompose import read_line

    guard = Guard(lambda: [Path(f) for f in forms])
    if _line_rebinds_home(read_line(command)):
        for f in forms:
            if _names_text(command, f):
                return True
        if cwd and path_in_floor(".", cwd, guard):
            return True
        return _shell_hit(command, cwd, guard, plain_here, check_text=_names_text)[0]
    expanded = _expand_home(command)
    for f in forms:
        if _names_text(expanded, f):
            return True
    if cwd and path_in_floor(".", cwd, guard):
        return True
    return _shell_hit(command, cwd, guard, plain_here)[0]


def _link_sources(words: list[str]) -> list[str]:
    """The operands of ln, or of cp with a link flag: each may be the
    other end of a link the line makes."""
    head = words[0].rsplit("/", 1)[-1]
    args = words[1:]
    if head == "cp":
        linked = False
        for w in args:
            if w == "--":
                break
            if w in ("--link", "--symbolic-link"):
                linked = True
            elif w.startswith("-") and not w.startswith("--") and ("l" in w or "s" in w):
                linked = True
        if not linked:
            return []
    elif head != "ln":
        return []
    out: list[str] = []
    flags = True
    for w in args:
        if flags and w == "--":
            flags = False
        elif flags and w.startswith("-") and w != "-":
            continue
        else:
            out.append(w)
    return out


def _shell_scan(command: str) -> tuple[bool, list[str]]:
    """Whether every simple command of the line is a known writer or a
    read-only command, and the link sources it names."""
    from opendaisugi.shell_decompose import decompose_command
    from opendaisugi.verify import _ENV_ASSIGN_RE
    from opendaisugi.write_paths import WRITERS

    dec = decompose_command(command)
    if not dec.ok:
        return False, []
    links: list[str] = []
    for text in dec.commands:
        try:
            words = shlex.split(text)
        except ValueError:
            return False, []
        i = 0
        while i < len(words) and _ENV_ASSIGN_RE.match(words[i]):
            i += 1
        if i == len(words):
            continue
        head = words[i].rsplit("/", 1)[-1]
        if head in WRITERS:
            links.extend(_link_sources(words[i:]))
            continue
        if head not in READ_ONLY:
            return False, []
        if head == "find":
            for w in words[i + 1 :]:
                if w in FIND_ACTIONS:
                    return False, []
    return True, links


def _shell(
    command: str,
    cwd: str,
    entries: list[tuple[str, list[str]]],
    named: list[tuple[str, list[str]]],
    plain_here: bool = False,
) -> str | None:
    from opendaisugi.shell_decompose import dataless
    from opendaisugi.write_paths import step_write_paths

    # Whether the line names a data dir is asked of the whole line, data
    # included: text the line writes can come back on the same line
    # (xargs -a f, $(cat f)) as a path it writes to. Where it writes is
    # placed from the line with its data cut out, so a note that names the
    # dir is no write there (security O45).
    hit_root = None
    for name, forms in named:
        if _names(command, cwd, forms, plain_here):
            hit_root = name
            break
    if hit_root is None:
        return None
    command = dataless(command)
    writes = step_write_paths({"type": "shell", "command": command})
    if writes is None:
        return hit_root
    known, links = _shell_scan(command)
    if not known:
        return hit_root
    for w in [*writes, *links]:
        expanded = os.path.expanduser(w)
        if not os.path.isabs(expanded) and not cwd:
            return hit_root
        got = _hit_of(_placed(w, cwd), entries, True)
        if got is not None:
            return got
    return None


def _entries(paths: list[str]) -> list[tuple[str, list[str]]]:
    return [(p, _spell(p)) for p in paths]


def warden_state_hit(
    payload: dict[str, Any],
    record: dict[str, Any] | None,
    root: Path | None = None,
    plain_here: bool = False,
) -> str | None:
    """The protected path a tool call writes, as written, or None. Any
    error counts as a hit on the warden root, so a broken check denies."""
    from opendaisugi.floor_config import _strings

    try:
        if record is None:
            return None
        cwd = str(payload.get("cwd") or "")
        step = record.get("step_type")
        if step == "file_write":
            entries = _entries(protected_dirs(root))
            return _hit_of(_placed(str(record.get("path") or ""), cwd), entries, True)
        if step == "shell":
            entries = _entries(protected_dirs(root))
            named = _entries(_named_roots(root))
            return _shell(str(record.get("command") or ""), cwd, entries, named, plain_here)
        if step == "mcp":
            entries = _entries(protected_dirs(root))
            if cwd:
                got = _hit_of(_placed(".", cwd), entries, False)
                if got is not None:
                    return got
            for v in _strings(record.get("arguments")):
                got = _hit_of(_placed(v, cwd or "/"), entries, False)
                if got is not None:
                    return got
        return None
    except Exception:  # noqa: BLE001 - fail closed
        return _first_protected(root)


def refusal_for(
    directory: str, payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None
) -> str:
    """refusal(directory), with the ./ fix named when a plain-name cd caused
    it, as the floor rule names it (board ruling A, 14 Nov)."""
    from opendaisugi.floor_config import plain_cd_refusal

    return plain_cd_refusal(
        refusal(directory),
        payload,
        record,
        lambda command, cwd: (
            warden_state_hit(
                {"cwd": cwd}, {"step_type": "shell", "command": command}, root, plain_here=True
            )
            is not None
        ),
    )


def _first_protected(root: Path | None) -> str:
    """The warden root as written, for the reason of a check that failed."""
    try:
        return protected_dirs(root)[0]
    except Exception:  # noqa: BLE001
        return str(root)


# --- reads of the warden's own folder --------------------------

WARDEN_READ_REFUSAL = "this is the warden's own folder. Only the operator reads it."


def _warden_read_forms(root: Path | None) -> list[str]:
    """The warden root in force and the warden dir under each data home,
    each as written and as the OS resolves it."""
    from opendaisugi.warden import _warden_root

    tops = [os.path.normpath(os.path.expanduser(str(_warden_root(root))))]
    for d in guarded_data_dirs():
        p = os.path.normpath(str(Path(d) / "warden"))
        if p not in tops:
            tops.append(p)
    out: list[str] = []
    for t in tops:
        for s in _spell(t):
            if s not in out:
                out.append(s)
    return out


def warden_read_hit(
    payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None = None
) -> bool:
    """True when a call reads the warden's own folder: a file-read tool's
    path under it, or a shell word or redirect the line touches placed
    under it, or a shell line run from inside it. The folder holds the
    envelopes, the asks, the proposals and every audit log. Words in data
    the line writes are not read here: the caller passes the line with its
    data cut out. Any error counts as a hit."""
    from opendaisugi.floor_config import Guard, _shell_hit, path_in_floor

    try:
        if record is None:
            return False
        cwd = str(payload.get("cwd") or "")
        step = record.get("step_type")
        forms = _warden_read_forms(root)
        if step == "file_read":
            entries = [(f, [f]) for f in forms]
            return _hit_of(_placed(str(record.get("path") or ""), cwd), entries, False) is not None
        if step == "shell":
            guard = Guard(lambda: [Path(f) for f in forms])
            if cwd and path_in_floor(".", cwd, guard):
                return True
            return _shell_hit(str(record.get("command") or ""), cwd, guard)[0]
        return False
    except Exception:  # noqa: BLE001 - fail closed
        return True
