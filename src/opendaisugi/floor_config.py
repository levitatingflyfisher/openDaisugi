"""The warden's rule that no agent edits the floor's own config.

coppice.toml names the plugins the coppice server runs, and the plugin
directories hold their code. A policy the server starts runs outside every
pane's warden. So a pane that could write there could run any program it
likes. The warden denies every write it can place under the coppice config
directory and the coppice data directories, before any envelope check,
in every mode. No operator ask can turn that deny. A path the warden
cannot place, such as a glob, a brace, or a variable the line sets, falls
to its tier, which is permanent.

A shell line that names one of those directories is denied too. Each
word goes through the warden's path normalizer, with ~, $HOME and the XDG
homes expanded and each cd followed, so ./, // and ../ spellings are
caught. The check cannot tell a read from a write there, and it denies
both. After a cd the warden cannot follow, a relative word that names a
floor directory by its last part, such as coppice, is denied too, and any
other relative word is left to its tier, which is permanent.

An MCP tool's argument is data, not a shell line. No command is read in
it and no cd is followed. It is denied when the whole of it, placed from
the call's cwd, is a floor path; when it holds a floor directory's path
as typed; or when one of its words is an absolute path, in any spelling,
that lands in one. A relative word inside a longer argument is a word of
the text and is left to the envelope, so a task that says coppice is not
the floor's config. A tool that runs its argument as a shell line is not
followed through a cd; name such a tool in the envelope's ``mcp_rules``.

A file-read tool call, such as Read or Grep, is not denied by this rule.
Reading the floor's config is harmless: coppice.toml names harnesses,
plugins, projects and the router, and web.json holds paths and the name
of an environment variable, never a secret. An operator can put any value
in a [plugin.<id>] table, and such a value is left to the envelope. The
secrets the coppice data directory holds, and every directory that holds
one, are the pane rule's, since each is a door to allow.

A coppice server started with its own --data-dir tells each pane where
that is through COPPICE_DATA_DIR, and that directory is a floor directory
too. On a resident call the caller sends the value on its request. The
variable only adds a directory. The cost is the same as for the default
one: a word that holds the directory's path, or after a cd the warden cannot
follow a relative word that holds its last part, is denied. So a short or
common last part, such as data, denies more than the default does.

The same rule, with its own paths and its own refusal, guards OpenCode's
config. OpenCode loads code at start from its global config directory,
from each project's .opencode plugin and tool directories and from the
plugin list in any opencode.json. A pane that could write there could delete its own
warden, or load code beside it that undoes it. The rule covers the whole
OpenCode config directory under the XDG config home and under ~/.config,
every path with a .opencode component followed by plugin, plugins, tool
or tools, a .opencode directory itself, and every file named
opencode.json or opencode.jsonc, for every host. The text rule meets the
whole shell line, so a read that names these files, such as a grep, is
denied too, and fails closed. Only a git -m or --message value and the
free text of an MCP argument are left out, since they are messages for
people, not paths.

The same rule, with its own paths and its own refusal, guards daisugi's
own config: the config.yaml beside the warden root in force and the default
one (~/.opendaisugi/config.yaml). It holds dialect_enforce, the pin that
turns the dialect's words from audit to enforce, and the verifier client
and warden mode the warden reads. A pane that could write it could drop the
pin. As for the floor, a shell line or an MCP argument that names the file
is denied, a read included; a Read tool call is not. After a cd the warden
cannot follow, a relative word is denied only when it names the file's
directory and then config.yaml (.opendaisugi/config.yaml): a bare
config.yaml is too common a name to deny, so it is left to the envelope. A
command that removes or moves a directory above the file (rm -r
~/.opendaisugi) is not caught here, as for the floor's directories, and
daisugi's own commands that rewrite config.yaml (tiers setup, install
--routing-mode) keep the pin as it is.
"""

from __future__ import annotations

import os
import re
import shlex
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path, PurePosixPath
from typing import Any

from opendaisugi.datahome import guarded_data_dirs
from opendaisugi.effects import _MAX_CWDS, _resolve, cd_lookup, next_cwds

REFUSAL = "this is the floor's own config. Edit it yourself."
OPENCODE_PLUGIN_REFUSAL = "this is OpenCode's config or warden plugin. Edit it yourself."
DAISUGI_CONFIG_REFUSAL = "this is daisugi's own config. Edit it yourself."
SHELL_START_REFUSAL = (
    "this is a shell's start file, which every shell reads first. Edit it yourself."
)


def _never(_: str) -> bool:
    return False


