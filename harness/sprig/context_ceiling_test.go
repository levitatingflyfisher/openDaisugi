package sprig

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestContextCeilingDefaultsTo150k(t *testing.T) {
	t.Setenv(ContextCeilingEnv, "")
	if got := contextCeilingFromEnv(); got != 150_000 {
		t.Fatalf("default context ceiling = %d, want 150000", got)
	}
	t.Setenv(ContextCeilingEnv, "90000")
	if got := contextCeilingFromEnv(); got != 90_000 {
		t.Fatalf("env context ceiling = %d, want 90000", got)
	}
	t.Setenv(ContextCeilingEnv, "0")
	if got := contextCeilingFromEnv(); got != 0 {
		t.Fatalf("disabled env context ceiling = %d, want 0", got)
	}
}

func TestContextCeilingWarnsAt80PercentOnceAndRefusesAt100Percent(t *testing.T) {
	// Turn 1: 120,000 context tokens (80% of 150,000) -> structured warning emitted once.
	// Turn 2: 135,000 context tokens (90%) -> still below 100%, no duplicate warning.
	// Turn 3: 150,000 context tokens (100%) -> next model call refused, handoff triggered.
	// Turn 4 must NEVER be called.
	toolCall := []ToolCall{{Name: "read", Input: map[string]any{"path": "/nope"}}}
	model := &scriptModel{turns: []Message{
		{Role: "assistant", Text: "step 1", Calls: toolCall, Usage: Usage{Fresh: 1000, CacheRead: 118_000, CacheWrite: 1000, Out: 200}},
		{Role: "assistant", Text: "step 2", Calls: toolCall, Usage: Usage{Fresh: 1000, CacheRead: 133_000, CacheWrite: 1000, Out: 200}},
		{Role: "assistant", Text: "step 3", Calls: toolCall, Usage: Usage{Fresh: 2000, CacheRead: 147_000, CacheWrite: 1000, Out: 200}},
		{Role: "assistant", Text: "should never run"},
	}}
	var events []ContextEvent
	var states []string
	var handoffText string
	var handoffTokens, handoffCeiling int
	agent := &Agent{
		Model:          model,
		Exec:           NewExecutor(DefaultTools(), AllowAll{}),
		MaxTurns:       10,
		ContextCeiling: DefaultContextCeiling,
		Observer:       stateRecorder{fn: func(s string) { states = append(states, s) }},
		OnContextEvent: func(ev ContextEvent) { events = append(events, ev) },
		OnContextHandoff: func(handoff string, tokens, ceiling int) error {
			handoffText, handoffTokens, handoffCeiling = handoff, tokens, ceiling
			return nil
		},
	}

	_, err := agent.Run("investigate token burn")
	var ce *ContextCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("want *ContextCeilingError, got %v", err)
	}
	if model.i != 3 {
		t.Fatalf("model called %d times, want 3 (turn 4 must be refused)", model.i)
	}
	if ce.Tokens != 150_000 || ce.Ceiling != 150_000 {
		t.Fatalf("ceiling error = %+v", ce)
	}
	if handoffTokens != 150_000 || handoffCeiling != 150_000 || !strings.Contains(handoffText, "investigate token burn") {
		t.Fatalf("handoff = (%q, %d, %d)", handoffText, handoffTokens, handoffCeiling)
	}
	if len(events) != 2 {
		t.Fatalf("want exactly 2 context events (1 warn + 1 ceiling), got %+v", events)
	}
	if events[0].Event != "context_warning" || events[0].Tokens != 120_000 || events[0].Percent != 80 || events[0].Action != "warn" {
		t.Fatalf("unexpected warn event: %+v", events[0])
	}
	if events[1].Event != "context_ceiling" || events[1].Tokens != 150_000 || events[1].Percent != 100 || events[1].Action != "handoff" {
		t.Fatalf("unexpected ceiling event: %+v", events[1])
	}
	if !containsString(states, "context:warn") || !containsString(states, "context:ceiling") {
		t.Fatalf("observer states missing context markers: %v", states)
	}
}

func TestContextCeilingResumedOversizedSessionRefusesBeforeFirstModelCall(t *testing.T) {
	dir := t.TempDir()
	// First run finishes on a turn that hits 160,000 context tokens (allowed to finish its reply).
	cli1 := &CLI{
		Version: "test",
		NewModel: func(ModelOptions) (Model, error) {
			return &scriptModel{turns: []Message{{
				Role:  "assistant",
				Text:  "finished turn 1",
				Usage: Usage{Fresh: 1000, CacheRead: 158_000, CacheWrite: 1000, Out: 100},
			}}}, nil
		},
	}
	var out1, err1 bytes.Buffer
	code := cli1.Run([]string{"--warden=false", "--context-ceiling", "150000", "--session-dir", dir, "--session", "s-big", "first"}, strings.NewReader(""), &out1, &err1)
	if code != 0 || strings.TrimSpace(out1.String()) != "finished turn 1" {
		t.Fatalf("first run: code=%d out=%q err=%q", code, out1.String(), err1.String())
	}
	if !strings.Contains(err1.String(), `"event":"context_ceiling"`) {
		t.Fatalf("first run should emit ceiling event on stderr, got %q", err1.String())
	}

	// Resuming the same session must refuse BEFORE calling the model at all.
	called := 0
	cli2 := &CLI{
		Version: "test",
		NewModel: func(ModelOptions) (Model, error) {
			return &countingModel{called: &called}, nil
		},
	}
	var out2, err2 bytes.Buffer
	code = cli2.Run([]string{"--warden=false", "--context-ceiling", "150000", "--session-dir", dir, "--resume", "s-big", "second"}, strings.NewReader(""), &out2, &err2)
	if code == 0 {
		t.Fatalf("resumed oversized session must refuse, got exit 0 out=%q", out2.String())
	}
	if called != 0 {
		t.Fatalf("model was called %d times on oversized resume, want 0", called)
	}
	if !strings.Contains(err2.String(), "context ceiling reached") {
		t.Fatalf("stderr = %q", err2.String())
	}
}

