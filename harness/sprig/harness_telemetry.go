package sprig

import (
	"math"
	"strings"
)

// TierRates defines transparent per-1M-token USD pricing rates for roofline
// cost-per-solved-task telemetry.
type TierRates struct {
	FreshPer1M  float64
	CachedPer1M float64
	OutPer1M    float64
}

// DefaultTierRates maps pre-triage tiers to published frontier and amortized
// local CPU/edge rates (USD per 1M tokens).
var DefaultTierRates = map[PreTriageTier]TierRates{
	TierFrontier:      {FreshPer1M: 3.00, CachedPer1M: 0.30, OutPer1M: 15.00},
	TierLocalBalanced: {FreshPer1M: 0.03, CachedPer1M: 0.008, OutPer1M: 0.08},
	TierLocalFast:     {FreshPer1M: 0.015, CachedPer1M: 0.004, OutPer1M: 0.04},
}

// HarnessTelemetry captures exact per-session roofline metrics emitted cleanly
// into Sprig JSON outputs, session trees, and Canopy HUD displays.
type HarnessTelemetry struct {
	PrefixTurns              uint64        `json:"prefix_turns"`
	PrefixCacheHits          uint64        `json:"prefix_cache_hits"`
	PrefixCacheDrifts        uint64        `json:"prefix_cache_drifts"`
	PrefixHitRatePct         float64       `json:"prefix_hit_rate_pct"`
	PrefixBaselineHex        string        `json:"prefix_baseline_hex,omitempty"`
	InputFreshTokens         int           `json:"input_fresh_tokens"`
	InputCacheReadTokens     int           `json:"input_cache_read_tokens"`
	InputCacheWriteTokens    int           `json:"input_cache_write_tokens"`
	OutputTokens             int           `json:"output_tokens"`
	ThoughtTokens            int           `json:"thought_tokens,omitempty"`
	CachedTokenSharePct      float64       `json:"cached_token_share_pct"`
	ToolFoldCalls            int           `json:"tool_fold_calls"`
	ToolFoldTokensBefore     int           `json:"tool_fold_tokens_before"`
	ToolFoldTokensAfter      int           `json:"tool_fold_tokens_after"`
	ToolFoldTokensSaved      int           `json:"tool_fold_tokens_saved"`
	ToolFoldRefsCreated      int           `json:"tool_fold_refs_created"`
	MMFoldParts              int           `json:"mm_fold_parts"`
	MMFoldTokensSaved        int           `json:"mm_fold_tokens_saved"`
	ReadBatchRoundTripsSaved int           `json:"read_batch_round_trips_saved"`
	PreTriageTier            PreTriageTier `json:"pretriage_tier,omitempty"`
	PreTriageModel           string        `json:"pretriage_model,omitempty"`
	PreTriageEscalate        bool          `json:"pretriage_escalate,omitempty"`
	EstimatedCostUSD         float64       `json:"estimated_cost_usd"`
}

// EstimateUsageCostUSD computes estimated USD spend for usage under tier.
func EstimateUsageCostUSD(u Usage, tier PreTriageTier) float64 {
	rates, ok := DefaultTierRates[tier]
	if !ok {
		rates = DefaultTierRates[TierFrontier]
	}
	fresh := float64(u.Fresh+u.CacheWrite) * rates.FreshPer1M
	cached := float64(u.CacheRead) * rates.CachedPer1M
	out := float64(u.Out+u.Thoughts) * rates.OutPer1M
	cost := (fresh + cached + out) / 1_000_000.0
	return math.Round(cost*1e6) / 1e6
}

// InferPricingTier maps a model name (or explicit pre-triage decision) to its
// cost tier for telemetry estimation.
func InferPricingTier(model string, pt *PreTriageDecision) PreTriageTier {
	if pt != nil && pt.Tier != "" {
		return pt.Tier
	}
	low := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(low, "e2b") || strings.Contains(low, "1b") || strings.Contains(low, "2b"):
		return TierLocalFast
	case strings.Contains(low, "gemma") || strings.Contains(low, "llama-4") || strings.Contains(low, "llama-3.2") || strings.Contains(low, "pixtral") || low == "local":
		return TierLocalBalanced
	default:
		return TierFrontier
	}
}

