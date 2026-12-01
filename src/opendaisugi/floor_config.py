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

import contextvars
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
HOME_OPAQUE_REFUSAL = (
    "this line may set HOME where the warden cannot follow it, and uses ~ or $HOME "
    "after that, so the warden cannot tell which paths it touches. Write the paths out."
)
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
    if _placed_plain(word, heres, guard, seen):
        return True
    # A spelling the shell rewrites before the program sees it (security review
    # review, 1 Dec 2026): $'...' escapes, a brace list, a glob. The word
    # as typed never names the guarded path; the words bash makes may.
    if any(c in _ANSI_C_WORD.sub("", word) for c in " \t\n'\""):
        # A space or a quote mark left in the word, outside a $'...', means
        # it was quoted, and bash expands no brace or glob in quotes.
        return False
    for sp in _word_spellings(word):
        if _has_glob(sp):
            if _glob_hit(sp, heres, guard):
                return True
        elif sp != word and _placed_plain(sp, heres, guard, seen):
            return True
    return False


def _placed_plain(
    word: str, heres: list[str | None], guard: Guard, seen: dict[tuple[str, str | None], bool]
) -> bool:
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


_ANSI_SIMPLE = {
    "a": "\a",
    "b": "\b",
    "e": "\x1b",
    "E": "\x1b",
    "f": "\f",
    "n": "\n",
    "r": "\r",
    "t": "\t",
    "v": "\v",
    "\\": "\\",
    "'": "'",
    '"': '"',
    "?": "?",
}
_HEX = "0123456789abcdefABCDEF"


def _ansi_c(body: str) -> str:
    """The text bash makes of the inside of a $'...' word."""
    out: list[str] = []
    i, n = 0, len(body)
    while i < n:
        c = body[i]
        if c != "\\" or i + 1 == n:
            out.append(c)
            i += 1
            continue
        e = body[i + 1]
        if e in _ANSI_SIMPLE:
            out.append(_ANSI_SIMPLE[e])
            i += 2
            continue
        if e in "01234567":
            j = i + 1
            while j < n and j < i + 4 and body[j] in "01234567":
                j += 1
            out.append(chr(int(body[i + 1 : j], 8) & 0xFF))
            i = j
            continue
        width = {"x": 2, "u": 4, "U": 8}.get(e, 0)
        if width:
            j = i + 2
            while j < n and j < i + 2 + width and body[j] in _HEX:
                j += 1
            if j > i + 2:
                v = int(body[i + 2 : j], 16)
                out.append(chr(v) if v <= 0x10FFFF and not 0xD800 <= v <= 0xDFFF else "?")
                i = j
                continue
        out.append(c)
        out.append(e)
        i += 2
    return "".join(out)


_ANSI_C_WORD = re.compile(r"\$'(?:[^'\\]|\\.)*'?")
_BRACE_LIST = re.compile(r"\{[^{}]*(?:,|\.\.)[^{}]*\}")


def _ansi_words(word: str) -> str:
    """The word with each $'...' replaced by the text bash makes of it."""
    return _ANSI_C_WORD.sub(lambda m: _ansi_c(m.group(0)[2:].removesuffix("'")), word)


def _brace_glob(word: str) -> str:
    """The word with each {...} that holds a comma or .. made a *: the
    spelling past what the warden expands one by one."""
    return _BRACE_LIST.sub("*", word)


def _word_spellings(word: str) -> list[str]:
    """The words bash makes of one word: each brace list expanded (the
    search rule's own expander), then each $'...' decoded. Past what the
    expander takes, each brace list is read as a glob."""
    from opendaisugi.search_rule import _brace_expand

    out: list[str] = []
    if not _brace_expand(word, out):
        out = [_brace_glob(word)]
    return [_ansi_words(w) for w in out]


def _has_glob(word: str) -> bool:
    return any(c in word for c in "*?[")


