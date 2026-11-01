"""The invariant that no agent switches off or rewires its harness's hooks.

The warden runs as the harness's PreToolUse hook. An agent that could edit
the file that holds the hook, or a key that turns hooks off, could disarm
its own warden whatever its envelope allows. So, before any policy and in
every mode, the warden denies such a write. No layer can drop this rule.

**Claude Code** reads its hooks from every settings file it loads
(https://code.claude.com/docs/en/settings): the user file
``~/.claude/settings.json`` (or ``$CLAUDE_CONFIG_DIR/settings.json``), the
managed file ``/etc/claude-code/managed-settings.json`` and the files in
``/etc/claude-code/managed-settings.d/``, and each project's
``.claude/settings.json`` and ``.claude/settings.local.json``. Any path
whose last two parts are ``.claude/settings.json`` or
``.claude/settings.local.json`` counts, wherever it is, since a folder
becomes a project when Claude Code starts there. The keys that switch hooks
off or change their inputs are ``hooks``, ``disableAllHooks`` and ``env``;
every top-level key whose name holds ``hook`` (``allowManagedHooksOnly``,
``allowedHttpHookUrls``, ``httpHookAllowedEnvVars``) is guarded with them.

The check is per key, not per file. Claude Code's settings files are strict
JSON (a comment or a trailing comma is an error, and a broken file is
skipped). For a Write, Edit or MultiEdit (and OpenCode's write and edit),
the warden reads the file as it is now and works out the new text: the
Write's content, or each edit applied in turn. Both must parse as a JSON
object (a missing file is an empty one), and the guarded keys must hold the
same values in both. Anything else is a deny: a change to a guarded key, a
new text that is not JSON (Claude Code would skip it, and its hooks with
it), an old file that is not JSON, a file that cannot be read, a tool whose
new text the warden cannot work out (apply_patch, NotebookEdit).

**Codex** reads hooks from ``hooks.json`` and from ``[hooks]`` tables in
``config.toml``, in ``$CODEX_HOME`` (``~/.codex``), ``/etc/codex`` and each
trusted project's ``.codex`` folder (https://learn.chatgpt.com/docs/hooks).
``[features] hooks = false`` turns them off; ``codex_hooks`` is its old
name (https://learn.chatgpt.com/docs/config-file/config-reference). A
``hooks.json`` in one of those folders is guarded whole. A ``.toml`` file
there (``config.toml``, a profile's ``<name>.config.toml``,
``requirements.toml``) is checked per key, as for Claude Code, with
Python's own TOML reader: every key at any depth of the tables whose name
holds ``hook`` (``features.hooks``, ``features.codex_hooks``,
``profiles.<name>.features.hooks``, ``[hooks]`` and ``[[hooks.PreToolUse]]``)
and the top-level ``profile`` key, which picks a profile.

**OpenCode** is guarded by ``floor_config.OPENCODE`` (its whole config
folder, every ``opencode.json`` and ``opencode.jsonc``, which lists plugins,
and every ``.opencode`` plugin folder), whole-file, since OpenCode's config
is JSONC, which the warden does not parse.

**A shell line** cannot be checked per key: the warden cannot know the text
it writes. So a shell line that writes one of these files is a deny. It is
read as the warden-state rule reads a line: each write path (a redirect,
the operands of the writing commands, a link's source) is placed, and a
write that lands on a guarded file, or on a folder above a known one
(``rm -r ~/.claude``), denies. A line that names a guarded file and runs a
command that is neither a known writer nor read-only (``python -c``,
``git checkout``, ``sh -c``), or whose writes cannot be read, denies too.
A line that only reads one (``cat``, ``grep``) passes.

An MCP tool's arguments are data: a call whose argument names a guarded
file is a deny.

Not seen: a program that builds the path at run time, and a write by a
process the warden never sees.
"""

from __future__ import annotations

import json
import os
import re
from pathlib import Path, PurePosixPath
from typing import Any

CLAUDE_REFUSAL = (
    "this is Claude Code's settings, and the change touches its hooks, "
    "disableAllHooks or env. Edit it yourself."
)
CODEX_REFUSAL = (
    "this is Codex's hook config, or a config key that turns its hooks on or off. Edit it yourself."
)

_CLAUDE_NAMES = ("settings.json", "settings.local.json")
_MANAGED = "/etc/claude-code"
_MANAGED_FILE = "/etc/claude-code/managed-settings.json"
_MANAGED_DIR = "/etc/claude-code/managed-settings.d"
_CODEX_SYSTEM = "/etc/codex"
# A file larger than this is not read: a write to it is a deny.
_MAX_READ = 4 * 1024 * 1024

