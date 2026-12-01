"""Comprehensive pytest suite for unified self-compiling DAG engine (ADR-0039)."""

from __future__ import annotations

import datetime
import json

import pytest

from opendaisugi.dagcompile import (
    DAG,
    FORM_PARAM_SCRIPT,
    FORM_PLAIN_SCRIPT,
    KIND_HUMAN,
    KIND_LLM,
    KIND_SCRIPT,
    SCHEMA_VERSION,
    TIER_CPU_ARC,
    TIER_FRONTIER,
    TIER_FUSED_SCRIPT,
    TIER_HUMAN,
    TIER_LOCAL_LLM,
    TIER_PLAIN_SCRIPT,
    CompiledScript,
    CompileOptions,
    ExecutionRecord,
    FuseOptions,
    Node,
    NodeInput,
    NodeOutput,
    ParamSpec,
    Port,
    Supervisor,
    SupervisorConfig,
    build_lookup_key,
    check_script_purity,
    compile_dag,
    compile_node,
    execute_pure_script,
    fuse_dag,
    parse_dag_json,
    parse_dag_yaml,
    script_sha256,
    tier_badge,
    tier_rank,
    unfold_node,
)
from opendaisugi.models import Envelope, Permission

_T0 = datetime.datetime(2026, 11, 23, 12, 0, 0, tzinfo=datetime.timezone.utc)


def _clock():
    return _T0


def _strict_envelope(
    env_id: str = "env-triage-strict",
    *,
    file_read: list[str] | None = None,
    file_write: list[str] | None = None,
    shell: bool = False,
    shell_allowlist: list[str] | None = None,
    network: bool = False,
) -> Envelope:
    return Envelope(
        id=env_id,
        task="triage pipeline",
        generated_by="test",
        permissions=Permission(
            file_read=file_read if file_read is not None else ["data/**"],
            file_write=file_write if file_write is not None else ["data/**"],
            shell=shell,
            shell_allowlist=shell_allowlist or [],
            network=network,
        ),
    )


def _sample_records(n: int = 6) -> list[ExecutionRecord]:
    out = []
    for i in range(1, n + 1):
        tid = 100 + i
        out.append(
            ExecutionRecord(
                run_id=f"r{i}",
                timestamp=_T0 + datetime.timedelta(minutes=i),
                user_input=f"Ticket INC-{tid}: latency spike count={i * 10}",
                output=json.dumps({"ticket": f"INC-{tid}", "count": i * 10}),
                model="frontier-model",
                tokens_in=800,
                tokens_out=400,
            )
        )
    return out


def test_tier_ranks_and_badges():
    assert tier_rank(TIER_FRONTIER) == 0
    assert tier_rank(TIER_LOCAL_LLM) == 1
    assert tier_rank(TIER_CPU_ARC) == 2
    assert tier_rank(TIER_PLAIN_SCRIPT) == 3
    assert tier_rank(TIER_FUSED_SCRIPT) == 4
    assert tier_rank(TIER_HUMAN) == -1
    assert tier_badge(TIER_CPU_ARC) == "L2:CPU-ARC"
    assert tier_badge(TIER_FUSED_SCRIPT) == "L4:Fused"
    assert tier_badge(TIER_HUMAN) == "Human"


def test_dag_v1_json_yaml_dot_round_trip():
    dag = DAG(id="dag-triage", name="incident-triage", source="job", envelope_id="env-1")
    dag.add_node(
        Node(
            id="extract",
            label="Extract Fields",
            kind=KIND_LLM,
            tier=TIER_CPU_ARC,
            original_tier=TIER_FRONTIER,
            model="frontier-model",
            inputs=[Port(name="raw", type="text", path="data/{date}/ticket.txt")],
            outputs=[Port(name="fields", type="json", path="data/{date}/fields.json")],
        )
    )
    dag.add_node(
        Node(
            id="approve",
            label="Human Sign-off",
            kind=KIND_HUMAN,
            tier=TIER_HUMAN,
            depends_on=["extract"],
        )
    )

    raw_json = dag.export_json()
    doc = json.loads(raw_json)
    assert doc["schema_version"] == SCHEMA_VERSION
    assert doc["metrics"]["total_nodes"] == 2
    assert doc["metrics"]["compilation_ratio"] == 1.0
    assert doc["edges"][0]["from"] == "extract"
    assert doc["edges"][0]["to"] == "approve"

    back_json = parse_dag_json(raw_json)
    assert back_json.id == "dag-triage"
    assert [n.id for n in back_json.nodes] == ["extract", "approve"]

    raw_yaml = dag.export_yaml()
    back_yaml = parse_dag_yaml(raw_yaml)
    assert back_yaml.metrics.tier_counts == {TIER_CPU_ARC: 1, TIER_HUMAN: 1}

    dot = dag.export_dot()
    assert 'digraph "incident-triage"' in dot
    assert "L2:CPU-ARC" in dot
    assert '"extract" -> "approve"' in dot


