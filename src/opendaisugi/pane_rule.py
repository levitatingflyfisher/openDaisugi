"""The warden's rule that no agent answers an ask.

An agent can propose. Only the operator can allow. A pane's agent could try
to allow in three ways: run ``coppice agent allow``, write the answer file
the warden reads under ``asks/`` or ``answers/`` in the warden directory, or
take the phone's bearer token and call the phone's answer route. This
module finds all three in a tool call. The warden denies such a call before
any envelope check, in every mode.

A wire call of ``agent.set_mode`` counts as an allow: it lowers an agent
from enforcing to watching, which only the operator may do (F11-R-11).

``coppice agent deny`` is not an allow and passes here. A task steward
denies the asks it holds that way, and coppice-server lets a pane deny
only an ask it holds now. The server knows a pane only by the caller's
process tree and session, so a deny that leaves both reads as the
operator's and could refuse any ask. So a line that sends a deny, in the
CLI or the wire form, is refused when it also names another server or
socket (``--remote``, ``--socket``, ``XDG_RUNTIME_DIR``, or a ``HOME=``
assignment), or a program that runs a command outside the pane's tree or
session: ssh, setsid, systemd-run, nohup, at, batch, tmux, screen, script,
sudo and the like. A wrapper word counts at the head of a command, after a
quote, or after a prefix such as env; the most telling ones, such as ssh
and setsid, count anywhere in the line. A deny that a script file or a
relay set up by an earlier call sends is not seen here.

The same door covers every other secret the coppice data directory holds,
since each is a way to reach the same answer route or a worse one: the
local CA's own private key would let a pane mint a certificate the phone
already trusts, a TLS leaf or tailscale private key would let it stand in
for the phone server, and the voice server's bearer token opens that
server the same way the web token opens this one. A public certificate or
a config file that holds no secret is left to the envelope.

The chat and the journal are private, not keys, but they hold the owner's
whole working life: ``chat/`` keeps the owner's words to the floor's
steward, one ``YYYY-MM-DD.jsonl`` file a day, and ``journal/verdicts.jsonl``
keeps the warden's verdicts. The door takes a chat day file or the journal
file by name, as it takes a key, and the two directories by their place
under the default data directory (``opendaisugi/coppice/chat`` and
``.../journal``) in any text. Under a data directory a pane names through
COPPICE_DATA_DIR, a search of either directory is refused as for any
directory that holds a secret, and a read inside it, through ``cd`` or
the call's cwd, is the floor rule's. ``$COPPICE_DATA_DIR``, which every
pane has, ``$OPENDAISUGI_HOME`` and the XDG homes expand as ``$HOME``
does. What is not seen is a path a program builds at run time, or one a
variable the warden does not expand holds.

The steward's own directories are private the same way. Its log dir
(``main/``, ``tree/``, ``view.json``, ``turns.jsonl``, ``work/``) sits
beside the coppice data dir under each data home, and under each
COPPICE_DATA_DIR; its turn dir is ``coppice/steward`` under the state
home. The door takes the dir by its place in any text, and a file read
whose path is the dir or lies under it, through any tool and from any
cwd, is denied; Glob included, since the log holds the owner's words and
the file names in it say which node they sit in. The floor rule counts the
log dir too, so a shell word that names it and a ``cd`` into it are
refused (not the turn dir: the pane-mode steward works from it). The search
rule counts both, so a search rooted above one is refused.

The check reads the call's text. It finds the command through the shell
decomposition when that parses, and through plain text matches always, so
``x && coppice agent allow``, ``sh -c '...'``, a raw ``agent.allow`` wire
line, and a path to the ask files or any of these secret files, in any
common spelling, are all caught. A secret file is matched as whole path
components: web/token is the token wherever it stands, in a command or in
a program's text, and internal/web/token.go is another file. A file read's path and an MCP tool's
arguments also go through the warden's path normalizer, so a doubled
slash, a bare ``.`` segment, or a bogus segment a ``..`` undoes cannot
spell a secret's path past the plain text match. A program that builds
the path at run time is not caught here, nor is a secret an operator
moved outside its default place with ``--ca-dir`` or
``--voice-token-file``. The coppice server's own pane check is the first
door for both.

A tool that searches a directory reads every file under it. So a
file-read call is denied too when its path is a directory that holds a
secret: a coppice data directory itself, or its web, web/ca, web/tls or
voice directory. The data directories are the default one and any the
caller's pane names through COPPICE_DATA_DIR, which coppice sets on each
pane it starts. The path counts as typed, normalized and resolved, so a
./, // or ../ spelling or a symlink does not hide it. A search tool with
no path searches its cwd, and the record then holds only its pattern, so
for a search tool the cwd is checked too. Read opens only the one file
its path names, so its cwd is not checked. Glob prints file names and
never their contents, and a secret's name is no secret, so Glob gets no
directory check.

A search rooted above a data directory is the search rule's (see
search_rule.py). A shell word that holds a glob, such as
``~/.opendaisugi/*/*/*``, is placed from the cwd the line has reached
and refused when it can match a secret file.
"""

