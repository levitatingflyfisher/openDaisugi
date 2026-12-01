"""Unified self-compiling DAG engine (ADR-0039).

Unifies openDaisugi's pathway gardener, job improver, and ADR-0036 CPU-ARC
call improver into a single self-compiling DAG engine with:

- One 5-tier JIT compilation ladder (plus non-compilable ``human`` approval steps):
  Tier 0: ``frontier``     (frontier LLM reasoning)
  Tier 1: ``local_llm``    (smaller / local LLM verified via variant replay)
  Tier 2: ``cpu_arc``      (parameterized pure-stdlib Python script, $0)
  Tier 3: ``plain_script`` (plain deterministic pure-stdlib script, $0)
  Tier 4: ``fused_script`` (adjacent compiled scripts folded under Z3 proof, $0)
- Shared ``dag.v1`` JSON, YAML, and Graphviz DOT export and parse.
- Fail-closed Z3 envelope ceiling subsumption checks before compilation and
  before Tier 4 node fusion, plus reversible ``FusionRecord`` unfolding.
- A Simplex runtime supervisor with compiled-first execution, 1-in-N shadow
  checks, sliding-window drift detection, and automatic unfold/demotion.
"""

from __future__ import annotations

import ast
import copy
import datetime
import hashlib
import json
import math
import re
import threading
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, field
from typing import Any

import yaml

from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep
from opendaisugi.subsumption import envelope_subsumes
from opendaisugi.verify import resolve_strict, verify

SCHEMA_VERSION = "dag.v1"

# Node kinds
KIND_LLM = "llm"
KIND_SCRIPT = "script"
KIND_PATHWAY = "pathway"
KIND_HUMAN = "human"
VALID_KINDS = frozenset({KIND_LLM, KIND_SCRIPT, KIND_PATHWAY, KIND_HUMAN})

# Compile tiers
TIER_FRONTIER = "frontier"
TIER_LOCAL_LLM = "local_llm"
TIER_CPU_ARC = "cpu_arc"
TIER_PLAIN_SCRIPT = "plain_script"
TIER_FUSED_SCRIPT = "fused_script"
TIER_HUMAN = "human"

# Output kinds & verification bars (matching Go callimprove / ADR-0036)
OUTPUT_STRUCTURED = "structured"
OUTPUT_PROSE = "prose"
STRUCTURED_BAR = 1.0
PROSE_BAR = 0.9
SCRIPT_BAR = 1.0
PROSE_RECALL = 0.9
PROSE_PRECISION = 0.8
PROSE_MIN_LENGTH = 0.5
PROSE_MAX_LENGTH = 2.0

FORM_PARAM_SCRIPT = "parameterized-script"
FORM_PLAIN_SCRIPT = "plain-script"

DEFAULT_MIN_RUNS = 5
DEFAULT_MIN_VARIANTS = 3
DEFAULT_SAMPLE_SIZE = 10
DEFAULT_VARIANT_SIZE = 10
DEFAULT_SHADOW_EVERY = 20
DEFAULT_WINDOW = 10
DEFAULT_LOOKUP_THRESHOLD = 0.72
DEFAULT_FRONTIER_PRICE_PER_MTOK = 3.0
DEFAULT_LOCAL_PRICE_PER_MTOK = 0.2
DEFAULT_Z3_TIMEOUT_MS = 500
MAX_SCRIPT_BYTES = 32 * 1024

# Pure-stdlib modules allowed inside compiled scripts (matches Go AllowedStdlib).
ALLOWED_STDLIB = frozenset(
    {
        "base64",
        "bisect",
        "calendar",
        "collections",
        "datetime",
        "decimal",
        "enum",
        "fractions",
        "functools",
        "hashlib",
        "heapq",
        "itertools",
        "json",
        "math",
        "operator",
        "re",
        "statistics",
        "string",
        "textwrap",
        "typing",
        "unicodedata",
    }
)

FORBIDDEN_BUILTINS = frozenset(
    {
        "__import__",
        "breakpoint",
        "compile",
        "delattr",
        "eval",
        "exec",
        "getattr",
        "globals",
        "input",
        "locals",
        "open",
        "setattr",
        "vars",
    }
)

_SAFE_BUILTINS: dict[str, Any] = {
    "abs": abs,
    "all": all,
    "any": any,
    "bool": bool,
    "bytes": bytes,
    "chr": chr,
    "dict": dict,
    "divmod": divmod,
    "enumerate": enumerate,
    "filter": filter,
    "float": float,
    "frozenset": frozenset,
    "int": int,
    "isinstance": isinstance,
    "issubclass": issubclass,
    "len": len,
    "list": list,
    "map": map,
    "max": max,
    "min": min,
    "ord": ord,
    "pow": pow,
    "range": range,
    "repr": repr,
    "reversed": reversed,
    "round": round,
    "set": set,
    "slice": slice,
    "sorted": sorted,
    "str": str,
    "sum": sum,
    "tuple": tuple,
    "zip": zip,
    "Exception": Exception,
    "KeyError": KeyError,
    "TypeError": TypeError,
    "ValueError": ValueError,
    "IndexError": IndexError,
    "ZeroDivisionError": ZeroDivisionError,
}

_TIER_RANKS = {
    TIER_FRONTIER: 0,
    TIER_LOCAL_LLM: 1,
    TIER_CPU_ARC: 2,
    TIER_PLAIN_SCRIPT: 3,
    TIER_FUSED_SCRIPT: 4,
}

_TIER_BADGES = {
    TIER_FRONTIER: "L0:Frontier",
    TIER_LOCAL_LLM: "L1:LocalLLM",
    TIER_CPU_ARC: "L2:CPU-ARC",
    TIER_PLAIN_SCRIPT: "L3:Script",
    TIER_FUSED_SCRIPT: "L4:Fused",
    TIER_HUMAN: "Human",
}

_TIER_COLORS = {
    TIER_FRONTIER: "#fde2e4",
    TIER_LOCAL_LLM: "#fff1d0",
    TIER_CPU_ARC: "#d8f3dc",
    TIER_PLAIN_SCRIPT: "#b7e4c7",
    TIER_FUSED_SCRIPT: "#95d5b2",
    TIER_HUMAN: "#cfe2ff",
}


def tier_rank(tier: str) -> int:
    """Numeric rank on the 5-tier ladder (0..4, or -1 for human/unknown)."""
    return _TIER_RANKS.get(tier, -1)


def tier_badge(tier: str) -> str:
    """Concise studio badge label for a compile tier."""
    return _TIER_BADGES.get(tier, str(tier))


def is_compiled_script_tier(tier: str) -> bool:
    """True when ``tier`` executes locally as a $0 compiled script."""
    return tier in (TIER_CPU_ARC, TIER_PLAIN_SCRIPT, TIER_FUSED_SCRIPT)


def higher_rung_tier(tier: str) -> str:
    """Return the next tier up on the ladder for deoptimization."""
    return {
        TIER_FUSED_SCRIPT: TIER_PLAIN_SCRIPT,
        TIER_PLAIN_SCRIPT: TIER_CPU_ARC,
        TIER_CPU_ARC: TIER_LOCAL_LLM,
        TIER_LOCAL_LLM: TIER_FRONTIER,
    }.get(tier, TIER_FRONTIER)


def _now_rfc3339(clock: Callable[[], datetime.datetime] | None = None) -> str:
    now = clock() if clock is not None else datetime.datetime.now(datetime.timezone.utc)
    if now.tzinfo is None:
        now = now.replace(tzinfo=datetime.timezone.utc)
    return now.astimezone(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def _round6(x: float) -> float:
    return round(x, 6)


# ---------------------------------------------------------------------------
# Data model (dag.v1 wire schema)
# ---------------------------------------------------------------------------


@dataclass
class Port:
    name: str
    type: str = ""
    path: str = ""
    schema: dict[str, Any] = field(default_factory=dict)

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {"name": self.name}
        if self.type:
            out["type"] = self.type
        if self.path:
            out["path"] = self.path
        if self.schema:
            out["schema"] = copy.deepcopy(self.schema)
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> Port:
        return cls(
            name=str(data.get("name", "")),
            type=str(data.get("type", "")),
            path=str(data.get("path", "")),
            schema=dict(data.get("schema") or {}),
        )


@dataclass
class ParamSpec:
    name: str
    type: str = "string"
    pattern: str = ""
    jsonpath: str = ""
    required: bool = True
    minimum: float | None = None
    maximum: float | None = None

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {
            "name": self.name,
            "type": self.type,
            "required": self.required,
        }
        if self.pattern:
            out["pattern"] = self.pattern
        if self.jsonpath:
            out["jsonpath"] = self.jsonpath
        if self.minimum is not None:
            out["min"] = self.minimum
        if self.maximum is not None:
            out["max"] = self.maximum
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> ParamSpec:
        return cls(
            name=str(data.get("name", "")),
            type=str(data.get("type", "string")),
            pattern=str(data.get("pattern", "")),
            jsonpath=str(data.get("jsonpath", "")),
            required=bool(data.get("required", True)),
            minimum=data.get("min"),
            maximum=data.get("max"),
        )


@dataclass
class LookupKey:
    tokens: list[str] = field(default_factory=list)
    threshold: float = DEFAULT_LOOKUP_THRESHOLD

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {}
        if self.tokens:
            out["tokens"] = list(self.tokens)
            out["threshold"] = self.threshold
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any] | None) -> LookupKey:
        if not isinstance(data, Mapping):
            return cls()
        return cls(
            tokens=[str(t) for t in (data.get("tokens") or [])],
            threshold=float(data.get("threshold", DEFAULT_LOOKUP_THRESHOLD)),
        )


@dataclass
class CompiledScript:
    form: str
    sha256: str
    source: str = ""
    params: list[ParamSpec] = field(default_factory=list)
    schema: dict[str, Any] = field(default_factory=dict)
    lookup: LookupKey = field(default_factory=LookupKey)
    program: str = ""
    run_command: str = ""
    builder_profile: str = ""
    builder_model: str = ""
    extractor_profile: str = ""
    extractor_model: str = ""

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {"form": self.form, "sha256": self.sha256}
        if self.source:
            out["source"] = self.source
        if self.params:
            out["params"] = [p.to_dict() for p in self.params]
        if self.schema:
            out["schema"] = copy.deepcopy(self.schema)
        lk = self.lookup.to_dict()
        if lk:
            out["lookup"] = lk
        if self.program:
            out["program"] = self.program
        if self.run_command:
            out["run_command"] = self.run_command
        if self.builder_profile:
            out["builder_profile"] = self.builder_profile
        if self.builder_model:
            out["builder_model"] = self.builder_model
        if self.extractor_profile:
            out["extractor_profile"] = self.extractor_profile
        if self.extractor_model:
            out["extractor_model"] = self.extractor_model
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> CompiledScript:
        return cls(
            form=str(data.get("form", FORM_PLAIN_SCRIPT)),
            sha256=str(data.get("sha256", "")),
            source=str(data.get("source", "")),
            params=[ParamSpec.from_dict(p) for p in (data.get("params") or [])],
            schema=dict(data.get("schema") or {}),
            lookup=LookupKey.from_dict(data.get("lookup")),
            program=str(data.get("program", "")),
            run_command=str(data.get("run_command", "")),
            builder_profile=str(data.get("builder_profile", "")),
            builder_model=str(data.get("builder_model", "")),
            extractor_profile=str(data.get("extractor_profile", "")),
            extractor_model=str(data.get("extractor_model", "")),
        )


