package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// S13a: the live call needs an envelope that grants Pando's zoom and date
// (mcp_allowlist), and then loads that one server and may use the two.
func TestStewardLiveCallGetsZoomAndDate(t *testing.T) {
	h := newStewardHome(t)
	st := "--state=" + h.state
	h.run(t, "", "send", st, "--from", "lead-a", "hello")
	block := "```json\n" + `{"replies": [], "ledger": [], "notes": [], "summary": "s"}` + "\n```"
	result, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": block,
		"usage": map[string]int{"input_tokens": 30, "output_tokens": 10, "cache_creation_input_tokens": 500,
			"cache_read_input_tokens": 9000}})
	os.WriteFile(filepath.Join(h.home, "result.json"), result, 0o600)
	writeExec(t, filepath.Join(h.bin, "claude"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "args")+
		"\ncat > /dev/null\ncat "+filepath.Join(h.home, "result.json")+"\n")
	writeExec(t, filepath.Join(h.bin, "coppice"), "exit 0\n")
	env := filepath.Join(h.home, "envelope.yaml")
	config := func(grants string) {
		os.WriteFile(env, []byte("id: steward\ngenerated_by: test\ntask: the steward\npermissions:\n  shell: false\n  file_read:\n  - "+
			h.ws+"/**\n"+grants), 0o600)
		cfg, _ := json.Marshal(map[string]any{"workspace": h.ws, "envelope": env, "tools": []string{"Read"}})
		os.WriteFile(filepath.Join(h.state, "config.json"), cfg, 0o600)
	}
	config("  mcp_allowlist: [pando/zoom]\n")
	if code, _, errs := h.run(t, "", "run-once", st); code != 2 || !strings.Contains(errs, "pando/date") {
		t.Fatalf("no date grant: %d %q", code, errs)
	}
	config("  mcp_allowlist: ['pando/*']\n")
	if code, out, errs := h.run(t, "", "run-once", st); code != 0 {
		t.Fatalf("run-once: %d %q %q", code, out, errs)
	}
	args, _ := os.ReadFile(filepath.Join(h.home, "args"))
	if !strings.Contains(string(args), "--allowedTools\nRead mcp__pando__zoom mcp__pando__date\n") ||
		!strings.Contains(string(args), "--strict-mcp-config\n--mcp-config\n{\"mcpServers\":{\"pando\":") ||
		!strings.Contains(string(args), `"serve","--lookup"`) || !strings.Contains(string(args), "zoom(id, n)") {
		t.Fatalf("argv:\n%s", args)
	}
	// S17b: the cost report prices the call's four counts.
	code, out, errs := h.run(t, "", "cost", st)
	if code != 0 || !strings.Contains(out, "event 1 from lead-a (done): 1 call, in 30, cache write 500, cache read 9000, out 10: $0.0048") ||
		!strings.Contains(out, "total: 1 event, in 30, cache write 500, cache read 9000, out 10: $0.0048") {
		t.Fatalf("cost: %d %q %q", code, out, errs)
	}
	if code, out, _ = h.run(t, "", "cost", st, "--json"); code != 0 || !strings.Contains(out, `"cache_read_input_tokens": 9000`) {
		t.Fatalf("cost --json: %d %q", code, out)
	}
}

