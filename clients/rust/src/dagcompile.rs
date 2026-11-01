//! Unified self-compiling DAG engine (ADR-0037): `dag.v1` schema parser,
//! validator, 5-tier JIT ladder, cycle detector, Z3 envelope ceiling hook,
//! reversible Tier 4 fusion/unfold, and Simplex runtime supervisor.
//!
//! Matches Go's `clients/go/internal/dagcompile` and the ADR-0037 `dag.v1`
//! wire contract shared with Interactive DAG Studio.

use crate::models::{resolve_strict, Envelope, Permission};
use crate::subsumption::envelope_subsumes;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::{BTreeMap, BTreeSet, HashMap, HashSet};

/// Wire schema version shared with Interactive DAG Studio.
pub const SCHEMA_VERSION: &str = "dag.v1";

/// Default Simplex shadow check cadence (1st call and every N-th call).
pub const DEFAULT_SHADOW_EVERY: usize = 20;
/// Default sliding window of recent shadow/fallback verdicts.
pub const DEFAULT_WINDOW: usize = 10;
/// Required pass rate for structured outputs (100%, zero misses allowed).
pub const DEFAULT_STRUCTURED_BAR: f64 = 1.0;
/// Required pass rate for prose outputs (90%, at most 1 miss in 10).
pub const DEFAULT_PROSE_BAR: f64 = 0.9;
/// Default Z3 timeout for envelope ceiling proofs in milliseconds.
pub const DEFAULT_Z3_TIMEOUT_MS: u32 = 5000;
/// Default estimated tokens saved per $0 compiled hit.
pub const DEFAULT_EST_TOKENS_PER_CALL: i64 = 1200;
/// Default frontier price in USD per 1M tokens.
pub const DEFAULT_FRONTIER_PRICE_PER_MTOK: f64 = 3.0;
/// Default local LLM price in USD per 1M tokens.
pub const DEFAULT_LOCAL_PRICE_PER_MTOK: f64 = 0.2;

/// Functional role of a DAG node.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum NodeKind {
    Llm,
    Script,
    Pathway,
    Human,
}

impl Default for NodeKind {
    fn default() -> Self {
        NodeKind::Llm
    }
}

/// Position of a node on the unified 5-tier JIT compilation ladder, plus
/// `Human` for non-compilable human approval gates.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum CompileTier {
    Frontier,
    LocalLlm,
    CpuArc,
    PlainScript,
    FusedScript,
    Human,
}

impl Default for CompileTier {
    fn default() -> Self {
        CompileTier::Frontier
    }
}

impl CompileTier {
    /// Wire name in `dag.v1` JSON.
    pub fn as_str(self) -> &'static str {
        match self {
            CompileTier::Frontier => "frontier",
            CompileTier::LocalLlm => "local_llm",
            CompileTier::CpuArc => "cpu_arc",
            CompileTier::PlainScript => "plain_script",
            CompileTier::FusedScript => "fused_script",
            CompileTier::Human => "human",
        }
    }

    /// Numeric rank on the 5-tier ladder (0 = frontier .. 4 = fused_script, -1 = human).
    pub fn tier_rank(self) -> i32 {
        match self {
            CompileTier::Frontier => 0,
            CompileTier::LocalLlm => 1,
            CompileTier::CpuArc => 2,
            CompileTier::PlainScript => 3,
            CompileTier::FusedScript => 4,
            CompileTier::Human => -1,
        }
    }

    /// Concise studio badge label matching ADR-0037.
    pub fn tier_badge(self) -> &'static str {
        match self {
            CompileTier::Frontier => "L0:Frontier",
            CompileTier::LocalLlm => "L1:LocalLLM",
            CompileTier::CpuArc => "L2:CPU-ARC",
            CompileTier::PlainScript => "L3:Script",
            CompileTier::FusedScript => "L4:Fused",
            CompileTier::Human => "Human",
        }
    }

    /// True if this tier executes locally as a $0 compiled script.
    pub fn is_compiled_script_tier(self) -> bool {
        matches!(
            self,
            CompileTier::CpuArc | CompileTier::PlainScript | CompileTier::FusedScript
        )
    }

    /// Next higher rung up the ladder for Simplex deoptimization.
    pub fn higher_rung(self) -> CompileTier {
        match self {
            CompileTier::FusedScript => CompileTier::PlainScript,
            CompileTier::PlainScript => CompileTier::CpuArc,
            CompileTier::CpuArc => CompileTier::LocalLlm,
            CompileTier::LocalLlm => CompileTier::Frontier,
            CompileTier::Frontier => CompileTier::Frontier,
            CompileTier::Human => CompileTier::Human,
        }
    }
}

/// One typed input or output port of a DAG node.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct Port {
    pub name: String,
    #[serde(default, rename = "type", skip_serializing_if = "String::is_empty")]
    pub port_type: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub path: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub schema: Option<BTreeMap<String, Value>>,
}

/// One extracted parameter specification on a Tier 2 CPU-ARC script.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct ParamSpec {
    pub name: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub source: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub pattern: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub json_path: String,
    #[serde(default)]
    pub required: bool,
}

/// Lookup key metadata for Tier 2 CPU-ARC matching.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct LookupKey {
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub template: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub keywords: Vec<String>,
    #[serde(default, skip_serializing_if = "is_zero_f64")]
    pub threshold: f64,
}

fn is_zero_f64(v: &f64) -> bool {
    *v == 0.0
}

/// Verified CPU-ARC, plain, or fused script attached to a DAG node.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct CompiledScript {
    #[serde(default)]
    pub form: String,
    #[serde(default)]
    pub sha256: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub source: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub params: Vec<ParamSpec>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub schema: Option<BTreeMap<String, Value>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub lookup: Option<LookupKey>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub program: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub run_command: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub builder_profile: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub builder_model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub extractor_profile: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub extractor_model: String,
}

/// Runtime hit/miss counts, Simplex shadow checks, and accumulated savings.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct NodeStats {
    #[serde(default)]
    pub hits: usize,
    #[serde(default)]
    pub misses: usize,
    #[serde(default)]
    pub shadow_checks: usize,
    #[serde(default)]
    pub shadow_passes: usize,
    #[serde(default)]
    pub shadow_misses: usize,
    #[serde(default)]
    pub fallbacks: usize,
    #[serde(default)]
    pub tokens_saved: i64,
    #[serde(default)]
    pub savings_usd: f64,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub recent_verdicts: Vec<bool>,
}

/// One compilation, fusion, or Simplex deoptimization event on a node.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct TierTransition {
    pub at: String,
    /// One of `"promote"`, `"fuse"`, `"demote"`, `"unfold"`.
    pub direction: String,
    pub from_tier: CompileTier,
    pub to_tier: CompileTier,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub from_model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub to_model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub reason: String,
    #[serde(skip)]
    pub prev_script: Option<CompiledScript>,
}

/// Reversible record enabling `unfold_node` to restore a Tier 4 fused node
/// back into its constituent nodes and edges.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct FusionRecord {
    pub fused_node_id: String,
    #[serde(default)]
    pub original_node_ids: Vec<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub original_nodes: Vec<DagNode>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub original_edges: Vec<DagEdge>,
    #[serde(default)]
    pub envelope_proof: String,
    #[serde(default)]
    pub fused_at: String,
}

/// One executable step in the unified `dag.v1` model.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct DagNode {
    pub id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub label: String,
    #[serde(default)]
    pub kind: NodeKind,
    #[serde(default)]
    pub tier: CompileTier,
    #[serde(default)]
    pub tier_rank: i32,
    #[serde(default)]
    pub tier_badge: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub original_tier: Option<CompileTier>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub original_model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub prompt: String,
    /// `"structured"` or `"prose"`.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub output_kind: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub output_schema: Option<BTreeMap<String, Value>>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub inputs: Vec<Port>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub outputs: Vec<Port>,
    #[serde(default)]
    pub depends_on: Vec<String>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub envelope_id: String,
    #[serde(skip)]
    pub envelope: Option<Envelope>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub script: Option<CompiledScript>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub pathway_id: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub tools: Vec<String>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub redo_target: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub question: String,
    #[serde(default)]
    pub fused: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub fusion: Option<Box<FusionRecord>>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub tier_history: Vec<TierTransition>,
    #[serde(default)]
    pub stats: NodeStats,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub metadata: Option<BTreeMap<String, Value>>,
}

