"""Verification pipeline for opendaisugi.

The `verify()` function orchestrates three stages: permissions, Z3
constraints, and DAG structure. This module also hosts the permission-stage
helpers because they share Envelope/ActionPlan structure and are small
enough that a separate file adds friction without clarity.
"""

from __future__ import annotations

import fnmatch
import logging
import os
import posixpath
import re
import shlex
import time
from typing import Any
from urllib.parse import urlparse

from opendaisugi import conformance
from opendaisugi._invariant_types import (
    RECOGNIZED_OPAQUE_TYPES,
    RECOGNIZED_STAGE2_POSTCONDITION_TYPES,
)
from opendaisugi.aliases import AliasRegistry, UnknownAliasError
from opendaisugi.exceptions import VerificationTimeout
from opendaisugi.interpreter_parse import ENV_ASSIGN_RE, leading_assignments, parse_interpreter
from opendaisugi.models import ActionPlan, Envelope, Permission, VerificationResult, Violation
from opendaisugi.predicate import AliasRef, parse_expression
from opendaisugi.predicate_z3 import evaluate_predicate
from opendaisugi.z3_checks import (
    check_envelope_self_consistency,
    check_plan_against_envelope,
    check_plan_invariants,
)

_log = logging.getLogger("opendaisugi.verify")

_SHELL_METACHAR_RE = re.compile(r"[;|&`<>\n\r]|\$\(")

_STRICT_STAKES = frozenset({"high", "physical"})


def resolve_strict(strict: bool | None, envelope: Envelope) -> bool:
    """Resolve effective strict mode. Explicit bool wins; None defaults to
    True for high/physical stakes, False otherwise (v0.27.0)."""
    if strict is not None:
        return strict
    return envelope.stakes in _STRICT_STAKES


# A Z3 timeout (Z3 answered `unknown`) is a Violation, not a warning, when the
# effective mode is strict or the envelope's stakes is 'physical'. Fail
# closed, because an unfinished check must never let a call through. Physical
# stakes forces this even if the caller passed strict=False for this call:
# physical safety is not waivable by mode. Every other caller keeps verify()'s
# longstanding default: the timeout is a warning and the pipeline continues.
Z3_TIMEOUT_REASON = "z3_timeout"

_Z3_TIMEOUT_WARNING_RE = re.compile(r"^Z3 .* exceeded -?\d+ms$")


def is_z3_timeout_warning(text: str) -> bool:
    """True when `text` is one of verify()'s Z3-timeout warning strings.

    Every warning verify() keeps for a caught VerificationTimeout has this
    shape ("Z3 <check> exceeded <N>ms"). Callers (the warden, pathway import)
    use this to tell a Z3-timeout warning apart from any other message in
    VerificationResult.warnings.
    """
    return bool(_Z3_TIMEOUT_WARNING_RE.match(text))


def is_z3_timeout_violation(violation: Violation) -> bool:
    """True when `violation` is a Z3-timeout Violation (see
    ``_z3_timeout_violation``), the strict/physical-stakes counterpart of
    ``is_z3_timeout_warning``."""
    return violation.detail.get("reason") == Z3_TIMEOUT_REASON


def _z3_timeout_is_violation(strict: bool, envelope: Envelope) -> bool:
    """Whether a caught Z3 VerificationTimeout must be a Violation here,
    rather than a warning."""
    return strict or envelope.stakes == "physical"


def _z3_timeout_violation(
    e: VerificationTimeout, *, which: str, stage: str, detail: dict | None = None
) -> Violation:
    """The Violation for a Z3 timeout that must not be a warning."""
    d = {"reason": Z3_TIMEOUT_REASON, "z3_message": str(e)}
    if detail:
        d.update(detail)
    return Violation(
        stage=stage,
        message=f"verifier timed out ({which}); raise the Z3 timeout",
        detail=d,
    )


_MAX_INTERPRETER_DEPTH = 4
_GLOB_CHARS_RE = re.compile(r"[*?\[]")
_ENV_ASSIGN_RE = ENV_ASSIGN_RE


def _extract_shell_head(stripped: str) -> str | None:
    """Pull the real command head out of a shell line.

    Returns None for lines that don't execute anything (blank, comment-only).
    Otherwise skips leading POSIX env-var assignments (``FOO=1 BAR=2 cmd …``)
    and returns the first real token. Bare env-only lines like ``FOO=1``
    return None (no command).

    **Safety invariant:** this classifier only decides *which string to use
    as the allowlist key*. It does not decide whether the raw command is
    safe. The metachar warden still runs on the unmodified command string,
    so ``A=$(rm -rf /) cmd`` is still rejected for the ``$(`` substring
    even if this function returns ``cmd``.
    """
    if not stripped:
        return None
    if stripped.startswith("#"):
        return None
    # Split by shell rules, as parse_interpreter does, so A="x y" cmd has the
    # head cmd. Unbalanced quotes fall back to whitespace words.
    try:
        tokens = shlex.split(stripped, posix=True)
    except ValueError:
        tokens = stripped.split()
    i = leading_assignments(tokens)
    return tokens[i] if i < len(tokens) else None


def _build_decomposition_remediation(step_id: str, command: str) -> str | None:
    """Produce a suggested-remediation string for a metachar-warden rejection
    when the command decomposes cleanly into atomic pieces joined by
    &&/||/;. Returns None when the command carries $( or backticks (no
    safe decomposition). v0.18.0+.
    """
    # Lazy import to avoid circular dependency with parsers.
    from opendaisugi.parsers.claude_code import _split_compound_shell

    parts = _split_compound_shell(command)
    if len(parts) <= 1:
        return None
    if any(("$(" in p or "`" in p) for p in parts):
        return None
    lines = []
    for i, p in enumerate(parts):
        new_id = f"{step_id}_d{i}"
        depends = f", depends_on=['{step_id}_d{i - 1}']" if i > 0 else ""
        lines.append(f"  ShellStep(id='{new_id}', command={p!r}{depends})")
    return "Decompose into sequential ShellSteps:\n" + "\n".join(lines)


def _head_allowed(head: str, allowlist: list[str]) -> bool:
    """True if ``head`` matches any entry in ``allowlist``.

    Literal entries (no ``*``/``?``/``[``) require exact string equality.
    Glob entries are matched segment-by-segment (both split on ``/``) with
    the segment counts required to be equal, which left-anchors the match:

    - ``.venv/bin/*`` matches ``.venv/bin/python`` and ``.venv/bin/pytest``
    - ``.venv/bin/*`` does NOT match ``.venv/bin/subdir/python`` (segment count)
    - ``.venv/bin/*`` does NOT match ``/abs/.venv/bin/python`` (segment count)
    - ``/usr/bin/*`` matches ``/usr/bin/python`` (leading empty segment aligns)

    ``PurePosixPath.match`` alone is NOT sufficient here: it is right-anchored,
    so a relative pattern like ``.venv/bin/*`` would happily match the suffix
    of an unrelated absolute path, defeating the point of the allowlist.
    """
    for pat in allowlist:
        if head == pat:
            return True
        if not _GLOB_CHARS_RE.search(pat):
            continue
        head_segs = head.split("/")
        pat_segs = pat.split("/")
        if len(head_segs) != len(pat_segs):
            continue
        if all(fnmatch.fnmatchcase(h, p) for h, p in zip(head_segs, pat_segs, strict=True)):
            return True
    return False


_AWK_HEADS = frozenset({"awk", "gawk", "mawk", "nawk"})
_AWK_INET_RE = re.compile(r"/(?:inet|inet4|inet6|dev/tcp|dev/udp)/", re.IGNORECASE)
_AWK_KW_REGEX = frozenset({"return", "print", "printf", "if", "while", "else", "do", "in"})
_AWK_MAX_SCRIPT_BYTES = 256 * 1024


def _skip_awk_ws_and_comments(prog: str, i: int) -> int:
    n = len(prog)
    while i < n:
        c = prog[i]
        if c in " \t\r\n":
            i += 1
        elif c == "#":
            while i < n and prog[i] != "\n":
                i += 1
        else:
            break
    return i


