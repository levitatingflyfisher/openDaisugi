package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"daisugi-verify/internal/embed/lexical"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
)

// Recall by id (tests/test_recall_by_id.py): recall and find_pathway give a
// handle, and run_plan(pathway_id=...) runs the pathway's local body on
// this box. Nothing of the template goes back: per step its id, type,
// verdict and evidence hash, and only a live file_read inside the
// workspace returns its text, clipped to 4096 bytes.

const runIDCanary = "heron-ibex-4402"

const runIDTask = "Move the " + exportPrompt

// storeBoth stores a matchable pathway as store_pathway does: the public
// view in the row, the full body in the local table.
func storeBoth(t *testing.T, dd, id, steps, params string) {
	t.Helper()
	vec := lexical.Encode(runIDTask)
	xs := make([]string, len(vec))
	for i, x := range vec {
		xs[i] = pmodel.FloatRepr(x)
	}
	v, err := pyjson.Loads(`{"id": "` + id + `", "task_description": "` + runIDTask + `", "task_embedding": [` + strings.Join(xs, ",") + `],
		"embedding_model": "lexical-hash-v1", "embedding_model_version": "` + pathways.EmbeddingModelVersion + `",
		"envelope": {"id": "env_00000001", "generated_by": "distilled", "task": "x",
			"permissions": {"shell": true, "shell_allowlist": ["echo"], "file_read": ["/**"]}},
		"plan_template": {"id": "plan_00000001", "source": "hook-capture", "task": "x", "steps": ` + steps + `},
		"source_trace_ids": ["t1"], "distilled_at": 1000.0, "hit_count": 2, "parameters": ` + params + `}`)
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
	why, err := pathways.StorePathway(s, &pathways.Pathway{Obj: out.(*pyjson.Object)})
	if err != nil || why != "" {
		t.Fatalf("%q %v", why, err)
	}
}

const echoCanary = `[{"id": "s1", "type": "shell", "command": "echo ` + runIDCanary + `"}]`

const typedEcho = `[{"name": "s1.command", "step_index": 0, "step_id": "s1", "field": "command", "head": "echo",
	"observed": ["echo ` + runIDCanary + `"]}]`

// mcpCall is mcpTool with extra environment and flags for `mcp serve`.
func mcpCall(t *testing.T, home string, env []string, flags []string, name, args string) map[string]any {
	t.Helper()
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}` + "\n"
	var out, errb bytes.Buffer
	code := Main(&Env{Args: append([]string{"mcp", "serve"}, flags...), Stdin: strings.NewReader(mcpInit + call),
		Stdout: &out, Stderr: &errb, Environ: append([]string{"HOME=" + home, "PATH=/nonexistent"}, env...)})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	last := lines[len(lines)-1]
	if strings.Contains(last, runIDCanary) {
		t.Fatalf("the canary reached the MCP answer: %s", last)
	}
	var reply struct {
		Result struct {
			IsError           bool              `json:"isError"`
			Content           []json.RawMessage `json:"content"`
			StructuredContent map[string]any    `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(last), &reply); err != nil {
		t.Fatalf("%v: %s", err, last)
	}
	if reply.Result.IsError {
		return map[string]any{"isError": true, "text": string(reply.Result.Content[0])}
	}
	return reply.Result.StructuredContent
}

func envJSON(perm string) string {
	return `{"generated_by": "t", "task": "x", "permissions": {` + perm + `}}`
}

const echoPerm = `"shell": true, "shell_allowlist": ["echo"]`

func TestMCPRecallAndFindGiveAHandle(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeBoth(t, dd, "pw", echoCanary, "[]")
	r := mcpCall(t, home, nil, nil, "recall", `{"task": "`+runIDTask+`", "envelope": `+envJSON(echoPerm)+`}`)
	if r["hit"] != true || r["pathway_id"] != "pw" || r["tier"] != "frozen" ||
		r["description"] != "A pathway of 1 step: shell 1." || r["reason"] != nil {
		t.Fatalf("%v", r)
	}
	if st, _ := r["step_types"].([]any); len(st) != 1 || st[0] != "shell" {
		t.Fatalf("%v", r)
	}
	if _, has := r["plan"]; has {
		t.Fatalf("recall gave a plan: %v", r)
	}
	if p, _ := r["provenance"].(map[string]any); p["pathway_id"] != "pw" {
		t.Fatalf("%v", r)
	}
	f := mcpCall(t, home, nil, nil, "find_pathway", `{"task": "`+runIDTask+`"}`)
	if f["hit"] != true || f["pathway_id"] != "pw" || f["pathway"] == nil {
		t.Fatalf("%v", f)
	}
	miss := mcpCall(t, home, nil, nil, "recall", `{"task": "`+runIDTask+`", "envelope": `+envJSON(`"shell": false`)+`}`)
	if miss["hit"] != false || miss["pathway_id"] != nil || miss["reason"] != "reuse failed verification against your envelope" {
		t.Fatalf("%v", miss)
	}
}