@dataclass(frozen=True)
class Guard:
    """What one hard-deny rule covers: directories by prefix, a rule on a
    placed absolute path, and a rule on raw text such as a shell line."""

    roots: Callable[[], list[Path]]
    names: Callable[[str], bool] = _never
    text: Callable[[str], bool] = _never
    # The relative-word rule after a cd the warden cannot follow: True when
    # a word's parts name a guarded path. None: any root's last part.
    part: Callable[[tuple[str, ...]], bool] | None = None


DATA_DIR_ENV = "COPPICE_DATA_DIR"


def custom_data_dirs() -> list[Path]:
    """The coppice data directories the caller's pane names: the
    COPPICE_DATA_DIR this process sees, and on a resident call the one
    the caller sent on its request. coppice sets the variable on every
    pane it starts, over any value the server itself inherited. Only an
    absolute path counts. coppice always sends one, and a relative one
    says nothing about where the data is."""
    from opendaisugi.warden import _resident

    out: list[Path] = []
    caller = getattr(_resident, "caller", None) or {}
    for v in (os.environ.get(DATA_DIR_ENV), caller.get("data_dir")):
        if isinstance(v, str) and v and os.path.isabs(v):
            p = Path(os.path.normpath(v))
            if p not in out:
                out.append(p)
    return out


def coppice_data_dirs() -> list[Path]:
    """Every coppice data directory the warden knows: the default one and
    any the caller's pane names, each as written and as resolved."""
    return _spellings([*[d / "coppice" for d in guarded_data_dirs()], *custom_data_dirs()])


# The steward's log dir keeps its name on disk until ADR-0023 moves the store
# into daisugi (one move, not two). The turn dir is new: coppice starts the
# pane-mode steward in `coppice/steward` under the state home. The old turn
# dir name stays guarded too, since it may still hold files.
LOG_DIR_NAME = "foreman"  # names-ok: the on-disk name until ADR-0023
TURN_DIR_NAMES = ("steward", "foreman")  # names-ok: the old turn dir name may hold files
# ADR-0023 moved the conversation memory to <data home>/pando: every store
# and every child store under it. The old log dir stays guarded for an
# install that has not moved yet, and it still holds the chair's files.
PANDO_DIR_NAME = "pando"


def steward_log_dirs() -> list[Path]:
    """The steward's log dirs and the Pando dir, beside the coppice data
    dir under each data home and under each data dir a pane names through
    COPPICE_DATA_DIR. Each comes as written and as resolved. A pane never
    works in one, so the floor rule guards them like the data dirs."""
    home = Path.home()
    out: list[Path] = []
    for d in [*guarded_data_dirs(home=home), *custom_data_dirs()]:
        out.extend((d / LOG_DIR_NAME, d / PANDO_DIR_NAME))
    return _spellings(out)


def steward_dirs() -> list[Path]:
    """The steward's private directories: its log dirs and its turn dir
    under the state home. The pane-mode steward works from the turn dir, so
    the floor rule does not guard it (it would refuse every call that
    steward makes); the pane door and the search rule do keep a file read
    out of it."""
    home = Path.home()
    out: list[Path] = list(steward_log_dirs())
    for base in (os.environ.get("XDG_STATE_HOME"), str(home / ".local" / "state")):
        if base:
            out.extend(Path(base) / "coppice" / name for name in TURN_DIR_NAMES)
    return _spellings(out)


def _roots() -> list[Path]:
    """The floor's directories: the config directory, the coppice data
    directory, and the data home the runner writes policies to. Each comes
    in its XDG spelling and its default spelling. A data directory the
    caller's pane names through COPPICE_DATA_DIR is one of them too."""
    home = Path.home()
    out: list[Path] = []
    for base in (os.environ.get("XDG_CONFIG_HOME"), str(home / ".config")):
        if base:
            out.append(Path(base) / "coppice")
    for base in (os.environ.get("XDG_DATA_HOME"), str(home / ".local" / "share")):
        if base:
            out.append(Path(base) / "coppice")
    out.extend([d / "coppice" for d in guarded_data_dirs(home=home)])
    out.extend(custom_data_dirs())
    out.extend(steward_log_dirs())
    return _spellings(out)


def _spellings(out: list[Path]) -> list[Path]:
    """Each root as written and as the OS resolves it, once each."""
    seen: list[Path] = []
    for r in out:
        for p in (r.expanduser(), r.expanduser().resolve(strict=False)):
            if p not in seen:
                seen.append(p)
    return seen


# The files a user's bash, zsh and sh read when they start (O31). A CDPATH
# or a cd function written into one changes where every later cd goes, and
# the warden never sees it.
_HOME_START_FILES = (
    ".bashrc",
    ".bash_profile",
    ".bash_login",
    ".profile",
    ".zshrc",
    ".zshenv",
    ".zprofile",
    ".zlogin",
)
_ZDOT_START_FILES = (".zshrc", ".zshenv", ".zprofile", ".zlogin")
# A line that sources a file: `. path` or `source path`, at the start of a
# command. The path may be quoted.
_SOURCED = re.compile(
    r"(?:^|[;&|{(]|\bthen\b|\bdo\b|\belse\b)\s*(?:\.|source)\s+(\"[^\"]*\"|'[^']*'|[^\s;&|)]+)",
    re.M,
)
_SOURCE_DEPTH = 3
_SOURCE_MAX = 32
_SOURCE_READ = 1 << 20