impl PartialEq for DagNode {
    fn eq(&self, other: &Self) -> bool {
        self.id == other.id
            && self.label == other.label
            && self.kind == other.kind
            && self.tier == other.tier
            && self.tier_rank == other.tier_rank
            && self.tier_badge == other.tier_badge
            && self.original_tier == other.original_tier
            && self.model == other.model
            && self.original_model == other.original_model
            && self.prompt == other.prompt
            && self.output_kind == other.output_kind
            && self.output_schema == other.output_schema
            && self.inputs == other.inputs
            && self.outputs == other.outputs
            && self.depends_on == other.depends_on
            && self.envelope_id == other.envelope_id
            && self.script == other.script
            && self.pathway_id == other.pathway_id
            && self.tools == other.tools
            && self.redo_target == other.redo_target
            && self.question == other.question
            && self.fused == other.fused
            && self.fusion == other.fusion
            && self.tier_history == other.tier_history
            && self.stats == other.stats
            && self.metadata == other.metadata
    }
}

impl DagNode {
    /// Refreshes derived studio fields (`tier_rank`, `tier_badge`,
    /// `original_tier`, `original_model`, `fused`).
    pub fn sync_derived(&mut self) {
        if self.original_tier.is_none() {
            self.original_tier = Some(self.tier);
        }
        if self.original_model.is_empty() && !self.model.is_empty() {
            self.original_model = self.model.clone();
        }
        self.tier_rank = self.tier.tier_rank();
        self.tier_badge = self.tier.tier_badge().to_string();
        self.fused = self.tier == CompileTier::FusedScript || self.fusion.is_some();
    }
}

/// Directed data or control edge between two DAG nodes.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct DagEdge {
    #[serde(default)]
    pub id: String,
    pub from: String,
    pub to: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub label: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub artifact: String,
    #[serde(default, rename = "type", skip_serializing_if = "String::is_empty")]
    pub edge_type: String,
}

/// Summary metrics for a `dag.v1` graph.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct DagMetrics {
    #[serde(default)]
    pub total_nodes: usize,
    #[serde(default)]
    pub tier_counts: BTreeMap<String, usize>,
    #[serde(default)]
    pub fused_node_count: usize,
    #[serde(default)]
    pub total_hits: usize,
    #[serde(default)]
    pub total_misses: usize,
    #[serde(default)]
    pub total_shadow_checks: usize,
    #[serde(default)]
    pub total_tokens_saved: i64,
    #[serde(default)]
    pub total_savings_usd: f64,
    #[serde(default)]
    pub compilation_ratio: f64,
}

/// Unified `dag.v1` graph representation for jobs, pathways, and door calls.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Dag {
    #[serde(default = "default_schema_version")]
    pub schema_version: String,
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub source: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub envelope_id: String,
    #[serde(skip)]
    pub envelope: Option<Envelope>,
    #[serde(default)]
    pub nodes: Vec<DagNode>,
    #[serde(default)]
    pub edges: Vec<DagEdge>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub fusion_records: Vec<FusionRecord>,
    #[serde(default)]
    pub metrics: DagMetrics,
}

fn default_schema_version() -> String {
    SCHEMA_VERSION.to_string()
}

fn round6(x: f64) -> f64 {
    (x * 1e6).round() / 1e6
}

fn round3(x: f64) -> f64 {
    (x * 1e3).round() / 1e3
}

fn infer_edge_label(src: Option<&DagNode>, dst: Option<&DagNode>) -> (String, String, String) {
    if let (Some(src), Some(dst)) = (src, dst) {
        for o in &src.outputs {
            for inp in &dst.inputs {
                if (!o.path.is_empty() && o.path == inp.path)
                    || (!o.name.is_empty() && o.name == inp.name)
                {
                    let lbl = if o.path.is_empty() {
                        o.name.clone()
                    } else {
                        o.path.clone()
                    };
                    let typ = if o.port_type.is_empty() {
                        inp.port_type.clone()
                    } else {
                        o.port_type.clone()
                    };
                    return (lbl, o.path.clone(), typ);
                }
            }
        }
        if let Some(o) = src.outputs.first() {
            let lbl = if o.path.is_empty() {
                o.name.clone()
            } else {
                o.path.clone()
            };
            return (lbl, o.path.clone(), o.port_type.clone());
        }
    }
    ("depends_on".to_string(), String::new(), "control".to_string())
}

impl Dag {
    /// Initializes an empty `dag.v1` graph.
    pub fn new(id: impl Into<String>, name: impl Into<String>, source: impl Into<String>) -> Self {
        Dag {
            schema_version: SCHEMA_VERSION.to_string(),
            id: id.into(),
            name: name.into(),
            source: source.into(),
            ..Default::default()
        }
    }

    /// Parses and validates a `dag.v1` JSON payload.
    pub fn parse_json(raw: &str) -> Result<Self, String> {
        let mut dag: Dag =
            serde_json::from_str(raw).map_err(|e| format!("invalid dag json: {e}"))?;
        if dag.schema_version.is_empty() {
            dag.schema_version = SCHEMA_VERSION.to_string();
        } else if dag.schema_version != SCHEMA_VERSION {
            return Err(format!(
                "unsupported dag schema_version {:?} (expected {:?})",
                dag.schema_version, SCHEMA_VERSION
            ));
        }
        for n in &mut dag.nodes {
            n.sync_derived();
        }
        // Validate edges/ids before rebuilding edges so dangling edges fail closed.
        dag.validate()?;
        dag.rebuild_edges();
        dag.refresh_metrics();
        Ok(dag)
    }

    /// Exports the validated `dag.v1` JSON document with refreshed edges and metrics.
    pub fn export_json(&mut self) -> Result<String, String> {
        self.validate()?;
        self.rebuild_edges();
        self.refresh_metrics();
        serde_json::to_string_pretty(self).map_err(|e| format!("dag json encode failed: {e}"))
    }

    /// Looks up a node by ID.
    pub fn node(&self, id: &str) -> Option<&DagNode> {
        self.nodes.iter().find(|n| n.id == id)
    }

    /// Looks up a mutable node by ID.
    pub fn node_mut(&mut self, id: &str) -> Option<&mut DagNode> {
        self.nodes.iter_mut().find(|n| n.id == id)
    }

    /// Appends a node, inheriting `envelope_id` if unset and syncing derived fields.
    pub fn add_node(&mut self, mut node: DagNode) {
        if node.envelope_id.is_empty() && !self.envelope_id.is_empty() {
            node.envelope_id = self.envelope_id.clone();
        }
        node.sync_derived();
        self.nodes.push(node);
    }

    /// Adds a directed edge and ensures `to.depends_on` includes `from`.
    pub fn add_edge(&mut self, mut edge: DagEdge) {
        if edge.id.is_empty() {
            edge.id = format!("{}->{}", edge.from, edge.to);
        }
        if edge.label.is_empty() && !edge.artifact.is_empty() {
            edge.label = edge.artifact.clone();
        }
        let from = edge.from.clone();
        let to = edge.to.clone();
        self.edges.push(edge);
        if let Some(dst) = self.node_mut(&to) {
            if !dst.depends_on.iter().any(|d| d == &from) {
                dst.depends_on.push(from);
            }
        }
    }

    /// Rebuilds `edges` from every node's `depends_on`, preserving existing labels.
    pub fn rebuild_edges(&mut self) {
        let mut existing: HashMap<(String, String), DagEdge> = HashMap::new();
        for e in &self.edges {
            existing.insert((e.from.clone(), e.to.clone()), e.clone());
        }
        let mut out = Vec::new();
        let mut seen: HashSet<(String, String)> = HashSet::new();
        for n in &self.nodes {
            for dep in &n.depends_on {
                let key = (dep.clone(), n.id.clone());
                if !seen.insert(key.clone()) {
                    continue;
                }
                if let Some(mut e) = existing.get(&key).cloned() {
                    if e.id.is_empty() {
                        e.id = format!("{}->{}", e.from, e.to);
                    }
                    out.push(e);
                    continue;
                }
                let (label, artifact, edge_type) = infer_edge_label(self.node(dep), Some(n));
                out.push(DagEdge {
                    id: format!("{dep}->{}", n.id),
                    from: dep.clone(),
                    to: n.id.clone(),
                    label,
                    artifact,
                    edge_type,
                });
            }
        }
        self.edges = out;
    }

    /// Validates unique non-empty node IDs, valid dependencies/edges, and acyclicity.
    pub fn validate(&self) -> Result<(), String> {
        let mut seen: HashSet<&str> = HashSet::new();
        for n in &self.nodes {
            if n.id.trim().is_empty() {
                return Err("dag node has empty id".to_string());
            }
            if !seen.insert(n.id.as_str()) {
                return Err(format!("duplicate dag node id {:?}", n.id));
            }
        }
        for n in &self.nodes {
            for dep in &n.depends_on {
                if !seen.contains(dep.as_str()) {
                    return Err(format!("node {:?} depends on unknown node {:?}", n.id, dep));
                }
            }
        }
        for e in &self.edges {
            if !seen.contains(e.from.as_str()) || !seen.contains(e.to.as_str()) {
                return Err(format!(
                    "edge {:?} references unknown node ({:?} -> {:?})",
                    e.id, e.from, e.to
                ));
            }
        }
        self.topological_order()?;
        Ok(())
    }

