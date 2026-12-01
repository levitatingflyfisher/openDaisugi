package callimprove

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/llm"
)

// testSandbox returns a Sandbox that uses bwrap when the host kernel
// allows unprivileged user namespaces, or falls back to the isolated
// python3 -I -S -E + AST + rlimit runner when tests run inside an outer
// container sandbox that blocks nested CLONE_NEWUSER.
//
// The fallback is decided by the host alone (can bwrap make a user
// namespace at all?), never by whether our own sandbox ran: a broken
// argument list must fail the tests, not quietly unsandbox them.
func testSandbox(t *testing.T) *Sandbox {
	t.Helper()
	sb := DefaultSandbox()
	if HostCanSandbox() {
		return sb
	}
	sb.RequireBwrap = false
	return sb
}

// The production sandbox, exactly as the door builds it, must run a
// script wherever the host allows a user namespace. Before this test,
// bwrap refused the argument list on every call ("--disable-userns
// requires --unshare-user"), so no script proposal could ever pass.
func TestTheProductionSandboxRunsAScript(t *testing.T) {
	if !HostCanSandbox() {
		t.Skip("this host cannot make a user namespace; the door would fail closed here")
	}
	src := "import json, re, datetime, hashlib, decimal, statistics\n\ndef solve(params):\n    return json.dumps({'n': params['n'] * 2})\n"
	ans, err := DefaultSandbox().RunScript(t.Context(), src, ScriptSHA256(src), map[string]any{"n": 21})
	if err != nil {
		t.Fatalf("production sandbox refused a pure script: %v", err)
	}
	if ans.Output != `{"n": 42}` {
		t.Fatalf("unexpected output: %q", ans.Output)
	}
}

type funcModelClient func(ctx context.Context, system, user string) (string, error)

func (f funcModelClient) Complete(ctx context.Context, system, user string) (string, error) {
	return f(ctx, system, user)
}

func TestSchemaValidationAndParamExtraction(t *testing.T) {
	minZero, maxHundred := 0.0, 100.0
	params := []ParamSpec{
		{Name: "id", Type: "string", Pattern: `Ticket ([0-9a-f]{8})`, Required: true},
		{Name: "parts", Type: "integer", Pattern: `has (\d+) parts`, Min: &minZero, Max: &maxHundred, Required: true},
	}
	schema := BuildParamSchema(params)

	// Regex fast path: zero model calls.
	modelCalls := 0
	mockExt := funcModelClient(func(_ context.Context, _, _ string) (string, error) {
		modelCalls++
		return `{"id":"4f3a9b21","parts":12}`, nil
	})
	vals, usedModel, err := ExtractParams(t.Context(), "Ticket 4f3a9b21 has 12 parts.", params, schema, mockExt)
	if err != nil || usedModel || modelCalls != 0 {
		t.Fatalf("regex fast path failed: vals=%v usedModel=%v calls=%d err=%v", vals, usedModel, modelCalls, err)
	}
	if vals["id"] != "4f3a9b21" || vals["parts"] != int64(12) {
		t.Fatalf("unexpected vals: %#v", vals)
	}

	// JSONPath fast path: zero model calls.
	jpParams := []ParamSpec{
		{Name: "id", Type: "string", JSONPath: "$.ticket.id", Required: true},
		{Name: "count", Type: "integer", JSONPath: "$.items[0].count", Min: &minZero, Required: true},
	}
	vals, usedModel, err = ExtractParams(t.Context(), `{"ticket":{"id":"deadbeef"},"items":[{"count":7}]}`, jpParams, nil, mockExt)
	if err != nil || usedModel || modelCalls != 0 || vals["id"] != "deadbeef" || vals["count"] != int64(7) {
		t.Fatalf("jsonpath failed: vals=%v usedModel=%v calls=%d err=%v", vals, usedModel, modelCalls, err)
	}

	// Paraphrased input misses regex: small model fallback extracts cleanly.
	vals, usedModel, err = ExtractParams(t.Context(), "Please count twelve pieces for case 4f3a9b21.", params, schema, mockExt)
	if err != nil || !usedModel || modelCalls != 1 || vals["parts"] != int64(12) {
		t.Fatalf("model fallback failed: vals=%v usedModel=%v calls=%d err=%v", vals, usedModel, modelCalls, err)
	}

	// Out-of-range value rejected by Draft-07 schema validator.
	badExt := funcModelClient(func(_ context.Context, _, _ string) (string, error) {
		return `{"id":"4f3a9b21","parts":500}`, nil
	})
	if _, _, err := ExtractParams(t.Context(), "Paraphrased", params, schema, badExt); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Fatalf("expected maximum violation, got %v", err)
	}

	// Draft-07 extra checks: enum, pattern, additionalProperties.
	strictSchema := map[string]any{
		"type":                 "object",
		"required":             []any{"env"},
		"additionalProperties": false,
		"properties": map[string]any{
			"env": map[string]any{"type": "string", "enum": []any{"dev", "prod"}, "pattern": "^[a-z]+$"},
		},
	}
	if err := ValidateSchema(strictSchema, map[string]any{"env": "dev"}); err != nil {
		t.Fatalf("valid object failed: %v", err)
	}
	if err := ValidateSchema(strictSchema, map[string]any{"env": "staging"}); err == nil {
		t.Fatal("enum violation allowed")
	}
	if err := ValidateSchema(strictSchema, map[string]any{"env": "dev", "extra": 1}); err == nil {
		t.Fatal("additionalProperties violation allowed")
	}
}