func TestCLIContextCeilingFlagAndPandoHandoff(t *testing.T) {
	data := memoryHome(t)
	toolCall := []ToolCall{{Name: "read", Input: map[string]any{"path": "/nope"}}}
	cli := &CLI{
		Version: "test",
		NewModel: func(ModelOptions) (Model, error) {
			return &scriptModel{turns: []Message{
				{Role: "assistant", Text: "checked file", Calls: toolCall, Usage: Usage{Fresh: 100, CacheRead: 900, Out: 20}},
				{Role: "assistant", Text: "must not run"},
			}}, nil
		},
	}
	var out, errb bytes.Buffer
	code := cli.Run([]string{
		"--warden=false", "--pando-store", "work", "--context-ceiling", "1000", "audit memory",
	}, strings.NewReader(""), &out, &errb)
	if code != 1 {
		t.Fatalf("want exit 1 on ceiling refusal, got %d out=%q err=%q", code, out.String(), errb.String())
	}
	// Verify structured JSON event on stderr.
	foundJSON := false
	for _, line := range strings.Split(errb.String(), "\n") {
		raw, ok := strings.CutPrefix(line, "sprig: ")
		if !ok || !strings.HasPrefix(raw, "{") {
			continue
		}
		var ev ContextEvent
		if json.Unmarshal([]byte(raw), &ev) == nil && ev.Event == "context_ceiling" {
			foundJSON = true
			if ev.Action != "handoff" || ev.Tokens != 1000 || ev.Ceiling != 1000 {
				t.Fatalf("unexpected stderr event: %+v", ev)
			}
		}
	}
	if !foundJSON {
		t.Fatalf("no structured context_ceiling JSON event on stderr: %q", errb.String())
	}
	// Verify handoff was written into Pando store.
	got := storeTexts(t, storeDir(t, data, "work"))
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "Context ceiling handoff (1000/1000 tokens)") {
		t.Fatalf("Pando store missing handoff entry: %q", joined)
	}
}

type stateRecorder struct{ fn func(string) }

func (r stateRecorder) OnState(s string) { r.fn(s) }

type countingModel struct{ called *int }

func (m *countingModel) Next([]Message) (Message, error) {
	*m.called++
	return Message{Role: "assistant", Text: "unexpected"}, nil
}

func containsString(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func TestContextPolicyForWireModelDefaults(t *testing.T) {
	cases := []struct {
		wire        string
		model       string
		wantCeiling int
		wantSoft    int
		wantLock    string
	}{
		{"gemini", "gemini-4-neon", 1_000_000, 160_000, "strict"},
		{"gemini", "gemini-4-flash", 1_000_000, 120_000, "strict"},
		{"anthropic", "claude-sonnet-4-6", 180_000, 110_000, "strict"},
		{"anthropic", "claude-opus-4-6", 950_000, 180_000, "strict"},
		{"anthropic", "claude-sonnet-5", 950_000, 180_000, "strict"},
		{"openai", "gpt-5.2", 240_000, 120_000, "strict"},
		{"agy", "", 1_000_000, 140_000, "subprocess-neutral"},
		{"claude-code", "", 180_000, 100_000, "subprocess-neutral"},
		{"opencode", "", 150_000, 90_000, "subprocess-neutral"},
		{"", "", 150_000, 90_000, "advisory"},
	}
	for _, tc := range cases {
		pol := ContextPolicyFor(tc.wire, tc.model)
		if pol.HardContextCeiling != tc.wantCeiling {
			t.Errorf("ContextPolicyFor(%q, %q).HardContextCeiling = %d, want %d", tc.wire, tc.model, pol.HardContextCeiling, tc.wantCeiling)
		}
		if pol.PandoZoomFoldTrigger != tc.wantSoft {
			t.Errorf("ContextPolicyFor(%q, %q).PandoZoomFoldTrigger = %d, want %d", tc.wire, tc.model, pol.PandoZoomFoldTrigger, tc.wantSoft)
		}
		if pol.KVPrefixLock != tc.wantLock {
			t.Errorf("ContextPolicyFor(%q, %q).KVPrefixLock = %q, want %q", tc.wire, tc.model, pol.KVPrefixLock, tc.wantLock)
		}
		if got := DefaultContextCeilingFor(tc.wire, tc.model); got != tc.wantCeiling {
			t.Errorf("DefaultContextCeilingFor(%q, %q) = %d, want %d", tc.wire, tc.model, got, tc.wantCeiling)
		}
		if got := DefaultSoftCompactFor(tc.wire, tc.model); got != tc.wantSoft {
			t.Errorf("DefaultSoftCompactFor(%q, %q) = %d, want %d", tc.wire, tc.model, got, tc.wantSoft)
		}
	}
}