// prefixTelemetryProvider is implemented by APIModel, OpenAIModel, GeminiModel,
// and wrappers around them.
type prefixTelemetryProvider interface {
	PrefixTelemetry() PrefixCacheTelemetry
}

// unwrapPrefixTelemetry extracts PrefixCacheTelemetry even when a model is
// wrapped in redactingModel or PrivateFallbackModel.
func unwrapPrefixTelemetry(m Model) (PrefixCacheTelemetry, bool) {
	for cur := m; cur != nil; {
		if p, ok := cur.(prefixTelemetryProvider); ok {
			return p.PrefixTelemetry(), true
		}
		switch w := cur.(type) {
		case redactingModel:
			cur = w.Model
		case *PrivateFallbackModel:
			cur = w.Primary
		default:
			return PrefixCacheTelemetry{}, false
		}
	}
	return PrefixCacheTelemetry{}, false
}

// HarnessStats computes a complete, deterministic roofline telemetry snapshot
// for the agent's run so CLI --json, session trees, and Canopy HUD can display
// live KV-cache hit rate, token savings, and cost-per-task.
func (a *Agent) HarnessStats() HarnessTelemetry {
	var totalUsage Usage
	lastModel := ""
	for _, m := range a.History {
		if m.Role != "assistant" {
			continue
		}
		totalUsage.Fresh = satAdd(totalUsage.Fresh, m.Usage.Fresh)
		totalUsage.CacheRead = satAdd(totalUsage.CacheRead, m.Usage.CacheRead)
		totalUsage.CacheWrite = satAdd(totalUsage.CacheWrite, m.Usage.CacheWrite)
		totalUsage.Out = satAdd(totalUsage.Out, m.Usage.Out)
		totalUsage.Thoughts = satAdd(totalUsage.Thoughts, m.Usage.Thoughts)
		if m.Model != "" {
			lastModel = m.Model
		}
	}

	t := HarnessTelemetry{
		InputFreshTokens:      totalUsage.Fresh,
		InputCacheReadTokens:  totalUsage.CacheRead,
		InputCacheWriteTokens: totalUsage.CacheWrite,
		OutputTokens:          totalUsage.Out,
		ThoughtTokens:         totalUsage.Thoughts,
		ToolFoldCalls:         a.toolFoldStats.FoldedCalls,
		ToolFoldTokensBefore:  a.toolFoldStats.EstimatedTokensBefore,
		ToolFoldTokensAfter:   a.toolFoldStats.EstimatedTokensAfter,
		ToolFoldTokensSaved:   a.toolFoldStats.TokensSaved(),
		ToolFoldRefsCreated:   a.toolFoldStats.RefsCreated,
		MMFoldParts:           a.mmFoldParts,
		MMFoldTokensSaved:     a.mmFoldTokensSaved,
	}

	totalIn := totalUsage.Fresh + totalUsage.CacheRead + totalUsage.CacheWrite
	if totalIn > 0 {
		t.CachedTokenSharePct = math.Round((float64(totalUsage.CacheRead)*10000.0)/float64(totalIn)) / 100.0
	}

	if pt, ok := unwrapPrefixTelemetry(a.Model); ok {
		t.PrefixTurns = pt.Turns
		t.PrefixCacheHits = pt.PrefixCacheHits
		t.PrefixCacheDrifts = pt.PrefixCacheDrifts
		t.PrefixHitRatePct = math.Round(pt.HitRatePct()*100.0) / 100.0
		if hex := pt.BaselineHex(); len(hex) >= 12 {
			t.PrefixBaselineHex = hex[:12]
		}
	}

	if a.PreTriage != nil {
		t.PreTriageTier = a.PreTriage.Tier
		t.PreTriageModel = a.PreTriage.Model
		t.PreTriageEscalate = a.PreTriage.Escalate
	}

	batch := AnalyzeSequentialReadBatches(a.History)
	t.ReadBatchRoundTripsSaved = batch.RoundTripsSaved

	tier := InferPricingTier(lastModel, a.PreTriage)
	t.EstimatedCostUSD = EstimateUsageCostUSD(totalUsage, tier)
	return t
}
