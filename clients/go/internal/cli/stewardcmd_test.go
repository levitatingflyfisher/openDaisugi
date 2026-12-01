package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/pando"
)

type stewardHome struct {
	home, data, state, ws, bin string
}

func newStewardHome(t *testing.T) stewardHome {
	t.Helper()
	home := t.TempDir()
	h := stewardHome{home: home, data: filepath.Join(home, "data"), state: filepath.Join(home, "state"),
		ws: filepath.Join(home, "ws"), bin: filepath.Join(home, "bin")}
	for _, d := range []string{h.data, h.state, h.ws, h.bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h stewardHome) run(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Main(&Env{Args: append([]string{"steward"}, args...), Stdin: strings.NewReader(stdin), Stdout: &out,
		Stderr: &errb, Environ: []string{"HOME=" + h.home, "OPENDAISUGI_HOME=" + h.data,
			"PATH=" + h.bin + ":/usr/bin:/bin", "TMPDIR=" + t.TempDir()}})
	return code, out.String(), errb.String()
}

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// S27-S29: send stores and acknowledges; a repeated request id is a
// duplicate; inbox and ledger print the state, also as JSON.
func TestStewardSendInboxAndLedger(t *testing.T) {
	h := newStewardHome(t)
	st := "--state=" + h.state
	if code, out, errs := h.run(t, "", "send", st, "--from", "worker", "--request-id", "r-1", "Shipped", "1a2b3c4."); code != 0 || out != "queued 1\n" {
		t.Fatalf("send: %d %q %q", code, out, errs)
	}
	if code, out, _ := h.run(t, "", "send", st, "--from", "worker", "--request-id", "r-1", "again"); code != 0 || out != "duplicate 1\n" {
		t.Fatalf("resend: %d %q", code, out)
	}
	file := filepath.Join(h.home, "report.md")
	os.WriteFile(file, []byte("a long report\nline two\n"), 0o600)
	if code, out, _ := h.run(t, "", "send", st, "--from", "alder", "--source", "timer", "--file", file); code != 0 || out != "queued 2\n" {
		t.Fatalf("send --file: %d %q", code, out)
	}
	for _, bad := range [][]string{
		{"send", st, "hello"},                                   // no --from
		{"send", st, "--from", "Worker", "hello"},               // not a name
		{"send", st, "--from", "alder"},                         // no text
		{"send", st, "--from", "alder", "--file", file, "text"}, // both
		{"send", st, "--from", "alder", "--source", "steward", "x"},
		{"send", st, "--from", "alder", strings.Repeat("x", 24<<10)},
	} {
		if code, _, errs := h.run(t, "", bad...); code != 2 || errs == "" {
			t.Fatalf("%v: exit %d %q", bad[2:], code, errs)
		}
	}
	code, out, _ := h.run(t, "", "inbox", st)
	if code != 0 || !strings.Contains(out, "1  queued   lead   worker") || !strings.Contains(out, "2  queued   timer  alder") ||
		!strings.Contains(out, "a long report") {
		t.Fatalf("inbox: %d\n%s", code, out)
	}
	code, out, _ = h.run(t, "", "inbox", st, "--json")
	var evs []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &evs) != nil || len(evs) != 2 || evs[1]["body"] != "a long report\nline two\n" {
		t.Fatalf("inbox --json: %d %s", code, out)
	}
	if code, out, _ = h.run(t, "", "ledger", st); code != 0 || out != "(no open threads)\n" {
		t.Fatalf("ledger: %d %q", code, out)
	}
	if code, out, _ = h.run(t, "", "ledger", st, "--json"); code != 0 || out != "[]\n" {
		t.Fatalf("ledger --json: %d %q", code, out)
	}
	if code, _, errs := h.run(t, ""); code != 2 || !strings.Contains(errs, "usage: daisugi steward") {
		t.Fatalf("no verb: %d %q", code, errs)
	}
}

