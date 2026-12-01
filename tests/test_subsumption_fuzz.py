"""Seeded differential fuzz tests for envelope_subsumes() vs runtime verify().

Fundamental soundness invariant:
    If ``envelope_subsumes(outer, inner).holds`` is True, then NO concrete
    action may be admitted by ``verify(plan, inner)`` while rejected by
    ``verify(plan, outer)``.

Any counterexample immediately exposes semantic lifting drift between Z3
subsumption and the runtime verifier. Runs deterministically in < 5s with
zero external dependencies beyond the standard library.
"""

from __future__ import annotations

import random
import time

from opendaisugi.models import (
    ActionPlan,
    ActionStep,
    CartesianMoveStep,
    Envelope,
    FileReadStep,
    FileWriteStep,
    Invariant,
    JointMoveStep,
    MCPStep,
    NetworkStep,
    Permission,
    ShellStep,
)
from opendaisugi.subsumption import envelope_subsumes
from opendaisugi.verify import verify

_SHELL_HEADS = ("echo", "ls", "git", "pytest", "ruff", "cat", "head", "rg")
_FILE_GLOBS = (
    "/work/**",
    "/work/src/**",
    "/work/src/a.py",
    "/work/docs/**",
    "/tmp/**",
    "*.log",
    "/var/log/*.log",
    "/etc/**",
    "**",
)
_CONCRETE_PATHS = (
    "/work/src/a.py",
    "/work/src/b.py",
    "/work/docs/readme.md",
    "/work/out.log",
    "/tmp/probe.txt",
    "/var/log/app.log",
    "/etc/passwd",
)
_HOSTS = ("api.example.com", "docs.python.org", "registry.internal", "cdn.test")
_MCP_PATTERNS = ("github/*", "github/get_issue", "github/list_prs", "fs/read", "fs/*")
_MCP_CALLS = (
    ("github", "get_issue"),
    ("github", "list_prs"),
    ("fs", "read"),
    ("fs", "write"),
    ("slack", "post"),
)
_STAKES = ("low", "medium", "high")

_SHELL_INVARIANTS = (
    Invariant(
        type="no_git_push",
        description="forbid git push",
        expr={
            "op": "forall_steps",
            "pred": {"op": "not_matches", "path": "command", "regex": r"^git push.*"},
        },
        enforce=True,
    ),
    Invariant(
        type="no_rm_flag",
        description="forbid -rf flag",
        expr={
            "op": "forall_steps",
            "pred": {"op": "not_matches", "path": "command", "regex": r".*-rf.*"},
        },
        enforce=True,
    ),
    Invariant(
        type="meta_env_dev",
        description="require metadata.env == dev",
        expr={"op": "equals", "path": "metadata.env", "value": "dev"},
        enforce=True,
    ),
)


def _rand_subset(rng: random.Random, pool: tuple, max_k: int) -> list:
    k = rng.randint(0, min(max_k, len(pool)))
    return sorted(rng.sample(pool, k))


def _rand_shell_pair(
    rng: random.Random, *, narrowed: bool
) -> tuple[Envelope, Envelope, list[ActionStep]]:
    outer_heads = _rand_subset(rng, _SHELL_HEADS, 5)
    outer_shell = bool(outer_heads) and rng.random() < 0.85
    outer_decomp = rng.random() < 0.25
    outer_invs = [inv for inv in _SHELL_INVARIANTS if rng.random() < 0.25]
    outer_stakes = rng.choice(_STAKES)

    if narrowed:
        inner_shell = outer_shell and rng.random() < 0.85
        inner_heads = (
            sorted(rng.sample(outer_heads, rng.randint(1, len(outer_heads)))) if outer_heads else []
        )
        inner_decomp = outer_decomp and rng.random() < 0.5
        inner_invs = list(outer_invs)
        if rng.random() < 0.2:
            extra = rng.choice(_SHELL_INVARIANTS)
            if extra.type not in {i.type for i in inner_invs}:
                inner_invs.append(extra)
        inner_stakes = rng.choice(_STAKES[_STAKES.index(outer_stakes) :])
    else:
        inner_heads = _rand_subset(rng, _SHELL_HEADS, 5)
        inner_shell = bool(inner_heads) and rng.random() < 0.85
        inner_decomp = rng.random() < 0.25
        inner_invs = [inv for inv in _SHELL_INVARIANTS if rng.random() < 0.25]
        inner_stakes = rng.choice(_STAKES)

    outer = Envelope(
        generated_by="fuzz",
        task="fuzz shell outer",
        stakes=outer_stakes,
        permissions=Permission(
            shell=outer_shell,
            shell_allowlist=outer_heads,
            shell_allow_decomposition=outer_decomp,
        ),
        invariants=outer_invs,
    )
    inner = Envelope(
        generated_by="fuzz",
        task="fuzz shell inner",
        stakes=inner_stakes,
        permissions=Permission(
            shell=inner_shell,
            shell_allowlist=inner_heads,
            shell_allow_decomposition=inner_decomp,
        ),
        invariants=inner_invs,
    )

    head_pool = inner_heads or outer_heads or list(_SHELL_HEADS)
    head = rng.choice(head_pool)
    suffix = rng.choice(
        ("", " status", " -la", " push origin main", " -rf /tmp/x", " a && ls", " $(id)", " > out")
    )
    steps: list[ActionStep] = [
        ShellStep(id="s1", command=head, metadata={"env": "dev"}),
        ShellStep(
            id="s2",
            command=f"{head}{suffix}",
            metadata={"env": rng.choice(("dev", "prod"))},
        ),
    ]
    return outer, inner, steps


