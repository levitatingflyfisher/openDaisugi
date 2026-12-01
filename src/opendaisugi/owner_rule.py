"""The warden's rules that keep the owner's verbs for the owner.

Some ``daisugi`` verbs change what the warden checks or how it enforces. An
agent that could run one could widen its own authority:

- ``daisugi rank record`` writes a ranking vote as the owner
  (``rank_rule``);
- ``daisugi warden register`` and ``warden init``, ``daisugi start``,
  ``daisugi tree root``, ``end`` and ``answer``, and ``agent-profiles
  bundle`` would widen a node of the delegation tree with no edge proof;
  ``tree run`` and ``tree spawn`` start a child, which is allowed under
  the caller's own node (``tree_rule``);
- ``daisugi warden disarm`` turns the warden off; ``warden arm`` turns it on
  again; ``warden serve`` starts the resident warden, the process the hooks
  trust for a verdict; ``daisugi install`` writes, changes the mode of, or
  removes the warden hook; ``daisugi graft install`` and ``graft remove``
  write and remove the graft rules (this module, ``REFUSAL``);
- ``daisugi router label`` records a task's outcome, which decides a graft
  trial (this module, ``LABEL_REFUSAL``);
- ``daisugi pack install``, ``remove`` and ``bundle`` fetch code or change
  the Python the binaries run as a worker (this module, ``PACK_REFUSAL``).

The warden denies an agent's shell line that runs one of them, before any
envelope check, in every mode, and no operator ask can turn that deny. A
use that only reads is no hit: the command table (``daisugi_verbs``) says
which uses read (``--help``, a dry run, a subcommand that reads), so a
read of daisugi is never refused by these rules.

The line is read as the shell runs it. ``shell_decompose`` splits it into
its simple commands, the ones inside a substitution included. Each simple
command is split into words with ``shlex``. A word whose last path part is
``daisugi``, ``daisugi-py`` or ``opendaisugi``, or starts with
``opendaisugi.``, is the head of a ``daisugi`` command, wherever it is in
the words: so a path, an ``env``, ``nohup`` or ``uv run`` wrapper and
``python -m opendaisugi`` are all seen. The words after the head that do
not start with ``-`` are its arguments. The first argument that names a
top-level command (``COMMANDS``) is the command; for a group, every later
argument that names one of its subcommands is a candidate, since the rule
does not know which options take a value. The root takes no option with
a value, so any other word there cannot be one; it is skipped, which can
only find more. The line is a hit when a candidate is one of the verbs
and the use is not a read.

So ``daisugi status && npm start`` is not a hit: ``start`` is npm's. And
``echo daisugi warden disarm`` is a hit: the rule does not know what echo
does with its words.

A shell among the words of any program runs the line after its ``-c``
(``handed``), so ``daisugi allotment run -- bash -c LINE`` is read as
``bash -c LINE`` is. Text the line gives a shell to run, by a heredoc, a
here-string or a pipe from ``echo``, is read as a line too
(``shell_decompose.shell_feeds``).

Four fallbacks read words in order, as the rules did before they parsed:
a line that does not decompose, a simple command ``shlex`` cannot split,
a simple command that holds a form ``shlex`` splits differently from the
shell (a line continuation, ``$'...'`` or ``$"..."``), and a word with a
character outside ``_WORD`` (the payload of ``sh -c``, ``bash -lc`` or
``eval``, or a quoted message). Line continuations are joined, backslashes
and quotes are dropped, a word is a run of ``_WORD`` characters, and the
text is a hit when a head word comes before the command word, which comes
before the subcommand word. So ``sh -c 'daisugi warden disarm'`` is a hit, and so is a
commit message that names the three words in that order.

Words the shell builds at run time (a variable, a command substitution
used as a word, ``eval`` of a variable) are not seen. These rules are a
second line: an agent's envelope should not allow the ``daisugi`` shell
head at all.
"""

from __future__ import annotations