def _sourced_paths(path: Path, home: str) -> list[Path]:
    """The files one start file sources by a path the warden can read: a
    literal path, or one that starts with ~ or $HOME. A file that will not
    read sources nothing."""
    try:
        with open(path, "rb") as f:
            text = f.read(_SOURCE_READ).decode("utf-8", "replace")
    except OSError:
        return []
    out: list[Path] = []
    for m in _SOURCED.finditer(text):
        word = m.group(1)
        if len(word) >= 2 and word[0] == word[-1] and word[0] in "\"'":
            quoted, word = word[0], word[1:-1]
        else:
            quoted = ""
        if quoted != "'":
            word = word.replace("${HOME}", home).replace("$HOME", home)
            if word == "~" or word.startswith("~/"):
                word = home + word[1:]
        if "$" in word or "`" in word or not os.path.isabs(word):
            continue
        out.append(Path(word))
    return out


def shell_start_roots() -> list[Path]:
    """Every start file of the user's shells, the files they source (three
    levels deep), ~/.cargo/env, fish's config folder, the files $BASH_ENV
    and $ENV name, and the shell snapshots Claude Code sources before each
    command, each as written and as resolved."""
    home = Path.home()
    out = [home / n for n in _HOME_START_FILES]
    zdot = os.environ.get("ZDOTDIR")
    if zdot and os.path.isabs(zdot):
        out += [Path(zdot) / n for n in _ZDOT_START_FILES]
    for var in ("BASH_ENV", "ENV"):
        v = os.environ.get(var)
        if v and os.path.isabs(v):
            out.append(Path(v))
    # A start file sources others, which set CDPATH just as well (security review, on
    # O31): ~/.cargo/env on this box, and whatever the files name.
    out.append(home / ".cargo" / "env")
    level = list(out)
    added = 0
    for _ in range(_SOURCE_DEPTH):
        found: list[Path] = []
        for f in level:
            for p in _sourced_paths(f, str(home)):
                if p not in out and added < _SOURCE_MAX:
                    out.append(p)
                    found.append(p)
                    added += 1
        level = found
    for base in (os.environ.get("XDG_CONFIG_HOME"), str(home / ".config")):
        if base and os.path.isabs(base):
            out.append(Path(base) / "fish")
    for base in (os.environ.get("CLAUDE_CONFIG_DIR"), str(home / ".claude")):
        if base and os.path.isabs(base):
            out.append(Path(base) / "shell-snapshots")
    return _spellings(out)


def opencode_config_roots() -> list[Path]:
    """OpenCode's global config directory, $XDG_CONFIG_HOME/opencode or
    ~/.config/opencode. It holds the global plugin directories and the
    global opencode.json."""
    home = Path.home()
    out: list[Path] = []
    for base in (os.environ.get("XDG_CONFIG_HOME"), str(home / ".config")):
        if base:
            out.append(Path(base) / "opencode")
    return _spellings(out)


_OPENCODE_FILES = frozenset({"opencode.json", "opencode.jsonc"})


def _opencode_path(path: str) -> bool:
    """True for a placed path that OpenCode loads code from: a .opencode
    directory, anything under its plugin, plugins, tool or tools directory,
    and any file named opencode.json or opencode.jsonc."""
    parts = PurePosixPath(path).parts
    if not parts:
        return False
    if parts[-1] in _OPENCODE_FILES or parts[-1] == ".opencode":
        return True
    return any(
        a == ".opencode" and b in ("plugin", "plugins", "tool", "tools")
        for a, b in zip(parts, parts[1:], strict=False)
    )


_OPENCODE_TEXT = re.compile(
    r"(^|[^\w.-])\.opencode(/+(plugins?|tools?)(\b|/)|/*(?=$|[\s'\"`;&|)]))|\bopencode\.jsonc?\b"
)


def _opencode_text(text: str) -> bool:
    return _OPENCODE_TEXT.search(text) is not None


# COPPICE_DATA_DIR is on every pane coppice starts, so it spells the data
# dir; OPENDAISUGI_HOME spells the home that holds it. Any parameter
# expansion of one, ${VAR:-x}, ${VAR-x}, ${VAR:=x}, ${VAR%/} and the like,
# counts as the variable.
_VARS = re.compile(
    r"\$\{(HOME|XDG_CONFIG_HOME|XDG_DATA_HOME|COPPICE_DATA_DIR|OPENDAISUGI_HOME)"
    r"(?:[^A-Za-z0-9_}][^}]*)?\}"
    r"|\$(HOME|XDG_CONFIG_HOME|XDG_DATA_HOME|COPPICE_DATA_DIR|OPENDAISUGI_HOME)\b"
)