    /// Deterministic topological sort (Kahn's algorithm) by node insertion order.
    /// Returns an error naming stuck nodes if a cycle exists.
    pub fn topological_order(&self) -> Result<Vec<String>, String> {
        let mut in_deg: HashMap<&str, usize> = HashMap::with_capacity(self.nodes.len());
        let mut adj: HashMap<&str, Vec<&str>> = HashMap::with_capacity(self.nodes.len());
        let mut order_idx: HashMap<&str, usize> = HashMap::with_capacity(self.nodes.len());

        for (idx, n) in self.nodes.iter().enumerate() {
            in_deg.insert(n.id.as_str(), 0);
            order_idx.insert(n.id.as_str(), idx);
        }
        for n in &self.nodes {
            let mut seen_dep: HashSet<&str> = HashSet::new();
            for dep in &n.depends_on {
                if !seen_dep.insert(dep.as_str()) {
                    continue;
                }
                if !in_deg.contains_key(dep.as_str()) {
                    return Err(format!("node {:?} depends on unknown node {:?}", n.id, dep));
                }
                adj.entry(dep.as_str()).or_default().push(n.id.as_str());
                *in_deg.get_mut(n.id.as_str()).unwrap() += 1;
            }
        }

        let mut ready: Vec<&str> = self
            .nodes
            .iter()
            .filter(|n| in_deg[n.id.as_str()] == 0)
            .map(|n| n.id.as_str())
            .collect();
        let mut result: Vec<String> = Vec::with_capacity(self.nodes.len());

        while !ready.is_empty() {
            ready.sort_by_key(|id| order_idx[*id]);
            let cur = ready.remove(0);
            result.push(cur.to_string());
            if let Some(nexts) = adj.get(cur) {
                for &nxt in nexts {
                    let deg = in_deg.get_mut(nxt).unwrap();
                    *deg -= 1;
                    if *deg == 0 {
                        ready.push(nxt);
                    }
                }
            }
        }

        if result.len() != self.nodes.len() {
            let stuck: Vec<&str> = self
                .nodes
                .iter()
                .filter(|n| in_deg[n.id.as_str()] > 0)
                .map(|n| n.id.as_str())
                .collect();
            return Err(format!("dag contains a cycle among: {}", stuck.join(", ")));
        }
        Ok(result)
    }

    /// Recalculates `DagMetrics` and derived node fields.
    pub fn refresh_metrics(&mut self) {
        if self.schema_version.is_empty() {
            self.schema_version = SCHEMA_VERSION.to_string();
        }
        if self.envelope_id.is_empty() {
            if let Some(env) = &self.envelope {
                self.envelope_id = env.id.clone();
            }
        }
        let mut m = DagMetrics {
            total_nodes: self.nodes.len(),
            ..Default::default()
        };
        let mut compilable = 0usize;
        let mut compiled = 0usize;
        for n in &mut self.nodes {
            if n.envelope_id.is_empty() && !self.envelope_id.is_empty() {
                n.envelope_id = self.envelope_id.clone();
            }
            n.sync_derived();
            *m.tier_counts
                .entry(n.tier.as_str().to_string())
                .or_insert(0) += 1;
            if n.fused {
                m.fused_node_count += 1;
            }
            if n.tier != CompileTier::Human {
                compilable += 1;
                if n.tier.is_compiled_script_tier() || n.tier == CompileTier::LocalLlm {
                    compiled += 1;
                }
            }
            m.total_hits += n.stats.hits;
            m.total_misses += n.stats.misses;
            m.total_shadow_checks += n.stats.shadow_checks;
            m.total_tokens_saved += n.stats.tokens_saved;
            m.total_savings_usd += n.stats.savings_usd;
        }
        m.total_savings_usd = round6(m.total_savings_usd);
        if compilable > 0 {
            m.compilation_ratio = round3(compiled as f64 / compilable as f64);
        }
        self.metrics = m;
    }

    /// Renders the DAG in Graphviz DOT format matching ADR-0037.
    pub fn export_dot(&mut self) -> String {
        self.rebuild_edges();
        self.refresh_metrics();
        let name = if !self.name.is_empty() {
            self.name.as_str()
        } else if !self.id.is_empty() {
            self.id.as_str()
        } else {
            "daisugi_dag"
        };
        let mut out = String::new();
        out.push_str(&format!("digraph {:?} {{\n", name));
        out.push_str("  rankdir=LR;\n");
        out.push_str("  node [shape=box, style=\"rounded,filled\", fontname=\"monospace\"];\n");
        for n in &self.nodes {
            let lbl = if n.label.is_empty() {
                n.id.as_str()
            } else {
                n.label.as_str()
            };
            let mut detail = format!("{lbl}\\n[{}]", n.tier_badge);
            if n.stats.savings_usd > 0.0 {
                detail.push_str(&format!(
                    "\\nsaved ${:.4} ({} tok)",
                    n.stats.savings_usd, n.stats.tokens_saved
                ));
            }
            if n.fused {
                if let Some(f) = &n.fusion {
                    detail.push_str(&format!("\\nfused({})", f.original_node_ids.join("+")));
                }
            }
            out.push_str(&format!(
                "  {:?} [label={:?}, fillcolor={:?}];\n",
                n.id,
                detail,
                tier_color(n.tier)
            ));
        }
        for e in &self.edges {
            if !e.label.is_empty() {
                out.push_str(&format!(
                    "  {:?} -> {:?} [label={:?}];\n",
                    e.from, e.to, e.label
                ));
            } else {
                out.push_str(&format!("  {:?} -> {:?};\n", e.from, e.to));
            }
        }
        out.push_str("}\n");
        out
    }
}

fn tier_color(t: CompileTier) -> &'static str {
    match t {
        CompileTier::Frontier => "#fde2e4",
        CompileTier::LocalLlm => "#fff1d0",
        CompileTier::CpuArc => "#d8f3dc",
        CompileTier::PlainScript => "#b7e4c7",
        CompileTier::FusedScript => "#95d5b2",
        CompileTier::Human => "#cfe2ff",
    }
}

// ---------------------------------------------------------------------------
// Z3 envelope ceiling verification hook (fail-closed)
// ---------------------------------------------------------------------------

/// Result of a Z3 ceiling subsumption check.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CeilingProof {
    pub proof_tag: String,
}

/// Proves via in-process Z3 (`crate::subsumption::envelope_subsumes`) that
/// `inner` stays strictly inside `outer` (`outer |= inner`).
///
/// Fails closed if `outer` is missing, if Z3 returns `unknown` (timeout),
/// if Z3 returns an error, or if `holds` is false.
pub fn check_envelope_ceiling(
    outer: Option<&Envelope>,
    inner: &Envelope,
    strict: Option<bool>,
    timeout_ms: u32,
) -> Result<CeilingProof, String> {
    let outer = outer.ok_or_else(|| "fail closed: missing parent Z3 envelope ceiling".to_string())?;
    let strict_flag = resolve_strict(strict, outer);
    let timeout = if timeout_ms == 0 {
        DEFAULT_Z3_TIMEOUT_MS
    } else {
        timeout_ms
    };
    let res = envelope_subsumes(outer, inner, strict_flag, Some(timeout))
        .map_err(|e| format!("fail closed: z3 subsumption error: {e}"))?;
    if res.unknown {
        return Err("fail closed: z3 subsumption returned unknown (timeout)".to_string());
    }
    if !res.holds {
        return Err(format!(
            "fail closed: envelope {:?} exceeds parent Z3 ceiling {:?}",
            inner.id, outer.id
        ));
    }
    Ok(CeilingProof {
        proof_tag: "z3:subsumed".to_string(),
    })
}