import shlex
from typing import Any

from opendaisugi import daisugi_verbs as _verbs

REFUSAL = "only the operator changes how the warden enforces. Run it yourself."

# Every top-level command of the daisugi CLIs, hidden ones included, and the
# subcommands of each group: the command table (daisugi_verbs), which tests
# check against both CLIs.
COMMANDS = frozenset(_verbs.commands())
SUBCOMMANDS: dict[str, frozenset[str]] = {
    name: frozenset(e["subs"]) for name, e in _verbs.commands().items() if "subs" in e
}

RANK_VERBS = frozenset({("rank", "record")})
# `rank pivot` shows a plan; with `--apply` it undoes work and applies a patch,
# which only the owner does (W3K-4). The flag is read in rank_rule.
PIVOT_VERBS = frozenset({("rank", "pivot")})
# The tree verbs that would widen a node: each registers an envelope with no
# edge proof, ends a node (its use decides what its parent gets back),
# answers an ask (allow starts a child that failed the proof), or hands out
# every provider key. tree_rule names what each one would escalate.
TREE_VERBS = frozenset(
    {
        ("warden", "register"),
        ("warden", "init"),
        ("start",),
        ("tree", "root"),
        ("tree", "end"),
        ("tree", "answer"),
        ("agent-profiles", "bundle"),
    }
)
# The verbs that start a child: allowed when the child's parent is the
# caller's own node and the line points the tree nowhere else (tree_rule).
# The command proves the edge and the budget itself.
TREE_START_VERBS = frozenset({("tree", "run"), ("tree", "spawn")})
WARDEN_VERBS = frozenset(
    {
        ("warden", "disarm"),
        ("warden", "arm"),
        ("warden", "serve"),
        # The owner's yes to one refused call.
        ("warden", "approve"),
        ("install",),
        ("graft", "install"),
        ("graft", "remove"),
        # A recipe installs the warden hook, and a revert removes it.
        ("recipe", "apply"),
        ("recipe", "revert"),
    }
)

# The verbs that change how the warden enforces, for the Codex rules file:
# these and the two that register an envelope (TREE_VERBS).
ENFORCEMENT_VERBS = WARDEN_VERBS | {("warden", "register"), ("warden", "init")}

LABEL_VERBS = frozenset({("router", "label")})
LABEL_REFUSAL = "only the operator labels a task's outcome. Label it yourself."

# A pack install, remove or bundle fetches code from the network, or
# changes the Python the binaries run as a worker (PK-R-12).
PACK_VERBS = frozenset({("pack", "install"), ("pack", "remove"), ("pack", "bundle")})
PACK_REFUSAL = "only the operator installs, removes or bundles a pack. Run it yourself."

_WORD = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_./:=+@%,-")


def words(text: str) -> list[str]:
    """Backslashes and quotes dropped, then the runs of ``_WORD``
    characters. Any other character, any non-ASCII one included, ends a
    word."""
    # A backslash-newline is a line continuation: the shell joins the two
    # lines, so the word scan does too.
    text = text.replace("\\\n", "")
    for ch in ("\\", "'", '"'):
        text = text.replace(ch, "")
    out: list[str] = []
    cur: list[str] = []
    for ch in text:
        if ch in _WORD:
            cur.append(ch)
        elif cur:
            out.append("".join(cur))
            cur = []
    if cur:
        out.append("".join(cur))
    return out


def is_head(word: str) -> bool:
    """True when ``word`` names the daisugi CLI: its last path part is
    ``daisugi``, ``daisugi-py`` or ``opendaisugi``, or starts with
    ``opendaisugi.``."""
    last = word.rsplit("/", 1)[-1]
    return last in ("daisugi", "daisugi-py", "opendaisugi") or last.startswith("opendaisugi.")


