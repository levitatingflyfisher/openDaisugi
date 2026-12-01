package sprig

import (
	"fmt"
	"strings"
	"testing"
)

func TestSplitStaticDynamicPromptKeepsPrefixHashInvariantAcrossTurns(t *testing.T) {
	base := "You are sprig, a minimal coding agent.\nRespect the external Warden boundary."
	tools := CompactExtraToolDefs([]MCPToolDef{
		{
			Name:        "mcp__z__second",
			Description: "Second tool description. Extra verbose paragraph that burns tokens.",
			Schema: map[string]any{
				"$schema":              "https://json-schema.org/draft/2020-12/schema",
				"title":                "SecondInput",
				"type":                 "object",
				"additionalProperties": true,
				"properties": map[string]any{
					"q": map[string]any{"type": "string", "title": "Query", "examples": []any{"foo"}},
				},
				"required": []string{"q"},
			},
		},
		{
			Name:        "mcp__a__first",
			Description: "First tool description. More boilerplate.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}},
		},
	})
	if len(tools) != 2 || tools[0].Name != "mcp__a__first" || tools[1].Name != "mcp__z__second" {
		t.Fatalf("expected sorted compacted tools, got %+v", tools)
	}
	if _, hasTitle := tools[1].Schema["title"]; hasTitle {
		t.Fatalf("expected non-validating title key stripped from compacted schema: %+v", tools[1].Schema)
	}

	var guard prefixGuard
	for turn := 1; turn <= 10; turn++ {
		dirtySystem := fmt.Sprintf(
			"%s\n\n[session-meta] timestamp=2026-12-09T04:10:%02dZ pid=9981 turn=%d/10 session=550e8400-e29b-41d4-a716-44665544000%d scratch_dir=/tmp/opendaisugi-claude-run%d",
			base, turn, turn, turn%10, turn,
		)
		staticPrefix, dynamicTail := SplitStaticDynamicPrompt(dirtySystem, fmt.Sprintf("epoch=179679000%d", turn))
		if HasVolatilePrefix(staticPrefix) {
			t.Fatalf("turn %d: static prefix still contains volatile markers: %q", turn, staticPrefix)
		}
		if !strings.Contains(dynamicTail, "[run-context]") || !strings.Contains(dynamicTail, fmt.Sprintf("turn=%d/10", turn)) {
			t.Fatalf("turn %d: expected dynamic tail to carry relocated context, got %q", turn, dynamicTail)
		}
		h := ComputePrefixHash("claude-sonnet-4-5", staticPrefix, tools)
		if err := guard.observe(h, true, nil); err != nil {
			t.Fatalf("turn %d: unexpected prefix drift: %v", turn, err)
		}
	}

	snap := guard.snapshot()
	if snap.Turns != 10 || snap.PrefixCacheHits != 9 || snap.PrefixCacheDrifts != 0 {
		t.Fatalf("unexpected prefix telemetry: %+v", snap)
	}
	if hit := snap.HitRatePct(); hit != 100.0 {
		t.Fatalf("want 100.0%% hit rate, got %.2f%%", hit)
	}
}

func TestPrefixCacheTelemetryHitRatePct(t *testing.T) {
	if got := (PrefixCacheTelemetry{}).HitRatePct(); got != 100.0 {
		t.Fatalf("0 turns want 100.0, got %.2f", got)
	}
	if got := (PrefixCacheTelemetry{Turns: 1}).HitRatePct(); got != 100.0 {
		t.Fatalf("1 turn want 100.0, got %.2f", got)
	}
	got := (PrefixCacheTelemetry{Turns: 5, PrefixCacheHits: 3, PrefixCacheDrifts: 1}).HitRatePct()
	if got != 75.0 {
		t.Fatalf("3/4 hits want 75.0, got %.2f", got)
	}
}
