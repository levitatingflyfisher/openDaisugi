package sprig

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"daisugi-verify/pando"
)

// sprig carries the Pando memory: the store's view in every turn's
// context, recall, zoom and date as its own tools, and each turn logged
// through the hook path. These tests use scratch stores and fake model
// servers only.

const fact = "ADR-0023 was written on 2026-10-30: Pando R2 puts the view in every turn"

// memoryHome makes a data home with the store "work" holding one message,
// points the daisugi data home at it, and clears the markers of the
// process the test runs in.
func memoryHome(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	t.Setenv(DataDirVar, "")
	t.Setenv("OPENDAISUGI_HOME", data)
	for _, v := range []string{pando.SkipVar, pando.BranchVar, pando.StoreVar, pando.ParentVar, pando.SkipListVar} {
		t.Setenv(v, "")
	}
	appendTo(t, data, "work", fact)
	return data
}

func appendTo(t *testing.T, data, store, text string) {
	t.Helper()
	var out, errw strings.Builder
	if code := pando.Run([]string{"append", "--data-dir", data, "--store", store, text},
		pando.CLIEnv{Stdin: strings.NewReader(""), Out: &out, Err: &errw}); code != 0 {
		t.Fatalf("append: %d %s", code, errw.String())
	}
}

// storeTexts is every message of a store or branch dir, in order.
func storeTexts(t *testing.T, dir string) []string {
	t.Helper()
	c, err := pando.OpenReadOnly(dir)
	if err != nil {
		return nil
	}
	defer c.Close()
	var out []string
	for i := int64(0); i < c.Count(); i++ {
		m, err := c.Message(i)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, m.Text)
	}
	return out
}

func storeDir(t *testing.T, data, store string) string {
	t.Helper()
	d, err := pando.StoreDir(data, store)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// recordingWarden is a warden command that records each payload and
// allows it.
func recordingWarden(t *testing.T) (cmd, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "warden.log")
	cmd = filepath.Join(dir, "warden")
	if err := os.WriteFile(cmd, []byte("#!/bin/sh\ncat >> "+log+"\necho >> "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return cmd, log
}

// fakeServer answers each request with the next reply and records the
// request bodies.
type fakeServer struct {
	mu      sync.Mutex
	replies []string
	bodies  []map[string]any
	srv     *httptest.Server
}

func newFakeServer(t *testing.T, replies ...string) *fakeServer {
	f := &fakeServer{replies: replies}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.bodies = append(f.bodies, body)
		if len(f.replies) == 0 {
			http.Error(w, "no reply left", 500)
			return
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(f.replies[0]))
		f.replies = f.replies[1:]
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func runSprig(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errw strings.Builder
	code := (&CLI{Version: "t", NewModel: DefaultNewModel}).Run(args, strings.NewReader(""), &out, &errw)
	return code, out.String(), errw.String()
}

// Haiku-shaped replies on the Messages wire.
const (
	haikuRecall = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"tool_use","id":"toolu_1","name":"mcp__pando__recall","input":{"query":"ADR-0023"}}],"stop_reason":"tool_use","usage":{"input_tokens":900,"output_tokens":20}}`
	haikuZoom   = `{"id":"msg_2","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"tool_use","id":"toolu_2","name":"mcp__pando__zoom","input":{"id":0,"n":1}}],"stop_reason":"tool_use","usage":{"input_tokens":950,"output_tokens":20}}`
	haikuAnswer = `{"id":"msg_3","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"It was written on 2026-10-30. Pando R2 puts the view in every turn."}],"stop_reason":"end_turn","usage":{"input_tokens":990,"output_tokens":30}}`
)

func TestTheAnthropicWireCarriesTheViewAndTheReadTools(t *testing.T) {
	data := memoryHome(t)
	srv := newFakeServer(t, haikuRecall, haikuZoom, haikuAnswer)
	warden, wlog := recordingWarden(t)
	code, out, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--model", "claude-haiku-4-5",
		"--tools", "read", "--warden-cmd", warden, "--session", "s1", "--pando-store", "work",
		"On what date was ADR-0023 written?")
	if code != 0 || !strings.Contains(out, "2026-10-30") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	if len(srv.bodies) != 3 {
		t.Fatalf("%d requests", len(srv.bodies))
	}
	first := srv.bodies[0]
	sys, _ := json.Marshal(first["system"])
	if !strings.Contains(string(sys), "Pando memory") || !strings.Contains(string(sys), "ADR-0023 was written") {
		t.Fatalf("the system carries no view: %s", sys)
	}
	if !strings.Contains(string(sys), "cache_control") {
		t.Fatalf("the view is not in the cached system block: %s", sys)
	}
	tools, _ := json.Marshal(first["tools"])
	for _, name := range []string{"mcp__pando__recall", "mcp__pando__zoom", "mcp__pando__date"} {
		if !strings.Contains(string(tools), name) {
			t.Fatalf("no %s in %s", name, tools)
		}
	}
	if strings.Contains(string(tools), "mcp__pando__view") || strings.Contains(string(tools), "append") {
		t.Fatalf("a tool past the three reads: %s", tools)
	}
	// Each turn sends the same system: the view is in every turn.
	for i, b := range srv.bodies {
		s, _ := json.Marshal(b["system"])
		if string(s) != string(sys) {
			t.Fatalf("request %d has another system", i)
		}
	}
	second, _ := json.Marshal(srv.bodies[1]["messages"])
	if !strings.Contains(string(second), "tool_result") || !strings.Contains(string(second), "0+1") {
		t.Fatalf("recall's hit did not come back: %s", second)
	}
	third, _ := json.Marshal(srv.bodies[2]["messages"])
	if !strings.Contains(string(third), "2026-10-30: Pando R2") {
		t.Fatalf("zoom's text did not come back: %s", third)
	}
	// The read tools pass through the warden, under their MCP names.
	w, _ := os.ReadFile(wlog)
	if !strings.Contains(string(w), `"tool_name":"mcp__pando__recall"`) || !strings.Contains(string(w), `"tool_name":"mcp__pando__zoom"`) {
		t.Fatalf("warden payloads: %s", w)
	}
	// The turn is in the store after: the question, then the answer with
	// its tool calls in one line each.
	got := storeTexts(t, storeDir(t, data, "work"))
	if len(got) != 3 {
		t.Fatalf("the store holds %d messages: %q", len(got), got)
	}
	if !strings.HasPrefix(got[1], "sprig user") || !strings.Contains(got[1], "On what date was ADR-0023 written?") {
		t.Fatalf("question %q", got[1])
	}
	if !strings.HasPrefix(got[2], "sprig assistant") || !strings.Contains(got[2], "2026-10-30") ||
		!strings.Contains(got[2], "mcp__pando__recall ADR-0023") || !strings.Contains(got[2], "mcp__pando__zoom") {
		t.Fatalf("answer %q", got[2])
	}
	if strings.Contains(errs, "logs nowhere") {
		t.Fatalf("a run with a store said it had none: %q", errs)
	}
}