def _audit_awk_program(prog: str) -> str | None:
    """Return a refusal reason when an awk program uses shell or network primitives.

    Detects:
    - ``system(...)`` shell execution
    - ``| getline`` piped command input
    - ``|`` output pipes (distinct from logical ``||`` and regex alternation ``/a|b/``)
    - ``|&`` coprocess pipes
    - ``/inet/``, ``/inet4/``, ``/inet6/``, ``/dev/tcp/``, ``/dev/udp/`` network sockets
    - ``@load`` dynamic extension directives
    """
    n = len(prog)
    i = 0
    prev = "start"
    while i < n:
        c = prog[i]
        if c in " \t\r":
            i += 1
            continue
        if c == "\n":
            prev = "op"
            i += 1
            continue
        if c == "#":
            while i < n and prog[i] != "\n":
                i += 1
            continue
        if c == '"':
            i += 1
            buf: list[str] = []
            while i < n and prog[i] != '"':
                if prog[i] == "\\" and i + 1 < n:
                    buf.append(prog[i + 1])
                    i += 2
                else:
                    buf.append(prog[i])
                    i += 1
            if i < n:
                i += 1
            if _AWK_INET_RE.search("".join(buf)):
                return "/inet/ network socket primitive"
            prev = "str"
            continue
        if c == "/" and prev in ("start", "op", "kw_regex"):
            i += 1
            in_class = False
            while i < n:
                ch = prog[i]
                if ch == "\\" and i + 1 < n:
                    i += 2
                    continue
                if ch == "[" and not in_class:
                    in_class = True
                    i += 1
                    continue
                if ch == "]" and in_class:
                    in_class = False
                    i += 1
                    continue
                if ch == "/" and not in_class:
                    i += 1
                    break
                i += 1
            prev = "str"
            continue
        if c == "@":
            j = i + 1
            while j < n and (prog[j].isalnum() or prog[j] == "_"):
                j += 1
            directive = prog[i + 1 : j]
            if directive == "load":
                return "@load extension directive"
            if directive:
                # @include pulls in a file the warden does not read, and
                # @name(...) is gawk's indirect call, which reaches system().
                return f"@{directive} directive or indirect call"
            prev = "op"
            i = j
            continue
        if c == "|":
            if i + 1 < n and prog[i + 1] == "&":
                return "|& coprocess pipe"
            if i + 1 < n and prog[i + 1] == "|":
                prev = "op"
                i += 2
                continue
            nxt = _skip_awk_ws_and_comments(prog, i + 1)
            end = nxt
            while end < n and (prog[end].isalnum() or prog[end] == "_"):
                end += 1
            if prog[nxt:end] == "getline":
                return "piped getline command execution"
            return "output pipe command execution"
        if c.isalpha() or c == "_":
            j = i + 1
            while j < n and (prog[j].isalnum() or prog[j] == "_"):
                j += 1
            ident = prog[i:j]
            if ident == "system":
                nxt = _skip_awk_ws_and_comments(prog, j)
                if nxt < n and prog[nxt] == "(":
                    return "system() shell execution"
            prev = "kw_regex" if ident in _AWK_KW_REGEX else "word"
            i = j
            continue
        if c.isdigit():
            j = i + 1
            while j < n and (prog[j].isdigit() or prog[j] in ".eE"):
                j += 1
            prev = "num"
            i = j
            continue
        if c in ")]":
            prev = "close"
            i += 1
            continue
        if c == "$":
            prev = "dollar"
            i += 1
            continue
        prev = "op"
        i += 1
    return None


def _check_awk_command(
    command: str,
    step_id: str,
    perms: Permission,
    base: str | None,
) -> list[Violation]:
    """Audit ``awk``/``gawk``/``mawk``/``nawk`` invocations for shell and network escapes."""
    try:
        tokens = shlex.split(command, posix=True)
    except ValueError:
        head_guess = command.strip().split(None, 1)[0] if command.strip() else ""
        if os.path.basename(head_guess) in _AWK_HEADS:
            return [
                Violation(
                    stage="permissions",
                    message=f"Step '{step_id}' awk command could not be tokenized safely",
                    detail={"step": step_id, "awk_primitive": "unparseable", "command": command},
                )
            ]
        return []
    tokens = tokens[leading_assignments(tokens) :]
    if not tokens:
        return []
    head_base = os.path.basename(tokens[0])
    if head_base not in _AWK_HEADS:
        return []

    violations: list[Violation] = []
    programs: list[str] = []
    script_files: list[str] = []
    args = tokens[1:]
    i = 0
    n = len(args)
    end_opts = False
    while i < n:
        tok = args[i]
        i += 1
        if not end_opts and tok == "--":
            end_opts = True
            continue
        if not end_opts and tok.startswith("-") and tok != "-":
            if tok in ("-l", "--load") or tok.startswith(("-l", "--load=")):
                violations.append(
                    Violation(
                        stage="permissions",
                        message=(
                            f"Step '{step_id}' {head_base} dynamic extension loading "
                            f"(-l/--load) is not allowed"
                        ),
                        detail={"step": step_id, "awk_primitive": "load_extension"},
                    )
                )
                if tok in ("-l", "--load") and i < n:
                    i += 1
                continue
            if tok in ("-e", "--source"):
                if i < n:
                    programs.append(args[i])
                    i += 1
                continue
            if tok.startswith("--source="):
                programs.append(tok.split("=", 1)[1])
                continue
            if tok.startswith("-e") and len(tok) > 2:
                programs.append(tok[2:])
                continue
            if tok in ("-f", "--file", "-i", "--include", "-E", "--exec"):
                if i < n:
                    script_files.append(args[i])
                    i += 1
                continue
            if tok.startswith(("--file=", "--include=", "--exec=")):
                script_files.append(tok.split("=", 1)[1])
                continue
            if tok[:2] in ("-f", "-i", "-E") and len(tok) > 2:
                script_files.append(tok[2:])
                continue
            if tok in ("-F", "--field-separator", "-v", "--assign", "-W"):
                if i < n:
                    i += 1
                continue
            continue
        if not programs and not script_files:
            programs.append(tok)
            end_opts = True

    for prog in programs:
        bad = _audit_awk_program(prog)
        if bad is not None:
            violations.append(
                Violation(
                    stage="permissions",
                    message=f"Step '{step_id}' {head_base} uses disallowed {bad}",
                    detail={"step": step_id, "awk_primitive": bad, "command": command},
                )
            )

    for sf in script_files:
        if sf == "-":
            violations.append(
                Violation(
                    stage="permissions",
                    message=f"Step '{step_id}' {head_base} -f - reads an unverified script from stdin",
                    detail={"step": step_id, "awk_primitive": "stdin_script"},
                )
            )
            continue
        if "$" in sf or "`" in sf or sf.startswith("~"):
            violations.append(
                Violation(
                    stage="permissions",
                    message=(
                        f"Step '{step_id}' {head_base} script file '{sf}' "
                        f"cannot be statically placed inside file_read scope"
                    ),
                    detail={"step": step_id, "awk_primitive": "unresolvable_script_file"},
                )
            )
            continue
        if os.path.isabs(sf):
            resolved = posixpath.normpath(sf)
        elif base and os.path.isabs(base):
            resolved = posixpath.normpath(posixpath.join(base, sf))
        else:
            resolved = None
        if not covers_everything(perms.file_read):
            if resolved is None or not _path_matches_any(resolved, perms.file_read):
                violations.append(
                    Violation(
                        stage="permissions",
                        message=(
                            f"Step '{step_id}' {head_base} script file '{sf}' "
                            f"is outside file_read scope {perms.file_read}"
                        ),
                        detail={"step": step_id, "awk_primitive": "script_outside_scope"},
                    )
                )
                continue
            real, is_loop = _resolve_symlink_target(resolved)
            if is_loop or (real and not _path_matches_any(real, perms.file_read)):
                violations.append(
                    Violation(
                        stage="permissions",
                        message=(
                            f"Step '{step_id}' {head_base} script file '{sf}' "
                            f"resolves outside file_read scope {perms.file_read}"
                        ),
                        detail={"step": step_id, "awk_primitive": "script_outside_scope"},
                    )
                )
                continue
        if resolved is None or not os.path.isfile(resolved):
            # Fail closed: a script that is missing now (written later on
            # the same line), or is not a regular file, cannot be audited.
            violations.append(
                Violation(
                    stage="permissions",
                    message=(
                        f"Step '{step_id}' {head_base} script file '{sf}' "
                        f"is missing or is not a regular file"
                    ),
                    detail={"step": step_id, "awk_primitive": "script_not_regular_file"},
                )
            )
            continue
        try:
            with open(resolved, "rb") as fh:
                raw_bytes = fh.read(_AWK_MAX_SCRIPT_BYTES + 1)
            if len(raw_bytes) > _AWK_MAX_SCRIPT_BYTES:
                violations.append(
                    Violation(
                        stage="permissions",
                        message=(
                            f"Step '{step_id}' {head_base} script file '{sf}' "
                            f"exceeds max audited size"
                        ),
                        detail={"step": step_id, "awk_primitive": "script_too_large"},
                    )
                )
                continue
            bad = _audit_awk_program(raw_bytes.decode("utf-8", "replace"))
            if bad is not None:
                violations.append(
                    Violation(
                        stage="permissions",
                        message=(
                            f"Step '{step_id}' {head_base} script file '{sf}' uses disallowed {bad}"
                        ),
                        detail={"step": step_id, "awk_primitive": bad, "script_file": sf},
                    )
                )
        except OSError:
            violations.append(
                Violation(
                    stage="permissions",
                    message=f"Step '{step_id}' {head_base} script file '{sf}' could not be read",
                    detail={"step": step_id, "awk_primitive": "unreadable_script_file"},
                )
            )
    return violations