// S32, S20c: shadow takes the view budget and its folder for this run, so
// one rerun can try 32, 64 and 96 KiB side by side.
func TestStewardShadowTakesAViewBudgetAndAFolder(t *testing.T) {
	h := newStewardHome(t)
	tr := filepath.Join(h.home, "t.jsonl")
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": "u1", "timestamp": "2026-11-18T10:00:00Z",
		"message": map[string]any{"role": "user", "content": "<cross-session-message from-name=\"lead-a\">\nhello\n</cross-session-message>"}})
	os.WriteFile(tr, append(line, '\n'), 0o600)
	dir := filepath.Join(h.home, "shadow-32k")
	code, out, errs := h.run(t, "", "shadow", "--state="+h.state, "--transcript", tr, "--dry", "--view-bytes", "32768",
		"--dir", dir)
	if code != 0 || !strings.Contains(out, "event 1 from lead-a: system") {
		t.Fatalf("shadow: %d %q %q", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(dir, "steward.db")); err != nil {
		t.Fatal(err)
	}
	if code, _, errs = h.run(t, "", "shadow", "--state="+h.state, "--transcript", tr, "--dry", "--view-bytes", "100"); code != 2 ||
		!strings.Contains(errs, "view") {
		t.Fatalf("a bad budget: %d %q", code, errs)
	}
}

// S36: shape asks a set for plain answers in one store, with the
// read-only lookup server (zoom and date, its zoom log in the run's
// folder) and a few turns, and prints the scores, the zoom hits and the
// cost by kind.
func TestStewardShapeScoresASetWithZoomAndDate(t *testing.T) {
	h := newStewardHome(t)
	set := filepath.Join(h.home, "set.jsonl")
	os.WriteFile(set, []byte(`{"q": "What shipped?", "expect": ["epub fix"], "kind": "what-shipped", "source_ids": [3]}`+"\n"+
		`{"q": "What ran?", "expect": ["cmd-00ff00ff00ff00ff"], "kind": "what-shipped"}`+"\n"), 0o600)
	result, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": "The epub fix shipped.",
		"usage": map[string]int{"input_tokens": 30, "output_tokens": 10, "cache_creation_input_tokens": 1000}})
	os.WriteFile(filepath.Join(h.home, "result.json"), result, 0o600)
	dir := filepath.Join(h.home, "shape-run")
	zlog := filepath.Join(dir, "zoom.jsonl")
	// The fake call keeps its argv and stdin, and logs one zoom as the
	// lookup server would.
	writeExec(t, filepath.Join(h.bin, "claude"), "printf '%s\\n' \"$@\" >> "+filepath.Join(h.home, "args")+
		"\ncat >> "+filepath.Join(h.home, "stdin")+"\nprintf '%s\\n' '{\"tool\":\"zoom\",\"id\":2,\"n\":2,\"ok\":true}' >> "+zlog+
		"\ncat "+filepath.Join(h.home, "result.json")+"\n")
	code, out, errs := h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--dir", dir, "--view-bytes", "32768")
	if code != 0 || !strings.Contains(out, "what-shipped: P 1.000 R 0.500") || !strings.Contains(out, "all: P 1.000") ||
		!strings.Contains(out, "zoomed to the right place 1 of 1") || !strings.Contains(out, "2 zoom calls") ||
		!strings.Contains(out, "cache write $0.0075") {
		t.Fatalf("shape: %d %q %q", code, out, errs)
	}
	args, _ := os.ReadFile(filepath.Join(h.home, "args"))
	a := string(args)
	if strings.Count(a, "--tools\n\n") != 2 || !strings.Contains(a, "--strict-mcp-config\n--mcp-config\n{\"mcpServers\":{\"pando\":") ||
		!strings.Contains(a, `"serve","--lookup","--zoom-log","`+zlog+`"`) ||
		!strings.Contains(a, "--allowedTools\nmcp__pando__zoom mcp__pando__date\n") ||
		!strings.Contains(a, "--max-turns\n30\n") || !strings.Contains(a, "zoom(id, n)") ||
		strings.Contains(a, "## Write-back") || strings.Contains(a, "## Pando recall") {
		t.Fatalf("argv:\n%s", a)
	}
	// The two calls have the same system prompt: the cache is written once.
	var sys []string
	lines := strings.Split(a, "\n")
	for i, l := range lines {
		if l == "--system-prompt" && i+1 < len(lines) {
			sys = append(sys, strings.Join(lines[i+1:], "\n"))
		}
	}
	if len(sys) != 2 || strings.SplitN(sys[0], "--system-prompt", 2)[0] == "" {
		t.Fatalf("system prompts %d", len(sys))
	}
	first := strings.SplitN(a, "-p\n", 3)
	if len(first) != 3 || first[1] != first[2] {
		t.Fatalf("the two calls differ in argv:\n%s", a)
	}
	if code, _, errs = h.run(t, "", "shape", "--state="+h.state); code != 2 || !strings.Contains(errs, "--questions") {
		t.Fatalf("no set: %d %q", code, errs)
	}
}

