"""The warden's rule that no node of the delegation tree widens itself or
its children.

Any agent may start children inside its own envelope: trees of agents,
swarms that call swarms. The one invariant is no escalation. A child never
gets a tool, a key or a budget its parent lacks. ``daisugi tree run`` and
``tree spawn`` hold that themselves: each proves the child's envelope fits
inside the parent's (``tree.edge_ok``: the tools, the scope of each
permission, the deadline, the invariants) and that the child's budget fits
in what the parent has left (``tree._budget_reasons``), and the child gets
a key only through a descriptor its starter already holds. A proof that
fails refuses the child.

That proof checks the child against the parent the line names. So the
warden allows a ``tree run`` or ``tree spawn`` from an agent's shell when:

- every ``--parent`` names the caller's own session, the node whose
  envelope the warden checks this call against, so the child is proved
  against the caller and never against a wider ancestor;
- the line names no other tree: no ``--root`` or ``--data-dir``, and no
  ``unset``, ``env`` or assignment of ``HOME``, an ``XDG_`` variable, an
  ``OPENDAISUGI_`` variable or a ``DAISUGI_`` variable (each could point
  the proof at a ledger or warden root the agent wrote, or drop the fence
  sprig starts the child under).

The verbs that would widen a node with no proof stay denied, each with
what it would escalate: ``warden register``, ``warden init``, ``start``
and ``tree root`` register an envelope with no parent to fit inside;
``tree end`` reports a node's use, which sets what its parent gets back;
``tree answer`` allow starts a child that failed the proof; and
``agent-profiles bundle`` writes every provider key the operator's
profiles name.

A child may not get less warden than its parent either (security review finding 6,
1 Dec 2026): ``daisugi run``, ``weave``, ``orchestrate`` and ``steward
run-once|serve`` with ``--warden-mode off`` or ``audit`` start children the
warden does not stop, and a harness started straight from the shell with
its permission checks off (claude ``--dangerously-skip-permissions`` or
``--permission-mode bypassPermissions``, agy ``--mode auto`` or
``--dangerously-skip-permissions``, codex
``--dangerously-bypass-approvals-and-sandbox`` or ``--yolo``, gemini
``--yolo`` or ``--approval-mode yolo``) runs with none. Both are refused.

A read of any of them passes (``--help``; ``tree check`` and ``tree
status``; ``agent-profiles list``), as the command table says
(``daisugi_verbs``). The line is read as ``owner_rule`` reads it.
"""

from __future__ import annotations

import re
from typing import Any

from opendaisugi.owner_rule import (
    _MAX_PAYLOAD_DEPTH,
    TREE_START_VERBS,
    handed,
    runs_its_words,
    runs_verb,
    verb_uses,
    words,
)

REGISTER_REFUSAL = (
    "a child may not get tools its parent lacks: this registers an envelope with no "
    "edge proof. Start a child with daisugi tree run or tree spawn --parent "
    "<your session>, which proves it fits."
)
END_REFUSAL = (
    "a child may not get budget its parent lacks: tree end reports a node's use, which "
    "sets what its parent gets back. tree run ends the children it starts."
)
ANSWER_REFUSAL = (
    "a child may not get tools its parent lacks: allow starts a child that failed the "
    "edge proof. Only the operator answers an ask."
)
KEY_REFUSAL = (
    "a child may not get a key its parent lacks: agent-profiles bundle writes every provider key."
)
PARENT_REFUSAL = (
    "a child may not get tools its parent lacks: --parent must name your own session, "
    "so the edge proof checks the child against your envelope."
)
ELSEWHERE_REFUSAL = (
    "a child may not get tools its parent lacks: this points the tree at another data "
    "dir, warden root or fence (--root, --data-dir, unset, env, or a HOME, XDG_, "
    "OPENDAISUGI_ or DAISUGI_ variable)."
)
UNREAD_REFUSAL = (
    "a child may not get tools its parent lacks: the warden cannot read which parent "
    "this line names. Write it with plain words."
)

WARDEN_MODE_REFUSAL = (
    "a child may not run with less warden than its parent: --warden-mode off or audit "
    "starts children the warden does not stop. Leave it out, or use enforce."
)
STEWARD_STATE_REFUSAL = (
    "a child may not run with less warden than its parent: --state points the steward "
    "at a config the agent can write, which sets its warden mode and harness. Use the "
    "steward's own state."
)
LAUNCH_REFUSAL = (
    "a child may not get permissions its parent lacks: this starts a harness with its "
    "permission checks off. Start a child with daisugi tree run or tree spawn "
    "--parent <your session>."
)