func TestSandboxBwrapArgsAndFailClosed(t *testing.T) {
	sb := DefaultSandbox()
	if !sb.RequireBwrap {
		t.Fatal("DefaultSandbox must require bwrap fail-closed")
	}
	args := strings.Join(sb.BwrapArgs(), " ")
	for _, want := range []string{"--unshare-all", "--unshare-user", "--unshare-net", "--disable-userns", "--cap-drop ALL", "--ro-bind /usr /usr", "--tmpfs /tmp", "-I -S -E"} {
		if !strings.Contains(args, want) {
			t.Fatalf("bwrap args missing %q: %s", want, args)
		}
	}
	// Missing bwrap binary must fail closed.
	missing := DefaultSandbox()
	missing.BwrapPath = filepath.Join(t.TempDir(), "no-such-bwrap")
	if _, err := missing.RunScript(t.Context(), "def solve(p):\n    return 'ok'\n", "", nil); err == nil || !strings.Contains(err.Error(), "requires bwrap") {
		t.Fatalf("missing bwrap did not fail closed: %v", err)
	}
	// Digest mismatch must fail closed before execution.
	if _, err := missing.RunScript(t.Context(), "def solve(p):\n    return 'ok'\n", "0000000000000000", nil); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("digest mismatch did not fail closed: %v", err)
	}
}