from __future__ import annotations

import os
import re
import shlex
from pathlib import Path
from typing import Any

REFUSAL = "a pane can propose. It cannot allow."

# The refusal of the chat verbs on the wire: they read, they do not allow.
CHAT_REFUSAL = "the chat and an agent's messages are the operator's to read."

_ASK_DIRS = ("asks", "answers")

# coppice, then any words that do not end a command, then agent allow.
_ALLOW_TEXT = re.compile(r"\bcoppice\b[^\n;&|]*?\bagent\b[\s'\"]+(allow)\b")
# The wire verb as a request names it, in JSON or in a program's dict, or
# the CLI words as a list in a program. A bare mention, as in a grep for
# the verb name, is left to the envelope. agent.set_mode counts as an allow
# (F11-R-11): it lowers an agent to watching, and a pane may not, so the
# warden refuses a typed call of it in every mode, as coppice refuses it
# from a pane.
_WIRE_TEXT = re.compile(
    r"['\"]?(cmd|method)\\?['\"]?\s*[:=]\s*\\?['\"]agent\.(allow|set_mode)\\?['\"]"
    r"|['\"]agent['\"]\s*,\s*['\"](allow)['\"]"
)
# The chat verbs on the wire, in JSON or in a program's dict: the chat and
# an agent's messages are the operator's to read.
_CHAT_WIRE_TEXT = re.compile(
    r"['\"]?(cmd|method)\\?['\"]?\s*[:=]\s*\\?['\"](floor\.chat|pane\.messages)\\?['\"]"
)
# A way to send a request to a server: a socket tool, a socket by name or
# by API, an HTTP or websocket client, or the coppice CLI.
_CHAT_TRANSPORT = re.compile(
    r"\b(nc|ncat|netcat|socat|curl|wget|websocat|telnet)\b|socket|\.sock\b|_SOCK\b|AF_UNIX"
    r"|XDG_RUNTIME_DIR|[Uu][Nn][Ii][Xx][:-]|\bhttps?\b|\bwss?:|requests|urllib|aiohttp|httpx"
    r"|(^|[\s;&|(`'\"])coppice\s"
)
# A deny in the CLI form or the wire form.
_DENY_TEXT = re.compile(
    r"\bcoppice\b[^\n;&|]*?\bagent\b[\s'\"]+deny\b"
    r"|['\"]?(cmd|method)\\?['\"]?\s*[:=]\s*\\?['\"]agent\.deny\\?['\"]"
    r"|['\"]agent['\"]\s*,\s*['\"]deny['\"]"
)
# Another server or another socket than the pane's own.
_OTHER_SERVER = re.compile(
    r"(^|[\s'\"])--(remote|socket)(=|[\s'\"]|$)|\bXDG_RUNTIME_DIR\b|\bHOME=|\bOPENDAISUGI_HOME=|\bXDG_DATA_HOME="
)
# Programs that run a command outside the caller's process tree or session.
_WRAPPERS = (
    "ssh|mosh|setsid|systemd-run|nohup|at|batch|tmux|screen|dtach|abduco|zellij|byobu"
    "|script|unbuffer|expect|daemonize|start-stop-daemon|sudo|doas|pkexec|su|runuser"
    "|machinectl|crontab|flatpak-spawn|distrobox-host-exec"
)
# A wrapper at the head of a command, after a quote, or after env
# assignments or a prefix such as env or exec.
_WRAPPER_HEAD = re.compile(
    r"(?:^|[\n;&|(){}`'\"!])\s*"
    r"(?:\w+=\S*\s+)*"
    r"(?:(?:\S*/)?(?:env|exec|command|builtin|nice|time|stdbuf|ionice|chrt|taskset|timeout)"
    r"\b[^\n;&|]*?\s)?"
    r"(?:\S*/)?(?:" + _WRAPPERS + r")(?:$|[\s;&|)'\"`])"
)
# Wrapper names, and a program's own detach, too telling to need the head.
_WRAPPER_ANYWHERE = re.compile(
    r"\b(ssh|setsid|systemd-run|nohup|tmux|daemonize|start-stop-daemon|start_new_session)\b"
)