_REGISTER_VERBS = frozenset(
    {("warden", "register"), ("warden", "init"), ("start",), ("tree", "root")}
)
_DENY = (
    (_REGISTER_VERBS, REGISTER_REFUSAL),
    (frozenset({("tree", "end")}), END_REFUSAL),
    (frozenset({("tree", "answer")}), ANSWER_REFUSAL),
    (frozenset({("agent-profiles", "bundle")}), KEY_REFUSAL),
)

# A line that could point the tree somewhere else: an assignment of a
# variable that moves the data dir, the warden root or the fence, or a
# word that clears one.
_ELSEWHERE = re.compile(
    r"(^|[^A-Za-z0-9_])(HOME|XDG_[A-Z0-9_]*|OPENDAISUGI_[A-Z0-9_]*|DAISUGI_[A-Z0-9_]*)="
    r"|(^|[^A-Za-z0-9_-])(unset|env)($|[^A-Za-z0-9_-])"
)
_ELSEWHERE_OPTIONS = ("--root", "--data-dir")


def _option_values(args: list[str], flag: str) -> list[str] | None:
    """The values ``flag`` takes in ``args``, or None when one has none."""
    out: list[str] = []
    for i, a in enumerate(args):
        if a == flag:
            if i + 1 >= len(args):
                return None
            out.append(args[i + 1])
        elif a.startswith(flag + "="):
            out.append(a[len(flag) + 1 :])
    return out


def start_reason(command: str, session: str) -> str | None:
    """Why a line that starts a child is refused, or None when every child
    it starts has the caller's own session as its parent and the line
    points the tree nowhere else."""
    uses = verb_uses(command, TREE_START_VERBS)
    if uses is None:
        return UNREAD_REFUSAL
    if not uses:
        return None
    if _ELSEWHERE.search(command):
        return ELSEWHERE_REFUSAL
    for args in uses:
        if any(a == o or a.startswith(o + "=") for a in args for o in _ELSEWHERE_OPTIONS):
            return ELSEWHERE_REFUSAL
        parents = _option_values(args, "--parent")
        if not parents or session == "no-session" or any(p != session for p in parents):
            return PARENT_REFUSAL
    return None


_WARDEN_MODE_VERBS = frozenset(
    {
        ("run",),
        ("weave",),
        ("orchestrate",),
        ("steward", "run-once"),
        ("steward", "serve"),
        ("steward", "shadow"),
    }
)
_WEAK_MODES = frozenset({"off", "audit"})


def warden_mode_reason(command: str) -> str | None:
    """Why a line that starts children with --warden-mode off or audit is
    refused, or None. A --warden-mode with no value is refused too."""
    uses = verb_uses(command, _WARDEN_MODE_VERBS)
    if uses is None:
        return UNREAD_REFUSAL
    for args in uses:
        modes = _option_values(args, "--warden-mode")
        if modes is None or any(m in _WEAK_MODES for m in modes):
            return WARDEN_MODE_REFUSAL
        # The steward reads its warden mode and harness from config.json in
        # its state dir: a --state the agent names is a config it can write
        # (security review round four).
        if args[:1] == ["steward"] and any(
            a == "--state" or a.startswith("--state=") for a in args
        ):
            return STEWARD_STATE_REFUSAL
    return None


# A word that turns a harness's checks off, in any harness's own words:
# --dangerously-skip-permissions, bypassPermissions, --yolo,
# danger-full-access, --auto-approve, --plan-yolo. Matched on an option, and
# on the value of an option that sets the sandbox, the config, the
# permission or approval mode, never on a prompt.
_DANGER = re.compile(r"danger|bypass|yolo|skip-permission|auto-approve", re.IGNORECASE)
_VALUE_OPTIONS = frozenset(
    {"-s", "--sandbox", "-c", "--config", "--permission-mode", "--approval-mode", "--mode"}
)
# Each harness's heads (its package names included) and its own short
# forms. For claude, any change of where its settings come from (--bare,
# --settings, --setting-sources) drops the hooks the warden runs in.
_HARNESS_HEADS = {
    "claude": "claude",
    "claude-code": "claude",
    "agy": "agy",
    "codex": "codex",
    "gemini": "gemini",
    "gemini-cli": "gemini",
    "opencode": "opencode",
    "opencode-ai": "opencode",
    "omp": "omp",
}
_HARNESS_FLAGS: dict[str, frozenset[str]] = {
    "claude": frozenset({"--bare", "--settings", "--setting-sources"}),
    "omp": frozenset({"--config"}),
    "gemini": frozenset({"-y"}),
    "opencode": frozenset({"--auto"}),
}
_HARNESS_VALUES: dict[str, tuple[tuple[str, str], ...]] = {"agy": (("--mode", "auto"),)}


# The variables that move where a harness reads its config, and so its
# hooks (security review round four b): set anywhere on a line that starts one, as a
# prefix, an env word, an export or in a payload, they turn the hooks off.
_CONFIG_HOMES = frozenset(
    {
        "HOME",
        "CLAUDE_CONFIG_DIR",
        "CODEX_HOME",
        "OPENCODE_CONFIG",
        "OPENCODE_CONFIG_DIR",
        "XDG_CONFIG_HOME",
    }
)