# What may turn dotglob on or ignore names (GLOBIGNORE turns it on), or
# source a file that may: then a * matches a dot-name too.
_DOT_OPTS = re.compile(
    r"\bshopt\b|\bGLOBIGNORE\b|\bBASHOPTS\b|\bSHELLOPTS\b|\bBASH_ENV\b|\bENV\b"
    r"|\bsource\b|(?:^|[;&|(\s])\.\s"
)
_DOT_NAMES = frozenset({"GLOBIGNORE", "BASHOPTS", "SHELLOPTS", "BASH_ENV", "ENV"})
_DOTS_MATCH: contextvars.ContextVar[bool] = contextvars.ContextVar("dots_match", default=False)


def _dots_may_match(command: str) -> bool:
    """Whether the line may turn dotglob on: its text names shopt or one
    of the variables (_DOT_OPTS), or a variable it writes is one of them
    once bash removes the quotes, or is a name the warden cannot read (a
    run-time name, a nameref, eval, trap, an unreadable head)."""
    from opendaisugi.shell_decompose import read_line

    if _DOT_OPTS.search(command):
        return True
    for _, name, _, _ in _declared_names(command):
        if name is None or name in _DOT_NAMES:
            return True
    line = read_line(command)
    if not line.ok:
        return False
    for cmd in line.commands:
        if cmd.head is None:
            return True
        base = cmd.head.rsplit("/", 1)[-1]
        if base in _RUNS_TEXT:
            return True
        if base == "printf" or base in _NAMES_A_VAR:
            for w in cmd.words:
                if not w.literal or w.text.removeprefix("-v") in _DOT_NAMES:
                    return True
    return False


def _glob_part_hits(name: str, pat: str) -> bool:
    """One root part against one glob part, as bash matches with dotglob
    off: a name with a leading dot matches only a part that starts with a
    dot (search_rule._match_part for the rest), unless the line may turn
    dotglob on (_DOT_OPTS)."""
    from opendaisugi.search_rule import _match_part

    if name.startswith(".") and not pat.startswith(".") and not _DOTS_MATCH.get():
        return False
    return _match_part(pat, name)


def _glob_hit(pat: str, heres: list[str | None], guard: Guard) -> bool:
    """Whether a glob may name a guarded root or a path under it, from any
    known cwd: it has at least the root's parts, and each matches the
    root's (_glob_part_hits). From an unknown cwd a relative glob is left
    to its tier."""
    word = os.path.expanduser(_expand_home(pat))
    places: list[str | None] = ["/"] if os.path.isabs(word) else heres
    for here in places:
        if not here:
            continue
        parts = os.path.normpath(os.path.join(here, word)).split("/")[1:]
        for r in guard.roots():
            rparts = os.path.normpath(str(r)).split("/")[1:]
            if len(parts) < len(rparts):
                continue
            if all(_glob_part_hits(a, b) for a, b in zip(rparts, parts, strict=False)):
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


# A HOME the reader cannot follow (the security review, 1 Dec 2026). The rules
# read ~ and $HOME through a literal HOME binding, but bash can set HOME in
# ways the reader does not see: a literal HOME, then `printf -v HOME` back
# to the real home, then `rm -rf` of the warden's own folder through ~,
# passed four guarded-path rules. A line that may write HOME so, and uses ~
# or $HOME after it, names every guarded path as far as the rules can
# prove: it is a hit. Go: homeOpaque in rules.go.
_HOME_USE = re.compile(r"(?:^|[\s=:;|&(<>'\"`])~|\$\{?HOME\b")
_HOME_WRITE_TEXT = re.compile(r"\$\{HOME:?=|\bHOME\+=|\b(?:for|select)\s+HOME\b|\(\([^)]*\bHOME\b")
_HOME_NAME = re.compile(r"\bHOME\b")
# What can change HOME, or run text the warden never reads, before a ~:
# a startup file a child shell sources, an alias, a function.
_HOME_SETUP = re.compile(
    r"\b(?:BASH_ENV|ENV|BASHOPTS|SHELLOPTS)\b|\balias\b|\bexpand_aliases\b"
    r"|\bfunction\s+[\w.:-]+|[\w.:-]+\s*\(\s*\)\s*[{(]"
)
_RUNS_TEXT = frozenset({"eval", "trap"})
_RUNS_FILE = frozenset({"source", "."})
_NAMES_A_VAR = frozenset({"read", "mapfile", "readarray", "getopts", "let"})
_DECLARE_STMT = re.compile(r"\b(?:declare|typeset|local|export|readonly)\b([^;&|\n]*)")
_HOME_DEPTH = 2