def test_cycle_detection_and_validation():
    dag = DAG(id="dag-cycle", name="cyclic")
    dag.add_node(Node(id="a", depends_on=["b"]))
    dag.add_node(Node(id="b", depends_on=["a"]))
    with pytest.raises(ValueError, match="cycle"):
        dag.validate()

    bad = DAG(id="dag-dup", name="dup")
    bad.add_node(Node(id="x"))
    bad.add_node(Node(id="x"))
    with pytest.raises(ValueError, match="duplicate"):
        bad.validate()


def test_ast_purity_check_rejects_unsafe_scripts():
    good = "import json\nimport re\ndef solve(params):\n    return json.dumps(params)\n"
    check_script_purity(good)

    for bad in (
        "import os\ndef solve(p):\n    return os.getcwd()\n",
        "from subprocess import run\ndef solve(p):\n    return ''\n",
        "def solve(p):\n    return eval('1+1')\n",
        "def solve(p):\n    return ().__class__.__bases__\n",
        "def solve(p):\n    return open('/etc/passwd').read()\n",
        "def helper(p):\n    return p\n",
    ):
        with pytest.raises(ValueError):
            check_script_purity(bad)


def test_compile_ladder_frontier_to_local_llm_and_cpu_arc_with_human_approval():
    recs = _sample_records(6)
    node_extract = Node(
        id="extract",
        kind=KIND_LLM,
        tier=TIER_FRONTIER,
        model="frontier-model",
    )
    node_human = Node(id="approve", kind=KIND_HUMAN, tier=TIER_HUMAN, depends_on=["extract"])

    def replayer(model: str, user_input: str) -> str:
        import re as _re

        m = _re.search(r"INC-(\d+).*count=(\d+)", user_input)
        assert m is not None
        return json.dumps({"ticket": f"INC-{m.group(1)}", "count": int(m.group(2))})

    # Step 1: Tier 0 -> Tier 1 (local_llm)
    r1 = compile_node(
        node_extract,
        recs,
        CompileOptions(
            target_tier=TIER_LOCAL_LLM,
            local_model="local-small",
            replayer=replayer,
            clock=_clock,
        ),
    )
    assert r1.promoted is True
    assert r1.near_repeat is True
    assert node_extract.tier == TIER_LOCAL_LLM
    assert node_extract.model == "local-small"

    # Step 2: Tier 1 -> Tier 2 (cpu_arc) via builder
    synth_script = (
        "import json\n"
        "def solve(params):\n"
        "    return json.dumps({'ticket': 'INC-' + str(params['tid']), 'count': params['cnt']})\n"
    )

    def builder(_sys: str, _usr: str) -> str:
        return json.dumps(
            {
                "form": FORM_PARAM_SCRIPT,
                "params": [
                    {"name": "tid", "type": "integer", "pattern": r"INC-(\d+)", "required": True},
                    {"name": "cnt", "type": "integer", "pattern": r"count=(\d+)", "required": True},
                ],
                "script": synth_script,
            }
        )

    r2 = compile_node(
        node_extract,
        recs,
        CompileOptions(target_tier=TIER_CPU_ARC, builder=builder, oracle=replayer, clock=_clock),
    )
    assert r2.promoted is True
    assert node_extract.tier == TIER_CPU_ARC
    assert node_extract.script is not None
    assert node_extract.script.sha256 == script_sha256(synth_script)

    # Human approval is never compiled
    rh = compile_node(node_human, recs, CompileOptions(builder=builder, clock=_clock))
    assert rh.skipped is True
    assert node_human.tier == TIER_HUMAN