/// Proves via Z3 that every node's contract envelope and the combined fused
/// envelope of `chain` remain strictly subsumed by `parent_env`.
pub fn prove_chain_subsumption(
    parent_env: Option<&Envelope>,
    chain: &[&DagNode],
    strict: Option<bool>,
    timeout_ms: u32,
) -> Result<CeilingProof, String> {
    let parent =
        parent_env.ok_or_else(|| "fail closed: missing parent Z3 envelope ceiling".to_string())?;

    let mut fused_perm = Permission {
        max_execution_time_s: parent.permissions.max_execution_time_s,
        max_output_size_mb: parent.permissions.max_output_size_mb,
        workspace_bounds: parent.permissions.workspace_bounds,
        obstacles: parent.permissions.obstacles.clone(),
        velocity_limit: parent.permissions.velocity_limit,
        joint_limits: parent.permissions.joint_limits.clone(),
        torque_limit: parent.permissions.torque_limit,
        ..Default::default()
    };

    let mut read_set: BTreeSet<String> = BTreeSet::new();
    let mut write_set: BTreeSet<String> = BTreeSet::new();
    let mut shell_set: BTreeSet<String> = BTreeSet::new();
    let mut host_set: BTreeSet<String> = BTreeSet::new();
    let mut mcp_set: BTreeSet<String> = BTreeSet::new();
    let mut custom_set: BTreeSet<String> = BTreeSet::new();

    for n in chain {
        if let Some(node_env) = &n.envelope {
            check_envelope_ceiling(Some(parent), node_env, strict, timeout_ms).map_err(|e| {
                format!("fail closed: node {:?} envelope check failed: {e}", n.id)
            })?;
            fused_perm.network |= node_env.permissions.network;
            fused_perm.shell |= node_env.permissions.shell;
            fused_perm.shell_allow_decomposition |= node_env.permissions.shell_allow_decomposition;
            read_set.extend(node_env.permissions.file_read.iter().cloned());
            write_set.extend(node_env.permissions.file_write.iter().cloned());
            shell_set.extend(node_env.permissions.shell_allowlist.iter().cloned());
            host_set.extend(node_env.permissions.network_hosts.iter().cloned());
            mcp_set.extend(node_env.permissions.mcp_allowlist.iter().cloned());
            custom_set.extend(node_env.permissions.custom_step_allowlist.iter().cloned());
        }
    }

    fused_perm.file_read = read_set.into_iter().collect();
    fused_perm.file_write = write_set.into_iter().collect();
    fused_perm.shell_allowlist = shell_set.into_iter().collect();
    fused_perm.network_hosts = host_set.into_iter().collect();
    fused_perm.mcp_allowlist = mcp_set.into_iter().collect();
    fused_perm.custom_step_allowlist = custom_set.into_iter().collect();

    let fused_env = Envelope {
        id: "fused-candidate".to_string(),
        stakes: parent.stakes.clone(),
        shell_interpreter_policy: parent.shell_interpreter_policy.clone(),
        permissions: fused_perm,
        invariants: parent.invariants.clone(),
        postconditions: parent.postconditions.clone(),
    };

    check_envelope_ceiling(Some(parent), &fused_env, strict, timeout_ms)
}

// ---------------------------------------------------------------------------
// Tier 4 reversible fusion and unfold
// ---------------------------------------------------------------------------

/// Fuses a verified linear chain of adjacent compiled script node IDs into one
/// Tier 4 `fused_script` node after proving `parent_env |= fused_env` with Z3.
pub fn fuse_linear_chain(
    dag: &mut Dag,
    chain_ids: &[&str],
    fused_script: CompiledScript,
    parent_env: Option<&Envelope>,
    strict: Option<bool>,
    timeout_ms: u32,
    fused_at: &str,
) -> Result<FusionRecord, String> {
    if chain_ids.len() < 2 {
        return Err("fusion requires at least 2 nodes".to_string());
    }
    dag.validate()?;
    dag.rebuild_edges();

    let chain_refs: Vec<&DagNode> = chain_ids
        .iter()
        .map(|id| {
            dag.node(id)
                .ok_or_else(|| format!("fusion node {:?} not found", id))
        })
        .collect::<Result<Vec<_>, _>>()?;

    for n in &chain_refs {
        if n.kind == NodeKind::Human || n.tier == CompileTier::Human {
            return Err(format!("cannot fuse human gate {:?}", n.id));
        }
        if !n.redo_target.is_empty() {
            return Err(format!("cannot fuse node {:?} with redo_target", n.id));
        }
        if !matches!(n.tier, CompileTier::PlainScript | CompileTier::CpuArc) {
            return Err(format!(
                "node {:?} at tier {:?} is not eligible for Tier 4 fusion",
                n.id, n.tier
            ));
        }
    }

    // Verify linear single-producer / single-consumer connectivity along chain.
    let mut children: HashMap<&str, Vec<&str>> = HashMap::new();
    let mut parents: HashMap<&str, Vec<&str>> = HashMap::new();
    for e in &dag.edges {
        children.entry(e.from.as_str()).or_default().push(e.to.as_str());
        parents.entry(e.to.as_str()).or_default().push(e.from.as_str());
    }
    for win in chain_ids.windows(2) {
        let (a, b) = (win[0], win[1]);
        let a_kids = children.get(a).map(Vec::as_slice).unwrap_or(&[]);
        let b_parents = parents.get(b).map(Vec::as_slice).unwrap_or(&[]);
        if a_kids != [b] || b_parents != [a] {
            return Err(format!(
                "edge {:?} -> {:?} is not single-producer/single-consumer",
                a, b
            ));
        }
    }

    let ceiling = parent_env.or(dag.envelope.as_ref());
    let proof = prove_chain_subsumption(ceiling, &chain_refs, strict, timeout_ms)?;

    let first = chain_refs[0].clone();
    let last = chain_refs[chain_refs.len() - 1].clone();
    let orig_ids: Vec<String> = chain_ids.iter().map(|s| (*s).to_string()).collect();
    let fused_id = format!("fused_{}", orig_ids.join("_"));
    let chain_set: HashSet<&str> = chain_ids.iter().copied().collect();

    let original_nodes: Vec<DagNode> = chain_refs.iter().map(|n| (*n).clone()).collect();
    let original_edges: Vec<DagEdge> = dag
        .edges
        .iter()
        .filter(|e| chain_set.contains(e.from.as_str()) || chain_set.contains(e.to.as_str()))
        .cloned()
        .collect();

    let rec = FusionRecord {
        fused_node_id: fused_id.clone(),
        original_node_ids: orig_ids.clone(),
        original_nodes,
        original_edges,
        envelope_proof: proof.proof_tag.clone(),
        fused_at: fused_at.to_string(),
    };

    let mut fused_node = DagNode {
        id: fused_id.clone(),
        label: format!("Fused({})", orig_ids.join(" + ")),
        kind: NodeKind::Script,
        tier: CompileTier::FusedScript,
        original_tier: Some(first.tier),
        depends_on: first.depends_on.clone(),
        inputs: first.inputs.clone(),
        outputs: last.outputs.clone(),
        output_kind: last.output_kind.clone(),
        output_schema: last.output_schema.clone(),
        envelope_id: if !first.envelope_id.is_empty() {
            first.envelope_id.clone()
        } else {
            dag.envelope_id.clone()
        },
        fused: true,
        fusion: Some(Box::new(rec.clone())),
        script: Some(fused_script),
        tier_history: vec![TierTransition {
            at: fused_at.to_string(),
            direction: "fuse".to_string(),
            from_tier: first.tier,
            to_tier: CompileTier::FusedScript,
            from_model: String::new(),
            to_model: String::new(),
            reason: format!("fused {} under {}", orig_ids.join(" -> "), proof.proof_tag),
            prev_script: None,
        }],
        ..Default::default()
    };
    for n in &chain_refs {
        fused_node.stats.tokens_saved += n.stats.tokens_saved;
        fused_node.stats.savings_usd = round6(fused_node.stats.savings_usd + n.stats.savings_usd);
    }
    fused_node.sync_derived();

    let mut new_nodes = Vec::with_capacity(dag.nodes.len() - chain_ids.len() + 1);
    let mut inserted = false;
    for mut n in std::mem::take(&mut dag.nodes) {
        if chain_set.contains(n.id.as_str()) {
            if !inserted {
                new_nodes.push(fused_node.clone());
                inserted = true;
            }
            continue;
        }
        for dep in &mut n.depends_on {
            if dep == &last.id {
                *dep = fused_id.clone();
            }
        }
        new_nodes.push(n);
    }
    dag.nodes = new_nodes;

    let mut new_edges = Vec::new();
    for mut e in std::mem::take(&mut dag.edges) {
        if chain_set.contains(e.from.as_str()) && chain_set.contains(e.to.as_str()) {
            continue;
        }
        if e.to == first.id {
            e.to = fused_id.clone();
            e.id = format!("{}->{}", e.from, fused_id);
        } else if e.from == last.id {
            e.from = fused_id.clone();
            e.id = format!("{}->{}", fused_id, e.to);
        }
        new_edges.push(e);
    }
    dag.edges = new_edges;
    dag.fusion_records.push(rec.clone());
    dag.rebuild_edges();
    dag.refresh_metrics();
    Ok(rec)
}