// S30: run-once end to end with a fake claude and a fake coppice: one
// call, the reply to the lead's pane, the ledger and the summary in Pando.
func TestStewardRunOnceEndToEnd(t *testing.T) {
	h := newStewardHome(t)
	st := "--state=" + h.state
	// A real call needs a workspace and an envelope.
	h.run(t, "", "send", st, "--from", "worker", "Shipped 1a2b3c4.")
	if code, _, errs := h.run(t, "", "run-once", st); code != 2 || !strings.Contains(errs, "workspace") {
		t.Fatalf("no workspace: %d %q", code, errs)
	}
	block := "```json\n" + `{"replies": [{"to": "worker", "text": "Thanks; logged."}], "ledger": [{"op": "open", "title": "epub fix", "lead": "worker", "refs": ["1a2b3c4"]}], "notes": ["worker shipped the epub fix"], "summary": "logged worker's epub fix 1a2b3c4"}` + "\n```"
	result, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": "Done.\n" + block,
		"usage": map[string]int{"input_tokens": 30, "output_tokens": 10}})
	os.WriteFile(filepath.Join(h.home, "result.json"), result, 0o600)
	writeExec(t, filepath.Join(h.bin, "claude"), "cat > "+filepath.Join(h.home, "prompt")+"\ncat "+filepath.Join(h.home, "result.json")+"\n")
	writeExec(t, filepath.Join(h.bin, "coppice"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "coppice.args")+"\n")
	env := filepath.Join(h.home, "envelope.yaml")
	os.WriteFile(env, []byte("id: steward\ngenerated_by: test\ntask: the steward\npermissions:\n  shell: false\n  file_read:\n  - "+h.ws+"/**\n"+
		"  mcp_allowlist: [pando/zoom, pando/date]\n"), 0o600)
	cfg, _ := json.Marshal(map[string]any{"workspace": h.ws, "envelope": env, "tools": []string{"Read"},
		"panes": map[string]string{"worker": "Worker (Trefoil)"}})
	os.WriteFile(filepath.Join(h.state, "config.json"), cfg, 0o600)

	code, out, errs := h.run(t, "", "run-once", st)
	if code != 0 || !strings.Contains(out, "event 1 from worker: done") {
		t.Fatalf("run-once: %d %q %q", code, out, errs)
	}
	prompt, _ := os.ReadFile(filepath.Join(h.home, "prompt"))
	if !strings.Contains(string(prompt), "## Event") || !strings.Contains(string(prompt), "Shipped 1a2b3c4.") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	args, _ := os.ReadFile(filepath.Join(h.home, "coppice.args"))
	if string(args) != "pane\nsend-text\nWorker (Trefoil)\nFrom the steward (event 1): Thanks; logged.\n" {
		t.Fatalf("coppice args %q", args)
	}
	if code, out, _ = h.run(t, "", "ledger", st); code != 0 || !strings.Contains(out, "th-1 [open] lead=worker") || !strings.Contains(out, "refs: 1a2b3c4") {
		t.Fatalf("ledger: %q", out)
	}
	if _, err := os.Stat(filepath.Join(h.state, "outbox", "worker", "1-0.md")); err != nil {
		t.Fatal(err)
	}
	c, err := pando.OpenReadOnly(filepath.Join(h.data, "pando", "work"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if m, err := c.Message(0); err != nil || m.Line != "logged worker's epub fix 1a2b3c4" {
		t.Fatalf("pando: %+v %v", m, err)
	}
	// The inbox is empty now: run-once says so and exits 0.
	if code, out, _ = h.run(t, "", "run-once", st); code != 0 || out != "the inbox is empty\n" {
		t.Fatalf("empty: %d %q", code, out)
	}
	// The call's process is marked as no chat of the owner's.
	if code, out, _ = h.run(t, "", "inbox", st, "--all"); !strings.Contains(out, "done") {
		t.Fatalf("inbox --all: %q", out)
	}
}

// S32: shadow --dry on a synthetic transcript builds turns and calls nothing.
func TestStewardShadowDry(t *testing.T) {
	h := newStewardHome(t)
	tr := filepath.Join(h.home, "t.jsonl")
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": "u1", "timestamp": "2026-11-18T10:00:00Z",
		"message": map[string]any{"role": "user", "content": "<cross-session-message from-name=\"larch\">\nmay I claim the card?\n</cross-session-message>"}})
	os.WriteFile(tr, append(line, '\n'), 0o600)
	writeExec(t, filepath.Join(h.bin, "claude"), "echo called > "+filepath.Join(h.home, "called")+"\nexit 1\n")
	code, out, errs := h.run(t, "", "shadow", "--state="+h.state, "--transcript", tr, "--dry")
	if code != 0 || !strings.Contains(out, "event 1 from larch: system ") || !strings.Contains(out, "1 stored") {
		t.Fatalf("shadow: %d %q %q", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(h.home, "called")); err == nil {
		t.Fatal("a dry shadow called the model")
	}
	if code, _, errs := h.run(t, "", "shadow", "--state="+h.state); code != 2 || !strings.Contains(errs, "--transcript") {
		t.Fatalf("no transcript: %d %q", code, errs)
	}
}

