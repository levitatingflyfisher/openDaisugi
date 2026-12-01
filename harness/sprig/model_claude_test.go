package sprig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// claudeEnvelope builds a fixture matching what a real `claude -p
// --output-format json` run prints on stdout: type "result", the turn's
// text in result, and Claude Code's own usage accounting. Confirmed live
// against Claude Code v2.1.283: the non-streaming json envelope carries a
// top-level "type" field, the same field name the "result" line of
// --output-format stream-json carries.
func claudeEnvelope(t *testing.T, result string, isError bool, usage map[string]int) string {
	t.Helper()
	env := map[string]any{
		"type": "result", "subtype": "success", "is_error": isError,
		"result": result, "session_id": "fake-session",
	}
	if usage != nil {
		u := map[string]any{}
		for k, v := range usage {
			u[k] = v
		}
		env["usage"] = u
	}
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseResponseExtractsAToolCall(t *testing.T) {
	text := "I'll list the files.\n```sprig-tool\n{\"tool\":\"bash\",\"input\":{\"cmd\":\"ls\"}}\n```\n"
	msg := parseResponse(text)
	if len(msg.Calls) != 1 {
		t.Fatalf("want 1 tool call, got %d", len(msg.Calls))
	}
	if msg.Calls[0].Name != "bash" || msg.Calls[0].Input["cmd"] != "ls" {
		t.Fatalf("bad call: %+v", msg.Calls[0])
	}
}

func TestParseResponsePlainTextIsFinal(t *testing.T) {
	msg := parseResponse("The file contains three functions.")
	if len(msg.Calls) != 0 {
		t.Fatal("plain text must not be parsed as a tool call")
	}
	if msg.Text != "The file contains three functions." {
		t.Fatalf("got %q", msg.Text)
	}
}

func TestParseResponseMalformedBlockDegradesToText(t *testing.T) {
	// A broken tool block must NOT crash the loop — treat it as a final answer so
	// the run ends cleanly rather than panicking on the model's mistake.
	msg := parseResponse("```sprig-tool\n{not valid json\n```")
	if len(msg.Calls) != 0 {
		t.Fatal("a malformed block must not yield a phantom call")
	}
	if msg.Text == "" {
		t.Fatal("a malformed block should fall back to the raw text")
	}
}

func TestFormatPromptCarriesTaskToolsAndProtocol(t *testing.T) {
	p := formatPrompt([]Message{{Role: "user", Text: "count the TODOs"}})
	for _, want := range []string{"count the TODOs", "read", "write", "edit", "bash", "sprig-tool"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q", want)
		}
	}
}

