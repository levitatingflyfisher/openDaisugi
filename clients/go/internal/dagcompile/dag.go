// Package dagcompile unifies openDaisugi's gardener, job improver, and
// ADR-0036 CPU-ARC call improver into one self-compiling DAG engine.
//
// Every node in an action or job DAG (llm, script, pathway, human)
// progresses down a single 5-tier JIT ladder under one Z3/warden
// envelope ceiling and one Simplex runtime supervisor:
//
//	Tier 0: frontier     (frontier LLM reasoning from scratch)
//	Tier 1: local_llm    (smaller / local LLM verified via variant replay)
//	Tier 2: cpu_arc      (parameterized pure-stdlib Python script, $0)
//	Tier 3: plain_script (plain deterministic script, $0)
//	Tier 4: fused_script (adjacent compiled script nodes folded under Z3 proof, $0)
package dagcompile

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pyyaml"
	"daisugi-verify/internal/verify"
)

// SchemaVersion is the wire schema version shared with Interactive DAG Studio.
const SchemaVersion = "dag.v1"

// NodeKind is the functional role of a DAG node.
type NodeKind string

const (
	KindLLM     NodeKind = "llm"
	KindScript  NodeKind = "script"
	KindPathway NodeKind = "pathway"
	KindHuman   NodeKind = "human"
)

// CompileTier is a node's position on the unified 5-tier JIT ladder
// (plus human for non-compilable approval gates).
type CompileTier string

const (
	TierFrontier    CompileTier = "frontier"
	TierLocalLLM    CompileTier = "local_llm"
	TierCPUARC      CompileTier = "cpu_arc"
	TierPlainScript CompileTier = "plain_script"
	TierFusedScript CompileTier = "fused_script"
	TierHuman       CompileTier = "human"
)

// TierRank returns the numeric compilation rank on the 5-tier ladder
// (0 = frontier ... 4 = fused_script, -1 = human/unknown).
func TierRank(t CompileTier) int {
	switch t {
	case TierFrontier:
		return 0
	case TierLocalLLM:
		return 1
	case TierCPUARC:
		return 2
	case TierPlainScript:
		return 3
	case TierFusedScript:
		return 4
	default:
		return -1
	}
}

// TierBadge returns a concise studio label for t.
func TierBadge(t CompileTier) string {
	switch t {
	case TierFrontier:
		return "L0:Frontier"
	case TierLocalLLM:
		return "L1:LocalLLM"
	case TierCPUARC:
		return "L2:CPU-ARC"
	case TierPlainScript:
		return "L3:Script"
	case TierFusedScript:
		return "L4:Fused"
	case TierHuman:
		return "Human"
	default:
		return string(t)
	}
}

// IsCompiledScriptTier reports whether t executes locally as a $0 script.
func IsCompiledScriptTier(t CompileTier) bool {
	return t == TierCPUARC || t == TierPlainScript || t == TierFusedScript
}

// Port describes one typed input or output of a DAG node.
type Port struct {
	Name   string         `json:"name"`
	Type   string         `json:"type,omitempty"`
	Path   string         `json:"path,omitempty"`
	Schema map[string]any `json:"schema,omitempty"`
}

// CompiledScript holds a verified CPU-ARC, plain, or fused script attached
// to a DAG node.
type CompiledScript struct {
	Form             string                  `json:"form"`
	SHA256           string                  `json:"sha256"`
	Source           string                  `json:"source,omitempty"`
	Params           []callimprove.ParamSpec `json:"params,omitempty"`
	Schema           map[string]any          `json:"schema,omitempty"`
	Lookup           callimprove.LookupKey   `json:"lookup,omitempty"`
	Program          string                  `json:"program,omitempty"`
	RunCommand       string                  `json:"run_command,omitempty"`
	BuilderProfile   string                  `json:"builder_profile,omitempty"`
	BuilderModel     string                  `json:"builder_model,omitempty"`
	ExtractorProfile string                  `json:"extractor_profile,omitempty"`
	ExtractorModel   string                  `json:"extractor_model,omitempty"`
}

