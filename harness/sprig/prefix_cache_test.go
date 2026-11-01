package sprig

import (
	"errors"
	"net/http"
	"sync"
	"testing"
)

func TestAPIModelPrefixCacheStabilityAcrossTurns(t *testing.T) {
	var got map[string]any
	m := &APIModel{
		Model:              "claude-haiku-4-5",
		System:             "You are a deterministic coding agent.",
		SystemSet:          true,
		StrictPrefixAssert: true,
		Extra: []MCPToolDef{
			{
				Name:        "mcp__demo__echo",
				Description: "Echo a value.",
				Schema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"z_key": map[string]any{"type": "string"},
						"a_key": map[string]any{"type": "integer"},
					},
					"required": []string{"a_key"},
				},
			},
		},
	}
	m.httpDo = capture(t, &got, `{"content":[{"type":"text","text":"ok"}]}`)

	history := []Message{{Role: "user", Text: "turn 1"}}
	for turn := 0; turn < 5; turn++ {
		if _, err := m.Next(history); err != nil {
			t.Fatalf("turn %d unexpected error: %v", turn+1, err)
		}
		history = append(history,
			Message{Role: "assistant", Calls: []ToolCall{{Name: "read", Input: map[string]any{"path": "a.go"}}}},
			Message{Role: "tool", Text: "contents"},
		)
	}

	tel := m.PrefixTelemetry()
	if tel.Turns != 5 || tel.PrefixCacheHits != 4 || tel.PrefixCacheDrifts != 0 {
		t.Fatalf("unexpected telemetry: %+v", tel)
	}
	if tel.BaselineHex() == "" || tel.BaselineHex() != tel.LastHex() {
		t.Fatalf("hashes should match and be non-empty: base=%q last=%q", tel.BaselineHex(), tel.LastHex())
	}
}

func TestOpenAIModelPrefixCacheStabilityAndStrictDriftAssertion(t *testing.T) {
	var got map[string]any
	httpCalls := 0
	m := &OpenAIModel{
		Model:              "gpt-4.1-mini",
		BaseURL:            "http://127.0.0.1:9999/v1",
		System:             "Static system prompt.",
		SystemSet:          true,
		StrictPrefixAssert: true,
	}
	inner := capture(t, &got, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	m.httpDo = func(req *http.Request) (*http.Response, error) {
		httpCalls++
		return inner(req)
	}

	if _, err := m.Next([]Message{{Role: "user", Text: "one"}}); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if _, err := m.Next([]Message{{Role: "user", Text: "one"}, {Role: "assistant", Text: "ok"}, {Role: "user", Text: "two"}}); err != nil {
		t.Fatalf("turn 2: %v", err)
	}

	// Mutate system prompt mid-session: StrictPrefixAssert must fail BEFORE HTTP call.
	var driftTurn uint64
	m.OnPrefixDrift = func(turn uint64, baseline, current string) {
		driftTurn = turn
	}
	m.System = "Static system prompt. [time=2026-11-23T20:00:00Z]"
	_, err := m.Next([]Message{{Role: "user", Text: "three"}})
	if !errors.Is(err, ErrPrefixCacheDrift) {
		t.Fatalf("expected ErrPrefixCacheDrift, got %v", err)
	}
	if httpCalls != 2 {
		t.Fatalf("drift turn should not hit HTTP wire: httpCalls=%d, want 2", httpCalls)
	}
	if driftTurn != 3 {
		t.Fatalf("OnPrefixDrift turn=%d, want 3", driftTurn)
	}
	tel := m.PrefixTelemetry()
	if tel.Turns != 3 || tel.PrefixCacheHits != 1 || tel.PrefixCacheDrifts != 1 {
		t.Fatalf("unexpected telemetry: %+v", tel)
	}
}

func TestPrefixHashCanonicalAcrossMapKeyOrder(t *testing.T) {
	t1 := []map[string]any{
		{
			"name":        "search",
			"description": "Search docs",
			"input_schema": map[string]any{
				"type":     "object",
				"required": []string{"q"},
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer"},
					"q":     map[string]any{"type": "string"},
				},
			},
		},
	}
	t2 := []map[string]any{
		{
			"input_schema": map[string]any{
				"properties": map[string]any{
					"q":     map[string]any{"type": "string"},
					"limit": map[string]any{"type": "integer"},
				},
				"required": []string{"q"},
				"type":     "object",
			},
			"description": "Search docs",
			"name":        "search",
		},
	}
	h1 := ComputePrefixHash("claude-haiku-4-5", "SYS", t1)
	h2 := ComputePrefixHash("claude-haiku-4-5", "SYS", t2)
	if h1 != h2 {
		t.Fatalf("canonical prefix hash must be map-order independent: %x != %x", h1, h2)
	}
}

func TestPrefixGuardRaceSafety(t *testing.T) {
	var g prefixGuard
	h := ComputePrefixHash("m", "sys", apiTools())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = g.observe(h, true, nil)
				_ = g.snapshot()
			}
		}()
	}
	wg.Wait()
	tel := g.snapshot()
	if tel.Turns != 400 || tel.PrefixCacheHits != 399 || tel.PrefixCacheDrifts != 0 {
		t.Fatalf("unexpected concurrent telemetry: %+v", tel)
	}
}

func BenchmarkComputePrefixHash(b *testing.B) {
	sys := []apiBlock{{Type: "text", Text: apiSystemPrompt, CacheControl: ephemeral}}
	tools := apiToolsFor(AllToolNames)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ComputePrefixHash("claude-haiku-4-5", sys, tools)
	}
}