def scan_words(text: str, verbs: frozenset[tuple[str, ...]]) -> bool:
    """The word-order reading: a head word, then each word of a verb, in
    that order, anywhere in ``text``."""
    ws = words(text)
    for verb in verbs:
        want = 0
        for w in ws:
            if want == 0:
                if is_head(w):
                    want = 1
            elif w == verb[want - 1]:
                want += 1
                if want > len(verb):
                    return True
    return False


def command_path(args: list[str]) -> tuple[str, ...]:
    """The first command path the arguments of one daisugi head name: ()
    when none, (command,) or (command, subcommand)."""
    got = _verbs.candidates(args)
    return got[0] if got else ()


def verb_hit(args: list[str], verbs: frozenset[tuple[str, ...]]) -> bool:
    """True when the arguments of one daisugi head may run one of ``verbs``
    and the use is not a read (daisugi_verbs): ``--help``, a dry run, a
    subcommand that only reads."""
    if not any(p in verbs for p in _verbs.candidates(args)):
        return False
    return not _verbs.is_read(args)


# Programs that run their words as a command line somewhere: the shells,
# xargs, find, the opaque interpreters (SHELL_INTERPRETERS), and these,
# which run it on another account, session or machine.
RUNS_ITS_WORDS = frozenset({"ssh", "su", "tmux", "at", "dtach"})
# How deep a payload inside a payload is followed.
_MAX_PAYLOAD_DEPTH = 4


def runs_its_words(head: str) -> bool:
    """True when the program ``head`` names may run its words as a line."""
    from opendaisugi.models import SHELL_INTERPRETERS

    base = head.rsplit("/", 1)[-1]
    return base in SHELL_INTERPRETERS or base in RUNS_ITS_WORDS


def payloads(argv: list[str]) -> list[str] | None:
    """The shell lines a command runs as payload (``sh -c LINE``, ``xargs
    CMD``, ``find -exec CMD``, ``timeout N CMD``), or None when they cannot
    be known: an opaque interpreter, a word known only at run time, or a
    program that runs its words elsewhere."""
    from opendaisugi.interpreter_parse import parse_interpreter

    if argv[0].rsplit("/", 1)[-1] in RUNS_ITS_WORDS:
        return None
    p = parse_interpreter(shlex.join(argv))
    if p is None or p.opaque:
        return None
    return list(p.inner_commands)


# Programs that run the command among their words in place: each word of
# that command is a word of this one, so a reader that looks at every word
# has seen it. env is here but for -S, which holds a line in one word.
_SHOWS_ITS_COMMAND = frozenset(
    {
        "timeout", "nice", "nohup", "time", "stdbuf", "command", "setsid",
        "ionice", "env", "xargs", "find",
    }
)  # fmt: skip
# Programs whose ``pane run PANE WORDS`` types the words into a shell.
_PANE_HEADS = frozenset({"coppice", "herdr"})


def _runs_our_module(argv: list[str], i: int) -> bool:
    """True for ``python -m opendaisugi`` at argv[i]: every word after it is
    the CLI's own argument, so no word holds code."""
    if argv[i].rsplit("/", 1)[-1] not in ("python", "python2", "python3"):
        return False
    for j in range(i + 1, len(argv) - 1):
        if argv[j] == "-m":
            return is_head(argv[j + 1])
        if argv[j] not in _PYTHON_FLAGS:
            return False
    return False


# python's options with no value that may stand before -m.
_PYTHON_FLAGS = frozenset({"-I", "-u", "-s", "-S", "-E", "-B", "-P", "-O", "-OO", "-q"})


