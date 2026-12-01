package dagcompile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/verify"
)

// NodeInput is the runtime input payload handed to a DAG node.
type NodeInput struct {
	SystemPrompt string         `json:"system_prompt,omitempty"`
	UserText     string         `json:"user_text"`
	Params       map[string]any `json:"params,omitempty"`
}

// NodeOutput is the runtime output returned by a DAG node.
type NodeOutput struct {
	Text      string               `json:"text"`
	ToolCalls []allotment.ToolCall `json:"tool_calls,omitempty"`
	TokensIn  int                  `json:"tokens_in,omitempty"`
	TokensOut int                  `json:"tokens_out,omitempty"`
	CostUSD   float64              `json:"cost_usd,omitempty"`
	Waiting   bool                 `json:"waiting,omitempty"`
}

func (o NodeOutput) answer() allotment.Answer {
	ti, to := o.TokensIn, o.TokensOut
	return allotment.Answer{
		Output:    o.Text,
		ToolCalls: o.ToolCalls,
		TokensIn:  &ti,
		TokensOut: &to,
	}
}

// FallbackRunner executes a node at its higher tier (original model or
// local LLM) during fallback recovery or Simplex 1-in-N shadow checks.
type FallbackRunner func(ctx context.Context, node *Node, input NodeInput) (NodeOutput, error)

// SupervisorConfig configures the Simplex runtime supervisor.
type SupervisorConfig struct {
	// ShadowEvery checks the 1st compiled call and every N-th call after it
	// against FallbackRunner (default 20).
	ShadowEvery int
	// Window is the sliding window of recent shadow/fallback verdicts used
	// to decide Simplex auto-demotion (default 10).
	Window int
	// StructuredBar is the required pass rate for structured outputs (default 1.0).
	StructuredBar float64
	// ProseBar is the required pass rate for prose outputs (default 0.9).
	ProseBar float64
	// EstTokensPerCall estimates tokens saved per $0 compiled hit when
	// higher-tier token count is unavailable (default 1200).
	EstTokensPerCall int64
	// EstFrontierPricePerMTok estimates USD saved per 1M tokens (default 3.0).
	EstFrontierPricePerMTok float64
	// Sandbox executes compiled scripts offline (defaults to DefaultSandbox).
	Sandbox *callimprove.Sandbox
	// Embedder matches Tier 2 CPU-ARC lookup keys (defaults to LexicalEmbedder).
	Embedder callimprove.Embedder
	// Extractor is an optional small model fallback for Tier 2 parameter extraction.
	Extractor callimprove.ModelClient
	// FallbackRunner executes uncompiled / higher-rung / shadow checks.
	FallbackRunner FallbackRunner
	// Envelope optionally re-verifies node contract ceilings before execution.
	Envelope *verify.Envelope
	// Z3TimeoutMs bounds optional runtime Z3 checks.
	Z3TimeoutMs int
	// Clock overrides time.Now in tests.
	Clock func() time.Time
}

// DeoptimizationEvent records one Simplex automatic demotion or unfold.
type DeoptimizationEvent struct {
	At          string      `json:"at"`
	NodeID      string      `json:"node_id"`
	FromTier    CompileTier `json:"from_tier"`
	ToTier      CompileTier `json:"to_tier"`
	UnfoldedIDs []string    `json:"unfolded_ids,omitempty"`
	Reason      string      `json:"reason"`
}

// ExecResult summarizes one supervised node execution.
type ExecResult struct {
	NodeID        string               `json:"node_id"`
	ExecutedTier  CompileTier          `json:"executed_tier"`
	Output        NodeOutput           `json:"output"`
	UsedFallback  bool                 `json:"used_fallback,omitempty"`
	PassThrough   bool                 `json:"pass_through,omitempty"`
	ShadowChecked bool                 `json:"shadow_checked,omitempty"`
	ShadowPassed  bool                 `json:"shadow_passed,omitempty"`
	Deoptimized   bool                 `json:"deoptimized,omitempty"`
	DeoptEvent    *DeoptimizationEvent `json:"deopt_event,omitempty"`
	SavingsUSD    float64              `json:"savings_usd,omitempty"`
}

// DAGRunResult summarizes a whole-DAG supervised execution.
type DAGRunResult struct {
	DAGID           string                `json:"dag_id"`
	Status          string                `json:"status"` // "succeeded", "waiting", "failed"
	NodeResults     []ExecResult          `json:"node_results"`
	WaitingNodeIDs  []string              `json:"waiting_node_ids,omitempty"`
	Deoptimizations []DeoptimizationEvent `json:"deoptimizations,omitempty"`
	TotalSavingsUSD float64               `json:"total_savings_usd"`
}

