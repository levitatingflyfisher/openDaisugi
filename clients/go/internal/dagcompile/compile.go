package dagcompile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/garden"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/verify"
)

const (
	// DefaultMinRuns is the default number of stored executions needed
	// before a node is eligible for compilation.
	DefaultMinRuns = 5
	// DefaultMinVariants is the default minimum number of held-out mutated
	// variants that must pass before a promotion is admitted.
	DefaultMinVariants = 3
	// DefaultFrontierPricePerMTok is the default USD estimate per 1M tokens
	// for frontier models when execution records omit explicit CostUSD.
	DefaultFrontierPricePerMTok = 3.0
	// DefaultLocalPricePerMTok is the default USD estimate per 1M tokens
	// for smaller/local models.
	DefaultLocalPricePerMTok = 0.2
	// DefaultZ3TimeoutMs bounds each Z3 subsumption check.
	DefaultZ3TimeoutMs = 500
)

// ExecutionRecord is one historical execution of a DAG node (sourced from
// a job run record, allotment door call log, or pathway trace).
type ExecutionRecord struct {
	RunID        string               `json:"run_id,omitempty"`
	Timestamp    time.Time            `json:"timestamp"`
	SystemPrompt string               `json:"system_prompt,omitempty"`
	UserInput    string               `json:"user_input"`
	Output       string               `json:"output"`
	ToolCalls    []allotment.ToolCall `json:"tool_calls,omitempty"`
	Model        string               `json:"model,omitempty"`
	Route        string               `json:"route,omitempty"`
	Seconds      float64              `json:"seconds,omitempty"`
	TokensIn     int                  `json:"tokens_in,omitempty"`
	TokensOut    int                  `json:"tokens_out,omitempty"`
	CostUSD      float64              `json:"cost_usd,omitempty"`
	Fenced       bool                 `json:"fenced,omitempty"`
}

func (r ExecutionRecord) answer() allotment.Answer {
	ti, to := r.TokensIn, r.TokensOut
	return allotment.Answer{
		Output:    r.Output,
		ToolCalls: r.ToolCalls,
		TokensIn:  &ti,
		TokensOut: &to,
	}
}

func (r ExecutionRecord) requestBody(model string) []byte {
	if model == "" {
		model = r.Model
	}
	if model == "" {
		model = "default"
	}
	msgs := make([]map[string]string, 0, 2)
	if strings.TrimSpace(r.SystemPrompt) != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": r.SystemPrompt})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": r.UserInput})
	b, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": msgs,
	})
	return b
}

// CompileOptions configures the unified node & DAG compiler.
type CompileOptions struct {
	// TargetTier optionally stops promotion once the node reaches this tier.
	// Empty compiles as far down the 5-tier ladder as verifiably possible.
	TargetTier CompileTier
	// Ladder is the ordered model ladder (largest/frontier first) for Tier 1.
	Ladder []callimprove.Rung
	// Replayer replays stored & variant prompts against a smaller Ladder rung.
	Replayer func(callimprove.Rung) (callimprove.Replayer, error)
	// Oracle is the replayer of a node's own model, which labels the
	// held-out variants (callimprove.LabelVariant). nil looks for the
	// model on the Ladder.
	Oracle func(model string) (callimprove.Replayer, error)
	// Builder is the provider-agnostic HTTP-wire model client used to
	// synthesize pure-stdlib Python CPU-ARC or plain scripts (Tier 2 / Tier 3).
	Builder     callimprove.ModelClient
	BuilderInfo *callimprove.Rung
	// Extractor is an optional small model fallback for Tier 2 parameter extraction.
	Extractor     callimprove.ModelClient
	ExtractorInfo *callimprove.Rung
	// Embedder builds the irreversible lookup key for Tier 2 CPU-ARC scripts
	// (defaults to callimprove.LexicalEmbedder{}).
	Embedder callimprove.Embedder
	// Sandbox executes synthesized scripts offline (defaults to DefaultSandbox
	// with bwrap + AST check + rlimits).
	Sandbox *callimprove.Sandbox
	// Envelope is the parent Z3 authorization ceiling.
	Envelope *verify.Envelope
	// Strict controls Z3 subsumption strictness; nil uses ResolveStrict.
	Strict *bool
	// Z3TimeoutMs bounds each Z3 check (default 500).
	Z3TimeoutMs int
	// MinRuns is the minimum history count before compiling (default 5).
	MinRuns int
	// MinVariants is the minimum mutated held-out variants required (default 3).
	MinVariants int
	// AllowFenced permits compiling records marked fenced (default false unless
	// caller is itself verified fenced).
	AllowFenced bool
	// FrontierPricePerMTok and LocalPricePerMTok estimate savings when records
	// do not carry explicit CostUSD.
	FrontierPricePerMTok float64
	LocalPricePerMTok    float64
	// Fuse controls whether CompileDAG also runs Tier 4 DAG fusion after
	// node compilation.
	Fuse bool
	// Clock overrides time.Now in tests.
	Clock func() time.Time
}

