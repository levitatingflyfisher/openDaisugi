"""Fail-closed compound-shell decomposition for the verifier.

The verifier's default shell warden rejects any command containing a shell
metacharacter (``;`` ``|`` ``&`` `` ` `` ``<`` ``>`` ``$(`` newline), because a
single allowlisted head can smuggle more work past a head-classifier
(``git status; rm -rf /``). That is correct but blunt: it also rejects every
realistic multi-command line an agent actually runs.

This module lets an envelope opt into a *sound* alternative: parse the command
with a real bash grammar (tree-sitter-bash) and return everything the shell
itself will do, so the caller can check each piece against the envelope —

  * every simple command's literal head (``heads``) and full text
    (``commands``), for the allowlist + interpreter-policy checks;
  * every literal redirect target, split into ``reads`` and ``writes``, for the
    envelope's ``file_read`` / ``file_write`` scope checks (ADR-0014 — a
    redirect is a file access spelled in shell, so it faces the same scope the
    ``file_write`` step type does);
  * substitution bodies (``$(...)``, backticks, ``<(...)``) are *recursively*
    decomposed — their inner commands appear in ``heads``/``commands`` like any
    other, so "everything that executes has a checked head" holds through
    nesting (ADR-0014; previously a blanket rejection).

Anything the grammar cannot prove literal still fails closed:

  * a parse error or missing token (``root.has_error`` / ``is_missing``);
  * a non-literal redirect target (``> $OUT``, ``> out$N.txt``, ``> $(mktemp)``)
    — the touched path isn't known until runtime;
  * a non-literal head (``$CMD``, ``${x:-rm}``, a quoted/concatenated word).

Command-taking wrappers (``sh -c``, ``xargs``, ``timeout``, ``eval`` …) are NOT
rejected here (they were pre-ADR-0014): each decomposed simple command flows
through the verifier's single-command path, where the interpreter layer
extracts and recursively verifies wrapped payloads and ``shell_interpreter_policy``
governs the opaque ones — exactly the treatment a standalone wrapper gets.

Heredocs (``<<``) and herestrings (``<<<``) feed *stdin data*, not files, so
they are safe as redirections; their bodies are still walked, so a substitution
inside an unquoted heredoc surfaces its inner head like any other. FD
duplications (``2>&1``) and closes (``2>&-``) touch no path and pass.

tree-sitter-bash 0.25.1's GLR parser has a fail-OPEN bug (G-4): it can fuse a
newline statement boundary into a single ``command`` node (``c1\nd1`` parses as
command ``c1`` with argument ``d1``), so a head after the newline would execute
unchecked. A correct POSIX parser (mvdan/sh) never fuses. Rather than fail
closed on every such case, this module *repairs* the parse: it rewrites each
fused newline to an explicit ``;`` (the separator tree-sitter will not fuse,
adjacency-guarded so it never forms ``;;``) and re-parses the whole command,
preserving compound context (``if``/``then``/``else``, loops). A clean re-parse
decomposes correctly; a rewrite that is not valid shell (``;`` is illegal right
after ``then``/``do``/``else``) still fails closed. The repair only ever turns a
former reject into a correct decomposition — never a fail-open (see the G-4
tests and ``_rewrite_fused_newlines``).

tree-sitter-bash is an optional dependency (``opendaisugi[shell]``). When it is
absent, :func:`decompose_command` returns ``ok=False`` with a clear reason, and
the verifier treats an opted-in-but-unparseable command as a hard reject
(fail-closed on a missing capability) rather than silently accepting it.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from functools import lru_cache

from opendaisugi import conformance

# Redirect operators by shell-level effect. Membership decides whether the
# literal destination lands in ``writes`` or ``reads``; any operator in
# neither set (bash keeps growing) fails closed.
_WRITE_REDIRECT_OPS = frozenset({">", ">>", "&>", "&>>", ">|", ">&"})
_READ_REDIRECT_OPS = frozenset({"<", "<&"})
# FD closes touch no path at all.
_FD_CLOSE_OPS = frozenset({">&-", "<&-"})


@dataclass(frozen=True)
class Decomposition:
    """Result of decomposing one shell command.

    ``ok`` is True only when every executing head is literal and every redirect
    target is a literal path (or a pathless fd operation). ``heads`` is then
    every literal command head in order — including heads from inside
    substitutions — and ``commands`` the full source text of each simple
    command, so the caller can re-verify each one through the ordinary
    single-command path (head allowlist, interpreter policy, …). ``reads`` and
    ``writes`` are the literal redirect targets, for the caller's file-scope
    checks. When ``ok`` is False, ``reason`` says why (surfaced in the
    violation).
    """

    ok: bool
    heads: tuple[str, ...] = ()
    commands: tuple[str, ...] = ()
    reads: tuple[str, ...] = ()
    writes: tuple[str, ...] = ()
    reason: str = field(default="")


@lru_cache(maxsize=1)
def _load_parser():
    """Return a tree-sitter bash Parser, or None if the extra isn't installed."""
    try:
        import tree_sitter_bash as tsb
        from tree_sitter import Language, Parser
    except ImportError:
        return None
    return Parser(Language(tsb.language()))


def _literal_text(node) -> str | None:
    """The literal string a destination node denotes, or None if not literal.

    Literal means the path is fully known before execution: a plain ``word``, a
    double-quoted ``string`` whose only content is ``string_content`` (no
    embedded expansion/substitution), or a ``raw_string``. Everything else —
    ``simple_expansion``, ``expansion``, ``concatenation``, a string with
    embedded parts — is runtime-dependent and returns None.
    """
    if node.type == "word":
        return node.text.decode("utf-8", "replace")
    if node.type == "raw_string":
        return node.text.decode("utf-8", "replace")[1:-1]
    if node.type == "string":
        parts = [c for c in node.children if c.type not in ('"',)]
        if all(c.type == "string_content" for c in parts):
            return "".join(c.text.decode("utf-8", "replace") for c in parts)
    return None


def _classify_file_redirect(node) -> tuple[str | None, str | None, str | None]:
    """Classify one ``file_redirect`` node.

    Returns ``(read_path, write_path, reject_reason)`` — exactly one of the
    three is non-None, except the pathless-safe case (all None): an fd
    duplication (``2>&1`` — destination is a ``number``) or an fd close
    (``2>&-``).
    """
    operator: str | None = None
    destination = None
    for child in node.children:
        if child.type == "file_descriptor":
            continue
        if operator is None:
            operator = child.type
            continue
        if destination is not None:
            # tree-sitter-bash files the words after a redirect under it as
            # more destinations. In bash they are the command or its
            # arguments, so a head or a path would go unchecked.
            return (
                None,
                None,
                "ambiguous shell (a redirect with more than one target "
                f"{node.text.decode('utf-8', 'replace')!r})",
            )
        destination = child

    if operator in _FD_CLOSE_OPS and destination is None:
        return None, None, None
    if operator is None or destination is None:
        return (
            None,
            None,
            f"unrecognized shell redirection ({node.text.decode('utf-8', 'replace')!r})",
        )
    if destination.type == "number":
        # ``2>&1`` / ``>&2`` / ``<&0`` — duplicating an fd touches no path.
        if operator in (">&", "<&"):
            return None, None, None
        return (
            None,
            None,
            f"unrecognized shell redirection ({node.text.decode('utf-8', 'replace')!r})",
        )

    path = _literal_text(destination)
    if path is None:
        return (
            None,
            None,
            f"non-literal redirect target ({destination.text.decode('utf-8', 'replace')!r})",
        )
    if operator in _WRITE_REDIRECT_OPS:
        return None, path, None
    if operator in _READ_REDIRECT_OPS:
        return path, None, None
    return None, None, f"unrecognized shell redirection operator ({operator!r})"


# Node types whose spans may legitimately contain a raw newline (quoted text,
# heredoc bodies, and substitutions). A newline anywhere else inside a single
# ``command`` node is not part of that command in bash — it is a statement
# terminator the GLR parser fused into one node (see ``_command_has_bare_newline``).
_MULTILINE_LEGAL_NODES = frozenset(
    {
        "string",
        "raw_string",
        "ansi_c_string",
        "translated_string",
        "command_substitution",
        "process_substitution",
        "arithmetic_expansion",
        "heredoc_body",
        "heredoc_redirect",
    }
)


def _bare_newline_offsets(node, src: bytes) -> list[int]:
    """Byte offsets of statement-terminator newlines fused into a ``command``.

    tree-sitter-bash 0.25.1 can parse ``c1\nd1`` as ONE command (name ``c1``,
    argument ``d1``) without flagging ``has_error`` — the newline, which bash
    treats as a command terminator, is swallowed into the command span. Left
    unchecked, ``d1`` executes but never faces the allowlist (fail-OPEN). This
    returns every raw ``\n``/``\r`` offset inside the command's own span that is
    not within a multiline-legal child (quote/heredoc/substitution) and not a
    backslash line continuation — i.e. the exact points where the fused
    statements must be cut apart. Empty list means no fusion.
    """
    protected: list[tuple[int, int]] = []

    def collect(m) -> None:
        if m.type in _MULTILINE_LEGAL_NODES:
            protected.append((m.start_byte, m.end_byte))
            return
        for child in m.children:
            collect(child)

    collect(node)
    offsets: list[int] = []
    for i in range(node.start_byte, node.end_byte):
        if src[i : i + 1] not in (b"\n", b"\r"):
            continue
        if any(a <= i < b for a, b in protected):
            continue
        if i > 0 and src[i - 1 : i] == b"\\":  # line continuation
            continue
        offsets.append(i)
    return offsets