// NodeStats records runtime hits, misses, Simplex shadow checks, and
// accumulated token/USD savings for one node.
type NodeStats struct {
	Hits           int     `json:"hits"`
	Misses         int     `json:"misses"`
	ShadowChecks   int     `json:"shadow_checks"`
	ShadowPasses   int     `json:"shadow_passes"`
	ShadowMisses   int     `json:"shadow_misses"`
	Fallbacks      int     `json:"fallbacks"`
	TokensSaved    int64   `json:"tokens_saved"`
	SavingsUSD     float64 `json:"savings_usd"`
	RecentVerdicts []bool  `json:"recent_verdicts,omitempty"`
}

// TierTransition logs one compilation, fusion, or Simplex deoptimization
// event so every promotion can be audited and reversed cleanly.
type TierTransition struct {
	At        string          `json:"at"`
	Direction string          `json:"direction"` // "promote", "fuse", "demote", "unfold"
	FromTier  CompileTier     `json:"from_tier"`
	ToTier    CompileTier     `json:"to_tier"`
	FromModel string          `json:"from_model,omitempty"`
	ToModel   string          `json:"to_model,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	PrevScript *CompiledScript `json:"-"`
}

// FusionRecord captures everything needed to reverse (unfold) a Tier 4
// fused script node back into its constituent nodes and edges.
type FusionRecord struct {
	FusedNodeID     string   `json:"fused_node_id"`
	OriginalNodeIDs []string `json:"original_node_ids"`
	OriginalNodes   []Node   `json:"original_nodes,omitempty"`
	OriginalEdges   []Edge   `json:"original_edges,omitempty"`
	EnvelopeProof   string   `json:"envelope_proof"`
	FusedAt         string   `json:"fused_at"`
}

// Node is one executable step in the unified DAG model.
type Node struct {
	ID              string           `json:"id"`
	Label           string           `json:"label,omitempty"`
	Kind            NodeKind         `json:"kind"`
	Tier            CompileTier      `json:"tier"`
	TierRank        int              `json:"tier_rank"`
	TierBadge       string           `json:"tier_badge"`
	OriginalTier    CompileTier      `json:"original_tier,omitempty"`
	Model           string           `json:"model,omitempty"`
	OriginalModel   string           `json:"original_model,omitempty"`
	Prompt          string           `json:"prompt,omitempty"`
	OutputKind      string           `json:"output_kind,omitempty"` // "structured" or "prose"
	OutputSchema    map[string]any   `json:"output_schema,omitempty"`
	Inputs          []Port           `json:"inputs,omitempty"`
	Outputs         []Port           `json:"outputs,omitempty"`
	DependsOn       []string         `json:"depends_on"`
	EnvelopeID      string           `json:"envelope_id,omitempty"`
	Envelope        *verify.Envelope `json:"-"`
	Script          *CompiledScript  `json:"script,omitempty"`
	PathwayID       string           `json:"pathway_id,omitempty"`
	Tools           []string         `json:"tools,omitempty"`
	RedoTarget      string           `json:"redo_target,omitempty"`
	Question        string           `json:"question,omitempty"`
	Fused           bool             `json:"fused"`
	Fusion          *FusionRecord    `json:"fusion,omitempty"`
	TierHistory     []TierTransition `json:"tier_history,omitempty"`
	Stats           NodeStats        `json:"stats"`
	Metadata        map[string]any   `json:"metadata,omitempty"`
}

// SyncDerived refreshes derived studio fields (TierRank, TierBadge, OriginalTier).
func (n *Node) SyncDerived() {
	if n.OriginalTier == "" {
		n.OriginalTier = n.Tier
	}
	if n.OriginalModel == "" && n.Model != "" {
		n.OriginalModel = n.Model
	}
	if n.DependsOn == nil {
		n.DependsOn = []string{}
	}
	n.TierRank = TierRank(n.Tier)
	n.TierBadge = TierBadge(n.Tier)
	n.Fused = n.Tier == TierFusedScript || n.Fusion != nil
}

// Edge is a directed data/control dependency between two DAG nodes.
type Edge struct {
	ID       string `json:"id"`
	From     string `json:"from"`
	To       string `json:"to"`
	Label    string `json:"label,omitempty"`
	Artifact string `json:"artifact,omitempty"`
	Type     string `json:"type,omitempty"`
}

// DAGMetrics summarizes compilation tier distribution and runtime savings.
type DAGMetrics struct {
	TotalNodes        int            `json:"total_nodes"`
	TierCounts        map[string]int `json:"tier_counts"`
	FusedNodeCount    int            `json:"fused_node_count"`
	TotalHits         int            `json:"total_hits"`
	TotalMisses       int            `json:"total_misses"`
	TotalShadowChecks int            `json:"total_shadow_checks"`
	TotalTokensSaved  int64          `json:"total_tokens_saved"`
	TotalSavingsUSD   float64        `json:"total_savings_usd"`
	CompilationRatio  float64        `json:"compilation_ratio"`
}

// DAG is the unified graph representation for jobs, pathways, and door
// call graphs.
type DAG struct {
	SchemaVersion string           `json:"schema_version"`
	ID            string           `json:"id"`
	Name          string           `json:"name"`
	Source        string           `json:"source,omitempty"`
	EnvelopeID    string           `json:"envelope_id,omitempty"`
	Envelope      *verify.Envelope `json:"-"`
	Nodes         []*Node          `json:"nodes"`
	Edges         []Edge           `json:"edges"`
	FusionRecords []FusionRecord   `json:"fusion_records,omitempty"`
	Metrics       DAGMetrics       `json:"metrics"`
}

// NewDAG initializes a DAG with schema_version "dag.v1".
func NewDAG(id, name, source string) *DAG {
	return &DAG{
		SchemaVersion: SchemaVersion,
		ID:            id,
		Name:          name,
		Source:        source,
		Nodes:         []*Node{},
		Edges:         []Edge{},
		Metrics:       DAGMetrics{TierCounts: map[string]int{}},
	}
}

// Node returns the node with id, or nil.
func (d *DAG) Node(id string) *Node {
	for _, n := range d.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// AddNode appends a node and syncs its derived fields.
func (d *DAG) AddNode(n *Node) {
	if n == nil {
		return
	}
	if n.EnvelopeID == "" && d.EnvelopeID != "" {
		n.EnvelopeID = d.EnvelopeID
	}
	n.SyncDerived()
	d.Nodes = append(d.Nodes, n)
}

// AddEdge adds a directed edge and ensures To.DependsOn records From.
func (d *DAG) AddEdge(e Edge) {
	if e.ID == "" {
		e.ID = e.From + "->" + e.To
	}
	if e.Label == "" && e.Artifact != "" {
		e.Label = e.Artifact
	}
	d.Edges = append(d.Edges, e)
	if dst := d.Node(e.To); dst != nil {
		found := false
		for _, dep := range dst.DependsOn {
			if dep == e.From {
				found = true
				break
			}
		}
		if !found {
			dst.DependsOn = append(dst.DependsOn, e.From)
		}
	}
}

// RebuildEdges ensures Edges contains one edge for every DependsOn link,
// preserving existing labels/artifacts where present.
func (d *DAG) RebuildEdges() {
	existing := map[string]Edge{}
	for _, e := range d.Edges {
		existing[e.From+"\x00"+e.To] = e
	}
	var out []Edge
	seen := map[string]bool{}
	for _, n := range d.Nodes {
		for _, dep := range n.DependsOn {
			key := dep + "\x00" + n.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			if e, ok := existing[key]; ok {
				if e.ID == "" {
					e.ID = e.From + "->" + e.To
				}
				out = append(out, e)
				continue
			}
			label, artifact, typ := inferEdgeLabel(d.Node(dep), n)
			out = append(out, Edge{
				ID:       dep + "->" + n.ID,
				From:     dep,
				To:       n.ID,
				Label:    label,
				Artifact: artifact,
				Type:     typ,
			})
		}
	}
	d.Edges = out
}

func inferEdgeLabel(src, dst *Node) (label, artifact, typ string) {
	if src != nil && dst != nil {
		for _, o := range src.Outputs {
			for _, in := range dst.Inputs {
				if (o.Path != "" && o.Path == in.Path) || (o.Name != "" && o.Name == in.Name) {
					lbl := o.Path
					if lbl == "" {
						lbl = o.Name
					}
					t := o.Type
					if t == "" {
						t = in.Type
					}
					return lbl, o.Path, t
				}
			}
		}
		if len(src.Outputs) > 0 {
			o := src.Outputs[0]
			lbl := o.Path
			if lbl == "" {
				lbl = o.Name
			}
			return lbl, o.Path, o.Type
		}
	}
	return "depends_on", "", "control"
}

// Validate checks unique node IDs, valid dependencies/edges, and acyclicity.
func (d *DAG) Validate() error {
	if d == nil {
		return errors.New("dag is nil")
	}
	seen := map[string]bool{}
	for _, n := range d.Nodes {
		if strings.TrimSpace(n.ID) == "" {
			return errors.New("dag node has empty id")
		}
		if seen[n.ID] {
			return fmt.Errorf("duplicate dag node id %q", n.ID)
		}
		seen[n.ID] = true
	}
	for _, n := range d.Nodes {
		for _, dep := range n.DependsOn {
			if !seen[dep] {
				return fmt.Errorf("node %q depends on unknown node %q", n.ID, dep)
			}
		}
	}
	for _, e := range d.Edges {
		if !seen[e.From] || !seen[e.To] {
			return fmt.Errorf("edge %q references unknown node (%q -> %q)", e.ID, e.From, e.To)
		}
	}
	if _, err := d.TopologicalOrder(); err != nil {
		return err
	}
	return nil
}

// TopologicalOrder returns nodes in deterministic execution order, or an
// error if the graph contains a cycle.
func (d *DAG) TopologicalOrder() ([]*Node, error) {
	inDeg := make(map[string]int, len(d.Nodes))
	adj := make(map[string][]string, len(d.Nodes))
	orderIdx := make(map[string]int, len(d.Nodes))
	for i, n := range d.Nodes {
		inDeg[n.ID] = 0
		orderIdx[n.ID] = i
	}
	for _, n := range d.Nodes {
		seenDep := map[string]bool{}
		for _, dep := range n.DependsOn {
			if seenDep[dep] {
				continue
			}
			seenDep[dep] = true
			if _, ok := inDeg[dep]; !ok {
				return nil, fmt.Errorf("node %q depends on unknown node %q", n.ID, dep)
			}
			adj[dep] = append(adj[dep], n.ID)
			inDeg[n.ID]++
		}
	}
	var ready []*Node
	for _, n := range d.Nodes {
		if inDeg[n.ID] == 0 {
			ready = append(ready, n)
		}
	}
	var result []*Node
	for len(ready) > 0 {
		sort.Slice(ready, func(i, j int) bool { return orderIdx[ready[i].ID] < orderIdx[ready[j].ID] })
		cur := ready[0]
		ready = ready[1:]
		result = append(result, cur)
		for _, nxtID := range adj[cur.ID] {
			inDeg[nxtID]--
			if inDeg[nxtID] == 0 {
				ready = append(ready, d.Node(nxtID))
			}
		}
	}
	if len(result) != len(d.Nodes) {
		var stuck []string
		for _, n := range d.Nodes {
			if inDeg[n.ID] > 0 {
				stuck = append(stuck, n.ID)
			}
		}
		return nil, fmt.Errorf("dag contains a cycle among: %s", strings.Join(stuck, ", "))
	}
	return result, nil
}

// RefreshMetrics recalculates DAGMetrics and derived node fields.
func (d *DAG) RefreshMetrics() {
	if d.SchemaVersion == "" {
		d.SchemaVersion = SchemaVersion
	}
	if d.Envelope != nil && d.EnvelopeID == "" {
		d.EnvelopeID = d.Envelope.ID
	}
	counts := map[string]int{}
	m := DAGMetrics{
		TotalNodes: len(d.Nodes),
		TierCounts: counts,
	}
	compilable := 0
	compiled := 0
	for _, n := range d.Nodes {
		if n.EnvelopeID == "" && d.EnvelopeID != "" {
			n.EnvelopeID = d.EnvelopeID
		}
		n.SyncDerived()
		counts[string(n.Tier)]++
		if n.Fused {
			m.FusedNodeCount++
		}
		if n.Tier != TierHuman {
			compilable++
			if IsCompiledScriptTier(n.Tier) || n.Tier == TierLocalLLM {
				compiled++
			}
		}
		m.TotalHits += n.Stats.Hits
		m.TotalMisses += n.Stats.Misses
		m.TotalShadowChecks += n.Stats.ShadowChecks
		m.TotalTokensSaved += n.Stats.TokensSaved
		m.TotalSavingsUSD += n.Stats.SavingsUSD
	}
	m.TotalSavingsUSD = math.Round(m.TotalSavingsUSD*1e6) / 1e6
	if compilable > 0 {
		m.CompilationRatio = math.Round((float64(compiled)/float64(compilable))*1000) / 1000
	}
	d.Metrics = m
}

// ExportJSON marshals the DAG into the canonical dag.v1 JSON document
// consumed by Interactive DAG Studio and CLI tooling.
func (d *DAG) ExportJSON() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	d.RebuildEdges()
	d.RefreshMetrics()
	return json.MarshalIndent(d, "", "  ")
}

// ParseDAGJSON loads a dag.v1 JSON document.
func ParseDAGJSON(raw []byte) (*DAG, error) {
	var d DAG
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("invalid dag json: %w", err)
	}
	if d.SchemaVersion == "" {
		d.SchemaVersion = SchemaVersion
	}
	for _, n := range d.Nodes {
		n.SyncDerived()
	}
	d.RebuildEdges()
	d.RefreshMetrics()
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return &d, nil
}

// ExportYAML serializes the DAG as clean YAML via pyyaml.
func (d *DAG) ExportYAML() (string, error) {
	raw, err := d.ExportJSON()
	if err != nil {
		return "", err
	}
	v, err := pyjson.Loads(string(raw))
	if err != nil {
		return "", err
	}
	out, why := pyyaml.SafeDumpWide(v, 100)
	if why != nil {
		return "", fmt.Errorf("yaml export refused: %s", why.Why)
	}
	return out, nil
}

// ExportDOT renders the DAG in Graphviz DOT format with tier colors,
// badges, edge labels, and per-node savings.
func (d *DAG) ExportDOT() string {
	d.RebuildEdges()
	d.RefreshMetrics()
	var b strings.Builder
	name := d.Name
	if name == "" {
		name = d.ID
	}
	if name == "" {
		name = "daisugi_dag"
	}
	fmt.Fprintf(&b, "digraph %q {\n", name)
	b.WriteString("  rankdir=LR;\n")
	b.WriteString("  node [shape=box, style=\"rounded,filled\", fontname=\"monospace\"];\n")
	for _, n := range d.Nodes {
		lbl := n.Label
		if lbl == "" {
			lbl = n.ID
		}
		detail := fmt.Sprintf("%s\\n[%s]", lbl, n.TierBadge)
		if n.Stats.SavingsUSD > 0 {
			detail += fmt.Sprintf("\\nsaved $%.4f (%d tok)", n.Stats.SavingsUSD, n.Stats.TokensSaved)
		}
		if n.Fused && n.Fusion != nil {
			detail += fmt.Sprintf("\\nfused(%s)", strings.Join(n.Fusion.OriginalNodeIDs, "+"))
		}
		fmt.Fprintf(&b, "  %q [label=%q, fillcolor=%q];\n", n.ID, detail, tierColor(n.Tier))
	}
	for _, e := range d.Edges {
		if e.Label != "" {
			fmt.Fprintf(&b, "  %q -> %q [label=%q];\n", e.From, e.To, e.Label)
		} else {
			fmt.Fprintf(&b, "  %q -> %q;\n", e.From, e.To)
		}
	}
	b.WriteString("}\n")
	return b.String()
}

func tierColor(t CompileTier) string {
	switch t {
	case TierFrontier:
		return "#fde2e4"
	case TierLocalLLM:
		return "#fff1d0"
	case TierCPUARC:
		return "#d8f3dc"
	case TierPlainScript:
		return "#b7e4c7"
	case TierFusedScript:
		return "#95d5b2"
	case TierHuman:
		return "#cfe2ff"
	default:
		return "#f1f3f5"
	}
}

// Clone returns a deep copy of the DAG (including node/envelope pointers).
func (d *DAG) Clone() *DAG {
	if d == nil {
		return nil
	}
	raw, _ := json.Marshal(d)
	var cp DAG
	_ = json.Unmarshal(raw, &cp)
	if d.Envelope != nil {
		envCopy := *d.Envelope
		cp.Envelope = &envCopy
	}
	for i, n := range d.Nodes {
		if i < len(cp.Nodes) {
			if n.Envelope != nil {
				ec := *n.Envelope
				cp.Nodes[i].Envelope = &ec
			}
			for j := range n.TierHistory {
				if j < len(cp.Nodes[i].TierHistory) && n.TierHistory[j].PrevScript != nil {
					sc := *n.TierHistory[j].PrevScript
					cp.Nodes[i].TierHistory[j].PrevScript = &sc
				}
			}
		}
	}
	return &cp
}

func nowRFC3339(clock func() time.Time) string {
	if clock == nil {
		return time.Now().UTC().Format(time.RFC3339Nano)
	}
	return clock().UTC().Format(time.RFC3339Nano)
}