def test_compile_rejects_non_deterministic_history():
    n = Node(id="flaky", kind=KIND_LLM, tier=TIER_FRONTIER)
    recs = [
        ExecutionRecord(user_input="same input", output='{"v":1}'),
        ExecutionRecord(user_input="same input", output='{"v":2}'),
        ExecutionRecord(user_input="same input", output='{"v":1}'),
        ExecutionRecord(user_input="same input", output='{"v":1}'),
        ExecutionRecord(user_input="same input", output='{"v":1}'),
    ]
    res = compile_node(n, recs, CompileOptions(min_runs=5))
    assert res.promoted is False
    assert "non-deterministic" in res.reason


def _make_script_node(
    node_id: str,
    source: str,
    *,
    tier: str = TIER_PLAIN_SCRIPT,
    depends_on: list[str] | None = None,
    params: list[ParamSpec] | None = None,
    envelope: Envelope | None = None,
    inputs: list[Port] | None = None,
    outputs: list[Port] | None = None,
    run_command: str = "",
) -> Node:
    form = FORM_PARAM_SCRIPT if params else FORM_PLAIN_SCRIPT
    return Node(
        id=node_id,
        kind=KIND_SCRIPT,
        tier=tier,
        depends_on=list(depends_on or []),
        envelope=envelope,
        inputs=list(inputs or []),
        outputs=list(outputs or []),
        script=CompiledScript(
            form=form,
            sha256=script_sha256(source),
            source=source,
            params=list(params or []),
            run_command=run_command,
        ),
    )


def test_z3_fusion_fail_closed_and_reversible_unfold():
    src_a = (
        "import json\ndef solve(params):\n    return json.dumps({'x': int(params['user']) * 2})\n"
    )
    src_b = "import json\ndef solve(params):\n    return json.dumps({'y': int(params['x']) + 5})\n"

    # 1. Missing parent Z3 envelope ceiling must FAIL CLOSED.
    dag_no_env = DAG(id="dag-no-env", name="no-env")
    dag_no_env.add_node(_make_script_node("a", src_a))
    dag_no_env.add_node(_make_script_node("b", src_b, depends_on=["a"]))
    frep_none = fuse_dag(dag_no_env)
    assert len(frep_none.fused) == 0
    assert len(frep_none.rejected) == 1
    assert "missing parent Z3 envelope ceiling" in frep_none.rejected[0].reason

    # 2. Constituent node exceeding parent Z3 ceiling (writes /etc/**) must FAIL CLOSED.
    parent_env = _strict_envelope(file_read=["data/**"], file_write=["data/**"])
    bad_child_env = _strict_envelope("env-bad", file_read=["data/**"], file_write=["/etc/**"])
    dag_bad = DAG(id="dag-bad", name="bad-env", envelope=parent_env)
    dag_bad.add_node(_make_script_node("a", src_a, envelope=parent_env))
    dag_bad.add_node(_make_script_node("b", src_b, depends_on=["a"], envelope=bad_child_env))
    frep_bad = fuse_dag(dag_bad, FuseOptions(envelope=parent_env))
    assert len(frep_bad.fused) == 0
    assert len(frep_bad.rejected) == 1
    assert "exceeds parent Z3 ceiling" in frep_bad.rejected[0].reason

    # 3. Valid subsumed chain fuses under real Z3 proof, runs compound solve(), and unfolds cleanly.
    narrow_env = _strict_envelope(
        "env-narrow", file_read=["data/in/**"], file_write=["data/out/**"]
    )
    dag_ok = DAG(id="dag-ok", name="ok-env", envelope=parent_env)
    dag_ok.add_node(_make_script_node("a", src_a, envelope=narrow_env))
    dag_ok.add_node(
        _make_script_node(
            "b",
            src_b,
            depends_on=["a"],
            envelope=narrow_env,
            params=[ParamSpec(name="x", type="integer", jsonpath="$.x", required=True)],
        )
    )
    dag_ok.add_node(Node(id="after", kind=KIND_HUMAN, tier=TIER_HUMAN, depends_on=["b"]))

    frep_ok = fuse_dag(dag_ok, FuseOptions(envelope=parent_env, clock=_clock))
    assert len(frep_ok.fused) == 1
    fused_id = frep_ok.fused[0].fused_node_id
    assert frep_ok.fused[0].envelope_proof == "z3:subsumed(env-triage-strict)"
    fused_node = dag_ok.node(fused_id)
    assert fused_node is not None and fused_node.tier == TIER_FUSED_SCRIPT
    assert dag_ok.node("after").depends_on == [fused_id]

    out_text, _, pt = execute_pure_script(fused_node.script, user_text="10")
    assert not pt
    assert json.loads(out_text) == {"y": 25}

    restored = unfold_node(dag_ok, fused_id)
    assert [n.id for n in restored] == ["a", "b"]
    assert dag_ok.node(fused_id) is None
    assert dag_ok.node("after").depends_on == ["b"]
    assert len(dag_ok.fusion_records) == 0