def _command_has_bare_newline(node, src: bytes) -> bool:
    """True when a ``command`` node carries a fused statement-boundary newline.

    Thin predicate over :func:`_bare_newline_offsets`; kept for the probe/test
    call sites that only ask *whether* fusion occurred, not where.
    """
    return bool(_bare_newline_offsets(node, src))


def _all_fused_newline_offsets(root, src: bytes) -> list[int]:
    """Union of fused-newline offsets across every ``command`` node in a tree."""
    offsets: set[int] = set()

    def walk(node) -> None:
        if node.type == "command":
            offsets.update(_bare_newline_offsets(node, src))
        for child in node.children:
            walk(child)

    walk(root)
    return sorted(offsets)


def _comment_end_offsets(root) -> set[int]:
    """End offsets of ``comment`` nodes — the newline that terminates each ``#``.

    A fused newline at one of these positions must NOT be rewritten to ``;``: a
    ``#`` comment runs to the newline, so replacing that newline would pull the
    following statement into the comment and hide its head — a fail-OPEN that no
    ``has_error`` check catches (``head;# note;sed`` is valid shell, just with
    ``sed`` commented out). Keep such newlines as newlines instead. Found by the
    Go and Lean clients both decomposing more heads than the oracle on a
    comment-bearing multi-block script.
    """
    ends: set[int] = set()

    def walk(node) -> None:
        if node.type == "comment":
            ends.add(node.end_byte)
        for child in node.children:
            walk(child)

    walk(root)
    return ends


def _rewrite_fused_newlines(
    src: bytes, offsets: list[int], comment_ends: frozenset[int] = frozenset()
) -> bytes:
    """Replace each fused newline with ``;`` — the separator tree-sitter won't
    fuse — but with a space where a ``;`` would abut an existing separator, and
    left as a newline where it terminates a ``#`` comment.

    A newline after a trailing ``;`` (or a blank line: two fused newlines in a
    row) would otherwise yield ``;;``, which is a ``case``-only token and a
    syntax error anywhere else — tree-sitter accepts it leniently, real bash
    does not. Emitting a space in that position keeps the statements separated
    by the separator already there, so the rewrite stays valid shell. A newline
    ending a comment (``comment_ends``) is kept verbatim so the comment's own
    terminator survives and the next statement is not swallowed into it.
    """
    cut = set(offsets)
    out = bytearray()
    for i in range(len(src)):
        if i in cut and i not in comment_ends:
            prev = next((c for c in reversed(out) if c not in (0x20, 0x09)), None)
            out.append(0x20 if prev in (ord(";"), ord("&"), ord("|")) else ord(";"))
        else:
            out.append(src[i])
    return bytes(out)


# Splitting at every bare newline strictly reduces the newline count, so a
# fragment can never re-fuse — this bound only trips on a logic bug, loudly.
_MAX_FUSION_SPLIT_DEPTH = 64


def decompose_command(command: str) -> Decomposition:
    """Decompose ``command`` into literal heads and redirect effects, or reject.

    See the module docstring for the exact fail-closed rules. With
    ``OPENDAISUGI_CONFORMANCE_RECORD`` set, every decomposition of a real
    command is appended to the conformance corpus — except parser-unavailable
    results, which describe this environment, not the command.
    """
    result = _decompose(command)
    if result.reason != _PARSER_MISSING_REASON:
        conformance.record_decompose(command, result)
    return result


_PARSER_MISSING_REASON = "shell decomposition parser not installed (opendaisugi[shell])"


def _decompose(command: str, _depth: int = 0) -> Decomposition:
    parser = _load_parser()
    if parser is None:
        return Decomposition(False, reason=_PARSER_MISSING_REASON)

    src = command.encode("utf-8")
    root = parser.parse(src).root_node
    if root.has_error:
        return Decomposition(False, reason="malformed shell (parse error)")

    # G-4 repair: tree-sitter-bash 0.25.1 can fuse a newline statement boundary
    # into a single ``command`` node, so a later head would execute unchecked
    # (fail-OPEN). A correct POSIX parser (mvdan/sh) never fuses. Recover the
    # true decomposition by rewriting each fused bare newline to an explicit
    # ``;`` — the unambiguous separator tree-sitter will not fuse — and
    # re-parsing the WHOLE command, so compound context (if/then/else, loops)
    # is preserved. If the rewrite does not parse cleanly (``;`` is invalid
    # right after ``then``/``do``/``else``), the fusion was genuinely ambiguous
    # to resolve locally: fail closed, exactly as before.
    fused = _all_fused_newline_offsets(root, src)
    if fused:
        if _depth >= _MAX_FUSION_SPLIT_DEPTH:
            raise AssertionError(  # provably unreachable — loud if not
                "fusion-repair recursion exceeded; a rewrite re-fused, which "
                "should be impossible (each pass replaces newlines with ';')"
            )
        rewritten = _rewrite_fused_newlines(src, fused, frozenset(_comment_end_offsets(root)))
        if rewritten == src:
            # Every fused newline terminates a comment; none can be rewritten to
            # ``;`` without burying the following statement in the comment. The
            # fusion can't be resolved locally — fail closed, don't hide a head.
            return Decomposition(
                False,
                reason="ambiguous shell (bare newline inside command — parser statement fusion)",
            )
        if parser.parse(rewritten).root_node.has_error:
            return Decomposition(
                False,
                reason="ambiguous shell (bare newline inside command — parser statement fusion)",
            )
        return _decompose(rewritten.decode("utf-8", "replace"), _depth + 1)

    heads: list[str] = []
    commands: list[str] = []
    reads: list[str] = []
    writes: list[str] = []
    reason: str | None = None

    def visit(node) -> None:
        nonlocal reason
        if reason is not None:
            return
        if node.is_missing:
            reason = "malformed shell (missing token)"
            return
        if node.type == "file_redirect":
            read_path, write_path, reject = _classify_file_redirect(node)
            if reject is not None:
                reason = reject
            elif read_path is not None:
                reads.append(read_path)
            elif write_path is not None:
                writes.append(write_path)
            # Destination fully classified — nothing below needs walking, and a
            # rejected destination must not ALSO contribute heads.
            return
        if node.type == "command":
            name = node.child_by_field_name("name")
            if name is None:
                reason = "command with no resolvable head"
                return
            # A literal head is a single ``word`` child; anything else
            # (simple_expansion $CMD, expansion ${..}, string, concatenation)
            # is not known until runtime.
            if [c.type for c in name.children] != ["word"]:
                reason = f"non-literal command head ({name.text.decode('utf-8', 'replace')!r})"
                return
            head = name.text.decode("utf-8", "replace")
            heads.append(head)
            commands.append(node.text.decode("utf-8", "replace"))
            # Fall through: arguments may hold substitutions whose inner
            # commands must surface too.
        for child in node.children:
            visit(child)
            if reason is not None:
                return

    visit(root)

    if reason is not None:
        return Decomposition(False, reason=reason)
    if not heads:
        return Decomposition(False, reason="no command heads found")
    return Decomposition(
        True,
        heads=tuple(heads),
        commands=tuple(commands),
        reads=tuple(reads),
        writes=tuple(writes),
    )


@dataclass(frozen=True)
class Word:
    """One argument of a simple command. ``literal`` is False when its text
    is known only when the line runs (a variable, a substitution); ``text``
    is then the word as typed."""

    text: str
    literal: bool


@dataclass(frozen=True)
class SimpleCommand:
    """One simple command of a line: its head (None when the head is not
    literal) and its arguments, with no redirect, heredoc body or prefix
    assignment among them. ``text`` is the command as typed. ``assigns``
    holds leading ``NAME=value`` prefix assignments on this command (value
    is None when non-literal), and ``child_env`` holds the sorted literal
    bindings inherited by a child process of this command."""

    head: str | None
    words: tuple[Word, ...]
    text: str
    assigns: tuple[tuple[str, str | None], ...] = ()
    child_env: tuple[tuple[str, str], ...] = ()

    @property
    def argv(self) -> list[str]:
        return [self.head or "", *(w.text for w in self.words)]


@dataclass(frozen=True)
class Line:
    """What a shell line runs: every simple command, the ones inside
    substitutions too, in order. ``ok`` is False only when the parser
    cannot read the line, and ``reason`` then says why."""

    ok: bool
    commands: tuple[SimpleCommand, ...] = ()
    reason: str = ""
    # True when the line is one chain of plain commands joined by && and
    # nothing else runs: a command that fails ends the line, so a failed cd
    # leaves no command to run from the cwd it left (O28).
    and_chain: bool = False
    # Resolved file redirect destinations (excluding fd dups and closes).
    redirects: tuple[Word, ...] = ()
    # Top-level variable assignments evaluated in order.
    assigns: tuple[tuple[str, str | None], ...] = ()
    # True when any heredoc body remains in the parsed line.
    has_heredoc: bool = False
    # True when the first command is a top-level cd preceded only by pure
    # literal top-level assignments and followed by EOF, newline, ; or &&.
    first_cd_sure: bool = False