@dataclass
class NodeStats:
    hits: int = 0
    misses: int = 0
    shadow_checks: int = 0
    shadow_passes: int = 0
    shadow_misses: int = 0
    fallbacks: int = 0
    tokens_saved: int = 0
    savings_usd: float = 0.0
    recent_verdicts: list[bool] = field(default_factory=list)

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {
            "hits": self.hits,
            "misses": self.misses,
            "shadow_checks": self.shadow_checks,
            "shadow_passes": self.shadow_passes,
            "shadow_misses": self.shadow_misses,
            "fallbacks": self.fallbacks,
            "tokens_saved": self.tokens_saved,
            "savings_usd": _round6(self.savings_usd),
        }
        if self.recent_verdicts:
            out["recent_verdicts"] = list(self.recent_verdicts)
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any] | None) -> NodeStats:
        if not isinstance(data, Mapping):
            return cls()
        return cls(
            hits=int(data.get("hits", 0)),
            misses=int(data.get("misses", 0)),
            shadow_checks=int(data.get("shadow_checks", 0)),
            shadow_passes=int(data.get("shadow_passes", 0)),
            shadow_misses=int(data.get("shadow_misses", 0)),
            fallbacks=int(data.get("fallbacks", 0)),
            tokens_saved=int(data.get("tokens_saved", 0)),
            savings_usd=float(data.get("savings_usd", 0.0)),
            recent_verdicts=[bool(v) for v in (data.get("recent_verdicts") or [])],
        )


@dataclass
class TierTransition:
    at: str
    direction: str  # "promote" | "fuse" | "demote" | "unfold"
    from_tier: str
    to_tier: str
    from_model: str = ""
    to_model: str = ""
    reason: str = ""
    prev_script: CompiledScript | None = field(default=None, repr=False)

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {
            "at": self.at,
            "direction": self.direction,
            "from_tier": self.from_tier,
            "to_tier": self.to_tier,
        }
        if self.from_model:
            out["from_model"] = self.from_model
        if self.to_model:
            out["to_model"] = self.to_model
        if self.reason:
            out["reason"] = self.reason
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> TierTransition:
        return cls(
            at=str(data.get("at", "")),
            direction=str(data.get("direction", "")),
            from_tier=str(data.get("from_tier", "")),
            to_tier=str(data.get("to_tier", "")),
            from_model=str(data.get("from_model", "")),
            to_model=str(data.get("to_model", "")),
            reason=str(data.get("reason", "")),
        )


@dataclass
class Edge:
    id: str = ""
    from_node: str = ""
    to_node: str = ""
    label: str = ""
    artifact: str = ""
    type: str = ""

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {
            "id": self.id or f"{self.from_node}->{self.to_node}",
            "from": self.from_node,
            "to": self.to_node,
        }
        if self.label:
            out["label"] = self.label
        if self.artifact:
            out["artifact"] = self.artifact
        if self.type:
            out["type"] = self.type
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> Edge:
        src = str(data.get("from", ""))
        dst = str(data.get("to", ""))
        return cls(
            id=str(data.get("id", "")) or f"{src}->{dst}",
            from_node=src,
            to_node=dst,
            label=str(data.get("label", "")),
            artifact=str(data.get("artifact", "")),
            type=str(data.get("type", "")),
        )


@dataclass
class FusionRecord:
    fused_node_id: str
    original_node_ids: list[str]
    envelope_proof: str
    fused_at: str
    original_nodes: list[Node] = field(default_factory=list)
    original_edges: list[Edge] = field(default_factory=list)

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {
            "fused_node_id": self.fused_node_id,
            "original_node_ids": list(self.original_node_ids),
            "envelope_proof": self.envelope_proof,
            "fused_at": self.fused_at,
        }
        if self.original_nodes:
            out["original_nodes"] = [n.to_dict() for n in self.original_nodes]
        if self.original_edges:
            out["original_edges"] = [e.to_dict() for e in self.original_edges]
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> FusionRecord:
        return cls(
            fused_node_id=str(data.get("fused_node_id", "")),
            original_node_ids=[str(x) for x in (data.get("original_node_ids") or [])],
            envelope_proof=str(data.get("envelope_proof", "")),
            fused_at=str(data.get("fused_at", "")),
            original_nodes=[Node.from_dict(n) for n in (data.get("original_nodes") or [])],
            original_edges=[Edge.from_dict(e) for e in (data.get("original_edges") or [])],
        )


@dataclass
class Node:
    id: str
    kind: str = KIND_LLM
    tier: str = TIER_FRONTIER
    label: str = ""
    tier_rank: int = 0
    tier_badge: str = ""
    original_tier: str = ""
    model: str = ""
    original_model: str = ""
    prompt: str = ""
    output_kind: str = ""
    output_schema: dict[str, Any] = field(default_factory=dict)
    inputs: list[Port] = field(default_factory=list)
    outputs: list[Port] = field(default_factory=list)
    depends_on: list[str] = field(default_factory=list)
    envelope_id: str = ""
    envelope: Envelope | None = field(default=None, repr=False)
    script: CompiledScript | None = None
    pathway_id: str = ""
    tools: list[str] = field(default_factory=list)
    redo_target: str = ""
    question: str = ""
    fused: bool = False
    fusion: FusionRecord | None = None
    tier_history: list[TierTransition] = field(default_factory=list)
    stats: NodeStats = field(default_factory=NodeStats)
    metadata: dict[str, Any] = field(default_factory=dict)

    def __post_init__(self) -> None:
        self.sync_derived()

    def sync_derived(self) -> None:
        if not self.original_tier:
            self.original_tier = self.tier
        if not self.original_model and self.model:
            self.original_model = self.model
        self.tier_rank = tier_rank(self.tier)
        self.tier_badge = tier_badge(self.tier)
        self.fused = self.tier == TIER_FUSED_SCRIPT or self.fusion is not None

    def to_dict(self) -> dict[str, Any]:
        self.sync_derived()
        out: dict[str, Any] = {
            "id": self.id,
            "kind": self.kind,
            "tier": self.tier,
            "tier_rank": self.tier_rank,
            "tier_badge": self.tier_badge,
            "depends_on": list(self.depends_on),
            "fused": self.fused,
            "stats": self.stats.to_dict(),
        }
        if self.label:
            out["label"] = self.label
        if self.original_tier:
            out["original_tier"] = self.original_tier
        if self.model:
            out["model"] = self.model
        if self.original_model:
            out["original_model"] = self.original_model
        if self.prompt:
            out["prompt"] = self.prompt
        if self.output_kind:
            out["output_kind"] = self.output_kind
        if self.output_schema:
            out["output_schema"] = copy.deepcopy(self.output_schema)
        if self.inputs:
            out["inputs"] = [p.to_dict() for p in self.inputs]
        if self.outputs:
            out["outputs"] = [p.to_dict() for p in self.outputs]
        if self.envelope_id:
            out["envelope_id"] = self.envelope_id
        if self.script is not None:
            out["script"] = self.script.to_dict()
        if self.pathway_id:
            out["pathway_id"] = self.pathway_id
        if self.tools:
            out["tools"] = list(self.tools)
        if self.redo_target:
            out["redo_target"] = self.redo_target
        if self.question:
            out["question"] = self.question
        if self.fusion is not None:
            out["fusion"] = self.fusion.to_dict()
        if self.tier_history:
            out["tier_history"] = [t.to_dict() for t in self.tier_history]
        if self.metadata:
            out["metadata"] = copy.deepcopy(self.metadata)
        return out

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> Node:
        script_raw = data.get("script")
        fusion_raw = data.get("fusion")
        n = cls(
            id=str(data.get("id", "")),
            label=str(data.get("label", "")),
            kind=str(data.get("kind", KIND_LLM)),
            tier=str(data.get("tier", TIER_FRONTIER)),
            original_tier=str(data.get("original_tier", "")),
            model=str(data.get("model", "")),
            original_model=str(data.get("original_model", "")),
            prompt=str(data.get("prompt", "")),
            output_kind=str(data.get("output_kind", "")),
            output_schema=dict(data.get("output_schema") or {}),
            inputs=[Port.from_dict(p) for p in (data.get("inputs") or [])],
            outputs=[Port.from_dict(p) for p in (data.get("outputs") or [])],
            depends_on=[str(d) for d in (data.get("depends_on") or [])],
            envelope_id=str(data.get("envelope_id", "")),
            script=CompiledScript.from_dict(script_raw)
            if isinstance(script_raw, Mapping)
            else None,
            pathway_id=str(data.get("pathway_id", "")),
            tools=[str(t) for t in (data.get("tools") or [])],
            redo_target=str(data.get("redo_target", "")),
            question=str(data.get("question", "")),
            fused=bool(data.get("fused", False)),
            fusion=FusionRecord.from_dict(fusion_raw) if isinstance(fusion_raw, Mapping) else None,
            tier_history=[TierTransition.from_dict(t) for t in (data.get("tier_history") or [])],
            stats=NodeStats.from_dict(data.get("stats")),
            metadata=dict(data.get("metadata") or {}),
        )
        n.sync_derived()
        return n


@dataclass
class DAGMetrics:
    total_nodes: int = 0
    tier_counts: dict[str, int] = field(default_factory=dict)
    fused_node_count: int = 0
    total_hits: int = 0
    total_misses: int = 0
    total_shadow_checks: int = 0
    total_tokens_saved: int = 0
    total_savings_usd: float = 0.0
    compilation_ratio: float = 0.0

    def to_dict(self) -> dict[str, Any]:
        return {
            "total_nodes": self.total_nodes,
            "tier_counts": dict(self.tier_counts),
            "fused_node_count": self.fused_node_count,
            "total_hits": self.total_hits,
            "total_misses": self.total_misses,
            "total_shadow_checks": self.total_shadow_checks,
            "total_tokens_saved": self.total_tokens_saved,
            "total_savings_usd": _round6(self.total_savings_usd),
            "compilation_ratio": self.compilation_ratio,
        }


def _infer_edge_label(src: Node | None, dst: Node | None) -> tuple[str, str, str]:
    if src is not None and dst is not None:
        for out_port in src.outputs:
            for in_port in dst.inputs:
                if (out_port.path and out_port.path == in_port.path) or (
                    out_port.name and out_port.name == in_port.name
                ):
                    lbl = out_port.path or out_port.name
                    typ = out_port.type or in_port.type
                    return lbl, out_port.path, typ
        if src.outputs:
            out_port = src.outputs[0]
            return out_port.path or out_port.name, out_port.path, out_port.type
    return "depends_on", "", "control"