// Supervisor wraps DAG execution with Simplex runtime assurance: compiled
// scripts execute first under SHA-256 + purity + bwrap isolation, 1-in-N
// calls are shadow-checked against the higher rung, and drift or schema
// failures automatically unfold/demote the node back up the ladder.
type Supervisor struct {
	cfg    SupervisorConfig
	mu     sync.Mutex
	events []DeoptimizationEvent
}

// NewSupervisor creates a thread-safe Simplex supervisor.
func NewSupervisor(cfg SupervisorConfig) *Supervisor {
	if cfg.ShadowEvery <= 0 {
		cfg.ShadowEvery = callimprove.DefaultShadowEvery
	}
	if cfg.Window <= 0 {
		cfg.Window = callimprove.DefaultWindow
	}
	if cfg.StructuredBar <= 0 {
		cfg.StructuredBar = callimprove.StructuredBar
	}
	if cfg.ProseBar <= 0 {
		cfg.ProseBar = callimprove.ProseBar
	}
	if cfg.EstTokensPerCall <= 0 {
		cfg.EstTokensPerCall = 1200
	}
	if cfg.EstFrontierPricePerMTok <= 0 {
		cfg.EstFrontierPricePerMTok = DefaultFrontierPricePerMTok
	}
	if cfg.Sandbox == nil {
		cfg.Sandbox = callimprove.DefaultSandbox()
	}
	if cfg.Embedder == nil {
		cfg.Embedder = callimprove.LexicalEmbedder{}
	}
	if cfg.Z3TimeoutMs <= 0 {
		cfg.Z3TimeoutMs = DefaultZ3TimeoutMs
	}
	return &Supervisor{cfg: cfg}
}

// Events returns a snapshot of all Simplex deoptimization events observed.
func (s *Supervisor) Events() []DeoptimizationEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]DeoptimizationEvent(nil), s.events...)
}