func (o CompileOptions) normalized() CompileOptions {
	if o.MinRuns <= 0 {
		o.MinRuns = DefaultMinRuns
	}
	if o.MinVariants <= 0 {
		o.MinVariants = DefaultMinVariants
	}
	if o.Z3TimeoutMs <= 0 {
		o.Z3TimeoutMs = DefaultZ3TimeoutMs
	}
	if o.Sandbox == nil {
		o.Sandbox = callimprove.DefaultSandbox()
	}
	if o.Embedder == nil {
		o.Embedder = callimprove.LexicalEmbedder{}
	}
	if o.FrontierPricePerMTok <= 0 {
		o.FrontierPricePerMTok = DefaultFrontierPricePerMTok
	}
	if o.LocalPricePerMTok <= 0 {
		o.LocalPricePerMTok = DefaultLocalPricePerMTok
	}
	return o
}

// NodeCompileResult describes the outcome of compiling one node.
type NodeCompileResult struct {
	NodeID           string                `json:"node_id"`
	FromTier         CompileTier           `json:"from_tier"`
	ToTier           CompileTier           `json:"to_tier"`
	Promoted         bool                  `json:"promoted"`
	Skipped          bool                  `json:"skipped,omitempty"`
	NearRepeat       bool                  `json:"near_repeat,omitempty"`
	OutputKind       string                `json:"output_kind,omitempty"`
	SampleScore      *callimprove.SetScore `json:"sample_score,omitempty"`
	VariantScore     *callimprove.SetScore `json:"variant_score,omitempty"`
	EstimatedSaveUSD float64               `json:"estimated_save_usd,omitempty"`
	Reason           string                `json:"reason"`
}

// CompileReport summarizes a whole-DAG compilation + optional fusion pass.
type CompileReport struct {
	DAGID         string              `json:"dag_id"`
	NodeResults   []NodeCompileResult `json:"node_results"`
	Fusion        *FusionReport       `json:"fusion,omitempty"`
	PromotedCount int                 `json:"promoted_count"`
	FusedCount    int                 `json:"fused_count"`
}