# A redirect, its target and a heredoc body are data the command reads or
# writes, never one of its words.
_NOT_WORDS = frozenset(
    {"file_redirect", "heredoc_redirect", "herestring_redirect", "variable_assignment"}
)
_DECL_KEYWORDS = frozenset({"export", "readonly", "declare", "typeset"})
_SCOPED_NODES = frozenset({"subshell", "pipeline", "command_substitution", "process_substitution"})
# Local shells and transparent wrappers that inherit the caller's environment
# into an extracted payload. Remote/user-switching wrappers (ssh, su, sudo,
# doas, tmux, xargs) are deliberately excluded.
_LOCAL_ENV_HEADS = frozenset(
    {
        "sh",
        "bash",
        "zsh",
        "dash",
        "ksh",
        "fish",
        "csh",
        "tcsh",
        "env",
        "timeout",
        "nice",
        "ionice",
        "stdbuf",
        "time",
        "command",
        "nohup",
        "setsid",
        "find",
    }
)
# Loop values past this many are not unrolled; the loop variable stays unknown.
_MAX_LOOP_VALUES = 64
_UNESCAPE = __import__("re").compile(r"\\(.)", __import__("re").S)


def _text(node) -> str:
    return node.text.decode("utf-8", "replace")


def _var_name(node) -> str | None:
    """The name a plain ``$NAME`` or ``${NAME}`` reads, else None."""
    kids = [c for c in node.children if c.type not in ("$", "${", "}")]
    if len(kids) == 1 and kids[0].type == "variable_name":
        return _text(kids[0])
    return None


def _word_text(
    node, env: dict[str, str], *, tilde: bool = True, allow_bare_tilde: bool = True
) -> str | None:
    """The text a word node stands for, or None when it is known only at run
    time. A plain variable bound in env (a loop value, an earlier
    ``NAME=value`` statement) reads as its value. When HOME is explicitly
    bound in env, an unquoted leading ``~`` or ``~/...`` reads as that HOME."""
    t = node.type
    if t == "word":
        # A backslash-newline joins two lines into one word; any other
        # backslash quotes the character after it.
        raw = _text(node)
        text = _UNESCAPE.sub(r"\1", raw.replace("\\\n", ""))
        if tilde and "HOME" in env:
            if allow_bare_tilde and raw == "~":
                return env["HOME"]
            if raw.startswith("~/"):
                return env["HOME"] + text[1:]
        return text
    if t in ("number",):
        return _text(node)
    if t == "raw_string":
        return _text(node)[1:-1]
    if t in ("simple_expansion", "expansion"):
        name = _var_name(node)
        return env.get(name) if name is not None else None
    if t == "string":
        out = []
        for c in node.children:
            if c.type == '"':
                continue
            if c.type == "string_content":
                out.append(_text(c))
                continue
            v = (
                _word_text(c, env, tilde=False, allow_bare_tilde=False)
                if c.type in ("simple_expansion", "expansion")
                else None
            )
            if v is None:
                return None
            out.append(v)
        return "".join(out)
    if t == "concatenation":
        kids = node.children
        parts = [
            _word_text(
                c,
                env,
                tilde=(tilde and idx == 0),
                allow_bare_tilde=(allow_bare_tilde and idx == 0 and len(kids) == 1),
            )
            for idx, c in enumerate(kids)
        ]
        return None if any(x is None for x in parts) else "".join(parts)
    return None


def _top_level(node) -> bool:
    """True when node stands at top level of the line (program or list of
    program), outside any subshell, pipeline, substitution or function."""
    p = node.parent
    while p is not None and p.type == "list":
        p = p.parent
    return p is not None and p.type == "program"


def _plain_declaration(node) -> bool:
    """True for a top-level ``export``, ``readonly``, ``declare`` or
    ``typeset`` statement with no option flags (no ``-n``, ``-f``, ``-i``,
    ``-a``, ``-A`` etc.)."""
    if node.type != "declaration_command" or not _top_level(node):
        return False
    kids = node.children
    if not kids or kids[0].type not in _DECL_KEYWORDS:
        return False
    for c in kids[1:]:
        if c.type == "word":
            s = _text(c)
            if s.startswith(("-", "+")):
                return False
    return True


def _binds(node) -> bool:
    """True when a ``NAME=value`` statement sets NAME for the commands after
    it: it stands on its own in the line (or in a plain top-level export /
    readonly / declare / typeset), outside any subshell, pipeline,
    substitution or function, whose assignments do not reach the rest."""
    if _top_level(node):
        return True
    p = node.parent
    return p is not None and _plain_declaration(p)


def _preorder(root):
    """Every node under root, root first, left to right, with no recursion."""
    stack = [root]
    while stack:
        n = stack.pop()
        yield n
        stack.extend(reversed(n.children))


def _fused_offsets(root, src: bytes) -> list[int]:
    """_all_fused_newline_offsets with no recursion: the newlines inside a
    ``command`` node that no quote, heredoc or substitution holds and no
    backslash continues."""
    offsets: set[int] = set()
    for node in _preorder(root):
        if node.type != "command":
            continue
        protected: list[tuple[int, int]] = []
        stack = [node]
        while stack:
            m = stack.pop()
            if m.type in _MULTILINE_LEGAL_NODES:
                protected.append((m.start_byte, m.end_byte))
                continue
            stack.extend(reversed(m.children))
        for i in range(node.start_byte, node.end_byte):
            if src[i : i + 1] not in (b"\n", b"\r"):
                continue
            if any(a <= i < b for a, b in protected):
                continue
            if i > 0 and src[i - 1 : i] == b"\\":
                continue
            offsets.add(i)
    return sorted(offsets)


def _loop_parts(node):
    """A ``for`` loop's variable, its values and its body, read from the
    order of its children: ``for NAME in VALUE... ; do BODY done``. The
    values are None when the loop has no ``in`` (it runs over ``$@``)."""
    kids = node.children
    var = next((c for c in kids if c.type == "variable_name"), None)
    body = next((c for c in kids if c.type == "do_group"), None)
    types = [c.type for c in kids]
    if "in" not in types or body is None:
        return var, None, body
    start = types.index("in") + 1
    end = kids.index(body)
    values = [c for c in kids[start:end] if c.type not in (";", "\n", "&")]
    return var, values, body


def _redirect_dest(node):
    """The destination child of a ``file_redirect``, or None for fd dups/closes."""
    operator = None
    dest = None
    for c in node.children:
        if c.type == "file_descriptor":
            continue
        if operator is None:
            operator = c.type
            continue
        if dest is not None:
            return None
        dest = c
    if dest is None or dest.type == "number":
        return None
    return dest


def _pure_assign_node(node) -> bool:
    """True when node is a pure top-level assignment (or plain declaration)
    that contains no command or process substitution."""
    if node.type != "variable_assignment" and not _plain_declaration(node):
        return False
    for n in _preorder(node):
        if n.type in ("command", "command_substitution", "process_substitution"):
            return False
    return True


def _first_cd_sure(root, src: bytes) -> bool:
    """True when the first statement that runs in the line is a top-level
    ``cd`` command, preceded at top level only by pure literal assignments
    (joined by newline, ``;`` or ``&&``), and followed immediately by EOF,
    newline, ``;`` (not ``;;``) or ``&&``."""
    # Flatten top-level program statements joined by ;, \n or &&.
    stmts: list = []
    stack = list(reversed(root.children))
    while stack:
        n = stack.pop()
        if n.type in (";", "\n", "comment"):
            continue
        if n.type == "list":
            kids = n.children
            if len(kids) != 3 or kids[1].type not in (";", "\n", "&&"):
                return False
            stack.append(kids[2])
            stack.append(kids[0])
            continue
        stmts.append(n)
    for st in stmts:
        if _pure_assign_node(st):
            continue
        if st.type != "command":
            return False
        # Must have no leading prefix assignments on the cd itself.
        if any(c.type == "variable_assignment" for c in st.children):
            return False
        name = st.child_by_field_name("name")
        if name is None or _text(name) != "cd":
            return False
        tail = src[st.end_byte :].decode("utf-8", "replace").lstrip(" \t")
        if tail == "" or tail.startswith(("\n", "&&")):
            return True
        return tail.startswith(";") and not tail.startswith(";;")
    return False


