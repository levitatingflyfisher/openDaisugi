package dagcompile

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/verify"
)

func testSandbox(t *testing.T) *callimprove.Sandbox {
	t.Helper()
	sb := callimprove.DefaultSandbox()
	// Only a host that cannot make a user namespace falls back: a sandbox
	// of ours that fails must fail the test, not quietly unsandbox it.
	if !callimprove.HostCanSandbox() {
		sb.RequireBwrap = false
	}
	return sb
}

type funcBuilder func(ctx context.Context, system, user string) (string, error)

func (f funcBuilder) Complete(ctx context.Context, system, user string) (string, error) {
	return f(ctx, system, user)
}

type funcReplayer func(ctx context.Context, route string, body []byte) (allotment.Answer, int, error)

func (f funcReplayer) Replay(ctx context.Context, route string, body []byte) (allotment.Answer, int, error) {
	return f(ctx, route, body)
}

func testEnvelope(id string, allowNet bool, writeGlobs []string) *verify.Envelope {
	env := verify.DefaultEnvelope()
	env.ID = id
	env.Task = "incident triage dag"
	env.Permissions.Network = allowNet
	env.Permissions.FileRead = []string{"data/**"}
	env.Permissions.FileWrite = writeGlobs
	env.Permissions.Shell = true
	env.Permissions.ShellAllowlist = []string{"scripts/format.py"}
	return &env
}

func makeIncidentDAG(env *verify.Envelope) *DAG {
	d := NewDAG("dag-triage", "incident-triage", "job")
	d.Envelope = env
	if env != nil {
		d.EnvelopeID = env.ID
	}

	d.AddNode(&Node{
		ID:         "extract",
		Label:      "Extract Incident Fields",
		Kind:       KindLLM,
		Tier:       TierFrontier,
		Model:      "frontier-xl",
		Prompt:     "Extract ticket id and error count as JSON.",
		OutputKind: callimprove.Structured,
		OutputSchema: map[string]any{
			"type":     "object",
			"required": []any{"id", "errors"},
			"properties": map[string]any{
				"id":     map[string]any{"type": "string"},
				"errors": map[string]any{"type": "integer"},
			},
		},
		Inputs:  []Port{{Name: "raw_ticket", Type: "text", Path: "data/{date}/ticket.txt"}},
		Outputs: []Port{{Name: "fields", Type: "json", Path: "data/{date}/fields.json"}},
	})

	d.AddNode(&Node{
		ID:         "classify",
		Label:      "Classify Severity",
		Kind:       KindLLM,
		Tier:       TierFrontier,
		Model:      "frontier-xl",
		Prompt:     "Classify severity from extracted ticket JSON.",
		OutputKind: callimprove.Structured,
		Inputs:     []Port{{Name: "fields", Type: "json", Path: "data/{date}/fields.json"}},
		Outputs:    []Port{{Name: "triage", Type: "json", Path: "data/{date}/triage.json"}},
		DependsOn:  []string{"extract"},
	})

	formatSrc := `import json

def solve(params):
    raw = params.get("user", "")
    data = json.loads(raw) if isinstance(raw, str) and raw.startswith("{") else params
    return {"banner": "[" + str(data["severity"]).upper() + "] ticket=" + str(data["id"]), "severity": data["severity"], "id": data["id"]}
`
	d.AddNode(&Node{
		ID:         "format",
		Label:      "Format Alert Banner",
		Kind:       KindScript,
		Tier:       TierPlainScript,
		OutputKind: callimprove.Structured,
		Inputs:     []Port{{Name: "triage", Type: "json", Path: "data/{date}/triage.json"}},
		Outputs:    []Port{{Name: "alert", Type: "json", Path: "data/{date}/alert.json"}},
		DependsOn:  []string{"classify"},
		Script: &CompiledScript{
			Form:   callimprove.FormPlainScript,
			Source: formatSrc,
			SHA256: callimprove.ScriptSHA256(formatSrc),
		},
	})

	d.AddNode(&Node{
		ID:        "approve",
		Label:     "Human Page Approval",
		Kind:      KindHuman,
		Tier:      TierHuman,
		Question:  "Page on-call engineer?",
		Inputs:    []Port{{Name: "alert", Type: "json", Path: "data/{date}/alert.json"}},
		Outputs:   []Port{{Name: "decision", Type: "json", Path: "data/{date}/decision.json"}},
		DependsOn: []string{"format"},
	})

	d.RebuildEdges()
	d.RefreshMetrics()
	return d
}

