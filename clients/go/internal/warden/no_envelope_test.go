package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Security O36: with no envelope registered, audit mode let
// every call through before the standing rules ran, though the help says
// they deny in both modes. They run with or without an envelope.
func TestTheStandingRulesRunWithNoEnvelope(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	root := filepath.Join(home, ".opendaisugi", "warden")
	for _, d := range []string{"code/app", ".config/coppice", ".ssh", ".opendaisugi/warden/envelopes"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	cwd := filepath.Join(home, "code", "app")
	// sub adds the fields Claude Code puts on a call made inside a subagent
	// (code.claude.com/docs/en/hooks: agent_id and agent_type); the same
	// hook fires for it, and the standing rules must hold the same.
	call := func(cmd, mode string, sub bool) Result {
		in := map[string]any{"session_id": "s1", "tool_name": "Bash", "cwd": cwd,
			"tool_input": map[string]string{"command": cmd}}
		if sub {
			in["agent_id"], in["agent_type"] = "a1b2c3", "general-purpose"
		}
		p, _ := json.Marshal(in)
		return Run([]string{"--mode", mode, "--root", root, "--format", "claude"}, p, env)
	}
	run := func(cmd, mode string) Result { return call(cmd, mode, false) }
	for _, cmd := range []string{
		"daisugi warden approve cmd-0123456789abcdef",
		"cat ~/.config/coppice/coppice.toml",
		"cat ~/.ssh/id_ed25519",
	} {
		for _, mode := range []string{"audit", "enforce"} {
			for _, sub := range []bool{false, true} {
				res := call(cmd, mode, sub)
				if res.Exit != 2 || !strings.Contains(res.Stderr, "The owner can allow") || strings.Contains(res.Stderr, "error") {
					t.Errorf("%s, no envelope, subagent %v: %q: exit %d %q", mode, sub, cmd, res.Exit, res.Stderr)
				}
			}
		}
	}
	// With no envelope, audit still only observes an ordinary call.
	if res := run("ls", "audit"); res.Exit != 0 {
		t.Errorf("audit, no envelope: ls was refused: %q", res.Stderr)
	}
}

func TestTheEmptyEnvelopeValidates(t *testing.T) {
	if noEnvelope() == nil {
		t.Fatal("the no-envelope envelope does not validate")
	}
}

// The steward's ruling: an approval matches what the owner saw.
// The allotment lead reran an approved line through another command tool and got a new
// id. Every command tool is one kind, shell, and a line that starts with
// cd to an absolute path is placed at that path, not at the folder it was
// started from. A relative line keeps its folder.
func TestTheIDIsTheKindThePlaceTheSessionAndTheText(t *testing.T) {
	line := "cd /abs/repo && go build ./..."
	if CommandID("shell", "/one", "s1", line) != CommandID("shell", "/two", "s1", line) {
		t.Error("a cd line started from two folders got two ids")
	}
	if CommandID("shell", "/one", "s1", "go build ./...") == CommandID("shell", "/two", "s1", "go build ./...") {
		t.Error("a relative line moved folders under one id")
	}
	if CommandID("shell", "/one", "s1", line) == CommandID("shell", "/one", "s2", line) {
		t.Error("two sessions share an id")
	}
	for line, want := range map[string]string{
		"cd /abs/repo && ls":        "/abs/repo",
		"  cd   /abs/repo   &&  ls": "/abs/repo",
		"cd '/abs/my repo' && ls":   "/abs/my repo",
		`cd "/abs/repo" && ls`:      "/abs/repo",
		"cd /abs/repo; ls":          "/start",
		"cd rel && ls":              "/start",
		"cd /abs/repo || ls":        "/start",
		"cd /abs/$(x) && ls":        "/start",
		"cd ~/repo && ls":           "/start",
		"ls && cd /abs/repo && ls":  "/start",
		"cd /abs/repo":              "/start",
		"cd /abs/a\\ b && ls":       "/start",
		`cd "/abs/$HOME" && ls`:     "/start",
	} {
		if got := CommandPlace("/start", line); got != want {
			t.Errorf("CommandPlace(%q) = %q, want %q", line, got, want)
		}
	}
}

// The whole path: a Bash call refused by a standing rule, approved on the
// phone, is allowed once when it comes back through Monitor from another
// folder in the same session.
func TestAnApprovalHoldsAcrossCommandToolsAndStartingFolders(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	root := filepath.Join(home, ".opendaisugi", "warden")
	app := filepath.Join(home, "code", "app")
	for _, d := range []string{"code/app", "code/other", ".config/coppice"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	line := "cd " + app + " && cat " + filepath.Join(home, ".config", "coppice", "coppice.toml")
	call := func(tool, cwd string) Result {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": tool, "cwd": cwd,
			"tool_input": map[string]string{"command": line}})
		return Run([]string{"--mode", "audit", "--root", root, "--format", "claude"}, p, env)
	}
	first := call("Bash", app)
	pid := CommandID("shell", app, "s1", line)
	if first.Exit != 2 || !strings.Contains(first.Stderr, pid) {
		t.Fatalf("first: %+v (want %s)", first, pid)
	}
	if why, err := ApproveCommand(root, pid, "phone"); why != "" || err != nil {
		t.Fatalf("approve: %q %v", why, err)
	}
	if again := call("Monitor", filepath.Join(home, "code", "other")); again.Exit != 0 {
		t.Fatalf("the approved line through Monitor from another folder: %+v", again)
	}
	if third := call("Bash", app); third.Exit != 2 {
		t.Fatalf("the approval was used twice: %+v", third)
	}
}