@dataclass
class DAG:
    id: str
    name: str
    source: str = ""
    schema_version: str = SCHEMA_VERSION
    envelope_id: str = ""
    envelope: Envelope | None = field(default=None, repr=False)
    nodes: list[Node] = field(default_factory=list)
    edges: list[Edge] = field(default_factory=list)
    fusion_records: list[FusionRecord] = field(default_factory=list)
    metrics: DAGMetrics = field(default_factory=DAGMetrics)

    def node(self, node_id: str) -> Node | None:
        for n in self.nodes:
            if n.id == node_id:
                return n
        return None

    def add_node(self, node: Node) -> None:
        if not node.envelope_id and self.envelope_id:
            node.envelope_id = self.envelope_id
        node.sync_derived()
        self.nodes.append(node)

    def add_edge(self, edge: Edge) -> None:
        if not edge.id:
            edge.id = f"{edge.from_node}->{edge.to_node}"
        if not edge.label and edge.artifact:
            edge.label = edge.artifact
        self.edges.append(edge)
        dst = self.node(edge.to_node)
        if dst is not None and edge.from_node not in dst.depends_on:
            dst.depends_on.append(edge.from_node)

    def rebuild_edges(self) -> None:
        existing = {(e.from_node, e.to_node): e for e in self.edges}
        out: list[Edge] = []
        seen: set[tuple[str, str]] = set()
        for n in self.nodes:
            for dep in n.depends_on:
                key = (dep, n.id)
                if key in seen:
                    continue
                seen.add(key)
                if key in existing:
                    e = existing[key]
                    if not e.id:
                        e.id = f"{e.from_node}->{e.to_node}"
                    out.append(e)
                else:
                    label, artifact, typ = _infer_edge_label(self.node(dep), n)
                    out.append(
                        Edge(
                            id=f"{dep}->{n.id}",
                            from_node=dep,
                            to_node=n.id,
                            label=label,
                            artifact=artifact,
                            type=typ,
                        )
                    )
        self.edges = out

    def topological_order(self) -> list[Node]:
        """Deterministic Kahn topological sort; raises ValueError on cycle or unknown dep."""
        in_deg: dict[str, int] = {n.id: 0 for n in self.nodes}
        order_idx: dict[str, int] = {n.id: i for i, n in enumerate(self.nodes)}
        by_id: dict[str, Node] = {n.id: n for n in self.nodes}
        adj: dict[str, list[str]] = {n.id: [] for n in self.nodes}

        for n in self.nodes:
            seen_dep: set[str] = set()
            for dep in n.depends_on:
                if dep in seen_dep:
                    continue
                seen_dep.add(dep)
                if dep not in in_deg:
                    raise ValueError(f"node {n.id!r} depends on unknown node {dep!r}")
                adj[dep].append(n.id)
                in_deg[n.id] += 1

        ready = [n for n in self.nodes if in_deg[n.id] == 0]
        result: list[Node] = []
        while ready:
            ready.sort(key=lambda item: order_idx[item.id])
            cur = ready.pop(0)
            result.append(cur)
            for nxt_id in adj[cur.id]:
                in_deg[nxt_id] -= 1
                if in_deg[nxt_id] == 0:
                    ready.append(by_id[nxt_id])

        if len(result) != len(self.nodes):
            stuck = [n.id for n in self.nodes if in_deg[n.id] > 0]
            raise ValueError(f"dag contains a cycle among: {', '.join(stuck)}")
        return result

    def validate(self) -> None:
        seen: set[str] = set()
        for n in self.nodes:
            if not n.id.strip():
                raise ValueError("dag node has empty id")
            if n.id in seen:
                raise ValueError(f"duplicate dag node id {n.id!r}")
            seen.add(n.id)
        for n in self.nodes:
            for dep in n.depends_on:
                if dep not in seen:
                    raise ValueError(f"node {n.id!r} depends on unknown node {dep!r}")
        for e in self.edges:
            if e.from_node not in seen or e.to_node not in seen:
                raise ValueError(
                    f"edge {e.id!r} references unknown node ({e.from_node!r} -> {e.to_node!r})"
                )
        self.topological_order()

    def refresh_metrics(self) -> None:
        if not self.schema_version:
            self.schema_version = SCHEMA_VERSION
        if self.envelope is not None and not self.envelope_id:
            self.envelope_id = self.envelope.id
        counts: dict[str, int] = {}
        m = DAGMetrics(total_nodes=len(self.nodes), tier_counts=counts)
        compilable = 0
        compiled = 0
        for n in self.nodes:
            if not n.envelope_id and self.envelope_id:
                n.envelope_id = self.envelope_id
            n.sync_derived()
            counts[n.tier] = counts.get(n.tier, 0) + 1
            if n.fused:
                m.fused_node_count += 1
            if n.tier != TIER_HUMAN:
                compilable += 1
                if is_compiled_script_tier(n.tier) or n.tier == TIER_LOCAL_LLM:
                    compiled += 1
            m.total_hits += n.stats.hits
            m.total_misses += n.stats.misses
            m.total_shadow_checks += n.stats.shadow_checks
            m.total_tokens_saved += n.stats.tokens_saved
            m.total_savings_usd += n.stats.savings_usd
        m.total_savings_usd = _round6(m.total_savings_usd)
        if compilable > 0:
            m.compilation_ratio = round(compiled / compilable, 3)
        self.metrics = m

    def to_dict(self) -> dict[str, Any]:
        self.validate()
        self.rebuild_edges()
        self.refresh_metrics()
        out: dict[str, Any] = {
            "schema_version": self.schema_version,
            "id": self.id,
            "name": self.name,
            "nodes": [n.to_dict() for n in self.nodes],
            "edges": [e.to_dict() for e in self.edges],
            "metrics": self.metrics.to_dict(),
        }
        if self.source:
            out["source"] = self.source
        if self.envelope_id:
            out["envelope_id"] = self.envelope_id
        if self.fusion_records:
            out["fusion_records"] = [r.to_dict() for r in self.fusion_records]
        return out

    def export_json(self) -> str:
        """Emit the canonical ``dag.v1`` JSON document."""
        return json.dumps(self.to_dict(), indent=2)

    def export_yaml(self) -> str:
        """Emit the DAG as clean YAML."""
        return yaml.safe_dump(self.to_dict(), sort_keys=False, width=100)

    def export_dot(self) -> str:
        """Render the DAG in Graphviz DOT format with tier colors and savings."""
        self.validate()
        self.rebuild_edges()
        self.refresh_metrics()
        graph_name = self.name or self.id or "daisugi_dag"
        lines = [
            f"digraph {json.dumps(graph_name)} {{",
            "  rankdir=LR;",
            '  node [shape=box, style="rounded,filled", fontname="monospace"];',
        ]
        for n in self.nodes:
            lbl = n.label or n.id
            detail = f"{lbl}\\n[{n.tier_badge}]"
            if n.stats.savings_usd > 0:
                detail += f"\\nsaved ${n.stats.savings_usd:.4f} ({n.stats.tokens_saved} tok)"
            if n.fused and n.fusion is not None:
                detail += f"\\nfused({'+'.join(n.fusion.original_node_ids)})"
            color = _TIER_COLORS.get(n.tier, "#f1f3f5")
            lines.append(
                f"  {json.dumps(n.id)} [label={json.dumps(detail)}, fillcolor={json.dumps(color)}];"
            )
        for e in self.edges:
            if e.label:
                lines.append(
                    f"  {json.dumps(e.from_node)} -> {json.dumps(e.to_node)} "
                    f"[label={json.dumps(e.label)}];"
                )
            else:
                lines.append(f"  {json.dumps(e.from_node)} -> {json.dumps(e.to_node)};")
        lines.append("}")
        return "\n".join(lines) + "\n"

    def clone(self) -> DAG:
        return copy.deepcopy(self)

    @classmethod
    def from_dict(cls, data: Mapping[str, Any]) -> DAG:
        if not isinstance(data, Mapping):
            raise ValueError("dag document must be a mapping")
        dag = cls(
            schema_version=str(data.get("schema_version") or SCHEMA_VERSION),
            id=str(data.get("id", "")),
            name=str(data.get("name", "")),
            source=str(data.get("source", "")),
            envelope_id=str(data.get("envelope_id", "")),
            nodes=[Node.from_dict(n) for n in (data.get("nodes") or [])],
            edges=[Edge.from_dict(e) for e in (data.get("edges") or [])],
            fusion_records=[FusionRecord.from_dict(r) for r in (data.get("fusion_records") or [])],
        )
        for e in dag.edges:
            dst = dag.node(e.to_node)
            if dst is not None and e.from_node not in dst.depends_on:
                dst.depends_on.append(e.from_node)
        dag.rebuild_edges()
        dag.refresh_metrics()
        dag.validate()
        return dag


def parse_dag_json(raw: str | bytes) -> DAG:
    """Parse and validate a ``dag.v1`` JSON document."""
    try:
        data = json.loads(raw)
    except (ValueError, TypeError) as exc:
        raise ValueError(f"invalid dag json: {exc}") from exc
    return DAG.from_dict(data)


def parse_dag_yaml(raw: str | bytes) -> DAG:
    """Parse and validate a ``dag.v1`` YAML document."""
    try:
        data = yaml.safe_load(raw)
    except yaml.YAMLError as exc:
        raise ValueError(f"invalid dag yaml: {exc}") from exc
    return DAG.from_dict(data)


# ---------------------------------------------------------------------------
# Pure-stdlib AST purity check, SHA-256 integrity, and execution
# ---------------------------------------------------------------------------


def script_sha256(source: str) -> str:
    return hashlib.sha256(source.encode("utf-8")).hexdigest()


def verify_script_digest(source: str, want_sha256: str) -> None:
    if not want_sha256:
        raise ValueError("script digest is empty")
    got = script_sha256(source)
    if got != want_sha256:
        raise ValueError(f"script SHA-256 mismatch: got {got}, want {want_sha256}")


def check_script_purity(source: str) -> None:
    """Fail-closed static AST purity check for compiled pure-stdlib Python scripts."""
    if not source or not source.strip():
        raise ValueError("script source is empty")
    if len(source.encode("utf-8")) > MAX_SCRIPT_BYTES:
        raise ValueError(f"script exceeds {MAX_SCRIPT_BYTES} bytes")
    try:
        tree = ast.parse(source)
    except SyntaxError as exc:
        raise ValueError(f"SyntaxError in script: {exc}") from exc

    has_solve = any(
        isinstance(node, ast.FunctionDef) and node.name == "solve" for node in tree.body
    )
    if not has_solve:
        raise ValueError("script must define a top-level solve(params) function")

    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                root = alias.name.split(".", 1)[0]
                if root not in ALLOWED_STDLIB:
                    raise ValueError(f"disallowed import {alias.name!r}")
        elif isinstance(node, ast.ImportFrom):
            if node.level or not node.module:
                raise ValueError("relative imports are disallowed")
            root = node.module.split(".", 1)[0]
            if root not in ALLOWED_STDLIB:
                raise ValueError(f"disallowed import {node.module!r}")
        elif isinstance(node, ast.Attribute):
            if node.attr.startswith("_"):
                raise ValueError(f"disallowed attribute {node.attr!r}")
        elif isinstance(node, ast.Name):
            if node.id in FORBIDDEN_BUILTINS or (
                node.id.startswith("__") and node.id.endswith("__")
            ):
                raise ValueError(f"disallowed name {node.id!r}")


def _restricted_import(
    name: str, globals_: Any = None, locals_: Any = None, fromlist: Any = (), level: int = 0
) -> Any:
    if level != 0:
        raise ImportError("relative imports are disallowed")
    root = name.split(".", 1)[0]
    if root not in ALLOWED_STDLIB:
        raise ImportError(f"disallowed import {name!r}")
    return __import__(name, globals_, locals_, fromlist, level)


def _lookup_jsonpath(root: Any, path: str) -> tuple[bool, Any]:
    p = path.strip()
    if p.startswith("$"):
        p = p[1:]
    if p.startswith("."):
        p = p[1:]
    if not p:
        return True, root
    cur = root
    for seg in p.split("."):
        if not seg:
            continue
        if isinstance(cur, Mapping) and seg in cur:
            cur = cur[seg]
        else:
            return False, None
    return True, cur


def _coerce_param(typ: str, raw: Any) -> Any:
    t = (typ or "string").lower()
    if t in ("int", "integer"):
        return int(str(raw).replace(",", "").strip())
    if t in ("float", "double", "number"):
        return float(str(raw).replace(",", "").strip())
    if t in ("bool", "boolean"):
        if isinstance(raw, bool):
            return raw
        return str(raw).strip().lower() in ("true", "1", "yes")
    if t in ("array", "list"):
        if isinstance(raw, list):
            return raw
        if isinstance(raw, str):
            parsed = json.loads(raw)
            if isinstance(parsed, list):
                return parsed
        raise ValueError(f"expected JSON array, got {type(raw).__name__}")
    if t in ("object", "dict", "mapping"):
        if isinstance(raw, dict):
            return raw
        if isinstance(raw, str):
            parsed = json.loads(raw)
            if isinstance(parsed, dict):
                return parsed
        raise ValueError(f"expected JSON object, got {type(raw).__name__}")
    if isinstance(raw, (list, dict)):
        return raw
    return str(raw)