def env_child_env(cmd: SimpleCommand) -> dict[str, str]:
    """The literal environment bindings a child process of ``cmd`` inherits.

    Starts from ``cmd.child_env`` (exported top-level assignments plus prefix
    ``NAME=value`` assignments on ``cmd``). For ``env``, applies ``-i`` /
    ``--ignore-environment`` / ``-`` (clear), ``-u`` / ``--unset`` (remove),
    and leading literal ``NAME=value`` arguments; ``-S`` or an unknown long
    option fails closed with an empty dict. Remote or privilege-changing
    wrappers (ssh, su, sudo, doas, tmux, xargs) inherit nothing."""
    from opendaisugi.interpreter_parse import _ENV_LONG, _ENV_VALUE_SHORT, resolve_long

    base = (cmd.head or "").rsplit("/", 1)[-1]
    if base not in _LOCAL_ENV_HEADS:
        return {}
    out = dict(cmd.child_env)
    if base != "env":
        return out
    words = cmd.words
    i = 0
    n = len(words)
    while i < n:
        w = words[i]
        t = w.text
        if not w.literal and (t.startswith("-") or "=" not in t):
            return {}
        if t == "--":
            break
        if t == "-":
            out.clear()
            i += 1
            continue
        if t.startswith("--"):
            got = resolve_long(t, _ENV_LONG)
            if got is None:
                return {}
            name, value, kind = got
            if name == "--split-string":
                return {}
            if name == "--ignore-environment":
                out.clear()
                i += 1
                continue
            if name == "--unset":
                if value is not None:
                    out.pop(value, None)
                    i += 1
                elif i + 1 < n:
                    if words[i + 1].literal:
                        out.pop(words[i + 1].text, None)
                    else:
                        out.clear()
                    i += 2
                else:
                    i += 1
                continue
            i += 2 if kind == "v" and value is None else 1
            continue
        if t.startswith("-"):
            skip = 1
            for j, c in enumerate(t[1:], 1):
                if c == "i":
                    out.clear()
                    continue
                if c not in _ENV_VALUE_SHORT:
                    continue
                rest = t[j + 1 :]
                if c == "S":
                    return {}
                if c == "u":
                    if rest:
                        out.pop(rest, None)
                        skip = 1
                    elif i + 1 < n:
                        if words[i + 1].literal:
                            out.pop(words[i + 1].text, None)
                        else:
                            out.clear()
                        skip = 2
                    else:
                        skip = 1
                else:
                    skip = 1 if rest else 2
                break
            i += skip
            continue
        if "=" in t and not t.startswith("="):
            k, v = t.split("=", 1)
            if w.literal:
                out[k] = v
            else:
                out.pop(k, None)
            i += 1
            continue
        break
    return out


def env_command_index(words: tuple[Word, ...]) -> int:
    """Index of the wrapped command in ``env``'s ``words``, or ``len(words)``."""
    from opendaisugi.interpreter_parse import _ENV_LONG, _ENV_VALUE_SHORT, resolve_long

    i = 0
    n = len(words)
    while i < n:
        t = words[i].text
        if t == "--":
            return i + 1
        if t == "-":
            i += 1
            continue
        if t.startswith("--"):
            got = resolve_long(t, _ENV_LONG)
            if got is None:
                return n
            name, value, kind = got
            if name == "--split-string":
                return n
            i += 2 if kind == "v" and value is None else 1
            continue
        if t.startswith("-"):
            skip = 1
            for j, c in enumerate(t[1:], 1):
                if c not in _ENV_VALUE_SHORT:
                    continue
                if c == "S":
                    return n
                skip = 1 if t[j + 1 :] else 2
                break
            i += skip
            continue
        if "=" in t and not t.startswith("="):
            i += 1
            continue
        return i
    return n


def read_line(command: str, initial_env: dict[str, str] | None = None) -> Line:
    """Read what a shell line runs. See :func:`_read_line`. tree-sitter-bash
    splits a word at a backslash-newline, which bash joins: ``dai\\<newline>sugi``
    is the one word ``daisugi`` to bash. So a line that holds one is also
    read with every backslash-newline removed, and the commands of both
    readings are given."""
    first = _read_line(command, initial_env)
    if "\\\n" not in command:
        return first
    joined = _read_line(command.replace("\\\n", ""), initial_env)
    # The joined reading is the one bash makes, so when it cannot be read the
    # line cannot be read.
    if not joined.ok or not first.ok:
        return joined
    seen = {c.text for c in first.commands}
    extra = tuple(c for c in joined.commands if c.text not in seen)
    rseen = {r.text for r in first.redirects}
    rextra = tuple(r for r in joined.redirects if r.text not in rseen)
    return Line(
        True,
        commands=first.commands + extra,
        and_chain=first.and_chain and joined.and_chain,
        redirects=first.redirects + rextra,
        assigns=first.assigns or joined.assigns,
        has_heredoc=first.has_heredoc or joined.has_heredoc,
        first_cd_sure=first.first_cd_sure and joined.first_cd_sure,
    )


def _read_line(command: str, initial_env: dict[str, str] | None = None) -> Line:
    """Read what a shell line runs, with the same bash grammar and G-4 repair
    as :func:`decompose_command`, for the warden's rules that ask which
    commands run with which words.

    Unlike :func:`decompose_command` it does not give up on a redirect target
    it cannot place: a rule that asks what runs has no use for the target. A
    heredoc body, a redirect and a quoted word are data. A ``for`` loop over
    literal words is read once per word, with the loop variable bound, and
    an earlier ``NAME=value`` statement (or plain ``export``/``readonly``/
    ``declare``/``typeset``) binds NAME for the commands after it.

    The walk keeps its own stack, so a line nested as deep as the parser
    allows is read, not refused for Python's recursion limit, and the Go
    and Rust ports give the same answer with no frame count.
    """
    parser = _load_parser()
    if parser is None:
        return Line(False, reason=_PARSER_MISSING_REASON)
    src = command.encode("utf-8")
    for _ in range(_MAX_FUSION_SPLIT_DEPTH):
        root = parser.parse(src).root_node
        if root.has_error:
            return Line(False, reason="malformed shell (parse error)")
        fused = _fused_offsets(root, src)
        if not fused:
            break
        ends = frozenset(n.end_byte for n in _preorder(root) if n.type == "comment")
        rewritten = _rewrite_fused_newlines(src, fused, ends)
        if rewritten == src or parser.parse(rewritten).root_node.has_error:
            return Line(
                False,
                reason="ambiguous shell (bare newline inside command — parser statement fusion)",
            )
        src = rewritten
    else:  # pragma: no cover - each pass removes newlines
        return Line(False, reason="ambiguous shell (fusion repair did not settle)")

    out: list[SimpleCommand] = []
    redirects: list[Word] = []
    line_assigns: list[tuple[str, str | None]] = []
    has_heredoc = False

    def command_node(node, env: dict[str, str], exported: set[str]) -> None:
        name = node.child_by_field_name("name")
        head = None
        if name is not None and len(name.children) == 1:
            head = _word_text(name.children[0], env)
        words: list[Word] = []
        assigns: list[tuple[str, str | None]] = []
        seen_name = False
        for c in node.children:
            if name is not None and c == name:
                seen_name = True
                continue
            if not seen_name:
                if c.type == "variable_assignment":
                    kids = c.children
                    if kids and kids[0].type == "variable_name":
                        val = kids[2] if len(kids) > 2 else None
                        v = _word_text(val, env) if val is not None else ""
                        assigns.append((_text(kids[0]), v))
                continue
            if c.type in _NOT_WORDS:
                continue
            v = _word_text(c, env)
            words.append(Word(v if v is not None else _text(c), v is not None))
        cenv = {k: env[k] for k in exported if k in env}
        for k, v in assigns:
            if v is None:
                cenv.pop(k, None)
            else:
                cenv[k] = v
        out.append(
            SimpleCommand(
                head,
                tuple(words),
                _text(node),
                tuple(assigns),
                tuple(sorted(cenv.items())),
            )
        )

    # Each stack entry is a node to read with its bindings, or a binding to
    # make once the nodes before it are read.
    start_env = dict(initial_env) if initial_env else {}
    start_exp = set(start_env)
    stack: list[tuple] = [("node", root, start_env, start_exp)]
    while stack:
        item = stack.pop()
        if item[0] == "bind":
            _, env, exported, name, value, is_export = item
            if value is None:
                env.pop(name, None)
                exported.discard(name)
            else:
                env[name] = value
                if is_export or name == "HOME":
                    exported.add(name)
            continue
        if item[0] == "mark_export":
            _, env, exported, name = item
            if name in env:
                exported.add(name)
            continue
        _, node, env, exported = item
        if node.is_missing:
            return Line(False, reason="malformed shell (missing token)")
        todo: list[tuple] = []
        if node.type == "for_statement":
            var, values, body = _loop_parts(node)
            texts = [_word_text(v, env) for v in values] if values else []
            if (
                var is not None
                and body is not None
                and values
                and len(values) <= _MAX_LOOP_VALUES
                and all(t is not None and not any(ch in t for ch in "*?[") for t in texts)
            ):
                todo = [("node", v, env, exported) for v in values]
                todo += [("node", body, {**env, _text(var): t}, set(exported)) for t in texts]
            else:
                inner = dict(env)
                inner_exp = set(exported)
                if var is not None:
                    inner.pop(_text(var), None)
                    inner_exp.discard(_text(var))
                todo = [("node", c, inner, inner_exp) for c in node.children]
        elif node.type == "declaration_command":
            kids = node.children
            if _plain_declaration(node):
                is_exp = bool(kids and kids[0].type == "export")
                for c in kids:
                    todo.append(("node", c, env, exported))
                    if is_exp and c.type == "variable_name":
                        todo.append(("mark_export", env, exported, _text(c)))
            else:
                todo = [("node", c, env, exported) for c in kids]
                for c in kids:
                    if c.type == "variable_name":
                        todo.append(("bind", env, exported, _text(c), None, False))
                    elif (
                        c.type == "variable_assignment"
                        and c.children
                        and c.children[0].type == "variable_name"
                    ):
                        todo.append(("bind", env, exported, _text(c.children[0]), None, False))
        elif node.type == "unset_command":
            kids = node.children
            todo = [("node", c, env, exported) for c in kids]
            for c in kids:
                if c.type == "variable_name":
                    todo.append(("bind", env, exported, _text(c), None, False))
        elif node.type in _SCOPED_NODES:
            inner = dict(env)
            inner_exp = set(exported)
            todo = [("node", c, inner, inner_exp) for c in node.children]
        elif node.type == "variable_assignment":
            kids = node.children
            todo = [("node", c, env, exported) for c in kids]
            if kids and kids[0].type == "variable_name":
                vname = _text(kids[0])
                if _binds(node):
                    value = kids[2] if len(kids) > 2 else None
                    v = _word_text(value, env) if value is not None else ""
                    line_assigns.append((vname, v))
                    p = node.parent
                    is_exp = bool(
                        p is not None
                        and p.type == "declaration_command"
                        and p.children
                        and p.children[0].type == "export"
                    )
                    todo.append(("bind", env, exported, vname, v, is_exp))
                elif node.parent is None or node.parent.type != "command":
                    todo.append(("bind", env, exported, vname, None, False))
        else:
            if node.type == "command":
                command_node(node, env, exported)
            elif node.type == "file_redirect":
                dest = _redirect_dest(node)
                if dest is not None:
                    v = _word_text(dest, env)
                    redirects.append(Word(v if v is not None else _text(dest), v is not None))
            elif node.type == "heredoc_body":
                has_heredoc = True
            # A command's words may hold substitutions, whose commands run too.
            todo = [("node", c, env, exported) for c in node.children]
        stack.extend(reversed(todo))
    return Line(
        True,
        commands=tuple(out),
        and_chain=_and_chain(root, len(out)),
        redirects=tuple(redirects),
        assigns=tuple(line_assigns),
        has_heredoc=has_heredoc,
        first_cd_sure=_first_cd_sure(root, src),
    )