def _expand_home(text: str) -> str:
    """Expand ~, $HOME, the two XDG homes, $COPPICE_DATA_DIR and
    $OPENDAISUGI_HOME the way the shell will. An unset variable expands to
    nothing, as in the shell."""
    home = str(Path.home())

    from opendaisugi.warden import _resident

    caller = getattr(_resident, "caller", None) or {}

    def var(m: re.Match) -> str:
        name = m.group(1) or m.group(2)
        if name == "HOME":
            return home
        # On a resident call the caller's own data dir is its pane's
        # COPPICE_DATA_DIR.
        if name == DATA_DIR_ENV and isinstance(caller.get("data_dir"), str) and caller["data_dir"]:
            return caller["data_dir"]
        return os.environ.get(name, "")

    text = _VARS.sub(var, text)
    out = []
    for i, ch in enumerate(text):
        if (
            ch == "~"
            and (i == 0 or text[i - 1] in " \t'\"=:(")
            and text[i + 1 : i + 2] in ("/", "")
        ):
            out.append(home)
        else:
            out.append(ch)
    return "".join(out)


FLOOR = Guard(_roots)


def _fixed(guard: Guard) -> Guard:
    """The guard with its roots worked out once, for one check. Each root
    resolves through the filesystem, and one long line can place thousands
    of words. The roots are not kept past the check, since a symlink can
    change between checks."""
    roots = list(guard.roots())
    return Guard(lambda: roots, guard.names, guard.text, guard.part)


OPENCODE = Guard(opencode_config_roots, _opencode_path, _opencode_text)


def _names_start_file(parts: tuple[str, ...]) -> bool:
    """The relative-word rule for the shell-start guard after a cd the
    warden cannot follow: a word names a root by its name when that is a
    dot-name (.bashrc), and by its folder and name together otherwise
    (.cargo/env, .config/fish), so the env command is no start file."""
    pairs = set(zip(parts, parts[1:], strict=False))
    for r in shell_start_roots():
        if r.name.startswith("."):
            if r.name in parts:
                return True
        elif (r.parent.name, r.name) in pairs:
            return True
    return False


SHELL_START = Guard(shell_start_roots, part=_names_start_file)


def _in_roots(path: str, guard: Guard = FLOOR) -> bool:
    for r in guard.roots():
        rs = str(r)
        if path == rs or path.startswith(rs.rstrip("/") + "/"):
            return True
    return guard.names(path)


def path_in_floor(raw: str, cwd: str, guard: Guard = FLOOR) -> bool:
    """True when a file path, as typed and as the OS resolves it from cwd,
    is inside a path the guard covers, the floor by default.
    Both spellings go through the warden's one path normalizer."""
    if not raw:
        return False
    word = _expand_home(raw)
    typed = os.path.normpath(os.path.expanduser(word))
    if os.path.isabs(typed) and _in_roots(typed, guard):
        return True
    base = cwd or os.getcwd()
    resolved = _resolve(word, base)
    if resolved is not None and _in_roots(resolved, guard):
        return True
    joined = os.path.normpath(os.path.join(base, os.path.expanduser(word)))
    return _in_roots(joined, guard)


# git's global options that take the next word as their value.
_GIT_GLOBAL_VALUE = frozenset(
    {"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env"}
)
# git verbs whose -m takes a message. On any other verb, -m is a flag with
# no value, so the next word is a path and is checked.
_GIT_MESSAGE_VERBS = frozenset({"commit", "tag", "merge", "notes"})
_GIT_STASH_MESSAGE = frozenset({"push", "save"})


def _git_message_values(tokens: list[str]) -> list[str]:
    """The values of the -m and --message flags of git commit, tag, merge,
    notes, and stash push or save. They are a message for people, not a
    path. The verb is found after git's global options."""
    if not tokens or tokens[0] != "git":
        return []
    i = 1
    while i < len(tokens) and tokens[i].startswith("-"):
        i += 2 if tokens[i] in _GIT_GLOBAL_VALUE else 1
    if i >= len(tokens):
        return []
    verb = tokens[i]
    i += 1
    if verb == "stash":
        if i >= len(tokens) or tokens[i] not in _GIT_STASH_MESSAGE:
            return []
        i += 1
    elif verb not in _GIT_MESSAGE_VERBS:
        return []
    out: list[str] = []
    while i < len(tokens):
        t = tokens[i]
        if t == "--":
            break
        if t in ("-m", "--message") or (
            t.startswith("-") and not t.startswith("--") and t.endswith("m") and len(t) > 2
        ):
            if i + 1 < len(tokens):
                out.append(tokens[i + 1])
            i += 2
            continue
        if t.startswith("--message="):
            out.append(t.split("=", 1)[1])
        elif t.startswith("-m") and len(t) > 2:
            out.append(t[2:])
        i += 1
    return out


