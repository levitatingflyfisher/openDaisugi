package cli

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"daisugi-verify/internal/embed/lexical"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
)

// What an MCP tool returns goes to the calling agent's model, which is
// remote: the pathway's public view only (tests/test_pathway_model_view.py).

func storeMatchable(t *testing.T, dd, steps string) {
	t.Helper()
	desc := "Move the " + exportPrompt
	vec := lexical.Encode(desc)
	xs := make([]string, len(vec))
	for i, x := range vec {
		xs[i] = pmodel.FloatRepr(x)
	}
	v, err := pyjson.Loads(`{"id": "pw", "task_description": "` + desc + `", "task_embedding": [` + strings.Join(xs, ",") + `],
		"embedding_model": "lexical-hash-v1", "embedding_model_version": "` + pathways.EmbeddingModelVersion + `",
		"envelope": {"id": "env_00000001", "generated_by": "distilled", "task": "` + exportPrompt + `", "summary": "` + exportPrompt + `",
			"permissions": {"shell": true, "shell_allowlist": ["echo"], "file_read": ["**"], "file_write": ["**"]}},
		"plan_template": {"id": "plan_00000001", "source": "hook-capture", "task": "` + exportPrompt + `", "steps": ` + steps + `},
		"source_trace_ids": ["t1"], "distilled_at": 1000.0, "hit_count": 2}`)
	if err != nil {
		t.Fatal(err)
	}
	out, verr := pmodel.Validate("CompiledPathway", pmodel.CompiledPathway, v, pmodel.Python)
	if verr != nil {
		t.Fatal(verr)
	}
	s, err := pathways.Open(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutPathway(&pathways.Pathway{Obj: out.(*pyjson.Object)}); err != nil {
		t.Fatal(err)
	}
}

func mcpTool(t *testing.T, home, name, args string) string {
	t.Helper()
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}` + "\n"
	code, out, errs := run(t, home, mcpInit+call, "mcp", "serve")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return lines[len(lines)-1]
}

func noPrompt(t *testing.T, s string) {
	t.Helper()
	for _, w := range []string{"Ledger", "budget", "family", "sheet"} {
		if strings.Contains(s, w) {
			t.Fatalf("%q in %s", w, s)
		}
	}
}

const echoStep = `[{"id": "s1", "type": "shell", "command": "echo hi"}]`

func TestMCPFindAndListShowThePublicView(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeBoth(t, dd, "pw", echoStep, "[]")
	found := mcpTool(t, home, "find_pathway", `{"task": "Move the `+exportPrompt+`"}`)
	noPrompt(t, found)
	// The program only, never its arguments (the allow-list view).
	if !strings.Contains(found, `A pathway of 1 step: shell 1.`) || !regexp.MustCompile(`command\\":\s*\\"echo\\"`).MatchString(found) {
		t.Fatal(found)
	}
	listed := mcpTool(t, home, "list_pathways", `{}`)
	noPrompt(t, listed)
	if !strings.Contains(listed, `A pathway of 1 step: shell 1.`) {
		t.Fatal(listed)
	}
	env := `{"generated_by": "t", "task": "x", "permissions": {"shell": true, "shell_allowlist": ["echo"]}}`
	recalled := mcpTool(t, home, "recall", `{"task": "Move the `+exportPrompt+`", "envelope": `+env+`, "z3_timeout_ms": 500}`)
	noPrompt(t, recalled)
	if !strings.Contains(recalled, `\"hit\":true`) && !strings.Contains(recalled, `"hit":true`) {
		t.Fatal(recalled)
	}
}

func TestMCPShowsNothingOfAFreeTextPathway(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeMatchable(t, dd, `[{"id": "s1", "type": "task", "prompt": "`+exportPrompt+`"}]`)
	found := mcpTool(t, home, "find_pathway", `{"task": "Move the `+exportPrompt+`"}`)
	noPrompt(t, found)
	env := `{"generated_by": "t", "task": "x", "permissions": {"shell": true, "shell_allowlist": ["echo"]}}`
	recalled := mcpTool(t, home, "recall", `{"task": "Move the `+exportPrompt+`", "envelope": `+env+`, "z3_timeout_ms": 500}`)
	noPrompt(t, recalled)
}

// Every MCP tool that reads the journal shows no task text (the security
// review): recent_runs gives the step-type description, receipts_for_run
// keeps the verdict and drops the details.
func TestMCPRecentRunsAndReceiptsShowNoTaskText(t *testing.T) {
	home, _ := autoTendHome(t, "matcher_model: lexical\n")
	plan := `{"source": "t", "task": "` + exportPrompt + `", "steps": [{"id": "s1", "type": "shell", "command": "echo ` + exportPrompt + `"}]}`
	env := `{"generated_by": "t", "task": "x", "permissions": {"shell": true, "shell_allowlist": ["echo"]}}`
	ran := mcpTool(t, home, "run_plan", `{"plan": `+plan+`, "envelope": `+env+`, "dry_run": false}`)
	m := regexp.MustCompile(`run_id\\":\s*\\"(run_[0-9a-f]+)`).FindStringSubmatch(ran)
	if m == nil {
		t.Fatalf("no run id: %s", ran)
	}
	runID := m[1]
	runs := mcpTool(t, home, "recent_runs", `{"limit": 5}`)
	noPrompt(t, runs)
	if !strings.Contains(runs, `A pathway of 1 step: shell 1.`) {
		t.Fatal(runs)
	}
	receipts := mcpTool(t, home, "receipts_for_run", `{"run_id": "`+runID+`"}`)
	noPrompt(t, receipts)
	if !regexp.MustCompile(`verify_details\\":\s*null`).MatchString(receipts) {
		t.Fatal(receipts)
	}
}