# --- the data a line writes ------------------------------------
#
# The warden's standing rules judge what a line touches. Words in data the
# line writes are not a path it touches: the body of ``cat > f <<EOF`` and
# the words of ``echo "..." > f`` are text, as the content of a Write call
# is. ``dataless`` gives the line with that data cut out, and the standing
# rules read that line. The data is cut only where it can be nothing but
# data:
#
# - a heredoc body fed to ``cat`` or ``tee``, and the arguments of ``echo``
#   and ``printf`` (not ``printf -v``, which sets a variable);
# - when the command's output goes to the terminal, a file named by a plain
#   word (not under /dev/ or /proc/, except /dev/null), or fd 1 or 2, and to
#   no pipe, substitution or other redirect;
# - when the cut part holds no command or process substitution, which runs;
# - and when the line holds no function, process substitution, ``exec``,
#   ``eval``, ``source``, ``.``, ``coproc`` or ``alias``, no backslash-newline
#   and no fused newline, each of which can turn data into code. Such a line,
#   or one the parser cannot read, is judged whole, as before.
#
# A heredoc fed to an interpreter (``python3 - <<EOF``) is code and is never
# cut. A file the line writes and a later line runs is not seen here, as a
# file a Write call makes and a later call runs is not.

_BODY_SINKS = frozenset({"cat", "tee"})
_ARG_SINKS = frozenset({"echo", "printf"})
_PLAIN_OUT_OPS = frozenset({">", ">>", ">|", "&>", "&>>"})
_HEREDOC_PARTS = frozenset({"<<", "<<-", "heredoc_start", "heredoc_body", "heredoc_end"})
_CODE_NODES = frozenset({"command_substitution", "process_substitution"})
_NO_DATA_HEADS = frozenset({"exec", "eval", "source", ".", "coproc", "alias"})
_ARG_TYPES = frozenset(
    {
        "word",
        "string",
        "raw_string",
        "concatenation",
        "ansi_c_string",
        "number",
        "simple_expansion",
        "expansion",
        "translated_string",
    }
)


def _has_code(node) -> bool:
    """True when bash would run something while it expands node: a command
    or process substitution, or any arithmetic, which expands a variable's
    value and so can reach a $(...) in it. Only a plain $name or ${name}
    stays data (the security review)."""
    for n in _preorder(node):
        if n.type in _CODE_NODES or n.type == "arithmetic_expansion":
            return True
        if n.type == "expansion" and [c.type for c in n.children] != ["${", "variable_name", "}"]:
            return True
    return False


def _plain_redirect(node) -> bool:
    """True for a redirect that sends output to fd 1 or 2 or to a plain
    file, or that is a plain heredoc."""
    if node.type == "heredoc_redirect":
        for c in node.children:
            if c.type not in _HEREDOC_PARTS and not _plain_redirect(c):
                return False
        return True
    if node.type != "file_redirect":
        return False
    kids = [c for c in node.children if c.type != "file_descriptor"]
    if len(kids) != 2:
        return False
    op, dest = kids[0].type, kids[1]
    text = _text(dest)
    if op == ">&":
        return dest.type in ("number", "word") and text in ("1", "2")
    if op not in _PLAIN_OUT_OPS or dest.type != "word":
        return False
    return text == "/dev/null" or not text.startswith(("/dev/", "/proc/"))


def _data_place(cmd) -> bool:
    """True when a command's output goes nowhere that runs it: no pipe, no
    substitution, and only plain redirects on it and around it."""
    node = cmd
    while node is not None:
        if node.type in ("pipeline", "command_substitution", "process_substitution"):
            return False
        if node.type == "redirected_statement":
            for c in node.children:
                if c.type in ("file_redirect", "heredoc_redirect", "herestring_redirect"):
                    if not _plain_redirect(c):
                        return False
        node = node.parent
    return True


def dataless(command: str) -> str:
    """The line with the data it writes cut out. See the notes above. The
    line comes back whole when the parser is missing or cannot read it, or
    when it holds anything that can turn data into code."""
    parser = _load_parser()
    if parser is None or "\\\n" in command:
        return command
    try:
        src = command.encode("utf-8")
    except UnicodeEncodeError:
        # A lone surrogate: the rules that read the line refuse it whole.
        return command
    root = parser.parse(src).root_node
    if root.has_error or _fused_offsets(root, src):
        return command
    nodes = list(_preorder(root))
    for n in nodes:
        if n.is_missing or n.type in ("function_definition", "process_substitution"):
            return command
        if n.type == "command":
            name = n.child_by_field_name("name")
            if name is not None and _text(name) in _NO_DATA_HEADS:
                return command
    cuts: list[tuple[int, int, bytes]] = []
    for n in nodes:
        if n.type != "command":
            continue
        name = n.child_by_field_name("name")
        if name is None or [c.type for c in name.children] != ["word"]:
            continue
        head = _text(name)
        if head == "sed":
            # A script of plain s commands writes data; it never runs.
            if not _data_place(n):
                continue
            args = [c for c in n.children if c != name and c.type in _ARG_TYPES]
            if any(_sed_reads_a_script_file(_text(a)) for a in args if a.type == "word"):
                continue
            for a in _sed_scripts(args):
                if a.type == "raw_string" and _sed_data(_text(a)[1:-1]):
                    cuts.append((a.start_byte, a.end_byte, b"''"))
            continue
        if head in _GREP_HEADS:
            # A pattern is matched, never run and never stored: grep keeps
            # it in its argv alone (cmd-2cee24265d08179f). grep prints lines
            # that hold its text, so only output that reaches the terminal
            # through plain filters lets it be cut.
            if "POSIXLY_CORRECT" in command or not _print_place(n):
                continue
            args = [c for c in n.children if c != name and c.type in _ARG_TYPES]
            for a in _grep_patterns(args) or []:
                if not _has_code(a):
                    cuts.append((a.start_byte, a.end_byte, b"''"))
            continue
        if head not in _BODY_SINKS and head not in _ARG_SINKS:
            continue
        if not _data_place(n):
            continue
        if head in _ARG_SINKS:
            args = [c for c in n.children if c != name and c.type in _ARG_TYPES]
            if head == "printf" and any(_text(a).startswith("-v") for a in args):
                continue
            for a in args:
                if not _has_code(a):
                    cuts.append((a.start_byte, a.end_byte, b"''"))
            continue
        stmt = _redirect_owner(n)
        if stmt is None:
            continue
        for r in stmt.children:
            if r.type != "heredoc_redirect" or not _plain_redirect(r):
                continue
            for body in r.children:
                if body.type == "heredoc_body" and not _has_code(body):
                    cuts.append((body.start_byte, body.end_byte, b""))
    if not cuts:
        return command
    out = src
    for start, end, put in sorted(cuts, reverse=True):
        out = out[:start] + put + out[end:]
    return out.decode("utf-8", "replace")


