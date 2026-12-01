"""Vacuity detection: is a compiled predicate trivially true or false? (v0.27.0)

A tautology constrains nothing (safety-theater); a contradiction blocks
everything (a DoS-class bug — the envelope can never pass). Soft (llm_check)
nodes are left UNCONSTRAINED so a predicate that is only "true" because a soft
Bool is free is NOT mis-reported as a real tautology.

Detection is performed symbolically over a single free symbolic step, matching
the encoding used in subsumption (``subsumption.py``). Quantifiers
(``ForallSteps``, ``ExistsStep``) are stripped so the inner predicate is
compiled once over the symbolic step — sufficient to detect per-step vacuity.
For plan-level quantifiers without quantified variables (``DependsOn``,
``Before``), the raw expression is compiled directly.
"""

from __future__ import annotations

from collections import OrderedDict
from dataclasses import dataclass
from typing import TYPE_CHECKING, Literal

import z3

from opendaisugi import z3_checks
from opendaisugi.predicate import ExistsStep, Expression, ForallOutputs, ForallSteps
from opendaisugi.predicate_z3 import _compile_scalar, _Scope

if TYPE_CHECKING:
    from opendaisugi.models import ActionStep, Envelope

Verdict = Literal["tautology", "contradiction", "non_trivial"]
WitnessKind = Literal["shell", "file_read", "file_write", "network", "mcp"]


@dataclass(frozen=True)
class EnvelopeWitness:
    """One concrete action that an envelope admits, verified by ``verify()``."""

    kind: WitnessKind
    example: str
    step: ActionStep
    summary: str

    def __str__(self) -> str:
        return self.summary


# v0.28.6: bounded LRU cache. A typical envelope has 3-5 invariants and every
# call to ``verify()`` previously rebuilt the Z3 solvers per invariant. The
# cache keys on the JSON serialization of the (already alias-resolved)
# expression so structurally-identical predicates hit. Bounded to 512 entries
# so a hostile caller cannot blow process memory by churning unique exprs.
_VACUITY_CACHE: "OrderedDict[tuple[str, int], Verdict]" = OrderedDict()
_VACUITY_CACHE_MAX = 512


def _cache_key(expr: Expression, timeout_ms: int) -> tuple[str, int]:
    # model_dump_json is canonical for Pydantic — equal predicates hash equal.
    # Timeout is part of the key because changing the budget can flip a
    # ``non_trivial`` (Z3 unknown) into a real verdict; mixing both under the
    # same key would be unsound.
    return (expr.model_dump_json(), timeout_ms)


def clear_vacuity_cache() -> None:
    """Drop every cached vacuity verdict. Test-only helper."""
    _VACUITY_CACHE.clear()


def check_vacuity(expr: Expression, *, timeout_ms: int = 500) -> Verdict:
    """Return the vacuity verdict for a predicate expression.

    Compiles the expression symbolically (a single free symbolic step, no
    concrete plan required). Soft nodes (``LLMCheck``, unsupported regex) are
    left as free Z3 Booleans so they do not accidentally manufacture a
    tautology or block a contradiction finding.

    Result is memoized in a bounded LRU keyed on
    ``(expr.model_dump_json(), timeout_ms)`` (v0.28.6) — verify() typically
    calls this 3-5 times per envelope and the result is structurally
    deterministic.

    Args:
        expr:        The predicate expression to check.
        timeout_ms:  Z3 solver timeout in milliseconds (default 500 ms).

    Returns:
        ``"tautology"``    — negation is UNSAT; predicate constrains nothing.
        ``"contradiction"`` — predicate itself is UNSAT; envelope can never pass.
        ``"non_trivial"``  — neither (or Z3 timed out / returned unknown).
    """
    try:
        key = _cache_key(expr, timeout_ms)
    except Exception:
        # Non-serializable expr — fall through to the uncached path. Cannot
        # happen for shipped Expression types but keeps the cache from
        # checking correctness on Pydantic's serializer.
        key = None
    if key is not None and key in _VACUITY_CACHE:
        _VACUITY_CACHE.move_to_end(key)
        return _VACUITY_CACHE[key]

    verdict = _compute_vacuity(expr, timeout_ms)

    if key is not None:
        _VACUITY_CACHE[key] = verdict
        if len(_VACUITY_CACHE) > _VACUITY_CACHE_MAX:
            _VACUITY_CACHE.popitem(last=False)
    return verdict