def _without_messages(text: str, messages: list[str]) -> str:
    """text with one occurrence of each message value taken out. One only,
    so a message cannot hide the same words where a command uses them."""
    for m in messages:
        if m:
            text = text.replace(m, " ", 1)
    return text


def _names_root_part(word: str, guard: Guard) -> bool:
    """True when a relative word can land in a guarded directory from some
    cwd. With the cwd unknown, a word lands in a directory only when its
    first parts, after any leading ``..``, are that directory's last parts:
    ``coppice/x`` and ``.config/coppice`` can land in the floor's config
    dir, and ``clients/go/pando`` cannot land in the Pando dir, whose
    parent is not ``go``."""
    parts = Path(os.path.normpath(word)).parts
    if guard.part is not None:
        return guard.part(parts)
    rest = list(parts)
    while rest and rest[0] == "..":
        rest.pop(0)
    for r in guard.roots():
        rp = Path(r).parts
        for k in range(1, min(len(rest), len(rp)) + 1):
            if list(rp[-k:]) == rest[:k]:
                return True
    return False


def _placed_hit(
    word: str, heres: list[str | None], guard: Guard, seen: dict[tuple[str, str | None], bool]
) -> bool:
    """Whether a word lands in a guarded path from any of the cwds. An
    absolute word lands in one place, so it is placed once. From an unknown
    cwd, a relative word that names a guarded directory by its last part is
    a hit, and so is one whose first part is an entry of a guarded directory
    (a bare coppice.toml: the cwd may be inside the floor). ``seen`` keeps
    each answer for the rest of one check: a long line places the same word
    from the same cwd many times."""
    places: list[str | None] = ["/"] if os.path.isabs(os.path.expanduser(word)) else heres
    for here in places:
        key = (word, here)
        if key not in seen:
            if here:
                seen[key] = path_in_floor(word, here, guard)
            else:
                seen[key] = _names_root_part(word, guard) or _names_root_entry(word, guard)
        if seen[key]:
            return True
    return False


def _names_root_entry(word: str, guard: Guard) -> bool:
    """True when a relative word's first part is an entry of a guarded
    directory, so that from a cwd inside it the word lands in it."""
    parts = Path(os.path.normpath(word)).parts
    if not parts or parts[0] in (".", ".."):
        return False
    return any(os.path.lexists(os.path.join(str(r), parts[0])) for r in guard.roots())


_SHELL_PAYLOAD_DEPTH = 2


def _line_rebinds_home(line: Any) -> bool:
    """True when a parsed shell line has no heredoc body and explicitly binds
    HOME to a literal value, either at top level or on a tractable wrapper /
    shell command (such as ``env HOME=/scratch bash -c ...``)."""
    from opendaisugi.owner_rule import payloads, runs_its_words
    from opendaisugi.shell_decompose import env_child_env

    if not line.ok or line.has_heredoc:
        return False
    if any(k == "HOME" and v is not None for k, v in line.assigns):
        return True
    for cmd in line.commands:
        if cmd.head is None or not runs_its_words(cmd.head):
            continue
        if not all(w.literal for w in cmd.words):
            continue
        if "HOME" in env_child_env(cmd) and payloads(cmd.argv) is not None:
            return True
    return False


def _text_hits_roots(text: str, guard: Guard, match: Callable[[str, str], bool]) -> bool:
    return any(match(text, str(r)) for r in guard.roots())


def _assign_hits(
    val: str | None,
    heres: list[str | None],
    guard: Guard,
    seen: dict[tuple[str, str | None], bool],
    check_text: Callable[[str, str], bool] | None,
) -> bool:
    if not val:
        return False
    expanded = _expand_home(val)
    if check_text is not None and _text_hits_roots(expanded, guard, check_text):
        return True
    for part in expanded.split(":"):
        if part and _placed_hit(part, heres, guard, seen):
            return True
    return False


def _prefix_words_for_payload(cmd: Any, inner: list[str]) -> list[str] | None:
    """The words of ``cmd`` that are not part of ``inner`` when ``cmd`` runs
    a tractable shell or ``env`` payload, or None to check all words."""
    from opendaisugi.interpreter_parse import _SHELL_C_INTERPRETERS
    from opendaisugi.shell_decompose import env_command_index

    base = (cmd.head or "").rsplit("/", 1)[-1]
    if base == "env":
        idx = env_command_index(cmd.words)
        return [cmd.head or "", *(w.text for w in cmd.words[:idx])]
    if base in _SHELL_C_INTERPRETERS and len(inner) == 1:
        skipped = False
        out = [cmd.head or ""]
        for w in cmd.words:
            if not skipped and w.text == inner[0]:
                skipped = True
                continue
            out.append(w.text)
        return out
    return None