_CLAUDE_TEXT = re.compile(r"\.claude/+settings(\.local)?\.json\b|/etc/claude-code\b")
_CODEX_TEXT = re.compile(r"\.codex/+(hooks\.json\b|[^/\s'\"`;&|()<>]*\.toml\b)|/etc/codex\b")


def _home() -> str:
    return str(Path.home())


def claude_dirs() -> list[str]:
    """The folders Claude Code reads its user settings from:
    $CLAUDE_CONFIG_DIR (when absolute) and ~/.claude."""
    out: list[str] = []
    v = os.environ.get("CLAUDE_CONFIG_DIR")
    if v and os.path.isabs(v):
        out.append(os.path.normpath(v))
    d = os.path.join(_home(), ".claude")
    if d not in out:
        out.append(d)
    return out


def codex_dirs() -> list[str]:
    """The folders Codex reads hooks and config from, other than a
    project's .codex: $CODEX_HOME (when absolute), ~/.codex and /etc/codex."""
    out: list[str] = []
    v = os.environ.get("CODEX_HOME")
    if v and os.path.isabs(v):
        out.append(os.path.normpath(v))
    for d in (os.path.join(_home(), ".codex"), _CODEX_SYSTEM):
        if d not in out:
            out.append(d)
    return out


def kind_of(path: str) -> str | None:
    """What a placed absolute path is to this rule: "claude" (a Claude Code
    settings file), "codex-hooks" (a Codex hooks.json), "codex-toml" (a
    Codex .toml) or None."""
    p = os.path.normpath(path)
    parts = PurePosixPath(p).parts
    if len(parts) >= 2 and parts[-2] == ".claude" and parts[-1] in _CLAUDE_NAMES:
        return "claude"
    parent, name = os.path.dirname(p), os.path.basename(p)
    if parent in claude_dirs() and name in _CLAUDE_NAMES:
        return "claude"
    if p == _MANAGED_FILE or p.startswith(_MANAGED_DIR + "/"):
        return "claude"
    in_codex = (len(parts) >= 2 and parts[-2] == ".codex") or parent in codex_dirs()
    if in_codex and name == "hooks.json":
        return "codex-hooks"
    if in_codex and name.endswith(".toml"):
        return "codex-toml"
    return None


def _kind_any(raw: str, cwd: str) -> str | None:
    """kind_of for each spelling of a path: as typed, as resolved from cwd.
    Then the path's realpath against the realpath of each known file, so a
    write through a symlink (a linked .claude folder, a linked settings
    file, a link in a parent folder) is caught. realpath here never needs
    the file to exist: a dangling link or a missing file resolves as far as
    it goes, and the rest is kept as written, so a link to a folder that
    does not exist yet still lands on the guarded name. A link loop is left
    unresolved at the loop."""
    from opendaisugi.warden_state_rule import _placed

    placed = _placed(raw, cwd)
    for s in placed:
        for form in (s, os.path.realpath(s)):
            k = kind_of(form)
            if k is not None:
                return k
    real = {os.path.realpath(s) for s in placed}
    for f in known_files(cwd):
        k = kind_of(f)
        if k is not None and os.path.realpath(f) in real:
            return k
    return None


def known_files(cwd: str) -> list[str]:
    """The guarded files the warden can name: the user and managed files,
    each Codex folder's hooks.json and config.toml, and the cwd's own
    project files."""
    out: list[str] = []
    for d in claude_dirs():
        out += [os.path.join(d, n) for n in _CLAUDE_NAMES]
    out += [_MANAGED_FILE, _MANAGED_DIR]
    for d in codex_dirs():
        out += [os.path.join(d, "hooks.json"), os.path.join(d, "config.toml")]
    if cwd and os.path.isabs(cwd):
        out += [os.path.join(cwd, ".claude", n) for n in _CLAUDE_NAMES]
        out += [os.path.join(cwd, ".codex", n) for n in ("hooks.json", "config.toml")]
    return out


def _above(form: str, cwd: str) -> str | None:
    """The kind of guarded file a write to the folder ``form`` would remove
    or replace: a config folder (~/.claude, ~/.codex, /etc/claude-code,
    /etc/codex) or a folder above one, by its name or its realpath, or the
    cwd's own .claude or .codex folder. A write to the cwd itself is not one: ``cp x .`` is common."""
    top = form.rstrip("/") + "/"
    for d in claude_dirs() + [_MANAGED]:
        for dd in (d, os.path.realpath(d)):
            if (dd + "/").startswith(top):
                return "claude"
    for d in codex_dirs():
        for dd in (d, os.path.realpath(d)):
            if (dd + "/").startswith(top):
                return "codex-hooks"
    if cwd and os.path.isabs(cwd):
        if form in (os.path.join(cwd, ".claude"),):
            return "claude"
        if form in (os.path.join(cwd, ".codex"),):
            return "codex-hooks"
    return None