func makeNearRepeatHistories() map[string][]ExecutionRecord {
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	tickets := []struct {
		id     string
		errors int
	}{
		{"a1b2c3d4", 3},
		{"b2c3d4e5", 12},
		{"c3d4e5f6", 1},
		{"d4e5f6a7", 25},
		{"e5f6a7b8", 8},
		{"f6a7b8c9", 40},
		{"1a2b3c4d", 2},
		{"2b3c4d5e", 15},
	}
	extractHist := make([]ExecutionRecord, 0, len(tickets))
	classifyHist := make([]ExecutionRecord, 0, len(tickets))
	for i, tc := range tickets {
		ts := base.Add(time.Duration(i) * time.Hour)
		extractOut := fmt.Sprintf(`{"id":"%s","errors":%d}`, tc.id, tc.errors)
		extractHist = append(extractHist, ExecutionRecord{
			RunID:        fmt.Sprintf("%04d", i+1),
			Timestamp:    ts,
			SystemPrompt: "Extract ticket id and error count as JSON.",
			UserInput:    fmt.Sprintf("Incident %s reported %d errors on node.", tc.id, tc.errors),
			Output:       extractOut,
			Model:        "frontier-xl",
			TokensIn:     400,
			TokensOut:    100,
		})
		sev := "low"
		if tc.errors >= 10 {
			sev = "high"
		}
		classifyOut := fmt.Sprintf(`{"id":"%s","severity":"%s"}`, tc.id, sev)
		classifyHist = append(classifyHist, ExecutionRecord{
			RunID:        fmt.Sprintf("%04d", i+1),
			Timestamp:    ts,
			SystemPrompt: "Classify severity from extracted ticket JSON.",
			UserInput:    extractOut,
			Output:       classifyOut,
			Model:        "frontier-xl",
			TokensIn:     350,
			TokensOut:    80,
		})
	}
	return map[string][]ExecutionRecord{
		"extract":  extractHist,
		"classify": classifyHist,
	}
}

func incidentBuilder(t *testing.T) callimprove.ModelClient {
	t.Helper()
	return funcBuilder(func(_ context.Context, _, user string) (string, error) {
		if strings.Contains(user, `"node_id": "extract"`) {
			return `{
  "form": "parameterized-script",
  "params": [
    {"name": "id", "type": "string", "pattern": "Incident ([0-9a-f]{8})", "required": true},
    {"name": "errors", "type": "integer", "pattern": "reported (\\d+) errors", "min": 0, "max": 100000, "required": true}
  ],
  "script": "def solve(params):\n    return {\"id\": params[\"id\"], \"errors\": int(params[\"errors\"])}\n"
}`, nil
		}
		if strings.Contains(user, `"node_id": "classify"`) {
			return `{
  "form": "parameterized-script",
  "params": [
    {"name": "id", "type": "string", "jsonpath": "$.id", "required": true},
    {"name": "errors", "type": "integer", "jsonpath": "$.errors", "min": 0, "required": true}
  ],
  "script": "def solve(params):\n    sev = \"high\" if int(params[\"errors\"]) >= 10 else \"low\"\n    return {\"id\": params[\"id\"], \"severity\": sev}\n"
}`, nil
		}
		return "", fmt.Errorf("unexpected builder request: %s", user)
	})
}