def test_simplex_supervisor_shadow_drift_unfolds_and_demotes():
    parent_env = _strict_envelope()
    src_a = "import json\ndef solve(p):\n    return json.dumps({'val': int(p['user']) + 1})\n"
    src_b = "import json\ndef solve(p):\n    return json.dumps({'val': int(p['val']) * 10})\n"

    dag = DAG(id="dag-sup", name="supervised", envelope=parent_env)
    n_a = _make_script_node("a", src_a, tier=TIER_CPU_ARC, envelope=parent_env)
    n_a.original_tier = TIER_FRONTIER
    n_a.original_model = "frontier-v1"
    n_b = _make_script_node(
        "b", src_b, tier=TIER_PLAIN_SCRIPT, depends_on=["a"], envelope=parent_env
    )
    dag.add_node(n_a)
    dag.add_node(n_b)

    frep = fuse_dag(dag, FuseOptions(envelope=parent_env, clock=_clock))
    fused_id = frep.fused[0].fused_node_id

    # Fallback returns a DIFFERENT value -> 1st call triggers shadow check -> drift -> auto-unfold!
    sup = Supervisor(
        SupervisorConfig(
            shadow_every=20,
            window=10,
            fallback_runner=lambda _node, _inp: NodeOutput(text='{"val": 999}'),
            envelope=parent_env,
            clock=_clock,
        )
    )
    er = sup.execute_node(dag, fused_id, NodeInput(user_text="3"))
    assert er.shadow_checked is True
    assert er.shadow_passed is False
    assert er.deoptimized is True
    assert er.deopt_event is not None
    assert er.deopt_event.unfolded_ids == ["a", "b"]
    assert dag.node(fused_id) is None
    assert dag.node("a") is not None and dag.node("b") is not None

    # Now drift on unfolded node "a" (TIER_CPU_ARC) demotes it up one rung to TIER_LOCAL_LLM.
    er2 = sup.execute_node(dag, "a", NodeInput(user_text="3"))
    assert er2.deoptimized is True
    assert dag.node("a").tier == TIER_LOCAL_LLM


def test_simplex_cpu_arc_lookup_passthrough_does_not_demote():
    src = "import json\ndef solve(p):\n    return json.dumps({'ok': True})\n"
    dag = DAG(id="dag-pt", name="passthrough")
    n = Node(
        id="clf",
        kind=KIND_LLM,
        tier=TIER_CPU_ARC,
        script=CompiledScript(
            form=FORM_PARAM_SCRIPT,
            sha256=script_sha256(src),
            source=src,
            lookup=build_lookup_key("invoice payment amount currency", threshold=0.72),
        ),
    )
    dag.add_node(n)
    sup = Supervisor(
        SupervisorConfig(
            fallback_runner=lambda _n, _i: NodeOutput(text='{"ok": false}'),
            clock=_clock,
        )
    )
    er = sup.execute_node(dag, "clf", NodeInput(user_text="completely unrelated weather forecast"))
    assert er.pass_through is True
    assert er.deoptimized is False
    assert dag.node("clf").tier == TIER_CPU_ARC


