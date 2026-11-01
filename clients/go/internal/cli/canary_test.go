package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pyjson"
)

// Two canaries, end to end (security rounds 2 and 3,
// tests/test_canary_end_to_end.py). canaryPrompt is the owner's prompt in
// three captured sessions; canaryCommand is in the agent's commands, as
// agents quote a prompt in commit messages and searches. auto-tend cuts
// the sessions at the prompt and tend distils them with a local model.
// Then, by construction:
//
//   - the prompt is in no store at all: not the journal's files, not its
//     index, not the pathway rows, not the local table. Tasks are pointers.
//   - the command is only where the commands as captured live: the journal
//     and the local table. The pathway rows hold the allow-listed view.
//   - neither reaches an MCP tool's answer or an export, and the embedding
//     drawn from the prompts never leaves the box.

const (
	canaryPrompt  = "zebra-quokka-7731"
	canaryCommand = "heron-ibex-4402"
	canaryText    = "please file the " + canaryPrompt + " notes"
)

func canarySession(t *testing.T, home, dd, sid string) {
	t.Helper()
	tr := filepath.Join(home, ".claude", "projects", "-work-proj", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
		t.Fatal(err)
	}
	row := `{"type":"user","timestamp":"2026-11-14T10:00:00.000Z","message":{"role":"user","content":"` + canaryText + `"}}`
	if err := os.WriteFile(tr, []byte(row+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dd, "captures")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	recs := []string{
		`{"captured_at": ` + atSec("10:00:01") + `, "tool_name": "Bash", "step_type": "shell", "command": "git commit -m 'file the ` + canaryCommand + ` notes'"`,
		`{"captured_at": ` + atSec("10:00:02") + `, "tool_name": "Read", "step_type": "file_read", "path": "/work/proj/notes-` + canaryCommand + `.txt"`,
		`{"captured_at": ` + atSec("10:00:03") + `, "tool_name": "WebFetch", "step_type": "network", "url": "https://example.com/search?q=` + canaryCommand + `"`,
	}
	var b strings.Builder
	for _, r := range recs {
		b.WriteString(r + fmt.Sprintf(`, "session_id": %q, "transcript_path": %q}`, sid, tr) + "\n")
	}
	if err := os.WriteFile(filepath.Join(root, sid+".jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runLocal is run with a model whose requests stay on this box: the HTTP
// backend, and an Ollama model at its default local address.
func runLocal(t *testing.T, home string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Main(&Env{Args: args, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + home, "PATH=/nonexistent", "OPENDAISUGI_LLM_BACKEND=api"}})
	return code, out.String(), errb.String()
}

type canaryFloor struct {
	home, dd, pathwayID string
	runs                []string
	rowEmbedding        string
}

func newCanaryFloor(t *testing.T) *canaryFloor {
	t.Helper()
	home, dd := autoTendHome(t, "auto_tend: true\nmatcher_model: lexical\n")
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/q") // the recorded local endpoint
	for i := 0; i < 3; i++ {
		canarySession(t, home, dd, fmt.Sprintf("s%d", i))
	}
	autoTendCut(t, home, dd)
	db, err := sql.Open("sqlite3", filepath.Join(dd, "journal", "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	var runs []string
	rows, err := db.Query("SELECT id FROM traces")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, err := db.Exec("UPDATE traces SET run_id = ?, run_status = 'succeeded' WHERE id = ?", "run_"+id, id); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, "run_"+id)
	}
	db.Close()
	if len(ids) != 3 {
		t.Fatalf("traces %v", ids)
	}
	code, out, errs := runLocal(t, home, "tend", "--model", "ollama/q", "--data-dir", dd)
	if code != 0 || !strings.Contains(out, "created=1 ") {
		t.Fatalf("tend: exit %d %q %q", code, out, errs)
	}
	s, err := pathways.Open(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	all, err := s.All()
	if err != nil || len(all) != 1 {
		t.Fatalf("%v %v", all, err)
	}
	return &canaryFloor{home: home, dd: dd, pathwayID: all[0]["id"].(string), runs: runs,
		rowEmbedding: all[0]["task_embedding_json"].(string)}
}

// storeFindings is every place a canary is where it must not be.
func storeFindings(t *testing.T, dd string) []string {
	t.Helper()
	var out []string
	journal := allBytes(t, filepath.Join(dd, "journal"))
	if bytes.Contains(journal, []byte(canaryPrompt)) {
		out = append(out, "the prompt is in the journal")
	}
	if !bytes.Contains(journal, []byte(canaryCommand)) {
		out = append(out, "the journal lost the commands as captured")
	}
	main, err := os.ReadFile(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	local, err := os.ReadFile(filepath.Join(dd, pathways.LocalDBName))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(main, []byte(canaryPrompt)) || bytes.Contains(local, []byte(canaryPrompt)) {
		out = append(out, "the prompt is in a pathway store")
	}
	if bytes.Contains(main, []byte(canaryCommand)) {
		out = append(out, "a command reached the pathway rows")
	}
	if !bytes.Contains(local, []byte(canaryCommand)) {
		out = append(out, "the local body lost its runnable commands")
	}
	return out
}

func absentCanaries(t *testing.T, what, text string) {
	t.Helper()
	for _, c := range []string{canaryPrompt, canaryCommand} {
		if strings.Contains(text, c) {
			t.Errorf("%s reached %s", c, what)
		}
	}
}

func TestTheStoresHoldNoPromptAndCommandsOnlyLocally(t *testing.T) {
	f := newCanaryFloor(t)
	if got := storeFindings(t, f.dd); len(got) != 0 {
		t.Fatalf("%q", got)
	}
	// A planted leak, the full body as the row, fails the check.
	s, err := pathways.Open(filepath.Join(f.dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	body, err := pathways.LocalPathway(s, f.pathwayID)
	if err != nil || body == nil {
		t.Fatalf("%v %v", body, err)
	}
	row, err := body.PyRow()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(row); err != nil {
		t.Fatal(err)
	}
	got := storeFindings(t, f.dd)
	if len(got) != 1 || got[0] != "a command reached the pathway rows" {
		t.Fatalf("the planted leak was not found: %q", got)
	}
}

// embeddings is every task_embedding value in a JSON answer.
func embeddings(v any) []any {
	var out []any
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if k == "task_embedding" {
				out = append(out, e)
			}
			out = append(out, embeddings(e)...)
		}
	case []any:
		for _, e := range x {
			out = append(out, embeddings(e)...)
		}
	case string:
		var inner any
		if json.Unmarshal([]byte(x), &inner) == nil {
			out = append(out, embeddings(inner)...)
		}
	}
	return out
}

func TestNoMCPAnswerHoldsACanaryOrAnEmbedding(t *testing.T) {
	f := newCanaryFloor(t)
	env := `{"generated_by": "t", "task": "x", "permissions": {"shell": true, "shell_allowlist": ["git"], ` +
		`"file_read": ["/work/**"], "network": true, "network_hosts": ["example.com"]}}`
	calls := [][2]string{
		{"find_pathway", `{"task": "` + canaryText + `"}`},
		{"list_pathways", `{}`},
		{"recall", `{"task": "` + canaryText + `", "envelope": ` + env + `, "z3_timeout_ms": 500}`},
		{"recent_runs", `{"limit": 50}`},
		{"pathway_stats", `{}`},
	}
	for _, r := range f.runs {
		calls = append(calls, [2]string{"receipts_for_run", `{"run_id": "` + r + `"}`})
	}
	// Recall by id: run_plan runs the local body; its answer holds none of it.
	calls = append(calls, [2]string{"run_plan", `{"pathway_id": "` + f.pathwayID + `", "envelope": ` + env +
		`, "task": "` + canaryText + `"}`})
	matched, ran := false, false
	for _, c := range calls {
		out := mcpTool(t, f.home, c[0], c[1])
		absentCanaries(t, "MCP "+c[0], out)
		var v any
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%s: %v %s", c[0], err, out)
		}
		for _, e := range embeddings(v) {
			if xs, ok := e.([]any); e != nil && (!ok || len(xs) != 0) {
				t.Errorf("MCP %s carried an embedding: %v", c[0], e)
			}
		}
		if c[0] == "find_pathway" && strings.Contains(out, f.pathwayID) {
			matched = true
		}
		if c[0] == "run_plan" && strings.Contains(out, `"status":"succeeded"`) {
			ran = true
		}
	}
	if !matched {
		t.Fatal("find_pathway did not find the pathway, so the test proved little")
	}
	if !ran {
		t.Fatal("run_plan by id did not run the pathway, so the test proved little")
	}
}

func TestNoExportHoldsACanaryOrThePromptVector(t *testing.T) {
	f := newCanaryFloor(t)
	for _, format := range []string{"json", "skill", "md", "mermaid", "smtlib"} {
		out := filepath.Join(f.home, "out."+format)
		code, stdout, errs := run(t, f.home, "", "pathways", "export", f.pathwayID, out, "--format", format, "--data-dir", f.dd)
		if code != 0 {
			t.Fatalf("%s: exit %d %q %q", format, code, stdout, errs)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		absentCanaries(t, "the "+format+" export", string(b))
		if format == "json" {
			v, err := pyjson.Loads(string(b))
			if err != nil {
				t.Fatal(err)
			}
			exported := v.(*pyjson.Object).Value("pathway").(*pyjson.Object).Value("task_embedding")
			if pyjson.Dumps(exported, true) == f.rowEmbedding {
				t.Fatal("the prompt-drawn vector left the box")
			}
		}
	}
}