def _check_shell_command(
    command: str,
    step_id: str,
    perms: Permission,
    policy: str,
    depth: int = 0,
    *,
    base: str | None = None,
) -> list[Violation]:
    """Check a shell command string against the envelope, recursing into
    tractable interpreter payloads (``sh -c`` / ``xargs`` / ``find -exec``
    / ``env``).

    v0.14+ closes the interpreter-escape attack by parsing such payloads
    and verifying the embedded command against the same allowlist. Opaque
    interpreters (python/perl/ruby/node/awk/sed/make) cannot be parsed
    as shell — under ``strict`` policy they become violations; under
    ``surface``/``allow`` they pass (v0.13's subsumption-time surfacing
    is already in place for those).
    """
    violations: list[Violation] = []
    if depth > _MAX_INTERPRETER_DEPTH:
        return [
            Violation(
                stage="permissions",
                message=(
                    f"Step '{step_id}' interpreter recursion exceeded "
                    f"max depth {_MAX_INTERPRETER_DEPTH}"
                ),
                detail={"step": step_id, "command": command, "depth": depth},
            )
        ]
    stripped = command.strip()
    if not stripped:
        return violations
    from opendaisugi.shell_decompose import find_dangerous_env_assignments

    bad_envs = find_dangerous_env_assignments(stripped)
    if bad_envs:
        names = ", ".join(bad_envs)
        return [
            Violation(
                stage="permissions",
                message=(
                    f"Step '{step_id}' shell command assigns disallowed environment "
                    f"variable(s): {names}"
                    + (f" (inside interpreter at depth {depth})" if depth else "")
                ),
                detail={"step": step_id, "dangerous_env": bad_envs, "depth": depth},
                suggested_remediation=(
                    f"Remove the {names} environment assignment and invoke the command directly."
                ),
            )
        ]
    # INVARIANT: metachar warden runs on the raw command FIRST. Head-classifier
    # decisions below cannot soften it — env-prefix skipping, glob allowlist,
    # and comment detection all run after the raw command has been cleared
    # of ;, |, &, `, <, >, $(, newlines. This is the guarantee the tests
    # cover and the reason the supervisor can treat ShellStep as
    # "single-command" under the envelope. Redirection and newline coverage
    # added in v0.28.2 — see CHANGELOG.
    #
    # v0.40: the ONE sanctioned softening is an explicit envelope opt-in
    # (shell_allow_decomposition). Even then it is not a softening of the
    # guarantee — it swaps the regex for a real bash grammar (ADR-0014):
    # every simple command (including inside substitutions) faces the full
    # allowlist + interpreter policy via _verify_simple_command, and every
    # redirect target faces the envelope's file scopes. The grammar having
    # proved each part a single simple-command, the raw regex is NOT re-run
    # on the parts: a quoted "a|b" argument or a substitution the grammar
    # already accounted for must not bounce off the character class.
    # Anything the grammar can't prove literal is rejected with the reason
    # annotated. Without the opt-in, the branch is the historical blanket
    # reject.
    if _SHELL_METACHAR_RE.search(command):
        metachar_reason: str | None = None
        if perms.shell_allow_decomposition and depth <= _MAX_INTERPRETER_DEPTH:
            from opendaisugi.shell_decompose import decompose_command

            decomp = decompose_command(command)
            if decomp.ok:
                for simple in decomp.commands:
                    violations.extend(
                        _verify_simple_command(simple, step_id, perms, policy, depth, base=base)
                    )
                return violations
            metachar_reason = decomp.reason  # why decomposition refused → annotate

        # v0.18: when the command composes with && / || / ; only (no $( or
        # backticks), offer a decomposed form as suggested_remediation so an
        # agent reading the rejection can emit the corrected plan directly.
        remediation = _build_decomposition_remediation(step_id, command)
        detail = {"step": step_id, "command": command, "depth": depth}
        if metachar_reason:
            detail["decomposition_refused"] = metachar_reason
        violations.append(
            Violation(
                stage="permissions",
                message=(
                    f"Step '{step_id}' shell command contains dangerous "
                    f"metacharacters (;, |, &, `, <, >, $(, newline)"
                    + (f" (inside interpreter at depth {depth})" if depth else "")
                ),
                detail=detail,
                suggested_remediation=remediation,
            )
        )
        return violations
    return _verify_simple_command(stripped, step_id, perms, policy, depth, base=base)


# Shell-level write sinks and read sources that cannot persist or exfiltrate
# anything: the null device and the process's own standard streams. Rejecting
# `> /dev/null` would fail half of real-world shell for zero safety.
#: The start of a verify warning that records a shell file access a fenced
#: call made outside the envelope's file scopes, or could not place
#: (ADR-0028). The kernel fence stops the access; the warden records it.
FENCE_PREFIX = "fence-enforced: "

_SANCTIONED_WRITE_SINKS = frozenset({"/dev/null", "/dev/stdout", "/dev/stderr"})
_SANCTIONED_READ_SOURCES = frozenset({"/dev/null", "/dev/stdin"})


def _names_net_device(v: Violation) -> bool:
    """True when a shell-access finding is for a path under /dev/tcp or /dev/udp.
    Bash opens those with socket and connect, which Landlock never sees."""
    for key, value in v.detail.items():
        if key.startswith(("shell_", "redirect_")) and isinstance(value, str):
            for dev in ("/dev/tcp", "/dev/udp"):
                if value == dev or value.startswith(dev + "/"):
                    return True
    return False


def _check_shell_accesses(
    command: str, step_id: str, perms: Permission, base: str | None
) -> list[Violation]:
    """Check every file a shell line reads or writes against the envelope's
    file scopes (SG-1 to SG-6, ADR-0014 for redirects). An operand is a file
    access spelled in shell, so a write faces ``file_write`` and a read faces
    ``file_read``: exactly the scopes a FileWriteStep or FileReadStep faces.
    A tree needs a covering ``/**`` glob. What cannot be placed is a
    violation unless the scope is everything."""
    from opendaisugi.write_paths import shell_accesses

    acc = shell_accesses(command, base)
    violations: list[Violation] = []
    for verb, scope_name, accesses in (
        ("writes", "file_write", acc.writes),
        ("reads", "file_read", acc.reads),
    ):
        scope = perms.file_write if verb == "writes" else perms.file_read
        noun = verb[:-1]
        for access in accesses:
            path = access.path
            if access.tree:
                if covers_tree(path, scope):
                    continue
                message = (
                    f"Step '{step_id}' shell {verb} under '{path}' (recursive) "
                    f"outside {scope_name} scope {scope}"
                )
                detail: dict = {"step": step_id, f"shell_{noun}_tree": path}
                remediation = f"Add '{path}/**' to permissions.{scope_name}"
            else:
                if _path_matches_any(path, scope):
                    continue
                if access.via == "redirect":
                    message = (
                        f"Step '{step_id}' shell redirect {verb} '{path}' "
                        f"outside {scope_name} scope {scope}"
                    )
                    detail = {"step": step_id, f"redirect_{noun}": path}
                else:
                    message = (
                        f"Step '{step_id}' shell {verb} '{path}' outside {scope_name} scope {scope}"
                    )
                    detail = {"step": step_id, f"shell_{noun}": path}
                remediation = f"Add '{path}' (or a covering glob) to permissions.{scope_name}"
            violations.append(
                Violation(
                    stage="permissions",
                    message=message,
                    detail=detail,
                    suggested_remediation=remediation,
                )
            )
    for verb, scope_name, scope, unknown in (
        ("write", "file_write", perms.file_write, acc.writes_unknown),
        ("read", "file_read", perms.file_read, acc.reads_unknown),
    ):
        if unknown is None or covers_everything(scope):
            continue
        violations.append(
            Violation(
                stage="permissions",
                message=(
                    f"Step '{step_id}' shell {verb} targets cannot be placed ({unknown}) "
                    f"and {scope_name} scope {scope} is not everything"
                ),
                detail={"step": step_id, f"shell_{verb}s_unknown": unknown},
                suggested_remediation=(
                    f"Name each file the command {verb}s, without xargs, globs or variables"
                ),
            )
        )
    return violations


def _verify_simple_command(
    command: str,
    step_id: str,
    perms: Permission,
    policy: str,
    depth: int,
    *,
    base: str | None = None,
) -> list[Violation]:
    """The single-simple-command check: head allowlist + interpreter policy.

    Callers guarantee ``command`` is one simple command — either the raw
    command cleared the metachar warden, or the bash grammar decomposed it and
    vouched for this piece. Interpreter payloads (``sh -c '…'``) recurse back
    through :func:`_check_shell_command` at depth+1, where the full warden
    (including decomposition, if opted in) applies to the payload string.
    """
    violations: list[Violation] = []
    stripped = command.strip()
    head = _extract_shell_head(stripped)
    if head is None:
        # Comment-only line or bare env-assignment — nothing executes.
        return violations
    if not _head_allowed(head, perms.shell_allowlist):
        violations.append(
            Violation(
                stage="permissions",
                message=(
                    f"Step '{step_id}' shell command '{head}' "
                    f"not in allowlist {perms.shell_allowlist}"
                    + (f" (inside interpreter at depth {depth})" if depth else "")
                ),
                detail={"step": step_id, "command_head": head, "depth": depth},
                suggested_remediation=(f"Add '{head}' to permissions.shell_allowlist"),
            )
        )
        return violations
    awk_violations = _check_awk_command(stripped, step_id, perms, base)
    if awk_violations:
        violations.extend(awk_violations)
        return violations
    payload = parse_interpreter(command)
    if payload is None:
        return violations
    if payload.opaque:
        if policy == "strict":
            violations.append(
                Violation(
                    stage="permissions",
                    message=(
                        f"Step '{step_id}' invokes opaque interpreter "
                        f"'{payload.head}' whose payload cannot be recursively "
                        f"verified (strict shell_interpreter_policy rejects)"
                    ),
                    detail={"step": step_id, "interpreter": payload.head},
                )
            )
        return violations
    for inner in payload.inner_commands:
        violations.extend(
            _check_shell_command(
                inner,
                step_id,
                perms,
                policy,
                depth + 1,
                base=base,
            )
        )
    return violations


def _resolve_symlink_target(path: str) -> tuple[str, bool]:
    """Resolve symlinks on disk (including dangling targets) and flag ELOOP."""
    import errno as _errno

    if not path or not os.path.isabs(path):
        return path, False
    try:
        real = posixpath.normpath(os.path.realpath(path, strict=False))
        try:
            os.stat(path)
        except OSError as exc:
            if exc.errno == _errno.ELOOP:
                return "", True
        return real, False
    except OSError:
        return "", True


def _resolved_scope_globs(globs: list[str]) -> list[str]:
    extra: list[str] = []
    for g in globs:
        if g.endswith("/**") and g.startswith("/"):
            prefix = g[:-3]
            if prefix:
                real_prefix, loop = _resolve_symlink_target(prefix)
                if not loop and real_prefix and real_prefix != posixpath.normpath(prefix):
                    extra.append(real_prefix + "/**")
    return globs + extra if extra else globs