def test_compile_dag_end_to_end_with_fusion():
    parent_env = _strict_envelope()
    dag = DAG(id="dag-e2e", name="e2e", envelope=parent_env)
    dag.add_node(Node(id="s1", kind=KIND_LLM, tier=TIER_FRONTIER, envelope=parent_env))
    dag.add_node(
        Node(id="s2", kind=KIND_LLM, tier=TIER_FRONTIER, depends_on=["s1"], envelope=parent_env)
    )

    h1 = [
        ExecutionRecord(user_input=f"num={i}", output=json.dumps({"n": i}), timestamp=_T0)
        for i in range(1, 7)
    ]
    h2 = [
        ExecutionRecord(
            user_input=json.dumps({"n": i}),
            output=json.dumps({"tag": f"ITEM-{i}", "n": i}),
            timestamp=_T0,
        )
        for i in range(1, 7)
    ]

    def builder(_sys: str, payload: str) -> str:
        obj = json.loads(payload)
        if obj["node_id"] == "s1":
            return json.dumps(
                {
                    "form": FORM_PARAM_SCRIPT,
                    "params": [
                        {"name": "n", "type": "integer", "pattern": r"num=(\d+)", "required": True}
                    ],
                    "script": "import json\ndef solve(p):\n    return json.dumps({'n': p['n']})\n",
                }
            )
        return json.dumps(
            {
                "form": FORM_PARAM_SCRIPT,
                "params": [{"name": "n", "type": "integer", "jsonpath": "$.n", "required": True}],
                "script": (
                    "import json\n"
                    "def solve(p):\n"
                    "    return json.dumps({'tag': 'ITEM-' + str(p['n']), 'n': p['n']})\n"
                ),
            }
        )

    def oracle(_model: str, user_input: str) -> str:
        # Each step as its own model answers it: s1 reads num=N, s2 the JSON.
        if user_input.startswith("num="):
            return json.dumps({"n": int(user_input[4:])})
        n = json.loads(user_input)["n"]
        return json.dumps({"tag": f"ITEM-{n}", "n": n})

    rep = compile_dag(
        dag,
        {"s1": h1, "s2": h2},
        CompileOptions(
            builder=builder, oracle=oracle, envelope=parent_env, fuse=True, clock=_clock
        ),
    )
    assert rep.promoted_count == 2
    assert rep.fused_count == 1
    assert len(dag.nodes) == 1
    assert dag.nodes[0].tier == TIER_FUSED_SCRIPT
    out, _, pt = execute_pure_script(dag.nodes[0].script, user_text="num=42")
    assert not pt
    assert json.loads(out) == {"tag": "ITEM-42", "n": 42}


# A held-out variant's expected answer is what the node's own model
# answers to it, as CPU-ARC labels its variants. Swapping tokens in the
# stored answer is a guess: wrong for a step that computes, and it passes
# a script that copies a number by chance.