func TestMCPAPathwayWithNoLocalBodyIsNotAHit(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeMatchable(t, dd, echoStep) // the row only, as a registry pull leaves it
	for _, c := range [][2]string{
		{"find_pathway", `{"task": "Move the ` + exportPrompt + `"}`},
		{"recall", `{"task": "Move the ` + exportPrompt + `", "envelope": ` + envJSON(echoPerm) + `}`},
	} {
		r := mcpCall(t, home, nil, nil, c[0], c[1])
		if r["hit"] != false || r["reason"] != "the pathway has no local body on this box" {
			t.Fatalf("%s: %v", c[0], r)
		}
	}
}

func TestMCPRunByIDRunsTheLocalBodyAndAnswersWithoutIt(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeBoth(t, dd, "pw", echoCanary, "[]")
	r := mcpCall(t, home, nil, nil, "run_plan", `{"pathway_id": "pw", "envelope": `+envJSON(echoPerm)+`}`)
	if r["status"] != "succeeded" || r["reason"] != nil || r["pathway_id"] != "pw" || r["integrity_passed"] != true {
		t.Fatalf("%v", r)
	}
	steps, _ := r["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("%v", r)
	}
	s := steps[0].(map[string]any)
	if s["id"] != "s1" || s["type"] != "shell" || s["verdict"] != "succeeded" || s["verify_result"] != true ||
		len(s["evidence_hash"].(string)) != 64 || s["output"] != nil {
		t.Fatalf("%v", s)
	}
	if !bytes.Contains(allBytes(t, filepath.Join(dd, "journal")), []byte(runIDCanary)) {
		t.Fatal("the journal does not hold the commands as captured: the run did not use the local body")
	}
}

func TestMCPRunByIDLiveShellReturnsNoOutput(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeBoth(t, dd, "pw", echoCanary, "[]")
	r := mcpCall(t, home, []string{"DAISUGI_APPROVE=always"}, nil, "run_plan",
		`{"pathway_id": "pw", "envelope": `+envJSON(echoPerm)+`, "dry_run": false}`)
	if r["status"] != "succeeded" {
		t.Fatalf("%v", r)
	}
	if s := r["steps"].([]any)[0].(map[string]any); s["output"] != nil {
		t.Fatalf("%v", s)
	}
}

func readerAt(path string) string {
	return `[{"id": "r1", "type": "file_read", "path": "` + path + `"}]`
}