def handed(cmd: Any) -> tuple[list[str], str | None]:
    """What a simple command hands on to be run, read by position: (the
    lines that can be read, the words of the part that cannot or None).

    A shell runs the line after its ``-c`` wherever it stands among the
    words: ``allotment run -- bash -c LINE``, ``uv run bash -c LINE`` and
    ``strace bash -c LINE`` all run LINE, and no list of such programs is
    ever whole. A program that runs its words another way (an interpreter,
    ssh, sudo, eval) gives its words from there on, for a word scan. So
    does a word known only at run time where a program may stand: after
    ``timeout``, ``env`` and the like. Before a ``-c`` it may be a shell.
    Only a bounded number of passes over the words is made, however many
    shells they name."""
    from opendaisugi.shell_decompose import SHELL_HEADS, shell_c_at

    argv = cmd.argv
    if cmd.head is None:
        return [], " ".join(argv)
    known = [True, *(w.literal for w in cmd.words)]
    lines: list[str] = []
    dark: int | None = None
    shells = True  # False once no -c is left in the words
    # The word that holds the last line found. The -c before it may have been
    # another program's, so the words are read on from the next one, and a new
    # -c is looked for only from here: up to here a look finds the same one.
    last = -1
    last_dark = max((i for i, k in enumerate(known) if not k), default=-1)
    split = False
    shown = False  # a word before this one runs the command after it
    i = 0
    while i < len(argv):
        if i == last and known[i] and len(argv[i].split()) > 1:
            i += 1  # read as a line already
            continue
        base = argv[i].rsplit("/", 1)[-1]
        if not known[i] or base in SHELL_HEADS:
            if dark is None and (shown if not known[i] else last_dark > i):
                dark = i
            if shells and i >= last:
                got = shell_c_at(argv, i)
                if got is None:
                    shells = False
                else:
                    last = got[1]
                    if known[last]:
                        lines.extend(got[0])
        elif base == "env":
            shown = True
            if not split and any(
                a[:3] == "--s" or (a[:1] == "-" and a[1:2] != "-" and "S" in a)
                for a in argv[i + 1 :]
            ):
                split = True
                inner = payloads(argv[i:]) if all(known[i:]) else None
                if inner is not None:
                    lines.extend(inner)
                elif dark is None:
                    dark = i
        elif base in _SHOWS_ITS_COMMAND:
            shown = True
        elif base in _PANE_HEADS and "pane" in argv[i + 1 :]:
            at = argv.index("pane", i + 1)
            if argv[at + 1 : at + 2] == ["run"] and at + 3 < len(argv):
                if all(known[at + 3 :]):
                    lines.append(" ".join(argv[at + 3 :]))
                elif dark is None:
                    dark = at + 3
                i = at + 2
        elif dark is None and runs_its_words(argv[i]) and not _runs_our_module(argv, i):
            dark = i
        i += 1
    return lines, None if dark is None else " ".join(argv[dark:])


def wrapped_lines(cmd: Any) -> list[str]:
    """The command our own ``allotment run`` and ``fence`` start, as a line,
    for a rule that asks what a program does with its operands: the words
    after ``--``, or, with none, from each word that is not an option."""
    if cmd.head is None:
        return []
    for i, tok in enumerate(cmd.argv):
        if not is_head(tok):
            continue
        rest = cmd.words[i:]
        path = [w.text for w in rest[:2]]
        if path[:1] != ["fence"] and path != ["allotment", "run"]:
            return []
        rest = rest[1:] if path[:1] == ["fence"] else rest[2:]
        texts = [w.text for w in rest]
        if "--" in texts:
            starts = [texts.index("--") + 1]
        else:
            starts = [j for j, t in enumerate(texts) if not t.startswith("-")][:_MAX_STARTS]
        return [
            " ".join(shlex.quote(w.text) if w.literal else w.text for w in rest[j:])
            for j in starts
            if j < len(rest)
        ]
    return []


# How many words of a wrapper with no ``--`` are tried as its command.
_MAX_STARTS = 4


def _other_command(after: tuple[Any, ...], verbs: frozenset[tuple[str, ...]]) -> bool:
    """True when the literal words after a daisugi head, up to the first one
    known only at run time, already name a top-level command that none of
    ``verbs`` starts with: ``allotment run ... $X`` is never ``run``."""
    for w in after:
        if not w.literal:
            return False
        if w.text in COMMANDS:
            return all(v[0] != w.text for v in verbs)
    return False