def _home_writer(cmd: Any) -> str | None:
    """How a simple command may write HOME where the reader cannot see it:
    "own" when it runs text of its own (so a ~ in its words counts), "after"
    when it sets a variable the reader cannot name, None when it cannot."""
    words = list(cmd.words)
    head = cmd.head
    while head is not None and head.rsplit("/", 1)[-1] in ("builtin", "command") and words:
        if not words[0].literal:
            return "own"
        head, words = words[0].text, words[1:]
    if head is None:
        return "own"
    base = head.rsplit("/", 1)[-1]
    if any(k == "HOME" and v is None for k, v in cmd.assigns):
        return "after"
    if base in _RUNS_TEXT:
        return "own"
    if base in _RUNS_FILE:
        return "after"
    if base == "printf":
        for i, w in enumerate(words):
            if w.text == "-v" and i + 1 < len(words):
                name, text = words[i + 1], words[i + 1].text
            elif w.text.startswith("-v") and len(w.text) > 2:
                name, text = w, w.text[2:]
            else:
                continue
            if not name.literal or text == "HOME":
                return "after"
        return None
    if base in _NAMES_A_VAR:
        if any(not w.literal or _HOME_NAME.search(w.text) for w in words):
            return "after"
        return None
    return None


def _bash_dequote(word: str) -> str | None:
    """The text bash makes of a word by quote removal: '...' as it is,
    "..." with its backslash escapes, $'...' decoded, a backslash outside
    quotes escaping the next character. None when the word holds an
    expansion ($ or ` that is not quoted away) or an unclosed quote: the
    name is known only at run time (the security recheck, 1 Dec 2026)."""
    out: list[str] = []
    i, n = 0, len(word)
    while i < n:
        c = word[i]
        if c == "\\":
            if i + 1 < n:
                out.append(word[i + 1])
            i += 2
        elif c == "'":
            j = word.find("'", i + 1)
            if j < 0:
                return None
            out.append(word[i + 1 : j])
            i = j + 1
        elif c == "$" and word.startswith("$'", i):
            m = _ANSI_C_WORD.match(word, i)
            if m is None or not m.group(0).endswith("'") or len(m.group(0)) < 3:
                return None
            out.append(_ansi_c(m.group(0)[2:-1]))
            i = m.end()
        elif c == '"':
            j = i + 1
            while j < n and word[j] != '"':
                if word[j] in "$`":
                    return None
                if word[j] == "\\" and j + 1 < n and word[j + 1] in '"\\$`':
                    out.append(word[j + 1])
                    j += 2
                    continue
                out.append(word[j])
                j += 1
            if j >= n:
                return None
            i = j + 1
        elif c in "$`":
            return None
        else:
            out.append(c)
            i += 1
    return "".join(out)


def _declared_names(command: str) -> list[tuple[int, str | None, str, str]]:
    """Each name a declare, typeset, local, export or readonly statement
    writes, with where its statement ends: (end, the name bash makes of it
    or None, the name as typed, the value as typed). A nameref flag (-n)
    gives one entry with no name: the write's target is known only at run
    time. The parser reads these as declarations, not commands, so they are
    found in the text."""
    out: list[tuple[int, str | None, str, str]] = []
    for m in _DECLARE_STMT.finditer(command):
        for tok in m.group(1).split():
            if tok[:1] in ("-", "+"):
                if "n" in tok[1:]:
                    out.append((m.end(), None, tok, ""))
                continue
            raw, _, value = tok.partition("=")
            out.append((m.end(), _bash_dequote(raw), raw, value))
    return out