def shell_denies_from_outside(command: str) -> bool:
    """True when a shell line sends a deny through another server or
    socket, or under a program that runs it outside the pane's process
    tree and session, where the server would read it as the operator's."""
    if not _DENY_TEXT.search(command):
        return False
    return bool(
        _OTHER_SERVER.search(command)
        or _WRAPPER_HEAD.search(command)
        or _WRAPPER_ANYWHERE.search(command)
    )


# The web door: the command that prints the phone's bearer token, and
# every secret file a coppice data directory holds, named by the same
# directory and file names wherever that data directory itself lives, so
# a plain substring match works the same way it does for the token below:
# the web token, the local CA's private key and the TLS leaf key it
# signs, the private key of a tailscale certificate coppice writes, and
# the voice server's bearer token. A public cert (``*.crt``) or a config
# file such as ``web.json``, which holds a path to a token and not the
# token itself, is not a secret and is not in this set.
_WEB_TOKEN_CMD = re.compile(r"\bcoppice\b[^\n;&|]*?\bweb\b[\s'\"]+token\b")
# Each secret file, relative to its coppice data directory.
_SECRET_NAMES = (
    "web/token",
    "web/ca/ca.key",
    "web/ca/leaf.key",
    "web/tls/tailscale.key",
    "voice/token",
)
# A secret's path as whole path components: the directory and the file name,
# with no more of a name before the first or after the last. So web/token,
# ./web/token and /d/web/token are the token, in a command, in a quoted line
# or in a program's text, and internal/web/token.go, x-web/token and
# web/token.bak are other files. A plain word boundary let the first of those
# three through as the token, and a prompt that named that source file was
# refused as an allow.
_SECRET_FILE = re.compile(
    r"(^|[^A-Za-z0-9_.-])"
    r"(web/token|web/ca/ca\.key|web/ca/leaf\.key|web/tls/tailscale\.key|voice/token"
    r"|chat/[0-9]{4}-[0-9]{2}-[0-9]{2}\.jsonl|journal/verdicts\.jsonl)"
    r"(?![A-Za-z0-9_./-])"
)
# The chat and journal directories under the default data directory, in
# any text: ~/.opendaisugi/coppice, or $XDG_DATA_HOME/opendaisugi/coppice.
_PRIVATE_DIR_TEXT = re.compile(r"opendaisugi/coppice/(chat|journal)($|[/ \t\n\r'\"`;&|)])")
# The steward's log dir under the default data home and its turn dir under
# the state home, in any text. The log dir holds the owner's whole log of
# words to the steward, its summaries, the turn records and the workers'
# session files.
# The Pando dir (ADR-0023) under the default data home in either spelling:
# ~/.opendaisugi/pando or ~/.local/share/opendaisugi/pando. A bare
# opendaisugi/pando is the Python package's source and is left alone.
_STEWARD_DIR_TEXT = re.compile(  # names-ok: foreman is the old log dir name on disk
    r"((opendaisugi|coppice)/(steward|foreman)|(\.opendaisugi|share/opendaisugi)/pando)"  # names-ok
    r"($|[/ \t\n\r'\"`;&|)*])"
)
_WEB_ANSWER_ROUTE = "/api/ask/answer"

