package sprig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIToolFoldPreTriageAndTelemetryJSONAndSessionTree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("DAISUGI_DATA_DIR", "")
	t.Setenv("OPENDAISUGI_HOME", "")

	sessDir := t.TempDir()
	var seenExtra []MCPToolDef
	cli := &CLI{
		Version: "test",
		NewModel: func(o ModelOptions) (Model, error) {
			seenExtra = o.Extra
			return &scriptModel{turns: []Message{
				{
					Role:  "assistant",
					Model: "claude-sonnet-4-5",
					Text:  "all clear",
					Usage: Usage{Fresh: 400, CacheRead: 3600, Out: 120},
				},
			}}, nil
		},
	}

	var out, errb bytes.Buffer
	code := cli.Run([]string{
		"--warden=off",
		"--session-dir", sessDir,
		"--session", "tel1",
		"--tool-fold",
		"--pretriage",
		"--telemetry",
		"--json",
		"Find all callers of ResolveRoute",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errb.String())
	}

	foundExpand := false
	for _, d := range seenExtra {
		if d.Name == ExpandRefToolName {
			foundExpand = true
		}
	}
	if !foundExpand {
		t.Fatalf("expected expand_ref tool registered when --tool-fold is active, got %+v", seenExtra)
	}

	var doc struct {
		Answer    string           `json:"answer"`
		Telemetry HarnessTelemetry `json:"harness_telemetry"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("invalid json output: %v (%s)", err, out.String())
	}
	if doc.Answer != "all clear" {
		t.Fatalf("unexpected answer: %q", doc.Answer)
	}
	if doc.Telemetry.PreTriageTier != TierLocalFast || doc.Telemetry.PreTriageModel != DefaultLocalFastModel {
		t.Fatalf("unexpected pretriage telemetry: %+v", doc.Telemetry)
	}
	if doc.Telemetry.CachedTokenSharePct != 90.0 {
		t.Fatalf("expected 90.0%% cached token share, got %.2f%%", doc.Telemetry.CachedTokenSharePct)
	}
	if doc.Telemetry.EstimatedCostUSD <= 0 {
		t.Fatalf("expected positive estimated cost, got %f", doc.Telemetry.EstimatedCostUSD)
	}

	// Verify session tree contains additive telemetry entry and resume still replays cleanly.
	entries, err := ReadEntries(filepath.Join(sessDir, "tel1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	hasTelEntry := false
	for _, e := range entries {
		if e.Type == "telemetry" {
			hasTelEntry = true
		}
	}
	if !hasTelEntry {
		t.Fatalf("expected telemetry entry in session JSONL, got %+v", entries)
	}
	rebuilt := HistoryFromEntries(entries)
	if len(rebuilt) != 2 {
		t.Fatalf("expected HistoryFromEntries to ignore telemetry entry and rebuild 2 turns, got %d", len(rebuilt))
	}
}

// TestHoldoutRoofline verifies the real Go Sprig harness implementation against
// an external frozen 24-task holdout JSON when SPRIG_HOLDOUT_PATH is set.
func TestHoldoutRoofline(t *testing.T) {
	holdoutPath := strings.TrimSpace(os.Getenv("SPRIG_HOLDOUT_PATH"))
	if holdoutPath == "" {
		t.Skip("SPRIG_HOLDOUT_PATH not set; skipping external holdout fixture check")
	}
	raw, err := os.ReadFile(holdoutPath)
	if err != nil {
		t.Fatalf("read holdout: %v", err)
	}
	var suite struct {
		TaskCount int `json:"task_count"`
		Tasks     []struct {
			ID              string   `json:"id"`
			Category        string   `json:"category"`
			Title           string   `json:"title"`
			Prompt          string   `json:"prompt"`
			ExpectedRoute   string   `json:"expected_route"`
			HasMedia        bool     `json:"has_media"`
			SystemStatic    string   `json:"system_static"`
			VolatilePerTurn []string `json:"volatile_per_turn"`
			ExtraTools      []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"input_schema"`
			} `json:"extra_tools"`
			Turns []struct {
				Turn          int      `json:"turn"`
				AssistantText string   `json:"assistant_text"`
				ToolCalls     []struct {
					Name  string         `json:"name"`
					Input map[string]any `json:"input"`
				} `json:"tool_calls"`
				ToolOutputs   []string `json:"tool_outputs"`
				CriticalFacts []string `json:"critical_facts"`
				VisualParts   []struct {
					Type        string `json:"type"`
					MediaHandle string `json:"media_handle"`
					SHA256      string `json:"sha256"`
					MIME        string `json:"mime"`
					Width       int    `json:"width"`
					Height      int    `json:"height"`
					Alt         string `json:"alt"`
					FoldedText  string `json:"folded_text"`
				} `json:"visual_parts"`
			} `json:"turns"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &suite); err != nil {
		t.Fatalf("unmarshal holdout: %v", err)
	}
	if len(suite.Tasks) != 24 {
		t.Fatalf("expected 24 holdout tasks, got %d", len(suite.Tasks))
	}

	var totalRawTok, totalFoldedTok int
	var totalCrit, preservedCrit int
	var totalPrefixChecks, totalPrefixHits uint64
	var originFailures, frontierUnder int

	for _, task := range suite.Tasks {
		pt, err := ClassifyPreTriage(task.Title+" "+task.Prompt, task.HasMedia, PreTriageOptions{
			Getenv: func(string) string { return "" },
		})
		if err != nil {
			originFailures++
			continue
		}
		if task.ExpectedRoute == "frontier" && pt.Tier != TierFrontier {
			frontierUnder++
		}

		extra := make([]MCPToolDef, 0, len(task.ExtraTools))
		for _, et := range task.ExtraTools {
			extra = append(extra, MCPToolDef{Name: et.Name, Description: et.Description, Schema: et.InputSchema})
		}
		compactedTools := CompactExtraToolDefs(extra)

		var pGuard prefixGuard
		store := NewScratchRefStore(64)
		tfOpts := DefaultToolFoldOptions(store)
		var hist []Message
		hist = append(hist, Message{Role: "user", Text: task.Prompt})

		for idx, turn := range task.Turns {
			vol := ""
			if idx < len(task.VolatilePerTurn) {
				vol = task.VolatilePerTurn[idx]
			}
			dirtySys := task.SystemStatic + "\n\n[session-meta] " + vol
			cleanSys, _ := SplitStaticDynamicPrompt(dirtySys, "")
			h := ComputePrefixHash(pt.Model, cleanSys, compactedTools)
			if err := pGuard.observe(h, true, nil); err != nil {
				t.Fatalf("task %s turn %d prefix drift: %v", task.ID, turn.Turn, err)
			}

			calls := make([]ToolCall, 0, len(turn.ToolCalls))
			for _, tc := range turn.ToolCalls {
				calls = append(calls, ToolCall{Name: tc.Name, Input: tc.Input})
			}
			hist = append(hist, Message{Role: "assistant", Text: turn.AssistantText, Calls: calls})

			for ti, rawOut := range turn.ToolOutputs {
				tName := "bash"
				if ti < len(calls) {
					tName = calls[ti].Name
				}
				folded, _, st := FoldToolOutput(tName, rawOut, turn.Turn, totalFoldedTok, tfOpts)
				totalRawTok += st.EstimatedTokensBefore
				totalFoldedTok += st.EstimatedTokensAfter

				var vparts []ContentPart
				if ti == 0 {
					for _, vp := range turn.VisualParts {
						vparts = append(vparts, ContentPart{
							Type:        vp.Type,
							MediaHandle: vp.MediaHandle,
							SHA256:      vp.SHA256,
							MIME:        vp.MIME,
							Width:       vp.Width,
							Height:      vp.Height,
							Alt:         vp.Alt,
							FoldedText:  vp.FoldedText,
						})
					}
				}
				hist = append(hist, Message{Role: "tool", Text: folded, Parts: vparts})
			}
		}

		snap := pGuard.snapshot()
		if snap.Turns > 1 {
			totalPrefixChecks += snap.Turns - 1
			totalPrefixHits += snap.PrefixCacheHits
		}

		foldedHist, _ := FoldVisualHistory(hist, 2)
		var corpus strings.Builder
		for _, m := range foldedHist {
			corpus.WriteString(m.Text)
			corpus.WriteByte('\n')
			for _, p := range m.Parts {
				corpus.WriteString(p.Text)
				corpus.WriteByte('\n')
				corpus.WriteString(p.MediaHandle)
				corpus.WriteByte('\n')
			}
		}
		fullCorpus := corpus.String()
		for _, turn := range task.Turns {
			for _, fact := range turn.CriticalFacts {
				totalCrit++
				if strings.Contains(fullCorpus, fact) {
					preservedCrit++
				} else {
					t.Errorf("task %s turn %d missing critical fact %q", task.ID, turn.Turn, fact)
				}
			}
		}
	}

	prefixHitPct := float64(totalPrefixHits) * 100.0 / float64(totalPrefixChecks)
	recallPct := float64(preservedCrit) * 100.0 / float64(totalCrit)
	foldReductionPct := float64(totalRawTok-totalFoldedTok) * 100.0 / float64(totalRawTok)

	t.Logf("Go Sprig Holdout Verification (24 tasks): tool_fold_reduction=%.2f%% (%d -> %d tok) | prefix_hit=%.2f%% (%d/%d) | recall=%.2f%% (%d/%d) | origin_failures=%d | frontier_under=%d",
		foldReductionPct, totalRawTok, totalFoldedTok, prefixHitPct, totalPrefixHits, totalPrefixChecks,
		recallPct, preservedCrit, totalCrit, originFailures, frontierUnder)

	if originFailures != 0 {
		t.Fatalf("OriginGuard failures: %d", originFailures)
	}
	if frontierUnder != 0 {
		t.Fatalf("frontier under-escalations: %d", frontierUnder)
	}
	if prefixHitPct < 95.0 {
		t.Fatalf("prefix hit rate %.2f%% < 95.0%%", prefixHitPct)
	}
	if recallPct < 100.0 {
		t.Fatalf("critical fact recall %.2f%% < 100.0%%", recallPct)
	}
	if foldReductionPct < 60.0 {
		t.Fatalf("tool fold reduction %.2f%% < 60.0%%", foldReductionPct)
	}
}