def _declares_home_after(command: str) -> int | None:
    """Where the first declaration the reader cannot follow ends: a nameref,
    a name bash makes only at run time, a name that is HOME only once bash
    removes its quotes (HO''ME, HOM\\E), or HOME= with a run-time value."""
    for end, name, raw, value in _declared_names(command):
        if name is None:
            return end
        if name == "HOME" and (raw != "HOME" or value[:1] in ("$", '"', "`", "'")):
            return end
    return None


def _ident(c: str) -> bool:
    return c == "_" or ("a" <= c <= "z") or ("A" <= c <= "Z") or ("0" <= c <= "9")


def _untrusted_home_text(command: str, line: Any) -> bool:
    """True when HOME is in the text other than as a use ($HOME, ${HOME})
    or a HOME= binding the reader itself binds (a top-level assignment, a
    prefix, env HOME=), or a binding's value starts with ~ (~+ and ~- are
    the cwds). The bindings the reader keeps are counted: one more HOME=
    in the text than that (in a function, an if, a payload) is untrusted.
    Security review ruling, 1 Dec 2026: list what is trusted, not the writers."""
    trusted = sum(1 for k, v in line.assigns if k == "HOME" and v is not None)
    for cmd in line.commands:
        trusted += sum(1 for k, v in cmd.assigns if k == "HOME" and v is not None)
        if cmd.head is not None and cmd.head.rsplit("/", 1)[-1] == "env":
            trusted += sum(1 for w in cmd.words if w.literal and w.text.startswith("HOME="))
    seen = 0
    i = command.find("HOME")
    while i >= 0:
        before = command[i - 1] if i > 0 else ""
        after = command[i + 4 : i + 5]
        if (before and _ident(before)) or (after and _ident(after)):
            pass
        elif before == "$" or command[max(0, i - 2) : i] == "${":
            pass
        elif after == "=":
            if command[i + 5 : i + 6] == "~":
                return True
            seen += 1
        else:
            return True
        i = command.find("HOME", i + 1)
    return seen > trusted


def home_opaque(command: str, depth: int = 0) -> bool:
    """True when a shell line may set HOME where the reader cannot follow it,
    and uses ~ or $HOME after that. The guarded-path rules count it a hit."""
    from opendaisugi.owner_rule import payloads, runs_its_words
    from opendaisugi.shell_decompose import read_line

    if not _HOME_USE.search(command):
        return False
    if _HOME_WRITE_TEXT.search(command) or _HOME_SETUP.search(command):
        return True
    end = _declares_home_after(command)
    if end is not None and _HOME_USE.search(command[end:]):
        return True
    line = read_line(command)
    if not line.ok:
        return False
    if any(k == "HOME" and v is None for k, v in line.assigns):
        return True
    if _untrusted_home_text(command, line):
        return True
    for cmd in line.commands:
        how = _home_writer(cmd)
        if how is not None:
            at = command.find(cmd.text)
            if at < 0:
                start = 0
            elif how == "own":
                start = at
            else:
                start = at + len(cmd.text)
            if _HOME_USE.search(command[start:]):
                return True
        if (
            depth < _HOME_DEPTH
            and cmd.head is not None
            and runs_its_words(cmd.head)
            and all(w.literal for w in cmd.words)
        ):
            for sub in payloads(cmd.argv) or []:
                if home_opaque(sub, depth + 1):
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
    token = _DOTS_MATCH.set(_dots_may_match(command))
    try:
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
    finally:
        _DOTS_MATCH.reset(token)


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


def _write_spellings(word: str, cwd: str) -> list[str]:
    """Where a write path lands from one cwd: as typed, joined to the cwd,
    and resolved. A relative path from no cwd lands nowhere the warden can
    place (see _names_above_part)."""
    w = os.path.expanduser(_expand_home(word))
    out: list[str] = []
    if os.path.isabs(w):
        out.append(os.path.normpath(w))
    elif cwd:
        out.append(os.path.normpath(os.path.join(cwd, w)))
    else:
        return out
    resolved = _resolve(_expand_home(word), cwd or "/")
    if resolved is not None and resolved not in out:
        out.append(resolved)
    return out