def _extract_params(user_text: str, specs: Sequence[ParamSpec]) -> dict[str, Any]:
    if not specs:
        out: dict[str, Any] = {"user": user_text}
        try:
            parsed = json.loads(user_text)
        except (ValueError, TypeError):
            parsed = None
        if isinstance(parsed, dict):
            out.update(parsed)
        return out

    try:
        parsed = json.loads(user_text)
    except (ValueError, TypeError):
        parsed = None

    extracted: dict[str, Any] = {}
    for sp in specs:
        found = False
        raw: Any = None
        if sp.jsonpath and parsed is not None:
            found, raw = _lookup_jsonpath(parsed, sp.jsonpath)
        if not found and sp.pattern:
            m = re.search(sp.pattern, user_text)
            if m:
                raw = m.group(1) if m.groups() else m.group(0)
                found = True
        if found:
            val = _coerce_param(sp.type, raw)
            if sp.minimum is not None and isinstance(val, (int, float)) and val < sp.minimum:
                raise ValueError(f"param {sp.name!r} below min {sp.minimum}")
            if sp.maximum is not None and isinstance(val, (int, float)) and val > sp.maximum:
                raise ValueError(f"param {sp.name!r} above max {sp.maximum}")
            extracted[sp.name] = val
        elif sp.required:
            raise ValueError(f"missing required param {sp.name!r}")
    return extracted


def _validate_simple_schema(schema: Mapping[str, Any], value: Any) -> None:
    """Minimal Draft-07 subset validator matching Go callimprove.ValidateSchema."""
    if not schema:
        return
    expected_type = schema.get("type")
    if expected_type == "object":
        if not isinstance(value, dict):
            raise ValueError("expected JSON object")
        for req in schema.get("required") or []:
            if req not in value:
                raise ValueError(f"missing required field {req!r}")
        props = schema.get("properties") or {}
        for k, sub in props.items():
            if k in value and isinstance(sub, Mapping):
                _validate_simple_schema(sub, value[k])
    elif expected_type == "array":
        if not isinstance(value, list):
            raise ValueError("expected JSON array")
    elif expected_type == "string":
        if not isinstance(value, str):
            raise ValueError("expected string")
    elif expected_type == "integer":
        if not isinstance(value, int) or isinstance(value, bool):
            raise ValueError("expected integer")
    elif expected_type == "number":
        if not isinstance(value, (int, float)) or isinstance(value, bool):
            raise ValueError("expected number")
    elif expected_type == "boolean":
        if not isinstance(value, bool):
            raise ValueError("expected boolean")
    if "enum" in schema and value not in schema["enum"]:
        raise ValueError(f"value {value!r} not in enum")


def _lexical_tokens(text: str) -> list[str]:
    return sorted({tok.lower() for tok in re.findall(r"[A-Za-z][A-Za-z0-9_]{2,}", text)})


def build_lookup_key(text: str, threshold: float = DEFAULT_LOOKUP_THRESHOLD) -> LookupKey:
    return LookupKey(tokens=_lexical_tokens(text), threshold=threshold)


def lookup_similarity(key: LookupKey, text: str) -> float:
    if not key.tokens:
        return 1.0
    a = set(key.tokens)
    b = set(_lexical_tokens(text))
    if not a or not b:
        return 0.0
    return len(a & b) / math.sqrt(len(a) * len(b))


def execute_pure_script(
    script: CompiledScript,
    *,
    user_text: str = "",
    params: Mapping[str, Any] | None = None,
    output_schema: Mapping[str, Any] | None = None,
    check_lookup: bool = True,
) -> tuple[str, list[dict[str, Any]], bool]:
    """Verify digest + AST purity and execute ``solve(params)``.

    Returns ``(output_text, tool_calls, pass_through)``.
    """
    if not script.source:
        raise ValueError("missing compiled script source")
    verify_script_digest(script.source, script.sha256)
    check_script_purity(script.source)

    if (
        check_lookup
        and script.form == FORM_PARAM_SCRIPT
        and script.lookup.tokens
        and user_text
        and lookup_similarity(script.lookup, user_text) < script.lookup.threshold
    ):
        return "", [], True

    call_params = dict(params) if params else _extract_params(user_text, script.params)
    if script.schema:
        _validate_simple_schema(script.schema, call_params)

    builtins_ns = dict(_SAFE_BUILTINS)
    builtins_ns["__import__"] = _restricted_import
    env: dict[str, Any] = {"__builtins__": builtins_ns}
    code = compile(script.source, "<dagcompile-script>", "exec")
    exec(code, env, env)  # noqa: S102 - AST-checked pure-stdlib sandbox
    solve_fn = env.get("solve")
    if not callable(solve_fn):
        raise ValueError("missing solve function")
    raw_out = solve_fn(call_params)

    tool_calls: list[dict[str, Any]] = []
    if isinstance(raw_out, dict) and ("output" in raw_out or "tool_calls" in raw_out):
        text = str(raw_out.get("output", ""))
        raw_tc = raw_out.get("tool_calls") or []
        if isinstance(raw_tc, list):
            tool_calls = [dict(t) for t in raw_tc if isinstance(t, Mapping)]
    elif isinstance(raw_out, (dict, list)):
        text = json.dumps(raw_out, separators=(",", ":"), sort_keys=True)
    else:
        text = str(raw_out)

    if output_schema:
        try:
            decoded = json.loads(text)
        except (ValueError, TypeError) as exc:
            raise ValueError(f"output schema check: invalid JSON: {exc}") from exc
        _validate_simple_schema(output_schema, decoded)
    return text, tool_calls, False


# ---------------------------------------------------------------------------
# Answer comparison, variant synthesis, and unified node/DAG compilation
# ---------------------------------------------------------------------------


@dataclass
class ExecutionRecord:
    user_input: str
    output: str
    timestamp: datetime.datetime = field(
        default_factory=lambda: datetime.datetime.now(datetime.timezone.utc)
    )
    run_id: str = ""
    system_prompt: str = ""
    tool_calls: list[dict[str, Any]] = field(default_factory=list)
    model: str = ""
    route: str = ""
    seconds: float = 0.0
    tokens_in: int = 0
    tokens_out: int = 0
    cost_usd: float = 0.0
    fenced: bool = False


@dataclass
class AnswerMatch:
    passed: bool
    want: int = 0
    got: int = 0
    kept: int = 0


@dataclass
class SetScore:
    calls: int = 0
    passed: int = 0
    failed: int = 0
    want: int = 0
    got: int = 0
    kept: int = 0
    recall: float = 1.0
    precision: float = 1.0

    def rate(self) -> float:
        return self.passed / self.calls if self.calls else 0.0

    def record(self, match: AnswerMatch, failed: bool) -> None:
        self.calls += 1
        if failed:
            self.failed += 1
        if match.passed and not failed:
            self.passed += 1
        self.want += match.want
        self.got += match.got
        self.kept += match.kept
        self.recall = round(self.kept / self.want, 3) if self.want > 0 else 1.0
        self.precision = round(self.kept / self.got, 3) if self.got > 0 else 1.0


def _strip_fence(text: str) -> str:
    s = text.strip()
    if s.startswith("```") and s.endswith("```") and len(s) >= 6:
        body = s[:-3]
        nl = body.find("\n")
        return body[nl + 1 :].strip() if nl >= 0 else ""
    return s


def _parse_json_value(text: str) -> tuple[bool, Any]:
    s = _strip_fence(text)
    if not s or s[0] not in "{[":
        return False, None
    try:
        return True, json.loads(s)
    except ValueError:
        return False, None


def answer_kind(output: str, tool_calls: Sequence[Mapping[str, Any]] = ()) -> str:
    if tool_calls:
        return OUTPUT_STRUCTURED
    ok, _ = _parse_json_value(output)
    return OUTPUT_STRUCTURED if ok else OUTPUT_PROSE


def _leaves(val: Any, path: str, out: dict[str, int]) -> None:
    if isinstance(val, dict):
        for k in sorted(val):
            _leaves(val[k], f"{path}.{k}", out)
    elif isinstance(val, list):
        for i, item in enumerate(val):
            _leaves(item, f"{path}[{i}]", out)
    elif val is not None:
        key = f"{path}={json.dumps(val, sort_keys=True)}"
        out[key] = out.get(key, 0) + 1


def _facts(text: str) -> dict[str, int]:
    out: dict[str, int] = {}
    for tok in re.findall(r"\b(?:[A-Z]{2,}-\d+|\d{4}-\d{2}-\d{2}|\d+(?:\.\d+)?)\b", text):
        out[tok] = out.get(tok, 0) + 1
    return out


def compare_answers(
    kind: str,
    want_output: str,
    got_output: str,
    want_tools: Sequence[Mapping[str, Any]] = (),
    got_tools: Sequence[Mapping[str, Any]] = (),
) -> AnswerMatch:
    if kind == OUTPUT_STRUCTURED:
        w_ok, w_val = _parse_json_value(want_output)
        g_ok, g_val = _parse_json_value(got_output)
        w_obj = {"tools": list(want_tools), "text": w_val if w_ok else want_output.strip()}
        g_obj = {"tools": list(got_tools), "text": g_val if g_ok else got_output.strip()}
        wi: dict[str, int] = {}
        gi: dict[str, int] = {}
        _leaves(w_obj, "", wi)
        _leaves(g_obj, "", gi)
        kept = sum(min(c, gi.get(k, 0)) for k, c in wi.items())
        return AnswerMatch(
            passed=w_obj == g_obj,
            want=sum(wi.values()),
            got=sum(gi.values()),
            kept=kept,
        )

    wf = _facts(want_output)
    gf = _facts(got_output)
    want_n = sum(wf.values())
    got_n = sum(gf.values())
    kept = sum(min(c, gf.get(k, 0)) for k, c in wf.items())
    recall = kept / want_n if want_n else 1.0
    precision = kept / got_n if got_n else 1.0
    wlen = max(len(want_output.strip()), 1)
    glen = len(got_output.strip())
    ratio = glen / wlen
    ok = (
        recall >= PROSE_RECALL
        and precision >= PROSE_PRECISION
        and PROSE_MIN_LENGTH <= ratio <= PROSE_MAX_LENGTH
    )
    return AnswerMatch(passed=ok, want=want_n, got=got_n, kept=kept)


def shared_prompt_tokens(texts: Sequence[str]) -> set[str]:
    if not texts:
        return set()
    sets = [set(re.findall(r"[A-Za-z0-9_-]+", t)) for t in texts]
    return set.intersection(*sets) if sets else set()


def _json_keys(val: Any) -> set[str]:
    keys: set[str] = set()
    if isinstance(val, dict):
        for k, v in val.items():
            if isinstance(k, str):
                keys.add(k)
            keys.update(_json_keys(v))
    elif isinstance(val, list):
        for item in val:
            keys.update(_json_keys(item))
    return keys


def build_variant(user_input: str, keep: set[str], salt: int = 1) -> tuple[str, bool]:
    """Change the data of a stored input: its first number, or else its
    first identifier, that not every input shares.

    The variant carries no expected answer: label_variant asks the node's
    own model for it. A token swap in the stored answer would be a guess,
    wrong for a step that computes ("Pack 14 parts into boxes of 6" is 3
    boxes; "Pack 32 parts" is 6, not 3). JSON keys and literals are the
    input's shape, so they are never changed.
    """
    is_json, obj = _parse_json_value(user_input)
    shape = {"true", "false", "null", "True", "False", "None"}
    if is_json:
        shape |= _json_keys(obj)
    for match in re.finditer(r"\b(\d+)\b", user_input):
        tok = match.group(1)
        if tok in keep or tok in shape or len(tok) > 8:
            continue
        new_tok = str(int(tok) + 17 + salt)
        return user_input[: match.start(1)] + new_tok + user_input[match.end(1) :], True
    for match in re.finditer(r"\b([A-Za-z][A-Za-z0-9_-]{2,})\b", user_input):
        tok = match.group(1)
        if tok in keep or tok in shape:
            continue
        return user_input[: match.start(1)] + f"{tok}_v{salt}" + user_input[match.end(1) :], True
    return user_input, False


class Unlabelled(Exception):
    """The node's own model cannot be reached to label the variants."""


def _own_model(node: Node, ordered: Sequence[ExecutionRecord]) -> str:
    if node.model:
        return node.model
    if ordered and ordered[0].model:
        return ordered[0].model
    return "default"


def _oracle(o: CompileOptions) -> Callable[[str, str], str]:
    if o.oracle is not None:
        return o.oracle
    if o.replayer is not None:
        return o.replayer
    raise Unlabelled(
        "the variants cannot be labelled: no oracle or replayer reaches the node's model"
    )