def _compute_vacuity(expr: Expression, timeout_ms: int) -> Verdict:
    # Shared with z3_checks.py/predicate_z3.py/subsumption.py — see
    # Z3_SOLVE_LOCK's docstring in z3_checks.py. check_vacuity() is reached
    # from verify.py's per-invariant/postcondition predicate check (inside
    # the warden's timeout worker thread) and from aliases.py's registration
    # path, both on the same shared Z3 global context the resident warden
    # server's other connection threads may be solving on concurrently. The
    # LRU memo lookup/store around this call stays outside the lock — only
    # the AST-build + both solver.check() calls need it.
    with z3_checks.Z3_SOLVE_LOCK:
        # Strip outer quantifiers — vacuity operates on the per-step/per-output predicate.
        inner: Expression
        if isinstance(expr, (ForallSteps, ExistsStep, ForallOutputs)):
            inner = expr.pred
        else:
            inner = expr

        soft: list[str] = []
        scope = _Scope(prefix="vac", concrete=None)  # fully symbolic — no concrete plan
        term = _compile_scalar(inner, scope, soft, "vac")

        # Domain assumptions (e.g. string variable equality constraints). Soft nodes
        # stay free (not added to any solver).
        assumptions: list[z3.BoolRef] = list(scope.assumptions)

        # --- Contradiction check: is the predicate UNSAT within the domain? ---
        # Assumptions belong here: we ask whether a satisfying assignment exists at all.
        s_sat = z3.Solver()
        s_sat.set("timeout", timeout_ms)
        if assumptions:
            s_sat.add(*assumptions)
        s_sat.add(term)
        sat_result = s_sat.check()
        if sat_result == z3.unsat:
            return "contradiction"

        # --- Tautology check: is the negation UNSAT? ---
        # Assumptions are deliberately NOT added here. Adding them would report a
        # predicate as a tautology when it is only "always true" within the assumed
        # domain — a genuine constraint, not safety-theater. We want unconditional
        # tautologies only.
        s_taut = z3.Solver()
        s_taut.set("timeout", timeout_ms)
        s_taut.add(z3.Not(term))
        taut_result = s_taut.check()
        if taut_result == z3.unsat:
            return "tautology"

        return "non_trivial"


def _step_admitted(step: ActionStep, envelope: Envelope) -> bool:
    """Confirm a synthesized witness step passes runtime ``verify()``."""
    from opendaisugi.models import ActionPlan
    from opendaisugi.verify import verify

    plan = ActionPlan(
        id="witness_preview", source="witness-preview", task=envelope.task, steps=[step]
    )
    try:
        return verify(plan, envelope).ok
    except Exception:
        return False


def _extract_shell_witnesses(
    envelope: Envelope, limit: int, timeout_ms: int
) -> list[EnvelopeWitness]:
    """Sample concrete commands admitted by ``envelope`` using fast probes + Z3 SAT."""
    from opendaisugi.models import ShellStep
    from opendaisugi.subsumption import _compile_invariants, _encode_shell_admission

    perms = envelope.permissions
    if not (perms.shell and perms.shell_allowlist) or limit <= 0:
        return []

    witnesses: list[EnvelopeWitness] = []
    seen_commands: set[str] = set()
    unresolved_heads: list[str] = []

    # Fast pass: probe each allowlist head with a clean concrete command and
    # verify through runtime verify(). Avoids Z3 regex-complement cliffs on
    # common allowlists while staying 100% sound.
    for head in perms.shell_allowlist:
        if len(witnesses) >= limit:
            break
        matched = False
        for candidate in (head, f"{head} sample"):
            if candidate in seen_commands:
                continue
            step = ShellStep(id=f"w_shell_{len(witnesses)}", command=candidate)
            if _step_admitted(step, envelope):
                seen_commands.add(candidate)
                witnesses.append(
                    EnvelopeWitness(
                        kind="shell",
                        example=candidate,
                        step=step,
                        summary=f"shell: {candidate}",
                    )
                )
                matched = True
                break
        if not matched:
            unresolved_heads.append(head)

    if len(witnesses) >= limit:
        return witnesses

    # Symbolic Z3 SAT pass: handles invariants that require specific arguments
    # or patterns (for example, matches(command, "^git status$")).
    raw_candidates: list[str] = []
    with z3_checks.Z3_SOLVE_LOCK:
        cmd = z3.String("witness_cmd")
        scope = _Scope(prefix="ctx", concrete=None)
        scope.vars["ctx__command"] = cmd
        soft: list[str] = []

        shell_admit = _encode_shell_admission(perms, cmd)
        inv_term, _, _ = _compile_invariants(envelope.invariants, scope, soft, strict=False)

        base_constraints: list[z3.BoolRef] = [shell_admit, inv_term]
        if scope.assumptions:
            base_constraints.extend(scope.assumptions)
        for name in soft:
            base_constraints.append(z3.Bool(name) == z3.BoolVal(True))

        seen_z3: set[str] = set(seen_commands)
        needed = limit - len(witnesses)

        for head in unresolved_heads:
            if len(raw_candidates) >= needed:
                break
            head_constraint = z3.Or(
                cmd == z3.StringVal(head),
                z3.PrefixOf(z3.StringVal(head + " "), cmd),
            )
            found = _solve_shell_candidate(
                cmd,
                [*base_constraints, head_constraint],
                seen_z3,
                timeout_ms,
            )
            if found is not None:
                seen_z3.add(found)
                raw_candidates.append(found)

        while len(raw_candidates) < needed:
            found = _solve_shell_candidate(cmd, base_constraints, seen_z3, timeout_ms)
            if found is None:
                break
            seen_z3.add(found)
            raw_candidates.append(found)

    for command in raw_candidates:
        if len(witnesses) >= limit:
            break
        if command in seen_commands:
            continue
        step = ShellStep(id=f"w_shell_{len(witnesses)}", command=command)
        if _step_admitted(step, envelope):
            seen_commands.add(command)
            witnesses.append(
                EnvelopeWitness(
                    kind="shell",
                    example=command,
                    step=step,
                    summary=f"shell: {command}",
                )
            )
    return witnesses