def _above_root(path: str, guard: Guard) -> bool:
    """True when a guarded root lies strictly under path."""
    top = path.rstrip("/") + "/"
    return any(os.path.normpath(str(r)).startswith(top) for r in guard.roots())


def _names_above_part(word: str, guard: Guard) -> bool:
    """From a cwd the warden cannot place: True when a relative write's
    parts are a run of folders on a guarded root's path, above the root
    (.config, for the floor's config)."""
    rel = os.path.normpath(os.path.expanduser(_expand_home(word)))
    if os.path.isabs(rel) or rel in (".", ".."):
        return False
    mid = "/" + rel.strip("/") + "/"
    return any(mid in os.path.normpath(str(r)) for r in guard.roots())


def _write_above(word: str, heres: list[str | None], guard: Guard) -> bool:
    """True when a write path lies above a guarded root from any cwd."""
    for here in heres:
        if here is None:
            if _names_above_part(word, guard):
                return True
        elif any(_above_root(p, guard) for p in _write_spellings(word, here)):
            return True
    return False


def _glob_above(pat: str, cwd: str, guard: Guard) -> bool:
    """True when a glob may name a folder above a guarded root: it has fewer
    parts than the root, and each it has matches the root's."""
    word = os.path.expanduser(_expand_home(pat))
    if not os.path.isabs(word):
        if not cwd:
            return False
        word = os.path.join(cwd, word)
    parts = os.path.normpath(word).split("/")[1:]
    for r in guard.roots():
        rparts = os.path.normpath(str(r)).split("/")[1:]
        if len(parts) >= len(rparts):
            continue
        if all(_glob_part_hits(a, b) for a, b in zip(rparts, parts, strict=False)):
            return True
    return False


# Commands known only to read, whose words above a guarded root are no
# write (security review round four b: an allowlist of readers in place of a list
# of writers). find reads unless it deletes or runs a command.
_READERS = frozenset(
    {
        "ls", "cat", "stat", "du", "tree", "test", "[", "echo", "printf", "cd", "pushd",
        "popd", "grep", "egrep", "fgrep", "rg", "which", "type", "file", "wc", "head",
        "tail", "realpath", "readlink", "basename", "dirname", "pwd", "df", "find",
    }
)  # fmt: skip
_SEARCHERS = frozenset({"rg", "ag", "ack", "rgrep", "ugrep", "ug", "zgrep"})
_GIT_READS = frozenset(
    {"grep", "log", "status", "show", "diff", "blame", "ls-files", "rev-parse", "branch",
     "describe", "cat-file", "ls-tree"}
)  # fmt: skip
_FIND_RUNS = ("-exec", "-execdir")
_FIND_ASKS = ("-ok", "-okdir")
# Options with which a reader runs a program (Ruling, 1 Dec 2026:
# a reader counts only when plain).
_RUNS_A_PROGRAM = {
    "rg": ("--pre", "--pre-glob"),
    "git": ("-c", "--config-env", "--exec-path"),
}
# Programs that run the rest of their words as a command, after options of
# their own (and env's NAME=value words, timeout's duration).
_WRAPPERS = frozenset({"env", "timeout", "nice", "nohup", "setsid", "stdbuf", "ionice", "time"})
_WRAPPER_VALUES = frozenset({"-u", "--unset", "-C", "--chdir", "-S", "--split-string",
                             "-s", "--signal", "-k", "--kill-after", "-n", "-c", "-p",
                             "-i", "-o", "-e"})  # fmt: skip


def _effective(base: str, ws: list[str]) -> tuple[str, list[str]]:
    """The command a wrapper runs, and its words: env, timeout, nice,
    nohup, setsid, stdbuf, ionice and time read through."""
    while base in _WRAPPERS:
        i = 0
        while i < len(ws) and (ws[i].startswith("-") or (base == "env" and "=" in ws[i])):
            i += 2 if ws[i] in _WRAPPER_VALUES else 1
        if base == "timeout" and i < len(ws):
            i += 1
        if i >= len(ws):
            return base, []
        base, ws = ws[i].rsplit("/", 1)[-1], ws[i + 1 :]
    return base, ws