def _names_part(parts: tuple[str, ...], which: str) -> bool:
    """The relative-word rule after a cd the warden cannot follow: a word
    whose parts hold .claude then a settings file, or .codex then hooks.json
    or a .toml."""
    for a, b in zip(parts, parts[1:], strict=False):
        if which == "claude" and a == ".claude" and b in _CLAUDE_NAMES:
            return True
        if which == "codex" and a == ".codex" and (b == "hooks.json" or b.endswith(".toml")):
            return True
    return False


def _guard(cwd: str, which: str):
    """The floor rule's guard for one harness's files ("claude" or
    "codex"), used to see whether a line names one."""
    from opendaisugi.floor_config import Guard

    files = [Path(f) for f in known_files(cwd) if (kind_of(f) or "claude").startswith(which)]
    text = _CLAUDE_TEXT if which == "claude" else _CODEX_TEXT
    return Guard(
        lambda: files,
        names=lambda p: (kind_of(p) or "").startswith(which),
        text=lambda t: bool(text.search(t)),
        part=lambda parts: _names_part(parts, which),
    )


# --- the per-key check -------------------------------------------------------


class _Unknown(Exception):
    """The warden cannot work out a text it needs."""


def _read_current(path: str) -> str | None:
    """The file's text now, or None when there is none. Raises _Unknown when
    it exists but cannot be read as UTF-8 text."""
    try:
        with open(path, "rb") as f:
            data = f.read(_MAX_READ + 1)
    except (FileNotFoundError, NotADirectoryError):
        return None
    except OSError as exc:
        raise _Unknown from exc
    if len(data) > _MAX_READ:
        raise _Unknown
    try:
        return data.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise _Unknown from exc


def _str(inp: dict[str, Any], *keys: str) -> str | None:
    for k in keys:
        v = inp.get(k)
        if isinstance(v, str):
            return v
    return None


def _apply_edit(text: str, old: str, new: str, every: bool) -> str:
    if old == "":
        return new if text == "" else text
    return text.replace(old, new) if every else text.replace(old, new, 1)


def new_text(payload: dict[str, Any], old: str | None) -> str:
    """The file's text after the tool call, worked out from its input.
    Raises _Unknown for a tool whose effect the warden cannot work out."""
    inp = payload.get("tool_input")
    if not isinstance(inp, dict):
        raise _Unknown
    tool = str(payload.get("tool_name") or "")
    base = old or ""
    if tool in ("Write", "write"):
        content = _str(inp, "content")
        if content is None:
            raise _Unknown
        return content
    if tool in ("Edit", "edit"):
        o = _str(inp, "old_string", "oldString")
        n = _str(inp, "new_string", "newString")
        every = inp.get("replace_all", inp.get("replaceAll", False))
        if o is None or n is None or not isinstance(every, bool):
            raise _Unknown
        return _apply_edit(base, o, n, every)
    if tool == "MultiEdit":
        edits = inp.get("edits")
        if not isinstance(edits, list):
            raise _Unknown
        for e in edits:
            if not isinstance(e, dict):
                raise _Unknown
            o, n = _str(e, "old_string"), _str(e, "new_string")
            every = e.get("replace_all", False)
            if o is None or n is None or not isinstance(every, bool):
                raise _Unknown
            base = _apply_edit(base, o, n, every)
        return base
    raise _Unknown


def _no_constant(name: str) -> Any:
    raise ValueError(name)