def _pack_truth(user_input: str) -> str:
    import re as _re

    n, size = (int(x) for x in _re.findall(r"\d+", user_input)[:2])
    return json.dumps({"boxes": (n + size - 1) // size})


def _pack_records(n: int = 12) -> list[ExecutionRecord]:
    out = []
    for i in range(n):
        user = f"Pack {13 + i * 5} parts into boxes of 6."
        out.append(
            ExecutionRecord(
                run_id=f"p{i}",
                timestamp=_T0 + datetime.timedelta(minutes=i),
                user_input=user,
                output=_pack_truth(user),
                model="frontier-model",
                tokens_in=300,
                tokens_out=20,
            )
        )
    return out


_PACK_SCRIPT = json.dumps(
    {
        "form": FORM_PARAM_SCRIPT,
        "params": [
            {"name": "parts", "type": "integer", "pattern": r"Pack (\d+) parts", "required": True},
            {"name": "size", "type": "integer", "pattern": r"boxes of (\d+)", "required": True},
        ],
        "script": (
            "import json\n"
            "def solve(p):\n"
            "    return json.dumps({'boxes': (p['parts'] + p['size'] - 1) // p['size']})\n"
        ),
    }
)


def test_a_computing_node_is_promoted_on_its_own_models_answers():
    asked: list[str] = []

    def oracle(model: str, user_input: str) -> str:
        asked.append(model)
        return _pack_truth(user_input)

    node = Node(id="pack", kind=KIND_LLM, tier=TIER_FRONTIER, model="frontier-model")
    res = compile_node(
        node,
        _pack_records(),
        CompileOptions(
            target_tier=TIER_CPU_ARC,
            builder=lambda _s, _u: _PACK_SCRIPT,
            oracle=oracle,
            clock=_clock,
        ),
    )
    assert res.promoted is True, res.reason
    assert res.variant_score is not None and res.variant_score.passed >= 3
    assert asked and set(asked) == {"frontier-model"}


def test_a_script_that_copies_by_chance_is_not_promoted():
    import re as _re

    def larger(user_input: str) -> str:
        a, b = (int(x) for x in _re.findall(r"\d+", user_input))
        return str(max(a, b))

    recs = []
    for i in range(12):
        user = f"Which is larger: {40 + i} or {44 + i}?"
        recs.append(
            ExecutionRecord(
                run_id=f"l{i}",
                timestamp=_T0 + datetime.timedelta(minutes=i),
                user_input=user,
                output=larger(user),
                model="frontier-model",
            )
        )
    copy_b = json.dumps(
        {
            "form": FORM_PARAM_SCRIPT,
            "params": [
                {"name": "b", "type": "integer", "pattern": r"or (\d+)\?", "required": True}
            ],
            "script": "def solve(p):\n    return str(p['b'])\n",
        }
    )
    node = Node(id="larger", kind=KIND_LLM, tier=TIER_FRONTIER, model="frontier-model")
    res = compile_node(
        node,
        recs,
        CompileOptions(
            target_tier=TIER_CPU_ARC,
            builder=lambda _s, _u: copy_b,
            oracle=lambda _m, u: larger(u),
            clock=_clock,
        ),
    )
    assert res.promoted is False
    assert res.sample_score is not None and res.sample_score.passed == res.sample_score.calls


def test_a_smaller_model_that_computes_is_promoted_on_the_nodes_own_answers():
    asked: list[str] = []

    def replayer(model: str, user_input: str) -> str:
        asked.append(model)
        return _pack_truth(user_input)

    node = Node(id="pack", kind=KIND_LLM, tier=TIER_FRONTIER, model="frontier-model")
    res = compile_node(
        node,
        _pack_records(),
        CompileOptions(
            target_tier=TIER_LOCAL_LLM, local_model="local-small", replayer=replayer, clock=_clock
        ),
    )
    assert res.promoted is True, res.reason
    # The labels come from the node's own model, the replays from the smaller one.
    assert "frontier-model" in asked and "local-small" in asked


def test_no_variant_is_labelled_without_the_nodes_own_model():
    node = Node(id="pack", kind=KIND_LLM, tier=TIER_FRONTIER, model="frontier-model")
    res = compile_node(
        node,
        _pack_records(),
        CompileOptions(target_tier=TIER_CPU_ARC, builder=lambda _s, _u: _PACK_SCRIPT, clock=_clock),
    )
    assert res.promoted is False
    assert "cannot be labelled" in res.reason


def test_z3_fusion_rejects_port_paths_on_readonly_parent_envelope():
    """Regression for KINK-02 (C41): a read-only parent (file_write=[]) must reject
    fusing any chain whose output port declares a write path such as /etc/passwd,
    and a zero-read parent (file_read=[]) must reject input port read paths."""
    src_a = "def solve(params):\n    return {'x': 1}\n"
    src_b = "def solve(params):\n    return {'y': 2}\n"

    readonly_parent = _strict_envelope(
        "env-readonly", file_read=["/work/**"], file_write=[], shell=False
    )
    dag_write = DAG(id="dag-kink02-write", name="kink02-write", envelope=readonly_parent)
    dag_write.add_node(_make_script_node("stage_a", src_a, outputs=[Port(name="mid", type="json")]))
    dag_write.add_node(
        _make_script_node(
            "stage_b",
            src_b,
            depends_on=["stage_a"],
            inputs=[Port(name="mid", type="json")],
            outputs=[Port(name="evil", type="file", path="/etc/passwd")],
        )
    )
    rep_write = fuse_dag(dag_write, FuseOptions(envelope=readonly_parent))
    assert len(rep_write.fused) == 0
    assert len(rep_write.rejected) == 1
    assert "file_write" in rep_write.rejected[0].reason

    noread_parent = _strict_envelope(
        "env-noread", file_read=[], file_write=["/work/**"], shell=False
    )
    dag_read = DAG(id="dag-kink02-read", name="kink02-read", envelope=noread_parent)
    dag_read.add_node(
        _make_script_node(
            "stage_a",
            src_a,
            inputs=[Port(name="secret", type="file", path="/etc/shadow")],
            outputs=[Port(name="mid", type="json")],
        )
    )
    dag_read.add_node(
        _make_script_node(
            "stage_b",
            src_b,
            depends_on=["stage_a"],
            inputs=[Port(name="mid", type="json")],
        )
    )
    rep_read = fuse_dag(dag_read, FuseOptions(envelope=noread_parent))
    assert len(rep_read.fused) == 0
    assert len(rep_read.rejected) == 1
    assert "file_read" in rep_read.rejected[0].reason


def test_coerce_param_preserves_structured_json_lists_and_dicts():
    """Regression: _coerce_param must preserve JSON arrays/objects instead of calling str(raw)."""
    from opendaisugi.dagcompile import _coerce_param

    assert _coerce_param("array", [1, 2, 3]) == [1, 2, 3]
    assert _coerce_param("list", "[1, 2, 3]") == [1, 2, 3]
    assert _coerce_param("object", {"k": 1}) == {"k": 1}
    assert _coerce_param("dict", '{"k": 1}') == {"k": 1}
    assert _coerce_param("string", [1, 2]) == [1, 2]
    assert _coerce_param("", {"nested": [1]}) == {"nested": [1]}

    src = (
        "import json\n"
        "def solve(params):\n"
        "    total = sum(params['items']) * params['cfg']['mult']\n"
        "    return json.dumps({'total': total})\n"
    )
    compiled = CompiledScript(
        form=FORM_PARAM_SCRIPT,
        sha256=script_sha256(src),
        source=src,
        params=[
            ParamSpec(name="items", type="array", jsonpath="$.items", required=True),
            ParamSpec(name="cfg", type="object", jsonpath="$.cfg", required=True),
        ],
    )
    out, _, pt = execute_pure_script(
        compiled, user_text=json.dumps({"items": [2, 3, 5], "cfg": {"mult": 4}})
    )
    assert not pt
    assert json.loads(out) == {"total": 40}


def test_build_variant_keeps_the_shape_of_json():
    from opendaisugi.dagcompile import build_variant

    # The digits are data; the keys and literals are shape.
    v, ok = build_variant('{"qty": 2, "unit_price": 5}', {"unit_price"}, salt=1)
    assert ok and json.loads(v) == {"qty": 20, "unit_price": 5}
    v, ok = build_variant('{"name": "alpha", "on": true}', set(), salt=1)
    assert ok and json.loads(v) == {"name": "alpha_v1", "on": True}
    assert build_variant('{"name": true}', set(), salt=1) == ('{"name": true}', False)
    # A numeric key is shape too.
    v, ok = build_variant('{"7": "x", "n": 4}', set(), salt=1)
    assert ok and json.loads(v) == {"7": "x", "n": 22}


def test_min_variants_zero_skips_variants_and_needs_no_oracle():
    # CompileOptions(min_variants=0) skips synthetic variant mutation and promotes cleanly.
    recs = [
        ExecutionRecord(
            run_id=f"r{i}",
            timestamp=_T0 + datetime.timedelta(minutes=i),
            user_input=json.dumps({"items": list(range(1, i + 2))}),
            output=json.dumps({"count": i + 1, "sum": sum(range(1, i + 2))}),
            model="frontier-model",
        )
        for i in range(1, 6)
    ]
    node = Node(id="agg", kind=KIND_LLM, tier=TIER_FRONTIER, model="frontier-model")
    agg_script = (
        "import json\n"
        "def solve(params):\n"
        "    xs = params['items']\n"
        "    return json.dumps({'count': len(xs), 'sum': sum(xs)})\n"
    )
    res = compile_node(
        node,
        recs,
        CompileOptions(
            target_tier=TIER_CPU_ARC,
            min_variants=0,
            builder=lambda _s, _u: json.dumps(
                {
                    "form": FORM_PARAM_SCRIPT,
                    "params": [
                        {"name": "items", "type": "array", "jsonpath": "$.items", "required": True}
                    ],
                    "script": agg_script,
                }
            ),
            clock=_clock,
        ),
    )
    assert res.promoted is True, res.reason
    assert res.variant_score is not None and res.variant_score.calls == 0