# Words that change what a launch line means where the reader cannot
# follow it (Ruling, 1 Dec 2026: on a line that starts a harness,
# fail closed): text run from elsewhere, a variable set by a name the
# reader cannot read, a namespace or a mount over the config folder.
_UNPLAIN_WORDS = frozenset(
    {
        "source", "eval", "trap", "read", "mapfile", "readarray", "getopts",
        "alias", "expand_aliases", "unshare", "mount", "bwrap", "firejail", "proot",
        "chroot", "nsenter",
    }
)  # fmt: skip


def _unplain(text: str) -> bool:
    """True when a line holds anything the reader does not fully bind: a
    $'...' word, printf -v, a declared name that is quoted, escaped or known
    only at run time, BASH_ENV, ENV, a function or alias, text run from
    elsewhere, or a namespace or mount tool, anywhere, payloads included.
    A ``.`` counts only where it starts a command: ``find .`` names a folder."""
    from opendaisugi.floor_config import _HOME_SETUP, _declared_names

    if "$'" in text or _HOME_SETUP.search(text):
        return True
    ws = words(text)
    if any(w in _UNPLAIN_WORDS for w in ws) or ("." in ws and _runs_dot(text)):
        return True
    if "printf" in ws and any(w.startswith("-v") for w in ws):
        return True
    return any(name is None or name != raw for _, name, raw, _ in _declared_names(text))


def _names_harness(text: str) -> bool:
    """True when a harness is named anywhere in the text's words."""
    return any(_harness_of(w) is not None for w in words(text))


# Words that run the shell's own command after them, as ``time . f`` does.
_RUNS_A_BUILTIN = frozenset({"builtin", "command", "time"})


def _runs_dot(text: str, depth: int = 0) -> bool:
    """True when ``.`` starts a command in the line or in a line it hands
    on, or stands in a part the reader cannot follow."""
    from opendaisugi.shell_decompose import read_line

    line = read_line(text)
    if not line.ok:
        return True
    for cmd in line.commands:
        if cmd.head == "." or (cmd.head in _RUNS_A_BUILTIN and "." in cmd.argv):
            return True
        lines, dark = handed(cmd)
        if dark is not None and runs_its_words(cmd.head or "eval") and "." in words(dark):
            return True
        for sub in lines:
            if depth >= _MAX_PAYLOAD_DEPTH:
                if "." in words(sub):
                    return True
            elif _runs_dot(sub, depth + 1):
                return True
    return False


# Interpreters whose words are a file or a program in their own language,
# never the name of a program to start.
_SCRIPT_HEADS = frozenset(
    {
        "python", "python2", "python3", "perl", "ruby", "node", "deno",
        "awk", "gawk", "sed", "make", "find",
    }
)  # fmt: skip


def _starts_a_runtime_name(cmd: Any) -> bool:
    """True when a word known only at run time could be, or hold, the
    program the command starts: ``$x -p``, ``timeout 5 $x``, ``bash -c
    "$x"``. A script's path (``bash $S/x.sh``) is a file."""
    from opendaisugi.shell_decompose import SHELL_HEADS, shell_c_at

    if cmd.head is None:
        return True
    argv = cmd.argv
    dark = [i for i, w in enumerate(cmd.words, 1) if not w.literal]
    if not dark:
        return False
    for i, tok in enumerate(argv):
        if i < dark[0] and tok.rsplit("/", 1)[-1] in SHELL_HEADS:
            got = shell_c_at(argv, i)
            return got is not None and got[1] in dark
    return runs_its_words(cmd.head) and cmd.head.rsplit("/", 1)[-1] not in _SCRIPT_HEADS


def _may_start_harness(text: str, depth: int = 0) -> bool:
    """True when a harness may start on the line: its name is a word of a
    command, or stands in a line handed on or a text fed to a shell, or the
    program a command starts is known only at run time. False when the name is only inside a longer
    text that no command here runs: a commit message, the body of a Python
    heredoc."""
    from opendaisugi.shell_decompose import read_line, shell_feeds

    line = read_line(text)
    if not line.ok:
        return True
    for cmd in line.commands:
        if _starts_a_runtime_name(cmd) or any(_harness_of(t) is not None for t in cmd.argv):
            return True
        lines, dark = handed(cmd)
        if dark is not None and _names_harness(dark):
            return True
        for sub in lines:
            if depth >= _MAX_PAYLOAD_DEPTH:
                if _names_harness(sub):
                    return True
            elif _may_start_harness(sub, depth + 1):
                return True
    return any(_names_harness(t) for t in shell_feeds(text))