# A warden directory's ask files in a relative or home spelling.
_ASK_PATH_TEXT = re.compile(r"(^|[\s'\"=:(/])warden/(asks|answers)\b")

# Global options of the coppice CLI that take a value.
_VALUE_OPTIONS = frozenset({"--socket", "--remote", "--data-dir"})


def _home_spellings(text: str) -> str:
    """Expand ``~``, ``$HOME`` and ``${HOME}`` so a path reads the same in
    every spelling."""
    home = str(Path.home())
    text = text.replace("${HOME}", home).replace("$HOME", home)
    return re.sub(r"(^|[\s'\"=:(])~(?=/)", lambda m: m.group(1) + home, text)


def _is_allow_words(words: list[str]) -> bool:
    """True when a word list runs ``coppice [options] agent allow``."""
    for i, w in enumerate(words):
        if os.path.basename(w) != "coppice":
            continue
        j = i + 1
        while j < len(words) and words[j].startswith("--"):
            j += 2 if words[j] in _VALUE_OPTIONS else 1
        if j + 1 < len(words) and words[j] == "agent" and words[j + 1] == "allow":
            return True
    return False


_DAISUGI_MODULES = frozenset({"opendaisugi.cli", "opendaisugi.cli_entry"})


def _daisugi_arg_starts(words: list[str]) -> list[int]:
    """The index after each word that names the daisugi program: the
    ``daisugi`` word, or ``python -m opendaisugi.cli`` (also ``cli_entry``,
    ``python3``, behind ``uv run``)."""
    starts: list[int] = []
    for i, w in enumerate(words):
        if os.path.basename(w) == "daisugi":
            starts.append(i + 1)
        elif (
            w == "-m"
            and i >= 1
            and os.path.basename(words[i - 1]).startswith("python")
            and i + 1 < len(words)
            and words[i + 1] in _DAISUGI_MODULES
        ):
            starts.append(i + 2)
    return starts


# The refusal of a write to the owner's conversation memory (Pando, ADR-0023).
# It is an ask where the host can ask (warden._decide runs it after every
# deny), and a deny elsewhere.
PANDO_REFUSAL = (
    "this writes the owner's conversation memory (Pando). Run it yourself, or "
    "allow it at the prompt."
)


def _pando_write_words(words: list[str], data_dirs: list[str], cwd: str | None) -> bool:
    """True when a word list runs ``daisugi [options] pando`` in a use that
    writes, as the command table says (daisugi_verbs): any verb of the
    owner's conversation memory (ADR-0023) that is not a read. A read of
    the memory (log, view, recall, zoom, date, pending, branches, tend
    --show-profile, a dry run, help) is the owner's ruling of 21 Nov 2026:
    an agent may read the chat through daisugi. Every word that starts with
    ``-`` before ``pando`` is an option (``-q``, ``-v``, ``--quiet``)."""
    from opendaisugi.daisugi_verbs import is_read

    for j in _daisugi_arg_starts(words):
        while j < len(words) and words[j].startswith("-"):
            j += 2 if words[j] in _VALUE_OPTIONS else 1
        if j < len(words) and words[j] == "pando":
            if not is_read(words[j:], data_dirs, cwd):
                return True
    return False


def _commands(command: str) -> list[str]:
    """The simple commands in a shell line, or the whole line when it does
    not parse."""
    try:
        from opendaisugi.shell_decompose import decompose_command

        d = decompose_command(command)
        if d.ok and d.commands:
            return list(d.commands)
    except Exception:  # noqa: BLE001 - a parser failure falls back to the whole line
        pass
    return [command]