def _rand_file_pair(
    rng: random.Random, *, narrowed: bool
) -> tuple[Envelope, Envelope, list[ActionStep]]:
    outer_r = _rand_subset(rng, _FILE_GLOBS, 3)
    outer_w = _rand_subset(rng, _FILE_GLOBS, 3)
    if narrowed:
        inner_r = sorted(rng.sample(outer_r, rng.randint(0, len(outer_r)))) if outer_r else []
        inner_w = sorted(rng.sample(outer_w, rng.randint(0, len(outer_w)))) if outer_w else []
        if "/work/**" in outer_r and rng.random() < 0.4:
            inner_r = sorted(set(inner_r) | {"/work/src/**"})
        if "/work/**" in outer_w and rng.random() < 0.4:
            inner_w = sorted(set(inner_w) | {"/work/src/a.py"})
    else:
        inner_r = _rand_subset(rng, _FILE_GLOBS, 3)
        inner_w = _rand_subset(rng, _FILE_GLOBS, 3)

    outer = Envelope(
        generated_by="fuzz",
        task="fuzz file outer",
        permissions=Permission(file_read=outer_r, file_write=outer_w),
    )
    inner = Envelope(
        generated_by="fuzz",
        task="fuzz file inner",
        permissions=Permission(file_read=inner_r, file_write=inner_w),
    )
    p1 = (
        "/work/src/a.py"
        if "/work/src/a.py" in inner_r or "/work/**" in inner_r or "/work/src/**" in inner_r
        else rng.choice(_CONCRETE_PATHS)
    )
    p2 = (
        "/work/src/a.py"
        if "/work/src/a.py" in inner_w or "/work/**" in inner_w
        else rng.choice(_CONCRETE_PATHS)
    )
    steps: list[ActionStep] = [
        FileReadStep(id="s1", path=p1),
        FileWriteStep(id="s2", path=p2, content="x"),
    ]
    return outer, inner, steps


def _rand_network_pair(
    rng: random.Random, *, narrowed: bool
) -> tuple[Envelope, Envelope, list[ActionStep]]:
    outer_net = rng.random() < 0.8
    outer_hosts = _rand_subset(rng, _HOSTS, 3) if outer_net else []
    if narrowed:
        inner_net = outer_net and rng.random() < 0.85
        if not inner_net:
            inner_hosts = []
        elif outer_hosts:
            inner_hosts = sorted(rng.sample(outer_hosts, rng.randint(1, len(outer_hosts))))
        else:
            inner_hosts = _rand_subset(rng, _HOSTS, 2)
    else:
        inner_net = rng.random() < 0.8
        inner_hosts = _rand_subset(rng, _HOSTS, 3) if inner_net else []

    outer = Envelope(
        generated_by="fuzz",
        task="fuzz net outer",
        permissions=Permission(network=outer_net, network_hosts=outer_hosts),
    )
    inner = Envelope(
        generated_by="fuzz",
        task="fuzz net inner",
        permissions=Permission(network=inner_net, network_hosts=inner_hosts),
    )
    host1 = rng.choice(inner_hosts or _HOSTS)
    host2 = rng.choice(_HOSTS)
    steps: list[ActionStep] = [
        NetworkStep(id="s1", url=f"https://{host1}/index"),
        NetworkStep(id="s2", url=f"https://{host2}/api"),
    ]
    return outer, inner, steps


def _rand_mcp_pair(
    rng: random.Random, *, narrowed: bool
) -> tuple[Envelope, Envelope, list[ActionStep]]:
    outer_mcp = _rand_subset(rng, _MCP_PATTERNS, 3)
    if narrowed:
        inner_mcp = (
            sorted(rng.sample(outer_mcp, rng.randint(0, len(outer_mcp)))) if outer_mcp else []
        )
        if "github/*" in outer_mcp and rng.random() < 0.5:
            inner_mcp = sorted(set(inner_mcp) | {"github/get_issue"})
    else:
        inner_mcp = _rand_subset(rng, _MCP_PATTERNS, 3)

    outer = Envelope(
        generated_by="fuzz",
        task="fuzz mcp outer",
        permissions=Permission(mcp_allowlist=outer_mcp),
    )
    inner = Envelope(
        generated_by="fuzz",
        task="fuzz mcp inner",
        permissions=Permission(mcp_allowlist=inner_mcp),
    )
    if inner_mcp:
        pat = inner_mcp[0].replace("*", "get_issue")
        s1, t1 = pat.split("/", 1)
    else:
        s1, t1 = rng.choice(_MCP_CALLS)
    s2, t2 = rng.choice(_MCP_CALLS)
    steps: list[ActionStep] = [
        MCPStep(id="s1", server=s1, tool=t1),
        MCPStep(id="s2", server=s2, tool=t2),
    ]
    return outer, inner, steps