def moves_config_home(text: str, depth: int = 0) -> bool:
    """True when the line names a harness and sets a variable that moves
    where a harness reads its config, or may start one and holds anything
    the reader does not fully bind (_unplain). Read in words with quotes and
    backslashes dropped, so a split name counts. Data the line only writes
    (dataless) is cut first; text it gives a shell to run (shell_feeds) is
    read as a line of its own."""
    from opendaisugi.shell_decompose import dataless, shell_feeds

    if depth < _MAX_PAYLOAD_DEPTH:
        for fed in shell_feeds(text):
            if moves_config_home(fed, depth + 1):
                return True
    cut = dataless(text)
    if not _names_harness(cut):
        return False
    if any(w.partition("=")[0] in _CONFIG_HOMES for w in words(cut) if "=" in w):
        return True
    return _unplain(cut) and _may_start_harness(cut)


def _harness_of(tok: str) -> str | None:
    """The harness a word starts: its last path part, less a package
    version (@anthropic-ai/claude-code@1.2 is claude)."""
    last = tok.rsplit("/", 1)[-1]
    if "@" in last[1:]:
        last = last[: last.index("@", 1)]
    return _HARNESS_HEADS.get(last)


def _skips(name: str, args: list[str]) -> bool:
    """True when the words after a harness head turn its checks or its
    hooks off."""
    flags = _HARNESS_FLAGS.get(name, frozenset())
    values = _HARNESS_VALUES.get(name, ())
    for i, a in enumerate(args):
        if not a.startswith("-"):
            continue
        opt, eq, val = a.partition("=")
        if _DANGER.search(a) or opt in flags:
            return True
        nxt = val if eq else (args[i + 1] if i + 1 < len(args) else "")
        if opt in _VALUE_OPTIONS and _DANGER.search(nxt):
            return True
        if any(opt == o and nxt == v for o, v in values):
            return True
    return False


def _scan_launch(text: str) -> bool:
    """The word reading: a harness head and one of its skip words,
    anywhere in text."""
    ws = words(text)
    for w in ws:
        name = _harness_of(w)
        if name is not None and _skips(name, ws):
            return True
    return False


def launch_skips(command: str, depth: int = 0) -> bool | None:
    """True when the shell line starts a harness with its permission
    checks off, wherever its head stands among a command's literal words or
    in a line it hands on or feeds a shell; None when only the word reading
    names one."""
    from opendaisugi.shell_decompose import read_line, shell_feeds

    line = read_line(command)
    if not line.ok:
        return False
    for cmd in line.commands:
        argv = cmd.argv
        joined = " ".join(argv)
        literal = cmd.head is not None and all(w.literal for w in cmd.words)
        if cmd.head is None:
            if _scan_launch(joined):
                return None
            continue
        for i, tok in enumerate(argv):
            name = _harness_of(tok)
            if name is not None:
                if not literal:
                    if _scan_launch(joined):
                        return None
                    break
                if _skips(name, argv[i + 1 :]):
                    return True
        lines, dark = handed(cmd)
        if dark is not None and _scan_launch(dark):
            return None
        for sub in lines:
            got = _text_launch(sub, depth)
            if got is None or got:
                return got
    for fed in shell_feeds(command):
        got = _text_launch(fed, depth)
        if got is None or got:
            return got
    return False


def _text_launch(text: str, depth: int) -> bool | None:
    """launch_skips one level down; past the depth the rule follows, the
    word scan decides."""
    if depth >= _MAX_PAYLOAD_DEPTH:
        return None if _scan_launch(text) else False
    return launch_skips(text, depth + 1)


def tree_reason(text: str, session: str) -> str | None:
    """Why ``text`` is refused as a widening of the tree, or None."""
    for verbs, reason in _DENY:
        if runs_verb(text, verbs):
            return reason
    why = warden_mode_reason(text)  # also the steward's --state
    if why is not None:
        return why
    launched = launch_skips(text)
    if launched is None:
        return UNREAD_REFUSAL
    if launched or moves_config_home(text):
        return LAUNCH_REFUSAL
    return start_reason(text, session)


def names_tree_write(text: str) -> bool:
    """True when ``text`` runs a verb that widens a node with no proof."""
    return any(runs_verb(text, verbs) for verbs, _ in _DENY)


def tree_write_reason(payload: dict[str, Any], record: dict[str, Any] | None) -> str | None:
    """The refusal for a shell call that would widen the tree, or None. Any
    error refuses, so a broken check denies."""
    from opendaisugi.hook import _safe_session_id

    try:
        if record is None or record.get("step_type") != "shell":
            return None
        command = record.get("command")
        if not isinstance(command, str):
            return None
        return tree_reason(command, _safe_session_id(payload.get("session_id")))
    except Exception:  # noqa: BLE001 - fail closed
        return REGISTER_REFUSAL