/// Reverses Tier 4 fusion for `fused_node_id`, restoring the exact original
/// constituent nodes and edges recorded in `FusionRecord`.
pub fn unfold_node(dag: &mut Dag, fused_node_id: &str) -> Result<Vec<DagNode>, String> {
    let target = dag
        .node(fused_node_id)
        .ok_or_else(|| format!("fused node {:?} not found", fused_node_id))?
        .clone();
    let rec = target
        .fusion
        .as_deref()
        .filter(|r| !r.original_nodes.is_empty())
        .ok_or_else(|| format!("node {:?} has no reversible fusion record", fused_node_id))?;

    let first_id = rec.original_nodes[0].id.clone();
    let last_id = rec.original_nodes[rec.original_nodes.len() - 1].id.clone();
    let mut restored: Vec<DagNode> = rec.original_nodes.clone();
    for rn in &mut restored {
        rn.sync_derived();
    }

    let mut new_nodes = Vec::with_capacity(dag.nodes.len() + restored.len() - 1);
    for mut n in std::mem::take(&mut dag.nodes) {
        if n.id == fused_node_id {
            new_nodes.extend(restored.iter().cloned());
            continue;
        }
        for dep in &mut n.depends_on {
            if dep == fused_node_id {
                *dep = last_id.clone();
            }
        }
        new_nodes.push(n);
    }
    dag.nodes = new_nodes;

    let mut new_edges = Vec::new();
    for mut e in std::mem::take(&mut dag.edges) {
        if e.from == fused_node_id {
            e.from = last_id.clone();
            e.id = format!("{}->{}", last_id, e.to);
            new_edges.push(e);
            continue;
        }
        if e.to == fused_node_id {
            e.to = first_id.clone();
            e.id = format!("{}->{}", e.from, first_id);
            new_edges.push(e);
            continue;
        }
        new_edges.push(e);
    }
    let orig_set: HashSet<&str> = rec.original_node_ids.iter().map(String::as_str).collect();
    for e in &rec.original_edges {
        if orig_set.contains(e.from.as_str()) && orig_set.contains(e.to.as_str()) {
            new_edges.push(e.clone());
        }
    }
    dag.edges = new_edges;
    dag.fusion_records
        .retain(|r| r.fused_node_id != fused_node_id);
    dag.rebuild_edges();
    dag.refresh_metrics();
    Ok(restored)
}

// ---------------------------------------------------------------------------
// Simplex runtime supervisor state machine
// ---------------------------------------------------------------------------

/// Runtime input payload handed to a DAG node.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct NodeInput {
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub system_prompt: String,
    #[serde(default)]
    pub user_text: String,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub params: BTreeMap<String, Value>,
}

/// Runtime output returned by a DAG node.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct NodeOutput {
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub tokens_in: usize,
    #[serde(default)]
    pub tokens_out: usize,
    #[serde(default)]
    pub cost_usd: f64,
    #[serde(default)]
    pub waiting: bool,
}

/// Outcome of attempting to execute a compiled script node.
#[derive(Debug, Clone, PartialEq)]
pub enum ScriptOutcome {
    Output(NodeOutput),
    /// Low-similarity lookup miss: pass through to higher rung without counting a miss.
    PassThrough,
}

/// One Simplex automatic deoptimization or unfold event.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DeoptimizationEvent {
    pub at: String,
    pub node_id: String,
    pub from_tier: CompileTier,
    pub to_tier: CompileTier,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub unfolded_ids: Vec<String>,
    pub reason: String,
}

/// Summary of one supervised node execution.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct ExecResult {
    pub node_id: String,
    pub executed_tier: CompileTier,
    pub output: NodeOutput,
    #[serde(default)]
    pub used_fallback: bool,
    #[serde(default)]
    pub pass_through: bool,
    #[serde(default)]
    pub shadow_checked: bool,
    #[serde(default)]
    pub shadow_passed: bool,
    #[serde(default)]
    pub deoptimized: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub deopt_event: Option<DeoptimizationEvent>,
    #[serde(default)]
    pub savings_usd: f64,
}

/// Summary of a whole-DAG supervised execution.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct DagRunResult {
    pub dag_id: String,
    /// `"succeeded"`, `"waiting"`, or `"failed"`.
    pub status: String,
    pub node_results: Vec<ExecResult>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub waiting_node_ids: Vec<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub deoptimizations: Vec<DeoptimizationEvent>,
    #[serde(default)]
    pub total_savings_usd: f64,
}

/// Configuration for the Simplex runtime supervisor.
#[derive(Debug, Clone)]
pub struct SupervisorConfig {
    pub shadow_every: usize,
    pub window: usize,
    pub structured_bar: f64,
    pub prose_bar: f64,
    pub est_tokens_per_call: i64,
    pub est_frontier_price_per_mtok: f64,
    pub z3_timeout_ms: u32,
    pub envelope: Option<Envelope>,
    pub now_rfc3339: String,
}

impl Default for SupervisorConfig {
    fn default() -> Self {
        SupervisorConfig {
            shadow_every: DEFAULT_SHADOW_EVERY,
            window: DEFAULT_WINDOW,
            structured_bar: DEFAULT_STRUCTURED_BAR,
            prose_bar: DEFAULT_PROSE_BAR,
            est_tokens_per_call: DEFAULT_EST_TOKENS_PER_CALL,
            est_frontier_price_per_mtok: DEFAULT_FRONTIER_PRICE_PER_MTOK,
            z3_timeout_ms: DEFAULT_Z3_TIMEOUT_MS,
            envelope: None,
            now_rfc3339: "1970-01-01T00:00:00Z".to_string(),
        }
    }
}

/// Simplex runtime supervisor state machine (ADR-0037 section 4).
pub struct Supervisor {
    cfg: SupervisorConfig,
    events: Vec<DeoptimizationEvent>,
}

impl Supervisor {
    pub fn new(mut cfg: SupervisorConfig) -> Self {
        if cfg.shadow_every == 0 {
            cfg.shadow_every = DEFAULT_SHADOW_EVERY;
        }
        if cfg.window == 0 {
            cfg.window = DEFAULT_WINDOW;
        }
        if cfg.structured_bar <= 0.0 {
            cfg.structured_bar = DEFAULT_STRUCTURED_BAR;
        }
        if cfg.prose_bar <= 0.0 {
            cfg.prose_bar = DEFAULT_PROSE_BAR;
        }
        if cfg.est_tokens_per_call <= 0 {
            cfg.est_tokens_per_call = DEFAULT_EST_TOKENS_PER_CALL;
        }
        if cfg.est_frontier_price_per_mtok <= 0.0 {
            cfg.est_frontier_price_per_mtok = DEFAULT_FRONTIER_PRICE_PER_MTOK;
        }
        if cfg.z3_timeout_ms == 0 {
            cfg.z3_timeout_ms = DEFAULT_Z3_TIMEOUT_MS;
        }
        Supervisor {
            cfg,
            events: Vec::new(),
        }
    }

    pub fn events(&self) -> &[DeoptimizationEvent] {
        &self.events
    }