# The shells: each runs the line after -c, a script file, or its input.
SHELL_HEADS = frozenset({"sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh"})
# Programs that run what they read as a shell line, whatever their words say.
_RUNS_INPUT = frozenset({"ssh", "su", "at", "batch", "crontab", "eval", "xargs"})
_READS_A_FILE = frozenset({"source", "."})
# A shell's options that take the next word.
_SHELL_VALUE_OPTIONS = frozenset({"-o", "+o", "-O", "+O", "--rcfile", "--init-file"})


def shell_c_at(argv: list[str], i: int) -> tuple[list[str], int] | None:
    """The lines a shell at argv[i] may run with ``-c``, and the index of the
    last word that holds one, or None. A shell reads every option before it
    takes the line, so ``-cx LINE``, ``-c -x LINE``, ``-co pipefail LINE``
    ``-c -- LINE`` and ``-c - LINE`` all run LINE. Letters after the ``c`` are options to
    bash and a line to fish, so both readings are given."""
    for j in range(i + 1, len(argv)):
        tok = argv[j]
        if len(tok) < 2 or tok[0] != "-" or tok[1] == "-" or "c" not in tok:
            continue
        at = tok.index("c")
        if tok[1:at] and not tok[1:at].isalpha():
            continue
        rest = tok[at + 1 :]
        if rest and not rest.isalpha():
            return [rest], j
        lines = [rest] if rest else []
        # The words -o and -O take come before the line.
        owed = tok.count("o") + tok.count("O")
        for k in range(j + 1, len(argv)):
            w = argv[k]
            if owed:
                owed -= 1
            elif w in ("--", "-"):
                k += 1
                return ([*lines, argv[k]], k) if k < len(argv) else (lines, j)
            elif len(w) > 1 and w[0] in "-+":
                if w in ("--rcfile", "--init-file"):
                    owed = 1
                elif w[1] != "-":
                    owed = w.count("o") + w.count("O")
            else:
                return [*lines, w], k
        return (lines, j) if lines else None
    return None


def _shell_reads_input(words: list[str | None], i: int) -> bool:
    """True when the shell at words[i] may run its input: it has no line of
    its own after -c, and no script file. A word known only at run time
    (None) is a script file there, as ``bash $S/x.sh`` is."""
    got = shell_c_at([w if w is not None else "$" for w in words], i)
    if got is not None:
        lines, at = got
        if words[at] is None:
            return True  # its line is built when it runs, from the input or not
        named = {w.rsplit("/", 1)[-1] for line in lines for w in line.split()}
        return bool(named & (SHELL_HEADS | _RUNS_INPUT | _READS_A_FILE))
    skip = False
    for w in words[i + 1 :]:
        if skip:
            skip = False
        elif w is None:
            return False
        elif w in _SHELL_VALUE_OPTIONS:
            skip = True
        elif w == "-" or (w[:1] == "-" and w[1:2] != "-" and "s" in w):
            return True
        elif w[:1] not in ("-", "+"):
            return w.startswith(("/dev/", "/proc/"))
    return True


def _runs_input(node) -> bool:
    """True when a command may run text the line gives it: a shell with no
    line or script of its own, wherever it stands among the words, a process
    substitution a shell or ``source`` reads, or a _RUNS_INPUT program."""
    name = node.child_by_field_name("name")
    if name is None or not name.children:
        return False
    words: list[str | None] = [_word_text(name.children[0], {})]
    sub = False
    for c in node.children:
        if c == name or c.type in _NOT_WORDS:
            continue
        sub = sub or c.type == "process_substitution"
        words.append(_word_text(c, {}) if c.type in _ARG_TYPES else None)
    if words[0] in _READS_A_FILE:
        return sub or any(w is not None and w.startswith(("/dev/", "/proc/")) for w in words)
    seen_shell = False
    for i, w in enumerate(words):
        if w is None:
            continue
        base = w.rsplit("/", 1)[-1]
        if base in _RUNS_INPUT:
            return True
        if base in SHELL_HEADS and not seen_shell:
            # The words after the first shell are its own.
            seen_shell = True
            if sub or _shell_reads_input(words, i):
                return True
    return False


def shell_feeds(command: str) -> list[str]:
    """The texts this line may give a shell to run: every heredoc body and
    here-string, and what ``echo`` and ``printf`` print. Empty when no
    command here runs its input. Which text reaches which command is not
    worked out (a pipe, a group or ``tee`` can each carry it): all of them
    are given, and the reader asks what each would run. A text the parser
    cannot read whole is given line by line, as a shell runs the lines
    before its first error. A file the line writes and then runs is not
    seen, as in ``dataless``."""
    if "<<" not in command and "echo" not in command and "printf" not in command:
        return []
    parser = _load_parser()
    if parser is None:
        return []
    try:
        src = command.encode("utf-8")
    except UnicodeEncodeError:
        return []
    root = parser.parse(src).root_node
    if root.has_error:
        return []
    nodes = list(_preorder(root))
    if not any(n.type == "command" and _runs_input(n) for n in nodes):
        return []
    texts: list[str] = []
    for n in nodes:
        if n.type == "heredoc_body":
            texts.append(_text(n))
        elif n.type == "herestring_redirect":
            for c in n.children:
                if c.type in _ARG_TYPES:
                    w = _word_text(c, {})
                    texts.append(w if w is not None else _text(c))
        elif n.type == "command":
            name = n.child_by_field_name("name")
            if name is None or _text(name) not in _ARG_SINKS:
                continue
            said = []
            for a in n.children:
                if a != name and a.type in _ARG_TYPES:
                    w = _word_text(a, {})
                    said.append(w if w is not None else _text(a))
            if len(said) > 1:
                texts.extend(w for w in said if " " in w)
            texts.append(" ".join(said))
    out: list[str] = []
    for t in texts:
        if not t.strip():
            continue
        if read_line(t).ok:
            out.append(t)
        else:
            out.extend(ln for ln in t.split("\n") if ln.strip())
    return out


_GREP_HEADS = frozenset({"grep", "egrep", "fgrep"})
# grep's short options with no value, and those that take one.
_GREP_SHORT_FLAGS = frozenset("EFGPiyvwxcLloqsbHhnTZzaIrRUV0123456789")
_GREP_SHORT_VALUE = frozenset("efmABCdD")
# grep's long options that take a value, and those that take none.
_GREP_LONG_VALUE = frozenset(
    {
        "--regexp",
        "--file",
        "--max-count",
        "--after-context",
        "--before-context",
        "--context",
        "--directories",
        "--devices",
        "--include",
        "--exclude",
        "--exclude-dir",
        "--exclude-from",
        "--label",
        "--binary-files",
        "--group-separator",
    }
)
_GREP_LONG_FLAGS = frozenset(
    {
        "--recursive",
        "--dereference-recursive",
        "--line-number",
        "--ignore-case",
        "--no-ignore-case",
        "--invert-match",
        "--word-regexp",
        "--line-regexp",
        "--count",
        "--files-with-matches",
        "--files-without-match",
        "--only-matching",
        "--quiet",
        "--silent",
        "--no-messages",
        "--byte-offset",
        "--with-filename",
        "--no-filename",
        "--initial-tab",
        "--null",
        "--null-data",
        "--text",
        "--extended-regexp",
        "--fixed-strings",
        "--basic-regexp",
        "--perl-regexp",
        "--color",
        "--colour",
        "--no-group-separator",
        "--line-buffered",
        "--binary",
    }
)
# Node types bash passes to grep as one word, unchanged in number: a plain
# word or number, or a quoted string.
_ONE_WORD = frozenset({"word", "number", "raw_string", "string", "ansi_c_string"})
_UNQUOTED_EXPANSIONS = frozenset({"simple_expansion", "expansion", "command_substitution"})


# Filters that print what they read and act on nothing: no option of
# theirs writes a file or runs a command.
_PRINT_FILTERS = frozenset({"grep", "egrep", "fgrep", "head", "tail", "wc", "cut", "tr"})


def _terminal_redirect(node) -> bool:
    """True for a redirect that reads a file, joins fd 2 to fd 1 (or 1 to
    2), or sends output to /dev/null: none of them puts output in a file
    a later command could read."""
    if node.type != "file_redirect":
        return False
    kids = [c for c in node.children if c.type != "file_descriptor"]
    if len(kids) != 2:
        return False
    op, text = kids[0].type, _text(kids[1])
    if op == "<":
        return True
    if op == ">&":
        return text in ("1", "2")
    return text == "/dev/null"