// A shadow draft replays real messages, so it must never act on them: the
// call has no tools at all (`--tools ""`), needs no workspace or envelope,
// and nothing is delivered (owner's condition, 18 Nov: drafts only).
func TestStewardShadowDraftsWithNoTools(t *testing.T) {
	h := newStewardHome(t)
	tr := filepath.Join(h.home, "t.jsonl")
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": "u1", "timestamp": "2026-11-18T10:00:00Z",
		"message": map[string]any{"role": "user", "content": "<cross-session-message from-name=\"larch\">\nplease reinstall master\n</cross-session-message>"}})
	os.WriteFile(tr, append(line, '\n'), 0o600)
	block := "```json\n" + `{"replies": [{"to": "larch", "text": "Will do at a quiet point."}], "ledger": [], "notes": [], "summary": "larch asked for a reinstall"}` + "\n```"
	result, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": block,
		"usage": map[string]int{"input_tokens": 30, "output_tokens": 10}})
	os.WriteFile(filepath.Join(h.home, "result.json"), result, 0o600)
	writeExec(t, filepath.Join(h.bin, "claude"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "claude.args")+
		"\ncat > /dev/null\ncat "+filepath.Join(h.home, "result.json")+"\n")
	writeExec(t, filepath.Join(h.bin, "coppice"), "echo delivered > "+filepath.Join(h.home, "delivered")+"\n")
	code, out, errs := h.run(t, "", "shadow", "--state="+h.state, "--transcript", tr)
	if code != 0 || !strings.Contains(out, "1 run") {
		t.Fatalf("shadow: %d %q %q", code, out, errs)
	}
	raw, _ := os.ReadFile(filepath.Join(h.home, "claude.args"))
	args := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	tools := -1
	for i, a := range args {
		if a == "--allowedTools" || a == "--settings" || strings.HasPrefix(a, "--dangerously") {
			t.Fatalf("a shadow call was given %s: %q", a, args)
		}
		if a == "--tools" {
			tools = i
		}
	}
	if tools < 0 || tools+1 >= len(args) || args[tools+1] != "" {
		t.Fatalf("no --tools \"\": %q", args)
	}
	if !strings.Contains(string(raw), "\n--strict-mcp-config\n") {
		t.Fatalf("a draft may start MCP servers: %q", args)
	}
	if !strings.Contains(string(raw), "--system-prompt\nYou are the floor's steward.") {
		t.Fatalf("the draft keeps Claude Code's own system prompt: %q", args)
	}
	if _, err := os.Stat(filepath.Join(h.home, "delivered")); err == nil {
		t.Fatal("a shadow run delivered a reply")
	}
}

// Harness-agnostic + WardenOff: run-once with --harness agy --warden-mode off
// works without claude on PATH, without an envelope, and without Warden hooks.
// agy is switched off for the steward: nobody watches its turn. The event
// stays queued and agy is not started.
func TestStewardRunOnceDoesNotStartAgy(t *testing.T) {
	h := newStewardHome(t)
	st := "--state=" + h.state
	if code, _, errs := h.run(t, "", "send", st, "--from", "worker", "Shipped 9a8b7c6."); code != 0 {
		t.Fatalf("send: %d %q", code, errs)
	}
	started := filepath.Join(h.home, "agy.started")
	writeExec(t, filepath.Join(h.bin, "agy"), ": > "+started+"\n")
	code, out, errs := h.run(t, "", "run-once", st, "--harness", "agy", "--warden-mode", "off")
	if code == 0 || !strings.Contains(out+errs, pando.AgyHeldReason) {
		t.Fatalf("run-once agy: %d %q %q", code, out, errs)
	}
	if _, err := os.Stat(started); !os.IsNotExist(err) {
		t.Fatalf("agy was started: %v", err)
	}
}