// CompileNode runs the unified promotion pipeline for a single DAG node
// (job step, pathway step, or door call step). It progresses down the
// ladder from frontier -> local_llm -> cpu_arc / plain_script while
// enforcing determinism, Z3 envelope subsumption, pure-stdlib AST/bwrap
// sandboxing, and held-out variant checks.
func CompileNode(ctx context.Context, node *Node, history []ExecutionRecord, opts CompileOptions) (*NodeCompileResult, error) {
	if node == nil {
		return nil, errors.New("node is nil")
	}
	o := opts.normalized()
	node.SyncDerived()

	res := &NodeCompileResult{
		NodeID:   node.ID,
		FromTier: node.Tier,
		ToTier:   node.Tier,
	}

	if node.Kind == KindHuman || node.Tier == TierHuman {
		res.Skipped = true
		res.Reason = "human node stays human"
		return res, nil
	}
	if len(node.Tools) > 0 {
		res.Skipped = true
		res.Reason = "node uses external tools and stays uncompiled"
		return res, nil
	}
	if node.RedoTarget != "" {
		res.Skipped = true
		res.Reason = "node participates in an on_fail redo loop"
		return res, nil
	}
	if node.Tier == TierPlainScript || node.Tier == TierFusedScript {
		res.Skipped = true
		res.Reason = fmt.Sprintf("node already at %s", node.Tier)
		return res, nil
	}
	if len(history) < o.MinRuns {
		res.Skipped = true
		res.Reason = fmt.Sprintf("%d of %d runs needed", len(history), o.MinRuns)
		return res, nil
	}
	if !o.AllowFenced {
		for _, h := range history {
			if h.Fenced {
				res.Skipped = true
				res.Reason = "history came from a fenced caller"
				return res, nil
			}
		}
	}

	// Sort newest first (matching callimprove).
	ordered := append([]ExecutionRecord(nil), history...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].Timestamp.After(ordered[j].Timestamp)
	})

	// Determine output kind (Structured vs Prose) and verify determinism
	// on identical inputs (near-repeats with distinct inputs are allowed!).
	kind := callimprove.Structured
	for _, h := range ordered {
		if callimprove.AnswerKind(h.answer()) == callimprove.Prose {
			kind = callimprove.Prose
		}
	}
	node.OutputKind = kind
	res.OutputKind = kind

	seenInputs := map[string]allotment.Answer{}
	for _, h := range ordered {
		key := h.SystemPrompt + "\x00" + h.UserInput
		ans := h.answer()
		if prev, ok := seenInputs[key]; ok {
			if !callimprove.CompareAnswers(kind, prev, ans).Pass {
				res.Reason = "non-deterministic: identical inputs gave different outputs"
				return res, nil
			}
			continue
		}
		seenInputs[key] = ans
	}
	res.NearRepeat = len(seenInputs) > 1

	// Fail closed on Z3 envelope ceiling before spending any compilation tokens.
	if err := checkNodeEnvelopeCeiling(node, o); err != nil {
		res.Reason = "envelope refused compilation: " + err.Error()
		return res, nil
	}

	// Tier 0 -> Tier 1 (frontier -> local_llm) if requested or when ladder is configured.
	if node.Tier == TierFrontier && (o.TargetTier == "" || TierRank(o.TargetTier) >= TierRank(TierLocalLLM)) {
		if len(o.Ladder) > 0 && o.Replayer != nil {
			promoted, sample, variants, why, err := tryLocalLLMPromotion(ctx, node, ordered, kind, o)
			if err != nil {
				return res, err
			}
			if sample != nil {
				res.SampleScore = sample
				res.VariantScore = variants
			}
			if promoted {
				res.Promoted = true
				res.ToTier = node.Tier
				res.Reason = why
				res.EstimatedSaveUSD = estimateBatchSavings(ordered, o.FrontierPricePerMTok, o.LocalPricePerMTok)
			} else if o.TargetTier == TierLocalLLM {
				res.Reason = why
				return res, nil
			}
		}
	}
	if o.TargetTier == TierLocalLLM {
		return res, nil
	}

	// Tier 0/1/2 -> Tier 2 (cpu_arc) or Tier 3 (plain_script) via provider-agnostic Builder.
	wantScript := o.TargetTier == "" || o.TargetTier == TierCPUARC || o.TargetTier == TierPlainScript || o.TargetTier == TierFusedScript
	if wantScript && o.Builder != nil && (node.Tier == TierFrontier || node.Tier == TierLocalLLM || node.Tier == TierCPUARC) {
		promoted, sample, variants, why, err := tryScriptPromotion(ctx, node, ordered, kind, o)
		if err != nil {
			return res, err
		}
		if sample != nil {
			res.SampleScore = sample
			res.VariantScore = variants
		}
		if promoted {
			res.Promoted = true
			res.ToTier = node.Tier
			res.Reason = why
			res.EstimatedSaveUSD = estimateBatchSavings(ordered, o.FrontierPricePerMTok, 0)
			return res, nil
		}
		if !res.Promoted {
			res.Reason = why
		}
		return res, nil
	}

	if !res.Promoted && res.Reason == "" {
		res.Skipped = true
		res.Reason = "no eligible lower tier compiler configured"
	}
	return res, nil
}