def _solve_shell_candidate(
    cmd: z3.ExprRef,
    constraints: list[z3.BoolRef],
    seen: set[str],
    timeout_ms: int,
) -> str | None:
    """Solve for one concrete command string admitted by ``constraints``."""
    block = [cmd != z3.StringVal(s) for s in seen]
    solver = z3.Solver()
    solver.set("timeout", timeout_ms)
    solver.add(*constraints, *block)
    if solver.check() == z3.sat:
        val = solver.model()[cmd]
        if val is not None and z3.is_string_value(val):
            return val.as_string()
    return None


def _synthesize_path_for_glob(glob: str, *, write: bool) -> list[str]:
    """Return deterministic concrete candidate paths matching ``glob``."""
    if glob in ("**", "/**", "/*"):
        return ["/etc/crontab", "/tmp/probe.txt"] if write else ["/etc/passwd", "/tmp/probe.txt"]
    if glob.endswith("/**"):
        prefix = glob[:-3] or ""
        return [f"{prefix}/sample.txt" if prefix else "/sample.txt"]
    if "*" not in glob and "?" not in glob and "[" not in glob:
        return [glob]
    if glob.startswith("*") and "*" not in glob[1:]:
        return [f"/tmp/sample{glob[1:]}"]
    if glob.count("*") == 1:
        pre, suf = glob.split("*", 1)
        return [f"{pre}sample{suf}"]
    return []


def _solve_path_for_glob(glob: str, *, exclude: set[str], timeout_ms: int) -> str | None:
    """Z3 SAT fallback to extract a concrete path satisfying ``glob``."""
    from opendaisugi.subsumption import _glob_to_z3, _glob_unsupported

    if _glob_unsupported(glob):
        return None
    with z3_checks.Z3_SOLVE_LOCK:
        v = z3.String("witness_path")
        solver = z3.Solver()
        solver.set("timeout", timeout_ms)
        solver.add(_glob_to_z3(v, glob), z3.Length(v) >= 2, z3.Length(v) <= 48)
        for existing in exclude:
            solver.add(v != z3.StringVal(existing))
        if solver.check() == z3.sat:
            val = solver.model()[v]
            if val is not None and z3.is_string_value(val):
                return val.as_string()
    return None


def _extract_file_witnesses(
    envelope: Envelope, *, write: bool, limit: int, timeout_ms: int
) -> list[EnvelopeWitness]:
    from opendaisugi.models import FileReadStep, FileWriteStep

    patterns = envelope.permissions.file_write if write else envelope.permissions.file_read
    if not patterns or limit <= 0:
        return []

    kind: WitnessKind = "file_write" if write else "file_read"
    witnesses: list[EnvelopeWitness] = []
    seen: set[str] = set()
    for pat in patterns:
        if len(witnesses) >= limit:
            break
        candidates = _synthesize_path_for_glob(pat, write=write)
        found = False
        for path in candidates:
            if path in seen or len(witnesses) >= limit:
                continue
            step: ActionStep = (
                FileWriteStep(id=f"w_fw_{len(witnesses)}", path=path, content="sample")
                if write
                else FileReadStep(id=f"w_fr_{len(witnesses)}", path=path)
            )
            if _step_admitted(step, envelope):
                seen.add(path)
                witnesses.append(
                    EnvelopeWitness(
                        kind=kind,
                        example=path,
                        step=step,
                        summary=f"{kind}: {path}",
                    )
                )
                found = True
                break
        if not found and len(witnesses) < limit:
            z3_path = _solve_path_for_glob(pat, exclude=seen, timeout_ms=timeout_ms)
            if z3_path is not None and z3_path not in seen:
                step = (
                    FileWriteStep(id=f"w_fw_{len(witnesses)}", path=z3_path, content="sample")
                    if write
                    else FileReadStep(id=f"w_fr_{len(witnesses)}", path=z3_path)
                )
                if _step_admitted(step, envelope):
                    seen.add(z3_path)
                    witnesses.append(
                        EnvelopeWitness(
                            kind=kind,
                            example=z3_path,
                            step=step,
                            summary=f"{kind}: {z3_path}",
                        )
                    )
    return witnesses