// S36: the shape call's turns are a high safety cap, 30 by default and
// set with --max-turns; 0 or less is refused.
func TestStewardShapeTakesAMaxTurnsCap(t *testing.T) {
	h := newStewardHome(t)
	set := filepath.Join(h.home, "set.jsonl")
	os.WriteFile(set, []byte(`{"q": "What shipped?", "expect": ["epub fix"]}`+"\n"), 0o600)
	writeExec(t, filepath.Join(h.bin, "claude"), "printf '%s\\n' \"$@\" >> "+filepath.Join(h.home, "args")+
		"\ncat > /dev/null\nprintf '%s' '{\"type\":\"result\",\"is_error\":false,\"result\":\"The epub fix.\"}'\n")
	code, out, errs := h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--dir", filepath.Join(h.home, "r1"),
		"--view-bytes", "32768", "--max-turns", "7")
	args, _ := os.ReadFile(filepath.Join(h.home, "args"))
	if code != 0 || !strings.Contains(string(args), "--max-turns\n7\n") {
		t.Fatalf("shape: %d %q %q\n%s", code, out, errs, args)
	}
	if code, _, errs = h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--max-turns", "0"); code != 2 ||
		!strings.Contains(errs, "--max-turns") {
		t.Fatalf("--max-turns 0: %d %q", code, errs)
	}
}

// S36: a call that exits non-zero keeps what claude -p said: the JSON
// result's subtype, result and errors, and the last of its stderr. It is
// priced from the usage in that JSON; only a call with no JSON at all is
// not priced, and the cost line counts it.
func TestStewardShapeKeepsAFailedCallsTextAndPricesIt(t *testing.T) {
	h := newStewardHome(t)
	set := filepath.Join(h.home, "set.jsonl")
	os.WriteFile(set, []byte(`{"q": "a?", "expect": ["x"]}`+"\n"+`{"q": "b?", "expect": ["y"]}`+"\n"), 0o600)
	maxTurns, _ := json.Marshal(map[string]any{"type": "result", "subtype": "error_max_turns", "is_error": true,
		"num_turns": 31, "errors": []string{"ran out of turns"},
		"usage": map[string]int{"input_tokens": 1000, "output_tokens": 100}})
	os.WriteFile(filepath.Join(h.home, "max.json"), maxTurns, 0o600)
	n := filepath.Join(h.home, "n")
	// Call 1: out of turns, its JSON on stdout. Call 2: no JSON at all.
	writeExec(t, filepath.Join(h.bin, "claude"), "cat > /dev/null\necho x >> "+n+"\n"+
		"if [ $(wc -l < "+n+") = 1 ]; then cat "+filepath.Join(h.home, "max.json")+"; echo 'early noise' >&2; "+
		"echo 'TAIL-OF-STDERR' >&2; exit 1; fi\necho 'NO-JSON-CRASH' >&2\nexit 1\n")
	code, out, errs := h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--dir", filepath.Join(h.home, "r"),
		"--view-bytes", "32768")
	lines := strings.Split(out, "\n")
	if code != 0 || !strings.HasPrefix(lines[0], "q1 ") || !strings.Contains(lines[0], "failed") ||
		!strings.Contains(lines[0], "exited 1") || !strings.Contains(lines[0], "error_max_turns") ||
		!strings.Contains(lines[0], "ran out of turns") || !strings.Contains(lines[0], "TAIL-OF-STDERR") ||
		!strings.Contains(lines[1], "no JSON") || !strings.Contains(lines[1], "NO-JSON-CRASH") {
		t.Fatalf("shape: %d %q %q", code, out, errs)
	}
	// 1000 in at $3 and 100 out at $15 a million: $0.0045.
	if !strings.Contains(out, "cost at view 32768 bytes: $0.0045, 2 calls, 1 not priced") ||
		!strings.Contains(out, "cost in total: $0.0045, 2 calls, 1 not priced") {
		t.Fatalf("cost lines: %q", out)
	}
}