    /// Runs one node under Simplex supervision: optional Z3 ceiling re-check,
    /// compiled-first execution, 1-in-N shadow checks against `fallback`, and
    /// automatic unfold/demotion when misses exceed the sliding window bar.
    pub fn execute_node<S, F>(
        &mut self,
        dag: &mut Dag,
        node_id: &str,
        mut input: NodeInput,
        mut script_runner: S,
        mut fallback: Option<F>,
    ) -> Result<ExecResult, String>
    where
        S: FnMut(&DagNode, &NodeInput) -> Result<ScriptOutcome, String>,
        F: FnMut(&DagNode, &NodeInput) -> Result<NodeOutput, String>,
    {
        let node_snap = dag
            .node(node_id)
            .ok_or_else(|| format!("node {:?} not found in dag {:?}", node_id, dag.id))?
            .clone();

        let mut res = ExecResult {
            node_id: node_id.to_string(),
            executed_tier: node_snap.tier,
            ..Default::default()
        };

        if node_snap.kind == NodeKind::Human || node_snap.tier == CompileTier::Human {
            res.output = NodeOutput {
                waiting: true,
                ..Default::default()
            };
            return Ok(res);
        }
        if input.system_prompt.is_empty() {
            input.system_prompt = node_snap.prompt.clone();
        }

        // Optional runtime Z3 contract envelope re-check (fail-closed).
        let parent_env = self.cfg.envelope.as_ref().or(dag.envelope.as_ref());
        if let (Some(outer), Some(inner)) = (parent_env, node_snap.envelope.as_ref()) {
            check_envelope_ceiling(Some(outer), inner, None, self.cfg.z3_timeout_ms)
                .map_err(|e| format!("runtime envelope violation on node {:?}: {e}", node_id))?;
        }

        // Uncompiled tiers execute via fallback runner directly.
        if !node_snap.tier.is_compiled_script_tier() {
            let fb = fallback.as_mut().ok_or_else(|| {
                format!(
                    "node {:?} at tier {} requires a fallback runner",
                    node_id,
                    node_snap.tier.as_str()
                )
            })?;
            let out = fb(&node_snap, &input)?;
            res.output = out.clone();
            if let Some(cur) = dag.node_mut(node_id) {
                cur.stats.hits += 1;
                if node_snap.tier == CompileTier::LocalLlm {
                    let toks = (out.tokens_in + out.tokens_out) as i64;
                    let toks = if toks > 0 {
                        toks
                    } else {
                        self.cfg.est_tokens_per_call
                    };
                    let delta = (self.cfg.est_frontier_price_per_mtok - DEFAULT_LOCAL_PRICE_PER_MTOK)
                        .max(0.0);
                    let saved = round6((toks as f64 / 1_000_000.0) * delta);
                    cur.stats.savings_usd = round6(cur.stats.savings_usd + saved);
                    res.savings_usd = saved;
                }
            }
            dag.refresh_metrics();
            return Ok(res);
        }

        // Compiled script tier: run compiled script first.
        match script_runner(&node_snap, &input) {
            Ok(ScriptOutcome::PassThrough) => {
                let fb = fallback.as_mut().ok_or_else(|| {
                    format!("node {:?} lookup pass-through requires fallback runner", node_id)
                })?;
                let out = fb(&node_snap, &input)?;
                res.pass_through = true;
                res.used_fallback = true;
                res.executed_tier = node_snap.tier.higher_rung();
                res.output = out;
                Ok(res)
            }
            Err(script_err) => {
                res.used_fallback = true;
                let reason = format!("script failure: {script_err}");
                let Some(fb) = fallback.as_mut() else {
                    if let Some(ev) = self.record_verdict(
                        dag,
                        node_id,
                        &node_snap.output_kind,
                        false,
                        true,
                        &reason,
                    ) {
                        res.deoptimized = true;
                        res.deopt_event = Some(ev);
                    }
                    return Err(script_err);
                };
                let fb_res = fb(&node_snap, &input);
                if let Some(ev) =
                    self.record_verdict(dag, node_id, &node_snap.output_kind, false, true, &reason)
                {
                    res.deoptimized = true;
                    res.deopt_event = Some(ev);
                }
                res.output = fb_res?;
                Ok(res)
            }
            Ok(ScriptOutcome::Output(script_out)) => {
                let mut should_shadow = false;
                if let Some(cur) = dag.node_mut(node_id) {
                    cur.stats.hits += 1;
                    let toks = self.cfg.est_tokens_per_call;
                    let saved = round6(
                        (toks as f64 / 1_000_000.0) * self.cfg.est_frontier_price_per_mtok,
                    );
                    cur.stats.tokens_saved += toks;
                    cur.stats.savings_usd = round6(cur.stats.savings_usd + saved);
                    res.savings_usd = saved;
                    should_shadow = fallback.is_some()
                        && (cur.stats.hits == 1 || cur.stats.hits % self.cfg.shadow_every == 0);
                }
                dag.refresh_metrics();
                res.output = script_out.clone();

                if should_shadow {
                    if let Some(fb) = fallback.as_mut() {
                        res.shadow_checked = true;
                        if let Ok(orig_out) = fb(&node_snap, &input) {
                            let pass = compare_outputs(
                                &node_snap.output_kind,
                                &orig_out.text,
                                &script_out.text,
                            );
                            res.shadow_passed = pass;
                            let reason = if pass {
                                String::new()
                            } else {
                                format!(
                                    "shadow drift detected on node {:?} at tier {}",
                                    node_id,
                                    node_snap.tier.as_str()
                                )
                            };
                            if let Some(ev) = self.record_verdict(
                                dag,
                                node_id,
                                &node_snap.output_kind,
                                pass,
                                false,
                                &reason,
                            ) {
                                res.deoptimized = true;
                                res.deopt_event = Some(ev);
                            }
                        }
                    }
                }
                Ok(res)
            }
        }
    }

    /// Manually or automatically deoptimizes a node up one tier on the ladder.
    /// A Tier 4 fused node is unfolded first into its constituent nodes.
    pub fn deoptimize_node(
        &mut self,
        dag: &mut Dag,
        node_id: &str,
        reason: &str,
    ) -> Result<DeoptimizationEvent, String> {
        let ev = self.deoptimize_inner(dag, node_id, reason)?;
        self.events.push(ev.clone());
        Ok(ev)
    }

    fn record_verdict(
        &mut self,
        dag: &mut Dag,
        node_id: &str,
        output_kind: &str,
        pass: bool,
        is_fallback: bool,
        miss_reason: &str,
    ) -> Option<DeoptimizationEvent> {
        let (misses, recent_len, bar, allowed) = {
            let cur = dag.node_mut(node_id)?;
            if is_fallback {
                cur.stats.fallbacks += 1;
                cur.stats.misses += 1;
            } else {
                cur.stats.shadow_checks += 1;
                if pass {
                    cur.stats.shadow_passes += 1;
                } else {
                    cur.stats.shadow_misses += 1;
                    cur.stats.misses += 1;
                }
            }
            cur.stats.recent_verdicts.push(pass);
            if cur.stats.recent_verdicts.len() > self.cfg.window {
                let drop_n = cur.stats.recent_verdicts.len() - self.cfg.window;
                cur.stats.recent_verdicts.drain(0..drop_n);
            }
            let bar = if output_kind.is_empty() || output_kind == "structured" {
                self.cfg.structured_bar
            } else {
                self.cfg.prose_bar
            };
            let allowed = (((1.0 - bar) * self.cfg.window as f64) + 1e-9).floor() as usize;
            let misses = cur.stats.recent_verdicts.iter().filter(|ok| !**ok).count();
            (misses, cur.stats.recent_verdicts.len(), bar, allowed)
        };
        if misses <= allowed {
            dag.refresh_metrics();
            return None;
        }
        let reason = format!(
            "{miss_reason} ({misses} miss(es) in last {recent_len} checks; bar {:.0}% allows {allowed})",
            bar * 100.0
        );
        let ev = self.deoptimize_inner(dag, node_id, &reason).ok()?;
        self.events.push(ev.clone());
        Some(ev)
    }

    fn deoptimize_inner(
        &self,
        dag: &mut Dag,
        node_id: &str,
        reason: &str,
    ) -> Result<DeoptimizationEvent, String> {
        let now = self.cfg.now_rfc3339.clone();
        let snap = dag
            .node(node_id)
            .ok_or_else(|| format!("node {:?} not found", node_id))?
            .clone();

        // Tier 4 fused node: unfold back into its original constituent nodes first.
        if snap.fused && snap.fusion.is_some() {
            let restored = unfold_node(dag, node_id)?;
            let ids: Vec<String> = restored.iter().map(|n| n.id.clone()).collect();
            let first_tier = restored
                .first()
                .map(|n| n.tier)
                .unwrap_or(CompileTier::PlainScript);
            for id in &ids {
                if let Some(rn) = dag.node_mut(id) {
                    let t = rn.tier;
                    rn.tier_history.push(TierTransition {
                        at: now.clone(),
                        direction: "unfold".to_string(),
                        from_tier: CompileTier::FusedScript,
                        to_tier: t,
                        from_model: String::new(),
                        to_model: String::new(),
                        reason: reason.to_string(),
                        prev_script: None,
                    });
                    rn.sync_derived();
                }
            }
            dag.refresh_metrics();
            return Ok(DeoptimizationEvent {
                at: now,
                node_id: node_id.to_string(),
                from_tier: CompileTier::FusedScript,
                to_tier: first_tier,
                unfolded_ids: ids,
                reason: reason.to_string(),
            });
        }

        // Demote up one rung along tier_history (or default ladder step).
        let from_tier = snap.tier;
        let mut to_tier = from_tier.higher_rung();
        let mut to_model = snap.original_model.clone();
        let mut prev_script: Option<CompiledScript> = None;
        for tr in snap.tier_history.iter().rev() {
            if tr.direction == "promote" && tr.to_tier == from_tier {
                to_tier = tr.from_tier;
                if !tr.from_model.is_empty() {
                    to_model = tr.from_model.clone();
                }
                prev_script = tr.prev_script.clone();
                break;
            }
        }

        if let Some(cur) = dag.node_mut(node_id) {
            cur.tier = to_tier;
            if !to_tier.is_compiled_script_tier() {
                cur.script = None;
                if !to_model.is_empty() {
                    cur.model = to_model.clone();
                }
            } else {
                cur.script = prev_script;
            }
            cur.stats.recent_verdicts.clear();
            cur.tier_history.push(TierTransition {
                at: now.clone(),
                direction: "demote".to_string(),
                from_tier,
                to_tier,
                from_model: String::new(),
                to_model: cur.model.clone(),
                reason: reason.to_string(),
                prev_script: None,
            });
            cur.sync_derived();
        }
        dag.refresh_metrics();

        Ok(DeoptimizationEvent {
            at: now,
            node_id: node_id.to_string(),
            from_tier,
            to_tier,
            unfolded_ids: Vec::new(),
            reason: reason.to_string(),
        })
    }

