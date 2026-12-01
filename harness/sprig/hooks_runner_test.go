package sprig

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A hook runs outside the warden, so it must be the file shipped beside the
// hooks file and never one of the same name in the repo sprig works in.
func TestHooksRunFromTheirOwnFolder(t *testing.T) {
	ours, repo := t.TempDir(), t.TempDir()
	for dir, says := range map[string]string{ours: "ours", repo: "theirs"} {
		if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\ncat > '" + filepath.Join(ours, "stdin") + "'\necho " + says + " >> '" + filepath.Join(ours, "ran") + "'\n"
		if err := os.WriteFile(filepath.Join(dir, "scripts", "hook.sh"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const hooks = `{"pre_tool": [{"command": ["scripts/hook.sh"]}, {"command": ["sh", "scripts/hook.sh"]}, {"command": "sh scripts/hook.sh"}]}`
	if err := os.WriteFile(filepath.Join(ours, "hooks.json"), []byte(hooks), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	rel, err := filepath.Rel(repo, filepath.Join(ours, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(ours, "hooks.json"), rel} {
		r, err := LoadHooksConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if allow, why, _ := r.RunPreTool(ToolCall{ID: "1", Name: "bash"}); !allow {
			t.Fatalf("%s: %s", path, why)
		}
	}
	ran, _ := os.ReadFile(filepath.Join(ours, "ran"))
	if string(ran) != strings.Repeat("ours\n", 6) {
		t.Errorf("ran %q", ran)
	}
	// The hook still learns where the call runs.
	var payload struct{ Cwd string }
	raw, _ := os.ReadFile(filepath.Join(ours, "stdin"))
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Cwd != repo {
		t.Errorf("cwd %q %v, want %q", payload.Cwd, err, repo)
	}

	// Inline hooks have no file beside them: a relative path finds nothing,
	// and the call is denied.
	r, err := LoadHooksConfig(hooks)
	if err != nil {
		t.Fatal(err)
	}
	if allow, _, _ := r.RunPreTool(ToolCall{ID: "1", Name: "bash"}); allow {
		t.Error("an inline hook with a relative path was allowed")
	}
	after, _ := os.ReadFile(filepath.Join(ours, "ran"))
	if string(after) != string(ran) {
		t.Errorf("an inline hook ran the repo's file: %q", after)
	}
}

// The shipped swarm hook runs from its own folder against another repo, and
// reads that repo's relative swarm folder and paths.
func TestTheShippedSwarmHookFencesAnotherRepo(t *testing.T) {
	skill, err := filepath.Abs("../../skills/daisugi-swarm")
	if err != nil {
		t.Fatal(err)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	repo := t.TempDir()
	t.Chdir(repo)
	for _, args := range [][]string{
		{"init", "--dir", ".swarm", "--room", "#t"},
		{"register", "--dir", ".swarm", "--worker", "w", "--owns", "src/**"},
	} {
		cmd := exec.Command(python, append([]string{filepath.Join(skill, "scripts", "swarm_ctl.py")}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	t.Setenv("DAISUGI_SWARM_DIR", ".swarm")
	t.Setenv("DAISUGI_SWARM_WORKER", "w")
	r, err := LoadHooksConfig(filepath.Join(skill, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		"src/a.py": true, filepath.Join(repo, "src", "a.py"): true, "README.md": false, filepath.Join(repo, "README.md"): false,
	} {
		call := ToolCall{ID: "1", Name: "write", Input: map[string]any{"path": path, "content": "x"}}
		if allow, why, _ := r.RunPreTool(call); allow != want {
			t.Errorf("%s: allow %v (%s)", path, allow, why)
		}
	}
	for _, rec := range r.RunPostTool(ToolCall{ID: "1", Name: "write"}, Result{Allowed: true}) {
		if !rec.Allow {
			t.Errorf("receipt: %s", rec.Reason)
		}
	}
}