// ExecuteNode runs one node in dag under Simplex supervision.
func (s *Supervisor) ExecuteNode(ctx context.Context, dag *DAG, nodeID string, input NodeInput) (ExecResult, error) {
	s.mu.Lock()
	node := dag.Node(nodeID)
	if node == nil {
		s.mu.Unlock()
		return ExecResult{}, fmt.Errorf("node %q not found in dag %q", nodeID, dag.ID)
	}
	tier := node.Tier
	kind := node.Kind
	outputKind := node.OutputKind
	outputSchema := node.OutputSchema
	var scriptCopy *CompiledScript
	if node.Script != nil {
		sc := *node.Script
		scriptCopy = &sc
	}
	nodeSnap := *node
	parentEnv := s.cfg.Envelope
	if parentEnv == nil {
		parentEnv = dag.Envelope
	}
	s.mu.Unlock()

	res := ExecResult{
		NodeID:       nodeID,
		ExecutedTier: tier,
	}

	if kind == KindHuman || tier == TierHuman {
		res.Output = NodeOutput{Waiting: true}
		return res, nil
	}
	if input.SystemPrompt == "" {
		input.SystemPrompt = nodeSnap.Prompt
	}

	// Optional runtime Z3 contract envelope re-check before execution.
	if parentEnv != nil && nodeSnap.Envelope != nil {
		strict := verify.ResolveStrict(nil, *parentEnv)
		holds, err := verify.CheckEnvelopeSubsumes(*parentEnv, *nodeSnap.Envelope, s.cfg.Z3TimeoutMs, strict)
		if err != nil || !holds {
			return res, fmt.Errorf("runtime envelope violation on node %q (fail closed)", nodeID)
		}
	}

	// Uncompiled frontier/local LLM tiers run via FallbackRunner directly.
	if !IsCompiledScriptTier(tier) {
		if s.cfg.FallbackRunner == nil {
			return res, fmt.Errorf("node %q at tier %s requires FallbackRunner", nodeID, tier)
		}
		out, err := s.cfg.FallbackRunner(ctx, &nodeSnap, input)
		if err != nil {
			return res, err
		}
		res.Output = out
		s.mu.Lock()
		if cur := dag.Node(nodeID); cur != nil {
			cur.Stats.Hits++
			if tier == TierLocalLLM {
				toks := int64(out.TokensIn + out.TokensOut)
				if toks <= 0 {
					toks = s.cfg.EstTokensPerCall
				}
				saved := (float64(toks) / 1_000_000.0) * math.Max(0, s.cfg.EstFrontierPricePerMTok-DefaultLocalPricePerMTok)
				cur.Stats.SavingsUSD = round6(cur.Stats.SavingsUSD + saved)
				res.SavingsUSD = round6(saved)
			}
			dag.RefreshMetrics()
		}
		s.mu.Unlock()
		return res, nil
	}

	// Compiled script tier (cpu_arc, plain_script, fused_script):
	// Run compiled script first inside offline sandbox.
	scriptOut, passThrough, scriptErr := s.runCompiledScript(ctx, scriptCopy, outputSchema, input)

	if passThrough {
		// ADR-0036 point 4: low-similarity lookup miss passes through cleanly
		// to higher rung without counting as a miss or demoting.
		if s.cfg.FallbackRunner == nil {
			return res, fmt.Errorf("node %q lookup pass-through requires FallbackRunner", nodeID)
		}
		out, err := s.cfg.FallbackRunner(ctx, &nodeSnap, input)
		if err != nil {
			return res, err
		}
		res.PassThrough = true
		res.UsedFallback = true
		res.ExecutedTier = higherRungTier(tier)
		res.Output = out
		return res, nil
	}

	if scriptErr != nil {
		// Runtime script/schema failure: fall back once to higher rung AND
		// count a miss in the Simplex sliding window!
		res.UsedFallback = true
		if s.cfg.FallbackRunner == nil {
			ev := s.recordVerdictLocked(dag, nodeID, outputKind, false, true, "script failure: "+scriptErr.Error())
			if ev != nil {
				res.Deoptimized = true
				res.DeoptEvent = ev
			}
			return res, scriptErr
		}
		fbOut, fbErr := s.cfg.FallbackRunner(ctx, &nodeSnap, input)
		ev := s.recordVerdictLocked(dag, nodeID, outputKind, false, true, "script failure: "+scriptErr.Error())
		if ev != nil {
			res.Deoptimized = true
			res.DeoptEvent = ev
		}
		if fbErr != nil {
			return res, fbErr
		}
		res.Output = fbOut
		return res, nil
	}

	// Compiled script succeeded! Record hit & savings, and check whether
	// this call is selected for a 1-in-N Simplex shadow check.
	var shouldShadow bool
	s.mu.Lock()
	if cur := dag.Node(nodeID); cur != nil {
		cur.Stats.Hits++
		toks := s.cfg.EstTokensPerCall
		saved := round6((float64(toks) / 1_000_000.0) * s.cfg.EstFrontierPricePerMTok)
		cur.Stats.TokensSaved += toks
		cur.Stats.SavingsUSD = round6(cur.Stats.SavingsUSD + saved)
		res.SavingsUSD = saved
		shouldShadow = s.cfg.FallbackRunner != nil && (cur.Stats.Hits == 1 || cur.Stats.Hits%s.cfg.ShadowEvery == 0)
		dag.RefreshMetrics()
	}
	s.mu.Unlock()

	res.Output = scriptOut

	if shouldShadow {
		res.ShadowChecked = true
		origOut, origErr := s.cfg.FallbackRunner(ctx, &nodeSnap, input)
		if origErr == nil {
			cmpKind := outputKind
			if cmpKind == "" {
				cmpKind = callimprove.AnswerKind(origOut.answer())
			}
			pass := callimprove.CompareAnswers(cmpKind, origOut.answer(), scriptOut.answer()).Pass
			res.ShadowPassed = pass
			reason := ""
			if !pass {
				reason = fmt.Sprintf("shadow drift detected on node %q at tier %s", nodeID, tier)
			}
			ev := s.recordVerdictLocked(dag, nodeID, cmpKind, pass, false, reason)
			if ev != nil {
				res.Deoptimized = true
				res.DeoptEvent = ev
			}
		}
	}

	return res, nil
}

