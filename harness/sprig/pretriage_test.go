package sprig

import (
	"strings"
	"testing"
)

func TestClassifyPreTriageRoutesWesternLocalVsFrontier(t *testing.T) {
	cases := []struct {
		name     string
		task     string
		hasMedia bool
		wantTier PreTriageTier
		wantMod  string
		wantEsc  bool
	}{
		{
			name:     "trivial_grep",
			task:     "Find all callers of ResolveRoute and list their file paths.",
			hasMedia: false,
			wantTier: TierLocalFast,
			wantMod:  DefaultLocalFastModel,
			wantEsc:  false,
		},
		{
			name:     "multimodal_inspection",
			task:     "Inspect the attached screenshot and verify the header padding.",
			hasMedia: true,
			wantTier: TierLocalBalanced,
			wantMod:  DefaultLocalBalancedModel,
			wantEsc:  false,
		},
		{
			name:     "moderate_audit",
			task:     "Audit the recent git log -p diff for formatting issues.",
			hasMedia: false,
			wantTier: TierLocalBalanced,
			wantMod:  DefaultLocalBalancedModel,
			wantEsc:  false,
		},
		{
			name:     "frontier_refactor",
			task:     "Refactor prefix telemetry across 4 files and diagnose the data race.",
			hasMedia: false,
			wantTier: TierFrontier,
			wantMod:  DefaultFrontierModel,
			wantEsc:  true,
		},
		{
			name:     "frontier_multimodal_redesign",
			task:     "Redesign the multi-step layout grid across 5 screenshots to fix the visual regression.",
			hasMedia: true,
			wantTier: TierFrontier,
			wantMod:  DefaultFrontierModel,
			wantEsc:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := ClassifyPreTriage(tc.task, tc.hasMedia, PreTriageOptions{
				Getenv: func(string) string { return "" },
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if d.Tier != tc.wantTier || d.Model != tc.wantMod || d.Escalate != tc.wantEsc {
				t.Fatalf("got %+v, want tier=%s model=%s escalate=%v", d, tc.wantTier, tc.wantMod, tc.wantEsc)
			}
			if !d.OriginVerified {
				t.Fatal("expected OriginVerified=true")
			}
		})
	}
}

func TestClassifyPreTriageEnforcesOriginGuardFailClosed(t *testing.T) {
	_, err := ClassifyPreTriage("list all TODOs", false, PreTriageOptions{
		FastModel: "qwen2.5-coder:7b",
		Getenv:    func(string) string { return "" },
	})
	if err == nil || !strings.Contains(err.Error(), "OriginGuard") {
		t.Fatalf("expected OriginGuard refusal for restricted model, got %v", err)
	}
}

func TestReadBatchAdvisorDetectsSequentialReadsAndRejectsMutations(t *testing.T) {
	if !IsReadOnlyToolCall(ToolCall{Name: "read", Input: map[string]any{"path": "a.go"}}) {
		t.Fatal("read must be read-only")
	}
	if !IsReadOnlyToolCall(ToolCall{Name: "bash", Input: map[string]any{"cmd": "rg -n Foo harness/"}}) {
		t.Fatal("plain rg must be read-only")
	}
	if !IsReadOnlyToolCall(ToolCall{Name: "bash", Input: map[string]any{"cmd": "git diff --stat"}}) {
		t.Fatal("git diff must be read-only")
	}
	for _, unsafe := range []ToolCall{
		{Name: "write", Input: map[string]any{"path": "a.go", "content": "x"}},
		{Name: "edit", Input: map[string]any{"path": "a.go", "old": "x", "new": "y"}},
		{Name: "bash", Input: map[string]any{"cmd": "gofmt -w a.go"}},
		{Name: "bash", Input: map[string]any{"cmd": "rg Foo && rm -rf /tmp/x"}},
		{Name: "bash", Input: map[string]any{"cmd": "cat a.go > b.go"}},
	} {
		if IsReadOnlyToolCall(unsafe) {
			t.Fatalf("unsafe call must NOT be classified read-only: %+v", unsafe)
		}
	}

	history := []Message{
		{Role: "user", Text: "inspect files"},
		{Role: "assistant", Calls: []ToolCall{{Name: "read", Input: map[string]any{"path": "a.go"}}}},
		{Role: "tool", Text: "a"},
		{Role: "assistant", Calls: []ToolCall{{Name: "read", Input: map[string]any{"path": "b.go"}}}},
		{Role: "tool", Text: "b"},
		{Role: "assistant", Calls: []ToolCall{{Name: "read", Input: map[string]any{"path": "c.go"}}}},
		{Role: "tool", Text: "c"},
		{Role: "assistant", Calls: []ToolCall{{Name: "edit", Input: map[string]any{"path": "c.go", "old": "1", "new": "2"}}}},
		{Role: "tool", Text: "edited"},
	}
	advice := AnalyzeSequentialReadBatches(history)
	if !advice.CanBatch || advice.BatchableTurns != 3 || advice.RoundTripsSaved != 2 {
		t.Fatalf("unexpected batch advice: %+v", advice)
	}
	if !strings.Contains(advice.Hint, "save 2 round trips") {
		t.Fatalf("unexpected batch hint: %q", advice.Hint)
	}
}