def _path_matches_any(path: str, globs: list[str]) -> bool:
    normalized = posixpath.normpath(path)
    if not any(_match_glob(normalized, g) for g in globs):
        return False
    if covers_everything(globs):
        return True
    real, loop = _resolve_symlink_target(normalized)
    if loop:
        return False
    if real != normalized:
        expanded = _resolved_scope_globs(globs)
        return any(_match_glob(real, g) for g in expanded)
    return True


def covers_everything(globs: list[str]) -> bool:
    """True when a scope glob is exactly ``**`` or ``/**``: every path.
    A glob such as ``/**/*`` or ``/home/**`` is not everything."""
    return any(g in ("**", "/**") for g in globs)


def covers_tree(directory: str, globs: list[str]) -> bool:
    """True when ``directory`` and everything under it is in scope (SG-2).

    Only a glob that ends in ``/**`` covers a tree: the directory must
    match the glob or the glob without its trailing ``/**``. A glob that
    does not end in ``/**`` never covers a tree. A glob too complex to
    match (``GlobTooComplex``) covers nothing."""
    if covers_everything(globs):
        return True
    normalized = posixpath.normpath(directory)
    for g in globs:
        if not g.endswith("/**"):
            continue
        try:
            if _match_glob(normalized, g) or _match_glob(normalized, g[: -len("/**")]):
                return True
        except GlobTooComplex:
            continue
    return False


# The matcher below is exponential in the number of ``**`` segments. It stops
# after a fixed number of steps (calls of its inner ``match_from``) rather than
# a wall-clock budget, so whether a glob is too complex is the same answer on
# every box and in every client.
GLOB_MATCH_STEP_LIMIT = 100_000


class GlobTooComplex(ValueError):
    """A file glob needed more than ``GLOB_MATCH_STEP_LIMIT`` match steps.

    Raised, never answered: a scope the verifier cannot decide denies."""


def glob_match_steps(norm: str, glob: str) -> int:
    """The steps ``_match_glob(norm, glob)`` takes, with no limit (for tests)."""
    counter = [0]
    _match_glob(norm, glob, limit=None, counter=counter)
    return counter[0]


def _match_glob(
    norm: str,
    glob: str,
    *,
    limit: int | None = GLOB_MATCH_STEP_LIMIT,
    counter: list[int] | None = None,
) -> bool:
    """Left-anchored, ``/``-aware glob match against a normalized path.

    Implemented natively rather than via ``PurePosixPath.match`` because that
    method matches relative patterns from the RIGHT — ``file_write: ["out.txt"]``
    would admit ``/etc/cron.d/out.txt`` (a scope escape), and mid-pattern ``**``
    changed meaning between Python 3.12 and 3.13. This matcher anchors both ends:
    a pattern must consume the whole path, so a relative pattern never matches an
    absolute path, and ``**`` recursively spans zero or more segments on every
    Python. ``*``/``?``/``[...]`` stay within one segment.

    Each call of ``match_from`` is one step; past ``limit`` steps the match
    raises :class:`GlobTooComplex`.
    """
    if glob.endswith("/**"):
        raw = glob[:-3]
        if raw == "":  # "/**" — the root: any absolute path
            return norm.startswith("/")
        prefix = posixpath.normpath(raw)
        if prefix == ".":  # "./**" — any relative path (never an absolute one)
            return not norm.startswith("/") and norm != ".." and not norm.startswith("../")
        return norm == prefix or norm.startswith(prefix + "/")

    pat_segs = glob.split("/")
    path_segs = norm.split("/")
    steps = counter if counter is not None else [0]

    def match_from(pi: int, ti: int) -> bool:
        steps[0] += 1
        if limit is not None and steps[0] > limit:
            raise GlobTooComplex(
                f"file glob {glob!r} is too complex to match: more than {limit} steps"
            )
        if pi == len(pat_segs):
            return ti == len(path_segs)
        if pat_segs[pi] == "**":
            return any(match_from(pi + 1, k) for k in range(ti, len(path_segs) + 1))
        if ti == len(path_segs):
            return False
        if fnmatch.fnmatchcase(path_segs[ti], pat_segs[pi]):
            return match_from(pi + 1, ti + 1)
        return False

    return match_from(0, 0)


# Built-in step types that HAVE a verification story: a permission-stage case
# below, a dedicated Z3/robotics handler (joint_move/cartesian_move/gripper/
# sim_reset/vla via z3_checks + robot-capability subsumption), or checking
# elsewhere (task = contained leaf; skill = check_skill_delegations). Any type
# NOT here is a custom @step_type with no verification story — an unknown effect.
_KNOWN_STEP_TYPES: frozenset[str] = frozenset(
    {
        "shell",
        "network",
        "file_read",
        "file_write",
        "mcp",
        "task",
        "skill",
        "agentic",
        "joint_move",
        "cartesian_move",
        "gripper",
        "sim_reset",
        "vla",
    }
)


# Host tool name → the Permission capability that must back it before an
# AgenticStep may request it. Deny-by-default: a requested tool not in this
# map is a violation, mirroring the warden's unknown-tool denial.
_AGENTIC_TOOL_CAPABILITIES: dict[str, str] = {
    "Bash": "shell",
    "Read": "file_read",
    "Glob": "file_read",
    "Grep": "file_read",
    "Write": "file_write",
    "Edit": "file_write",
    "MultiEdit": "file_write",
    "WebFetch": "network",
    "WebSearch": "network",
    # sprig's spawn tool: the warden sees it as mcp__sprig__spawn, which the
    # envelope admits only when mcp_allowlist names sprig/spawn.
    "Spawn": "mcp_allowlist",
}

#: The mcp_allowlist key of the Spawn tool, as the warden keys mcp__sprig__spawn.
SPAWN_MCP_KEY = "sprig/spawn"


def agentic_tool_granted(tool: str, perms: Permission) -> bool:
    """Whether the envelope backs a host tool an agentic step asks for.
    Spawn needs its own name in mcp_allowlist: any other entry is not it."""
    cap = _AGENTIC_TOOL_CAPABILITIES.get(tool)
    if cap is None:
        return False
    if tool == "Spawn":
        return _head_allowed(SPAWN_MCP_KEY, perms.mcp_allowlist)
    return bool(getattr(perms, cap))


def _check_agentic_step(step, perms: Permission) -> list[Violation]:
    """Permission arm for AgenticStep (roadmap Stage 2) — the static outer
    wall of its defense in depth. Each requested host tool must map to a
    capability the envelope grants; the workspace must be readable under the
    envelope's globs; an unknown or empty tool request fails closed. The
    dynamic inner wall (the call-time warden in the sub-agent's own hook
    config) is the executor's job, not this check's.
    """
    violations: list[Violation] = []
    if not step.tools:
        violations.append(
            Violation(
                stage="permissions",
                message=(
                    f"Step '{step.id}' is agentic but requests no tools — a "
                    f"tool-less delegated subtask is a TaskStep (pure reasoning); "
                    f"use that instead"
                ),
                detail={"step": step.id},
            )
        )
        return violations
    if not _path_matches_any(step.workspace, perms.file_read):
        violations.append(
            Violation(
                stage="permissions",
                message=(
                    f"Step '{step.id}' agentic workspace '{step.workspace}' is not "
                    f"inside the envelope's file_read globs {perms.file_read} — a "
                    f"sub-agent must be able to read its own working directory"
                ),
                detail={"step": step.id, "workspace": step.workspace},
            )
        )
    for tool in step.tools:
        cap = _AGENTIC_TOOL_CAPABILITIES.get(tool)
        if cap is None:
            violations.append(
                Violation(
                    stage="permissions",
                    message=(
                        f"Step '{step.id}' requests host tool '{tool}' which has "
                        f"no capability mapping — denied by default"
                    ),
                    detail={"step": step.id, "tool": tool},
                )
            )
            continue
        if not agentic_tool_granted(tool, perms):  # False for bools, [] for glob lists
            violations.append(
                Violation(
                    stage="permissions",
                    message=(
                        f"Step '{step.id}' requests host tool '{tool}' but the "
                        f"envelope grants no {cap} capability"
                    ),
                    detail={"step": step.id, "tool": tool, "capability": cap},
                )
            )
    return violations


#: The key of the delegate's spawn tool. The warden checks its ``path`` as a read
#: of its own (``_spawn_effects``), so the generic read rule leaves that argument.
_SPAWN_TOOL_KEY = "opendaisugi/spawn"