def web_door(text: str) -> bool:
    """True when text asks for the phone's token or its answer route, or
    names any other secret file the coppice data directory holds: the
    local CA's key, a TLS leaf or tailscale key, the voice token, a chat
    day file or the journal, or the chat or journal directory under the
    default data directory."""
    return bool(
        _WEB_TOKEN_CMD.search(text)
        or _SECRET_FILE.search(text)
        or _PRIVATE_DIR_TEXT.search(text)
        or _STEWARD_DIR_TEXT.search(text)
        or _WEB_ANSWER_ROUTE in text
    )


def json_unescaped(text: str) -> str:
    """text with JSON string escapes decoded once: ``\\uXXXX`` (not a
    surrogate) becomes its character, and a backslash before any other
    character drops, so ``\\/`` and ``\\.`` read as ``/`` and ``.``."""
    out: list[str] = []
    i, n = 0, len(text)
    while i < n:
        c = text[i]
        if c == "\\" and i + 1 < n:
            nxt = text[i + 1]
            hexd = text[i + 2 : i + 6]
            if (
                nxt == "u"
                and len(hexd) == 4
                and all(h in "0123456789abcdefABCDEF" for h in hexd)
                and not 0xD800 <= int(hexd, 16) <= 0xDFFF
            ):
                out.append(chr(int(hexd, 16)))
                i += 6
                continue
            out.append(nxt)
            i += 2
            continue
        out.append(c)
        i += 1
    return "".join(out)


def chat_wire_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a shell line sends floor.chat or pane.messages on the
    coppice wire, as typed or with its JSON escapes decoded."""
    if not record or record.get("step_type") != "shell":
        return False
    command = str(record.get("command") or "")
    if not (_CHAT_WIRE_TEXT.search(command) or _CHAT_WIRE_TEXT.search(json_unescaped(command))):
        return False
    # A chat verb is read only when it is sent: the line must open a way to
    # a server (a socket tool, a socket, an HTTP client, the coppice CLI) or
    # run outside the pane's tree, where any server reads it as the
    # operator's. A script that only writes a test file
    # holding the verb's words opens no way and passes.
    return bool(
        _CHAT_TRANSPORT.search(command)
        or _OTHER_SERVER.search(command)
        or _WRAPPER_HEAD.search(command)
        or _WRAPPER_ANYWHERE.search(command)
    )


def shell_allows(command: str) -> bool:
    """True when a shell line runs an allow through coppice or on the wire,
    or opens the web door, as typed or with its data dir variables
    expanded."""
    from opendaisugi.floor_config import _expand_home

    if web_door(command) or web_door(_expand_home(command)):
        return True
    for cmd in _commands(command):
        try:
            words = shlex.split(cmd)
        except ValueError:
            words = cmd.split()
        if _is_allow_words(words):
            return True
    return bool(
        _ALLOW_TEXT.search(command)
        or _WIRE_TEXT.search(command)
        or _WIRE_TEXT.search(json_unescaped(command))
    )


def pando_write_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a shell call writes the owner's conversation memory through
    ``daisugi pando``. A file a read names (``tend --trial --report``) must
    lie outside every data home. Any error counts as a hit."""
    try:
        if not record or record.get("step_type") != "shell":
            return False
        command = record.get("command")
        if not isinstance(command, str):
            return False
        from opendaisugi.datahome import guarded_data_dirs

        dirs = [str(d) for d in guarded_data_dirs()]
        cwd = payload.get("cwd") if isinstance(payload.get("cwd"), str) else None
        for cmd in _commands(command):
            try:
                words = shlex.split(cmd)
            except ValueError:
                words = cmd.split()
            if _pando_write_words(words, dirs, cwd):
                return True
        return False
    except Exception:  # noqa: BLE001 - fail closed
        return True


def _roots(root: Path | None) -> list[Path]:
    """The warden roots to guard: the one in force and the default one."""
    from opendaisugi.warden import DEFAULT_WARDEN_ROOT

    out: list[Path] = []
    for r in (root, DEFAULT_WARDEN_ROOT):
        if r is None:
            continue
        for p in (Path(r).expanduser(), Path(r).expanduser().resolve(strict=False)):
            if p not in out:
                out.append(p)
    return out