// CompileDAG compiles every eligible node in topological order, optionally
// runs Tier 4 Z3-verified DAG fusion, and refreshes DAG metrics.
func CompileDAG(ctx context.Context, dag *DAG, histories map[string][]ExecutionRecord, opts CompileOptions) (*CompileReport, error) {
	if err := dag.Validate(); err != nil {
		return nil, err
	}
	o := opts.normalized()
	if o.Envelope == nil && dag.Envelope != nil {
		o.Envelope = dag.Envelope
	}
	order, err := dag.TopologicalOrder()
	if err != nil {
		return nil, err
	}
	rep := &CompileReport{
		DAGID:       dag.ID,
		NodeResults: make([]NodeCompileResult, 0, len(order)),
	}
	for _, n := range order {
		nr, err := CompileNode(ctx, n, histories[n.ID], o)
		if err != nil {
			return rep, err
		}
		rep.NodeResults = append(rep.NodeResults, *nr)
		if nr.Promoted {
			rep.PromotedCount++
		}
	}
	if o.Fuse {
		frep, ferr := FuseDAG(dag, FuseOptions{
			Envelope:    o.Envelope,
			Strict:      o.Strict,
			Z3TimeoutMs: o.Z3TimeoutMs,
			Sandbox:     o.Sandbox,
			Clock:       o.Clock,
		})
		if ferr != nil {
			return rep, ferr
		}
		rep.Fusion = frep
		rep.FusedCount = len(frep.Fused)
	}
	dag.RebuildEdges()
	dag.RefreshMetrics()
	return rep, nil
}

// FromPathwayStore converts healthy pathways in a garden.Store into a DAG
// of KindPathway nodes so the unified compiler can verify, promote, and
// fuse them alongside job steps.
func FromPathwayStore(store garden.Store, env *verify.Envelope) (*DAG, error) {
	all, err := store.ReadAll(func(string) bool { return false })
	if err != nil {
		return nil, err
	}
	dag := NewDAG("dag-garden", "garden-pathways", "pathway")
	if env != nil {
		dag.Envelope = env
		dag.EnvelopeID = env.ID
	}
	pruneCfg := garden.DefaultPrune()
	for _, pw := range all {
		o := pw.Obj
		hits := pyIntToInt(o.Value("hit_count"))
		fails := pyIntToInt(o.Value("failure_count"))
		total := hits + fails
		if total >= int(pruneCfg.MinActivations.Int64()) && float64(fails)/float64(total) > pruneCfg.MaxFailureRatio {
			continue
		}
		var nodeEnv *verify.Envelope
		if rawEnv, ok := o.Value("envelope").(*pyjson.Object); ok && rawEnv != nil {
			if parsed, perr := verify.ParseEnvelope(json.RawMessage(pathways.DumpJSON(rawEnv))); perr == nil {
				nodeEnv = &parsed
			}
		}
		label, _ := o.Value("task_summary").(string)
		if label == "" {
			label = pw.ID()
		}
		n := &Node{
			ID:           pw.ID(),
			Label:        label,
			Kind:         KindPathway,
			Tier:         TierFrontier,
			OriginalTier: TierFrontier,
			PathwayID:    pw.ID(),
			Envelope:     nodeEnv,
			Stats: NodeStats{
				Hits:   hits,
				Misses: fails,
			},
		}
		if nodeEnv != nil {
			n.EnvelopeID = nodeEnv.ID
		}
		dag.AddNode(n)
	}
	dag.RefreshMetrics()
	return dag, nil
}

func pyIntToInt(v any) int {
	switch x := v.(type) {
	case pyjson.Int:
		n, ok := new(big.Int).SetString(x.Text, 10)
		if ok {
			return int(n.Int64())
		}
	case int:
		return x
	case float64:
		return int(x)
	}
	return 0
}

func checkNodeEnvelopeCeiling(node *Node, o CompileOptions) error {
	if o.Envelope == nil || node.Envelope == nil {
		return nil
	}
	strict := verify.ResolveStrict(o.Strict, *o.Envelope)
	holds, err := verify.CheckEnvelopeSubsumes(*o.Envelope, *node.Envelope, o.Z3TimeoutMs, strict)
	if err != nil {
		return fmt.Errorf("z3 subsumption error: %w", err)
	}
	if !holds {
		return fmt.Errorf("node %q envelope is not subsumed by parent ceiling %q", node.ID, o.Envelope.ID)
	}
	return nil
}