    /// Runs the full DAG in topological order under Simplex supervision,
    /// feeding upstream outputs downstream and pausing at human gates.
    pub fn execute_dag<S, F>(
        &mut self,
        dag: &mut Dag,
        initial_inputs: &HashMap<String, NodeInput>,
        mut script_runner: S,
        mut fallback: Option<F>,
    ) -> Result<DagRunResult, String>
    where
        S: FnMut(&DagNode, &NodeInput) -> Result<ScriptOutcome, String>,
        F: FnMut(&DagNode, &NodeInput) -> Result<NodeOutput, String>,
    {
        dag.validate()?;
        let order = dag.topological_order()?;
        let mut run_res = DagRunResult {
            dag_id: dag.id.clone(),
            status: "succeeded".to_string(),
            ..Default::default()
        };
        let mut outputs: HashMap<String, NodeOutput> = HashMap::new();
        let mut blocked: HashSet<String> = HashSet::new();

        for node_id in order {
            let Some(node) = dag.node(&node_id).cloned() else {
                continue;
            };
            if node.depends_on.iter().any(|d| blocked.contains(d)) {
                blocked.insert(node_id);
                continue;
            }
            let mut inp = initial_inputs.get(&node_id).cloned().unwrap_or_default();
            if inp.user_text.is_empty() && inp.params.is_empty() {
                if let Some(first_dep) = node.depends_on.first() {
                    if let Some(up) = outputs.get(first_dep) {
                        inp.user_text = up.text.clone();
                    }
                }
            }
            if inp.system_prompt.is_empty() {
                inp.system_prompt = node.prompt.clone();
            }
            let er = match self.execute_node(
                dag,
                &node_id,
                inp,
                &mut script_runner,
                fallback.as_mut(),
            ) {
                Ok(er) => er,
                Err(e) => {
                    run_res.status = "failed".to_string();
                    return Err(e);
                }
            };
            run_res.total_savings_usd = round6(run_res.total_savings_usd + er.savings_usd);
            if let Some(ev) = &er.deopt_event {
                run_res.deoptimizations.push(ev.clone());
            }
            if er.output.waiting {
                if run_res.status == "succeeded" {
                    run_res.status = "waiting".to_string();
                }
                run_res.waiting_node_ids.push(node_id.clone());
                blocked.insert(node_id);
                run_res.node_results.push(er);
                continue;
            }
            outputs.insert(node_id, er.output.clone());
            run_res.node_results.push(er);
        }
        Ok(run_res)
    }
}

fn compare_outputs(output_kind: &str, expected: &str, got: &str) -> bool {
    let ea = expected.trim();
    let ga = got.trim();
    if output_kind.is_empty() || output_kind == "structured" {
        if let (Ok(ev), Ok(gv)) = (
            serde_json::from_str::<Value>(ea),
            serde_json::from_str::<Value>(ga),
        ) {
            return ev == gv;
        }
    }
    ea == ga
}

#[cfg(test)]
mod tests {
    use super::*;

    fn env_from_json(raw: &str) -> Envelope {
        serde_json::from_str(raw).expect("valid test envelope")
    }

    #[test]
    fn compile_tier_ladder_ranks_badges_and_higher_rung() {
        let cases = [
            (CompileTier::Frontier, 0, "L0:Frontier", false, CompileTier::Frontier),
            (CompileTier::LocalLlm, 1, "L1:LocalLLM", false, CompileTier::Frontier),
            (CompileTier::CpuArc, 2, "L2:CPU-ARC", true, CompileTier::LocalLlm),
            (CompileTier::PlainScript, 3, "L3:Script", true, CompileTier::CpuArc),
            (CompileTier::FusedScript, 4, "L4:Fused", true, CompileTier::PlainScript),
            (CompileTier::Human, -1, "Human", false, CompileTier::Human),
        ];
        for (tier, rank, badge, compiled, higher) in cases {
            assert_eq!(tier.tier_rank(), rank);
            assert_eq!(tier.tier_badge(), badge);
            assert_eq!(tier.is_compiled_script_tier(), compiled);
            assert_eq!(tier.higher_rung(), higher);
        }
    }

    #[test]
    fn dag_v1_json_roundtrip_and_metrics() {
        let sample = r#"{
          "schema_version": "dag.v1",
          "id": "dag-incident-triage",
          "name": "incident-triage",
          "source": "job",
          "envelope_id": "env-triage-strict",
          "nodes": [
            {
              "id": "extract",
              "label": "Extract Incident Fields",
              "kind": "llm",
              "tier": "cpu_arc",
              "original_tier": "frontier",
              "model": "frontier-model",
              "inputs": [{"name": "raw_ticket", "type": "text", "path": "data/{date}/ticket.txt"}],
              "outputs": [{"name": "fields", "type": "json", "path": "data/{date}/fields.json"}],
              "depends_on": [],
              "stats": {"hits": 40, "shadow_checks": 2, "shadow_passes": 2, "tokens_saved": 48000, "savings_usd": 0.144}
            },
            {
              "id": "classify",
              "label": "Classify",
              "kind": "script",
              "tier": "fused_script",
              "inputs": [{"name": "fields", "type": "json", "path": "data/{date}/fields.json"}],
              "depends_on": ["extract"],
              "stats": {"hits": 40, "shadow_checks": 2, "shadow_passes": 2, "tokens_saved": 48000, "savings_usd": 0.144}
            },
            {
              "id": "approve",
              "label": "Human Signoff",
              "kind": "human",
              "tier": "human",
              "depends_on": ["classify"]
            }
          ]
        }"#;

        let mut dag = Dag::parse_json(sample).expect("parse dag.v1");
        assert_eq!(dag.schema_version, "dag.v1");
        assert_eq!(dag.metrics.total_nodes, 3);
        assert_eq!(dag.metrics.fused_node_count, 1);
        assert_eq!(dag.metrics.total_hits, 80);
        assert_eq!(dag.metrics.total_tokens_saved, 96000);
        assert_eq!(dag.metrics.total_savings_usd, 0.288);
        assert_eq!(dag.metrics.compilation_ratio, 1.0);
        assert_eq!(dag.edges.len(), 2);
        assert_eq!(dag.edges[0].id, "extract->classify");
        assert_eq!(dag.edges[0].label, "data/{date}/fields.json");

        let exported = dag.export_json().expect("export json");
        let reparsed = Dag::parse_json(&exported).expect("reparse exported");
        assert_eq!(reparsed.metrics, dag.metrics);
        assert_eq!(reparsed.edges, dag.edges);