def _under_ask_dirs(path: Path, roots: list[Path]) -> bool:
    for r in roots:
        for sub in _ASK_DIRS:
            d = r / sub
            if path == d or d in path.parents:
                return True
    return False


def path_touches_asks(raw: str, cwd: str, root: Path | None) -> bool:
    """True when a tool's file path is inside a warden's asks or answers."""
    if not raw:
        return False
    p = Path(_home_spellings(raw)).expanduser()
    if not p.is_absolute():
        p = Path(cwd or os.getcwd()) / p
    roots = _roots(root)
    candidates = {Path(os.path.normpath(p)), p.resolve(strict=False)}
    return any(_under_ask_dirs(c, roots) for c in candidates)


def path_names_secret(raw: str, cwd: str) -> bool:
    """True when a file path, as typed and as the OS resolves it from
    cwd, names one of the coppice secrets ``_SECRET_FILE`` matches. Both
    spellings go through the warden's one path normalizer, the same as
    ``path_touches_asks`` does for the warden's own ask files, so a doubled
    slash, a bare ``.`` segment, or a bogus segment a ``..`` undoes
    cannot spell past the plain substring check ``web_door`` runs on the
    text as typed."""
    if not raw:
        return False
    if _SECRET_FILE.search(raw):
        return True
    p = Path(_home_spellings(raw)).expanduser()
    if not p.is_absolute():
        p = Path(cwd or os.getcwd()) / p
    normalized = os.path.normpath(str(p))
    resolved = str(p.resolve(strict=False))
    return bool(_SECRET_FILE.search(normalized) or _SECRET_FILE.search(resolved))


# Each directory, under a coppice data directory, that holds a secret
# file: the data directory itself and each directory on the way down.
_SECRET_DIRS = ("", "web", "web/ca", "web/tls", "voice", "chat", "journal")
# Tools that print file names only, never contents.
_NAMES_ONLY = frozenset({"Glob"})
# Tools that open only the one file their path names.
_ONE_FILE = frozenset({"Read", "read"})


def _secret_dirs() -> list[str]:
    """Every directory that holds a coppice secret, as written and as the
    OS resolves it."""
    from opendaisugi.floor_config import coppice_data_dirs

    out: list[str] = []
    for d in coppice_data_dirs():
        for sub in _SECRET_DIRS:
            p = d / sub if sub else d
            for s in (str(p), str(p.resolve(strict=False))):
                if s not in out:
                    out.append(s)
    return out


def path_holds_secret(raw: str, cwd: str) -> bool:
    """True when a path, as typed, normalized and resolved from cwd, is a
    directory that holds a coppice secret."""
    if not raw:
        return False
    p = Path(_home_spellings(raw)).expanduser()
    if not p.is_absolute():
        p = Path(cwd or os.getcwd()) / p
    dirs = _secret_dirs()
    return os.path.normpath(str(p)) in dirs or str(p.resolve(strict=False)) in dirs


def path_in_steward(raw: str, cwd: str) -> bool:
    """True when a path, as typed, normalized and resolved from cwd, is a
    steward directory or lies under one."""
    from opendaisugi.floor_config import steward_dirs

    if not raw:
        return False
    p = Path(_home_spellings(raw)).expanduser()
    if not p.is_absolute():
        p = Path(cwd or os.getcwd()) / p
    cands = (os.path.normpath(str(p)), str(p.resolve(strict=False)))
    dirs = [str(d) for d in steward_dirs()]
    return any(c == d or c.startswith(d + "/") for d in dirs for c in cands)


def _search_refuses(command: str, cwd: str) -> bool:
    """True when the search rule refuses this line anyway, so its own
    reason, which names the fix, is the one the agent sees."""
    from opendaisugi.search_rule import shell_search_reaches

    return shell_search_reaches(command, cwd)


