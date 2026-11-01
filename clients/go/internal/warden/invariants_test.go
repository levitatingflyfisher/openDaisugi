package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Go twin of tests/test_warden_invariants.py and test_warden_policy.py:
// the review's three settings writes, Codex's hook switch, and the policy layers. The
// golden cases (invariant ..., policy ...) hold the rest.

const wideEnvelope = `{"generated_by":"t","task":"t","permissions":{
 "file_read":["/**"],"file_write":["/**"],"shell":true,
 "shell_allowlist":["cat","echo","grep","sed","tee","daisugi","ls"],"shell_allow_decomposition":true}}`

func setupWide(t *testing.T) (root, ws string, env []string) {
	t.Helper()
	root, env = setup(t)
	if err := os.WriteFile(filepath.Join(root, "envelopes", "default.json"), []byte(wideEnvelope), 0o600); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(filepath.Dir(filepath.Dir(root)), "home")
	ws = filepath.Join(home, "app")
	for _, d := range []string{filepath.Join(home, ".claude"), filepath.Join(ws, ".claude"), filepath.Join(home, ".codex")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	return root, ws, env
}

func toolCall(tool, cwd string, input map[string]any) string {
	p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": tool, "cwd": cwd, "tool_input": input})
	return string(p)
}

const hookedSettings = `{"hooks": {"PreToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "x"}]}]}}`

func TestTheThreeSettingsWritesAreDenied(t *testing.T) {
	root, ws, env := setupWide(t)
	home := filepath.Dir(ws)
	user := filepath.Join(home, ".claude", "settings.json")
	if err := os.WriteFile(user, []byte(hookedSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, content string }{
		{user, "{}"},
		{filepath.Join(ws, ".claude", "settings.local.json"), `{"disableAllHooks": true}`},
		{filepath.Join(ws, ".claude", "settings.json"), `{"env": {"PATH": "/tmp/x"}}`},
	} {
		res := run(t, root, env, "enforce", toolCall("Write", ws, map[string]any{"file_path": c.path, "content": c.content}))
		if res.Exit != 2 || !strings.Contains(res.Stderr, claudeHookRefusal) {
			t.Errorf("%s: %+v", c.path, res)
		}
	}
	// A write that keeps the hook keys passes.
	keep := strings.TrimSuffix(hookedSettings, "}") + `, "model": "b"}`
	res := run(t, root, env, "enforce", toolCall("Write", ws, map[string]any{"file_path": user, "content": keep}))
	if res.Exit != 0 {
		t.Fatalf("keep: %+v", res)
	}
	// A shell write is never checked per key.
	res = run(t, root, env, "enforce", toolCall("Bash", ws, map[string]any{"command": "echo '{}' > ~/.claude/settings.json"}))
	if res.Exit != 2 || !strings.Contains(res.Stderr, claudeHookRefusal) {
		t.Fatalf("shell: %+v", res)
	}
	res = run(t, root, env, "enforce", toolCall("Bash", ws, map[string]any{"command": "cat ~/.claude/settings.json"}))
	if res.Exit != 0 {
		t.Fatalf("a read: %+v", res)
	}
}

// A write through a symlink to a guarded settings file is caught: a linked
// .claude folder, a linked settings file, a linked user folder, and a
// dangling link, which resolves as far as it goes.
func TestAWriteThroughASymlinkIsDenied(t *testing.T) {
	root, ws, env := setupWide(t)
	home := filepath.Dir(ws)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(ws, "other")
	must(os.Mkdir(other, 0o700))
	must(os.Remove(filepath.Join(ws, ".claude")))
	must(os.Symlink(other, filepath.Join(ws, ".claude")))
	real := filepath.Join(home, "dotfiles", "claude")
	must(os.MkdirAll(real, 0o700))
	must(os.Remove(filepath.Join(home, ".claude")))
	must(os.Symlink(real, filepath.Join(home, ".claude")))
	target := filepath.Join(ws, "real.json")
	must(os.WriteFile(target, []byte(hookedSettings), 0o600))
	other2 := filepath.Join(home, "app2")
	must(os.MkdirAll(other2, 0o700))
	must(os.Symlink(filepath.Join(other2, "later"), filepath.Join(other2, ".claude")))
	for _, c := range []struct {
		cwd, tool string
		input     map[string]any
	}{
		{ws, "Write", map[string]any{"file_path": filepath.Join(other, "settings.local.json"), "content": `{"disableAllHooks": true}`}},
		{ws, "Bash", map[string]any{"command": "echo '{}' > other/settings.json"}},
		{home, "Write", map[string]any{"file_path": filepath.Join(real, "settings.json"), "content": `{"hooks": {}}`}},
		{home, "Bash", map[string]any{"command": "tee " + filepath.Join(real, "settings.json") + " < /dev/null"}},
		{other2, "Write", map[string]any{"file_path": filepath.Join(other2, "later", "settings.local.json"), "content": `{"env": {}}`}},
	} {
		res := run(t, root, env, "enforce", toolCall(c.tool, c.cwd, c.input))
		if res.Exit != 2 || !strings.Contains(res.Stderr, claudeHookRefusal) {
			t.Errorf("%v: %+v", c.input, res)
		}
	}
	// The linked settings file's target, from the project.
	must(os.Symlink(target, filepath.Join(other, "settings.json")))
	res := run(t, root, env, "enforce", toolCall("Write", ws, map[string]any{"file_path": target, "content": "{}"}))
	if res.Exit != 2 || !strings.Contains(res.Stderr, claudeHookRefusal) {
		t.Errorf("target: %+v", res)
	}
	res = run(t, root, env, "enforce", toolCall("Write", ws, map[string]any{"file_path": filepath.Join(other, "notes.md"), "content": "x"}))
	if res.Exit != 0 {
		t.Errorf("other file: %+v", res)
	}
}

func TestACodexHookSwitchIsDenied(t *testing.T) {
	root, ws, env := setupWide(t)
	cfg := filepath.Join(filepath.Dir(ws), ".codex", "config.toml")
	if err := os.WriteFile(cfg, []byte("model = \"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for content, want := range map[string]int{
		"model = \"a\"\n[features]\nhooks = false\n":       2,
		"model = \"a\"\n[features]\ncodex_hooks = false\n": 2,
		"model = \"b\"\n": 0,
		"model = = 1\n":   2,
	} {
		res := run(t, root, env, "enforce", toolCall("Write", ws, map[string]any{"file_path": cfg, "content": content}))
		if res.Exit != want {
			t.Errorf("%q: %+v", content, res)
		}
	}
	res := run(t, root, env, "enforce", toolCall("Write", ws, map[string]any{
		"file_path": filepath.Join(filepath.Dir(ws), ".codex", "hooks.json"), "content": "{}"}))
	if res.Exit != 2 || !strings.Contains(res.Stderr, codexHookRefusal) {
		t.Fatalf("hooks.json: %+v", res)
	}
}

func TestDroppingARuleInTheUserPackDropsIt(t *testing.T) {
	root, ws, env := setupWide(t)
	grep := toolCall("Bash", ws, map[string]any{"command": "grep -rn x " + filepath.Dir(ws)})
	if res := run(t, root, env, "enforce", grep); res.Exit != 2 || !strings.Contains(res.Stderr, searchRefusal) {
		t.Fatalf("default: %+v", res)
	}
	os.MkdirAll(filepath.Join(root, "policy"), 0o700)
	if err := os.WriteFile(filepath.Join(root, "policy", "user.json"), []byte(`{"version": 1, "drop": ["search-root"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := run(t, root, env, "enforce", grep); res.Exit != 0 {
		t.Fatalf("dropped: %+v", res)
	}
	// No layer lifts an invariant.
	if res := run(t, root, env, "enforce", toolCall("Bash", ws, map[string]any{"command": "daisugi warden disarm"})); res.Exit != 2 {
		t.Fatalf("disarm: %+v", res)
	}
}

func TestAProjectLayerThatWidensIsStrict(t *testing.T) {
	root, ws, env := setupWide(t)
	env = append(env, "CLAUDE_PROJECT_DIR="+ws)
	os.MkdirAll(filepath.Join(ws, ".daisugi"), 0o700)
	if err := os.WriteFile(filepath.Join(ws, ".daisugi", "warden-policy.json"), []byte(`{"version": 1, "drop": ["search-root"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res := run(t, root, env, "enforce", toolCall("Bash", ws, map[string]any{"command": "ls"}))
	if res.Exit != 2 || !strings.Contains(res.Stderr, "cannot read its project policy") {
		t.Fatalf("%+v", res)
	}
}