func nextLadderRung(ladder []callimprove.Rung, currentModel string) *callimprove.Rung {
	if len(ladder) == 0 {
		return nil
	}
	for i, r := range ladder {
		if r.Model == currentModel {
			if i+1 < len(ladder) && ladder[i+1].Skip == "" {
				nxt := ladder[i+1]
				return &nxt
			}
			return nil
		}
	}
	// If currentModel is frontier/unlisted, pick the first usable smaller rung.
	for _, r := range ladder {
		if r.Skip == "" && r.Model != "" && r.Model != currentModel {
			nxt := r
			return &nxt
		}
	}
	return nil
}

func tryLocalLLMPromotion(ctx context.Context, node *Node, ordered []ExecutionRecord, kind string, o CompileOptions) (bool, *callimprove.SetScore, *callimprove.SetScore, string, error) {
	rung := nextLadderRung(o.Ladder, node.Model)
	if rung == nil {
		return false, nil, nil, "no smaller ladder rung available", nil
	}
	rp, err := o.Replayer(*rung)
	if err != nil {
		return false, nil, nil, "replayer unavailable: " + err.Error(), nil
	}
	sampleN := min(callimprove.SampleSize, len(ordered))
	sample := ordered[:sampleN]
	bodies := make([][]byte, len(ordered))
	for i, r := range ordered {
		bodies[i] = r.requestBody(rung.Model)
	}
	keep := callimprove.SharedPromptTokens(bodies)

	sampleScore := &callimprove.SetScore{}
	variantScore := &callimprove.SetScore{}
	route := "/v1/chat/completions"
	if sample[0].Route != "" {
		route = sample[0].Route
	}

	runReplay := func(body []byte, want allotment.Answer, set *callimprove.SetScore) error {
		got, status, rerr := rp.Replay(ctx, route, body)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		failed := rerr != nil || status < 200 || status >= 300
		var m callimprove.AnswerMatch
		if !failed {
			m = callimprove.CompareAnswers(kind, want, got)
		}
		addSetScore(set, m, failed)
		return nil
	}

	for _, r := range sample {
		if err := runReplay(r.requestBody(rung.Model), r.answer(), sampleScore); err != nil {
			return false, sampleScore, variantScore, "", err
		}
	}
	bar := callimprove.ProseBar
	if kind == callimprove.Structured {
		bar = callimprove.StructuredBar
	}
	if sampleScore.Rate() < bar {
		return false, sampleScore, variantScore, fmt.Sprintf("local_llm stored %d/%d under %.0f%% bar", sampleScore.Passed, sampleScore.Calls, bar*100), nil
	}
	// Each variant is held against the node's own model's answer to it.
	vbs, wants, why, err := labelNodeVariants(ctx, o, ownModel(node, ordered), route, heldOutSlice(ordered, sampleN), keep, callimprove.VariantSize)
	if err != nil {
		return false, sampleScore, variantScore, "", err
	}
	if why != "" {
		return false, sampleScore, variantScore, why, nil
	}
	for i, vb := range vbs {
		if err := runReplay(withModel(vb, rung.Model), wants[i], variantScore); err != nil {
			return false, sampleScore, variantScore, "", err
		}
	}
	switch {
	case variantScore.Calls < o.MinVariants:
		return false, sampleScore, variantScore, fmt.Sprintf("only %d variants built (need %d)", variantScore.Calls, o.MinVariants), nil
	case variantScore.Rate() < bar:
		return false, sampleScore, variantScore, fmt.Sprintf("local_llm variants %d/%d under %.0f%% bar", variantScore.Passed, variantScore.Calls, bar*100), nil
	}

	prevTier := node.Tier
	prevModel := node.Model
	node.Tier = TierLocalLLM
	node.Model = rung.Model
	node.TierHistory = append(node.TierHistory, TierTransition{
		At:        nowRFC3339(o.Clock),
		Direction: "promote",
		FromTier:  prevTier,
		ToTier:    TierLocalLLM,
		FromModel: prevModel,
		ToModel:   rung.Model,
		Reason:    fmt.Sprintf("verified on %s: stored %d/%d, variants %d/%d", rung.Model, sampleScore.Passed, sampleScore.Calls, variantScore.Passed, variantScore.Calls),
	})
	node.SyncDerived()
	return true, sampleScore, variantScore, fmt.Sprintf("promoted to local_llm (%s): stored %d/%d, variants %d/%d",
		rung.Model, sampleScore.Passed, sampleScore.Calls, variantScore.Passed, variantScore.Calls), nil
}

