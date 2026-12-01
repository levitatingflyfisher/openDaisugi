package sprig

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMMContextFoldDropsVisualTokenBloatAfterTurn4AndPreservesHandles(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	imgPart, err := StoreMediaBytes(mediaDir, makeSprigTestPNG(t, 1568, 980), "image/png", "dashboard-error.png")
	if err != nil {
		t.Fatal(err)
	}

	// Build a 6-turn conversation where turn 1 attached a large screenshot.
	history := []Message{
		{Role: "user", Text: "Inspect this dashboard error", Parts: []ContentPart{imgPart}},
		{Role: "assistant", Text: "I see a red 502 error banner on the billing card."},
		{Role: "user", Text: "Turn 2 question"},
		{Role: "assistant", Text: "Turn 2 reply"},
		{Role: "user", Text: "Turn 3 question"},
		{Role: "assistant", Text: "Turn 3 reply"},
		{Role: "user", Text: "Turn 4 question"},
		{Role: "assistant", Text: "Turn 4 reply"},
	}

	// After 3 assistant turns (<= 4? Wait: slice up to 3 assistant turns), image MUST stay raw!
	withinWindow := history[:6] // 3 assistant turns after index 0
	kept, stats3 := FoldVisualHistory(withinWindow, DefaultMMFoldAfter)
	if stats3.FoldedParts != 0 || stats3.KeptVisualParts != 1 {
		t.Fatalf("turn 3 should keep raw image, got stats=%+v", stats3)
	}
	if kept[0].Parts[0].Type != "image" {
		t.Fatalf("expected raw image part at age 3, got %+v", kept[0].Parts[0])
	}

	// After 4 assistant turns (entering turn 5), raw pixels MUST fold!
	folded, stats4 := FoldVisualHistory(history, DefaultMMFoldAfter)
	if stats4.FoldedParts != 1 || stats4.KeptVisualParts != 0 {
		t.Fatalf("expected 1 folded part at age 4, got stats=%+v", stats4)
	}
	if folded[0].Parts[0].Type != "text" {
		t.Fatalf("expected folded text marker, got %+v", folded[0].Parts[0])
	}
	marker := folded[0].Parts[0].Text
	shortHex := imgPart.SHA256[:12]
	if !strings.HasPrefix(marker, "[Folded media://sha256:"+shortHex+" (1568x980, image/png): ") {
		t.Fatalf("unexpected folded marker format: %q", marker)
	}
	if !strings.Contains(marker, "red 502 error banner") {
		t.Fatalf("expected folded marker to preserve prior assistant summary, got %q", marker)
	}

	// Prove sharp visual token drop: 1568x980 raw (~2048 tokens) -> folded marker (~25 tokens, >95% drop!).
	if stats4.EstimatedTokensBefore < 1500 {
		t.Fatalf("expected high raw visual token estimate before folding, got %d", stats4.EstimatedTokensBefore)
	}
	if stats4.EstimatedTokensAfter >= stats4.EstimatedTokensBefore/10 {
		t.Fatalf("expected >90%% visual token reduction, got before=%d after=%d",
			stats4.EstimatedTokensBefore, stats4.EstimatedTokensAfter)
	}

	// Prove deterministic stability: adding turn 5 produces the EXACT same folded marker string!
	historyTurn6 := append(append([]Message(nil), history...),
		Message{Role: "user", Text: "Turn 5 question"},
		Message{Role: "assistant", Text: "Turn 5 reply"},
	)
	folded6, _ := FoldVisualHistory(historyTurn6, DefaultMMFoldAfter)
	if folded6[0].Parts[0].Text != marker {
		t.Fatalf("folded marker drifted between turn 5 and turn 6:\n  t5=%q\n  t6=%q", marker, folded6[0].Parts[0].Text)
	}

	// Prove original history was NOT mutated and full 64-hex handle is recoverable!
	if history[0].Parts[0].Type != "image" || history[0].Parts[0].MediaHandle != imgPart.MediaHandle {
		t.Fatalf("FoldVisualHistory mutated original history: %+v", history[0].Parts[0])
	}
	recovered, ok := RecoverMediaHandle(history, shortHex)
	if !ok || recovered != imgPart.MediaHandle {
		t.Fatalf("RecoverMediaHandle(%q) = (%q, %v), want %q", shortHex, recovered, ok, imgPart.MediaHandle)
	}
}

func TestMMContextFoldPreservesKVPrefixStabilityInAgentLoop(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	imgPart, err := StoreMediaBytes(mediaDir, makeSprigTestPNG(t, 640, 480), "image/png", "trace.png")
	if err != nil {
		t.Fatal(err)
	}

	turnCount := 0
	sawImageTurns := 0
	sawFoldedTurns := 0

	apiModel := &APIModel{
		APIKey:             "sk-test-fold",
		Model:              "claude-sonnet-4-6",
		BaseURL:            "http://127.0.0.1:9999",
		Tools:              []string{"read"},
		StrictPrefixAssert: true,
		httpDo: func(r *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(r.Body)
			bodyStr := string(body)
			if strings.Contains(bodyStr, `"type":"image"`) {
				sawImageTurns++
			}
			if strings.Contains(bodyStr, "[Folded media://sha256:") {
				sawFoldedTurns++
			}
			turnCount++
			if turnCount <= 5 {
				// Return a tool call for turns 1..5 to advance the loop past turn 4.
				return &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(
						`{"model":"claude-sonnet-4-6","content":[{"type":"text","text":"Checked frame."},{"type":"tool_use","id":"tu_` +
							intToStr(turnCount) + `","name":"read","input":{"path":"a.txt"}}]}`,
					)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"model":"claude-sonnet-4-6","content":[{"type":"text","text":"All done after folding."}]}`)),
			}, nil
		},
	}

	stubTool := stubFuncTool{name: "read", out: "ok"}
	exec := NewExecutor(map[string]Tool{"read": stubTool}, AllowAll{})
	agent := &Agent{
		Model:       apiModel,
		Exec:        exec,
		MaxTurns:    8,
		MMFoldAfter: DefaultMMFoldAfter,
	}

	ans, err := agent.RunWithParts("Debug this screenshot", []ContentPart{imgPart})
	if err != nil {
		t.Fatalf("agent.RunWithParts failed: %v", err)
	}
	if ans != "All done after folding." {
		t.Fatalf("unexpected final answer: %q", ans)
	}
	// Turns 1..4 send raw image; turns 5..6 fold it!
	if sawImageTurns != 4 {
		t.Fatalf("expected 4 turns with raw image, got %d", sawImageTurns)
	}
	if sawFoldedTurns != 2 {
		t.Fatalf("expected 2 turns with folded marker, got %d", sawFoldedTurns)
	}
	// StrictPrefixAssert + telemetry prove zero KV-prefix drift!
	tel := apiModel.PrefixTelemetry()
	if tel.PrefixCacheDrifts != 0 || tel.PrefixCacheHits != 5 {
		t.Fatalf("expected 0 prefix drifts and 5 cache hits across 6 turns, got %+v", tel)
	}
	// Full handle remains intact in agent.History for re-inspection!
	if agent.History[0].Parts[0].Type != "image" || agent.History[0].Parts[0].MediaHandle != imgPart.MediaHandle {
		t.Fatalf("expected original handle preserved in agent.History, got %+v", agent.History[0].Parts[0])
	}
}

type stubFuncTool struct {
	name string
	out  string
}

func (s stubFuncTool) Name() string { return s.name }
func (s stubFuncTool) Run(map[string]any) (string, error) {
	return s.out, nil
}