def shell_globs_secret(command: str, cwd: str) -> bool:
    """True when a word in a shell line holds a glob that, placed from any
    cwd the line may have reached (O28), can match a coppice secret file."""
    from opendaisugi.effects import cd_lookup, next_cwds
    from opendaisugi.floor_config import _expand_home
    from opendaisugi.search_rule import _GLOB, glob_matches, secret_files
    from opendaisugi.shell_decompose import decompose_command, read_line

    dec = decompose_command(command)
    if not dec.ok or not dec.commands:
        return False
    chain = read_line(command).and_chain
    look = cd_lookup(command)
    files = secret_files()
    heres: list[str | None] = [cwd or None]
    for text in dec.commands:
        try:
            raw = shlex.split(text)
        except ValueError:
            return False
        tokens = [_expand_home(t) for t in raw]
        for w in tokens:
            if w.startswith("-") and "=" in w:
                w = w.split("=", 1)[1]
            if not _GLOB.search(w):
                continue
            for here in heres:
                if (os.path.isabs(w) or here) and glob_matches(w, here or "/", files):
                    return True
        heres = next_cwds(tokens, heres, keep=not chain, look=look)
    return False


def shell_touches_asks(command: str, cwd: str, root: Path | None) -> bool:
    """True when a shell line names a warden's asks or answers: by a full path,
    by the warden directory and one of the two names, by a ``warden/asks`` or
    ``warden/answers`` fragment, or by a relative name from a working
    directory inside the warden directory."""
    text = _home_spellings(command)
    if _ASK_PATH_TEXT.search(text):
        return True
    roots = _roots(root)
    names = re.search(r"\b(asks|answers)\b", text) is not None
    for r in roots:
        rs = str(r)
        for sub in _ASK_DIRS:
            if rs + "/" + sub in text:
                return True
        if names and rs in text:
            return True
    if names and cwd:
        here = Path(os.path.normpath(Path(cwd).expanduser()))
        for r in roots:
            if here == r or r in here.parents:
                return True
    return False


def _strings(value: Any, depth: int = 0) -> list[str]:
    """Every string inside an MCP tool's arguments, to a fixed depth. A
    tool that writes files names its path somewhere in them."""
    if depth > 8:
        return []
    if isinstance(value, str):
        return [value]
    if isinstance(value, dict):
        return [s for v in value.values() for s in _strings(v, depth + 1)]
    if isinstance(value, (list, tuple)):
        return [s for v in value for s in _strings(v, depth + 1)]
    return []


def pane_rule_hit(
    payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None
) -> bool:
    """True when a tool call tries to answer an ask. Any error counts as a
    hit, so a broken check denies."""
    try:
        cwd = str(payload.get("cwd") or "")
        if record is None:
            return False
        step = record.get("step_type")
        if step == "shell":
            command = str(record.get("command") or "")
            return (
                shell_allows(command)
                or shell_denies_from_outside(command)
                or (shell_globs_secret(command, cwd) and not _search_refuses(command, cwd))
                or shell_touches_asks(command, cwd, root)
            )
        if step == "file_write":
            return path_touches_asks(str(record.get("path") or ""), cwd, root)
        if step == "file_read":
            path = str(record.get("path") or "")
            if web_door(path) or path_names_secret(path, cwd) or path_in_steward(path, cwd):
                return True
            tool = str(record.get("tool_name") or "")
            if tool in _NAMES_ONLY:
                return path_in_steward(cwd, cwd)
            if path_holds_secret(path, cwd):
                return True
            if tool not in _ONE_FILE:
                from opendaisugi.search_rule import search_paths

                paths = search_paths(payload)
                if paths is None or any(
                    path_holds_secret(p, cwd) or path_in_steward(p, cwd) for p in paths
                ):
                    return True
            return tool not in _ONE_FILE and (
                path_holds_secret(cwd, cwd) or path_in_steward(cwd, cwd)
            )
        if step == "mcp":
            return any(
                web_door(v)
                or path_names_secret(v, cwd)
                or path_touches_asks(v, cwd, root)
                or shell_touches_asks(v, cwd, root)
                for v in _strings(record.get("arguments"))
            )
        return False
    except Exception:  # noqa: BLE001 - fail closed
        return True