def _print_place(cmd) -> bool:
    """True when a command's output reaches only the terminal: through a
    pipe of plain filters (_PRINT_FILTERS) at most, with no redirect into a
    file, and in no substitution."""
    node = cmd
    while node is not None:
        if node.type in ("command_substitution", "process_substitution"):
            return False
        if node.type == "redirected_statement":
            for c in node.children:
                if c.type in ("file_redirect", "heredoc_redirect", "herestring_redirect"):
                    if not _terminal_redirect(c):
                        return False
        if node.type == "pipeline":
            for c in node.children:
                if c.type in ("|", "|&"):
                    continue
                inner = c
                if c.type == "redirected_statement":
                    for r in c.children:
                        if r.type in ("file_redirect", "heredoc_redirect", "herestring_redirect"):
                            if not _terminal_redirect(r):
                                return False
                    inner = c.child_by_field_name("body")
                if inner is None or inner.type != "command":
                    return False
                name = inner.child_by_field_name("name")
                if name is None or [k.type for k in name.children] != ["word"]:
                    return False
                if _text(name) not in _PRINT_FILTERS:
                    return False
        node = node.parent
    return True


def _grep_patterns(args: list) -> list:
    """The pattern operands of a grep call: each operand of -e or
    --regexp, or, with neither and no -f, the first operand that is not an
    option. A pattern file (-f, --file) and each file operand are never a
    pattern. Anything that can change which word is which before grep sees
    it (an unquoted expansion, a brace, a backslash, a quoted option, an
    option grep may not know) gives no pattern, and the line is judged
    whole. A pattern word that a glob could split stays too."""
    pats, operands = [], []
    has_e = has_f = False
    opts = True
    i = 0
    while i < len(args):
        a = args[i]
        word = _text(a)
        if a.type in _UNQUOTED_EXPANSIONS or (
            a.type == "concatenation" and any(c.type in _UNQUOTED_EXPANSIONS for c in a.children)
        ):
            return []
        if a.type not in ("word", "number"):
            if opts and word.lstrip("'\"$").startswith("-"):
                return []
            operands.append(a)
            i += 1
            continue
        if word.startswith("\\") or "{" in word:
            return []
        if opts and word == "--":
            opts = False
        elif opts and word.startswith("--"):
            opt, eq, _ = word.partition("=")
            if opt in ("--regexp", "--file"):
                has_e, has_f = has_e or opt == "--regexp", has_f or opt == "--file"
                if not eq:
                    if i + 1 >= len(args):
                        return []
                    if opt == "--regexp":
                        pats.append(args[i + 1])
                    i += 1
            elif opt in _GREP_LONG_VALUE:
                if not eq:
                    i += 1
            elif opt in _GREP_LONG_FLAGS:
                if eq and opt not in ("--color", "--colour"):
                    return []
            else:
                return []
        elif opts and word.startswith("-") and word != "-":
            for j, ch in enumerate(word[1:], 1):
                if ch in _GREP_SHORT_FLAGS:
                    continue
                if ch not in _GREP_SHORT_VALUE:
                    return []
                has_e, has_f = has_e or ch == "e", has_f or ch == "f"
                if j + 1 == len(word):
                    if i + 1 >= len(args):
                        return []
                    if ch == "e":
                        pats.append(args[i + 1])
                    i += 1
                break
        else:
            operands.append(a)
        i += 1
    if not has_e and not has_f and operands:
        pats.append(operands[0])
    return [
        p
        for p in pats
        if p.type in _ONE_WORD and not (p.type == "word" and any(c in _text(p) for c in "*?["))
    ]


_SED_FLAGS = frozenset("gpiImM0123456789")


def _sed_reads_a_script_file(word: str) -> bool:
    """True for a sed option that names a script file (-f, --file)."""
    if word.startswith("--"):
        return word == "--file" or word.startswith("--file=")
    return word.startswith("-") and "f" in word[1:]


def _sed_scripts(args: list) -> list:
    """The script operands of a sed call: each operand of -e or
    --expression, or, with none, the first operand that is not an option.
    A file operand is never a script, however it is spelled (the security
    review)."""
    out, first, i, opts = [], None, 0, True
    while i < len(args):
        a, word = args[i], _text(args[i]) if args[i].type == "word" else None
        if opts and word == "--":
            opts = False
        elif opts and word in ("-e", "--expression"):
            if i + 1 < len(args):
                out.append(args[i + 1])
            i += 1
        elif opts and word in ("-l", "--line-length"):
            i += 1
        elif opts and word is not None and word.startswith("-") and word != "-":
            pass
        elif first is None:
            first = a
        i += 1
    if out:
        return out
    return [first] if first is not None else []


def _sed_data(script: str) -> bool:
    """True when a sed script is only s commands with plain flags (g, p, i,
    I, m, M, a number), apart by ; or blanks. Its replacement text is
    data: no e, no w, no other command."""
    i, n, seen = 0, len(script), False
    while True:
        while i < n and script[i] in " \t;":
            i += 1
        if i >= n:
            return seen
        if script[i] != "s" or i + 1 >= n:
            return False
        d = script[i + 1]
        if not d.isascii() or d.isalnum() or d in "\\\n \t":
            return False
        i += 2
        for _ in range(2):
            while i < n and script[i] != d:
                if script[i] == "\n":
                    return False
                i += 2 if script[i] == "\\" else 1
            if i >= n:
                return False
            i += 1
        while i < n and script[i] in _SED_FLAGS:
            i += 1
        if i < n and script[i] not in " \t;":
            return False
        seen = True


def _redirect_owner(cmd):
    """The redirected_statement whose redirects bash binds to cmd, or None.
    The grammar puts the redirect of `a && b <<EOF` on the whole list, while
    bash binds it to b, the last command. So a command that
    ends an && list is taken up through the list; any other place in a list
    has no redirect of its own here."""
    node, stmt = cmd, cmd.parent
    while stmt is not None and stmt.type == "list":
        kids = stmt.children
        if (
            len(kids) != 3
            or kids[1].type != "&&"
            or kids[2].end_byte != node.end_byte
            or kids[2].start_byte != node.start_byte
        ):
            return None
        node, stmt = stmt, stmt.parent
    if stmt is None or stmt.type != "redirected_statement":
        return None
    return stmt


def _and_chain(root, n_commands: int) -> bool:
    """True when the program is one statement, a list of plain commands
    joined only by &&, and those are all the commands the line runs (no
    substitution, subshell, pipeline, group or loop)."""
    if len(root.children) != 1:
        return False
    leaves = 0
    stack = [root.children[0]]
    while stack:
        n = stack.pop()
        if n.type == "command":
            leaves += 1
            continue
        if n.type != "list" or len(n.children) != 3 or n.children[1].type != "&&":
            return False
        stack += [n.children[0], n.children[2]]
    return leaves == n_commands


def parser_available() -> bool:
    """Is the bash grammar actually usable on this box?

    Answers the question the CLI needs before writing an envelope that opts
    into decomposition: with the field ``True`` and the parser absent, every
    compound command is REJECTED (fail-closed on a missing capability), which
    looks to an operator like the opt-in made things worse. Probes by running
    a real decomposition rather than by importing, so a grammar that installs
    but fails to load is reported honestly.
    """
    return decompose_command("a && b").ok


# Environment variables that let an attacker smuggle arbitrary command
# execution, library preloading, or interpreter startup hooks through
# otherwise allowlisted binaries (git, less, python3, node, perl, ruby,
# shells, dynamic linker).
DANGEROUS_ENV_VARS: tuple[str, ...] = (
    "GIT_CONFIG_PARAMETERS",
    "GIT_CONFIG_COUNT",
    "GIT_CONFIG_GLOBAL",
    "GIT_CONFIG_SYSTEM",
    # Where git finds its repository or config file; either can hold
    # core.fsmonitor or another key that runs a command.
    "GIT_DIR",
    "GIT_COMMON_DIR",
    "GIT_CONFIG",
    "GIT_SSH_COMMAND",
    "GIT_SSH",
    "GIT_EXEC_PATH",
    "GIT_ASKPASS",
    "GIT_TEMPLATE_DIR",
    "GIT_EXTERNAL_DIFF",
    "GIT_PAGER",
    "GIT_EDITOR",
    "LESSOPEN",
    "LESSCLOSE",
    "LESSKEY",
    "PAGER",
    "MANPAGER",
    "EDITOR",
    "VISUAL",
    "LD_PRELOAD",
    "LD_LIBRARY_PATH",
    "LD_AUDIT",
    "DYLD_INSERT_LIBRARIES",
    "PYTHONPATH",
    "PYTHONSTARTUP",
    "PYTHONUSERBASE",
    "NODE_OPTIONS",
    "PERL5OPT",
    "PERL5LIB",
    "RUBYOPT",
    "RUBYLIB",
    "BASH_ENV",
    "ENV",
    "ZDOTDIR",
    "CDPATH",
    "IFS",
    "PROMPT_COMMAND",
)
_DANGEROUS_ENV_SET: frozenset[str] = frozenset(DANGEROUS_ENV_VARS)
DANGEROUS_ENV_PREFIXES: tuple[str, ...] = (
    "GIT_CONFIG_KEY_",
    "GIT_CONFIG_VALUE_",
    "BASH_FUNC_",
)
# Pager disable idioms (empty string or plain `cat` with no arguments) do not
# execute arbitrary commands.
_INERT_PAGER_VARS: frozenset[str] = frozenset({"GIT_PAGER", "PAGER", "MANPAGER"})
_INERT_PAGER_VALUES: frozenset[str] = frozenset({"", "cat"})
_ENV_VALUE_OPTS: frozenset[str] = frozenset({"-u", "--unset", "-C", "--chdir", "-a", "--argv0"})
_ENV_SPLIT_OPTS: frozenset[str] = frozenset({"-S", "--split-string"})
# Builtins that set a variable named by a plain word, with no `=` word:
# every operand of these may be the name. printf names it only after -v.
_NAMING_BUILTINS: frozenset[str] = frozenset({"read", "mapfile", "readarray", "getopts"})
# ${NAME:=value} and ${NAME=value} assign NAME as they expand.
_DEFAULT_ASSIGN_RE = re.compile(r"\$\{([A-Za-z_][A-Za-z0-9_]*):?=")