func TestTheOpenAIWireCarriesTheViewAndTheReadTools(t *testing.T) {
	data := memoryHome(t)
	srv := newFakeServer(t,
		`{"id":"c1","model":"local","choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"mcp__pando__recall","arguments":"{\"query\":\"ADR-0023\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":800,"completion_tokens":10}}`,
		`{"id":"c2","model":"local","choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_2","type":"function","function":{"name":"mcp__pando__date","arguments":"{\"id\":0}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":820,"completion_tokens":10}}`,
		`{"id":"c3","model":"local","choices":[{"message":{"role":"assistant","content":"2026-10-30."},"finish_reason":"stop"}],"usage":{"prompt_tokens":840,"completion_tokens":5}}`)
	code, out, errs := runSprig(t, "--wire", "openai", "--base-url", srv.srv.URL+"/v1", "--model", "local",
		"--tools", "read", "--warden=false", "--pando-store", "work", "When was ADR-0023 written?")
	if code != 0 || strings.TrimSpace(out) != "2026-10-30." {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	msgs, _ := json.Marshal(srv.bodies[0]["messages"])
	if !strings.Contains(string(msgs), "ADR-0023 was written") {
		t.Fatalf("no view in the system message: %s", msgs)
	}
	tools, _ := json.Marshal(srv.bodies[0]["tools"])
	if !strings.Contains(string(tools), "mcp__pando__recall") || !strings.Contains(string(tools), "mcp__pando__date") {
		t.Fatalf("tools %s", tools)
	}
	second, _ := json.Marshal(srv.bodies[1]["messages"])
	third, _ := json.Marshal(srv.bodies[2]["messages"])
	if !strings.Contains(string(second), "0+1") || !strings.Contains(string(third), `"role":"tool"`) || !strings.Contains(string(third), "Z\"") {
		t.Fatalf("tool results: %s / %s", second, third)
	}
	got := storeTexts(t, storeDir(t, data, "work"))
	if len(got) != 3 || !strings.Contains(got[2], "mcp__pando__date") {
		t.Fatalf("store %q", got)
	}
}

// claude -p: the tools ride in the prompt as text, and sprig runs them.
// The model call itself is no chat of the owner's: it carries the worker
// mark, so the owner's hooks give it no view and log nothing of it.
func TestTheClaudeCodeWireCarriesTheViewAndTheReadTools(t *testing.T) {
	data := memoryHome(t)
	dir := t.TempDir()
	script := `#!/bin/sh
n=$(cat ` + dir + `/n 2>/dev/null || echo 0)
cat > ` + dir + `/prompt.$n
env > ` + dir + `/env.$n
echo $((n+1)) > ` + dir + `/n
if [ "$n" = 0 ]; then
  printf '%s\n' '{"type":"result","result":"` + "```sprig-tool\\n{\\\"tool\\\":\\\"mcp__pando__recall\\\",\\\"input\\\":{\\\"query\\\":\\\"ADR-0023\\\"}}\\n```" + `","usage":{"input_tokens":5,"output_tokens":5}}'
else
  printf '%s\n' '{"type":"result","result":"2026-10-30","usage":{"input_tokens":5,"output_tokens":5}}'
fi
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	code, out, errs := runSprig(t, "--wire", "claude-code", "--tools", "read", "--warden=false", "--pando-store", "work", "When?")
	if code != 0 || strings.TrimSpace(out) != "2026-10-30" {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	p0, _ := os.ReadFile(filepath.Join(dir, "prompt.0"))
	if !strings.Contains(string(p0), "ADR-0023 was written") || !strings.Contains(string(p0), "mcp__pando__recall") {
		t.Fatalf("prompt %s", p0)
	}
	p1, _ := os.ReadFile(filepath.Join(dir, "prompt.1"))
	if !strings.Contains(string(p1), "0+1") {
		t.Fatalf("recall's hit is not in the second prompt: %s", p1)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env.0"))
	if !strings.Contains(string(env), "DAISUGI_PANDO_SKIP=1") {
		t.Fatal("the claude -p call is not marked as a worker")
	}
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 3 {
		t.Fatalf("store %q", got)
	}
}

func TestTheAgyWireCarriesTheViewAndTheReadTools(t *testing.T) {
	data := memoryHome(t)
	dir := t.TempDir()
	script := `#!/usr/bin/env python3
import json, os, sys
d = ` + "`" + dir + "`" + `
`
	_ = script
	py := "#!/usr/bin/env python3\nimport json, os, sys\n" + fakeAgyInit +
		"d = " + `"` + dir + `"` + "\n" +
		"with open(os.path.join(d, 'env.txt'), 'w') as ef:\n" +
		"    for k, v in os.environ.items(): ef.write(f'{k}={v}\\n')\n" +
		"turn = 0\n" +
		"for raw in sys.stdin:\n" +
		"    if not raw.strip(): continue\n" +
		"    msg = json.loads(raw)\n" +
		"    with open(os.path.join(d, f'prompt.{turn}'), 'w') as pf: pf.write(msg['message']['content'])\n" +
		"    if turn == 0:\n" +
		"        resp = '```sprig-tool\\n{\"tool\":\"mcp__pando__recall\",\"input\":{\"query\":\"ADR-0023\"}}\\n```'\n" +
		"    else:\n" +
		"        resp = '2026-10-30'\n" +
		"    res = {'status': 'SUCCESS', 'response': resp, 'usage': {'input_tokens': 5, 'output_tokens': 5}}\n" +
		"    sys.stdout.write(json.dumps({'event': 'result', 'result': res}) + '\\n')\n" +
		"    sys.stdout.flush()\n" +
		"    turn += 1\n"
	allowAgy(t)
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(py), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	warden, wlog := recordingWarden(t)
	code, out, errs := runSprig(t, "--wire", "agy", "--tools", "read", "--warden-cmd", warden, "--pando-store", "work", "When?")
	if code != 0 || strings.TrimSpace(out) != "2026-10-30" {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	p0, _ := os.ReadFile(filepath.Join(dir, "prompt.0"))
	if !strings.Contains(string(p0), "ADR-0023 was written") || !strings.Contains(string(p0), "mcp__pando__recall") {
		t.Fatalf("prompt %s", p0)
	}
	p1, _ := os.ReadFile(filepath.Join(dir, "prompt.1"))
	if !strings.Contains(string(p1), "0+1") {
		t.Fatalf("recall hit is not in the second turn: %s", p1)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env.txt"))
	if !strings.Contains(string(env), "DAISUGI_PANDO_SKIP=1\n") {
		t.Fatal("the agy call is not marked as a worker")
	}
	wb, _ := os.ReadFile(wlog)
	if !strings.Contains(string(wb), `"tool_name":"mcp__pando__recall"`) {
		t.Fatalf("warden did not see mcp__pando__recall: %s", wb)
	}
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 3 {
		t.Fatalf("store %q", got)
	}
}

// A run with no store logs nowhere, carries no memory and says so once.
func TestNoStoreLogsNowhereAndSaysSoOnce(t *testing.T) {
	data := memoryHome(t)
	srv := newFakeServer(t, haikuAnswer)
	code, _, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--tools", "read", "--warden=false", "--no-agents-md", "x")
	if code != 0 {
		t.Fatalf("%d %q", code, errs)
	}
	if strings.Count(errs, pando.NoStoreNotice) != 1 {
		t.Fatalf("stderr %q", errs)
	}
	sys, _ := json.Marshal(srv.bodies[0]["system"])
	tools, _ := json.Marshal(srv.bodies[0]["tools"])
	if strings.Contains(string(sys), "Pando") || strings.Contains(string(tools), "mcp__pando") {
		t.Fatalf("a run with no store got the memory: %s %s", sys, tools)
	}
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 1 {
		t.Fatalf("something was logged: %q", got)
	}
	// A worker with a store named logs nowhere too.
	t.Setenv(pando.SkipVar, "1")
	srv = newFakeServer(t, haikuAnswer)
	_, _, errs = runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--tools", "read", "--warden=false", "--pando-store", "work", "x")
	if strings.Count(errs, pando.WorkerNotice) != 1 {
		t.Fatalf("stderr %q", errs)
	}
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 1 {
		t.Fatalf("a worker logged: %q", got)
	}
}

// SPRIG_PANDO_STORE is the default of --pando-store; a bad name is a
// usage error.
func TestTheStoreComesFromTheEnvironmentAndABadNameIsRefused(t *testing.T) {
	data := memoryHome(t)
	t.Setenv(pando.StoreVar, "work")
	srv := newFakeServer(t, haikuAnswer)
	if code, _, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--tools", "read", "--warden=false", "x"); code != 0 {
		t.Fatalf("%d %q", code, errs)
	}
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 3 {
		t.Fatalf("store %q", got)
	}
	if code, _, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--pando-store", "all", "x"); code != 2 || !strings.Contains(errs, "one store at a time") {
		t.Fatalf("%d %q", code, errs)
	}
}

// A child of the tree logs into its branch of the parent's store and its
// context carries its branch's view and its parent's.
func TestAChildLogsUnderItsBranchAndSeesItsParent(t *testing.T) {
	data := memoryHome(t)
	t.Setenv(pando.StoreVar, "work")
	t.Setenv(pando.BranchVar, "sprig.top.1")
	t.Setenv(pando.ParentVar, pando.ParentStore)
	srv := newFakeServer(t, haikuRecall, haikuAnswer)
	code, _, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--tools", "read", "--warden=false",
		"--session", "top.1", "child task: find the ADR date")
	if code != 0 {
		t.Fatalf("%d %q", code, errs)
	}
	store := storeDir(t, data, "work")
	if got := storeTexts(t, store); len(got) != 1 {
		t.Fatalf("a child wrote the store above it: %q", got)
	}
	branch := filepath.Join(store, "branches", "sprig.top.1")
	got := storeTexts(t, branch)
	if len(got) != 2 || !strings.Contains(got[0], "child task") || !strings.Contains(got[1], "mcp__pando__recall") {
		t.Fatalf("branch %q", got)
	}
	sys, _ := json.Marshal(srv.bodies[0]["system"])
	if !strings.Contains(string(sys), "child task") || !strings.Contains(string(sys), "ADR-0023 was written") {
		t.Fatalf("the child's context lacks its branch or its parent: %s", sys)
	}
	second, _ := json.Marshal(srv.bodies[1]["messages"])
	if !strings.Contains(string(second), "0+1") {
		t.Fatalf("the child's recall did not reach its parent: %s", second)
	}
}

// The spawn tool hands the tree command the store and the parent's scope,
// so tree run can give the child its branch.
func TestSpawnPassesTheStoreAndTheParentToTheTreeCommand(t *testing.T) {
	memoryHome(t)
	dir := t.TempDir()
	tree := filepath.Join(dir, "tree")
	if err := os.WriteFile(tree, []byte("#!/bin/sh\ncat >/dev/null\nenv > "+dir+"/env\necho '{\"status\":\"started\",\"answer\":\"ok\",\"tokens_used\":1}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newFakeServer(t,
		`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"tool_use","id":"toolu_s","name":"spawn","input":{"task":"t","envelope":{"permissions":{"file_read":["/w/**"]}}}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}}`,
		haikuAnswer)
	code, _, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--tools", "read,spawn", "--warden=false",
		"--tree-cmd", tree, "--session", "top", "--pando-store", "work", "x")
	if code != 0 {
		t.Fatalf("%d %q", code, errs)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	if !strings.Contains(string(env), "SPRIG_PANDO_STORE=work\n") || !strings.Contains(string(env), "SPRIG_PANDO_PARENT=.\n") {
		t.Fatalf("tree command env: %s", env)
	}
}

// A coworker's store, named by the profile tree run started the run on,
// is the only one written: never the owner's default store.
func TestACoworkersStoreNeverWritesTheOwnersStore(t *testing.T) {
	data := memoryHome(t)
	t.Setenv(pando.StoreVar, "ana") // as tree run sets it from the profile
	srv := newFakeServer(t, haikuAnswer)
	if code, _, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--tools", "read", "--warden=false", "ana's question"); code != 0 {
		t.Fatalf("%d %q", code, errs)
	}
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 1 {
		t.Fatalf("the owner's store was written: %q", got)
	}
	got := storeTexts(t, storeDir(t, data, "ana"))
	if len(got) != 2 || !strings.Contains(got[0], "ana's question") {
		t.Fatalf("ana's store %q", got)
	}
	sys, _ := json.Marshal(srv.bodies[0]["system"])
	if strings.Contains(string(sys), "ADR-0023") {
		t.Fatalf("the coworker saw the owner's store: %s", sys)
	}
}

// --readonly reads the store's view and exposes recall/zoom/date without
// logging the task or answer back into the store.
func TestReadOnlyFlagReadsViewAndToolsWithoutLogging(t *testing.T) {
	data := memoryHome(t)
	srv := newFakeServer(t, haikuRecall, haikuAnswer)
	code, out, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--model", "claude-haiku-4-5",
		"--tools", "read", "--warden=false", "--pando-store", "work", "--readonly",
		"On what date was ADR-0023 written?")
	if code != 0 || !strings.Contains(out, "2026-10-30") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	sys, _ := json.Marshal(srv.bodies[0]["system"])
	if !strings.Contains(string(sys), "ADR-0023 was written") {
		t.Fatalf("readonly run lost the store view: %s", sys)
	}
	second, _ := json.Marshal(srv.bodies[1]["messages"])
	if !strings.Contains(string(second), "0+1") {
		t.Fatalf("readonly run lost recall tool result: %s", second)
	}
	// Store must still hold only the original single message.
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 1 {
		t.Fatalf("readonly run mutated the store: %q", got)
	}
}

