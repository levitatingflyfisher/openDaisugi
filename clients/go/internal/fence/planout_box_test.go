package fence

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// planOutFile is what `daisugi fence --plan-out` writes (the resident MCP
// interface, "The fence").
type planOutFile struct {
	V         int      `json:"v"`
	Input     Input    `json:"input"`
	Plan      Output   `json:"plan"`
	Argv      []string `json:"argv"`
	Environ   []string `json:"environ"`
	Workspace string   `json:"workspace"`
	Sandbox   bool     `json:"sandbox"`
}

func fenceRun(t *testing.T, d, dir string, env []string, args ...string) (string, error) {
	t.Helper()
	cmdArgs := []string{"fence"}
	if !boxHasFullIPC(t) && !slices.Contains(args, "--no-fence") && !slices.Contains(args, "--allow-weak-ipc") {
		cmdArgs = append(cmdArgs, "--allow-weak-ipc")
	}
	cmdArgs = append(cmdArgs, args...)
	c := exec.Command(d, cmdArgs...)
	if v := os.Getenv("DAISUGI_FENCE_PROBE"); v != "" {
		env = append(slices.Clone(env), "DAISUGI_FENCE_PROBE="+v)
	}
	c.Env = env
	c.Dir = dir
	out, err := c.CombinedOutput()
	return string(out), err
}

// --plan-out writes the plan, mode 0600 and only once, before the fence
// is applied; a write that fails means nothing starts. --plan-from runs a
// command under exactly that plan: its rules, its workspace, its env, and
// its sandbox, whatever the caller's own.
func TestBoxPlanOutThenPlanFrom(t *testing.T) {
	d := boxDaisugi(t)
	for _, sandbox := range []bool{false, true} {
		h := newBoxHome(t)
		extra := filepath.Join(h.home, "extra")
		writeFile(t, filepath.Join(extra, "note.txt"), "EXTRA-READ")
		plan := filepath.Join(t.TempDir(), "plan.json")
		env := []string{"HOME=" + h.home, "PATH=/usr/bin:/bin", "MARK=from-the-pane"}
		args := []string{"--plan-out", plan, "--workspace", h.ws, "--tmpdir", h.tmp, "--allow", extra}
		if sandbox {
			args = append([]string{"--sandbox"}, args...)
		}
		out, err := fenceRun(t, d, h.ws, env, append(args, "--", "/bin/sh", "-c", "echo RAN")...)
		if err != nil || !strings.Contains(out, "RAN") {
			t.Fatalf("sandbox=%v: the run: %v\n%s", sandbox, err, out)
		}
		st, err := os.Stat(plan)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("sandbox=%v: the plan file: %v %v", sandbox, err, st)
		}
		body, _ := os.ReadFile(plan)
		var pf planOutFile
		if err := json.Unmarshal(body, &pf); err != nil {
			t.Fatalf("%v\n%s", err, body)
		}
		if pf.V != 1 || pf.Workspace != h.ws || pf.Input.Workspace != h.ws || pf.Sandbox != sandbox ||
			!slices.Equal(pf.Argv, []string{"/bin/sh", "-c", "echo RAN"}) || len(pf.Plan.Rules) == 0 ||
			!slices.Contains(pf.Environ, "DAISUGI_FENCED=landlock") || !slices.Contains(pf.Environ, "MARK=from-the-pane") {
			t.Fatalf("sandbox=%v: the plan file says %s", sandbox, body)
		}
		// Only once: a second run with the same file does not start.
		out, err = fenceRun(t, d, h.ws, env, append(args, "--", "/bin/sh", "-c", "echo RAN")...)
		if err == nil || strings.Contains(out, "RAN") {
			t.Fatalf("sandbox=%v: a second --plan-out to the same file started: %v\n%s", sandbox, err, out)
		}
		after, _ := os.ReadFile(plan)
		if string(after) != string(body) {
			t.Fatalf("sandbox=%v: the plan file changed", sandbox)
		}

		// --plan-from, from elsewhere, with another env: the plan's own
		// workspace, env and rules stand.
		elsewhere := t.TempDir()
		script := `pwd; echo "MARK=$MARK"; echo "FENCED=$DAISUGI_FENCED"
cat "$HOME/extra/note.txt"; echo
cat "$HOME/.ssh/id_fake" >/dev/null 2>&1 && echo SECRET-READ
touch "` + h.ws + `/made" && echo WROTE
test -e "$HOME/code/other-lead" || echo OTHER-HIDDEN
echo done`
		out, err = fenceRun(t, d, elsewhere, []string{"HOME=" + h.home, "PATH=/usr/bin:/bin", "MARK=from-the-caller"},
			"--plan-from", plan, "--", "/bin/sh", "-c", script)
		if err != nil {
			t.Fatalf("sandbox=%v: --plan-from: %v\n%s", sandbox, err, out)
		}
		for _, want := range []string{h.ws + "\n", "MARK=from-the-pane", "FENCED=landlock", "EXTRA-READ", "WROTE", "done"} {
			if !strings.Contains(out, want) {
				t.Errorf("sandbox=%v: --plan-from: no %q in\n%s", sandbox, want, out)
			}
		}
		if strings.Contains(out, "SECRET-READ") {
			t.Errorf("sandbox=%v: --plan-from read a secret:\n%s", sandbox, out)
		}
		// Only the sandbox hides what the plan does not grant.
		if sandbox != strings.Contains(out, "OTHER-HIDDEN") {
			t.Errorf("sandbox=%v: the run was not in the plan's sandbox:\n%s", sandbox, out)
		}
	}
}