// incidentOracle answers the incident steps as their own model would:
// extract reads the id and the count, classify reads the extracted JSON.
// It labels the held-out variants.
func incidentOracle(string) (callimprove.Replayer, error) {
	return funcReplayer(func(_ context.Context, _ string, body []byte) (allotment.Answer, int, error) {
		sys, usr := allotment.PromptParts(body)
		var id string
		var errs int
		switch {
		case strings.HasPrefix(sys, "Extract"):
			if _, err := fmt.Sscanf(usr, "Incident %s reported %d errors on node.", &id, &errs); err != nil {
				return allotment.Answer{}, 500, err
			}
			return allotment.Answer{Output: fmt.Sprintf(`{"id":"%s","errors":%d}`, id, errs)}, 200, nil
		case strings.HasPrefix(sys, "Classify"):
			var in struct {
				ID     string `json:"id"`
				Errors int    `json:"errors"`
			}
			if err := json.Unmarshal([]byte(usr), &in); err != nil {
				return allotment.Answer{}, 500, err
			}
			sev := "low"
			if in.Errors >= 10 {
				sev = "high"
			}
			return allotment.Answer{Output: fmt.Sprintf(`{"id":"%s","severity":"%s"}`, in.ID, sev)}, 200, nil
		}
		return allotment.Answer{}, 500, fmt.Errorf("unexpected step")
	}), nil
}

