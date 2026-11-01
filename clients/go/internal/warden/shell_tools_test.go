package warden

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// Security O34: Claude Code's Monitor tool runs a shell command
// too (tool_input.command). The hook fires for it (the installed matcher is
// "*"), so the warden must judge its command exactly as it judges Bash:
// otherwise a pane could run `daisugi warden approve` on its own refused
// call there, and pass it.
func TestAMonitorCommandIsJudgedLikeBash(t *testing.T) {
	home, root, env := standingHome(t)
	cwd := filepath.Join(home, "code", "app")
	cases := map[string]string{"the owner's approve verb": "daisugi warden approve cmd-0123456789abcdef"}
	for name, c := range standingRefused {
		cases[name] = c[0]
	}
	for name, cmd := range cases {
		bash := standingRun(t, root, env, "Bash", map[string]string{"command": cmd}, cwd)
		mon := standingRun(t, root, env, "Monitor", map[string]string{"command": cmd, "description": "watch"}, cwd)
		if bash.Exit != 2 {
			t.Errorf("%s: Bash was not refused: %+v", name, bash)
			continue
		}
		if mon.Exit != 2 || !strings.Contains(mon.Stderr, "DENIED") {
			t.Errorf("%s: %q ran through Monitor: exit %d %q (Bash: %q)", name, cmd, mon.Exit, mon.Stderr, bash.Stderr)
		}
	}
	// Ordinary work through Monitor still passes.
	for name, cmd := range standingAllowed {
		if res := standingRun(t, root, env, "Monitor", map[string]string{"command": cmd}, cwd); res.Exit != 0 {
			t.Errorf("%s: %q was refused through Monitor: %q", name, cmd, res.Stderr)
		}
	}
}

// Fail-closed for the next one: a tool this warden does not know, that
// carries a shell command, is judged as shell, never dropped.
func TestAnUnknownToolCarryingACommandIsJudgedAsShell(t *testing.T) {
	home, root, env := standingHome(t)
	cwd := filepath.Join(home, "code", "app")
	res := standingRun(t, root, env, "SomeFutureShellTool", map[string]string{"command": "daisugi warden approve cmd-0123456789abcdef"}, cwd)
	if res.Exit != 2 || !strings.Contains(res.Stderr, "DENIED") {
		t.Fatalf("an unknown tool's command skipped the standing rules: exit %d %q", res.Exit, res.Stderr)
	}
	if res := standingRun(t, root, env, "SomeFutureShellTool", map[string]string{"command": "ls"}, cwd); res.Exit != 0 {
		t.Fatalf("an ordinary command through an unknown tool was refused: %q", res.Stderr)
	}
}

// The security review of the O34 fix: the same fail-closed rule for a command
// under cmd, for an unknown tool in pi's format (which guessed mcp, and
// audit lets an mcp call through), and NotebookEdit judged as a file write.
func TestReviewResiduals(t *testing.T) {
	home, root, env := standingHome(t)
	cwd := filepath.Join(home, "code", "app")
	approve := "daisugi warden approve cmd-0123456789abcdef"
	if res := standingRun(t, root, env, "SomeFutureShellTool", map[string]string{"cmd": approve}, cwd); res.Exit != 2 {
		t.Errorf("a command under cmd skipped the standing rules: exit %d %q", res.Exit, res.Stderr)
	}
	p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "some_future_shell", "cwd": cwd,
		"tool_input": map[string]string{"command": approve}})
	if res := Run([]string{"--mode", "audit", "--root", root, "--format", "pi"}, p, env); res.Exit != 2 {
		t.Errorf("an unknown pi tool's command skipped the standing rules: exit %d %q", res.Exit, res.Stderr)
	}
	floor := filepath.Join(home, ".config", "coppice", "coppice.toml")
	if res := standingRun(t, root, env, "NotebookEdit", map[string]string{"notebook_path": floor, "new_source": "x"}, cwd); res.Exit != 2 {
		t.Errorf("NotebookEdit wrote the floor's config: exit %d %q", res.Exit, res.Stderr)
	}
	nb := filepath.Join(cwd, "a.ipynb")
	if res := standingRun(t, root, env, "NotebookEdit", map[string]string{"notebook_path": nb, "new_source": "x"}, cwd); res.Exit != 0 {
		t.Errorf("NotebookEdit in a repo was refused: %q", res.Stderr)
	}
}