func tryScriptPromotion(ctx context.Context, node *Node, ordered []ExecutionRecord, kind string, o CompileOptions) (bool, *callimprove.SetScore, *callimprove.SetScore, string, error) {
	// Show the builder at most half the records (capped at 5) so held-out
	// records and mutated variants stay genuinely blind.
	builderN := min(5, len(ordered))
	if len(ordered) >= 4 && builderN > len(ordered)/2 {
		builderN = len(ordered) / 2
	}
	builderSample := ordered[:builderN]
	userPrompt := buildNodeSynthPrompt(node, kind, builderSample)

	// A script is held against the node's own model's answers to its
	// variants. Without that model, no builder call is worth making.
	if _, err := callimprove.OracleFor(o.Oracle, o.Ladder, o.Replayer, ownModel(node, ordered)); err != nil {
		return false, nil, nil, "the variants cannot be labelled: " + err.Error(), nil
	}
	reply, err := o.Builder.Complete(ctx, callimprove.ScriptSynthSystemPrompt(), userPrompt)
	if err != nil {
		if ctx.Err() != nil {
			return false, nil, nil, "", ctx.Err()
		}
		return false, nil, nil, "script synthesis failed: " + err.Error(), nil
	}
	bs, err := callimprove.ParseBuilderScript(reply)
	if err != nil {
		return false, nil, nil, err.Error(), nil
	}
	if err := callimprove.CheckScriptPurity(bs.Script); err != nil {
		return false, nil, nil, "script rejected by purity check: " + err.Error(), nil
	}
	schema := bs.Schema
	if len(schema) == 0 && len(bs.Params) > 0 {
		schema = callimprove.BuildParamSchema(bs.Params)
	}
	firstBody := ordered[0].requestBody(node.Model)
	lookup, err := callimprove.BuildLookupKey(ctx, firstBody, o.Embedder, callimprove.DefaultLookupThreshold)
	if err != nil {
		return false, nil, nil, "could not build lookup key: " + err.Error(), nil
	}
	art := &callimprove.ScriptArtifact{
		Form:   bs.Form,
		SHA256: callimprove.ScriptSHA256(bs.Script),
		Params: bs.Params,
		Schema: schema,
		Lookup: lookup,
		Source: bs.Script,
	}
	if o.BuilderInfo != nil {
		art.BuilderProfile = o.BuilderInfo.Profile
		art.BuilderModel = o.BuilderInfo.Model
	}
	if o.ExtractorInfo != nil && bs.Form == callimprove.FormParamScript {
		art.ExtractorProfile = o.ExtractorInfo.Profile
		art.ExtractorModel = o.ExtractorInfo.Model
	}

	// Verify inside offline sandbox (bwrap + Python AST check + rlimits) on
	// BOTH stored records AND held-out mutated variants at a strict 100% bar.
	sampleN := min(callimprove.SampleSize, len(ordered))
	sample := ordered[:sampleN]
	bodies := make([][]byte, len(ordered))
	for i, r := range ordered {
		bodies[i] = r.requestBody(node.Model)
	}
	keep := callimprove.SharedPromptTokens(bodies)

	sampleScore := &callimprove.SetScore{}
	variantScore := &callimprove.SetScore{}

	runOne := func(body []byte, want allotment.Answer, set *callimprove.SetScore) error {
		out := callimprove.ExecuteScriptArtifact(ctx, o.Sandbox, o.Embedder, o.Extractor, art, art.Source, body)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		failed := out.PassThrough || out.Err != ""
		if !failed && len(node.OutputSchema) > 0 {
			var decoded any
			if jerr := json.Unmarshal([]byte(out.Answer.Output), &decoded); jerr != nil {
				failed = true
			} else if verr := callimprove.ValidateSchema(node.OutputSchema, decoded); verr != nil {
				failed = true
			}
		}
		var m callimprove.AnswerMatch
		if !failed {
			m = callimprove.CompareAnswers(kind, want, out.Answer)
		}
		addSetScore(set, m, failed)
		return nil
	}

	for _, r := range sample {
		if err := runOne(r.requestBody(node.Model), r.answer(), sampleScore); err != nil {
			return false, sampleScore, variantScore, "", err
		}
	}

	// Prefer records not shown to the builder for held-out variant checks;
	// if fewer than MinVariants could be built from them, also mutate from
	// the remaining records (all variants are unseen mutated tokens).
	if sampleScore.Rate() < callimprove.ScriptBar {
		return false, sampleScore, variantScore, fmt.Sprintf("script on stored calls: %d/%d passed (need 100%%)", sampleScore.Passed, sampleScore.Calls), nil
	}
	variantSources := append([]ExecutionRecord(nil), ordered[builderN:]...)
	variantSources = append(variantSources, ordered[:builderN]...)
	route := "/v1/chat/completions"
	if ordered[0].Route != "" {
		route = ordered[0].Route
	}
	// Each variant is held against the node's own model's answer to it.
	vbs, wants, why, err := labelNodeVariants(ctx, o, ownModel(node, ordered), route, variantSources, keep, max(callimprove.VariantSize, o.MinVariants))
	if err != nil {
		return false, sampleScore, variantScore, "", err
	}
	if why != "" {
		return false, sampleScore, variantScore, why, nil
	}
	for i, vb := range vbs {
		if err := runOne(vb, wants[i], variantScore); err != nil {
			return false, sampleScore, variantScore, "", err
		}
	}

	switch {
	case variantScore.Calls < o.MinVariants:
		return false, sampleScore, variantScore, fmt.Sprintf("only %d variants built (need %d)", variantScore.Calls, o.MinVariants), nil
	case variantScore.Rate() < callimprove.ScriptBar:
		return false, sampleScore, variantScore, fmt.Sprintf("script on held-out variants: %d/%d passed (need 100%%)", variantScore.Passed, variantScore.Calls), nil
	}

	targetTier := TierPlainScript
	if art.Form == callimprove.FormParamScript {
		targetTier = TierCPUARC
	}
	if o.TargetTier == TierCPUARC && targetTier == TierPlainScript {
		targetTier = TierCPUARC
	}

	prevTier := node.Tier
	prevModel := node.Model
	var prevScript *CompiledScript
	if node.Script != nil {
		cp := *node.Script
		prevScript = &cp
	}

	node.Tier = targetTier
	node.Script = &CompiledScript{
		Form:             art.Form,
		SHA256:           art.SHA256,
		Source:           art.Source,
		Params:           art.Params,
		Schema:           art.Schema,
		Lookup:           art.Lookup,
		BuilderProfile:   art.BuilderProfile,
		BuilderModel:     art.BuilderModel,
		ExtractorProfile: art.ExtractorProfile,
		ExtractorModel:   art.ExtractorModel,
	}
	node.TierHistory = append(node.TierHistory, TierTransition{
		At:         nowRFC3339(o.Clock),
		Direction:  "promote",
		FromTier:   prevTier,
		ToTier:     targetTier,
		FromModel:  prevModel,
		ToModel:    string(targetTier),
		Reason:     fmt.Sprintf("verified %s: stored %d/%d, held-out variants %d/%d (100%%)", art.Form, sampleScore.Passed, sampleScore.Calls, variantScore.Passed, variantScore.Calls),
		PrevScript: prevScript,
	})
	node.SyncDerived()
	return true, sampleScore, variantScore, fmt.Sprintf("promoted to %s (%s): stored %d/%d, variants %d/%d",
		targetTier, art.Form, sampleScore.Passed, sampleScore.Calls, variantScore.Passed, variantScore.Calls), nil
}