# A GIT_ variable set on a line: git reads its config, and the commands
# that config runs, from GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT and the
# like (security review final round, 1 Dec 2026).
_GIT_ENV = re.compile(r"(^|[\s;&|(])GIT_[A-Z0-9_]*=")


_PIECE_DEPTH = 3


def _split_line(text: str) -> list[str]:
    """The words of a line as shlex reads them, else the word reading."""
    try:
        return shlex.split(text)
    except ValueError:
        from opendaisugi.owner_rule import words

        return words(text)


def _line_pieces(text: str, depth: int = 0) -> list[str]:
    """Every piece of a line that may name a path: its words, the value of
    each NAME=value word, and the same of a value that holds a line, a few
    levels down (a quoted GIT_CONFIG_PARAMETERS value holds name=command)."""
    out: list[str] = []
    for raw in _split_line(text):
        # A ; & | or ) a word ends on is the shell's, not the path's.
        piece = raw.rstrip(";&|)")
        for p in (piece, piece.split("=", 1)[1] if "=" in piece else ""):
            if not p:
                continue
            if not p.startswith("-"):
                out.append(p)
            if depth < _PIECE_DEPTH and any(c.isspace() for c in p):
                out.extend(_line_pieces(p, depth + 1))
    return out


def _readers_trusted(text: str) -> bool:
    """False when the line may change what a reader's name runs: hash or
    enable, or a PATH set on it."""
    from opendaisugi.owner_rule import words

    ws = words(text)
    return not any(w in ("hash", "enable") or w.startswith("PATH=") for w in ws)


def _reads_only(base: str, ws: list[str], text: str = "") -> bool:
    """True when a command only reads, in a plain form: a known reader or
    search program, a git subcommand that reads, and a find that neither
    deletes, asks, nor runs anything but a reader. Read through wrappers.
    rg with --pre, git with -c, --config-env, --exec-path or a GIT_
    variable set on the line, and rg with RIPGREP_CONFIG_PATH set, run a
    program, so they are no readers."""
    base, ws = _effective(base, ws)
    for opt in _RUNS_A_PROGRAM.get(base, ()):
        if any(w == opt or w.startswith(opt + "=") for w in ws):
            return False
    if base == "git" and _GIT_ENV.search(text):
        return False
    if base == "rg" and "RIPGREP_CONFIG_PATH=" in text:
        return False
    if base in _SEARCHERS:
        return True
    if base == "git":
        i = 0
        while i < len(ws) and ws[i].startswith("-"):
            i += 2 if ws[i] in ("-C", "-c", "--git-dir", "--work-tree") else 1
        return i < len(ws) and ws[i] in _GIT_READS
    if base not in _READERS:
        return False
    if base == "find":
        for i, w in enumerate(ws):
            if w == "-delete" or w in _FIND_ASKS:
                return False
            if w in _FIND_RUNS:
                nxt = ws[i + 1].rsplit("/", 1)[-1] if i + 1 < len(ws) else ""
                if nxt not in _READERS and nxt not in _SEARCHERS:
                    return False
    return True


def _word_targets(text: str) -> list[str]:
    """The paths one word may name: the word, an option's value (--opt=V,
    -oV), and the words of a word that holds a line (script -c 'rm ...')."""
    out: list[str] = []
    if text.startswith("-"):
        if "=" in text:
            out.append(text.split("=", 1)[1])
        elif not text.startswith("--") and len(text) > 2:
            out.append(text[2:])
    else:
        out.append(text)
    if any(c.isspace() for c in text):
        try:
            inner = shlex.split(text)
        except ValueError:
            from opendaisugi.owner_rule import words

            inner = words(text)
        out.extend(w for w in inner if not w.startswith("-"))
    return out


# Programs that only pass the rest of their words on as a command.
_PASS_ON = frozenset({"command", "builtin", "exec"})
_XARGS_WRITERS = frozenset({"rm", "mv", "rsync", "find", "unlink", "rmdir", "trash-put", "gio"})