def _names_bound_by(head: str, args: list[str]) -> list[str]:
    """The dangerous names a builtin sets without an `=` word: any operand
    of read, mapfile, readarray or getopts, and printf's -v target."""
    base = head.rsplit("/", 1)[-1]
    out: list[str] = []
    if base in _NAMING_BUILTINS:
        out = [a for a in args if not a.startswith("-")]
    elif base == "printf":
        for i, a in enumerate(args):
            if a == "-v" and i + 1 < len(args):
                out.append(args[i + 1])
            elif a.startswith("-v") and len(a) > 2:
                out.append(a[2:])
    return [a.strip("'\"") for a in out if is_dangerous_env_var(a.strip("'\""))]


def is_dangerous_env_var(name: str) -> bool:
    """True when ``name`` is a known execution-smuggling environment variable."""
    return name in _DANGEROUS_ENV_SET or name.startswith(DANGEROUS_ENV_PREFIXES)


def _is_smuggling_binding(name: str, value: str | None) -> bool:
    if not is_dangerous_env_var(name):
        return False
    if name in _INERT_PAGER_VARS and value is not None and value in _INERT_PAGER_VALUES:
        return False
    return True


def _assign_literal_value(node) -> str | None:
    val_node = node.child_by_field_name("value")
    if val_node is None:
        return ""
    return _literal_text(val_node)


def _scan_env_tokens(tokens: list[str], found: list[str]) -> None:
    """Scan arguments passed to ``env`` for dangerous ``NAME=value`` bindings."""
    import shlex

    i = 0
    n = len(tokens)
    while i < n:
        tok = tokens[i]
        if tok == "--":
            i += 1
            break
        if tok in _ENV_VALUE_OPTS:
            i += 2
            continue
        if tok in _ENV_SPLIT_OPTS:
            if i + 1 < n:
                try:
                    inner = shlex.split(tokens[i + 1], posix=True)
                except ValueError:
                    inner = tokens[i + 1].split()
                _scan_env_tokens(inner, found)
            i += 2
            continue
        if tok.startswith("--split-string="):
            payload = tok.split("=", 1)[1]
            try:
                inner = shlex.split(payload, posix=True)
            except ValueError:
                inner = payload.split()
            _scan_env_tokens(inner, found)
            i += 1
            continue
        if tok.startswith("-S") and len(tok) > 2:
            payload = tok[2:]
            try:
                inner = shlex.split(payload, posix=True)
            except ValueError:
                inner = payload.split()
            _scan_env_tokens(inner, found)
            i += 1
            continue
        if tok.startswith("-"):
            i += 1
            continue
        if "=" in tok:
            k, v = tok.split("=", 1)
            if _is_smuggling_binding(k, v) and k not in found:
                found.append(k)
            i += 1
            continue
        break


def _fallback_dangerous_env(command: str) -> list[str]:
    """Token-based fallback when tree-sitter cannot parse a shell line."""
    import shlex

    try:
        tokens = shlex.split(command, posix=True)
    except ValueError:
        tokens = command.split()
    found: list[str] = []
    at_head = True
    in_decl = False
    i = 0
    n = len(tokens)
    while i < n:
        tok = tokens[i]
        if tok in (";", "&&", "||", "|", "(", ")"):
            at_head = True
            in_decl = False
            i += 1
            continue
        if at_head and tok in ("export", "declare", "typeset", "local", "readonly"):
            in_decl = True
            at_head = False
            i += 1
            continue
        if at_head and tok.rsplit("/", 1)[-1] == "env":
            _scan_env_tokens(tokens[i + 1 :], found)
            at_head = False
            i += 1
            continue
        if at_head:
            j = i + 1
            while j < n and tokens[j] not in (";", "&&", "||", "|", "(", ")"):
                j += 1
            for k in _names_bound_by(tok, tokens[i + 1 : j]):
                if k not in found:
                    found.append(k)
        if in_decl and "=" not in tok and not tok.startswith("-") and is_dangerous_env_var(tok):
            if tok not in found:
                found.append(tok)
            i += 1
            continue
        if (at_head or in_decl) and tok.startswith("-"):
            i += 1
            continue
        if (at_head or in_decl) and "=" in tok and not tok.startswith("-"):
            k, v = tok.split("=", 1)
            if _is_smuggling_binding(k, v) and k not in found:
                found.append(k)
            i += 1
            continue
        at_head = False
        in_decl = False
        i += 1
    return found


def _default_assigns(command: str, found: list[str]) -> list[str]:
    for m in _DEFAULT_ASSIGN_RE.finditer(command):
        if is_dangerous_env_var(m.group(1)) and m.group(1) not in found:
            found.append(m.group(1))
    return found


def find_dangerous_env_assignments(command: str) -> list[str]:
    """Return every dangerous environment variable assigned in ``command``.

    Detects inline prefix assignments (``VAR=val cmd``), standalone or
    subshell assignments (``VAR=val; cmd``, ``(VAR=val; cmd)``), declaration
    commands (``export``, ``declare``, ``typeset``, ``local``, ``readonly``),
    and ``env`` invocations (including ``env -S``). A name set with no `=`
    word counts too: a bare name after a declaration builtin
    (``export NAME``), an operand of ``read``, ``mapfile``, ``readarray`` or
    ``getopts``, ``printf -v NAME``, and ``${NAME:=value}``. Plain command
    arguments such as ``grep LD_PRELOAD src/`` are ignored so benign
    searches and messages suffer zero false denials.
    """
    if not command:
        return []
    parser = _load_parser()
    if parser is None:
        return _default_assigns(command, _fallback_dangerous_env(command))
    try:
        src = command.encode("utf-8")
    except UnicodeEncodeError:
        # A lone surrogate: the parser cannot read the line, so the
        # fallback reads it, as for a parse error.
        return _default_assigns(command, _fallback_dangerous_env(command))
    root = parser.parse(src).root_node
    if root.has_error:
        return _default_assigns(command, _fallback_dangerous_env(command))

    found: list[str] = []

    def record(name: str) -> None:
        if name not in found:
            found.append(name)

    def visit(node) -> None:
        ntype = node.type
        if ntype == "variable_assignment":
            name_node = node.child_by_field_name("name")
            if name_node is not None:
                var_name = name_node.text.decode("utf-8", "replace")
                val = _assign_literal_value(node)
                if _is_smuggling_binding(var_name, val):
                    record(var_name)
        elif ntype == "declaration_command":
            for child in node.children:
                if child.type == "variable_assignment":
                    continue
                lit = _literal_text(child)
                if lit and "=" in lit and not lit.startswith("-"):
                    k, v = lit.split("=", 1)
                    if _is_smuggling_binding(k, v):
                        record(k)
                elif lit is None and child.type not in _DECL_KEYWORDS:
                    raw = child.text.decode("utf-8", "replace")
                    if "=" in raw and not raw.startswith("-"):
                        k = raw.split("=", 1)[0].strip("'\"")
                        if is_dangerous_env_var(k):
                            record(k)
                if lit is not None:
                    bare = lit
                elif child.type not in _DECL_KEYWORDS:
                    bare = child.text.decode("utf-8", "replace").strip("'\"")
                else:
                    bare = ""
                if bare and "=" not in bare and not bare.startswith("-"):
                    if is_dangerous_env_var(bare):
                        record(bare)
        elif ntype == "command":
            name_node = node.child_by_field_name("name")
            if name_node is not None:
                head_raw = name_node.text.decode("utf-8", "replace")
                if head_raw.rsplit("/", 1)[-1] == "env":
                    env_args: list[str] = []
                    for child in node.children:
                        if child.id == name_node.id or child.type in _NOT_WORDS:
                            continue
                        lit = _literal_text(child)
                        if lit is not None:
                            env_args.append(lit)
                        else:
                            raw = child.text.decode("utf-8", "replace")
                            if "=" in raw and not raw.startswith("-"):
                                k = raw.split("=", 1)[0].strip("'\"")
                                if is_dangerous_env_var(k):
                                    record(k)
                            env_args.append(raw)
                    _scan_env_tokens(env_args, found)
                else:
                    args: list[str] = []
                    for child in node.children:
                        if child.id == name_node.id or child.type in _NOT_WORDS:
                            continue
                        lit = _literal_text(child)
                        args.append(
                            lit if lit is not None else child.text.decode("utf-8", "replace")
                        )
                    for k in _names_bound_by(head_raw, args):
                        record(k)
        for child in node.children:
            visit(child)

    visit(root)
    return _default_assigns(command, found)