// S36: --view-bytes takes several sizes, each run in a folder of its own
// under --dir, with a cost line for each size and one in total.
// --max-dollars stops the exam before the next question once the priced
// cost passes it, across sizes, and says so.
func TestStewardShapeStopsAtMaxDollarsAcrossSizes(t *testing.T) {
	h := newStewardHome(t)
	set := filepath.Join(h.home, "set.jsonl")
	os.WriteFile(set, []byte(`{"q": "a?", "expect": ["x"]}`+"\n"+`{"q": "b?", "expect": ["x"]}`+"\n"+
		`{"q": "c?", "expect": ["x"]}`+"\n"), 0o600)
	// Each call reports 1000 output tokens: $0.015.
	result, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": "x",
		"usage": map[string]int{"output_tokens": 1000}})
	os.WriteFile(filepath.Join(h.home, "result.json"), result, 0o600)
	calls := filepath.Join(h.home, "calls")
	writeExec(t, filepath.Join(h.bin, "claude"), "cat > /dev/null\necho x >> "+calls+"\ncat "+
		filepath.Join(h.home, "result.json")+"\n")
	dir := filepath.Join(h.home, "exam")
	code, out, errs := h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--dir", dir,
		"--view-bytes", "32768,65536", "--max-dollars", "0.04")
	got, _ := os.ReadFile(calls)
	// The guard stops before a question when the spend so far plus the
	// dearest question so far would pass the cap, so the cap is never
	// passed by a whole question. Size 32768: two questions, $0.030; the
	// third could reach $0.045. The exam stops there: size 65536 never
	// starts.
	if code != 0 || strings.Count(string(got), "x") != 2 ||
		!strings.Contains(out, "cost at view 32768 bytes: $0.0300, 2 calls, 0 not priced") ||
		!strings.Contains(out, "stopped before question 3 of 3: $0.0300 spent, and the next could pass --max-dollars $0.0400 (the dearest question so far cost $0.0150)") ||
		strings.Contains(out, "view 65536 bytes") ||
		!strings.Contains(out, "cost in total: $0.0300, 2 calls, 0 not priced") {
		t.Fatalf("shape: %d %q %q, %d calls", code, out, errs, strings.Count(string(got), "x"))
	}
	if _, err := os.Stat(filepath.Join(dir, "32768", "steward.db")); err != nil {
		t.Fatalf("size 32768: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "65536")); err == nil {
		t.Fatal("size 65536 ran past the guard")
	}
	code, out, _ = h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--dir", filepath.Join(h.home, "j"),
		"--view-bytes", "32768", "--json")
	if code != 0 || !strings.Contains(out, `"view_bytes": 32768`) || !strings.Contains(out, `"not_priced": 0`) {
		t.Fatalf("--json: %d %q", code, out)
	}
	for _, bad := range [][]string{{"--max-dollars", "-1"}, {"--view-bytes", "32768,x"}} {
		args := append([]string{"shape", "--state=" + h.state, "--questions", set}, bad...)
		if code, _, errs := h.run(t, "", args...); code != 2 {
			t.Fatalf("%v: %d %q", bad, code, errs)
		}
	}
	if code, _, errs := h.run(t, "", "shadow", "--state="+h.state, "--transcript", set, "--max-dollars", "-1"); code != 2 ||
		!strings.Contains(errs, "--max-dollars") {
		t.Fatalf("shadow --max-dollars -1: %d %q", code, errs)
	}
}

