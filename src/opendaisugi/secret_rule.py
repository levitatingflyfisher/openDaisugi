"""The warden's rule that no agent reads a secret file.

The workshop's rule is plain: an agent never reads a ``.env`` file, a key
file or a password store. The warden refuses a call that names one as a
path it touches, before any envelope check, in every mode:

- a file-read tool whose path names one;
- a shell line with a word or a read redirect that names one. The words are
  the parsed words of each simple command (and the value after ``=`` in an
  option such as ``--env-file=.env``), read from the line with the data it
  writes cut out, so ``echo .env >> .gitignore`` passes.

A secret file is named by its last part: ``.env`` or ``.env.NAME`` (not
``.example``, ``.sample``, ``.template`` or ``.dist``), an ssh private key
(``id_rsa``, ``id_ed25519`` and the like, never ``.pub``), or any ``*.key``;
or by a part ``.gnupg`` or ``.password-store`` anywhere in it.

Not seen: a search that reads a secret inside the tree it searches, a
program that builds the name at run time, and an MCP tool's arguments.
"""

from __future__ import annotations

import errno
import os
import shlex
from typing import Any

SECRET_REFUSAL = "this is a secret file. An agent never reads one. Ask the owner."

_KEY_NAMES = frozenset(
    {"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_ecdsa_sk", "id_ed25519_sk"}
)
_ENV_KEPT = (".example", ".sample", ".template", ".dist")
_SECRET_PARTS = frozenset({".gnupg", ".password-store"})


def names_secret(path: str) -> bool:
    """True when a path names a secret file by its parts."""
    parts = [p for p in path.split("/") if p]
    if not parts:
        return False
    name = parts[-1]
    if name == ".env" or (name.startswith(".env.") and not name.endswith(_ENV_KEPT)):
        return True
    if name in _KEY_NAMES:
        return True
    if name.endswith(".key") and len(name) > 4:
        return True
    for i, p in enumerate(parts):
        if p in _SECRET_PARTS:
            return True
        if p == ".config" and i + 1 < len(parts) and parts[i + 1] == "cloudflare":
            return True
    return False


def _resolve_symlink_target(path: str, cwd: str | None = None) -> tuple[str, bool]:
    """Resolve symlinks (including dangling targets) without masking ELOOP.

    Returns ``(resolved_path, is_loop)``.
    """
    if not path:
        return "", False
    placed = path
    if not os.path.isabs(placed):
        if not cwd or not os.path.isabs(cwd):
            return placed, False
        placed = os.path.join(cwd, placed)
    try:
        real = os.path.realpath(placed, strict=False)
        try:
            os.stat(placed)
        except OSError as exc:
            if exc.errno == errno.ELOOP:
                return "", True
        return real, False
    except OSError:
        return "", True


def _path_names_secret_with_symlinks(path: str, cwd: str | None = None) -> bool:
    if names_secret(path):
        return True
    real, loop = _resolve_symlink_target(path, cwd)
    if loop:
        return True
    return bool(real and real != path and names_secret(real))


def _word_names_secret(word: str, cwd: str | None = None) -> bool:
    if names_secret(word):
        return True
    cand = word
    if word.startswith("-") and "=" in word:
        cand = word.split("=", 1)[1]
        if names_secret(cand):
            return True
    if not cand or cand.startswith("-"):
        return False
    placed = cand
    if not os.path.isabs(placed) and cwd and os.path.isabs(cwd):
        placed = os.path.join(cwd, placed)
    if os.path.isabs(placed) and os.path.lexists(placed):
        return _path_names_secret_with_symlinks(placed, cwd)
    return False


def _line_names_secret(command: str, cwd: str | None) -> bool:
    """True when a word of the line, or a file it reads, is a secret file."""
    from opendaisugi.shell_decompose import decompose_command, read_line

    line = read_line(command)
    if line.ok:
        texts = [w.text for cmd in line.commands for w in cmd.words]
    else:
        try:
            texts = shlex.split(command)
        except ValueError:
            texts = command.split()
    if any(_word_names_secret(w, cwd) for w in texts):
        return True
    d = decompose_command(command)
    return d.ok and any(_path_names_secret_with_symlinks(p, cwd) for p in d.reads)


def secret_file_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a call reads a secret file. Any error counts as a hit."""
    try:
        if record is None:
            return False
        cwd_raw = payload.get("cwd") if isinstance(payload, dict) else None
        cwd = cwd_raw if isinstance(cwd_raw, str) and os.path.isabs(cwd_raw) else None
        step = record.get("step_type")
        if step == "file_read":
            return _path_names_secret_with_symlinks(str(record.get("path") or ""), cwd)
        if step != "shell":
            return False
        from opendaisugi.shell_decompose import shell_feeds

        command = str(record.get("command") or "")
        # Text the line gives a shell to run reads what it names. It is read
        # as a line, and split on blanks for a form the reader gives whole.
        for fed in shell_feeds(command):
            if _line_names_secret(fed, cwd):
                return True
            if any(_word_names_secret(w, cwd) for w in fed.split()):
                return True
        return _line_names_secret(command, cwd)
    except Exception:  # noqa: BLE001 - fail closed
        return True