def _no_repeats(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    """An object with each key once: a repeated key is not read."""
    out: dict[str, Any] = {}
    for k, v in pairs:
        if k in out:
            raise ValueError(k)
        out[k] = v
    return out


def _ascii_lower(s: str) -> str:
    return "".join(chr(ord(c) + 32) if "A" <= c <= "Z" else c for c in s)


def _json_object(text: str | None) -> dict[str, Any]:
    """A settings file's object; a missing file is an empty one. Strict
    JSON: NaN and Infinity are not JSON, and Claude Code would not read
    them. A repeated key is not read either."""
    if text is None:
        return {}
    try:
        doc = json.loads(text, parse_constant=_no_constant, object_pairs_hook=_no_repeats)
    except ValueError as exc:
        raise _Unknown from exc
    if not isinstance(doc, dict):
        raise _Unknown
    return doc


def _canon(value: Any) -> str:
    return json.dumps(value, sort_keys=True, ensure_ascii=True)


def claude_guarded(doc: dict[str, Any]) -> dict[str, str]:
    """The guarded keys of a Claude Code settings object, each value in
    canonical JSON."""
    return {k: _canon(v) for k, v in doc.items() if k == "env" or "hook" in _ascii_lower(k)}


def _toml_object(text: str | None) -> dict[str, Any]:
    import tomllib

    if text is None:
        return {}
    try:
        return tomllib.loads(text)
    except (tomllib.TOMLDecodeError, ValueError) as exc:
        raise _Unknown from exc


def _toml_canon(value: Any) -> Any:
    if isinstance(value, dict):
        return {k: _toml_canon(v) for k, v in value.items()}
    if isinstance(value, list):
        return [_toml_canon(v) for v in value]
    if isinstance(value, (bool, int, float, str)):
        return value
    return str(value)


def codex_guarded(doc: dict[str, Any]) -> dict[str, str]:
    """The guarded keys of a Codex TOML file: every key, at any depth of the
    tables, whose name holds hook, with its whole value, and the top-level
    profile key. Each path is joined with a NUL, each value in canonical
    JSON."""
    out: dict[str, str] = {}

    def walk(table: dict[str, Any], path: list[str]) -> None:
        for k, v in table.items():
            p = [*path, k]
            if "hook" in _ascii_lower(k):
                out["\0".join(p)] = _canon(_toml_canon(v))
            elif isinstance(v, dict):
                walk(v, p)

    walk(doc, [])
    if "profile" in doc:
        out["profile"] = _canon(_toml_canon(doc["profile"]))
    return out


def tool_write_keeps_hooks(payload: dict[str, Any], path: str, kind: str) -> bool:
    """True when a tool's write to a guarded file leaves every guarded key
    as it is. A Codex hooks.json is guarded whole: never."""
    if kind == "codex-hooks":
        return False
    try:
        old = _read_current(path)
        new = new_text(payload, old)
        if kind == "claude":
            return claude_guarded(_json_object(old)) == claude_guarded(_json_object(new))
        return codex_guarded(_toml_object(old)) == codex_guarded(_toml_object(new))
    except _Unknown:
        return False


# --- the rule -----------------------------------------------------------------


def _named(command: str, cwd: str) -> str | None:
    """The kind of guarded file a shell line names, or None."""
    from opendaisugi.floor_config import text_names_floor

    if text_names_floor(command, cwd, _guard(cwd, "claude")):
        return "claude"
    if text_names_floor(command, cwd, _guard(cwd, "codex")):
        return "codex-hooks"
    return None


def _shell_hit(command: str, cwd: str) -> str | None:
    """The kind of guarded file a shell line may write, or None."""
    from opendaisugi.warden_state_rule import _placed, _shell_scan
    from opendaisugi.write_paths import step_write_paths

    named = _named(command, cwd)
    writes = step_write_paths({"type": "shell", "command": command})
    if writes is None:
        return named
    known, links = _shell_scan(command)
    if named and not known:
        return named
    for w in [*writes, *links]:
        expanded = os.path.expanduser(w)
        if not os.path.isabs(expanded) and not cwd:
            if named:
                return named
            continue
        k = _kind_any(w, cwd)
        if k is not None:
            return k
        for s in _placed(w, cwd):
            for form in (s, os.path.realpath(s)):
                k = _above(form, cwd)
                if k is not None:
                    return k
    return None


def hook_config_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> str | None:
    """The refusal when a call writes a harness's hook config, else None.
    Any error is a hit."""
    from opendaisugi.floor_config import _data_names_floor, _strings

    try:
        if record is None:
            return None
        cwd = str(payload.get("cwd") or "")
        step = record.get("step_type")
        kind: str | None = None
        if step == "file_write":
            path = str(record.get("path") or "")
            kind = _kind_any(path, cwd)
            if kind is not None:
                placed = path if os.path.isabs(path) else os.path.join(cwd or "/", path)
                if tool_write_keeps_hooks(payload, placed, kind):
                    kind = None
        elif step == "shell":
            kind = _shell_hit(str(record.get("command") or ""), cwd)
        elif step == "mcp":
            for which, k in (("claude", "claude"), ("codex", "codex-hooks")):
                guard = _guard(cwd, which)
                if any(_data_names_floor(v, cwd, guard) for v in _strings(record.get("arguments"))):
                    kind = k
                    break
        if kind is None:
            return None
        return CLAUDE_REFUSAL if kind == "claude" else CODEX_REFUSAL
    except Exception:  # noqa: BLE001 - fail closed
        return CLAUDE_REFUSAL