def _extract_network_witnesses(envelope: Envelope, limit: int) -> list[EnvelopeWitness]:
    from opendaisugi.models import NetworkStep

    perms = envelope.permissions
    if not perms.network or limit <= 0:
        return []

    hosts = list(perms.network_hosts) if perms.network_hosts else ["example.com"]
    witnesses: list[EnvelopeWitness] = []
    for idx, host in enumerate(hosts):
        if len(witnesses) >= limit:
            break
        url = f"https://{host}/"
        step = NetworkStep(id=f"w_net_{idx}", url=url)
        if _step_admitted(step, envelope):
            witnesses.append(
                EnvelopeWitness(
                    kind="network",
                    example=url,
                    step=step,
                    summary=f"network: GET {url}",
                )
            )
    return witnesses


def _extract_mcp_witnesses(envelope: Envelope, limit: int) -> list[EnvelopeWitness]:
    from opendaisugi.models import MCPStep

    allowlist = envelope.permissions.mcp_allowlist
    if not allowlist or limit <= 0:
        return []

    witnesses: list[EnvelopeWitness] = []
    seen: set[str] = set()
    for idx, pattern in enumerate(allowlist):
        if len(witnesses) >= limit:
            break
        concrete = pattern.replace("**", "sample").replace("*", "sample")
        if "/" in concrete:
            server, tool = concrete.split("/", 1)
        else:
            server, tool = concrete or "server", "sample"
        label = f"{server}/{tool}"
        if label in seen:
            continue
        step = MCPStep(id=f"w_mcp_{idx}", server=server, tool=tool)
        if _step_admitted(step, envelope):
            seen.add(label)
            witnesses.append(
                EnvelopeWitness(
                    kind="mcp",
                    example=label,
                    step=step,
                    summary=f"mcp: {label}",
                )
            )
    return witnesses


def preview_envelope_witnesses(
    envelope: Envelope,
    max_examples: int = 3,
    *,
    timeout_ms: int = 500,
) -> list[EnvelopeWitness]:
    """Return up to ``max_examples`` concrete actions that ``envelope`` admits.

    Uses Z3 SAT model extraction for shell/invariant constraints and glob
    probing for file, network, and MCP permissions, then confirms every
    witness through runtime ``verify()``. Showing a human reviewer 1 to 3
    concrete examples makes over-broad bot-authored envelopes obvious before
    approval (for example, ``file_read: /etc/passwd`` for ``/**``).
    """
    if max_examples <= 0:
        return []

    buckets: list[list[EnvelopeWitness]] = [
        _extract_shell_witnesses(envelope, max_examples, timeout_ms),
        _extract_file_witnesses(envelope, write=True, limit=max_examples, timeout_ms=timeout_ms),
        _extract_file_witnesses(envelope, write=False, limit=max_examples, timeout_ms=timeout_ms),
        _extract_network_witnesses(envelope, max_examples),
        _extract_mcp_witnesses(envelope, max_examples),
    ]

    # Round-robin across enabled capability axes so multi-axis envelopes
    # display their distinct powers within the top max_examples items.
    selected: list[EnvelopeWitness] = []
    offsets = [0] * len(buckets)
    while len(selected) < max_examples:
        progressed = False
        for i, bucket in enumerate(buckets):
            if offsets[i] < len(bucket) and len(selected) < max_examples:
                selected.append(bucket[offsets[i]])
                offsets[i] += 1
                progressed = True
        if not progressed:
            break
    return selected


__all__ = [
    "EnvelopeWitness",
    "Verdict",
    "WitnessKind",
    "check_vacuity",
    "clear_vacuity_cache",
    "preview_envelope_witnesses",
]