func (s *Supervisor) runCompiledScript(ctx context.Context, sc *CompiledScript, outputSchema map[string]any, input NodeInput) (NodeOutput, bool, error) {
	if sc == nil || sc.Source == "" {
		return NodeOutput{}, false, errors.New("missing compiled script source")
	}
	if err := callimprove.VerifyScriptDigest(sc.Source, sc.SHA256); err != nil {
		return NodeOutput{}, false, err
	}
	if err := callimprove.CheckScriptPurity(sc.Source); err != nil {
		return NodeOutput{}, false, err
	}
	body, _ := json.Marshal(map[string]any{
		"model": "script",
		"messages": []map[string]string{
			{"role": "system", "content": input.SystemPrompt},
			{"role": "user", "content": input.UserText},
		},
	})
	art := &callimprove.ScriptArtifact{
		Form:   sc.Form,
		SHA256: sc.SHA256,
		Params: sc.Params,
		Schema: sc.Schema,
		Lookup: sc.Lookup,
		Source: sc.Source,
	}
	// If explicit params were passed directly, run the sandbox directly.
	var ans allotment.Answer
	if len(input.Params) > 0 && input.UserText == "" {
		a, err := s.cfg.Sandbox.RunScript(ctx, sc.Source, sc.SHA256, input.Params)
		if err != nil {
			return NodeOutput{}, false, err
		}
		ans = a
	} else {
		outcome := callimprove.ExecuteScriptArtifact(ctx, s.cfg.Sandbox, s.cfg.Embedder, s.cfg.Extractor, art, sc.Source, body)
		if outcome.PassThrough {
			return NodeOutput{}, true, nil
		}
		if outcome.Err != "" {
			return NodeOutput{}, false, errors.New(outcome.Err)
		}
		ans = outcome.Answer
	}

	// Enforce declared node output JSON schema fail-closed.
	if len(outputSchema) > 0 {
		var decoded any
		if err := json.Unmarshal([]byte(ans.Output), &decoded); err != nil {
			return NodeOutput{}, false, fmt.Errorf("output schema check: invalid JSON: %w", err)
		}
		if err := callimprove.ValidateSchema(outputSchema, decoded); err != nil {
			return NodeOutput{}, false, fmt.Errorf("output schema check: %w", err)
		}
	}

	return NodeOutput{
		Text:      ans.Output,
		ToolCalls: ans.ToolCalls,
	}, false, nil
}

func (s *Supervisor) recordVerdictLocked(dag *DAG, nodeID, outputKind string, pass, isFallback bool, missReason string) *DeoptimizationEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := dag.Node(nodeID)
	if cur == nil {
		return nil
	}
	if isFallback {
		cur.Stats.Fallbacks++
		cur.Stats.Misses++
	} else {
		cur.Stats.ShadowChecks++
		if pass {
			cur.Stats.ShadowPasses++
		} else {
			cur.Stats.ShadowMisses++
			cur.Stats.Misses++
		}
	}
	cur.Stats.RecentVerdicts = append(cur.Stats.RecentVerdicts, pass)
	if len(cur.Stats.RecentVerdicts) > s.cfg.Window {
		cur.Stats.RecentVerdicts = cur.Stats.RecentVerdicts[len(cur.Stats.RecentVerdicts)-s.cfg.Window:]
	}

	bar := s.cfg.ProseBar
	if outputKind == "" || outputKind == callimprove.Structured {
		bar = s.cfg.StructuredBar
	}
	allowed := int(math.Floor((1-bar)*float64(s.cfg.Window) + 1e-9))
	misses := 0
	for _, ok := range cur.Stats.RecentVerdicts {
		if !ok {
			misses++
		}
	}
	if misses <= allowed {
		dag.RefreshMetrics()
		return nil
	}
	reason := fmt.Sprintf("%s (%d miss(es) in last %d checks; bar %.0f%% allows %d)", missReason, misses, len(cur.Stats.RecentVerdicts), bar*100, allowed)
	ev, err := s.deoptimizeLocked(dag, cur, reason)
	if err != nil {
		return nil
	}
	s.events = append(s.events, *ev)
	return ev
}

// DeoptimizeNode manually or automatically deoptimizes a node up one tier
// on the ladder. If the node is a Tier 4 fused script, it first unfolds
// the compound node back into its original constituent nodes.
func (s *Supervisor) DeoptimizeNode(dag *DAG, nodeID, reason string) (*DeoptimizationEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := dag.Node(nodeID)
	if cur == nil {
		return nil, fmt.Errorf("node %q not found", nodeID)
	}
	ev, err := s.deoptimizeLocked(dag, cur, reason)
	if err != nil {
		return nil, err
	}
	s.events = append(s.events, *ev)
	return ev, nil
}