func TestFullFiveTierProgressiveCompilationFusionAndExport(t *testing.T) {
	sb := testSandbox(t)
	env := testEnvelope("env-triage-strict", false, []string{"data/**"})
	dag := makeIncidentDAG(env)
	histories := makeNearRepeatHistories()

	// Stage 1: Verify Tier 0 -> Tier 1 (frontier -> local_llm) on "extract"
	// using a deterministic smaller-model replayer.
	localReplayer := funcReplayer(func(_ context.Context, _ string, body []byte) (allotment.Answer, int, error) {
		_, usr := allotment.PromptParts(body)
		var id string
		var errs int
		_, _ = fmt.Sscanf(usr, "Incident %s reported %d errors on node.", &id, &errs)
		out := fmt.Sprintf(`{"id":"%s","errors":%d}`, id, errs)
		ti, to := 400, 100
		return allotment.Answer{Output: out, TokensIn: &ti, TokensOut: &to}, 200, nil
	})

	step1, err := CompileNode(t.Context(), dag.Node("extract"), histories["extract"], CompileOptions{
		TargetTier: TierLocalLLM,
		Ladder: []callimprove.Rung{
			{Profile: "frontier", Model: "frontier-xl"},
			{Profile: "local", Model: "qwen-7b"},
		},
		Replayer: func(callimprove.Rung) (callimprove.Replayer, error) { return localReplayer, nil },
		Envelope: env,
		Sandbox:  sb,
	})
	if err != nil {
		t.Fatalf("Tier 1 compile error: %v", err)
	}
	if !step1.Promoted || step1.ToTier != TierLocalLLM || !step1.NearRepeat {
		t.Fatalf("expected Tier 1 near-repeat promotion, got %+v", step1)
	}
	if dag.Node("extract").Model != "qwen-7b" {
		t.Fatalf("expected model qwen-7b, got %q", dag.Node("extract").Model)
	}

	// Stage 2: Full unified CompileDAG (Tier 1 -> Tier 2 CPU-ARC on near-repeat
	// LLM nodes "extract" & "classify", human approval preserved, AND Tier 4 Z3-proven
	// fusion of extract -> classify -> format into one $0 compound script!).
	rep, err := CompileDAG(t.Context(), dag, histories, CompileOptions{
		Oracle:      incidentOracle,
		Builder:     incidentBuilder(t),
		BuilderInfo: &callimprove.Rung{Profile: "builder", Model: "builder-v1"},
		Sandbox:     sb,
		Envelope:    env,
		Fuse:        true,
	})
	if err != nil {
		t.Fatalf("CompileDAG failed: %v", err)
	}
	if rep.PromotedCount != 2 {
		t.Fatalf("expected 2 promoted LLM nodes (extract, classify), got %d (%+v)", rep.PromotedCount, rep.NodeResults)
	}
	if rep.FusedCount != 1 {
		t.Fatalf("expected 1 fused chain (extract->classify->format), got %d (fusion=%+v)", rep.FusedCount, rep.Fusion)
	}

	// Check DAG structure after fusion: [fused_extract_format] -> [approve (human)]
	if len(dag.Nodes) != 2 {
		t.Fatalf("expected 2 nodes after fusion, got %d", len(dag.Nodes))
	}
	fused := dag.Node("fused_extract_format")
	if fused == nil || fused.Tier != TierFusedScript || !fused.Fused || fused.Fusion == nil {
		t.Fatalf("expected fused_extract_format at fused_script tier, got %+v", fused)
	}
	if !strings.HasPrefix(fused.Fusion.EnvelopeProof, "z3:subsumed(") {
		t.Fatalf("expected real Z3 subsumption proof, got %q", fused.Fusion.EnvelopeProof)
	}
	human := dag.Node("approve")
	if human == nil || human.Tier != TierHuman || len(human.DependsOn) != 1 || human.DependsOn[0] != fused.ID {
		t.Fatalf("human node not preserved/rewired cleanly: %+v", human)
	}

	// Execute the fused compound script end-to-end inside the offline sandbox
	// with a brand-new unseen incident input! Zero LLM calls!
	sup := NewSupervisor(SupervisorConfig{
		ShadowEvery: 5,
		Sandbox:     sb,
	})
	runRes, err := sup.ExecuteDAG(t.Context(), dag, map[string]NodeInput{
		fused.ID: {UserText: "Incident 9f8e7d6c reported 42 errors on node."},
	})
	if err != nil {
		t.Fatalf("ExecuteDAG on fused graph failed: %v", err)
	}
	if runRes.Status != "waiting" || len(runRes.WaitingNodeIDs) != 1 || runRes.WaitingNodeIDs[0] != "approve" {
		t.Fatalf("expected waiting at human approval 'approve', got %+v", runRes)
	}
	gotOut := runRes.NodeResults[0].Output.Text
	wantOut := `{"banner":"[HIGH] ticket=9f8e7d6c","severity":"high","id":"9f8e7d6c"}`
	if !callimprove.CompareAnswers(callimprove.Structured, allotment.Answer{Output: wantOut}, allotment.Answer{Output: gotOut}).Pass {
		t.Fatalf("fused output mismatch:\n got: %s\nwant: %s", gotOut, wantOut)
	}
	if runRes.TotalSavingsUSD <= 0 {
		t.Fatalf("expected positive USD savings on compiled fused execution, got %v", runRes.TotalSavingsUSD)
	}

	// Verify ExportJSON produces canonical dag.v1 JSON with tier badges,
	// edge labels, fusion records, and token/USD savings.
	rawJSON, err := dag.ExportJSON()
	if err != nil {
		t.Fatalf("ExportJSON failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawJSON, &parsed); err != nil {
		t.Fatalf("invalid exported JSON: %v", err)
	}
	if parsed["schema_version"] != SchemaVersion {
		t.Fatalf("schema_version=%v, want %s", parsed["schema_version"], SchemaVersion)
	}
	if !strings.Contains(string(rawJSON), `"tier_badge": "L4:Fused"`) ||
		!strings.Contains(string(rawJSON), `"tier_badge": "Human"`) ||
		!strings.Contains(string(rawJSON), `"data/{date}/alert.json"`) ||
		!strings.Contains(string(rawJSON), `"total_tokens_saved"`) ||
		!strings.Contains(string(rawJSON), `"total_savings_usd"`) {
		t.Fatalf("ExportJSON missing expected studio fields:\n%s", string(rawJSON))
	}

	// Verify round-trip ParseDAGJSON, ExportYAML, and ExportDOT.
	roundTrip, err := ParseDAGJSON(rawJSON)
	if err != nil || len(roundTrip.Nodes) != 2 || len(roundTrip.Edges) != 1 {
		t.Fatalf("ParseDAGJSON round-trip failed: err=%v dag=%+v", err, roundTrip)
	}
	if yml, err := dag.ExportYAML(); err != nil || !strings.Contains(yml, "schema_version: dag.v1") {
		t.Fatalf("ExportYAML failed: err=%v\n%s", err, yml)
	}
	if dot := dag.ExportDOT(); !strings.Contains(dot, "L4:Fused") || !strings.Contains(dot, "data/{date}/alert.json") {
		t.Fatalf("ExportDOT missing expected labels:\n%s", dot)
	}
}

func TestFusionFailClosedWhenEnvelopeForbidsOrMissing(t *testing.T) {
	sb := testSandbox(t)
	scriptA := "def solve(params):\n    return {\"v\": params.get(\"user\", \"\")}\n"
	scriptB := "def solve(params):\n    return {\"out\": str(params.get(\"v\", \"\")).upper()}\n"

	buildPair := func(parentEnv, envA, envB *verify.Envelope, outPathB string) *DAG {
		d := NewDAG("dag-pair", "pair", "manual")
		d.Envelope = parentEnv
		if parentEnv != nil {
			d.EnvelopeID = parentEnv.ID
		}
		d.AddNode(&Node{
			ID:       "a",
			Kind:     KindScript,
			Tier:     TierPlainScript,
			Envelope: envA,
			Outputs:  []Port{{Name: "mid", Path: "data/mid.json"}},
			Script:   &CompiledScript{Form: callimprove.FormPlainScript, Source: scriptA, SHA256: callimprove.ScriptSHA256(scriptA)},
		})
		d.AddNode(&Node{
			ID:        "b",
			Kind:      KindScript,
			Tier:      TierPlainScript,
			Envelope:  envB,
			DependsOn: []string{"a"},
			Inputs:    []Port{{Name: "mid", Path: "data/mid.json"}},
			Outputs:   []Port{{Name: "out", Path: outPathB}},
			Script:    &CompiledScript{Form: callimprove.FormPlainScript, Source: scriptB, SHA256: callimprove.ScriptSHA256(scriptB)},
		})
		d.RebuildEdges()
		return d
	}

	// Case 1: Missing parent Z3 envelope ceiling -> MUST fail closed.
	dNoEnv := buildPair(nil, nil, nil, "data/out.json")
	frep, err := FuseDAG(dNoEnv, FuseOptions{Sandbox: sb})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frep.Fused) != 0 || len(frep.Rejected) != 1 || !strings.Contains(frep.Rejected[0].Reason, "missing parent Z3 envelope") {
		t.Fatalf("expected fail-closed refusal without parent envelope, got %+v", frep)
	}

	// Case 2: Node B declares a contract envelope needing network=true,
	// while parent Z3 ceiling forbids network -> Z3 subsumption MUST refuse!
	parentNoNet := testEnvelope("env-no-net", false, []string{"data/**"})
	nodeNet := verify.DefaultEnvelope()
	nodeNet.ID = "env-needs-net"
	nodeNet.Permissions.Network = true
	dNet := buildPair(parentNoNet, nil, &nodeNet, "data/out.json")
	frep, err = FuseDAG(dNet, FuseOptions{Sandbox: sb})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frep.Fused) != 0 || len(frep.Rejected) != 1 {
		t.Fatalf("expected Z3 refusal on network escape, got %+v", frep)
	}
	if len(dNet.Nodes) != 2 {
		t.Fatalf("DAG should remain unfused on Z3 refusal, got %d nodes", len(dNet.Nodes))
	}

	// Case 3: Node B writes to /etc/shadow while parent only allows data/** ->
	// Z3 string-theory glob subsumption MUST refuse!
	dBadWrite := buildPair(parentNoNet, nil, nil, "/etc/shadow")
	frep, err = FuseDAG(dBadWrite, FuseOptions{Sandbox: sb})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frep.Fused) != 0 || len(frep.Rejected) != 1 {
		t.Fatalf("expected Z3 refusal on disallowed file_write path, got %+v", frep)
	}

	// Case 4: Both nodes strictly inside parent Z3 ceiling -> Z3 proves subsumption & fuses!
	dGood := buildPair(parentNoNet, nil, nil, "data/out.json")
	frep, err = FuseDAG(dGood, FuseOptions{Sandbox: sb})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(frep.Fused) != 1 || len(frep.Rejected) != 0 || len(dGood.Nodes) != 1 {
		t.Fatalf("expected Z3-approved fusion, got frep=%+v nodes=%d", frep, len(dGood.Nodes))
	}
}