func TestSandboxPurityCheckAndIsolation(t *testing.T) {
	sb := testSandbox(t)
	good := "import json, math\n\ndef solve(params):\n    return json.dumps({'id': params['id'], 'sq': int(math.pow(params['n'], 2))})\n"
	ans, err := sb.RunScript(t.Context(), good, ScriptSHA256(good), map[string]any{"id": "abc", "n": 4})
	if err != nil {
		t.Fatalf("good script failed: %v", err)
	}
	if ans.Output != `{"id": "abc", "sq": 16}` && ans.Output != `{"id":"abc","sq":16}` {
		t.Fatalf("unexpected output: %q", ans.Output)
	}
	if ans.TokensIn == nil || *ans.TokensIn != 0 || ans.TokensOut == nil || *ans.TokensOut != 0 {
		t.Fatalf("tokens not zero: %v %v", ans.TokensIn, ans.TokensOut)
	}

	// Disallowed imports, builtins, and dunder escapes must be rejected.
	badScripts := []struct {
		name, src string
	}{
		{"os import", "import os\ndef solve(p):\n    return os.getcwd()\n"},
		{"socket import", "import socket\ndef solve(p):\n    return 'no'\n"},
		{"urllib import", "from urllib.request import urlopen\ndef solve(p):\n    return 'no'\n"},
		{"open call", "def solve(p):\n    return open('/etc/passwd').read()\n"},
		{"eval call", "def solve(p):\n    return str(eval('1+1'))\n"},
		{"dunder escape", "def solve(p):\n    return str(().__class__.__bases__)\n"},
		{"missing solve", "def other(p):\n    return 'x'\n"},
	}
	for _, tc := range badScripts {
		if err := CheckScriptPurity(tc.src); err == nil {
			t.Errorf("%s: Go purity check allowed bad script", tc.name)
		}
		if _, err := sb.RunScript(t.Context(), tc.src, "", nil); err == nil {
			t.Errorf("%s: sandbox allowed bad script", tc.name)
		}
	}

	// Wall-clock timeout stops infinite loops.
	short := *sb
	short.Timeout = 300 * time.Millisecond
	loop := "def solve(p):\n    while True:\n        pass\n"
	if _, err := short.RunScript(t.Context(), loop, "", nil); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("infinite loop did not time out: %v", err)
	}

	// Output cap stops oversized output.
	capped := *sb
	capped.OutputCap = 128
	bigOut := "def solve(p):\n    return 'a' * 1000\n"
	if _, err := capped.RunScript(t.Context(), bigOut, "", nil); err == nil || !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("oversized output did not fail: %v", err)
	}
}

func TestLookupIndexAndHTTPEmbedder(t *testing.T) {
	reqA := []byte(`{"model":"big-m","messages":[{"role":"system","content":"Extract ticket id and parts as JSON."},{"role":"user","content":"Ticket 4f3a9b21 has 12 parts."}]}`)
	reqSame := []byte(`{"model":"big-m","messages":[{"role":"system","content":"Extract ticket id and parts as JSON."},{"role":"user","content":"Ticket dead1234 has 99 parts."}]}`)
	reqOther := []byte(`{"model":"big-m","messages":[{"role":"system","content":"Translate French poetry."},{"role":"user","content":"Bonjour le monde."}]}`)

	key, err := BuildLookupKey(t.Context(), reqA, nil, DefaultLookupThreshold)
	if err != nil {
		t.Fatal(err)
	}
	rawKey, _ := json.Marshal(key)
	for _, secret := range []string{"Ticket", "Extract", "4f3a9b21", "parts"} {
		if strings.Contains(string(rawKey), secret) {
			t.Fatalf("lookup key leaked prompt text %q: %s", secret, rawKey)
		}
	}
	ok, score, err := key.Matches(t.Context(), reqSame, nil)
	if err != nil || !ok || score < 0.99 {
		t.Fatalf("same template should score ~1.0: ok=%v score=%v err=%v", ok, score, err)
	}
	ok, score, err = key.Matches(t.Context(), reqOther, nil)
	if err != nil || ok || score >= DefaultLookupThreshold {
		t.Fatalf("unrelated template should miss: ok=%v score=%v err=%v", ok, score, err)
	}

	// Provider-agnostic /v1/embeddings mock test.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			http.Error(w, "bad path", 404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"data": []any{map[string]any{"embedding": []float64{0.6, 0.8}}},
		})
	}))
	defer srv.Close()
	he := &HTTPEmbedder{BaseURL: srv.URL, Model: "embed-m"}
	vec, err := he.Encode(t.Context(), "hello")
	if err != nil || len(vec) != 2 {
		t.Fatalf("HTTPEmbedder failed: vec=%v err=%v", vec, err)
	}
}