// ownModel is the model a node's records were answered by: the one whose
// answers label its variants.
func ownModel(node *Node, ordered []ExecutionRecord) string {
	if node.Model != "" {
		return node.Model
	}
	if len(ordered) > 0 && ordered[0].Model != "" {
		return ordered[0].Model
	}
	return "default"
}

// withModel is a request body with its model field set.
func withModel(body []byte, model string) []byte {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return body
	}
	m["model"] = model
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

// labelNodeVariants builds variants of the source records, at most limit,
// and labels each by the node's own model. why is the reason, in words,
// when that model cannot be reached.
func labelNodeVariants(ctx context.Context, o CompileOptions, model, route string, sources []ExecutionRecord, keep map[string]bool, limit int) (bodies [][]byte, wants []allotment.Answer, why string, err error) {
	oracle, oerr := callimprove.OracleFor(o.Oracle, o.Ladder, o.Replayer, model)
	if oerr != nil {
		return nil, nil, "the variants cannot be labelled: " + oerr.Error(), nil
	}
	for _, r := range sources {
		if len(bodies) >= limit {
			break
		}
		vb, want, ok, lerr := callimprove.LabelVariant(ctx, oracle, route, r.requestBody(model), keep)
		switch {
		case !ok, errors.Is(lerr, callimprove.ErrNoLabel):
			continue
		case lerr != nil:
			return nil, nil, "", lerr
		}
		bodies = append(bodies, vb)
		wants = append(wants, want)
	}
	return bodies, wants, "", nil
}