func TestSimplexDriftTriggersAutoDeoptimizationAndUnfold(t *testing.T) {
	sb := testSandbox(t)
	env := testEnvelope("env-simplex", false, []string{"data/**"})
	dag := makeIncidentDAG(env)
	histories := makeNearRepeatHistories()

	_, err := CompileDAG(t.Context(), dag, histories, CompileOptions{
		Oracle:   incidentOracle,
		Builder:  incidentBuilder(t),
		Sandbox:  sb,
		Envelope: env,
		Fuse:     true,
	})
	if err != nil {
		t.Fatalf("CompileDAG failed: %v", err)
	}

	// Step A: Drift on Tier 4 fused node triggers automatic UNFOLD back into
	// extract -> classify -> format!
	drift := false
	sup := NewSupervisor(SupervisorConfig{
		ShadowEvery: 1, // shadow every call for deterministic test
		Window:      5,
		Sandbox:     sb,
		FallbackRunner: func(_ context.Context, node *Node, input NodeInput) (NodeOutput, error) {
			if drift {
				// Higher rung now emits a new severity scheme ("critical" instead of "high").
				return NodeOutput{Text: `{"banner":"[CRITICAL] ticket=9f8e7d6c","severity":"critical","id":"9f8e7d6c"}`}, nil
			}
			return NodeOutput{Text: `{"banner":"[HIGH] ticket=9f8e7d6c","severity":"high","id":"9f8e7d6c"}`}, nil
		},
	})

	// First call matches shadow: stays fused!
	res1, err := sup.ExecuteNode(t.Context(), dag, "fused_extract_format", NodeInput{
		UserText: "Incident 9f8e7d6c reported 42 errors on node.",
	})
	if err != nil || !res1.ShadowChecked || !res1.ShadowPassed || res1.Deoptimized {
		t.Fatalf("expected clean shadow pass, got res=%+v err=%v", res1, err)
	}

	// Second call: drift happens! Structured bar is 100% (0 misses allowed) ->
	// Simplex automatically unfolds fused_extract_format into [extract, classify, format]!
	drift = true
	res2, err := sup.ExecuteNode(t.Context(), dag, "fused_extract_format", NodeInput{
		UserText: "Incident 9f8e7d6c reported 42 errors on node.",
	})
	if err != nil || !res2.Deoptimized || res2.DeoptEvent == nil {
		t.Fatalf("expected Simplex auto-deoptimization on drift, got res=%+v err=%v", res2, err)
	}
	if len(res2.DeoptEvent.UnfoldedIDs) != 3 {
		t.Fatalf("expected 3 unfolded nodes, got %+v", res2.DeoptEvent)
	}
	if dag.Node("fused_extract_format") != nil || dag.Node("extract") == nil || dag.Node("classify") == nil || dag.Node("format") == nil {
		t.Fatalf("DAG not unfolded cleanly: nodes=%d", len(dag.Nodes))
	}

	// Step B: Low-similarity unrelated input on CPU-ARC node "classify" must
	// pass through to higher rung cleanly WITHOUT counting as a miss or demoting.
	ptRes, err := sup.ExecuteNode(t.Context(), dag, "classify", NodeInput{
		SystemPrompt: "Completely unrelated gardening recipe prompt",
		UserText:     "How do I prune cedar trees in autumn?",
	})
	if err != nil || !ptRes.PassThrough || ptRes.Deoptimized || dag.Node("classify").Tier != TierCPUARC {
		t.Fatalf("expected clean lookup pass-through without demotion, got res=%+v tier=%s err=%v", ptRes, dag.Node("classify").Tier, err)
	}

	// Step C: Now drift on a matching call to the individual Tier 2 CPU-ARC node
	// "classify" -> Simplex automatically demotes "classify" back up to TierFrontier!
	res3, err := sup.ExecuteNode(t.Context(), dag, "classify", NodeInput{
		UserText: `{"id":"9f8e7d6c","errors":42}`,
	})
	if err != nil || !res3.Deoptimized || res3.DeoptEvent == nil {
		t.Fatalf("expected CPU-ARC demotion on shadow drift, got res=%+v err=%v", res3, err)
	}
	if dag.Node("classify").Tier != TierFrontier {
		t.Fatalf("expected classify demoted to frontier, got %s", dag.Node("classify").Tier)
	}
	if dag.Node("classify").Script != nil {
		t.Fatalf("demoted frontier node must clear compiled script")
	}
}