def label_variants(
    o: CompileOptions,
    model: str,
    sources: Sequence[ExecutionRecord],
    keep: set[str],
    limit: int,
) -> list[tuple[ExecutionRecord, str, str]]:
    """Variants of the source records, each with the node's own model's
    answer to it: (record, variant input, expected answer), at most limit.
    A variant the model gives no answer to is left out. Raises Unlabelled
    when no caller reaches the model."""
    oracle = _oracle(o)
    out: list[tuple[ExecutionRecord, str, str]] = []
    for idx, rec in enumerate(sources, start=1):
        if len(out) >= limit:
            break
        v_in, ok = build_variant(rec.user_input, keep, salt=idx)
        if not ok:
            continue
        try:
            want = oracle(model, v_in)
        except Exception:
            continue
        if not isinstance(want, str) or not want.strip():
            continue
        out.append((rec, v_in, want))
    return out


@dataclass
class CompileOptions:
    target_tier: str = ""
    local_model: str = ""
    replayer: Callable[[str, str], str] | None = None
    # oracle(model, user_input) is the node's own model's answer: it labels
    # the held-out variants. None asks the replayer with the node's model.
    oracle: Callable[[str, str], str] | None = None
    builder: Callable[[str, str], str] | None = None
    envelope: Envelope | None = None
    strict: bool | None = None
    z3_timeout_ms: int = DEFAULT_Z3_TIMEOUT_MS
    min_runs: int = DEFAULT_MIN_RUNS
    min_variants: int = DEFAULT_MIN_VARIANTS
    allow_fenced: bool = False
    frontier_price_per_mtok: float = DEFAULT_FRONTIER_PRICE_PER_MTOK
    local_price_per_mtok: float = DEFAULT_LOCAL_PRICE_PER_MTOK
    fuse: bool = False
    clock: Callable[[], datetime.datetime] | None = None


@dataclass
class NodeCompileResult:
    node_id: str
    from_tier: str
    to_tier: str
    promoted: bool = False
    skipped: bool = False
    near_repeat: bool = False
    output_kind: str = ""
    sample_score: SetScore | None = None
    variant_score: SetScore | None = None
    estimated_save_usd: float = 0.0
    reason: str = ""


@dataclass
class FusionRejection:
    node_ids: list[str]
    reason: str


@dataclass
class FusionReport:
    fused: list[FusionRecord] = field(default_factory=list)
    rejected: list[FusionRejection] = field(default_factory=list)


@dataclass
class CompileReport:
    dag_id: str
    node_results: list[NodeCompileResult] = field(default_factory=list)
    fusion: FusionReport | None = None
    promoted_count: int = 0
    fused_count: int = 0


def _check_node_envelope_ceiling(node: Node, opts: CompileOptions) -> str | None:
    if opts.envelope is None or node.envelope is None:
        return None
    strict = resolve_strict(opts.strict, opts.envelope)
    res = envelope_subsumes(
        opts.envelope,
        node.envelope,
        timeout_ms=opts.z3_timeout_ms,
        strict=strict,
    )
    if res.timed_out:
        return f"z3 subsumption timed out on node {node.id!r}"
    if not res.holds:
        detail = res.reasons[0] if res.reasons else "exceeds parent Z3 ceiling"
        return f"node {node.id!r} envelope is not subsumed by {opts.envelope.id!r}: {detail}"
    return None


def _estimate_batch_savings(
    records: Sequence[ExecutionRecord], from_price: float, to_price: float
) -> float:
    total = 0.0
    for r in records:
        if r.cost_usd > 0:
            if to_price == 0:
                total += r.cost_usd
            elif from_price > 0:
                total += r.cost_usd * max(0.0, 1.0 - to_price / from_price)
        else:
            toks = r.tokens_in + r.tokens_out
            if toks > 0:
                total += (toks / 1_000_000.0) * max(0.0, from_price - to_price)
    return _round6(total)


def _parse_builder_response(reply: str) -> tuple[str, list[ParamSpec], dict[str, Any], str]:
    cleaned = _strip_fence(reply)
    start = cleaned.find("{")
    end = cleaned.rfind("}")
    if start < 0 or end <= start:
        raise ValueError("builder model did not return a JSON object")
    obj = json.loads(cleaned[start : end + 1])
    if not isinstance(obj, dict):
        raise ValueError("builder response is not a JSON object")
    script = str(obj.get("script", ""))
    if not script.strip():
        raise ValueError("builder model returned an empty script")
    params = [ParamSpec.from_dict(p) for p in (obj.get("params") or []) if isinstance(p, Mapping)]
    schema = dict(obj.get("schema") or {})
    form = str(obj.get("form", "")).strip() or (FORM_PARAM_SCRIPT if params else FORM_PLAIN_SCRIPT)
    if form not in (FORM_PARAM_SCRIPT, FORM_PLAIN_SCRIPT):
        raise ValueError(f"unsupported script form {form!r}")
    return form, params, schema, script


def compile_node(
    node: Node,
    history: Sequence[ExecutionRecord],
    opts: CompileOptions | None = None,
) -> NodeCompileResult:
    """Run the unified 5-tier promotion pipeline for a single DAG node."""
    o = opts or CompileOptions()
    node.sync_derived()
    res = NodeCompileResult(node_id=node.id, from_tier=node.tier, to_tier=node.tier)

    if node.kind == KIND_HUMAN or node.tier == TIER_HUMAN:
        res.skipped = True
        res.reason = "human node stays human"
        return res
    if node.tools:
        res.skipped = True
        res.reason = "node uses external tools and stays uncompiled"
        return res
    if node.redo_target:
        res.skipped = True
        res.reason = "node participates in an on_fail redo loop"
        return res
    if node.tier in (TIER_PLAIN_SCRIPT, TIER_FUSED_SCRIPT):
        res.skipped = True
        res.reason = f"node already at {node.tier}"
        return res
    if len(history) < o.min_runs:
        res.skipped = True
        res.reason = f"{len(history)} of {o.min_runs} runs needed"
        return res
    if not o.allow_fenced and any(h.fenced for h in history):
        res.skipped = True
        res.reason = "history came from a fenced caller"
        return res

    ordered = sorted(history, key=lambda r: r.timestamp, reverse=True)
    kind = OUTPUT_STRUCTURED
    for h in ordered:
        if answer_kind(h.output, h.tool_calls) == OUTPUT_PROSE:
            kind = OUTPUT_PROSE
    node.output_kind = kind
    res.output_kind = kind

    seen_inputs: dict[tuple[str, str], ExecutionRecord] = {}
    for h in ordered:
        key = (h.system_prompt, h.user_input)
        if key in seen_inputs:
            prev = seen_inputs[key]
            if not compare_answers(
                kind, prev.output, h.output, prev.tool_calls, h.tool_calls
            ).passed:
                res.reason = "non-deterministic: identical inputs gave different outputs"
                return res
        else:
            seen_inputs[key] = h
    res.near_repeat = len(seen_inputs) > 1

    env_err = _check_node_envelope_ceiling(node, o)
    if env_err is not None:
        res.reason = "envelope refused compilation: " + env_err
        return res

    keep = shared_prompt_tokens([r.user_input for r in ordered])

    # Tier 0 -> Tier 1 (frontier -> local_llm)
    if (
        node.tier == TIER_FRONTIER
        and o.local_model
        and o.replayer is not None
        and (not o.target_tier or tier_rank(o.target_tier) >= tier_rank(TIER_LOCAL_LLM))
    ):
        sample = ordered[: min(DEFAULT_SAMPLE_SIZE, len(ordered))]
        sample_score = SetScore()
        variant_score = SetScore()
        bar = STRUCTURED_BAR if kind == OUTPUT_STRUCTURED else PROSE_BAR

        for rec in sample:
            try:
                got = o.replayer(o.local_model, rec.user_input)
                m = compare_answers(kind, rec.output, got, rec.tool_calls)
                sample_score.record(m, False)
            except Exception:
                sample_score.record(AnswerMatch(False), True)

        # Only a step that passes its stored calls costs the node's own
        # model the labels of its variants.
        labelled: list[tuple[ExecutionRecord, str, str]] = []
        if o.min_variants > 0 and sample_score.rate() >= bar:
            labelled = label_variants(
                o,
                _own_model(node, ordered),
                ordered,
                keep,
                max(DEFAULT_VARIANT_SIZE, o.min_variants),
            )
        for rec, v_in, want in labelled:
            try:
                got = o.replayer(o.local_model, v_in)
                m = compare_answers(kind, want, got, rec.tool_calls)
                variant_score.record(m, False)
            except Exception:
                variant_score.record(AnswerMatch(False), True)

        res.sample_score = sample_score
        res.variant_score = variant_score
        variants_ok = o.min_variants == 0 or (
            variant_score.calls >= o.min_variants and variant_score.rate() >= bar
        )
        if sample_score.rate() >= bar and variants_ok:
            prev_tier = node.tier
            prev_model = node.model
            node.tier = TIER_LOCAL_LLM
            node.model = o.local_model
            node.tier_history.append(
                TierTransition(
                    at=_now_rfc3339(o.clock),
                    direction="promote",
                    from_tier=prev_tier,
                    to_tier=TIER_LOCAL_LLM,
                    from_model=prev_model,
                    to_model=o.local_model,
                    reason=(
                        f"verified on {o.local_model}: stored {sample_score.passed}/{sample_score.calls}, "
                        f"variants {variant_score.passed}/{variant_score.calls}"
                    ),
                )
            )
            node.sync_derived()
            res.promoted = True
            res.to_tier = node.tier
            res.reason = f"promoted to {TIER_LOCAL_LLM} ({o.local_model})"
            res.estimated_save_usd = _estimate_batch_savings(
                ordered, o.frontier_price_per_mtok, o.local_price_per_mtok
            )
        elif o.target_tier == TIER_LOCAL_LLM:
            res.reason = (
                f"local_llm below bar: stored {sample_score.passed}/{sample_score.calls}, "
                f"variants {variant_score.passed}/{variant_score.calls}"
            )
            return res

    if o.target_tier == TIER_LOCAL_LLM:
        return res

    # Tier 0/1/2 -> Tier 2 (cpu_arc) or Tier 3 (plain_script)
    want_script = not o.target_tier or o.target_tier in (
        TIER_CPU_ARC,
        TIER_PLAIN_SCRIPT,
        TIER_FUSED_SCRIPT,
    )
    if (
        want_script
        and o.builder is not None
        and node.tier in (TIER_FRONTIER, TIER_LOCAL_LLM, TIER_CPU_ARC)
    ):
        builder_n = min(5, len(ordered))
        if len(ordered) >= 4 and builder_n > len(ordered) // 2:
            builder_n = len(ordered) // 2
        payload = json.dumps(
            {
                "node_id": node.id,
                "step_kind": kind,
                "system_prompt": node.prompt or ordered[0].system_prompt,
                "examples": [
                    {"user": r.user_input, "output": r.output, "tool_calls": r.tool_calls}
                    for r in ordered[:builder_n]
                ],
            },
            indent=2,
        )
        # A script is held against the node's own model's answers to its
        # variants. Without that model, no builder call is worth making.
        try:
            if o.min_variants > 0:
                _oracle(o)
        except Unlabelled as exc:
            if not res.promoted:
                res.reason = str(exc)
            return res
        try:
            reply = o.builder("Synthesize a pure-stdlib Python solve(params) script.", payload)
            form, params, schema, source = _parse_builder_response(reply)
            check_script_purity(source)
        except Exception as exc:
            if not res.promoted:
                res.reason = f"script synthesis rejected: {exc}"
            return res

        compiled = CompiledScript(
            form=form,
            sha256=script_sha256(source),
            source=source,
            params=params,
            schema=schema,
            lookup=build_lookup_key(ordered[0].user_input, DEFAULT_LOOKUP_THRESHOLD),
        )

        sample = ordered[: min(DEFAULT_SAMPLE_SIZE, len(ordered))]
        sample_score = SetScore()
        variant_score = SetScore()

        for rec in sample:
            try:
                got_text, got_tools, pt = execute_pure_script(
                    compiled,
                    user_text=rec.user_input,
                    output_schema=node.output_schema,
                    check_lookup=False,
                )
                if pt:
                    sample_score.record(AnswerMatch(False), True)
                else:
                    m = compare_answers(kind, rec.output, got_text, rec.tool_calls, got_tools)
                    sample_score.record(m, False)
            except Exception:
                sample_score.record(AnswerMatch(False), True)

        variant_sources = list(ordered[builder_n:]) + list(ordered[:builder_n])
        labelled = []
        if o.min_variants > 0 and sample_score.rate() >= SCRIPT_BAR:
            labelled = label_variants(
                o,
                _own_model(node, ordered),
                variant_sources,
                keep,
                max(DEFAULT_VARIANT_SIZE, o.min_variants),
            )
        for rec, v_in, v_out in labelled:
            try:
                got_text, got_tools, pt = execute_pure_script(
                    compiled,
                    user_text=v_in,
                    output_schema=node.output_schema,
                    check_lookup=False,
                )
                if pt:
                    variant_score.record(AnswerMatch(False), True)
                else:
                    m = compare_answers(kind, v_out, got_text, rec.tool_calls, got_tools)
                    variant_score.record(m, False)
            except Exception:
                variant_score.record(AnswerMatch(False), True)

        res.sample_score = sample_score
        res.variant_score = variant_score

        if sample_score.rate() < SCRIPT_BAR:
            if not res.promoted:
                res.reason = (
                    f"script on stored calls: {sample_score.passed}/{sample_score.calls} "
                    "passed (need 100%)"
                )
            return res
        if o.min_variants > 0:
            if variant_score.calls < o.min_variants:
                if not res.promoted:
                    res.reason = (
                        f"only {variant_score.calls} variants built (need {o.min_variants})"
                    )
                return res
            if variant_score.rate() < SCRIPT_BAR:
                if not res.promoted:
                    res.reason = (
                        f"script on held-out variants: {variant_score.passed}/{variant_score.calls} "
                        "passed (need 100%)"
                    )
                return res

        target_tier = TIER_CPU_ARC if form == FORM_PARAM_SCRIPT else TIER_PLAIN_SCRIPT
        if o.target_tier == TIER_CPU_ARC and target_tier == TIER_PLAIN_SCRIPT:
            target_tier = TIER_CPU_ARC

        prev_tier = node.tier
        prev_model = node.model
        prev_script = copy.deepcopy(node.script)
        node.tier = target_tier
        node.script = compiled
        node.tier_history.append(
            TierTransition(
                at=_now_rfc3339(o.clock),
                direction="promote",
                from_tier=prev_tier,
                to_tier=target_tier,
                from_model=prev_model,
                to_model=target_tier,
                reason=(
                    f"verified {form}: stored {sample_score.passed}/{sample_score.calls}, "
                    f"held-out variants {variant_score.passed}/{variant_score.calls} (100%)"
                ),
                prev_script=prev_script,
            )
        )
        node.sync_derived()
        res.promoted = True
        res.to_tier = target_tier
        res.reason = f"promoted to {target_tier} ({form})"
        res.estimated_save_usd = _estimate_batch_savings(ordered, o.frontier_price_per_mtok, 0.0)
        return res

    if not res.promoted and not res.reason:
        res.skipped = True
        res.reason = "no eligible lower tier compiler configured"
    return res