class _Unread(Exception):
    """A use the rule reads only as text names a verb: the word-order
    fallback hit, so no argument list can be given."""


def _command_uses(cmd, verbs: frozenset[tuple[str, ...]], depth: int, out: list[list[str]]) -> None:
    """One simple command from ``read_line``: add to ``out`` the arguments
    of each daisugi head whose use runs a verb (``verb_hit``), wherever the
    head stands among its literal words, and of each payload that runs
    one. A quoted word of any other program is data. Raises _Unread when
    the command names a verb in a form only the word scan reads."""
    argv = cmd.argv
    if cmd.head is not None:
        literal = all(w.literal for w in cmd.words)
        for i, tok in enumerate(argv):
            if is_head(tok):
                if not literal:
                    if _other_command(cmd.words[i:], verbs):
                        continue
                    if scan_words(" ".join(argv[i:]), verbs):
                        raise _Unread
                    break
                if verb_hit(argv[i + 1 :], verbs):
                    out.append(argv[i + 1 :])
    lines, dark = handed(cmd)
    if dark is not None and scan_words(dark, verbs):
        raise _Unread
    for line in lines:
        _text_uses(line, verbs, depth, out)


def _text_uses(
    text: str, verbs: frozenset[tuple[str, ...]], depth: int, out: list[list[str]]
) -> None:
    """Add the uses in a line another program runs, one level down; past the
    depth the rule follows, the word scan decides."""
    if depth >= _MAX_PAYLOAD_DEPTH:
        if scan_words(text, verbs):
            raise _Unread
        return
    got = verb_uses(text, verbs, depth + 1)
    if got is None:
        raise _Unread
    out.extend(got)


def verb_uses(
    command: str, verbs: frozenset[tuple[str, ...]], depth: int = 0
) -> list[list[str]] | None:
    """The argument lists (the words after the daisugi head) of each use in
    the shell line ``command`` that runs one of ``verbs``, or None when the
    line names one in a form only the word scan reads. A line the parser
    cannot read is not this rule's: the unread rule refuses it when it
    names a verb (``search_rule.line_unreadable``)."""
    from opendaisugi.shell_decompose import read_line, shell_feeds

    line = read_line(command)
    if not line.ok:
        return []
    out: list[list[str]] = []
    try:
        for c in line.commands:
            _command_uses(c, verbs, depth, out)
        for text in shell_feeds(command):
            _text_uses(text, verbs, depth, out)
    except _Unread:
        return None
    return out


def runs_verb(command: str, verbs: frozenset[tuple[str, ...]], depth: int = 0) -> bool:
    """True when the shell line ``command`` runs one of ``verbs`` in a use
    that is not a read."""
    got = verb_uses(command, verbs, depth)
    return got is None or bool(got)


def names_warden_change(text: str) -> bool:
    """True when ``text`` runs a verb that changes how the warden enforces."""
    return runs_verb(text, WARDEN_VERBS)


def shell_hit(record: dict[str, Any] | None, verbs: frozenset[tuple[str, ...]]) -> bool:
    """True when a shell call runs one of ``verbs``. Any error counts as a
    hit, so a broken check denies."""
    try:
        if record is None or record.get("step_type") != "shell":
            return False
        command = record.get("command")
        return isinstance(command, str) and runs_verb(command, verbs)
    except Exception:  # noqa: BLE001 - fail closed
        return True


def warden_change_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a shell call runs a verb that changes how the warden
    enforces."""
    return shell_hit(record, WARDEN_VERBS)


def label_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a shell call runs ``daisugi router label``."""
    return shell_hit(record, LABEL_VERBS)


def pack_hit(payload: dict[str, Any], record: dict[str, Any] | None) -> bool:
    """True when a shell call runs ``daisugi pack install``, ``remove`` or
    ``bundle``."""
    return shell_hit(record, PACK_VERBS)