// shape --recall gives the call Pando's recall beside zoom and date: the
// server gets --lookup-recall, the call may use mcp__pando__recall, and the
// system text names it. Without the flag nothing changes (the test above).
func TestStewardShapeRecallAddsTheRecallTool(t *testing.T) {
	h := newStewardHome(t)
	set := filepath.Join(h.home, "set.jsonl")
	os.WriteFile(set, []byte(`{"q": "What shipped?", "expect": ["epub fix"]}`+"\n"), 0o600)
	writeExec(t, filepath.Join(h.bin, "claude"), "printf '%s\\n' \"$@\" >> "+filepath.Join(h.home, "args")+
		"\ncat > /dev/null\nprintf '%s' '{\"type\":\"result\",\"is_error\":false,\"result\":\"The epub fix.\"}'\n")
	code, out, errs := h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--dir", filepath.Join(h.home, "r1"),
		"--view-bytes", "32768", "--recall")
	args, _ := os.ReadFile(filepath.Join(h.home, "args"))
	a := string(args)
	if code != 0 || !strings.Contains(a, `"--lookup-recall"`) ||
		!strings.Contains(a, "--allowedTools\nmcp__pando__zoom mcp__pando__date mcp__pando__recall\n") ||
		!strings.Contains(a, "zoom, date and recall") || !strings.Contains(a, "Name only the ids the question asks for") {
		t.Fatalf("shape --recall: %d %q %q\n%s", code, out, errs, a)
	}
}

// shape --rescore FILE scores a saved exam's answers again with the set's
// key (S37), with no call: the question's own ids, quotes and the key's
// also list cost nothing.
func TestStewardShapeRescoresASavedExam(t *testing.T) {
	h := newStewardHome(t)
	set := filepath.Join(h.home, "set.jsonl")
	os.WriteFile(set, []byte(`{"q": "Which commit is master at (board-0178)?", "expect": ["952096c"], "kind": "shipped", "also": ["22f2634"]}`+"\n"), 0o600)
	saved := filepath.Join(h.home, "exam.json")
	os.WriteFile(saved, []byte(`{"sizes":[{"view_bytes":32768,"dir":"x","report":{"results":[{"q":"Which commit is master at (board-0178)?",`+
		`"kind":"shipped","expect":["952096c"],"status":"done","answer":"Per board-0178 it is 952096c. Local master 22f2634 is clean."}]}}]}`), 0o600)
	writeExec(t, filepath.Join(h.bin, "claude"), "echo called >> "+filepath.Join(h.home, "called")+"\nexit 1\n")
	code, out, errs := h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--rescore", saved)
	if code != 0 || !strings.Contains(out, "all: P 1.000 R 1.000 F1 1.000") {
		t.Fatalf("rescore: %d %q %q", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(h.home, "called")); err == nil {
		t.Fatal("rescore made a call")
	}
	// A bare report (an older run's --json, with no sizes) rescores too.
	bare := filepath.Join(h.home, "bare.json")
	os.WriteFile(bare, []byte(`{"results":[{"q":"Which commit is master at (board-0178)?","kind":"shipped","expect":["952096c"],`+
		`"status":"done","answer":"It is 952096c."}]}`), 0o600)
	if code, out, errs := h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--rescore", bare); code != 0 ||
		!strings.Contains(out, "all: P 1.000 R 1.000") {
		t.Fatalf("bare report: %d %q %q", code, out, errs)
	}
	code, out, _ = h.run(t, "", "shape", "--state="+h.state, "--questions", set, "--rescore", saved, "--json")
	if code != 0 || !strings.Contains(out, `"Precision": 1`) {
		t.Fatalf("rescore --json: %d %q", code, out)
	}
}