# ---------------------------------------------------------------------------
# Tier 4 Z3-Verified DAG Fusion Optimizer & Reversible Unfolding
# ---------------------------------------------------------------------------


@dataclass
class FuseOptions:
    envelope: Envelope | None = None
    strict: bool | None = None
    z3_timeout_ms: int = DEFAULT_Z3_TIMEOUT_MS
    clock: Callable[[], datetime.datetime] | None = None


def _strip_placeholders(path: str) -> str:
    return path.replace("{date}", "2026-01-01").replace("{stem}", "item").replace("{file}", "file")


def _find_fusible_chains(dag: DAG) -> list[list[Node]]:
    order = dag.topological_order()
    redo_involved: set[str] = set()
    for n in dag.nodes:
        if n.redo_target:
            redo_involved.add(n.id)
            redo_involved.add(n.redo_target)

    children: dict[str, list[str]] = {}
    parents: dict[str, list[str]] = {}
    for e in dag.edges:
        children.setdefault(e.from_node, []).append(e.to_node)
        parents.setdefault(e.to_node, []).append(e.from_node)

    def eligible(n: Node | None) -> bool:
        if n is None or n.id in redo_involved or n.kind == KIND_HUMAN or n.tools:
            return False
        if n.tier not in (TIER_PLAIN_SCRIPT, TIER_CPU_ARC):
            return False
        if n.script is None or not n.script.source.strip():
            return False
        try:
            check_script_purity(n.script.source)
        except ValueError:
            return False
        return True

    visited: set[str] = set()
    chains: list[list[Node]] = []
    for n in order:
        if n.id in visited or not eligible(n):
            continue
        p_ids = parents.get(n.id, [])
        if len(p_ids) == 1:
            p = dag.node(p_ids[0])
            if eligible(p) and len(children.get(p_ids[0], [])) == 1:
                continue
        chain = [n]
        visited.add(n.id)
        cur = n
        while True:
            ch = children.get(cur.id, [])
            if len(ch) != 1:
                break
            nxt = dag.node(ch[0])
            if (
                nxt is None
                or nxt.id in visited
                or not eligible(nxt)
                or len(parents.get(nxt.id, [])) != 1
            ):
                break
            chain.append(nxt)
            visited.add(nxt.id)
            cur = nxt
        if len(chain) >= 2:
            chains.append(chain)
    return chains


def _prove_chain_envelope_subsumption(
    parent_env: Envelope,
    chain: Sequence[Node],
    *,
    timeout_ms: int,
    strict: bool,
) -> tuple[str, str]:
    """Prove via Z3 that every node's envelope and the fused effective envelope
    are subsumed by ``parent_env``. Returns ``(proof, "")`` or ``("", reason)``."""
    read_set: set[str] = set()
    write_set: set[str] = set()
    shell_set: set[str] = set()
    host_set: set[str] = set()
    mcp_set: set[str] = set()
    custom_set: set[str] = set()
    invariants = []
    shell_steps: list[ShellStep] = []
    use_network = False
    use_shell = False
    use_decomp = False

    for n in chain:
        if n.envelope is not None:
            sub = envelope_subsumes(parent_env, n.envelope, timeout_ms=timeout_ms, strict=strict)
            if sub.timed_out:
                return "", f"fail closed: z3 subsumption timeout on node {n.id!r}"
            if not sub.holds:
                why = sub.reasons[0] if sub.reasons else "exceeds parent Z3 ceiling"
                return (
                    "",
                    f"fail closed: node {n.id!r} envelope exceeds parent Z3 ceiling {parent_env.id!r}: {why}",
                )
            p = n.envelope.permissions
            use_network = use_network or p.network
            use_shell = use_shell or p.shell
            use_decomp = use_decomp or p.shell_allow_decomposition
            read_set.update(p.file_read)
            write_set.update(p.file_write)
            shell_set.update(p.shell_allowlist)
            host_set.update(p.network_hosts)
            mcp_set.update(p.mcp_allowlist)
            custom_set.update(p.custom_step_allowlist)
            invariants.extend(n.envelope.invariants)

        for port in n.inputs:
            if port.path:
                read_set.add(_strip_placeholders(port.path))
        for port in n.outputs:
            if port.path:
                write_set.add(_strip_placeholders(port.path))

        if n.script is not None and n.script.run_command.strip():
            shell_steps.append(ShellStep(id=n.id, command=n.script.run_command.strip()))

    fused_perms = Permission(
        file_read=sorted(read_set),
        file_write=sorted(write_set),
        network=use_network,
        network_hosts=sorted(host_set),
        shell=use_shell,
        shell_allowlist=sorted(shell_set),
        shell_allow_decomposition=use_decomp,
        mcp_allowlist=sorted(mcp_set),
        custom_step_allowlist=sorted(custom_set),
        max_execution_time_s=parent_env.permissions.max_execution_time_s,
        max_output_size_mb=parent_env.permissions.max_output_size_mb,
        workspace_bounds=parent_env.permissions.workspace_bounds,
        velocity_limit=parent_env.permissions.velocity_limit,
        torque_limit=parent_env.permissions.torque_limit,
        joint_limits=dict(parent_env.permissions.joint_limits),
        obstacles=list(parent_env.permissions.obstacles),
    )
    fused_env = Envelope(
        id="fused-candidate",
        task="fused chain verification",
        generated_by="dagcompile",
        permissions=fused_perms,
        invariants=invariants,
        stakes=parent_env.stakes,
        shell_interpreter_policy=parent_env.shell_interpreter_policy,
    )

    sub = envelope_subsumes(parent_env, fused_env, timeout_ms=timeout_ms, strict=strict)
    if sub.timed_out:
        return "", "fail closed: z3 fused subsumption timed out"
    if not sub.holds:
        why = sub.reasons[0] if sub.reasons else "not subsumed"
        return "", (
            f"fail closed: fused chain {[n.id for n in chain]} not subsumed by "
            f"parent Z3 envelope {parent_env.id!r}: {why}"
        )

    if shell_steps:
        plan = ActionPlan(
            id=f"fused-{chain[0].id}-{chain[-1].id}",
            source="dagcompile-fusion",
            task="fused chain " + " -> ".join(n.id for n in chain),
            steps=shell_steps,
        )
        vres = verify(plan, parent_env, z3_timeout_ms=timeout_ms, strict=strict)
        if not vres.ok:
            msg = vres.violations[0].message if vres.violations else "plan rejected by envelope"
            return "", "fail closed: " + msg

    return f"z3:subsumed({parent_env.id})", ""


def build_fused_python_script(chain: Sequence[Node]) -> str:
    """Fold a linear chain of pure-stdlib ``solve(params)`` scripts into one."""
    imports: set[str] = {"import json", "import re"}
    stage_blocks: list[str] = []
    stage_meta: list[list[dict[str, Any]]] = []

    for idx, n in enumerate(chain):
        if n.script is None or not n.script.source.strip():
            raise ValueError(f"node {n.id!r} has empty script source")
        body_lines: list[str] = []
        for raw_line in n.script.source.replace("\r\n", "\n").split("\n"):
            trimmed = raw_line.strip()
            if trimmed.startswith("import ") or trimmed.startswith("from "):
                imports.add(trimmed)
                continue
            body_lines.append(("    " + raw_line) if raw_line else "")
        block = (
            f"def stage_{idx}(params):\n" + "\n".join(body_lines) + "\n    return solve(params)\n"
        )
        stage_blocks.append(block)
        stage_meta.append([p.to_dict() for p in n.script.params])

    meta_json = json.dumps(stage_meta)
    parts = [
        "\n".join(sorted(imports)),
        "",
        "\n".join(stage_blocks),
        f"STAGE_PARAM_SPECS = json.loads({json.dumps(meta_json)})",
        "",
        """def lookup_jpath(root, path):
    p = path.strip()
    if p.startswith("$"):
        p = p[1:]
    if p.startswith("."):
        p = p[1:]
    if not p:
        return True, root
    cur = root
    for seg in p.split("."):
        if not seg:
            continue
        if isinstance(cur, dict) and seg in cur:
            cur = cur[seg]
        else:
            return False, None
    return True, cur


def coerce_val(typ, raw):
    t = (typ or "string").lower()
    if t in ("int", "integer"):
        return int(str(raw).replace(",", "").strip())
    if t in ("float", "double", "number"):
        return float(str(raw).replace(",", "").strip())
    if t in ("bool", "boolean"):
        if isinstance(raw, bool):
            return raw
        return str(raw).strip().lower() in ("true", "1", "yes")
    return str(raw)


def stage_params(val, specs):
    if isinstance(val, str):
        text = val
        try:
            parsed = json.loads(val)
        except Exception:
            parsed = None
    else:
        parsed = val
        text = json.dumps(val, separators=(",", ":"))
    if not specs:
        out = {"user": text}
        if isinstance(parsed, dict):
            for k, v in parsed.items():
                out[k] = v
        return out
    out = {}
    for sp in specs:
        found = False
        raw = None
        jp = sp.get("jsonpath") or ""
        if jp and parsed is not None:
            found, raw = lookup_jpath(parsed, jp)
        pat = sp.get("pattern") or ""
        if not found and pat:
            m = re.search(pat, text)
            if m:
                raw = m.group(1) if m.groups() else m.group(0)
                found = True
        if found:
            out[sp["name"]] = coerce_val(sp.get("type"), raw)
        elif sp.get("required"):
            raise ValueError("missing required fused stage param: " + sp["name"])
    return out


def solve(params):
    val = stage_0(params)""",
    ]
    for i in range(1, len(chain)):
        parts.append(f"    val = stage_{i}(stage_params(val, STAGE_PARAM_SPECS[{i}]))")
    parts.append("    return val\n")
    return "\n".join(parts)


