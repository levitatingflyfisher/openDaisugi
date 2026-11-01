package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/pyjson"
)

// Unknown becomes ask, on Claude Code only: the Go twin of
// tests/test_warden_host_ask.py. A line the warden cannot read, and a call
// the envelope does not cover, answer Claude Code's PreToolUse ask when the
// hook passes --claude-ask and the payload names a permission mode that
// prompts. Codex runs the claude-shaped hook and reads ask as allow, so a
// hook with no flag, and every other format, keeps the deny.

const unreadLine = `grep -rn "x /`

type askHome struct {
	env  []string
	root string
	cwd  string
}

func newAskHome(t *testing.T, withEnvelope bool) askHome {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	root := filepath.Join(home, ".opendaisugi", "warden")
	for _, d := range []string{"code/app", ".config/coppice", ".ssh", ".opendaisugi/warden/envelopes"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cwd := filepath.Join(home, "code", "app")
	if withEnvelope {
		env, _ := json.Marshal(map[string]any{
			"generated_by": "test", "task": "ask test",
			"permissions": map[string]any{
				"file_read": []string{cwd + "/**"}, "file_write": []string{cwd + "/**"},
				"shell": true, "shell_allowlist": []string{"ls", "grep", "cat"},
			},
		})
		if err := os.WriteFile(filepath.Join(root, "envelopes", "default.json"), env, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return askHome{env: []string{"HOME=" + home, "PATH=/usr/bin:/bin"}, root: root, cwd: cwd}
}

func (h askHome) call(t *testing.T, tool string, input map[string]any, pmode any, mode, format string, flag bool) Result {
	t.Helper()
	in := map[string]any{"session_id": "s1", "tool_use_id": "tu1", "tool_name": tool, "cwd": h.cwd,
		"tool_input": input, "hook_event_name": "PreToolUse"}
	if pmode != nil {
		in["permission_mode"] = pmode
	}
	p, _ := json.Marshal(in)
	argv := []string{"--mode", mode, "--root", h.root, "--format", format}
	if flag {
		argv = append(argv, "--claude-ask")
	}
	return Run(argv, p, h.env)
}

func unread() map[string]any { return map[string]any{"command": unreadLine} }
func miss() map[string]any   { return map[string]any{"file_path": "/srv/x", "content": "y"} }

func askReason(t *testing.T, what string, res Result) string {
	t.Helper()
	if res.Exit != 0 || res.Stderr != "" {
		t.Fatalf("%s: want an ask at exit 0, got exit %d stderr %q", what, res.Exit, res.Stderr)
	}
	var body map[string]map[string]string
	if err := json.Unmarshal([]byte(res.Stdout), &body); err != nil || len(body) != 1 {
		t.Fatalf("%s: stdout is not one hookSpecificOutput: %q", what, res.Stdout)
	}
	h := body["hookSpecificOutput"]
	if h["hookEventName"] != "PreToolUse" || h["permissionDecision"] != "ask" {
		t.Fatalf("%s: not an ask: %q", what, res.Stdout)
	}
	return h["permissionDecisionReason"]
}

func TestAnUnknownCallAsksOnClaudeCode(t *testing.T) {
	h := newAskHome(t, true)
	for _, mode := range []string{"enforce", "audit"} {
		r := askReason(t, "unread "+mode, h.call(t, "Bash", unread(), "default", mode, "claude", true))
		if !strings.Contains(r, unreadRefusal) || !strings.Contains(r, askNote) || strings.Contains(r, "tap on the phone") {
			t.Errorf("unread %s: reason %q", mode, r)
		}
	}
	r := askReason(t, "miss", h.call(t, "Write", miss(), "default", "enforce", "claude", true))
	if !strings.HasPrefix(r, "permissions: ") || !strings.Contains(r, "/srv/x") {
		t.Errorf("miss: reason %q", r)
	}
	if ents, _ := os.ReadDir(filepath.Join(h.root, "proposals")); len(ents) != 0 {
		t.Errorf("an ask wrote %d phone proposals", len(ents))
	}
	// Audit mode still allows an envelope miss.
	if res := h.call(t, "Write", miss(), "default", "audit", "claude", true); res.Exit != 0 || strings.TrimSpace(res.Stdout) != `{"continue": true}` {
		t.Errorf("audit miss: exit %d %q", res.Exit, res.Stdout)
	}
	for _, pm := range []string{"acceptEdits", "plan", "dontAsk"} {
		askReason(t, "mode "+pm, h.call(t, "Bash", unread(), pm, "enforce", "claude", true))
	}
	n := newAskHome(t, false)
	askReason(t, "unread, no envelope", n.call(t, "Bash", unread(), "default", "enforce", "claude", true))
}

func TestTheAskIsLogged(t *testing.T) {
	h := newAskHome(t, true)
	askReason(t, "unread", h.call(t, "Bash", unread(), "default", "enforce", "claude", true))
	lines := strings.Split(strings.TrimSpace(readFile(t, filepath.Join(h.root, "audit", "s1.jsonl"))), "\n")
	var rec map[string]any
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &rec)
	if rec["host_ask"] != true || rec["allow"] != false || rec["would_deny"] != true {
		t.Errorf("audit line: %v", rec)
	}
	tree := strings.Split(strings.TrimSpace(readFile(t, filepath.Join(filepath.Dir(h.root), "sessions", "s1.jsonl"))), "\n")
	var verdict map[string]any
	for _, l := range tree {
		var e map[string]any
		_ = json.Unmarshal([]byte(l), &e)
		if e["type"] == "verdict" {
			verdict = e
		}
	}
	if verdict["decision"] != "ask" {
		t.Errorf("tree verdict: %v", verdict)
	}
	h.call(t, "Bash", unread(), "default", "enforce", "claude", false)
	lines = strings.Split(strings.TrimSpace(readFile(t, filepath.Join(h.root, "audit", "s1.jsonl"))), "\n")
	if strings.Contains(lines[len(lines)-1], "host_ask") {
		t.Errorf("a deny logged host_ask: %s", lines[len(lines)-1])
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWhatStaysADeny(t *testing.T) {
	h := newAskHome(t, true)
	for _, cmd := range []string{"cat ~/.ssh/id_ed25519", "cat ~/.config/coppice/coppice.toml",
		"daisugi warden approve cmd-0123456789abcdef"} {
		res := h.call(t, "Bash", map[string]any{"command": cmd}, "default", "enforce", "claude", true)
		if res.Exit != 2 || res.Stdout != "" || !strings.Contains(res.Stderr, "tap on the phone") {
			t.Errorf("standing rule %q: exit %d %q %q", cmd, res.Exit, res.Stdout, res.Stderr)
		}
	}
	if res := h.call(t, "TotallyNovelTool", map[string]any{}, "default", "enforce", "claude", true); res.Exit != 2 {
		t.Errorf("unknown tool: exit %d %q", res.Exit, res.Stdout)
	}
	d := pyjson.NewObject()
	d.Set("step", "s0")
	d.Set("path", "/srv/x")
	perm := violation{Stage: "permissions", Message: "Step 's0' file_write path '/srv/x' not permitted by file_write []", Detail: d}
	if !envelopeMiss([]violation{perm, perm}) || envelopeMiss(nil) {
		t.Error("envelopeMiss: an uncovered path is a miss; none is not")
	}
	if envelopeMiss([]violation{{Stage: "permissions", Message: "m"}}) {
		t.Error("envelopeMiss: a permissions violation of no named shape decided")
	}
	for _, s := range []string{"predicate", "z3", "delegation", "robotics"} {
		if envelopeMiss([]violation{perm, {Stage: s, Message: "m"}}) {
			t.Errorf("a %s violation counted as a miss", s)
		}
	}
}

// Harness gating: only the claude format with --claude-ask asks. Codex's
// hook is the claude format with no flag.
func TestOnlyClaudeCodeEverAsks(t *testing.T) {
	h := newAskHome(t, true)
	for _, in := range []struct {
		tool  string
		input map[string]any
	}{{"Bash", unread()}, {"Write", miss()}} {
		if res := h.call(t, in.tool, in.input, "default", "enforce", "claude", false); res.Exit != 2 {
			t.Errorf("codex form %s: exit %d %q", in.tool, res.Exit, res.Stdout)
		}
		for _, f := range []string{"pi", "opencode", "hermes", "openclaw"} {
			asked := h.call(t, in.tool, in.input, "default", "enforce", f, true)
			plain := h.call(t, in.tool, in.input, "default", "enforce", f, false)
			if strings.Contains(asked.Stdout, "permissionDecision") || asked.Exit != plain.Exit || asked.Stdout != plain.Stdout {
				t.Errorf("%s %s: the flag changed the answer: %d %q vs %d %q", f, in.tool, asked.Exit, asked.Stdout, plain.Exit, plain.Stdout)
			}
		}
		for _, pm := range []any{"bypassPermissions", "auto", nil, "", "manual", 3, []string{"default"}} {
			if res := h.call(t, in.tool, in.input, pm, "enforce", "claude", true); res.Exit != 2 || res.Stdout != "" {
				t.Errorf("mode %v %s: exit %d %q", pm, in.tool, res.Exit, res.Stdout)
			}
		}
	}
}

func TestTheFlagHasItsHelp(t *testing.T) {
	if _, ok := helpChunks["--claude-ask"]; !ok {
		t.Error("--claude-ask has no help in argparse_gen.go")
	}
}