func heldOutSlice(ordered []ExecutionRecord, sampleN int) []ExecutionRecord {
	if len(ordered) > sampleN {
		return ordered[sampleN:min(len(ordered), sampleN+callimprove.VariantSize)]
	}
	// When total runs <= SampleSize (e.g. a 5-run job DAG), mutate the
	// stored records themselves into unseen held-out variants.
	return ordered
}

func buildNodeSynthPrompt(node *Node, kind string, sample []ExecutionRecord) string {
	type ex struct {
		User      string               `json:"user"`
		Output    string               `json:"output"`
		ToolCalls []allotment.ToolCall `json:"tool_calls,omitempty"`
	}
	examples := make([]ex, 0, len(sample))
	sys := node.Prompt
	for _, r := range sample {
		if sys == "" && r.SystemPrompt != "" {
			sys = r.SystemPrompt
		}
		examples = append(examples, ex{
			User:      r.UserInput,
			Output:    r.Output,
			ToolCalls: r.ToolCalls,
		})
	}
	payload, _ := json.MarshalIndent(map[string]any{
		"node_id":       node.ID,
		"step_kind":     kind,
		"system_prompt": sys,
		"examples":      examples,
	}, "", "  ")
	return "Synthesize a pure-stdlib Python script and parameter extractor spec for this repeated DAG node:\n" + string(payload)
}

func addSetScore(s *callimprove.SetScore, m callimprove.AnswerMatch, failed bool) {
	s.Calls++
	if failed {
		s.Failed++
	}
	if m.Pass && !failed {
		s.Passed++
	}
	s.Want += m.Want
	s.Got += m.Got
	s.Kept += m.Kept
	s.Recall, s.Precision = 1, 1
	if s.Want > 0 {
		s.Recall = math.Round((float64(s.Kept)/float64(s.Want))*1000) / 1000
	}
	if s.Got > 0 {
		s.Precision = math.Round((float64(s.Kept)/float64(s.Got))*1000) / 1000
	}
}

func estimateBatchSavings(records []ExecutionRecord, fromPricePerMTok, toPricePerMTok float64) float64 {
	var total float64
	for _, r := range records {
		if r.CostUSD > 0 {
			if toPricePerMTok == 0 {
				total += r.CostUSD
			} else if fromPricePerMTok > 0 {
				total += r.CostUSD * math.Max(0, 1-toPricePerMTok/fromPricePerMTok)
			}
			continue
		}
		toks := float64(r.TokensIn + r.TokensOut)
		if toks > 0 {
			diff := math.Max(0, fromPricePerMTok-toPricePerMTok)
			total += (toks / 1_000_000.0) * diff
		}
	}
	return math.Round(total*1e6) / 1e6
}