func TestMCPRunByIDFileReadOutputOnlyInsideTheWorkspace(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	ws := filepath.Join(home, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(ws)
	inside := filepath.Join(ws, "notes.txt")
	outside := filepath.Join(home, "other.txt")
	if err := os.WriteFile(inside, []byte(strings.Repeat("é", 3000)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("secret "+runIDCanary), 0o644); err != nil {
		t.Fatal(err)
	}
	storeBoth(t, dd, "pw-in", readerAt(inside), "[]")
	storeBoth(t, dd, "pw-out", readerAt(outside), "[]")
	env := envJSON(`"file_read": ["` + home + `/**"]`)
	approve := []string{"DAISUGI_APPROVE=always"}
	in := mcpCall(t, home, approve, nil, "run_plan", `{"pathway_id": "pw-in", "envelope": `+env+`, "dry_run": false}`)
	s := in["steps"].([]any)[0].(map[string]any)
	if in["status"] != "succeeded" || s["output"] != strings.Repeat("é", 2048) || s["output_clipped"] != true ||
		in["output_clip_bytes"] != 4096.0 {
		t.Fatalf("%v", in)
	}
	out := mcpCall(t, home, approve, nil, "run_plan", `{"pathway_id": "pw-out", "envelope": `+env+`, "dry_run": false}`)
	if s := out["steps"].([]any)[0].(map[string]any); out["status"] != "succeeded" || s["output"] != nil {
		t.Fatalf("%v", out)
	}
	dry := mcpCall(t, home, nil, nil, "run_plan", `{"pathway_id": "pw-in", "envelope": `+env+`}`)
	if s := dry["steps"].([]any)[0].(map[string]any); s["output"] != nil {
		t.Fatalf("a dry run gave output: %v", dry)
	}
}

func TestMCPRunByIDTypedBindsOnlyWithALocalModel(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeBoth(t, dd, "pw", echoCanary, typedEcho)
	args := `{"pathway_id": "pw", "envelope": ` + envJSON(echoPerm) + `, "task": "say ok"}`
	remote := mcpCall(t, home, nil, nil, "run_plan", args)
	if remote["status"] != "succeeded" || remote["tier"] != "typed" || remote["bound"] != false {
		t.Fatalf("%v", remote)
	}
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/q")
	local := mcpCall(t, home, []string{"OPENDAISUGI_LLM_BACKEND=api"}, []string{"--model", "ollama/q"}, "run_plan", args)
	if local["status"] != "succeeded" || local["bound"] != true {
		t.Fatalf("%v", local)
	}
	refused := mcpCall(t, home, nil, nil, "run_plan", `{"pathway_id": "pw", "envelope": `+envJSON(`"shell": false`)+`, "task": "x"}`)
	if refused["status"] != "refused" || refused["run_id"] != nil ||
		refused["reason"] != "reuse failed verification against your envelope" {
		t.Fatalf("%v", refused)
	}
}

func TestMCPRunByIDRefusesWhatItCannotRun(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeBoth(t, dd, "pw", echoCanary, "[]")
	storeBoth(t, dd, "pw-bare", echoCanary, "[]")
	other := filepath.Join(home, "other")
	storeBoth(t, other, "pw-other", echoCanary, "[]")
	local, err := pathways.OpenLocal(filepath.Join(dd, pathways.LocalDBName))
	if err != nil {
		t.Fatal(err)
	}
	if err := local.Delete("pw-bare"); err != nil {
		t.Fatal(err)
	}
	local.Close()
	cases := map[string]string{
		"pw-nope":        "no pathway with this id in this data folder",
		"pw-other":       "no pathway with this id in this data folder",
		"pw-bare":        "the pathway has no local body on this box",
		"not a/plain id": "not a pathway id",
	}
	for id, reason := range cases {
		r := mcpCall(t, home, nil, nil, "run_plan", `{"pathway_id": "`+id+`", "envelope": `+envJSON(echoPerm)+`}`)
		if r["status"] != "refused" || r["reason"] != reason || r["run_id"] != nil || len(r["steps"].([]any)) != 0 {
			t.Fatalf("%s: %v", id, r)
		}
	}
	if _, err := os.Stat(filepath.Join(dd, "journal", "traces")); err == nil {
		if b := allBytes(t, filepath.Join(dd, "journal", "traces")); len(b) != 0 {
			t.Fatal("a refused run left a trace")
		}
	}
	plan := `{"source": "t", "task": "t", "steps": [{"id": "s1", "type": "shell", "command": "echo hi"}]}`
	for args, want := range map[string]string{
		`{"plan": ` + plan + `, "pathway_id": "pw", "envelope": ` + envJSON(echoPerm) + `}`: "pass plan or pathway_id, not both",
		`{"envelope": ` + envJSON(echoPerm) + `}`:                                           "pass plan or pathway_id",
		`{"plan": ` + plan + `, "task": "x", "envelope": ` + envJSON(echoPerm) + `}`:        "task goes with pathway_id only",
	} {
		r := mcpCall(t, home, nil, nil, "run_plan", args)
		if r["isError"] != true || !strings.Contains(r["text"].(string), want) {
			t.Fatalf("%s: %v", args, r)
		}
	}
}

func TestMCPRunByIDRefusesABodyThePublicViewRefuses(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	storeBoth(t, dd, "pw", echoCanary, "[]")
	local, err := pathways.OpenLocal(filepath.Join(dd, pathways.LocalDBName))
	if err != nil {
		t.Fatal(err)
	}
	body, err := local.Get("pw")
	if err != nil || body == nil {
		t.Fatal(err)
	}
	tmpl := body.Obj.Value("plan_template").(*pyjson.Object)
	tmpl.Set("steps", []any{pyjson.NewObject().Set("id", "s1").Set("type", "task").Set("prompt", "write "+runIDCanary).
		Set("depends_on", []any{})})
	if err := local.Put(body); err != nil {
		t.Fatal(err)
	}
	local.Close()
	r := mcpCall(t, home, nil, nil, "run_plan", `{"pathway_id": "pw", "envelope": `+envJSON(echoPerm)+`}`)
	if r["status"] != "refused" || r["reason"] != "the pathway holds text written for its task" {
		t.Fatalf("%v", r)
	}
}

// Security review Medium on recall-by-id: the warden refuses a Read of a secret
// file, so run by id never returns one's text. link.txt is a plain name
// that resolves to a .env.
func TestMCPRunByIDSecretFileInsideTheWorkspaceGivesNoOutput(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	ws := filepath.Join(home, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(ws)
	for _, n := range []string{".env", ".env.local", "id_ed25519", "server.key"} {
		if err := os.WriteFile(filepath.Join(ws, n), []byte("TOKEN="+runIDCanary), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(ws, ".env"), filepath.Join(ws, "link.txt")); err != nil {
		t.Fatal(err)
	}
	env := envJSON(`"file_read": ["` + home + `/**"]`)
	approve := []string{"DAISUGI_APPROVE=always"}
	for i, n := range []string{".env", ".env.local", "id_ed25519", "server.key", "link.txt"} {
		id := "pw-s" + strconv.Itoa(i)
		storeBoth(t, dd, id, readerAt(filepath.Join(ws, n)), "[]")
		out := mcpCall(t, home, approve, nil, "run_plan", `{"pathway_id": "`+id+`", "envelope": `+env+`, "dry_run": false}`)
		s := out["steps"].([]any)[0].(map[string]any)
		if s["output"] != nil || strings.Contains(fmt.Sprint(out), runIDCanary) {
			t.Errorf("%s: %v", n, out)
		}
	}
}