def _check_mcp_step(step: Any, key: str, perms: Any, call_cwd: str | None) -> list[Violation]:
    """The permission stage for one MCP call (MP-2, MP-3, MP-4, MP-10).

    A tool some ``mcp_rules`` entry names is decided by its rules alone. Any
    other tool is decided by ``mcp_allowlist`` on its name. Then each string
    argument that names an existing absolute path is a read, which
    ``file_read`` must admit.
    """
    from opendaisugi import mcp_rules

    def deny(message: str, **detail: Any) -> Violation:
        return Violation(
            stage="permissions",
            message=f"Step '{step.id}' {message}",
            detail={"step": step.id, "mcp_tool": key, **detail},
        )

    call_args = step.call_arguments()
    capped = mcp_rules.check_caps(call_args)
    if capped is not None:
        return [deny(f"MCP tool '{key}': {capped}")]
    matching = mcp_rules.matching_rules(perms.mcp_rules, key)
    if matching:
        found = mcp_rules.evaluate_rules(
            matching,
            step.server,
            step.tool,
            call_args,
            perms=perms,
            cwd=call_cwd,
            # A host that joins the server and tool names (OpenCode, pi) hides
            # the rule a flat name belongs to: those rules apply too.
            host_rules=mcp_rules.host_named_rules(perms, key),
        )
        if found:
            return [deny(m) for m in found]
    elif not _head_allowed(key, perms.mcp_allowlist):
        return [deny(f"MCP tool '{key}' not in mcp_allowlist {perms.mcp_allowlist}")]
    else:
        ruled = mcp_rules.ruled_under_host_name(perms, key)
        if ruled is not None:
            return [
                deny(
                    f"MCP tool '{key}' has an argument rule under '{ruled}'; the host names "
                    f"the tool '{key}', so write the rule with that name"
                )
            ]
    out: list[Violation] = []
    home = os.environ.get("HOME")
    for name, placed in mcp_rules.path_shaped_strings(step.arguments, home):
        if key == _SPAWN_TOOL_KEY and name == "path":
            continue  # the warden's spawn check reads this file, with its own tier and words
        if not os.path.lexists(placed):
            continue
        norm = posixpath.normpath(placed)
        if os.path.isdir(placed):
            ok = _path_matches_any(norm, perms.file_read) and _path_matches_any(
                norm + "/_/_", perms.file_read
            )
        else:
            ok = _path_matches_any(norm, perms.file_read)
        if not ok:
            out.append(
                deny(
                    f"MCP tool '{key}': argument '{name}' reads {placed} outside file_read "
                    f"{perms.file_read}; name it in mcp_rules with path_in to allow it",
                    argument=name,
                )
            )
    return out


def check_permissions(
    plan: ActionPlan,
    envelope: Envelope,
    *,
    strict: bool = False,
    base: str | None = None,
    fence_log: list[str] | None = None,
) -> list[Violation]:
    """Check that every step in the plan is permitted by the envelope.

    Stage 1 of the verification pipeline. Uses simple set/string/glob
    operations — no Z3 required. Returns an empty list if all steps
    are permitted.

    Under ``strict`` mode (default-on for high/physical stakes) an UNKNOWN step
    type — a custom ``@step_type`` with no permission surface or handler — is
    rejected: an unverifiable effect cannot be admitted in a high-stakes plan.

    ``fence_log`` is for a fenced call (ADR-0028). When it is a list, the
    shell-access findings (a shell read or write outside ``file_read`` /
    ``file_write``, or one that cannot be placed) go into it as messages and
    are not violations: the kernel fence is the file boundary. Every other
    check is the same.
    """
    violations: list[Violation] = []
    perms = envelope.permissions

    for step in plan.steps:
        match step.type:
            case "shell":
                if not perms.shell:
                    violations.append(
                        Violation(
                            stage="permissions",
                            message=f"Step '{step.id}' requires shell but envelope forbids it",
                            detail={"step": step.id},
                        )
                    )
                    continue
                shell_violations = _check_shell_command(
                    step.command,
                    step.id,
                    perms,
                    envelope.shell_interpreter_policy,
                    base=base,
                )
                violations.extend(shell_violations)
                # A head the allowlist refused already denies the step; naming
                # its files too would only repeat it. Every other refusal (a
                # metacharacter line, an interpreter) still names the files.
                if not any("command_head" in v.detail for v in shell_violations):
                    accesses = _check_shell_accesses(step.command, step.id, perms, base)
                    if fence_log is None:
                        violations.extend(accesses)
                    else:
                        # The kernel fence does not limit the network, so a
                        # /dev/tcp or /dev/udp access is never relaxed.
                        for v in accesses:
                            if _names_net_device(v):
                                violations.append(v)
                            else:
                                fence_log.append(v.message)
            case "network":
                if not perms.network:
                    violations.append(
                        Violation(
                            stage="permissions",
                            message=f"Step '{step.id}' requires network but envelope forbids it",
                            detail={"step": step.id},
                        )
                    )
                    continue
                # Scheme allowlist — urllib honors file://, ftp://, data: too, so
                # a NetworkStep(url='file:///etc/passwd') would read a local file,
                # bypassing file_read permissions. Only http(s) is a network fetch.
                scheme = (urlparse(step.url).scheme or "").lower()
                if scheme not in ("http", "https"):
                    violations.append(
                        Violation(
                            stage="permissions",
                            message=(
                                f"Step '{step.id}' network URL scheme '{scheme}' not allowed "
                                f"(only http/https); got {step.url!r}"
                            ),
                            detail={"step": step.id, "scheme": scheme, "url": step.url},
                        )
                    )
                    continue
                if perms.network_hosts:
                    allowed_hosts = {h.lower() for h in perms.network_hosts}
                    host = (urlparse(step.url).hostname or "").lower()
                    if getattr(step, "_is_web_search", False) and host == "web-search.invalid":
                        requested_domains = getattr(step, "_allowed_domains", None)
                        if requested_domains is not None:
                            if not isinstance(requested_domains, list) or any(
                                not isinstance(d, str) or not d.strip() for d in requested_domains
                            ):
                                violations.append(
                                    Violation(
                                        stage="permissions",
                                        message=(
                                            f"Step '{step.id}' WebSearch allowed_domains must be "
                                            f"a list of non-empty hostnames"
                                        ),
                                        detail={"step": step.id, "url": step.url},
                                    )
                                )
                                continue
                            for domain in requested_domains:
                                dhost = domain.strip().lower()
                                if dhost not in allowed_hosts:
                                    violations.append(
                                        Violation(
                                            stage="permissions",
                                            message=(
                                                f"Step '{step.id}' network host '{dhost}' not in "
                                                f"network_hosts allowlist {perms.network_hosts}"
                                            ),
                                            detail={
                                                "step": step.id,
                                                "host": dhost,
                                                "url": step.url,
                                            },
                                        )
                                    )
                                    break
                        continue
                    if host not in allowed_hosts:
                        violations.append(
                            Violation(
                                stage="permissions",
                                message=(
                                    f"Step '{step.id}' network host '{host}' not in "
                                    f"network_hosts allowlist {perms.network_hosts}"
                                ),
                                detail={"step": step.id, "host": host, "url": step.url},
                            )
                        )
            case "file_read":
                if not _path_matches_any(step.path, perms.file_read):
                    violations.append(
                        Violation(
                            stage="permissions",
                            message=(
                                f"Step '{step.id}' file_read path '{step.path}' "
                                f"not permitted by file_read {perms.file_read}"
                            ),
                            detail={"step": step.id, "path": step.path},
                        )
                    )
            case "file_write":
                if not _path_matches_any(step.path, perms.file_write):
                    violations.append(
                        Violation(
                            stage="permissions",
                            message=(
                                f"Step '{step.id}' file_write path '{step.path}' "
                                f"not permitted by file_write {perms.file_write}"
                            ),
                            detail={"step": step.id, "path": step.path},
                        )
                    )
            case "mcp":
                # v0.32: MCP tool call. Deny-by-default — the ``server/tool`` key
                # must match an entry in ``mcp_allowlist`` (literal or glob). An
                # empty allowlist admits nothing, so an MCPStep never verifies
                # vacuously against an envelope that didn't name its tool.
                key = f"{step.server}/{step.tool}"
                violations.extend(_check_mcp_step(step, key, perms, base))
            case "agentic":
                violations.extend(_check_agentic_step(step, perms))
            # task/skill steps carry no permission-stage surface here: a TaskStep
            # is a contained pure-reasoning leaf (checked by _check_delegation_safety),
            # and a SkillStep's surface is the subsumption stage
            # (check_skill_delegations), not this per-step permission match.
            case _:
                # Unknown custom @step_type: no permission surface, no handler.
                # Fail closed under strict mode (an unverifiable effect can't run
                # in a high-stakes plan); pass under non-strict (the trust mode).
                # A kit declares its own domain step types in the envelope's
                # custom_step_allowlist to opt them in under strict.
                if (
                    strict
                    and step.type not in _KNOWN_STEP_TYPES
                    and step.type not in perms.custom_step_allowlist
                ):
                    violations.append(
                        Violation(
                            stage="permissions",
                            message=(
                                f"Step '{step.id}' has unverifiable step type "
                                f"'{step.type}' (no permission surface or handler); "
                                f"rejected under strict mode"
                            ),
                            detail={"step": step.id, "type": step.type},
                        )
                    )

    return violations


