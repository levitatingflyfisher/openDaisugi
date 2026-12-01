package sprig

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestFoldToolOutputPreservesCriticalErrorsAndReducesTokens(t *testing.T) {
	var lines []string
	for i := 1; i <= 200; i++ {
		lines = append(lines, fmt.Sprintf("=== RUN   TestCase_%03d", i))
		lines = append(lines, fmt.Sprintf("--- PASS: TestCase_%03d (0.01s)", i))
		if i == 113 {
			lines = append(lines,
				"=== RUN   TestImportantFailure",
				"    worker_test.go:253: want 2 defs, got 3",
				"--- FAIL: TestImportantFailure (0.02s)",
			)
		}
	}
	lines = append(lines, "FAIL", "exit status 1")
	raw := strings.Join(lines, "\n")

	store := NewScratchRefStore(16)
	opts := DefaultToolFoldOptions(store)
	folded, refID, stat := FoldToolOutput("bash", raw, 1, 1000, opts)

	if refID == "" || !strings.HasPrefix(refID, RefHandlePrefix) {
		t.Fatalf("expected ref handle, got %q", refID)
	}
	if stat.FoldedCalls != 1 {
		t.Fatalf("expected FoldedCalls=1, got %d", stat.FoldedCalls)
	}
	reduction := float64(stat.TokensSaved()) * 100.0 / float64(stat.EstimatedTokensBefore)
	if reduction < 65.0 {
		t.Fatalf("expected >= 65%% token reduction, got %.2f%% (%d -> %d)",
			reduction, stat.EstimatedTokensBefore, stat.EstimatedTokensAfter)
	}
	for _, want := range []string{
		"worker_test.go:253: want 2 defs, got 3",
		"--- FAIL: TestImportantFailure",
		"exit status 1",
		"expand_ref(" + refID,
	} {
		if !strings.Contains(folded, want) {
			t.Fatalf("folded output missing critical signal %q:\n%s", want, folded)
		}
	}

	// Verify lossless recovery via ExpandRefTool.
	tool := ExpandRefTool{Store: store}
	expanded, err := tool.Run(map[string]any{"ref": refID, "start_line": 225, "end_line": 235})
	if err != nil {
		t.Fatalf("expand_ref range failed: %v", err)
	}
	if !strings.Contains(expanded, "worker_test.go:253") {
		t.Fatalf("expanded range missing line 253: %s", expanded)
	}

	queried, err := tool.Run(map[string]any{"ref": refID, "query": "TestImportantFailure"})
	if err != nil {
		t.Fatalf("expand_ref query failed: %v", err)
	}
	if !strings.Contains(queried, "FAIL: TestImportantFailure") {
		t.Fatalf("expand_ref query missing match: %s", queried)
	}
}

func TestFoldToolOutputPreservesDistinctErrorsSharingSkeleton(t *testing.T) {
	var lines []string
	for i := 1; i <= 80; i++ {
		lines = append(lines, fmt.Sprintf("info: checked package item %d ok", i))
	}
	// Six distinct compiler errors with the same numeric skeleton must ALL survive.
	for i := 1; i <= 6; i++ {
		lines = append(lines, fmt.Sprintf("pkg/mod_%d.go:%d: undefined: SymbolAlpha%d", i, 10+i, i))
	}
	raw := strings.Join(lines, "\n")

	opts := DefaultToolFoldOptions(NewScratchRefStore(8))
	folded, _, _ := FoldToolOutput("bash", raw, 3, 25000, opts)
	for i := 1; i <= 6; i++ {
		needle := fmt.Sprintf("undefined: SymbolAlpha%d", i)
		if !strings.Contains(folded, needle) {
			t.Fatalf("folded output dropped distinct error %q:\n%s", needle, folded)
		}
	}
}

func TestScratchRefStoreConcurrentAndBounded(t *testing.T) {
	store := NewScratchRefStore(4)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				ref := store.Put("read", fmt.Sprintf("goroutine-%d-item-%d\nline2", id, j))
				_, _ = store.Get(ref)
			}
		}(g)
	}
	wg.Wait()
	if len(store.order) > 4 {
		t.Fatalf("expected bounded capacity <= 4, got %d", len(store.order))
	}
}

func TestAgentLoopToolFoldDoesNotRefoldExpandRef(t *testing.T) {
	var bulk []string
	for i := 1; i <= 60; i++ {
		bulk = append(bulk, fmt.Sprintf("line %03d: repetitive noise payload", i))
	}
	bulk[30] = "ERROR: critical_root_cause at service.go:99"
	rawPayload := strings.Join(bulk, "\n")

	store := NewScratchRefStore(8)
	tf := DefaultToolFoldOptions(store)

	var seenToolTexts []string
	turn := 0
	var capturedRef string
	model := modelFunc(func(history []Message) (Message, error) {
		turn++
		for _, m := range history {
			if m.Role == "tool" {
				seenToolTexts = append(seenToolTexts, m.Text)
				if capturedRef == "" {
					if idx := strings.Index(m.Text, RefHandlePrefix); idx >= 0 {
						capturedRef = m.Text[idx : idx+len(RefHandlePrefix)+12]
					}
				}
			}
		}
		switch turn {
		case 1:
			return Message{Role: "assistant", Calls: []ToolCall{{Name: "bash", Input: map[string]any{"cmd": "noisy"}}}}, nil
		case 2:
			return Message{Role: "assistant", Calls: []ToolCall{{Name: ExpandRefToolName, Input: map[string]any{"ref": capturedRef, "start_line": 1, "end_line": 40}}}}, nil
		default:
			return Message{Role: "assistant", Text: "verified service.go:99"}, nil
		}
	})

	fakeTools := map[string]Tool{
		"bash":            staticTool{name: "bash", out: rawPayload},
		ExpandRefToolName: ExpandRefTool{Store: store},
	}
	agent := &Agent{
		Model:    model,
		Exec:     NewExecutor(fakeTools, AllowAll{}),
		MaxTurns: 5,
		ToolFold: &tf,
	}
	ans, err := agent.Run("find root cause")
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if ans != "verified service.go:99" {
		t.Fatalf("unexpected answer: %q", ans)
	}
	stats := agent.HarnessStats()
	if stats.ToolFoldCalls != 1 {
		t.Fatalf("expected exactly 1 folded call (expand_ref must not be refolded), got %d", stats.ToolFoldCalls)
	}
	if stats.ToolFoldTokensSaved <= 0 {
		t.Fatalf("expected positive ToolFoldTokensSaved, got %d", stats.ToolFoldTokensSaved)
	}
}

type staticTool struct {
	name string
	out  string
}

func (s staticTool) Name() string                       { return s.name }
func (s staticTool) Run(map[string]any) (string, error) { return s.out, nil }