def _unwrapped(cmd: Any) -> tuple[str | None, list[Any]]:
    """A simple command's head and words, read through command, builtin and
    exec (and their options). None when the head is not literal."""
    head, words = cmd.head, list(cmd.words)
    while head is not None and head.rsplit("/", 1)[-1] in _PASS_ON:
        while words and words[0].literal and words[0].text.startswith("-"):
            words = words[1:]
        if not words or not words[0].literal:
            return None, []
        head, words = words[0].text, words[1:]
    return head, words


def _more_writes(base: str, ws: list[str]) -> list[str]:
    """The folders a command deletes or writes over that write_paths does
    not name: rsync's destination with any --del* option, the operands of
    gio trash, trash-put and trash, unzip's -d folder, and a tar extract's
    -C or --directory folder wherever it stands."""
    opnds = [w for w in ws if not w.startswith("-")]
    if base == "rsync":
        return opnds[-1:] if any(w.startswith("--del") for w in ws) else []
    if base == "gio":
        return opnds[1:] if opnds[:1] == ["trash"] else []
    if base in ("trash-put", "trash"):
        return opnds
    out: list[str] = []
    if base == "unzip":
        for i, w in enumerate(ws):
            if w == "-d" and i + 1 < len(ws):
                out.append(ws[i + 1])
            elif w.startswith("-d") and len(w) > 2:
                out.append(w[2:])
        # With no -d, unzip extracts into the cwd.
        return out or ["."]
    if base == "cpio":
        # cpio -i extracts into the cwd.
        return (
            ["."]
            if any(
                w.startswith("-") and not w.startswith("--") and "i" in w[1:] or w == "--extract"
                for w in ws
            )
            else []
        )
    if base in ("7z", "7za", "7zz"):
        if opnds[:1] not in (["x"], ["e"]):
            return []
        out = [w[2:] for w in ws if w.startswith("-o") and len(w) > 2]
        return out or ["."]
    if base in ("tar", "bsdtar"):
        extract = any(
            w in ("--extract", "--get")
            or (w.startswith("-") and not w.startswith("--") and "x" in w[1:])
            for w in ws
        ) or (bool(ws) and not ws[0].startswith("-") and "x" in ws[0])
        if not extract:
            return []
        for i, w in enumerate(ws):
            if w in ("-C", "--directory") and i + 1 < len(ws):
                out.append(ws[i + 1])
            elif w.startswith("--directory="):
                out.append(w.split("=", 1)[1])
            elif w.startswith("-C") and len(w) > 2:
                out.append(w[2:])
        # With no -C, a tar extract writes into the cwd.
        return out or ["."]
    return out


_ABOVE_DEPTH = 2
_SHELLS = frozenset({"sh", "bash", "zsh", "dash", "ksh", "mksh", "fish"})