func TestLLMModelClientIsProviderAgnosticAcrossOpenAIAndAnthropic(t *testing.T) {
	var seenPaths []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenPaths = append(seenPaths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/chat/completions":
			json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": `{"ok":"openai"}`}, "finish_reason": "stop"}},
			})
		case "/v1/messages":
			json.NewEncoder(w).Encode(map[string]any{
				"type":    "message",
				"content": []any{map[string]any{"type": "text", "text": `{"ok":"anthropic"}`}},
			})
		default:
			http.Error(w, "unexpected path", 404)
		}
	}))
	defer srv.Close()

	lc := llm.New(llm.Env{Getenv: func(string) (string, bool) { return "", false }})
	lc.Pin("api")
	baseOpenAI := srv.URL + "/v1"
	modelO := "gpt-test"
	mcO, err := NewProfileModelClient(lc, &agentprof.Profile{Name: "oa", Wire: "openai", BaseURL: &baseOpenAI, Model: &modelO}, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	outO, err := mcO.Complete(t.Context(), "sys", "usr")
	if err != nil || outO != `{"ok":"openai"}` {
		t.Fatalf("openai wire: out=%q err=%v", outO, err)
	}

	baseAnth := srv.URL
	modelA := "claude-test"
	keyA := "sk-ant-test-key"
	mcA, err := NewProfileModelClient(lc, &agentprof.Profile{Name: "an", Wire: "anthropic", BaseURL: &baseAnth, Model: &modelA, Key: &keyA}, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	outA, err := mcA.Complete(t.Context(), "sys", "usr")
	if err != nil || outA != `{"ok":"anthropic"}` {
		t.Fatalf("anthropic wire: out=%q err=%v", outA, err)
	}

	// claude-code CLI wire must be refused.
	if _, err := NewProfileModelClient(lc, &agentprof.Profile{Name: "cc", Wire: "claude-code", Model: &modelA}, 10, true); err == nil {
		t.Fatal("claude-code wire should be rejected")
	}
	if len(seenPaths) != 2 {
		t.Fatalf("paths %v", seenPaths)
	}
}

func writeSyntheticCalls(t *testing.T, dir string, now time.Time) (string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var lines []string
	var tmpl string
	for i := 0; i < 24; i++ {
		at := now.Add(-time.Duration(i+1) * time.Hour)
		id := fmt.Sprintf("%08x", 0x4f3a9b21+i*7919)
		reqObj := map[string]any{
			"model": "big-m",
			"messages": []any{
				map[string]any{"role": "system", "content": "Extract the id and the parts as JSON."},
				map[string]any{"role": "user", "content": fmt.Sprintf("Ticket %s has %d parts.", id, 10+i)},
			},
		}
		reqBytes, _ := json.Marshal(reqObj)
		tmpl = allotment.TemplateHash(reqBytes)
		in, out := 400, 60
		rec, _ := json.Marshal(map[string]any{
			"time":       at.UTC().Format(time.RFC3339Nano),
			"door":       "local",
			"caller":     "jobs",
			"route":      "/v1/chat/completions",
			"model":      "big-m",
			"template":   tmpl,
			"status":     200,
			"seconds":    12.5,
			"request":    json.RawMessage(reqBytes),
			"output":     fmt.Sprintf(`{"id":%q,"parts":%d}`, id, 10+i),
			"stop":       "stop",
			"tokens_in":  in,
			"tokens_out": out,
		})
		lines = append(lines, string(rec))
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-11.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return tmpl, GroupID("jobs", tmpl, "big-m")
}

// ticketOracle answers the ticket step as big-m would: the id and the
// parts the user text names.
func ticketOracle(string) (Replayer, error) {
	re := regexp.MustCompile(`Ticket ([0-9a-f]{8}) has (\d+) parts`)
	return &truthReplayer{solve: func(user string) string {
		m := re.FindStringSubmatch(user)
		n, _ := strconv.Atoi(m[2])
		return fmt.Sprintf(`{"id":%q,"parts":%d}`, m[1], n)
	}}, nil
}

func TestSynthesizeVerifyApplyAndDoorExecutionEndToEnd(t *testing.T) {
	sb := testSandbox(t)
	home := t.TempDir()
	setSelfImprove(t, home, true)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	_, groupID := writeSyntheticCalls(t, filepath.Join(home, "calls"), now)

	// Builder returns a 2(a) parameterized script with regex extractors.
	builder := funcModelClient(func(_ context.Context, _, _ string) (string, error) {
		return `{
  "form": "parameterized-script",
  "params": [
    {"name": "id", "type": "string", "pattern": "Ticket ([0-9a-f]{8})", "required": true},
    {"name": "parts", "type": "integer", "pattern": "has (\\d+) parts", "min": 0, "required": true}
  ],
  "script": "import json\n\ndef solve(params):\n    return json.dumps({'id': params['id'], 'parts': int(params['parts'])}, separators=(',', ':'))\n"
}`, nil
	})

	rep, err := Analyse(t.Context(), Options{
		Dir:         filepath.Join(home, "calls"),
		Since:       now.Add(-7 * 24 * time.Hour),
		Replay:      true,
		Mode:        "script",
		Oracle:      ticketOracle,
		Builder:     builder,
		BuilderInfo: &Rung{Profile: "big", Model: "big-m"},
		Sandbox:     sb,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Candidates) != 1 {
		t.Fatalf("candidates %+v", rep.Candidates)
	}
	c := rep.Candidates[0]
	if !c.Passed || c.Form != FormParamScript || c.Sample.Passed != 10 || c.Variants.Passed != 10 {
		t.Fatalf("candidate did not pass 10/10 + 10/10: %+v sample=%+v variants=%+v", c, c.Sample, c.Variants)
	}
	if c.Cost == nil || c.Cost.TokensSaved == nil || *c.Cost.TokensSaved != 460*24 {
		t.Fatalf("unexpected cost: %+v", c.Cost)
	}

	// Write proposals + verified script file (mode 0600, no prompt text in proposal JSON).
	wrote, err := WriteProposals(ProposalDir(home), rep, now)
	if err != nil || len(wrote) != 1 {
		t.Fatalf("WriteProposals: %v %v", wrote, err)
	}
	propRaw, _ := os.ReadFile(wrote[0])
	if strings.Contains(string(propRaw), "4f3a9b21") || strings.Contains(string(propRaw), "def solve") {
		t.Fatalf("proposal JSON leaked source or call data: %s", propRaw)
	}
	scriptPath := ScriptPath(home, groupID)
	if fi, err := os.Stat(scriptPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("script file stat: %v %v", fi, err)
	}

	// Apply the script rule.
	rule, err := Apply(home, groupID, Target{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if rule.Form != FormParamScript || rule.ToModel != "script" || rule.Bar != 1.0 || rule.Allowed() != 0 {
		t.Fatalf("applied rule: %+v", rule)
	}

	// Serve through a real allotment.Door: first call hits script locally
	// and shadows against the original model; tampering fails closed and
	// falls back once to the original model, auto-demoting the rule.
	origAnswer := `{"id":"dead1234","parts":42}`
	var origMu sync.Mutex
	var origHolders []string
	origSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origMu.Lock()
		origHolders = append(origHolders, r.Header.Get(allotment.DoorHolderHeader))
		ans := origAnswer
		origMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": ans}, "finish_reason": "stop"}},
		})
	}))
	defer origSrv.Close()

	book := NewBook(home, nil, nil)
	book.SetSandbox(sb)
	door, err := allotment.NewRecordDoor("paid", origSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	door.Rules = book
	doorSrv := httptest.NewServer(door)
	defer doorSrv.Close()

	callDoor := func(user string) (int, string) {
		body := fmt.Sprintf(`{"model":"big-m","messages":[{"role":"system","content":"Extract the id and the parts as JSON."},{"role":"user","content":%q}]}`, user)
		req, _ := http.NewRequest("POST", doorSrv.URL+"/v1/chat/completions", strings.NewReader(body))
		req.Header.Set(allotment.DoorHolderHeader, "jobs")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1) Matching call: served locally by verified script; shadow passes!
	code, out := callDoor("Ticket dead1234 has 42 parts.")
	if code != 200 || !strings.Contains(out, `\"id\":\"dead1234\",\"parts\":42`) {
		t.Fatalf("script call got %d %s", code, out)
	}
	door.WaitShadows()
	rs, _ := ReadRules(home)
	if rs.Rules[0].State != StateOn || rs.Rules[0].ShadowsPassed != 1 {
		t.Fatalf("after passing shadow: %+v", rs.Rules[0])
	}
	origMu.Lock()
	if len(origHolders) != 1 || origHolders[0] != "improver" {
		t.Fatalf("expected only background shadow on origSrv, got %v", origHolders)
	}
	origMu.Unlock()

	// 2) Tampering with the script file on disk must fail closed, fall back
	//    once to the original model, and auto-demote the rule!
	if err := os.WriteFile(scriptPath, []byte("def solve(p):\n    return 'tampered'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	origMu.Lock()
	origAnswer = `{"id":"cafe5678","parts":99}`
	origMu.Unlock()
	code, out = callDoor("Ticket cafe5678 has 99 parts.")
	if code != 200 || !strings.Contains(out, `\"id\":\"cafe5678\",\"parts\":99`) {
		t.Fatalf("tampered fallback got %d %s", code, out)
	}
	rs, _ = ReadRules(home)
	if rs.Rules[0].State != StateDemoted || rs.Rules[0].Fallbacks != 1 {
		t.Fatalf("tampered script did not demote rule: %+v", rs.Rules[0])
	}
}

func TestPlainScript2CAndFailingVariantRejection(t *testing.T) {
	sb := testSandbox(t)
	home := t.TempDir()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	writeSyntheticCalls(t, filepath.Join(home, "calls"), now)

	// 2(c) plain-script: zero params, parses params["user"] directly.
	plainBuilder := funcModelClient(func(_ context.Context, _, _ string) (string, error) {
		return `{
  "form": "plain-script",
  "params": [],
  "script": "import json, re\n\ndef solve(params):\n    u = params['user']\n    tid = re.search(r'Ticket ([0-9a-f]{8})', u).group(1)\n    pts = int(re.search(r'has (\\d+) parts', u).group(1))\n    return json.dumps({'id': tid, 'parts': pts}, separators=(',', ':'))\n"
}`, nil
	})
	rep, err := Analyse(t.Context(), Options{
		Dir:     filepath.Join(home, "calls"),
		Since:   now.Add(-7 * 24 * time.Hour),
		Replay:  true,
		Mode:    "script",
		Oracle:  ticketOracle,
		Builder: plainBuilder,
		Sandbox: sb,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Candidates) != 1 || !rep.Candidates[0].Passed || rep.Candidates[0].Form != FormPlainScript {
		t.Fatalf("plain-script failed: %+v", rep.Candidates)
	}

	// A script that hardcodes stored values passes 0 variants and MUST be rejected.
	overfitBuilder := funcModelClient(func(_ context.Context, _, _ string) (string, error) {
		return `{
  "form": "plain-script",
  "params": [],
  "script": "import json\n\ndef solve(params):\n    return json.dumps({'id': '00000000', 'parts': 0})\n"
}`, nil
	})
	repBad, err := Analyse(t.Context(), Options{
		Dir:     filepath.Join(home, "calls"),
		Since:   now.Add(-7 * 24 * time.Hour),
		Replay:  true,
		Mode:    "script",
		Oracle:  ticketOracle,
		Builder: overfitBuilder,
		Sandbox: sb,
	})
	if err != nil {
		t.Fatal(err)
	}
	if repBad.Candidates[0].Passed {
		t.Fatalf("overfit script should not pass: %+v", repBad.Candidates[0])
	}
}