        let dot = dag.export_dot();
        assert!(dot.contains("digraph \"incident-triage\""));
        assert!(dot.contains("L2:CPU-ARC"));
        assert!(dot.contains("L4:Fused"));
    }

    #[test]
    fn validate_rejects_empty_duplicate_unknown_and_cycles() {
        let mut empty_id = Dag::new("d", "d", "test");
        empty_id.add_node(DagNode {
            id: "   ".into(),
            ..Default::default()
        });
        assert!(empty_id.validate().unwrap_err().contains("empty id"));

        let mut dup = Dag::new("d", "d", "test");
        dup.add_node(DagNode { id: "a".into(), ..Default::default() });
        dup.add_node(DagNode { id: "a".into(), ..Default::default() });
        assert!(dup.validate().unwrap_err().contains("duplicate"));

        let mut unknown = Dag::new("d", "d", "test");
        unknown.add_node(DagNode {
            id: "a".into(),
            depends_on: vec!["ghost".into()],
            ..Default::default()
        });
        assert!(unknown.validate().unwrap_err().contains("unknown node"));

        let mut cyclic = Dag::new("d", "d", "test");
        cyclic.add_node(DagNode {
            id: "a".into(),
            depends_on: vec!["c".into()],
            ..Default::default()
        });
        cyclic.add_node(DagNode {
            id: "b".into(),
            depends_on: vec!["a".into()],
            ..Default::default()
        });
        cyclic.add_node(DagNode {
            id: "c".into(),
            depends_on: vec!["b".into()],
            ..Default::default()
        });
        let err = cyclic.validate().unwrap_err();
        assert!(err.contains("cycle"), "{err}");
        assert!(err.contains("a") && err.contains("b") && err.contains("c"), "{err}");
    }

    #[test]
    fn z3_ceiling_check_allows_subsumed_and_rejects_escalation_fail_closed() {
        let outer = env_from_json(
            r#"{"id":"env-outer","stakes":"medium","permissions":{"shell":true,"shell_allowlist":["ls","grep"],"file_read":["/work/**"],"file_write":["/work/out/**"]}}"#,
        );
        let narrow = env_from_json(
            r#"{"id":"env-narrow","stakes":"medium","permissions":{"shell":true,"shell_allowlist":["ls"],"file_read":["/work/src/**"],"file_write":["/work/out/**"]}}"#,
        );
        let wider = env_from_json(
            r#"{"id":"env-wider","stakes":"medium","permissions":{"shell":true,"shell_allowlist":["ls","rm"],"file_read":["/**"],"file_write":["/work/out/**"]}}"#,
        );

        let ok = check_envelope_ceiling(Some(&outer), &narrow, None, 2000).expect("subsumed");
        assert_eq!(ok.proof_tag, "z3:subsumed");

        let err = check_envelope_ceiling(Some(&outer), &wider, None, 2000).unwrap_err();
        assert!(err.contains("exceeds parent Z3 ceiling"), "{err}");

        let missing = check_envelope_ceiling(None, &narrow, None, 2000).unwrap_err();
        assert!(missing.contains("missing parent Z3 envelope ceiling"), "{missing}");
    }

    #[test]
    fn fuse_and_unfold_linear_chain_preserves_graph_and_requires_z3_proof() {
        let outer = env_from_json(
            r#"{"id":"env-outer","stakes":"low","permissions":{"file_read":["/work/**"],"file_write":["/work/out/**"]}}"#,
        );
        let safe_inner = env_from_json(
            r#"{"id":"env-inner","stakes":"low","permissions":{"file_read":["/work/in/**"],"file_write":["/work/out/**"]}}"#,
        );
        let unsafe_inner = env_from_json(
            r#"{"id":"env-escape","stakes":"low","permissions":{"file_read":["/etc/**"],"file_write":["/work/out/**"]}}"#,
        );

        let mut dag = Dag::new("dag-1", "pipeline", "job");
        dag.envelope_id = "env-outer".into();
        dag.envelope = Some(outer.clone());
        dag.add_node(DagNode {
            id: "a".into(),
            kind: NodeKind::Script,
            tier: CompileTier::PlainScript,
            envelope: Some(safe_inner.clone()),
            ..Default::default()
        });
        dag.add_node(DagNode {
            id: "b".into(),
            kind: NodeKind::Script,
            tier: CompileTier::CpuArc,
            depends_on: vec!["a".into()],
            envelope: Some(unsafe_inner),
            ..Default::default()
        });
        dag.add_node(DagNode {
            id: "c".into(),
            kind: NodeKind::Human,
            tier: CompileTier::Human,
            depends_on: vec!["b".into()],
            ..Default::default()
        });

        let fused_script = CompiledScript {
            form: "fused_script".into(),
            sha256: "abc123".into(),
            source: "def solve(params): return params".into(),
            ..Default::default()
        };

        // Fail-closed: b's envelope escapes /work/** to /etc/**.
        let err = fuse_linear_chain(
            &mut dag,
            &["a", "b"],
            fused_script.clone(),
            None,
            None,
            2000,
            "2026-11-23T00:00:00Z",
        )
        .unwrap_err();
        assert!(err.contains("fail closed"), "{err}");

        // Fix b's envelope so it fits inside outer ceiling -> fusion succeeds.
        dag.node_mut("b").unwrap().envelope = Some(safe_inner);
        let rec = fuse_linear_chain(
            &mut dag,
            &["a", "b"],
            fused_script,
            None,
            None,
            2000,
            "2026-11-23T00:00:00Z",
        )
        .expect("fusion proven under Z3");
        assert_eq!(rec.fused_node_id, "fused_a_b");
        assert_eq!(rec.envelope_proof, "z3:subsumed");
        assert_eq!(dag.nodes.len(), 2);
        assert_eq!(dag.node("c").unwrap().depends_on, vec!["fused_a_b".to_string()]);

        // Reversible unfold restores a -> b -> c cleanly.
        let restored = unfold_node(&mut dag, "fused_a_b").expect("unfold");
        assert_eq!(restored.len(), 2);
        assert_eq!(dag.nodes.len(), 3);
        assert_eq!(dag.node("c").unwrap().depends_on, vec!["b".to_string()]);
        assert!(dag.fusion_records.is_empty());
        dag.validate().expect("valid after unfold");
    }

    #[test]
    fn simplex_supervisor_shadow_drift_auto_demotes_and_unfolds_fused_node() {
        let mut dag = Dag::new("dag-sim", "simplex-test", "job");
        dag.add_node(DagNode {
            id: "extract".into(),
            kind: NodeKind::Script,
            tier: CompileTier::PlainScript,
            original_tier: Some(CompileTier::Frontier),
            original_model: "frontier-x".into(),
            output_kind: "structured".into(),
            tier_history: vec![TierTransition {
                at: "2026-11-23T00:00:00Z".into(),
                direction: "promote".into(),
                from_tier: CompileTier::LocalLlm,
                to_tier: CompileTier::PlainScript,
                from_model: "local-8b".into(),
                to_model: String::new(),
                reason: "verified".into(),
                prev_script: None,
            }],
            ..Default::default()
        });

        let mut sup = Supervisor::new(SupervisorConfig {
            shadow_every: 2,
            window: 10,
            structured_bar: 1.0,
            now_rfc3339: "2026-11-23T01:00:00Z".into(),
            ..Default::default()
        });

        // 1st call triggers shadow check; script disagrees with fallback -> immediate demotion
        // because structured_bar = 1.0 allows 0 misses.
        let res = sup
            .execute_node(
                &mut dag,
                "extract",
                NodeInput {
                    user_text: "ticket 42".into(),
                    ..Default::default()
                },
                |_n, _in| {
                    Ok(ScriptOutcome::Output(NodeOutput {
                        text: r#"{"severity":"low"}"#.into(),
                        ..Default::default()
                    }))
                },
                Some(|_n: &DagNode, _in: &NodeInput| {
                    Ok(NodeOutput {
                        text: r#"{"severity":"critical"}"#.into(),
                        ..Default::default()
                    })
                }),
            )
            .expect("supervised exec");
        assert!(res.shadow_checked);
        assert!(!res.shadow_passed);
        assert!(res.deoptimized);
        let ev = res.deopt_event.expect("deopt event");
        assert_eq!(ev.from_tier, CompileTier::PlainScript);
        assert_eq!(ev.to_tier, CompileTier::LocalLlm);
        assert_eq!(dag.node("extract").unwrap().tier, CompileTier::LocalLlm);
        assert_eq!(dag.node("extract").unwrap().model, "local-8b");
        assert_eq!(sup.events().len(), 1);
    }

    #[test]
    fn simplex_supervisor_pauses_at_human_gate_and_tracks_savings() {
        let mut dag = Dag::new("dag-flow", "flow", "job");
        dag.add_node(DagNode {
            id: "step1".into(),
            kind: NodeKind::Script,
            tier: CompileTier::CpuArc,
            output_kind: "structured".into(),
            ..Default::default()
        });
        dag.add_node(DagNode {
            id: "gate".into(),
            kind: NodeKind::Human,
            tier: CompileTier::Human,
            depends_on: vec!["step1".into()],
            ..Default::default()
        });
        dag.add_node(DagNode {
            id: "after".into(),
            kind: NodeKind::Llm,
            tier: CompileTier::Frontier,
            depends_on: vec!["gate".into()],
            ..Default::default()
        });

        let mut sup = Supervisor::new(SupervisorConfig::default());
        let run = sup
            .execute_dag(
                &mut dag,
                &HashMap::new(),
                |_n, _in| {
                    Ok(ScriptOutcome::Output(NodeOutput {
                        text: r#"{"ok":true}"#.into(),
                        ..Default::default()
                    }))
                },
                Some(|_n: &DagNode, _in: &NodeInput| {
                    Ok(NodeOutput {
                        text: r#"{"ok":true}"#.into(),
                        ..Default::default()
                    })
                }),
            )
            .expect("dag run");
        assert_eq!(run.status, "waiting");
        assert_eq!(run.waiting_node_ids, vec!["gate".to_string()]);
        assert_eq!(run.node_results.len(), 2); // "after" stays blocked behind human gate
        assert!(run.total_savings_usd > 0.0);
    }
}