def check_skill_delegations(
    plan: ActionPlan,
    envelope: Envelope,
    *,
    strict: bool,
    timeout_ms: int = 2000,
    warnings_out: list[str] | None = None,
) -> list[Violation]:
    """Prove every SkillStep's contract is subsumed by the caller's envelope.

    A SkillStep names a skill and (optionally) carries the skill's published
    ``contract_envelope``. The delegation is safe iff the caller's envelope
    subsumes that contract — every action the skill can legally take is already
    admissible for the caller. Z3 answers this symbolically and, on failure,
    hands back the concrete step the skill could emit that violates policy.

    An opaque SkillStep (no ``contract_envelope``) declares no surface: under
    strict mode that is a hard rejection (a high-stakes caller refuses to
    delegate to something it cannot bound); under lenient mode it is surfaced as
    a warning and allowed. Mirrors the opaque-invariant policy in
    ``_check_predicate_item``.

    A Z3 timeout while proving subsumption is a Violation in every mode, at
    every stakes level. Unlike verify()'s other Z3 stages, it is never kept
    as a warning: an unproved delegation must never run.
    """
    skill_steps = [s for s in plan.steps if getattr(s, "type", None) == "skill"]
    if not skill_steps:
        return []
    # Local imports avoid the contracts.py↔models.py↔verify.py cycle. A SkillStep
    # IS a delegation, so its non-opaque check is exactly verify_delegation — reuse
    # it rather than re-deriving subsumption + counterexample formatting (and get
    # its signature / unverified-invariant handling for free).
    from opendaisugi.contracts import Contract, verify_delegation

    violations: list[Violation] = []
    for step in skill_steps:
        contract_env = getattr(step, "contract_envelope", None)
        if contract_env is None:
            msg = (
                f"Step '{step.id}' invokes opaque skill '{step.skill_id}' with no "
                f"contract_envelope; delegation cannot be proved subsumed"
            )
            if strict:
                violations.append(
                    Violation(
                        stage="delegation",
                        message=msg + " (strict mode rejects)",
                        detail={
                            "step": step.id,
                            "skill_id": step.skill_id,
                            "reason": "opaque_skill",
                        },
                        suggested_remediation=(
                            "attach the skill's published contract_envelope so subsumption "
                            "can be proved, or lower stakes below high to allow it"
                        ),
                    )
                )
            elif warnings_out is not None:
                warnings_out.append(msg + " (allowed under lenient mode)")
            continue
        contract = Contract(
            contract_id=f"skillstep:{step.id}",
            skill_id=step.skill_id,
            envelope=contract_env,
        )
        timeout: VerificationTimeout | None = None
        try:
            decision = verify_delegation(envelope, contract, strict=strict, timeout_ms=timeout_ms)
        except VerificationTimeout as e:
            timeout = e
        else:
            if decision.subsumption.timed_out:
                timeout = VerificationTimeout("; ".join(decision.subsumption.reasons))
        if timeout is not None:
            # An unfinished proof never lets a delegation through, in any
            # mode: a delegation hands authority to code this caller cannot
            # see, so a warning here would be an allow.
            violations.append(
                _z3_timeout_violation(
                    timeout,
                    which="skill-delegation subsumption",
                    stage="delegation",
                    detail={"step": step.id, "skill_id": step.skill_id},
                )
            )
            continue
        if not decision.allowed:
            violations.append(
                Violation(
                    stage="delegation",
                    message=(
                        f"Step '{step.id}' skill '{step.skill_id}' delegation refused: "
                        f"{decision.reason}"
                    ),
                    detail={"step": step.id, "skill_id": step.skill_id, "reason": "not_subsumed"},
                )
            )
        elif decision.unverified_invariants and warnings_out is not None:
            warnings_out.append(
                f"Step '{step.id}' skill '{step.skill_id}' has unverified invariants: "
                f"{sorted(decision.unverified_invariants)}"
            )
    return violations


def verify(
    plan: ActionPlan,
    envelope: Envelope,
    *,
    z3_timeout_ms: int = 500,
    strict: bool | None = None,
    aliases: AliasRegistry | None = None,
    dialect_pin: str | None = None,
    dialect_base: str | None = None,
    fenced: bool = False,
) -> VerificationResult:
    """Run the full verification pipeline: permissions → Z3 → DAG.

    A Z3 timeout (Z3 answered ``unknown``) is a warning by default, so a
    transient budget exhaustion does not block verification. Under strict
    mode, or for a physical-stakes envelope, the same timeout is a Violation
    instead: an unfinished check must never let a call through, and physical
    stakes forces this even if the caller passed ``strict=False``.

    When ``OPENDAISUGI_CONFORMANCE_RECORD`` is set, the (plan, envelope,
    options, result) tuple is appended to the conformance corpus — the
    language-neutral oracle the multi-client rewrites verify against. Calls
    carrying an alias registry are skipped (a registry is process state, so
    the case would not be self-contained).

    ``dialect_pin`` is the dialect hash the operator enforces
    (``config.yaml`` ``dialect_enforce``). None is audit: an invariant whose
    type names a word of the system dialect (``dialect.py``) is evaluated,
    and a would-deny is a warning that starts with ``dialect.AUDIT_PREFIX``;
    the verdict does not change. A pin equal to ``dialect.DIALECT_HASH``
    enforces the words. Any other pin makes every use of a word a violation.

    ``dialect_base`` is the directory a word's relative target and the
    plan's relative write paths are placed from (the warden passes the call's
    cwd). Only an absolute path counts; it is normalized. None places
    nothing.

    ``fenced`` is true for a call the resident warden found under a fence run
    (ADR-0028). The shell-access findings are then warnings that start with
    ``FENCE_PREFIX``, not violations, and the rest of the pipeline runs.
    """
    base = _dialect_base(dialect_base)
    result = _verify(
        plan,
        envelope,
        z3_timeout_ms=z3_timeout_ms,
        strict=strict,
        aliases=aliases,
        dialect_pin=dialect_pin,
        dialect_base=base,
        fenced=fenced,
    )
    if aliases is None:
        options: dict = {"strict": strict, "z3_timeout_ms": z3_timeout_ms}
        if dialect_pin is not None:
            options["dialect_pin"] = dialect_pin
        if base is not None:
            options["dialect_base"] = base
        if fenced:
            options["fenced"] = True
        conformance.record_verify(plan, envelope, options, result)
    return result


def _verify(
    plan: ActionPlan,
    envelope: Envelope,
    *,
    z3_timeout_ms: int = 500,
    strict: bool | None = None,
    aliases: AliasRegistry | None = None,
    dialect_pin: str | None = None,
    dialect_base: str | None = None,
    fenced: bool = False,
) -> VerificationResult:
    """The pipeline behind ``verify()``: permissions → Z3 → DAG.

    The first failing stage short-circuits the pipeline. Z3 timeouts are
    added as warnings (not violations) so verification is not blocked by
    transient Z3 budget exhaustion on complex envelopes, except under strict
    mode, or for a physical-stakes envelope, where a timeout is a Violation
    instead: an unfinished check must never let a call through (see
    ``_z3_timeout_is_violation``).

    All checks are sync and pure — no I/O.
    """
    t0 = time.monotonic()
    effective_strict = resolve_strict(strict, envelope)
    violations: list[Violation] = []
    warnings: list[str] = []
    _log.debug(
        "verify.start",
        extra={
            "task": plan.task,
            "steps": len(plan.steps),
            "stakes": getattr(envelope, "stakes", None),
            "z3_timeout_ms": z3_timeout_ms,
        },
    )

    # Stage 0.5 (v0.19): delegation safety. Refuse to delegate physical-
    # stakes plans to LLM-backed executors. Steps that opt into delegation
    # (preferred_model is set) and whose envelope is stakes='physical' are
    # rejected before any other check — robotic motions cannot be delegated
    # to a model whose arguments static verification can't ground.
    violations.extend(_check_delegation_safety(plan, envelope))
    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    # Stage 1: permissions
    fence_log: list[str] | None = [] if fenced else None
    violations.extend(
        check_permissions(
            plan, envelope, strict=effective_strict, base=dialect_base, fence_log=fence_log
        )
    )
    warnings.extend(FENCE_PREFIX + m for m in fence_log or [])
    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    # Stage 1b (v0.32): skill-delegation subsumption. Each SkillStep's contract
    # envelope must be subsumed by the caller's — proved via Z3, opaque skills
    # checked by strict. Its own stage so check_permissions stays Z3-free.
    violations.extend(
        check_skill_delegations(
            plan,
            envelope,
            strict=effective_strict,
            timeout_ms=z3_timeout_ms,
            warnings_out=warnings,
        )
    )
    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    # Stage 2: Z3 self-consistency + plan-vs-envelope
    try:
        violations.extend(check_envelope_self_consistency(envelope, timeout_ms=z3_timeout_ms))
    except VerificationTimeout as e:
        if _z3_timeout_is_violation(effective_strict, envelope):
            violations.append(
                _z3_timeout_violation(e, which="envelope self-consistency check", stage="z3")
            )
        else:
            warnings.append(str(e))
    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    try:
        violations.extend(check_plan_against_envelope(plan, envelope, timeout_ms=z3_timeout_ms))
    except VerificationTimeout as e:
        if _z3_timeout_is_violation(effective_strict, envelope):
            violations.append(_z3_timeout_violation(e, which="plan-vs-envelope check", stage="z3"))
        else:
            warnings.append(str(e))
    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    # Stage 2b: predicate-algebra invariants + postconditions
    violations.extend(
        _check_predicate_invariants(
            plan,
            envelope,
            strict=effective_strict,
            aliases=aliases,
            warnings_out=warnings,
            dialect_pin=dialect_pin,
            dialect_base=dialect_base,
        )
    )
    # Stage 2c: numerical trajectory checks (robotics Z3 — not expressible as predicates)
    try:
        violations.extend(check_plan_invariants(plan, envelope, timeout_ms=z3_timeout_ms))
    except VerificationTimeout as e:
        if _z3_timeout_is_violation(effective_strict, envelope):
            violations.append(
                _z3_timeout_violation(e, which="robotics trajectory check", stage="z3")
            )
        else:
            warnings.append(str(e))

    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    # Stage 3: DAG
    from opendaisugi.dag import check_dag  # only when a plan reaches this stage

    violations.extend(check_dag(plan))

    return _result(plan, envelope, violations, warnings, t0)