// A store marked mode: corpus is automatically read-only in sprig even
// without --readonly, so querying an author corpus never pollutes it.
func TestCorpusStoreIsReadOnlyInSprig(t *testing.T) {
	data := memoryHome(t)
	if err := pando.SetStoreMode(storeDir(t, data, "work"), pando.ModeCorpus); err != nil {
		t.Fatal(err)
	}
	srv := newFakeServer(t, haikuRecall, haikuAnswer)
	code, out, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--model", "claude-haiku-4-5",
		"--tools", "read", "--warden=false", "--pando-store", "work",
		"Summarize the corpus entry.")
	if code != 0 || !strings.Contains(out, "2026-10-30") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 1 {
		t.Fatalf("corpus store was mutated by sprig: %q", got)
	}
}

// --pando-store none explicitly disables Pando even when SPRIG_PANDO_STORE is
// set, never creating a store named "none" and printing NoStoreNotice.
func TestPandoStoreNoneOverridesEnvAndLogsNowhere(t *testing.T) {
	data := memoryHome(t)
	t.Setenv(pando.StoreVar, "work")
	srv := newFakeServer(t, haikuAnswer)
	code, _, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--model", "claude-haiku-4-5",
		"--tools", "none", "--warden=false", "--pando-store", "none", "stateless run")
	if code != 0 {
		t.Fatalf("code=%d errs=%q", code, errs)
	}
	if !strings.Contains(errs, pando.NoStoreNotice) {
		t.Fatalf("expected NoStoreNotice in stderr, got %q", errs)
	}
	if _, err := os.Stat(filepath.Join(data, "pando", "none")); !os.IsNotExist(err) {
		t.Fatalf("sprig --pando-store none created a literal pando/none store: %v", err)
	}
	if got := storeTexts(t, storeDir(t, data, "work")); len(got) != 1 {
		t.Fatalf("work store was mutated despite --pando-store none: %q", got)
	}
}