def _walk_line_hit(
    line: Any,
    heres: list[str | None],
    passed: list[str | None],
    guard: Guard,
    seen: dict[tuple[str, str | None], bool],
    messages: list[str],
    look: Any,
    plain_here: bool,
    depth: int,
    check_text: Callable[[str, str], bool] | None,
    recurse_payloads: bool,
) -> tuple[bool, list[str | None]]:
    from opendaisugi.owner_rule import payloads, runs_its_words
    from opendaisugi.shell_decompose import env_child_env, read_line

    for _, val in line.assigns:
        if _assign_hits(val, heres, guard, seen, check_text):
            return True, heres
    for cmd in line.commands:
        for _, val in cmd.assigns:
            if _assign_hits(val, heres, guard, seen, check_text):
                return True, heres
        raw = cmd.argv
        values = _git_message_values(raw)
        messages.extend(values)
        checked_raw = raw
        inner: list[str] | None = None
        if recurse_payloads and cmd.head is not None and runs_its_words(cmd.head):
            literal = all(w.literal for w in cmd.words)
            if literal and depth < _SHELL_PAYLOAD_DEPTH:
                inner = payloads(raw)
                if inner:
                    pref = _prefix_words_for_payload(cmd, inner)
                    if pref is not None:
                        checked_raw = pref
        skip = list(values)
        for orig in checked_raw:
            if orig in skip:
                skip.remove(orig)
                continue
            word = _expand_home(orig)
            if orig.startswith("--message="):
                continue
            if word.startswith("-") and "=" in word:
                word = word.split("=", 1)[1]
            elif "=" in word and not word.startswith("="):
                # Leading NAME=VALUE word (e.g. env HOME=... or env PATH=...):
                # check the value parts too.
                _, eq_val = word.split("=", 1)
                if _assign_hits(eq_val, heres, guard, seen, check_text):
                    return True, heres
            if check_text is not None and _text_hits_roots(word, guard, check_text):
                return True, heres
            if _placed_hit(word, heres, guard, seen):
                return True, heres
        if inner:
            sub_env = env_child_env(cmd)
            for sub_text in inner:
                sub_line = read_line(sub_text, sub_env)
                if not sub_line.ok:
                    if check_text is not None and _text_hits_roots(
                        _expand_home(sub_text), guard, check_text
                    ):
                        return True, heres
                    continue
                hit, _ = _walk_line_hit(
                    sub_line,
                    list(heres),
                    list(heres),
                    guard,
                    seen,
                    messages,
                    look,
                    plain_here,
                    depth + 1,
                    check_text,
                    recurse_payloads,
                )
                if hit:
                    return True, heres
        tokens = [_expand_home(t) for t in raw]
        heres = next_cwds(tokens, heres, keep=not line.and_chain, look=look, plain_here=plain_here)
        for h in heres:
            if h not in passed:
                passed.append(h if len(passed) < _MAX_CWDS else None)
    for r in line.redirects:
        expanded = _expand_home(r.text)
        if check_text is not None and _text_hits_roots(expanded, guard, check_text):
            return True, heres
        if _placed_hit(expanded, passed, guard, seen):
            return True, heres
    return False, heres