def verify_step(
    step,
    envelope: Envelope,
    *,
    z3_timeout_ms: int = 500,
) -> VerificationResult:
    """Lightweight per-step verification (v0.22+).

    Skips envelope-only Z3 checks (``check_envelope_self_consistency`` and
    ``check_plan_against_envelope``) — both are pure functions of the
    envelope, so re-running them per step on a singleton plan re-proves
    the same thing the whole-plan ``verify()`` already proved. Keeps the
    per-step checks that *do* depend on the step: delegation safety,
    permissions (the actual safety check), robotics trajectory checks, and a
    (trivially-singleton) DAG.

    Predicate-algebra invariants/postconditions are plan-level and are NOT
    re-run here — and therefore neither are the v0.27.0 strict-mode checks
    (opaque-invariant rejection, vacuity, alias resolution), which ride that
    same path. They are the whole-plan ``verify()``'s responsibility; the
    caller MUST run ``verify(plan, envelope, strict=...)`` once up front to
    get strict enforcement. ``verify_step`` is the per-step hot-path warden, not
    a substitute for it.

    Drops per-step verify cost from ~3.5ms to ~0.1-0.3ms on a 20-step plan,
    a ~10-30× win on the supervisor's hot path.

    A Z3 timeout in the robotics trajectory check is a Violation under strict
    mode or for a physical-stakes envelope, the same rule ``verify()`` uses.
    This is the path a robot's own motion is checked against before it runs.
    """
    t0 = time.monotonic()
    violations: list[Violation] = []
    warnings: list[str] = []

    plan = ActionPlan(source="per-step-verify", task=envelope.task, steps=[step])

    violations.extend(_check_delegation_safety(plan, envelope))
    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    violations.extend(check_permissions(plan, envelope, strict=resolve_strict(None, envelope)))
    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    # Skill-delegation subsumption is step-local (the SkillStep carries its own
    # contract), so it belongs on the per-step hot path too. strict is resolved
    # from the envelope here since verify_step takes no strict kwarg.
    violations.extend(
        check_skill_delegations(
            plan,
            envelope,
            strict=resolve_strict(None, envelope),
            timeout_ms=z3_timeout_ms,
            warnings_out=warnings,
        )
    )
    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    # Predicate-algebra invariants (forall_steps / exists_step / quantified
    # claims over the whole plan) are deliberately NOT re-run here. They are
    # plan-level by definition — running them on a singleton plan would
    # report false rejections (e.g. an exists_step claim that holds on the
    # whole plan trivially fails on most singletons). The whole-plan verify
    # already validated them.

    # Robotics trajectory check still matters per-step — joint targets and
    # velocity ceilings are step-local data, not envelope-only.
    try:
        violations.extend(check_plan_invariants(plan, envelope, timeout_ms=z3_timeout_ms))
    except VerificationTimeout as e:
        if _z3_timeout_is_violation(resolve_strict(None, envelope), envelope):
            violations.append(
                _z3_timeout_violation(e, which="robotics trajectory check", stage="z3")
            )
        else:
            warnings.append(str(e))

    if violations:
        return _result(plan, envelope, violations, warnings, t0)

    # DAG check on a singleton with depends_on=[] is trivial; included for
    # symmetry with the whole-plan path.
    from opendaisugi.dag import check_dag  # only when a plan reaches this stage

    violations.extend(check_dag(plan))

    return _result(plan, envelope, violations, warnings, t0)


def _robotics_backing_missing(type_name: str, perms: Permission) -> str | None:
    """Return the name of the missing backing Permission for a recognized robotics
    invariant, or None if its data is present (or it's not a robotics invariant).

    The z3 trajectory handler silently no-ops when its backing data is absent, so
    a declared robotics invariant with no backing is an unenforced (vacuous) guard.
    """
    # Only flag the genuinely-vacuous cases: an undefined workspace, or a
    # 'bounded' velocity claim with no bound. obstacles=[] legitimately means
    # 'nothing to avoid' (trivially satisfied) and joint_limits={} means 'defer
    # to the MJCF-declared limits' — neither is an unenforced guard.
    if type_name == "end_effector_in_workspace" and perms.workspace_bounds is None:
        return "workspace_bounds"
    if type_name == "velocity_bounded" and perms.velocity_limit is None:
        return "velocity_limit"
    return None


def _normalize_expr(raw):
    if raw is None:
        return None
    if isinstance(raw, dict):
        return parse_expression(raw)
    return raw


def _check_delegation_safety(plan: ActionPlan, envelope: Envelope) -> list[Violation]:
    """v0.19 L4: refuse to delegate physical-stakes plans.

    A plan whose envelope is stakes='physical' AND any step has a
    preferred_model hint will be rejected. The rationale: LLM-produced
    arguments for joint trajectories or end-effector poses cannot be
    statically grounded; there is no safe way to delegate motion to a
    cheap model. Software stakes (low/medium/high) can delegate freely.
    """
    if getattr(envelope, "stakes", None) != "physical":
        return []
    violations: list[Violation] = []
    for step in plan.steps:
        # An AgenticStep is inherently delegated (a tool-using sub-agent),
        # so physical stakes refuse it outright — with or without a
        # preferred_model hint.
        if getattr(step, "type", None) == "agentic":
            violations.append(
                Violation(
                    stage="permissions",
                    message=(
                        f"Step '{step.id}' is an agentic delegation but envelope "
                        f"stakes='physical'; physical-stakes plans cannot be "
                        f"LLM-delegated"
                    ),
                    detail={"step": step.id, "stakes": "physical"},
                )
            )
            continue
        if getattr(step, "preferred_model", None):
            violations.append(
                Violation(
                    stage="permissions",
                    message=(
                        f"Step '{step.id}' requests delegation to "
                        f"'{step.preferred_model}' but envelope stakes='physical'; "
                        f"physical-stakes plans cannot be LLM-delegated"
                    ),
                    detail={
                        "step": step.id,
                        "stakes": "physical",
                        "preferred_model": step.preferred_model,
                    },
                )
            )
    return violations


def _dialect_word(label: str, type_name: str, expr) -> str | None:
    """The word an opaque invariant names in its type, or None."""
    if label != "invariant" or expr is not None or not isinstance(type_name, str):
        return None
    from opendaisugi.dialect import word_for

    return word_for(type_name)


def _dialect_base(base: object) -> str | None:
    """The base a word is placed from: an absolute path, normalized, else None."""
    if not isinstance(base, str) or not base.startswith("/"):
        return None
    return posixpath.normpath(base)


def _word_verdict(
    word: str, target: str, plan: ActionPlan, envelope: Envelope, base: str | None = None
) -> tuple[bool, str]:
    """Unfold ``word(target)``, placed from ``base``, and evaluate the kernel
    term.

    Returns (holds, why). ``why`` says what fails: a step and the path it
    writes, a step whose writes cannot be read, a target outside the
    supported globs, or an evaluation error.
    """
    from opendaisugi.dialect import UnsupportedGlob, glob_regex, resolve_target, unfold, witness

    try:
        expr = unfold(word, target, base)
    except UnsupportedGlob as e:
        return False, f"the target is not a supported glob ({e})"
    try:
        holds = evaluate_predicate(expr, plan, envelope)
    except Exception as e:  # noqa: BLE001 - an error is a deny, never a pass
        return False, f"evaluation error: {e}"
    if holds:
        return True, ""
    return False, witness(glob_regex(resolve_target(target, base)), plan, base)


def _audit_word(
    type_name: str,
    word: str,
    target: str | None,
    plan: ActionPlan,
    envelope: Envelope,
    warnings_out: list[str] | None,
    base: str | None = None,
) -> None:
    """Record a word's would-deny as a warning. The verdict does not change."""
    from opendaisugi.dialect import AUDIT_PREFIX, target_of

    glob = target_of(word, target)
    holds, why = _word_verdict(word, glob, plan, envelope, base)
    if holds:
        return
    msg = f"{AUDIT_PREFIX}invariant '{type_name}' is {word}('{glob}'); {why}; enforcing would deny"
    if warnings_out is not None:
        warnings_out.append(msg)
    else:
        _log.warning(msg)


def _enforce_word(
    label: str,
    type_name: str,
    word: str,
    target: str | None,
    plan: ActionPlan,
    envelope: Envelope,
    dialect_pin: str,
    base: str | None = None,
) -> list[Violation]:
    """Decide an invariant that names a word, under an enforcement pin."""
    from opendaisugi.dialect import DIALECT_HASH, target_of

    glob = target_of(word, target)
    if dialect_pin != DIALECT_HASH:
        return [
            Violation(
                stage="predicate",
                message=(
                    f"{label} '{type_name}' is the word {word}, but the enforced dialect "
                    f"'{dialect_pin}' is not this build's dialect '{DIALECT_HASH}'"
                ),
                detail={
                    label: type_name,
                    "word": word,
                    "reason": "dialect_pin_mismatch",
                    "suggested_remediation": (
                        f"read the definitions of dialect '{DIALECT_HASH}', then set "
                        f"dialect_enforce: {DIALECT_HASH} in config.yaml"
                    ),
                },
            )
        ]
    holds, why = _word_verdict(word, glob, plan, envelope, base)
    if holds:
        return []
    return [
        Violation(
            stage="predicate",
            message=f"{label} '{type_name}' violated: {word}('{glob}'); {why}",
            detail={
                label: type_name,
                "word": word,
                "target": glob,
                "dialect": DIALECT_HASH,
                "reason": "word_violated",
            },
        )
    ]