func (s *Supervisor) deoptimizeLocked(dag *DAG, node *Node, reason string) (*DeoptimizationEvent, error) {
	now := nowRFC3339(s.cfg.Clock)
	fromTier := node.Tier

	// Tier 4 fused script: unfold first so individual stages are restored.
	if node.Fused && node.Fusion != nil {
		fusedID := node.ID
		restored, err := UnfoldNode(dag, fusedID)
		if err != nil {
			return nil, err
		}
		ids := make([]string, len(restored))
		for i, rn := range restored {
			ids[i] = rn.ID
			rn.TierHistory = append(rn.TierHistory, TierTransition{
				At:        now,
				Direction: "unfold",
				FromTier:  TierFusedScript,
				ToTier:    rn.Tier,
				Reason:    reason,
			})
			rn.SyncDerived()
		}
		ev := &DeoptimizationEvent{
			At:          now,
			NodeID:      fusedID,
			FromTier:    TierFusedScript,
			ToTier:      restored[0].Tier,
			UnfoldedIDs: ids,
			Reason:      reason,
		}
		dag.RefreshMetrics()
		return ev, nil
	}

	// Demote up one rung along TierHistory (or default ladder step).
	toTier := higherRungTier(fromTier)
	toModel := node.OriginalModel
	var prevScript *CompiledScript
	for i := len(node.TierHistory) - 1; i >= 0; i-- {
		tr := node.TierHistory[i]
		if tr.Direction == "promote" && tr.ToTier == fromTier {
			toTier = tr.FromTier
			if tr.FromModel != "" {
				toModel = tr.FromModel
			}
			prevScript = tr.PrevScript
			break
		}
	}

	node.Tier = toTier
	if !IsCompiledScriptTier(toTier) {
		node.Script = nil
		if toModel != "" {
			node.Model = toModel
		}
	} else {
		node.Script = prevScript
	}
	node.Stats.RecentVerdicts = nil
	node.TierHistory = append(node.TierHistory, TierTransition{
		At:        now,
		Direction: "demote",
		FromTier:  fromTier,
		ToTier:    toTier,
		ToModel:   node.Model,
		Reason:    reason,
	})
	node.SyncDerived()
	dag.RefreshMetrics()

	return &DeoptimizationEvent{
		At:       now,
		NodeID:   node.ID,
		FromTier: fromTier,
		ToTier:   toTier,
		Reason:   reason,
	}, nil
}

func higherRungTier(t CompileTier) CompileTier {
	switch t {
	case TierFusedScript:
		return TierPlainScript
	case TierPlainScript:
		return TierCPUARC
	case TierCPUARC:
		return TierLocalLLM
	case TierLocalLLM:
		return TierFrontier
	default:
		return TierFrontier
	}
}

// ExecuteDAG runs the DAG in topological order under Simplex supervision,
// passing each node's output downstream along edges and pausing at human
// approval gates.
func (s *Supervisor) ExecuteDAG(ctx context.Context, dag *DAG, initialInputs map[string]NodeInput) (*DAGRunResult, error) {
	if err := dag.Validate(); err != nil {
		return nil, err
	}
	order, err := dag.TopologicalOrder()
	if err != nil {
		return nil, err
	}
	runRes := &DAGRunResult{
		DAGID:  dag.ID,
		Status: "succeeded",
	}
	outputs := map[string]NodeOutput{}
	blocked := map[string]bool{}

	for _, n := range order {
		// Skip nodes whose upstream is waiting or failed.
		depBlocked := false
		for _, dep := range n.DependsOn {
			if blocked[dep] {
				depBlocked = true
				break
			}
		}
		if depBlocked {
			blocked[n.ID] = true
			continue
		}
		in := initialInputs[n.ID]
		if in.UserText == "" && len(in.Params) == 0 && len(n.DependsOn) > 0 {
			// Feed upstream node's output text into downstream node.
			if up, ok := outputs[n.DependsOn[0]]; ok {
				in.UserText = up.Text
			}
		}
		if in.SystemPrompt == "" {
			in.SystemPrompt = n.Prompt
		}
		er, eerr := s.ExecuteNode(ctx, dag, n.ID, in)
		runRes.NodeResults = append(runRes.NodeResults, er)
		runRes.TotalSavingsUSD = round6(runRes.TotalSavingsUSD + er.SavingsUSD)
		if er.DeoptEvent != nil {
			runRes.Deoptimizations = append(runRes.Deoptimizations, *er.DeoptEvent)
		}
		if eerr != nil {
			runRes.Status = "failed"
			blocked[n.ID] = true
			return runRes, eerr
		}
		if er.Output.Waiting {
			if runRes.Status == "succeeded" {
				runRes.Status = "waiting"
			}
			runRes.WaitingNodeIDs = append(runRes.WaitingNodeIDs, n.ID)
			blocked[n.ID] = true
			continue
		}
		outputs[n.ID] = er.Output
	}
	return runRes, nil
}

func round6(x float64) float64 {
	return math.Round(x*1e6) / 1e6
}