def _shell_hit(
    command: str,
    cwd: str,
    guard: Guard = FLOOR,
    plain_here: bool = False,
    *,
    check_text: Callable[[str, str], bool] | None = None,
) -> tuple[bool, list[str]]:
    """Whether a shell line names a guarded path in any word or redirect,
    from any cwd the line passes through, and the git message values the
    line holds. The cwd follows each cd the way the warden's effects check
    follows it. After a cd the warden cannot follow, a relative word that
    names a guarded directory by its last part is a hit, and any other
    relative word is left to its tier, which is permanent. A git message
    value is not a path and is not placed."""
    try:
        from opendaisugi.shell_decompose import decompose_command, read_line

        dec = decompose_command(command)
        line = read_line(command)
        look = cd_lookup(command)
    except ImportError:  # no parser leaves the text match
        return False, []
    except Exception:  # noqa: BLE001 - a line the rule cannot split is a hit
        return True, []
    # Every cwd the shell may be in (O28): a cd can fail and leave it where
    # it was. Past effects._MAX_CWDS a new one counts as unknown, so the check stays
    # well inside a hook timeout.
    heres: list[str | None] = [cwd or None]
    # Every cwd the line passes through: a redirect is placed from each.
    passed: list[str | None] = list(heres)
    seen: dict[tuple[str, str | None], bool] = {}
    messages: list[str] = []
    if line.ok:
        recurse = check_text is not None or _line_rebinds_home(line)
        hit, _ = _walk_line_hit(
            line,
            heres,
            passed,
            guard,
            seen,
            messages,
            look,
            plain_here,
            0,
            check_text,
            recurse,
        )
        return hit, messages
    if not dec.ok or not dec.commands:
        return False, []
    chain = line.and_chain
    for text in dec.commands:
        try:
            raw = shlex.split(text)
        except ValueError:
            # The words cannot be placed, so the cwd after them is unknown.
            if None not in heres:
                heres.append(None)
            if None not in passed:
                passed.append(None)
            continue
        values = _git_message_values(raw)
        messages.extend(values)
        tokens = [_expand_home(t) for t in raw]
        skip = list(values)
        for word, orig in zip(tokens, raw, strict=True):
            if orig in skip:
                skip.remove(orig)
                continue
            if word.startswith("-") and "=" in word:
                word = word.split("=", 1)[1]
                if orig.startswith("--message="):
                    continue
            if _placed_hit(word, heres, guard, seen):
                return True, messages
        heres = next_cwds(tokens, heres, keep=not chain, look=look, plain_here=plain_here)
        for h in heres:
            if h not in passed:
                passed.append(h if len(passed) < _MAX_CWDS else None)
    for p in (*dec.writes, *dec.reads):
        if _placed_hit(_expand_home(p), passed, guard, seen):
            return True, messages
    return False, messages


def _in_text(text: str, root: str) -> bool:
    return root in text


def text_names_floor(text: str, cwd: str, guard: Guard = FLOOR, plain_here: bool = False) -> bool:
    """True when a shell line names a path the guard covers, as typed or
    after the warden places each of its words, or runs from inside one. The
    guard's text rule meets the whole line, less one copy of each git
    message value. An MCP tool's argument is not a shell line: see
    ``_data_names_floor``."""
    from opendaisugi.shell_decompose import read_line

    guard = _fixed(guard)
    rebinds = _line_rebinds_home(read_line(text))
    if rebinds:
        for r in guard.roots():
            if str(r) in text:
                return True
        if cwd and path_in_floor(".", cwd, guard):
            return True
        hit, messages = _shell_hit(text, cwd, guard, plain_here, check_text=_in_text)
        if hit:
            return True
        return guard.text(_without_messages(text, messages))
    expanded = _expand_home(text)
    for r in guard.roots():
        if str(r) in expanded:
            return True
    if cwd and path_in_floor(".", cwd, guard):
        return True
    hit, messages = _shell_hit(text, cwd, guard, plain_here)
    if hit:
        return True
    return guard.text(_without_messages(expanded, [_expand_home(m) for m in messages]))


# What parts one string of an MCP argument into the words that may be paths.
_DATA_BREAKS = re.compile(r"[\s'\"`,;()\[\]{}<>|&=]+")


def _data_names_floor(value: str, cwd: str, guard: Guard) -> bool:
    """True when one string of an MCP tool's arguments names a path the guard
    covers. The string is data, not a shell line: no command is read in it
    and no cd is followed. It names a guarded path when the whole of it,
    placed from the call's cwd, is one; when it holds a guarded root as
    typed; or when one of its words is an absolute path, in any spelling,
    that lands on one. A relative word inside a longer string is left
    alone: it is a word of the text, and nothing says where it would be
    placed. So a task that says coppice is not the floor's config, and
    the path coppice/coppice.toml from ~/.config is."""
    guard = _fixed(guard)
    if path_in_floor(value, cwd or "/", guard):
        return True
    expanded = _expand_home(value)
    if any(str(r) in expanded for r in guard.roots()):
        return True
    return any(
        os.path.isabs(os.path.expanduser(word)) and path_in_floor(word, "/", guard)
        for word in _DATA_BREAKS.split(expanded)
        if word
    )


def _strings(value: Any, depth: int = 0) -> list[str]:
    if depth > 8:
        return []
    if isinstance(value, str):
        return [value]
    if isinstance(value, dict):
        return [s for v in value.values() for s in _strings(v, depth + 1)]
    if isinstance(value, (list, tuple)):
        return [s for v in value for s in _strings(v, depth + 1)]
    return []