def _writes_above(command: str, cwd: str, guard: Guard, depth: int = 0) -> bool:
    """True when a shell line deletes, moves or overwrites a folder that
    holds a guarded root (security review item 4, 1 Dec 2026): rm -r, mv, find
    -delete or rsync --delete of a parent, plain or by a glob or brace.
    The writes are write_paths', placed as the state rule places them; a
    glob or brace operand of rm, mv, cp, rsync or find is read as bash
    spells it."""
    from opendaisugi.owner_rule import payloads
    from opendaisugi.shell_decompose import dataless, read_line
    from opendaisugi.write_paths import step_write_paths

    text = dataless(command)
    line = read_line(text)
    if not line.ok:
        return False
    # Every cwd the line passes through, as the floor walk follows a cd.
    heres: list[str | None] = [cwd or None]
    passed: list[str | None] = list(heres)
    look = cd_lookup(text)
    for cmd in line.commands:
        heres = next_cwds(
            [_expand_home(t) for t in cmd.argv], heres, keep=not line.and_chain, look=look
        )
        for h in heres:
            if h not in passed:
                passed.append(h if len(passed) < _MAX_CWDS else None)
    # Each simple command's own writes: a cd before a relative write makes
    # the whole line's unknown, but each command still says what it writes.
    # Its text is read with ~ and $HOME spelled out, through command,
    # builtin and exec, and with the writers write_paths does not know.
    xargs_writes = False
    for cmd in line.commands:
        head, words = _unwrapped(cmd)
        if head is None:
            continue
        base = head.rsplit("/", 1)[-1]
        typed = [head, *(w.text if not w.literal else shlex.quote(w.text) for w in words)]
        ctext = _expand_home(" ".join(typed))
        for w in step_write_paths({"type": "shell", "command": ctext}) or []:
            if _write_above(w, passed, guard):
                return True
        plain = [_expand_home(w.text) for w in words]
        for w in _more_writes(base, plain):
            if _write_above(w, passed, guard):
                return True
        if base == "xargs" and any(w.rsplit("/", 1)[-1] in _XARGS_WRITERS for w in plain):
            xargs_writes = True
    # xargs takes a writer's operands from its input, which an earlier
    # command of the line may name: any word above a guarded root is a hit.
    if xargs_writes:
        for cmd in line.commands:
            for w in cmd.words:
                word = _expand_home(w.text)
                if word and not word.startswith("-") and _write_above(word, passed, guard):
                    return True
    # Every word of a command that does not only read, as the rule for the
    # root reads every word: one that lies strictly above a guarded root,
    # plain, by $HOME, by a glob or brace, as an option's value or inside a
    # line a word holds, is a hit (security review round four b). A git message is
    # not a path.
    token = _DOTS_MATCH.set(_dots_may_match(text))
    trusted = _readers_trusted(text)
    try:
        for cmd in line.commands:
            head, words = _unwrapped(cmd)
            if head is None:
                words = list(cmd.words)
            else:
                if trusted and _reads_only(head.rsplit("/", 1)[-1], [w.text for w in words], text):
                    continue
                # A shell's payload is a line of its own, read the same way.
                # Under find, xargs and the like the operands stay with the
                # command, so its words are read whole.
                shell, rest = _effective(head.rsplit("/", 1)[-1], [w.text for w in words])
                if depth < _ABOVE_DEPTH and shell in _SHELLS and all(w.literal for w in words):
                    inner = payloads([shell, *rest])
                    if inner is not None:
                        if any(_writes_above(sub, cwd, guard, depth + 1) for sub in inner):
                            return True
                        continue
            skip = _git_message_values(cmd.argv)
            for w in words:
                if w.text in skip:
                    continue
                for t in _word_targets(w.text):
                    for sp in _word_spellings(t):
                        e = _expand_home(sp)
                        if _has_glob(e):
                            if any(_glob_above(e, h or "", guard) for h in passed):
                                return True
                        elif _write_above(e, passed, guard):
                            return True
        # git runs what a GIT_ variable on the line configures, and the
        # path sits in the variable's value, not in git's words: on a line
        # that sets one and runs git, every piece of the line is read.
        if _GIT_ENV.search(text) and any(
            _effective(c.head.rsplit("/", 1)[-1], [w.text for w in c.words])[0] == "git"
            for c in line.commands
            if c.head is not None
        ):
            for piece in _line_pieces(text):
                if _write_above(_expand_home(piece), passed, guard):
                    return True
    finally:
        _DOTS_MATCH.reset(token)
    return False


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
            command = str(record.get("command") or "")
            return text_names_floor(command, cwd, guard) or _writes_above(command, cwd, guard)
        if step == "mcp":
            if cwd and path_in_floor(".", cwd, guard):
                return True
            return any(_data_names_floor(v, cwd, guard) for v in _strings(record.get("arguments")))
        return False
    except Exception:  # noqa: BLE001 - fail closed
        return True


def home_opaque_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a shell call may set HOME where the warden cannot follow
    it and uses ~ or $HOME after that (home_opaque). It is an invariant:
    every guarded path is named through ~ or $HOME. Any error is a hit."""
    try:
        if record is None or record.get("step_type") != "shell":
            return False
        return home_opaque(str(record.get("command") or ""))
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