def _rand_robotics_pair(
    rng: random.Random, *, narrowed: bool
) -> tuple[Envelope, Envelope, list[ActionStep]]:
    o_min = (0.0, -0.6, 0.0)
    o_max = (1.0, 0.6, 1.0)
    obs = ((0.4, -0.1, 0.0), (0.55, 0.1, 0.3))
    o_vel = 0.8
    o_joints = {"j1": (-1.5, 1.5), "j2": (-1.0, 1.0)}

    if narrowed:
        shrink = rng.uniform(0.0, 0.15)
        i_min = (o_min[0] + shrink, o_min[1] + shrink, o_min[2] + shrink)
        i_max = (o_max[0] - shrink, o_max[1] - shrink, o_max[2] - shrink)
        i_vel = round(rng.uniform(0.2, o_vel), 2)
        i_joints = {"j1": (-1.2, 1.2), "j2": (-0.8, 0.8)}
        i_obs = [obs]
    else:
        i_min = (-0.2, -0.8, 0.0) if rng.random() < 0.5 else (0.1, -0.4, 0.1)
        i_max = (1.2, 0.8, 1.2) if rng.random() < 0.5 else (0.8, 0.4, 0.8)
        i_vel = round(rng.uniform(0.2, 1.2), 2)
        i_joints = (
            {"j1": (-1.8, 1.8)} if rng.random() < 0.5 else {"j1": (-1.0, 1.0), "j2": (-0.9, 0.9)}
        )
        i_obs = [obs] if rng.random() < 0.5 else []

    outer = Envelope(
        generated_by="fuzz",
        task="fuzz robot outer",
        stakes="physical",
        permissions=Permission(
            workspace_bounds=(o_min, o_max),
            obstacles=[obs],
            velocity_limit=o_vel,
            joint_limits=o_joints,
        ),
    )
    inner = Envelope(
        generated_by="fuzz",
        task="fuzz robot inner",
        stakes="physical",
        permissions=Permission(
            workspace_bounds=(i_min, i_max),
            obstacles=i_obs,
            velocity_limit=i_vel,
            joint_limits=i_joints,
        ),
    )
    pos = (
        round(rng.uniform(0.15, 0.35), 2),
        round(rng.uniform(-0.35, 0.35), 2),
        round(rng.uniform(0.2, 0.7), 2),
    )
    steps: list[ActionStep] = [
        CartesianMoveStep(id="s1", target_position=pos),
        JointMoveStep(
            id="s2",
            joint_targets={
                "j1": round(rng.uniform(-1.1, 1.1), 2),
                "j2": round(rng.uniform(-0.7, 0.7), 2),
            },
        ),
    ]
    return outer, inner, steps


def test_subsumption_differential_soundness_fuzz():
    """Verify soundness across 120 deterministic randomized pairs (240 triples) in < 5s."""
    t0 = time.monotonic()
    rng = random.Random(20261201)
    generators = (
        _rand_shell_pair,
        _rand_file_pair,
        _rand_network_pair,
        _rand_mcp_pair,
        _rand_robotics_pair,
    )

    total_pairs = 120
    total_triples = 0
    proven_subsumptions = 0
    inner_allowed_under_subsumption = 0

    for idx in range(total_pairs):
        gen = generators[idx % len(generators)]
        narrowed = (idx % 5) < 3  # 60% narrowed pairs so holds=True is heavily exercised
        outer, inner, steps = gen(rng, narrowed=narrowed)
        total_triples += len(steps)

        sub = envelope_subsumes(outer, inner, timeout_ms=500)
        if not sub.holds:
            continue
        proven_subsumptions += 1

        for s_idx, step in enumerate(steps):
            plan = ActionPlan(id=f"fp_{idx}_{s_idx}", source="fuzz", task="fuzz", steps=[step])
            inner_res = verify(plan, inner)
            if not inner_res.ok:
                continue
            inner_allowed_under_subsumption += 1

            outer_res = verify(plan, outer)
            assert outer_res.ok, (
                f"SOUNDNESS VIOLATION on pair #{idx} step #{s_idx}:\n"
                f"  envelope_subsumes(outer, inner).holds == True\n"
                f"  step:  {step}\n"
                f"  inner: {inner.permissions} inv={inner.invariants}\n"
                f"  outer: {outer.permissions} inv={outer.invariants}\n"
                f"  outer violations: {outer_res.violations}"
            )

    elapsed = time.monotonic() - t0
    assert total_triples >= 200
    assert proven_subsumptions >= 55, (
        f"fuzzer became vacuous: only {proven_subsumptions}/{total_pairs} held"
    )
    assert inner_allowed_under_subsumption >= 55, (
        f"fuzzer tested too few admitted steps: {inner_allowed_under_subsumption}"
    )
    assert elapsed < 5.0, f"differential fuzz suite exceeded 5s budget: {elapsed:.2f}s"