def _hit(payload: dict[str, Any], record: dict[str, Any] | None, guard: Guard) -> bool:
    """True when a tool call writes to, or names, a path the guard covers.
    An MCP call that runs from inside one counts too. A file read is not a
    hit here: the pane rule guards the secrets. Any error counts as a hit,
    so a broken check denies."""
    try:
        if record is None:
            return False
        cwd = str(payload.get("cwd") or "")
        step = record.get("step_type")
        if step == "file_write":
            return path_in_floor(str(record.get("path") or ""), cwd, guard)
        if step == "shell":
            return text_names_floor(str(record.get("command") or ""), cwd, guard)
        if step == "mcp":
            if cwd and path_in_floor(".", cwd, guard):
                return True
            return any(_data_names_floor(v, cwd, guard) for v in _strings(record.get("arguments")))
        return False
    except Exception:  # noqa: BLE001 - fail closed
        return True


def floor_config_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a tool call writes to, or names, the floor's own config.
    Any error counts as a hit, so a broken check denies."""
    return _hit(payload, record, FLOOR)


def _plain_cd_names(command: str) -> list[str]:
    """Each cd or pushd target in a shell line that bash may look up in
    CDPATH: one literal word, relative, not an option, and not starting
    with . or .. (O33). Each once, in order."""
    from opendaisugi.shell_decompose import decompose_command

    dec = decompose_command(command)
    if not dec.ok:
        return []
    out: list[str] = []
    for text in dec.commands:
        try:
            tokens = shlex.split(text)
        except ValueError:
            continue
        if len(tokens) != 2 or tokens[0] not in ("cd", "pushd"):
            continue
        t = tokens[1]
        if not t or t.startswith(("-", "~", "/")) or re.search(r"[$`*?\[{\\]", t):
            continue
        if t.split("/")[0] in (".", "..") or t in out:
            continue
        out.append(t)
    return out


def plain_cd_refusal(
    refusal: str,
    payload: dict[str, Any],
    record: dict[str, Any] | None,
    reaches_plain: Callable[[str, str], bool],
) -> str:
    """refusal, with the fix named when a cd to a plain name caused it: the
    rule passes the line when each such cd is read as ``cd ./name``, which
    bash never looks up in CDPATH (board ruling A, 14 Nov).
    reaches_plain(command, cwd) is the rule's own check with plain_here set.
    Any error leaves refusal as it is."""
    try:
        if not record or record.get("step_type") != "shell":
            return refusal
        command = str(record.get("command") or "")
        names = _plain_cd_names(command)
        if not names:
            return refusal
        # A CDPATH the warden reads, or one the line names, is the line's
        # own: the warden may have placed the cd, so the hint would be false.
        look = cd_lookup(command)
        if look.cdpath or look.unknown:
            return refusal
        if reaches_plain(command, str(payload.get("cwd") or "")):
            return refusal
        cds = ", ".join(f"cd ./{n}" for n in names)
        return (
            f"{refusal} If you meant the folder here, write {cds}: "
            "bash may look a plain name up in CDPATH, so the warden cannot place it."
        )
    except Exception:  # noqa: BLE001 - the plain refusal stands
        return refusal


def floor_refusal(
    payload: dict[str, Any], record: dict[str, Any] | None, base: str = REFUSAL
) -> str:
    """base (REFUSAL, or the reason a policy rule gives), with the ./ fix
    named when a plain-name cd caused it."""
    return plain_cd_refusal(
        base,
        payload,
        record,
        lambda command, cwd: text_names_floor(command, cwd, FLOOR, plain_here=True),
    )


def daisugi_config_roots(root: Path | None) -> list[Path]:
    """daisugi's config files the warden reads: config.yaml beside the warden
    root in force, and the default one, each as written and as resolved."""
    from opendaisugi.warden import _warden_root

    return _spellings(
        [
            _warden_root(root).parent / "config.yaml",
            *[d / "config.yaml" for d in guarded_data_dirs()],
        ]
    )


def _names_config(parts: tuple[str, ...], roots: Callable[[], list[Path]]) -> bool:
    """True when a relative word's parts hold a config file's directory
    name followed by config.yaml, such as .opendaisugi/config.yaml. A bare
    config.yaml is too common a name to deny after every cd."""
    dirs = {r.parent.name for r in roots()}
    return any(a in dirs and b == "config.yaml" for a, b in zip(parts, parts[1:], strict=False))


def daisugi_config_hit(
    payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None = None
) -> bool:
    """True when a tool call writes to, or names, daisugi's own config.yaml.
    Any error counts as a hit, so a broken check denies."""

    def roots() -> list[Path]:
        return daisugi_config_roots(root)

    return _hit(payload, record, Guard(roots, part=lambda parts: _names_config(parts, roots)))


def shell_start_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a tool call writes to, or names, a shell's start file or
    the shell snapshots (O31). Any error counts as a hit."""
    return _hit(payload, record, SHELL_START)


def opencode_plugin_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a tool call writes to, or names, a path OpenCode loads code
    from, the warden plugin's directory among them. Any error counts as a
    hit."""
    return _hit(payload, record, OPENCODE)