// --plan-from runs nothing from a plan file that is not this user's, mode
// 0600: anyone who could write it could set the plan.
func TestBoxPlanFromRefusesALooseFile(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	plan := filepath.Join(t.TempDir(), "plan.json")
	env := []string{"HOME=" + h.home, "PATH=/usr/bin:/bin"}
	if out, err := fenceRun(t, d, h.ws, env, "--plan-out", plan, "--workspace", h.ws, "--tmpdir", h.tmp,
		"--", "/bin/true"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.Chmod(plan, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := fenceRun(t, d, h.ws, env, "--plan-from", plan, "--", "/bin/sh", "-c", "echo RAN")
	if err == nil || strings.Contains(out, "RAN") {
		t.Fatalf("ran under a loose plan file: %v\n%s", err, out)
	}
	// Nor from a plan whose pane is gone (its private temp dir removed).
	if err := os.Chmod(plan, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(h.tmp); err != nil {
		t.Fatal(err)
	}
	out, err = fenceRun(t, d, h.ws, env, "--plan-from", plan, "--", "/bin/sh", "-c", "echo RAN")
	if err == nil || strings.Contains(out, "RAN") {
		t.Fatalf("ran under the plan of a pane that is gone: %v\n%s", err, out)
	}
}

// A plan-out file that cannot be written means nothing starts, and
// --plan-out has no meaning with --no-fence.
func TestBoxPlanOutThatFailsStartsNothing(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	env := []string{"HOME=" + h.home, "PATH=/usr/bin:/bin"}
	bad := filepath.Join(t.TempDir(), "no-such-dir", "plan.json")
	out, err := fenceRun(t, d, h.ws, env, "--plan-out", bad, "--workspace", h.ws, "--tmpdir", h.tmp,
		"--", "/bin/sh", "-c", "echo RAN")
	if err == nil || strings.Contains(out, "RAN") {
		t.Fatalf("started without its plan file: %v\n%s", err, out)
	}
	out, err = fenceRun(t, d, h.ws, env, "--no-fence", "--plan-out", filepath.Join(t.TempDir(), "p.json"),
		"--", "/bin/sh", "-c", "echo RAN")
	if err == nil || strings.Contains(out, "RAN") {
		t.Fatalf("--no-fence with --plan-out started: %v\n%s", err, out)
	}
}