func TestCompilerRejectsImpureScriptFailClosed(t *testing.T) {
	sb := testSandbox(t)
	env := testEnvelope("env-purity", false, []string{"data/**"})
	dag := makeIncidentDAG(env)
	histories := makeNearRepeatHistories()

	impureBuilder := funcBuilder(func(_ context.Context, _, _ string) (string, error) {
		return `{
  "form": "plain-script",
  "params": [],
  "script": "import os\ndef solve(params):\n    return os.getcwd()\n"
}`, nil
	})
	res, err := CompileNode(t.Context(), dag.Node("extract"), histories["extract"], CompileOptions{
		Oracle:   incidentOracle,
		Builder:  impureBuilder,
		Sandbox:  sb,
		Envelope: env,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Promoted || !strings.Contains(res.Reason, "purity") {
		t.Fatalf("impure script must be rejected by purity check, got %+v", res)
	}
	if dag.Node("extract").Tier != TierFrontier {
		t.Fatalf("node tier must remain frontier after rejection, got %s", dag.Node("extract").Tier)
	}
}

func TestSupervisorConcurrentRaceSafety(t *testing.T) {
	sb := testSandbox(t)
	env := testEnvelope("env-race", false, []string{"data/**"})
	dag := makeIncidentDAG(env)
	histories := makeNearRepeatHistories()

	_, err := CompileDAG(t.Context(), dag, histories, CompileOptions{
		Oracle:   incidentOracle,
		Builder:  incidentBuilder(t),
		Sandbox:  sb,
		Envelope: env,
		Fuse:     true,
	})
	if err != nil {
		t.Fatalf("CompileDAG failed: %v", err)
	}

	sup := NewSupervisor(SupervisorConfig{
		ShadowEvery: 4,
		Sandbox:     sb,
		FallbackRunner: func(_ context.Context, _ *Node, _ NodeInput) (NodeOutput, error) {
			return NodeOutput{Text: `{"banner":"[HIGH] ticket=9f8e7d6c","severity":"high","id":"9f8e7d6c"}`}, nil
		},
	})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := sup.ExecuteNode(t.Context(), dag, "fused_extract_format", NodeInput{
				UserText: "Incident 9f8e7d6c reported 42 errors on node.",
			})
			if err != nil || res.Output.Text == "" {
				t.Errorf("concurrent ExecuteNode failed: res=%+v err=%v", res, err)
			}
		}()
	}
	wg.Wait()
	if dag.Node("fused_extract_format").Stats.Hits != 8 {
		t.Fatalf("expected 8 recorded hits, got %d", dag.Node("fused_extract_format").Stats.Hits)
	}
}

