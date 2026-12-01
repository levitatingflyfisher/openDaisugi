package steward

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/supervise"
	"daisugi-verify/internal/wardenroot"
)

// fakeClaude is a `claude` that writes its argv, one word a line, to
// args, its stdin to prompt, and prints a result whose text is answer.
func fakeClaude(t *testing.T, dir, answer string) *llm.Client {
	t.Helper()
	out, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": answer,
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 5, "cache_read_input_tokens": 1000}})
	if err := os.WriteFile(filepath.Join(dir, "out.json"), out, 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\nfor a; do printf '%s\\n' \"$a\"; done > " + filepath.Join(dir, "args") +
		"\ncat > " + filepath.Join(dir, "prompt") + "\ncat " + filepath.Join(dir, "out.json") + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	getenv := func(string) (string, bool) { return "", false }
	return llm.New(llm.Env{Getenv: getenv, Home: dir, LookPath: func(string) (string, error) { return bin, nil }})
}

// S13: the real call is claude -p through the agentic executor, under the
// warden, with the config's model, tools and max turns; its tokens are kept.
func TestAgenticModelMakesOneClaudeCallUnderTheWarden(t *testing.T) {
	dir, ws, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	env, err := wardenroot.Validate(pyjson.NewObject().Set("id", "steward").Set("generated_by", "test").Set("task", "t").
		Set("permissions", pyjson.NewObject().Set("file_read", []any{ws + "/**"}).Set("shell", false)))
	if err != nil {
		t.Fatal(err)
	}
	m := &AgenticModel{Agentic: &supervise.Agentic{Envelope: env, Model: "haiku", Self: "/opt/daisugi", TempDir: tmp,
		Claude: fakeClaude(t, dir, block(okBlock))}, Workspace: ws, Tools: []string{"Read", "Bash"}, MaxTurns: 12,
		Model: "sonnet", TimeoutS: 60}
	ans, err := m.Call(ctx, Call{EventID: 3, Attempt: 1, System: "## Rules\nbe brief\n", Prompt: "the turn"})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Text != block(okBlock) || ans.Usage == nil || *ans.Usage != (Usage{Input: 10, CacheRead: 1000, Output: 5}) ||
		ans.Model != "sonnet" {
		t.Fatalf("answer %+v", ans)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	words := strings.Split(strings.TrimSpace(string(args)), "\n")
	joined := strings.Join(words, " ")
	if words[0] != "-p" || words[1] != "--model=sonnet" || !strings.Contains(joined, "--max-turns 12") ||
		!strings.Contains(joined, "--allowedTools Read") || strings.Contains(joined, "Bash") ||
		!strings.Contains(joined, "warden check --mode enforce") {
		t.Fatalf("argv %q", words)
	}
	// B5: a short system prompt of its own, only the configured tools, no
	// MCP server; and the executor is left as it was found.
	if !strings.Contains(string(args), "--allowedTools\nRead\n--system-prompt\n"+StewardSystem+"\n\n## Rules\nbe brief\n\n--tools\nRead\n--strict-mcp-config\n") ||
		strings.Contains(joined, "--mcp-config") {
		t.Fatalf("argv %q", words)
	}
	if a := m.Agentic; a.SystemPrompt != "" || a.OnlyTools || a.NoMCP {
		t.Fatalf("the executor kept the steward's options: %+v", a)
	}
	if p, _ := os.ReadFile(filepath.Join(dir, "prompt")); string(p) != "the turn" {
		t.Fatalf("prompt %q", p)
	}
	// A refused envelope is a failed call, never an answer.
	m.Tools = []string{"WebFetch"}
	if _, err := m.Call(ctx, Call{EventID: 3, Attempt: 2, Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "no requested tool") {
		t.Fatalf("err %v", err)
	}
}

// S13a: the live call loads one MCP server, Pando's lookup (zoom and
// date), and nothing else; the two tools are allowed by name, and --tools
// still names built-in tools only.
func TestTheLiveCallGetsPandoZoomAndDateOnly(t *testing.T) {
	dir, ws, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	env, err := wardenroot.Validate(pyjson.NewObject().Set("id", "steward").Set("generated_by", "test").Set("task", "t").
		Set("permissions", pyjson.NewObject().Set("file_read", []any{ws + "/**"}).Set("shell", false).
			Set("mcp_allowlist", []any{"pando/zoom", "pando/date"})))
	if err != nil {
		t.Fatal(err)
	}
	cfg := LookupMCPConfig("/opt/daisugi", "work", "/data", "")
	m := &AgenticModel{Agentic: &supervise.Agentic{Envelope: env, Model: "haiku", Self: "/opt/daisugi", TempDir: tmp,
		Claude: fakeClaude(t, dir, block(okBlock))}, Workspace: ws, Tools: []string{"Read"}, MaxTurns: 4,
		Model: "sonnet", TimeoutS: 60, MCPConfig: cfg}
	if _, err := m.Call(ctx, Call{EventID: 1, Attempt: 1, System: "s", Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.Contains(string(args), "--allowedTools\nRead mcp__pando__zoom mcp__pando__date\n") ||
		!strings.Contains(string(args), "--tools\nRead\n--strict-mcp-config\n--mcp-config\n"+cfg+"\n") {
		t.Fatalf("argv:\n%s", args)
	}
	var c struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(cfg), &c); err != nil || len(c.MCPServers) != 1 {
		t.Fatalf("config %s: %v", cfg, err)
	}
	p := c.MCPServers["pando"]
	if p.Command != "/opt/daisugi" || strings.Join(p.Args, " ") != "pando --store work --data-dir /data serve --lookup" ||
		p.Env["DAISUGI_PANDO_SKIP"] != "0" {
		t.Fatalf("server %+v", p)
	}
	// The shape run's server also logs where each call looked.
	var logged struct {
		MCPServers map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal([]byte(LookupMCPConfig("/opt/daisugi", "work", "/data", "/run/zoom.jsonl")), &logged)
	if got := strings.Join(logged.MCPServers["pando"].Args, " "); got != "pando --store work --data-dir /data serve --lookup --zoom-log /run/zoom.jsonl" {
		t.Fatalf("logged server args %q", got)
	}
	if a := m.Agentic; a.MCPConfig != "" || a.MCPTools != nil {
		t.Fatalf("the executor kept the steward's MCP options: %+v", a)
	}
}

// A shape run with recall names --lookup-recall on its server and allows
// the recall tool; without it, nothing changes.
func TestLookupWithRecall(t *testing.T) {
	var c struct {
		MCPServers map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal([]byte(LookupMCPConfigRecall("/opt/daisugi", "work", "/data", "/run/zoom.jsonl", true)), &c)
	if got := strings.Join(c.MCPServers["pando"].Args, " "); got != "pando --store work --data-dir /data serve --lookup --zoom-log /run/zoom.jsonl --lookup-recall" {
		t.Fatalf("server args %q", got)
	}
	if got := strings.Join(LookupToolsFor(true), " "); got != "mcp__pando__zoom mcp__pando__date mcp__pando__recall" {
		t.Fatalf("tools %q", got)
	}
	if got := strings.Join(LookupToolsFor(false), " "); got != strings.Join(LookupTools, " ") {
		t.Fatalf("tools without recall %q", got)
	}
	if LookupMCPConfigRecall("/opt/daisugi", "work", "/data", "", false) != LookupMCPConfig("/opt/daisugi", "work", "/data", "") {
		t.Fatal("without recall the config changed")
	}
	// Branch scoping adds --branch NAME before serve --lookup.
	var bc struct {
		MCPServers map[string]struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal([]byte(LookupMCPConfigBranch("/opt/daisugi", "work", "buyer", "/data", "/run/zoom.jsonl", true)), &bc)
	if got := strings.Join(bc.MCPServers["pando"].Args, " "); got != "pando --store work --data-dir /data --branch buyer serve --lookup --zoom-log /run/zoom.jsonl --lookup-recall" {
		t.Fatalf("branch server args %q", got)
	}
	if LookupMCPConfigBranch("/opt/daisugi", "work", "", "/data", "", false) != LookupMCPConfig("/opt/daisugi", "work", "/data", "") {
		t.Fatal("empty branch changed LookupMCPConfig")
	}
}

func TestLoadConfigHarnessAndWardenMode(t *testing.T) {
	writeCfg := func(body string) (Config, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ConfigName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadConfig(dir)
	}

	// Default omits warden_mode -> EffectiveWardenMode is enforce (fail-closed).
	cfg, err := writeCfg(`{"envelope": "/tmp/env.yaml"}`)
	if err != nil {
		t.Fatalf("default config: %v", err)
	}
	if cfg.EffectiveWardenMode() != supervise.WardenEnforce {
		t.Fatalf("expected enforce default, got %q", cfg.EffectiveWardenMode())
	}

	// Non-Claude harness without explicit model clears Claude's "sonnet" default.
	cfg, err = writeCfg(`{"harness": "agy", "warden_mode": "off"}`)
	if err != nil {
		t.Fatalf("agy config: %v", err)
	}
	if cfg.Model != "" || cfg.EffectiveWardenMode() != supervise.WardenOff {
		t.Fatalf("agy config unexpected: model=%q mode=%q", cfg.Model, cfg.EffectiveWardenMode())
	}

	// Custom harness validates argv cleanly.
	cfg, err = writeCfg(`{"harness": "custom", "harness_argv": ["/bin/echo", "--say", "{prompt}"], "warden_mode": "audit"}`)
	if err != nil {
		t.Fatalf("custom config: %v", err)
	}
	if cfg.EffectiveWardenMode() != supervise.WardenAudit || len(cfg.HarnessArgv) != 3 {
		t.Fatalf("custom config unexpected: %+v", cfg)
	}

	// Invalid harness, invalid warden_mode, or harness_argv without custom are refused.
	for _, bad := range []string{
		`{"harness": "unknown-cli"}`,
		`{"warden_mode": "permissive"}`,
		`{"harness": "custom"}`,
		`{"harness": "agy", "harness_argv": ["/bin/echo"]}`,
	} {
		if _, err := writeCfg(bad); err == nil {
			t.Fatalf("expected refusal for %s", bad)
		}
	}

	// HarnessModel dispatches directly through a HarnessAdapter.
	dir := t.TempDir()
	bin := filepath.Join(dir, "mock-custom")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'direct-answer'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ad, err := supervise.NewHarnessAdapter("custom", "", []string{bin, "{prompt}"})
	if err != nil {
		t.Fatal(err)
	}
	hm := &HarnessModel{Adapter: ad, Workspace: dir, WardenMode: supervise.WardenOff}
	ans, err := hm.Call(ctx, Call{EventID: 1, Attempt: 1, System: "rules", Prompt: "hello"})
	if err != nil || ans.Text != "direct-answer" {
		t.Fatalf("HarnessModel.Call: %+v %v", ans, err)
	}
}