func TestClaudeCodeModelNextUsesTheInjectedRunner(t *testing.T) {
	// Prove Next() drives the whole path (format, run, parse, unwrap the
	// json envelope) with a FAKE runner, so no live `claude -p` call (and no
	// quota) is needed to test it.
	raw := claudeEnvelope(t, "```sprig-tool\n{\"tool\":\"read\",\"input\":{\"path\":\"x.go\"}}\n```", false, nil)
	m := &ClaudeCodeModel{run: func(string) (string, error) { return raw, nil }}
	msg, err := m.Next([]Message{{Role: "user", Text: "read x.go"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Calls) != 1 || msg.Calls[0].Name != "read" {
		t.Fatalf("Next did not parse the tool call: %+v", msg)
	}
}

func TestClaudeCodeModelNextParsesUsageFromTheCLIEnvelope(t *testing.T) {
	// This backend used to leave Usage at zero because `claude -p`'s
	// plain-text default carries no token counts. sprig now asks for
	// --output-format json (see claudeArgs), so Usage must come from the
	// envelope's own usage object. Each bucket gets a distinct number, so a
	// swap of cache_read and cache_creation would fail this.
	raw := claudeEnvelope(t, "final answer", false, map[string]int{
		"input_tokens": 11, "cache_read_input_tokens": 22,
		"cache_creation_input_tokens": 33, "output_tokens": 44,
	})
	m := &ClaudeCodeModel{Model: "haiku", run: func(string) (string, error) { return raw, nil }}
	msg, err := m.Next([]Message{{Role: "user", Text: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Model != "haiku" {
		t.Fatalf("want the configured model name, got %q", msg.Model)
	}
	want := Usage{Fresh: 11, CacheRead: 22, CacheWrite: 33, Out: 44}
	if msg.Usage != want {
		t.Fatalf("usage %+v, want %+v", msg.Usage, want)
	}
	if msg.Text != "final answer" {
		t.Fatalf("got text %q", msg.Text)
	}
}

func TestClaudeCodeModelNextFailsOnIsError(t *testing.T) {
	// is_error can be true on an exit-0 reply (max turns, a refused turn in
	// the CLI itself). That must surface as an error, never as a final
	// answer parseResponse would happily accept.
	raw := claudeEnvelope(t, "hit max turns", true, nil)
	m := &ClaudeCodeModel{run: func(string) (string, error) { return raw, nil }}
	if _, err := m.Next([]Message{{Role: "user", Text: "x"}}); err == nil {
		t.Fatal("want an error when the CLI envelope reports is_error")
	}
}

func TestClaudeCodeModelNextFailsOnUnreadableOutput(t *testing.T) {
	// A stripping proxy, an old CLI still on plain-text, or a broken binary
	// could all hand Next() something that is not the json envelope it asked
	// for. That must fail loudly, not silently degrade to a half-parsed
	// answer with lost usage.
	m := &ClaudeCodeModel{run: func(string) (string, error) { return "not json at all", nil }}
	if _, err := m.Next([]Message{{Role: "user", Text: "x"}}); err == nil {
		t.Fatal("want an error on output that is not the json envelope")
	}
}

func TestClaudeCodeModelNextFailsOnValidJSONWithNoTypeField(t *testing.T) {
	// Valid JSON that is still not the envelope: no top-level "type". This is
	// exactly the shape src/opendaisugi/claude_code_llm.py's own test
	// fixtures use, since that Python reader never checks "type" (it only
	// reads is_error/result/usage). sprig's own check is stricter, on
	// purpose: without it, this line would decode to empty text and zero
	// usage with no error at all.
	raw := `{"result":"x","is_error":false,"usage":{"input_tokens":1}}`
	m := &ClaudeCodeModel{run: func(string) (string, error) { return raw, nil }}
	if _, err := m.Next([]Message{{Role: "user", Text: "x"}}); err == nil {
		t.Fatal("want an error on json with no top-level type field")
	}
}

func TestAgentRunsEndToEndWithClaudeCodeModelFake(t *testing.T) {
	// The FULL harness, end to end, with a fake claude-code backend: it calls a
	// tool (checked) then finishes. Proves sprig is functional; only the live model
	// substitution is quota-checked.
	step := 0
	m := &ClaudeCodeModel{run: func(string) (string, error) {
		step++
		if step == 1 {
			return claudeEnvelope(t, "```sprig-tool\n{\"tool\":\"bash\",\"input\":{\"cmd\":\"echo hi\"}}\n```", false, nil), nil
		}
		return claudeEnvelope(t, "done — it printed hi", false, nil), nil
	}}
	agent := &Agent{Model: m, Exec: NewExecutor(DefaultTools(), AllowAll{}), MaxTurns: 5}
	out, err := agent.Run("say hi via bash")
	if err != nil {
		t.Fatal(err)
	}
	if out != "done — it printed hi" {
		t.Fatalf("got %q", out)
	}
}

func TestClaudeArgsRequestsJSONOutputAndBindsModelSafely(t *testing.T) {
	args := claudeArgs("claude", "haiku", false, "", nil)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--output-format json") {
		t.Fatalf("want --output-format json in argv, got %v", args)
	}
	if !strings.Contains(joined, "--model=haiku") {
		t.Fatalf("want --model=haiku (bound form, never a separate token), got %v", args)
	}
	// A call that persists a session shows up in the owner's old chats.
	if !strings.Contains(joined, "--no-session-persistence") {
		t.Fatalf("want --no-session-persistence in argv, got %v", args)
	}
	for _, a := range args {
		if a == "haiku" {
			t.Fatalf("model must never appear as a bare argv element: %v", args)
		}
	}
	// sprig's tools ride in the prompt as text, and sprig runs them in the
	// worker's folder. Claude's own built-in tools must be off, or the
	// model reaches for Bash and Read in its neutral cwd, is refused
	// ("you haven't granted it yet"), and reports a sandbox it never had
	// (the Trefoil workers of 2026-11-06).
	if !strings.Contains(joined, "--tools  ") && !hasPair(args, "--tools", "") {
		t.Fatalf("want --tools '' so the built-ins are off, got %v", args)
	}
}

func hasPair(args []string, a, b string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == a && args[i+1] == b {
			return true
		}
	}
	return false
}

func TestAgentReportsRealUsageIntoTheSessionTree(t *testing.T) {
	// End to end: a claude-code backend with a fake run, wired to a REAL
	// SessionWriter, must land non-zero usage in the actual tree file, not
	// just in the in-memory Message, under the exact camelCase keys
	// coppice's sprigAssistant reads.
	raw := claudeEnvelope(t, "done", false, map[string]int{
		"input_tokens": 11, "cache_read_input_tokens": 22,
		"cache_creation_input_tokens": 33, "output_tokens": 44,
	})
	m := &ClaudeCodeModel{Model: "haiku", run: func(string) (string, error) { return raw, nil }}
	dir := t.TempDir()
	w, err := NewSessionWriter(dir, "s1", "/w")
	if err != nil {
		t.Fatal(err)
	}
	agent := &Agent{Model: m, Exec: NewExecutor(DefaultTools(), AllowAll{}), MaxTurns: 5, SessionObserver: w}
	if _, err := agent.Run("say hi"); err != nil {
		t.Fatal(err)
	}

	entries, err := ReadEntries(w.Path())
	if err != nil {
		t.Fatal(err)
	}
	var usage map[string]any
	for _, e := range entries {
		if e.Type == "assistant" {
			usage, _ = e.Data["usage"].(map[string]any)
		}
	}
	if usage == nil {
		t.Fatal("no assistant entry with usage in the tree")
	}
	want := map[string]float64{"fresh": 11, "cacheRead": 22, "cacheWrite": 33, "out": 44}
	for k, v := range want {
		if usage[k] != v {
			t.Fatalf("usage[%q] = %v, want %v (full usage: %v)", k, usage[k], v, usage)
		}
	}
}

// --- forgiving parser: real models drift off the exact ```sprig-tool fence ---

func TestParseResponseAcceptsAJSONFence(t *testing.T) {
	// Models very often reach for a generic ```json block instead of our tag.
	msg := parseResponse("Sure.\n```json\n{\"tool\":\"read\",\"input\":{\"path\":\"x.go\"}}\n```")
	if len(msg.Calls) != 1 || msg.Calls[0].Name != "read" {
		t.Fatalf("a ```json fenced call must be honored, got %+v", msg)
	}
}

func TestParseResponseAcceptsAToolFence(t *testing.T) {
	msg := parseResponse("```tool\n{\"tool\":\"bash\",\"input\":{\"cmd\":\"ls\"}}\n```")
	if len(msg.Calls) != 1 || msg.Calls[0].Name != "bash" {
		t.Fatalf("a ```tool fenced call must be honored, got %+v", msg)
	}
}

func TestParseResponseAcceptsBareJSONWithKnownTool(t *testing.T) {
	// No fence at all — the whole reply is the call object. Common with terse models.
	msg := parseResponse("{\"tool\":\"edit\",\"input\":{\"path\":\"a\",\"old\":\"x\",\"new\":\"y\"}}")
	if len(msg.Calls) != 1 || msg.Calls[0].Name != "edit" {
		t.Fatalf("a bare known-tool JSON reply must be honored, got %+v", msg)
	}
}

func TestParseResponseBareJSONUnknownToolIsFinalText(t *testing.T) {
	// Guard against the forgiving path over-triggering: a bare object naming a
	// tool sprig does NOT have is NOT a call — it stays a final answer.
	msg := parseResponse("{\"tool\":\"deploy\",\"input\":{}}")
	if len(msg.Calls) != 0 {
		t.Fatalf("an unknown-tool object must not become a phantom call, got %+v", msg.Calls)
	}
}

func TestParseResponseAcceptsMCPToolOnlyWhenActiveOrExplicitFence(t *testing.T) {
	// An explicit ```sprig-tool block parses any MCP tool name.
	explicit := parseResponse("```sprig-tool\n{\"tool\":\"mcp__pando__recall\",\"input\":{\"query\":\"ADR-0023\"}}\n```")
	if len(explicit.Calls) != 1 || explicit.Calls[0].Name != "mcp__pando__recall" {
		t.Fatalf("want mcp__pando__recall from sprig-tool fence, got %+v", explicit)
	}
	// A ```json fence accepts an MCP tool only when it is offered in Extra.
	jsonBlock := "```json\n{\"tool\":\"mcp__pando__recall\",\"input\":{\"query\":\"ADR-0023\"}}\n```"
	if msg := parseResponse(jsonBlock); len(msg.Calls) != 0 {
		t.Fatalf("unoffered mcp tool in json fence must stay text, got %+v", msg)
	}
	offered := parseResponseFor(jsonBlock, nil, true, []MCPToolDef{{Name: "mcp__pando__recall"}})
	if len(offered.Calls) != 1 || offered.Calls[0].Name != "mcp__pando__recall" {
		t.Fatalf("want offered mcp__pando__recall from json fence, got %+v", offered)
	}
	// With --tools none and no extra tools, bare JSON built-ins are NOT parsed as calls.
	if msg := parseResponseFor(`{"tool":"bash","input":{"cmd":"ls"}}`, nil, true, nil); len(msg.Calls) != 0 {
		t.Fatalf("no-tools bare json must not parse as tool call, got %+v", msg)
	}
}

func TestClaudeCodeModelHonorsTimeoutEnv(t *testing.T) {
	dir := t.TempDir()
	bin := dir + "/claude"
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPRIG_CLAUDE_TIMEOUT_S", "1")
	m := NewClaudeCodeModel()
	m.Binary = bin
	if _, err := m.callClaude("hi"); err == nil {
		t.Fatal("want timeout error when SPRIG_CLAUDE_TIMEOUT_S=1")
	}
}

func TestFormatPromptIncludesAWorkedExample(t *testing.T) {
	// The live failure was the model answering in prose instead of calling a tool.
	// A concrete worked example is the forcing prompt that fixed it — make it permanent.
	p := formatPrompt([]Message{{Role: "user", Text: "count the TODOs"}})
	if !strings.Contains(p, "Example") {
		t.Fatal("prompt must carry a worked example of a call and a finish")
	}
}

func TestClaudeCodeNonTTYOpenParentStdinReturnsPromptly(t *testing.T) {
	dir := t.TempDir()
	stdinCopy := filepath.Join(dir, "stdin.txt")
	script := "#!/bin/sh\n" +
		"cat > " + stdinCopy + "\n" +
		`printf '%s\n' '{"type":"result","result":"headless-ok","usage":{"input_tokens":3,"output_tokens":2}}'` + "\n"
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	// Keep the write end of parent stdin open for the entire run (non-TTY pipe
	// with no EOF) to ensure neither sprig nor its child claude stalls.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	done := make(chan int, 1)
	var out, errb bytes.Buffer
	start := time.Now()
	go func() {
		cli := &CLI{Version: "test", NewModel: DefaultNewModel}
		done <- cli.Run([]string{"-wire", "claude-code", "-warden=false", "-tools", "none", "-pando-store", "none", "-json", "ping"}, pr, &out, &errb)
	}()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit=%d out=%q err=%q", code, out.String(), errb.String())
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("non-TTY invocation took too long: %s", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sprig -wire claude-code stalled with an open non-TTY parent stdin pipe")
	}

	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("invalid json %q: %v", out.String(), err)
	}
	if doc["answer"] != "headless-ok" {
		t.Fatalf("answer = %v, want headless-ok", doc["answer"])
	}
	gotStdin, err := os.ReadFile(stdinCopy)
	if err != nil || !strings.Contains(string(gotStdin), "ping") {
		t.Fatalf("child claude did not receive prompt on finite stdin: err=%v len=%d", err, len(gotStdin))
	}

	// Large prompt (>128KB, well past Linux's 64KB pipe buffer) must also
	// complete cleanly without pipe backpressure stalls.
	m := NewClaudeCodeModel()
	m.Binary = bin
	m.Timeout = 5 * time.Second
	bigPrompt := strings.Repeat("x", 160*1024)
	if _, err := m.callClaude(bigPrompt); err != nil {
		t.Fatalf("callClaude on 160KB prompt failed: %v", err)
	}
	gotBig, err := os.ReadFile(stdinCopy)
	if err != nil || len(gotBig) != len(bigPrompt) {
		t.Fatalf("child received %d bytes, want %d (err=%v)", len(gotBig), len(bigPrompt), err)
	}
}

func TestClaudeCodeXMLInvokeRecoveryAndBuiltInGuard(t *testing.T) {
	// claudeArgs must disable built-in tools even when --mcp-config is passed.
	mcpArgs := claudeArgs("claude", "claude-haiku-5-5", false, `{"mcpServers":{"s":{"command":"x"}}}`, []string{"s"})
	if !hasPair(mcpArgs, "--tools", "") {
		t.Fatalf("claudeArgs with mcpConfig missing --tools '': %v", mcpArgs)
	}

	// ClaudeCodeModel.Next includes claudeBuiltInGuard when tools are offered.
	var sentPrompt string
	tmpFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(tmpFile, []byte("TOKEN-7741\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	step := 0
	m := &ClaudeCodeModel{
		Model: "claude-haiku-5-5",
		Tools: []string{"read"},
		run: func(prompt string) (string, error) {
			step++
			if step == 1 {
				sentPrompt = prompt
				// Simulate Haiku 5.5 emitting raw <invoke:Read> XML instead of sprig-tool fence.
				return claudeEnvelope(t, `<invoke:Read><parameter name="file_path">`+tmpFile+`</parameter></invoke:Read>`, false, nil), nil
			}
			if !strings.Contains(prompt, "TOKEN-7741") {
				t.Errorf("second turn did not receive ReadTool result; prompt=%q", prompt)
			}
			return claudeEnvelope(t, "The token is TOKEN-7741.", false, nil), nil
		},
	}
	agent := &Agent{Model: m, Exec: NewExecutor(ToolsFor([]string{"read"}), AllowAll{}), MaxTurns: 4}
	ans, err := agent.Run("read secret.txt")
	if err != nil {
		t.Fatalf("agent.Run failed: %v", err)
	}
	if ans != "The token is TOKEN-7741." {
		t.Fatalf("ans = %q", ans)
	}
	if !strings.Contains(sentPrompt, claudeBuiltInGuard) {
		t.Fatalf("prompt missing claudeBuiltInGuard: %q", sentPrompt)
	}

	// Attribute-style <invoke name="Bash"> and <invoke:Edit> also map parameters cleanly.
	bashMsg := parseResponseFor(`<invoke name="Bash"><parameter name="command">echo ok</parameter></invoke>`, []string{"bash"}, false, nil)
	if len(bashMsg.Calls) != 1 || bashMsg.Calls[0].Name != "bash" || bashMsg.Calls[0].Input["cmd"] != "echo ok" {
		t.Fatalf("bash XML parse failed: %+v", bashMsg)
	}
	editMsg := parseResponseFor(`<invoke:Edit><parameter name="file_path">a.go</parameter><parameter name="old_string">old</parameter><parameter name="new_string">new</parameter></invoke:Edit>`, []string{"edit"}, false, nil)
	if len(editMsg.Calls) != 1 || editMsg.Calls[0].Name != "edit" || editMsg.Calls[0].Input["path"] != "a.go" || editMsg.Calls[0].Input["old"] != "old" || editMsg.Calls[0].Input["new"] != "new" {
		t.Fatalf("edit XML parse failed: %+v", editMsg)
	}

	// Respects tool wall, noTools, and ignores XML quoted inside markdown code fences.
	if blocked := parseResponseFor(`<invoke:Bash><parameter name="command">id</parameter></invoke:Bash>`, []string{"read"}, false, nil); len(blocked.Calls) != 0 {
		t.Fatalf("disallowed tool XML must not parse as call: %+v", blocked)
	}
	if noTool := parseResponseFor(`<invoke:Read><parameter name="file_path">a.go</parameter></invoke:Read>`, nil, true, nil); len(noTool.Calls) != 0 {
		t.Fatalf("noTools run must not parse XML call: %+v", noTool)
	}
	if quoted := parseResponseFor("Example:\n```xml\n<invoke:Read><parameter name=\"file_path\">a.go</parameter></invoke:Read>\n```", []string{"read"}, false, nil); len(quoted.Calls) != 0 {
		t.Fatalf("XML inside markdown code fence must stay plain text: %+v", quoted)
	}

	// Unclosed/malformed <invoke:Read> triggers clarifyNudge instead of returning raw XML.
	nudgeModel := &scriptModel{turns: []Message{
		{Role: "assistant", Text: `<invoke:Read><parameter name="file_path">unclosed`},
		{Role: "assistant", Text: "recovered final answer"},
	}}
	nudgeAgent := &Agent{Model: nudgeModel, Exec: NewExecutor(DefaultTools(), AllowAll{}), MaxTurns: 4}
	out, err := nudgeAgent.Run("check file")
	if err != nil || out != "recovered final answer" {
		t.Fatalf("malformed XML nudge failed: out=%q err=%v", out, err)
	}
	if !containsUserMsg(nudgeAgent.History, clarifyNudge) {
		t.Fatal("malformed <invoke:Read> did not trigger clarifyNudge")
	}
}