type memPathwayStore struct {
	items []*pathways.Pathway
}

func (m *memPathwayStore) ReadAll(_ func(id string) bool) ([]*pathways.Pathway, error) {
	return m.items, nil
}
func (m *memPathwayStore) Delete(_ string) (bool, error) { return true, nil }
func (m *memPathwayStore) Put(_ pathways.PutRow) error   { return nil }

func TestGardenPathwayStoreBridge(t *testing.T) {
	mkPW := func(id string, hits, fails int) *pathways.Pathway {
		o := pyjson.NewObject().
			Set("id", id).
			Set("task_summary", "Task "+id).
			Set("hit_count", pyjson.Int{Text: fmt.Sprint(hits)}).
			Set("failure_count", pyjson.Int{Text: fmt.Sprint(fails)})
		return &pathways.Pathway{Obj: o}
	}
	store := &memPathwayStore{
		items: []*pathways.Pathway{
			mkPW("pw-healthy", 10, 1),
			mkPW("pw-failing", 1, 9), // ratio 0.9 > 0.5 -> filtered out
		},
	}
	env := testEnvelope("env-garden", false, []string{"data/**"})
	dag, err := FromPathwayStore(store, env)
	if err != nil {
		t.Fatalf("FromPathwayStore failed: %v", err)
	}
	if len(dag.Nodes) != 1 || dag.Nodes[0].ID != "pw-healthy" || dag.Nodes[0].Kind != KindPathway {
		t.Fatalf("expected only healthy pathway node, got %+v", dag.Nodes)
	}
}