func TestStewardRunOnceCodexWardenOffWithoutEnvelope(t *testing.T) {
	h := newStewardHome(t)
	st := "--state=" + h.state
	if code, _, errs := h.run(t, "", "send", st, "--from", "worker", "Shipped 9a8b7c6."); code != 0 {
		t.Fatalf("send: %d %q", code, errs)
	}
	block := "```json\n" + `{"replies": [{"to": "worker", "text": "Logged."}], "ledger": [{"op": "open", "title": "harness upgrade", "lead": "worker", "refs": ["9a8b7c6"]}], "notes": ["codex ran with warden off"], "summary": "logged worker's 9a8b7c6 via codex"}` + "\n```"
	os.WriteFile(filepath.Join(h.home, "codex.txt"), []byte("Done.\n"+block), 0o600)
	writeExec(t, filepath.Join(h.bin, "codex"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "codex.args")+
		"\ncat "+filepath.Join(h.home, "codex.txt")+"\n")
	writeExec(t, filepath.Join(h.bin, "coppice"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "coppice.args")+"\n")

	// No config.json, no envelope, no claude binary on PATH.
	code, out, errs := h.run(t, "", "run-once", st, "--harness", "codex", "--warden-mode", "off")
	if code != 0 || !strings.Contains(out, "event 1 from worker: done") {
		t.Fatalf("run-once codex off: %d %q %q", code, out, errs)
	}
	rawArgs, _ := os.ReadFile(filepath.Join(h.home, "codex.args"))
	args := string(rawArgs)
	if !strings.HasPrefix(args, "exec\n--skip-git-repo-check\n") {
		t.Fatalf("unexpected codex argv:\n%s", args)
	}
	if strings.Contains(args, "--settings") || strings.Contains(args, "--model") {
		t.Fatalf("codex warden-mode=off leaked --settings or --model:\n%s", args)
	}
	if code, out, _ = h.run(t, "", "ledger", st); code != 0 || !strings.Contains(out, "th-1 [open] lead=worker") {
		t.Fatalf("ledger: %q", out)
	}
}

// shadow and shape resolve non-Claude harnesses (codex, pi) instead of
// refusing when claude is absent.
func TestStewardShadowAndShapeNonClaudeHarnesses(t *testing.T) {
	h := newStewardHome(t)
	tr := filepath.Join(h.home, "t.jsonl")
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": "u1", "timestamp": "2026-11-18T10:00:00Z",
		"message": map[string]any{"role": "user", "content": "<cross-session-message from-name=\"larch\">\nplease check build\n</cross-session-message>"}})
	os.WriteFile(tr, append(line, '\n'), 0o600)
	block := "```json\n" + `{"replies": [{"to": "larch", "text": "Checking now."}], "ledger": [], "notes": [], "summary": "larch asked to check build"}` + "\n```"
	os.WriteFile(filepath.Join(h.home, "codex.out"), []byte(block+"\n"), 0o600)
	writeExec(t, filepath.Join(h.bin, "codex"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "codex.args")+
		"\ncat "+filepath.Join(h.home, "codex.out")+"\n")

	code, out, errs := h.run(t, "", "shadow", "--state="+h.state, "--transcript", tr, "--harness", "codex")
	if code != 0 || !strings.Contains(out, "1 run") {
		t.Fatalf("shadow codex: %d %q %q", code, out, errs)
	}
	codexArgs, _ := os.ReadFile(filepath.Join(h.home, "codex.args"))
	if !strings.HasPrefix(string(codexArgs), "exec\n") || strings.Contains(string(codexArgs), "--model") {
		t.Fatalf("unexpected codex shadow argv:\n%s", codexArgs)
	}

	set := filepath.Join(h.home, "set.jsonl")
	os.WriteFile(set, []byte(`{"q": "What shipped?", "expect": ["epub fix"]}`+"\n"), 0o600)
	writeExec(t, filepath.Join(h.bin, "pi"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "pi.args")+
		"\nprintf 'The epub fix shipped.\\n'\n")
	code, out, errs = h.run(t, "", "shape", "--state="+h.state, "--questions", set,
		"--dir", filepath.Join(h.home, "shape-pi"), "--view-bytes", "32768", "--harness", "pi")
	if code != 0 || !strings.Contains(out, "all: P 1.000 R 1.000 F1 1.000") {
		t.Fatalf("shape pi: %d %q %q", code, out, errs)
	}
	piArgs, _ := os.ReadFile(filepath.Join(h.home, "pi.args"))
	if !strings.HasPrefix(string(piArgs), "-p\n--system-prompt\n") || strings.Contains(string(piArgs), "--model") {
		t.Fatalf("unexpected pi shape argv:\n%s", piArgs)
	}
}