def fuse_dag(dag: DAG, opts: FuseOptions | None = None) -> FusionReport:
    """Fold maximal linear chains of compiled scripts under fail-closed Z3 proofs."""
    dag.validate()
    dag.rebuild_edges()
    o = opts or FuseOptions()
    rep = FusionReport()
    chains = _find_fusible_chains(dag)
    if not chains:
        return rep

    parent_env = o.envelope or dag.envelope
    if parent_env is None:
        for chain in chains:
            rep.rejected.append(
                FusionRejection(
                    node_ids=[n.id for n in chain],
                    reason="fail closed: missing parent Z3 envelope ceiling",
                )
            )
        return rep

    strict = resolve_strict(o.strict, parent_env)
    timeout_ms = o.z3_timeout_ms if o.z3_timeout_ms > 0 else DEFAULT_Z3_TIMEOUT_MS

    for chain in chains:
        ids = [n.id for n in chain]
        proof, reason = _prove_chain_envelope_subsumption(
            parent_env, chain, timeout_ms=timeout_ms, strict=strict
        )
        if reason:
            rep.rejected.append(FusionRejection(node_ids=ids, reason=reason))
            continue

        try:
            fused_source = build_fused_python_script(chain)
            check_script_purity(fused_source)
        except Exception as exc:
            rep.rejected.append(
                FusionRejection(node_ids=ids, reason=f"fused script rejected: {exc}")
            )
            continue

        rec = _apply_chain_fusion(dag, chain, fused_source, proof, o.clock)
        rep.fused.append(rec)

    dag.rebuild_edges()
    dag.refresh_metrics()
    return rep


def _apply_chain_fusion(
    dag: DAG,
    chain: Sequence[Node],
    fused_source: str,
    proof: str,
    clock: Callable[[], datetime.datetime] | None,
) -> FusionRecord:
    first = chain[0]
    last = chain[-1]
    fused_id = f"fused_{first.id}_{last.id}"
    while dag.node(fused_id) is not None:
        fused_id += "_x"

    chain_set = {n.id for n in chain}
    orig_ids = [n.id for n in chain]
    orig_nodes = [copy.deepcopy(n) for n in chain]
    orig_edges = [
        copy.deepcopy(e) for e in dag.edges if e.from_node in chain_set or e.to_node in chain_set
    ]

    rec = FusionRecord(
        fused_node_id=fused_id,
        original_node_ids=orig_ids,
        original_nodes=orig_nodes,
        original_edges=orig_edges,
        envelope_proof=proof,
        fused_at=_now_rfc3339(clock),
    )

    form = FORM_PLAIN_SCRIPT
    params: list[ParamSpec] = []
    schema: dict[str, Any] = {}
    lookup = LookupKey()
    if first.script is not None and first.script.form == FORM_PARAM_SCRIPT:
        form = FORM_PARAM_SCRIPT
        params = copy.deepcopy(first.script.params)
        schema = copy.deepcopy(first.script.schema)
        lookup = copy.deepcopy(first.script.lookup)

    fused_node = Node(
        id=fused_id,
        label=f"Fused({' -> '.join(orig_ids)})",
        kind=KIND_SCRIPT,
        tier=TIER_FUSED_SCRIPT,
        original_tier=first.original_tier,
        original_model=first.original_model,
        output_kind=last.output_kind,
        output_schema=copy.deepcopy(last.output_schema),
        inputs=copy.deepcopy(first.inputs),
        outputs=copy.deepcopy(last.outputs),
        depends_on=list(first.depends_on),
        envelope_id=dag.envelope_id,
        fused=True,
        fusion=copy.deepcopy(rec),
        script=CompiledScript(
            form=form,
            sha256=script_sha256(fused_source),
            source=fused_source,
            params=params,
            schema=schema,
            lookup=lookup,
        ),
        tier_history=[
            TierTransition(
                at=rec.fused_at,
                direction="fuse",
                from_tier=first.tier,
                to_tier=TIER_FUSED_SCRIPT,
                reason=f"fused {' -> '.join(orig_ids)} under {proof}",
            )
        ],
    )
    for n in chain:
        fused_node.stats.tokens_saved += n.stats.tokens_saved
        fused_node.stats.savings_usd = _round6(fused_node.stats.savings_usd + n.stats.savings_usd)
    fused_node.sync_derived()

    new_nodes: list[Node] = []
    inserted = False
    for n in dag.nodes:
        if n.id in chain_set:
            if not inserted:
                new_nodes.append(fused_node)
                inserted = True
            continue
        n.depends_on = [fused_id if dep == last.id else dep for dep in n.depends_on]
        new_nodes.append(n)
    dag.nodes = new_nodes

    new_edges: list[Edge] = []
    for e in dag.edges:
        if e.from_node in chain_set and e.to_node in chain_set:
            continue
        if e.to_node == first.id:
            e = copy.deepcopy(e)
            e.to_node = fused_id
            e.id = f"{e.from_node}->{fused_id}"
        elif e.from_node == last.id:
            e = copy.deepcopy(e)
            e.from_node = fused_id
            e.id = f"{fused_id}->{e.to_node}"
        new_edges.append(e)
    dag.edges = new_edges
    dag.fusion_records.append(rec)
    return rec


def unfold_node(dag: DAG, fused_node_id: str) -> list[Node]:
    """Reverse Tier 4 fusion for ``fused_node_id``, restoring its original subgraph."""
    target = dag.node(fused_node_id)
    if target is None:
        raise ValueError(f"fused node {fused_node_id!r} not found")
    if target.fusion is None or not target.fusion.original_nodes:
        raise ValueError(f"node {fused_node_id!r} has no reversible fusion record")

    rec = target.fusion
    first_id = rec.original_nodes[0].id
    last_id = rec.original_nodes[-1].id
    restored = [copy.deepcopy(n) for n in rec.original_nodes]
    for rn in restored:
        rn.sync_derived()

    new_nodes: list[Node] = []
    for n in dag.nodes:
        if n.id == fused_node_id:
            new_nodes.extend(restored)
            continue
        n.depends_on = [last_id if dep == fused_node_id else dep for dep in n.depends_on]
        new_nodes.append(n)
    dag.nodes = new_nodes

    new_edges: list[Edge] = []
    for e in dag.edges:
        if e.from_node == fused_node_id:
            ec = copy.deepcopy(e)
            ec.from_node = last_id
            ec.id = f"{last_id}->{ec.to_node}"
            new_edges.append(ec)
        elif e.to_node == fused_node_id:
            ec = copy.deepcopy(e)
            ec.to_node = first_id
            ec.id = f"{ec.from_node}->{first_id}"
            new_edges.append(ec)
        else:
            new_edges.append(e)

    orig_set = set(rec.original_node_ids)
    for e in rec.original_edges:
        if e.from_node in orig_set and e.to_node in orig_set:
            new_edges.append(copy.deepcopy(e))
    dag.edges = new_edges
    dag.fusion_records = [r for r in dag.fusion_records if r.fused_node_id != fused_node_id]
    dag.rebuild_edges()
    dag.refresh_metrics()
    return restored


def compile_dag(
    dag: DAG,
    histories: Mapping[str, Sequence[ExecutionRecord]],
    opts: CompileOptions | None = None,
) -> CompileReport:
    """Compile all eligible nodes in topological order and optionally fuse chains."""
    dag.validate()
    o = opts or CompileOptions()
    if o.envelope is None and dag.envelope is not None:
        o = copy.copy(o)
        o.envelope = dag.envelope

    rep = CompileReport(dag_id=dag.id)
    for n in dag.topological_order():
        nr = compile_node(n, histories.get(n.id, ()), o)
        rep.node_results.append(nr)
        if nr.promoted:
            rep.promoted_count += 1

    if o.fuse:
        frep = fuse_dag(
            dag,
            FuseOptions(
                envelope=o.envelope,
                strict=o.strict,
                z3_timeout_ms=o.z3_timeout_ms,
                clock=o.clock,
            ),
        )
        rep.fusion = frep
        rep.fused_count = len(frep.fused)

    dag.rebuild_edges()
    dag.refresh_metrics()
    return rep


# ---------------------------------------------------------------------------
# Simplex Runtime Supervisor & Automatic Deoptimization
# ---------------------------------------------------------------------------


@dataclass
class NodeInput:
    user_text: str = ""
    system_prompt: str = ""
    params: dict[str, Any] = field(default_factory=dict)


@dataclass
class NodeOutput:
    text: str = ""
    tool_calls: list[dict[str, Any]] = field(default_factory=list)
    tokens_in: int = 0
    tokens_out: int = 0
    cost_usd: float = 0.0
    waiting: bool = False


FallbackRunner = Callable[[Node, NodeInput], NodeOutput]


@dataclass
class SupervisorConfig:
    shadow_every: int = DEFAULT_SHADOW_EVERY
    window: int = DEFAULT_WINDOW
    structured_bar: float = STRUCTURED_BAR
    prose_bar: float = PROSE_BAR
    est_tokens_per_call: int = 1200
    est_frontier_price_per_mtok: float = DEFAULT_FRONTIER_PRICE_PER_MTOK
    fallback_runner: FallbackRunner | None = None
    envelope: Envelope | None = None
    z3_timeout_ms: int = DEFAULT_Z3_TIMEOUT_MS
    clock: Callable[[], datetime.datetime] | None = None


@dataclass
class DeoptimizationEvent:
    at: str
    node_id: str
    from_tier: str
    to_tier: str
    reason: str
    unfolded_ids: list[str] = field(default_factory=list)


@dataclass
class ExecResult:
    node_id: str
    executed_tier: str
    output: NodeOutput = field(default_factory=NodeOutput)
    used_fallback: bool = False
    pass_through: bool = False
    shadow_checked: bool = False
    shadow_passed: bool = False
    deoptimized: bool = False
    deopt_event: DeoptimizationEvent | None = None
    savings_usd: float = 0.0


@dataclass
class DAGRunResult:
    dag_id: str
    status: str = "succeeded"
    node_results: list[ExecResult] = field(default_factory=list)
    waiting_node_ids: list[str] = field(default_factory=list)
    deoptimizations: list[DeoptimizationEvent] = field(default_factory=list)
    total_savings_usd: float = 0.0