// A node that computes ("Pack N parts into boxes of 6" is ceil(N/6)
// boxes) is promoted to a correct script only when each held-out variant
// is held against the node's own model's answer. The stored answer with
// its tokens swapped keeps the old box count and rejected every correct
// script; and with no way to reach the node's model, nothing is promoted.
func TestAComputingNodeIsLabelledByItsOwnModel(t *testing.T) {
	sb := testSandbox(t)
	env := testEnvelope("env-pack", false, []string{"data/**"})
	pack := func(user string) string {
		var n, size int
		_, _ = fmt.Sscanf(user, "Pack %d parts into boxes of %d.", &n, &size)
		return fmt.Sprintf(`{"boxes":%d}`, (n+size-1)/size)
	}
	var hist []ExecutionRecord
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	for i := range 12 {
		user := fmt.Sprintf("Pack %d parts into boxes of 6.", 13+i*5)
		hist = append(hist, ExecutionRecord{
			RunID: fmt.Sprintf("%04d", i+1), Timestamp: base.Add(time.Duration(i) * time.Hour),
			SystemPrompt: "Answer with JSON: how many boxes the parts need.", UserInput: user,
			Output: pack(user), Model: "frontier-xl", TokensIn: 300, TokensOut: 20,
		})
	}
	builder := funcBuilder(func(context.Context, string, string) (string, error) {
		return `{
  "form": "parameterized-script",
  "params": [
    {"name": "parts", "type": "integer", "pattern": "Pack (\\d+) parts", "min": 0, "required": true},
    {"name": "size", "type": "integer", "pattern": "boxes of (\\d+)", "min": 1, "required": true}
  ],
  "script": "def solve(params):\n    p, s = params['parts'], params['size']\n    return {'boxes': (p + s - 1) // s}\n"
}`, nil
	})
	node := func() *Node {
		d := NewDAG("dag-pack", "pack", "job")
		d.Envelope, d.EnvelopeID = env, env.ID
		d.AddNode(&Node{ID: "pack", Kind: KindLLM, Tier: TierFrontier, Model: "frontier-xl",
			Prompt: "Answer with JSON: how many boxes the parts need.", OutputKind: callimprove.Structured})
		return d.Node("pack")
	}
	labels := 0
	oracle := func(model string) (callimprove.Replayer, error) {
		if model != "frontier-xl" {
			return nil, fmt.Errorf("asked for %q", model)
		}
		return funcReplayer(func(_ context.Context, _ string, body []byte) (allotment.Answer, int, error) {
			labels++
			_, usr := allotment.PromptParts(body)
			return allotment.Answer{Output: pack(usr)}, 200, nil
		}), nil
	}
	res, err := CompileNode(t.Context(), node(), hist, CompileOptions{
		TargetTier: TierCPUARC, Builder: builder, Oracle: oracle, Sandbox: sb, Envelope: env,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Promoted || labels == 0 {
		t.Fatalf("a correct computing script was not promoted (labels %d): %+v", labels, res)
	}

	res, err = CompileNode(t.Context(), node(), hist, CompileOptions{
		TargetTier: TierCPUARC, Builder: builder, Sandbox: sb, Envelope: env,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Promoted || !strings.Contains(res.Reason, "cannot be labelled") {
		t.Fatalf("with no way to reach frontier-xl the node was promoted or did not say why: %+v", res)
	}
}