func TestDaisugiDataDirIsolatesPandoStore(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	xdg := filepath.Join(root, "xdg")
	odHome := filepath.Join(root, "od-home")
	daisugiData := filepath.Join(root, "daisugi-data")
	for _, d := range []string{home, xdg, odHome, daisugiData} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", xdg)
	t.Setenv("OPENDAISUGI_HOME", "")
	t.Setenv(DataDirVar, daisugiData)
	for _, v := range []string{pando.SkipVar, pando.BranchVar, pando.StoreVar, pando.ParentVar, pando.SkipListVar} {
		t.Setenv(v, "")
	}

	srv := newFakeServer(t, haikuAnswer)
	code, out, errs := runSprig(t, "--wire", "anthropic", "--base-url", srv.srv.URL, "--model", "claude-haiku-4-5",
		"--tools", "none", "--warden=false", "--pando-store", "sprigtest", "isolated pando capture")
	if code != 0 || !strings.Contains(out, "2026-10-30") {
		t.Fatalf("code=%d out=%q errs=%q", code, out, errs)
	}

	got := storeTexts(t, storeDir(t, daisugiData, "sprigtest"))
	if len(got) != 2 || !strings.Contains(got[0], "isolated pando capture") {
		t.Fatalf("expected 2 messages in DAISUGI_DATA_DIR/pando/sprigtest, got %q", got)
	}
	for _, untouched := range []string{
		filepath.Join(odHome, "pando", "sprigtest"),
		filepath.Join(xdg, "opendaisugi", "pando", "sprigtest"),
		filepath.Join(home, ".opendaisugi", "pando", "sprigtest"),
	} {
		if _, err := os.Stat(untouched); !os.IsNotExist(err) {
			t.Fatalf("unexpected store created outside DAISUGI_DATA_DIR at %s", untouched)
		}
	}

	// Canonical OPENDAISUGI_HOME takes precedence over legacy DAISUGI_DATA_DIR.
	bothMap := map[string]string{
		"OPENDAISUGI_HOME": odHome,
		DataDirVar:         daisugiData,
		"XDG_DATA_HOME":    xdg,
	}
	if resolved := sprigDataHome(func(k string) string { return bothMap[k] }, home); resolved != odHome {
		t.Fatalf("OPENDAISUGI_HOME precedence = %q, want %q", resolved, odHome)
	}

	// Relative DAISUGI_DATA_DIR is ignored, falling back to XDG_DATA_HOME/opendaisugi
	// when OPENDAISUGI_HOME is unset and ~/.opendaisugi does not exist.
	envMap := map[string]string{
		DataDirVar:      "relative/dir",
		"XDG_DATA_HOME": xdg,
	}
	if resolved := sprigDataHome(func(k string) string { return envMap[k] }, home); resolved != filepath.Join(xdg, "opendaisugi") {
		t.Fatalf("relative DAISUGI_DATA_DIR fallback = %q, want %q", resolved, filepath.Join(xdg, "opendaisugi"))
	}
	// Tilde prefix expands against home.
	tildeMap := map[string]string{DataDirVar: "~/custom-data"}
	if resolved := sprigDataHome(func(k string) string { return tildeMap[k] }, home); resolved != filepath.Join(home, "custom-data") {
		t.Fatalf("tilde DAISUGI_DATA_DIR = %q, want %q", resolved, filepath.Join(home, "custom-data"))
	}
}
