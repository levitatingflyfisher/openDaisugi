"""The daisugi command table: which uses of daisugi's own verbs only read.

The warden guards some of daisugi's own verbs (the delegation tree, the
enforcement verbs, Pando's writes, the pack, rank and label verbs). Those
rules used to match command words, so a use that only reads was refused
with the write: ``agent-profiles list``, ``tree run --help``, ``pando
log``. The table here says, for every command and subcommand the two CLIs
carry, whether it reads or writes, and which flags change that. The rules
ask the table, so a read of daisugi is never refused by a rule about
daisugi's verbs; a write keeps its rule's decision.

The table is data, ``install_assets/warden/daisugi-verbs.json``, with a
byte-equal copy embedded in the Go warden. Tests walk the Python CLI and
the Go CLI and fail on any subcommand without a mark.

How one use is read (``is_read``), from the words after the daisugi head:

- The command is the first word that is not an option and names a
  command of the table. The root takes no option with a value, so a word
  before it is skipped, which can only find more. No word at all (bare, or
  ``--version``) is a read; words that name no command are a write (a
  newer binary may carry one).
- A leaf command is its own entry. For a group, every later word that
  names one of its subcommands is a candidate, since a word may be an
  option's value and the warden does not know which options take one. The
  use is a read only when every candidate is a read. A group with no
  candidate is a read only when no word follows it (it prints its help).
- An entry reads when its mark is ``read``, or when one of its
  ``reads_with`` flags stands as a flag (the word before it is not an
  option, so it is no option's value). Any ``writes_with`` flag, anywhere,
  makes it a write. ``read_when_bare`` reads when no plain word follows the
  subcommand (``pando profile`` shows, ``pando profile NAME`` sets). A read
  with ``files`` options is a write when a file it names lies in a data
  home: in a guarded data dir, or under a ``--data-dir`` the line names.
- A help flag (``--help`` or ``-h``) that stands as a flag makes any use a
  read: click handles ``--help`` before the command runs, and the Go
  commands answer it before they touch anything (a Go test runs every
  path with each help flag in an empty home and checks nothing is
  written). A ``-h`` a command does not know is a usage error, which runs
  nothing.
"""

from __future__ import annotations

import json
import os
from collections.abc import Iterable
from functools import lru_cache
from pathlib import Path
from typing import Any

SHIPPED = Path(__file__).resolve().parent / "install_assets" / "warden" / "daisugi-verbs.json"


@lru_cache(maxsize=1)
def table() -> dict[str, Any]:
    return json.loads(SHIPPED.read_text())


def commands() -> dict[str, Any]:
    return table()["commands"]


def help_flags() -> tuple[str, ...]:
    return tuple(table()["help"])


def _stands(args: list[str], flag: str) -> bool:
    """True when ``flag`` is a word of ``args`` that no option takes as its
    value: the word before it is not an option."""
    for i, a in enumerate(args):
        if a == flag and (i == 0 or not args[i - 1].startswith("-")):
            return True
    return False


def _present(args: list[str], flag: str) -> bool:
    return any(a == flag or a.startswith(flag + "=") for a in args)


def _values(args: list[str], flag: str) -> list[str]:
    """Every value ``flag`` takes in ``args``: the next word, or the text
    after ``=``."""
    out: list[str] = []
    for i, a in enumerate(args):
        if a == flag and i + 1 < len(args):
            out.append(args[i + 1])
        elif a.startswith(flag + "="):
            out.append(a[len(flag) + 1 :])
    return out


def _placed(path: str, cwd: str | None) -> str:
    """``path`` made absolute from ``cwd`` (``/`` when unknown), normalized."""
    return os.path.normpath(path if os.path.isabs(path) else os.path.join(cwd or "/", path))


def _under(path: str, dirs: Iterable[str]) -> bool:
    for d in dirs:
        if path == d or path.startswith(d.rstrip("/") + "/"):
            return True
    return False


def _entry_reads(
    entry: dict[str, Any],
    rest: list[str],
    data_dirs: list[str] | None,
    cwd: str | None,
    args: list[str],
) -> bool:
    """One entry's verdict for the words after its name."""
    reads = entry.get("mark") == "read"
    if not reads and any(_stands(rest, f) for f in entry.get("reads_with", ())):
        reads = True
    if not reads and entry.get("read_when_bare"):
        reads = not any(not w.startswith("-") for w in rest)
    if reads and any(_present(rest, f) for f in entry.get("writes_with", ())):
        reads = False
    files = [v for flag in entry.get("files", ()) for v in _values(rest, flag)]
    if reads and files:
        if data_dirs is None:
            return False
        dirs = [_placed(d, cwd) for d in [*data_dirs, *_values(args, "--data-dir")]]
        if any(_under(_placed(v, cwd), dirs) for v in files):
            return False
    return reads


def _command(args: list[str]) -> tuple[int, str] | None:
    """The command: the first word that is no option and names a command of
    the table. The root takes no option with a value, so a word before it
    is a typo or an unknown option's value; skipping it can only find more."""
    for i, a in enumerate(args):
        if not a.startswith("-") and a in commands():
            return i, a
    return None


def candidates(args: list[str]) -> list[tuple[str, ...]]:
    """The command paths a use may run: [] when it names no command,
    [(cmd,)] for a leaf or a group with no subcommand word, else one
    (cmd, sub) per subcommand word after the command."""
    got = _command(args)
    if got is None:
        return []
    i, cmd = got
    subs = commands()[cmd].get("subs")
    if subs is None:
        return [(cmd,)]
    found = [(cmd, w) for w in args[i + 1 :] if not w.startswith("-") and w in subs]
    return found or [(cmd,)]


def is_read(args: list[str], data_dirs: list[str] | None = None, cwd: str | None = None) -> bool:
    """True when the daisugi use whose words after the head are ``args``
    only reads. ``data_dirs`` are the data homes a ``files`` option must
    stay out of; None counts any such option as a write."""
    if any(_stands(args, f) for f in help_flags()):
        return True
    got = _command(args)
    if got is None:
        # No command: --version, or bare. A word that names no command may
        # be one a newer binary carries: a write.
        return not any(not a.startswith("-") for a in args)
    i, cmd = got
    entry = commands()[cmd]
    subs = entry.get("subs")
    if subs is None:
        return _entry_reads(entry, args[i + 1 :], data_dirs, cwd, args)
    later = [(j, w) for j, w in enumerate(args) if j > i and not w.startswith("-")]
    found = [(j, w) for j, w in later if w in subs]
    if not found:
        return not later
    return all(_entry_reads(subs[w], args[j + 1 :], data_dirs, cwd, args) for j, w in found)