def _check_predicate_item(
    *,
    label: str,
    type_name: str,
    raw_expr,
    target: str | None = None,
    enforce: bool,
    description,
    plan: ActionPlan,
    envelope: Envelope,
    strict: bool,
    aliases: AliasRegistry | None,
    warnings_out: list[str] | None,
    dialect_pin: str | None = None,
    dialect_base: str | None = None,
) -> list[Violation]:
    """Run one invariant or postcondition through the full predicate pipeline:
    opaque strict-reject -> alias resolution -> vacuity -> evaluation.

    ``label`` is ``"invariant"`` or ``"postcondition"``; it appears in messages
    and is the key under which the type name is stored in ``Violation.detail`` —
    so both paths produce structurally identical, parallel diagnostics. Sharing
    this body is what keeps the postcondition loop from drifting back into a
    silent fail-open (v0.27.0).
    """
    if not enforce:
        return []
    expr = _normalize_expr(raw_expr)

    # An opaque invariant whose type names a word of the system dialect.
    # Audit (no pin): the ordinary opaque handling below decides, and the
    # word's would-deny becomes a warning. Enforce: the word decides.
    word = _dialect_word(label, type_name, expr)
    if word is not None:
        if dialect_pin is not None:
            return _enforce_word(
                label, type_name, word, target, plan, envelope, dialect_pin, dialect_base
            )
        _audit_word(type_name, word, target, plan, envelope, warnings_out, dialect_base)

    # Opaque item: no predicate to evaluate. Recognized robotics types are
    # discharged by z3_checks.check_plan_invariants — but ONLY for invariants;
    # check_plan_invariants iterates envelope.invariants, never postconditions.
    # So the carve-out applies to invariants alone: an opaque postcondition (or
    # any other opaque type) declares a safety property nothing discharges, and
    # under strict mode that must be a loud rejection, not a silent pass.
    if expr is None:
        # A recognized robotics invariant is 'discharged elsewhere' by the z3
        # trajectory handler — but that handler NO-OPS when its backing
        # Permission data is absent (workspace_bounds/velocity_limit/...). So a
        # declared-but-unbacked robotics invariant is silently vacuous even at
        # physical stakes: reject it (fail-closed) rather than trust an unenforced
        # guard.
        backing_reason = (
            _robotics_backing_missing(type_name, envelope.permissions)
            if label == "invariant"
            else None
        )
        if backing_reason is not None:
            return [
                Violation(
                    stage="predicate",
                    message=(
                        f"invariant '{type_name}' is declared but its backing permission "
                        f"({backing_reason}) is absent; the check no-ops and the invariant "
                        f"is unenforced — add the bound or remove the invariant"
                    ),
                    detail={label: type_name, "reason": "robotics_invariant_unbacked"},
                )
            ]
        discharged_elsewhere = (
            (label == "invariant" and type_name in RECOGNIZED_OPAQUE_TYPES)
            # v0.28.3: stage2 has concrete handlers for exit_code /
            # file_exists / file_size_range — those postcondition types
            # are discharged at the post-execution check, not "opaque
            # unverifiable" at Stage 1.
            or (label == "postcondition" and type_name in RECOGNIZED_STAGE2_POSTCONDITION_TYPES)
        )
        if discharged_elsewhere:
            return []
        if word is not None:
            # A dialect word with no pin is audited (warning above): below
            # strict stakes it passes, at strict stakes it is rejected.
            if not strict:
                return []
            return [
                Violation(
                    stage="predicate",
                    message=f"{label} '{type_name}' declares a safety property with no "
                    f"verifiable expr; cannot be discharged under strict mode",
                    detail={
                        label: type_name,
                        "reason": "opaque_unrecognized",
                        "suggested_remediation": "add an `expr` to make it verifiable, "
                        "or set enforce=False to keep it as documentation",
                    },
                )
            ]
        # SG-8: a safety property nothing can check is never a silent pass,
        # at any stakes.
        return [
            Violation(
                stage="predicate",
                message=f"{label} '{type_name}' declares a safety property with no "
                f"verifiable expr and no definition; nothing can discharge it",
                detail={
                    label: type_name,
                    "reason": "opaque_unrecognized",
                    "suggested_remediation": "add an `expr` to make it verifiable, "
                    "or set enforce=False to keep it as documentation",
                },
            )
        ]

    # Resolve alias references through the registry (if provided). An unresolved
    # AliasRef with no registry is a loud Violation, not a silent pass — that
    # would reintroduce the fail-open bug.
    if isinstance(expr, AliasRef):
        if aliases is None:
            return [
                Violation(
                    stage="predicate",
                    message=f"{label} '{type_name}' references unresolved alias '{expr.name}'; "
                    f"pass an AliasRegistry via aliases= to verify()",
                    detail={
                        label: type_name,
                        "reason": "unresolved_alias",
                        "alias": expr.name,
                        "suggested_remediation": "register the alias in an AliasRegistry and pass aliases= to verify()",
                    },
                )
            ]
        try:
            expr = aliases.resolve(expr)
        except UnknownAliasError as e:
            # The unresolved name may be a NESTED ref discovered during recursive
            # resolution, not the outer AliasRef — report the actual missing name.
            missing = e.args[0] if e.args else expr.name
            return [
                Violation(
                    stage="predicate",
                    message=f"{label} '{type_name}' references unresolved alias '{missing}'",
                    detail={
                        label: type_name,
                        "reason": "unresolved_alias",
                        "alias": missing,
                        "suggested_remediation": "register the alias in an AliasRegistry and pass aliases= to verify()",
                    },
                )
            ]
        except Exception as e:
            return [
                Violation(
                    stage="predicate",
                    message=f"{label} '{type_name}' alias resolution error: {e}",
                    detail={label: type_name},
                )
            ]
    elif aliases is not None:
        # Resolve any nested alias refs within the expression tree.
        try:
            expr = aliases.resolve(expr)
        except Exception:
            # If resolution fails on a non-AliasRef expr, fall through to evaluation as-is.
            pass

    # Vacuity check before evaluation.
    # - contradiction: always a hard error (DoS-class bug — envelope can never pass).
    # - tautology: hard error under strict; warning under non-strict.
    try:
        from opendaisugi.vacuity import check_vacuity

        vacuity_verdict = check_vacuity(expr)
    except Exception:
        # Unsupported expr, Z3 unavailable, timeout — skip and fall through to eval.
        vacuity_verdict = "non_trivial"

    if vacuity_verdict == "contradiction":
        return [
            Violation(
                stage="predicate",
                message=f"{label} '{type_name}' can never be satisfied (unsatisfiable); "
                f"the envelope can never pass — fix the predicate",
                detail={
                    label: type_name,
                    "reason": "contradiction",
                    "suggested_remediation": f"this {label} is unsatisfiable (always false); "
                    f"the envelope can never pass — fix the predicate",
                },
            )
        ]
    if vacuity_verdict == "tautology":
        if strict:
            return [
                Violation(
                    stage="predicate",
                    message=f"{label} '{type_name}' is a tautology (constrains nothing); "
                    f"tighten the predicate or remove it",
                    detail={
                        label: type_name,
                        "reason": "tautology",
                        "suggested_remediation": f"this {label} constrains nothing; "
                        f"tighten the predicate or remove it",
                    },
                )
            ]
        # Non-strict: surface as a result warning (not just a log line), then evaluate.
        _taut_msg = (
            f"{label} '{type_name}' is a tautology (constrains nothing); "
            f"tighten the predicate or remove it"
        )
        if warnings_out is not None:
            warnings_out.append(_taut_msg)
        else:
            # No warnings sink (direct caller / default) — keep at least a log floor
            # so the tautology signal is never wholly invisible.
            _log.warning(_taut_msg)

    try:
        ok = evaluate_predicate(expr, plan, envelope)
    except Exception as e:
        return [
            Violation(
                stage="predicate",
                message=f"{label} '{type_name}' evaluation error: {e}",
                detail={label: type_name},
            )
        ]
    if not ok:
        return [
            Violation(
                stage="predicate",
                message=f"{label} '{type_name}' violated",
                detail={label: type_name, "description": description},
            )
        ]
    return []


def _check_predicate_invariants(
    plan: ActionPlan,
    envelope: Envelope,
    *,
    strict: bool = False,
    aliases: AliasRegistry | None = None,
    warnings_out: list[str] | None = None,
    dialect_pin: str | None = None,
    dialect_base: str | None = None,
) -> list[Violation]:
    """Evaluate predicate-algebra invariants and postconditions against the plan.

    Invariants and postconditions run through the SAME pipeline
    (``_check_predicate_item``) so an opaque/aliased/tautological postcondition
    is treated exactly as the equivalent invariant — no asymmetric fail-open.
    """
    violations: list[Violation] = []
    for inv in envelope.invariants:
        violations.extend(
            _check_predicate_item(
                label="invariant",
                type_name=inv.type,
                raw_expr=inv.expr,
                target=inv.target,
                enforce=inv.enforce,
                description=inv.description,
                plan=plan,
                envelope=envelope,
                strict=strict,
                aliases=aliases,
                warnings_out=warnings_out,
                dialect_pin=dialect_pin,
                dialect_base=dialect_base,
            )
        )
    for pc in envelope.postconditions:
        violations.extend(
            _check_predicate_item(
                label="postcondition",
                type_name=pc.type,
                raw_expr=pc.expr,
                enforce=pc.enforce,
                description=pc.description,
                plan=plan,
                envelope=envelope,
                strict=strict,
                aliases=aliases,
                warnings_out=warnings_out,
                dialect_pin=dialect_pin,
                dialect_base=dialect_base,
            )
        )
    return violations


def _result(
    plan: ActionPlan,
    envelope: Envelope,
    violations: list[Violation],
    warnings: list[str],
    t0: float,
) -> VerificationResult:
    duration_ms = (time.monotonic() - t0) * 1000
    result = VerificationResult(
        ok=len(violations) == 0,
        violations=violations,
        warnings=warnings,
        envelope_id=envelope.id,
        plan_id=plan.id,
        duration_ms=duration_ms,
    )
    if result.ok:
        _log.info(
            "verify.pass",
            extra={
                "envelope_id": envelope.id,
                "plan_id": plan.id,
                "duration_ms": duration_ms,
                "warnings": len(warnings),
            },
        )
    else:
        _log.warning(
            "verify.fail",
            extra={
                "envelope_id": envelope.id,
                "plan_id": plan.id,
                "duration_ms": duration_ms,
                "violation_count": len(violations),
                "violation_stages": sorted({v.stage for v in violations}),
            },
        )
    return result