class Supervisor:
    """Thread-safe Simplex supervisor for DAG execution and auto-deoptimization."""

    def __init__(self, cfg: SupervisorConfig | None = None) -> None:
        self.cfg = cfg or SupervisorConfig()
        self._lock = threading.Lock()
        self._events: list[DeoptimizationEvent] = []

    def events(self) -> list[DeoptimizationEvent]:
        with self._lock:
            return list(self._events)

    def execute_node(self, dag: DAG, node_id: str, node_input: NodeInput) -> ExecResult:
        with self._lock:
            node = dag.node(node_id)
            if node is None:
                raise ValueError(f"node {node_id!r} not found in dag {dag.id!r}")
            tier = node.tier
            kind = node.kind
            output_kind = node.output_kind
            output_schema = copy.deepcopy(node.output_schema)
            script_copy = copy.deepcopy(node.script)
            node_snap = copy.deepcopy(node)
            parent_env = self.cfg.envelope or dag.envelope

        res = ExecResult(node_id=node_id, executed_tier=tier)
        if kind == KIND_HUMAN or tier == TIER_HUMAN:
            res.output = NodeOutput(waiting=True)
            return res

        eff_input = NodeInput(
            user_text=node_input.user_text,
            system_prompt=node_input.system_prompt or node_snap.prompt,
            params=dict(node_input.params),
        )

        if parent_env is not None and node_snap.envelope is not None:
            strict = resolve_strict(None, parent_env)
            sub = envelope_subsumes(
                parent_env, node_snap.envelope, timeout_ms=self.cfg.z3_timeout_ms, strict=strict
            )
            if sub.timed_out or not sub.holds:
                raise PermissionError(
                    f"runtime envelope violation on node {node_id!r} (fail closed)"
                )

        if not is_compiled_script_tier(tier):
            if self.cfg.fallback_runner is None:
                raise RuntimeError(f"node {node_id!r} at tier {tier} requires fallback_runner")
            out = self.cfg.fallback_runner(node_snap, eff_input)
            res.output = out
            with self._lock:
                cur = dag.node(node_id)
                if cur is not None:
                    cur.stats.hits += 1
                    if tier == TIER_LOCAL_LLM:
                        toks = (out.tokens_in + out.tokens_out) or self.cfg.est_tokens_per_call
                        saved = _round6(
                            (toks / 1_000_000.0)
                            * max(
                                0.0,
                                self.cfg.est_frontier_price_per_mtok - DEFAULT_LOCAL_PRICE_PER_MTOK,
                            )
                        )
                        cur.stats.savings_usd = _round6(cur.stats.savings_usd + saved)
                        res.savings_usd = saved
                    dag.refresh_metrics()
            return res

        script_err: Exception | None = None
        pass_through = False
        script_out = NodeOutput()
        try:
            if script_copy is None:
                raise ValueError("missing compiled script")
            text, tcs, pass_through = execute_pure_script(
                script_copy,
                user_text=eff_input.user_text,
                params=eff_input.params if (eff_input.params and not eff_input.user_text) else None,
                output_schema=output_schema,
            )
            script_out = NodeOutput(text=text, tool_calls=tcs)
        except Exception as exc:
            script_err = exc

        if pass_through:
            if self.cfg.fallback_runner is None:
                raise RuntimeError(f"node {node_id!r} lookup pass-through requires fallback_runner")
            out = self.cfg.fallback_runner(node_snap, eff_input)
            res.pass_through = True
            res.used_fallback = True
            res.executed_tier = higher_rung_tier(tier)
            res.output = out
            return res

        if script_err is not None:
            res.used_fallback = True
            if self.cfg.fallback_runner is None:
                ev = self._record_verdict(
                    dag, node_id, output_kind, False, True, f"script failure: {script_err}"
                )
                if ev is not None:
                    res.deoptimized = True
                    res.deopt_event = ev
                raise script_err
            fb_out = self.cfg.fallback_runner(node_snap, eff_input)
            ev = self._record_verdict(
                dag, node_id, output_kind, False, True, f"script failure: {script_err}"
            )
            if ev is not None:
                res.deoptimized = True
                res.deopt_event = ev
            res.output = fb_out
            return res

        should_shadow = False
        with self._lock:
            cur = dag.node(node_id)
            if cur is not None:
                cur.stats.hits += 1
                toks = self.cfg.est_tokens_per_call
                saved = _round6((toks / 1_000_000.0) * self.cfg.est_frontier_price_per_mtok)
                cur.stats.tokens_saved += toks
                cur.stats.savings_usd = _round6(cur.stats.savings_usd + saved)
                res.savings_usd = saved
                should_shadow = self.cfg.fallback_runner is not None and (
                    cur.stats.hits == 1 or cur.stats.hits % self.cfg.shadow_every == 0
                )
                dag.refresh_metrics()

        res.output = script_out
        if should_shadow and self.cfg.fallback_runner is not None:
            res.shadow_checked = True
            try:
                orig_out = self.cfg.fallback_runner(node_snap, eff_input)
            except Exception:
                return res
            cmp_kind = output_kind or answer_kind(orig_out.text, orig_out.tool_calls)
            passed = compare_answers(
                cmp_kind, orig_out.text, script_out.text, orig_out.tool_calls, script_out.tool_calls
            ).passed
            res.shadow_passed = passed
            reason = "" if passed else f"shadow drift detected on node {node_id!r} at tier {tier}"
            ev = self._record_verdict(dag, node_id, cmp_kind, passed, False, reason)
            if ev is not None:
                res.deoptimized = True
                res.deopt_event = ev

        return res

    def deoptimize_node(self, dag: DAG, node_id: str, reason: str) -> DeoptimizationEvent:
        with self._lock:
            cur = dag.node(node_id)
            if cur is None:
                raise ValueError(f"node {node_id!r} not found")
            ev = self._deoptimize_locked(dag, cur, reason)
            self._events.append(ev)
            return ev

    def _record_verdict(
        self,
        dag: DAG,
        node_id: str,
        output_kind: str,
        passed: bool,
        is_fallback: bool,
        miss_reason: str,
    ) -> DeoptimizationEvent | None:
        with self._lock:
            cur = dag.node(node_id)
            if cur is None:
                return None
            if is_fallback:
                cur.stats.fallbacks += 1
                cur.stats.misses += 1
            else:
                cur.stats.shadow_checks += 1
                if passed:
                    cur.stats.shadow_passes += 1
                else:
                    cur.stats.shadow_misses += 1
                    cur.stats.misses += 1

            cur.stats.recent_verdicts.append(passed)
            if len(cur.stats.recent_verdicts) > self.cfg.window:
                cur.stats.recent_verdicts = cur.stats.recent_verdicts[-self.cfg.window :]

            bar = (
                self.cfg.structured_bar
                if (not output_kind or output_kind == OUTPUT_STRUCTURED)
                else self.cfg.prose_bar
            )
            allowed = int(math.floor((1.0 - bar) * self.cfg.window + 1e-9))
            misses = sum(1 for v in cur.stats.recent_verdicts if not v)
            if misses <= allowed:
                dag.refresh_metrics()
                return None

            reason = (
                f"{miss_reason} ({misses} miss(es) in last {len(cur.stats.recent_verdicts)} "
                f"checks; bar {bar * 100:.0f}% allows {allowed})"
            )
            ev = self._deoptimize_locked(dag, cur, reason)
            self._events.append(ev)
            return ev

    def _deoptimize_locked(self, dag: DAG, node: Node, reason: str) -> DeoptimizationEvent:
        now = _now_rfc3339(self.cfg.clock)
        from_tier = node.tier

        if node.fused and node.fusion is not None:
            fused_id = node.id
            restored = unfold_node(dag, fused_id)
            ids = [rn.id for rn in restored]
            for rn in restored:
                rn.tier_history.append(
                    TierTransition(
                        at=now,
                        direction="unfold",
                        from_tier=TIER_FUSED_SCRIPT,
                        to_tier=rn.tier,
                        reason=reason,
                    )
                )
                rn.sync_derived()
            dag.refresh_metrics()
            return DeoptimizationEvent(
                at=now,
                node_id=fused_id,
                from_tier=TIER_FUSED_SCRIPT,
                to_tier=restored[0].tier,
                unfolded_ids=ids,
                reason=reason,
            )

        to_tier = higher_rung_tier(from_tier)
        to_model = node.original_model
        prev_script: CompiledScript | None = None
        for tr in reversed(node.tier_history):
            if tr.direction == "promote" and tr.to_tier == from_tier:
                to_tier = tr.from_tier
                if tr.from_model:
                    to_model = tr.from_model
                prev_script = tr.prev_script
                break

        node.tier = to_tier
        if not is_compiled_script_tier(to_tier):
            node.script = None
            if to_model:
                node.model = to_model
        else:
            node.script = prev_script
        node.stats.recent_verdicts = []
        node.tier_history.append(
            TierTransition(
                at=now,
                direction="demote",
                from_tier=from_tier,
                to_tier=to_tier,
                to_model=node.model,
                reason=reason,
            )
        )
        node.sync_derived()
        dag.refresh_metrics()
        return DeoptimizationEvent(
            at=now,
            node_id=node.id,
            from_tier=from_tier,
            to_tier=to_tier,
            reason=reason,
        )

    def execute_dag(
        self, dag: DAG, initial_inputs: Mapping[str, NodeInput] | None = None
    ) -> DAGRunResult:
        dag.validate()
        order = dag.topological_order()
        inputs = dict(initial_inputs or {})
        run_res = DAGRunResult(dag_id=dag.id, status="succeeded")
        outputs: dict[str, NodeOutput] = {}
        blocked: set[str] = set()

        for n in order:
            if any(dep in blocked for dep in n.depends_on):
                blocked.add(n.id)
                continue
            inp = inputs.get(n.id, NodeInput())
            if not inp.user_text and not inp.params and n.depends_on:
                up = outputs.get(n.depends_on[0])
                if up is not None:
                    inp = NodeInput(
                        user_text=up.text,
                        system_prompt=inp.system_prompt or n.prompt,
                        params=dict(inp.params),
                    )
            elif not inp.system_prompt:
                inp = NodeInput(
                    user_text=inp.user_text,
                    system_prompt=n.prompt,
                    params=dict(inp.params),
                )
            try:
                er = self.execute_node(dag, n.id, inp)
            except Exception:
                run_res.status = "failed"
                blocked.add(n.id)
                raise
            run_res.node_results.append(er)
            run_res.total_savings_usd = _round6(run_res.total_savings_usd + er.savings_usd)
            if er.deopt_event is not None:
                run_res.deoptimizations.append(er.deopt_event)
            if er.output.waiting:
                if run_res.status == "succeeded":
                    run_res.status = "waiting"
                run_res.waiting_node_ids.append(n.id)
                blocked.add(n.id)
                continue
            outputs[n.id] = er.output

        return run_res


__all__ = [
    "ALLOWED_STDLIB",
    "AnswerMatch",
    "CompileOptions",
    "CompileReport",
    "CompiledScript",
    "DAG",
    "DAGMetrics",
    "DAGRunResult",
    "DeoptimizationEvent",
    "Edge",
    "ExecResult",
    "ExecutionRecord",
    "FORM_PARAM_SCRIPT",
    "FORM_PLAIN_SCRIPT",
    "FuseOptions",
    "FusionRecord",
    "FusionRejection",
    "FusionReport",
    "KIND_HUMAN",
    "KIND_LLM",
    "KIND_PATHWAY",
    "KIND_SCRIPT",
    "LookupKey",
    "Node",
    "NodeCompileResult",
    "NodeInput",
    "NodeOutput",
    "NodeStats",
    "OUTPUT_PROSE",
    "OUTPUT_STRUCTURED",
    "ParamSpec",
    "Port",
    "SCHEMA_VERSION",
    "SetScore",
    "Supervisor",
    "SupervisorConfig",
    "TIER_CPU_ARC",
    "TIER_FRONTIER",
    "TIER_FUSED_SCRIPT",
    "TIER_HUMAN",
    "TIER_LOCAL_LLM",
    "TIER_PLAIN_SCRIPT",
    "TierTransition",
    "answer_kind",
    "build_fused_python_script",
    "build_lookup_key",
    "build_variant",
    "check_script_purity",
    "compare_answers",
    "compile_dag",
    "compile_node",
    "execute_pure_script",
    "fuse_dag",
    "higher_rung_tier",
    "is_compiled_script_tier",
    "lookup_similarity",
    "parse_dag_json",
    "parse_dag_yaml",
    "script_sha256",
    "shared_prompt_tokens",
    "tier_badge",
    "tier_rank",
    "unfold_node",
    "verify_script_digest",
]