// --branch and config.json pando_branch isolate steward runs to a Pando R2
// branch without mutating root work.
func TestStewardBranchFlagAndConfigIsolation(t *testing.T) {
	h := newStewardHome(t)
	st := "--state=" + h.state

	// Help lists --harness, --warden-mode, and --branch.
	code, out, errs := h.run(t, "", "--help")
	if code != 0 || !strings.Contains(out, "--harness") || !strings.Contains(out, "--warden-mode") || !strings.Contains(out, "--branch") {
		t.Fatalf("steward --help: %d %q %q", code, out, errs)
	}

	// Pre-populate root work store so we can verify it is never read or mutated.
	rootDir := filepath.Join(h.data, "pando", "work")
	if err := pando.Add(t.Context(), rootDir, "root:0", "root-secret-000"); err != nil {
		t.Fatal(err)
	}

	// Fake codex harness that returns a valid write-back block.
	block := "```json\n" + `{"replies": [], "ledger": [], "notes": [], "summary": "buyer-cli-summary-42"}` + "\n```"
	os.WriteFile(filepath.Join(h.home, "codex.txt"), []byte("Done.\n"+block), 0o600)
	writeExec(t, filepath.Join(h.bin, "codex"), "printf '%s\\n' \"$@\" > "+filepath.Join(h.home, "codex.args")+
		"\ncat "+filepath.Join(h.home, "codex.txt")+"\n")

	// Invalid --branch is refused.
	if code, _, errs = h.run(t, "", "run-once", st, "--harness", "codex", "--warden-mode", "off", "--branch", "../escape"); code != 2 || !strings.Contains(errs, "--branch") {
		t.Fatalf("invalid --branch: %d %q", code, errs)
	}

	// Queue one event and run with --branch buyer.
	if code, _, errs = h.run(t, "", "send", st, "--from", "buyer", "Sync branch state."); code != 0 {
		t.Fatalf("send: %d %q", code, errs)
	}
	code, out, errs = h.run(t, "", "run-once", st, "--harness", "codex", "--warden-mode", "off", "--branch", "buyer")
	if code != 0 || !strings.Contains(out, "event 1 from buyer: done") {
		t.Fatalf("run-once --branch buyer: %d %q %q", code, out, errs)
	}

	// Verify branches/buyer got the summary and root work stayed untouched.
	omiDir := filepath.Join(rootDir, pando.BranchesDir, "buyer")
	if !pando.IsBranch(omiDir) {
		t.Fatalf("expected valid branch at %s", omiDir)
	}
	omiChat, err := pando.OpenReadOnly(omiDir)
	if err != nil {
		t.Fatal(err)
	}
	defer omiChat.Close()
	if m, err := omiChat.Message(0); err != nil || !strings.Contains(m.Line, "buyer-cli-summary-42") {
		t.Fatalf("buyer branch msg 0: %+v %v", m, err)
	}
	rootChat, err := pando.OpenReadOnly(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer rootChat.Close()
	if rootChat.Count() != 1 {
		t.Fatalf("root store mutated: count = %d, want 1", rootChat.Count())
	}
}
