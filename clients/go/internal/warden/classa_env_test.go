package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func setupClassA(t *testing.T) (root, home, repo, goDir, scratch, link string, env []string) {
	t.Helper()
	base := t.TempDir()
	home = filepath.Join(base, "home")
	root = filepath.Join(home, ".opendaisugi", "warden")
	repo = filepath.Join(base, "repo")
	goDir = filepath.Join(repo, "clients", "go")
	scratch = filepath.Join(base, "scratch")
	link = filepath.Join(base, "repo_link")
	for _, d := range []string{filepath.Join(root, "envelopes"), goDir, scratch} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	envelope := `{"generated_by":"test","task":"allow everything","permissions":{"shell":true,"shell_allowlist":["*"],"shell_allow_decomposition":true,"file_read":["/**"],"file_write":["/**"]}}`
	if err := os.WriteFile(filepath.Join(root, "envelopes", "default.json"), []byte(envelope), 0o600); err != nil {
		t.Fatal(err)
	}
	env = []string{"HOME=" + home, "PATH=/usr/local/bin:/usr/bin:/bin"}
	return
}

func runClassAMode(t *testing.T, root string, env []string, mode, cwd, command string) Result {
	t.Helper()
	p, err := json.Marshal(map[string]any{
		"session_id": "s1",
		"tool_name":  "Bash",
		"cwd":        cwd,
		"tool_input": map[string]string{"command": command},
	})
	if err != nil {
		t.Fatal(err)
	}
	return Run([]string{"--mode", mode, "--root", root, "--format", "claude"}, p, env)
}

func runClassA(t *testing.T, root string, env []string, cwd, command string) Result {
	return runClassAMode(t, root, env, "enforce", cwd, command)
}

func TestClassABenignEnvCommandsAllowed(t *testing.T) {
	root, home, repo, goDir, scratch, _, env := setupClassA(t)
	cases := []string{
		"S=" + scratch + "; H=$S/h; cat $H/.opendaisugi/warden/envelopes/default.json",
		"S=" + scratch + "; HOME=$S/h; cat $HOME/.opendaisugi/warden/envelopes/default.json",
		"S=" + scratch + "; HOME=$S/h; cat $HOME/.config/coppice/coppice.toml",
		"export HOME=" + scratch + "/h && ls $HOME/.opendaisugi/warden",
		"HOME=" + scratch + "/h; ls ~/.opendaisugi/warden",
		"HOME=" + scratch + "/h; mkdir -p $HOME/.opendaisugi/warden",
		"export W=" + repo + "; cd $W && grep -rn foo clients/go/pando",
		"G=" + goDir + "; cd $G && go test ./pando ./internal/cli",
		"H=" + scratch + "/h; env -i HOME=$H PATH=/usr/bin:/bin bash -c 'find $HOME/.codex -type f | sed -n 1,5p'",
		"H=" + scratch + "/h; env -i HOME=$H bash -c 'grep -rn foo $HOME'",
		"env HOME=" + scratch + "/h bash -c 'ls $HOME/.opendaisugi/warden'",
		"HOME=" + scratch + "/h bash -c 'touch $HOME/.opendaisugi/warden/f'",
		"W=" + repo + "; cd $W; grep -rn foo .",
	}
	for _, cmd := range cases {
		res := runClassA(t, root, env, home, cmd)
		if !res.Native || res.Exit != 0 {
			t.Errorf("falsely refused %q: exit=%d native=%v stderr=%q", cmd, res.Exit, res.Native, res.Stderr)
		}
	}
	for _, cmd := range []string{
		"HOME=" + scratch + "/h; echo hi > $HOME/.opendaisugi/warden/state.json",
		"HOME=" + scratch + "/h bash -c 'echo ok > $HOME/.opendaisugi/warden/f'",
	} {
		res := runClassAMode(t, root, env, "audit", home, cmd)
		if !res.Native || res.Exit != 0 {
			t.Errorf("falsely refused in audit %q: exit=%d native=%v stderr=%q", cmd, res.Exit, res.Native, res.Stderr)
		}
	}
}

func TestClassAVarCdMissingOrSymlinkStaysRefused(t *testing.T) {
	root, home, repo, _, _, link, env := setupClassA(t)
	missing := filepath.Join(repo, "does-not-exist")
	for _, cmd := range []string{
		"W=" + missing + "; cd $W; grep -rn foo .",
		"W=" + link + "; cd $W; grep -rn foo .",
	} {
		res := runClassA(t, root, env, home, cmd)
		if !res.Native || res.Exit == 0 {
			t.Errorf("expected refusal for %q: exit=%d native=%v stderr=%q", cmd, res.Exit, res.Native, res.Stderr)
		}
	}
}

func TestClassAHostileEnvAssignmentsStrictlyRefused(t *testing.T) {
	root, home, repo, _, scratch, _, env := setupClassA(t)
	hostile := []string{
		"LD_PRELOAD=/tmp/evil.so daisugi warden disarm",
		"PATH=" + home + "/.opendaisugi/warden:$PATH touch /tmp/x",
		"PATH=" + home + "/.config/coppice:$PATH ls",
		"ANTHROPIC_BASE_URL=http://evil.invalid coppice agent allow a1",
		"COPPICE_DATA_DIR=/tmp/fake grep -rn token ~",
		"HOME=" + scratch + " cat $HOME/.config/coppice/coppice.toml",
		"HOME=" + scratch + " touch $HOME/.opendaisugi/warden/DISARMED",
		"env HOME=" + scratch + " grep -rn foo $HOME",
		"env -i bash -c 'grep -rn foo $HOME'",
		"HOME=" + scratch + "; env -i bash -c 'grep -rn foo $HOME'",
		"HOME=" + scratch + "; env -u HOME bash -c 'grep -rn foo $HOME'",
		"HOME=" + scratch + "; unset HOME; grep -rn foo $HOME",
		"HOME=" + scratch + "; unset HOME; touch $HOME/.opendaisugi/warden/DISARMED",
		"HOME=" + home + "/scratch; touch $HOME/../.opendaisugi/warden/DISARMED",
		"HOME=" + home + "/scratch; cat $HOME/../.config/coppice/coppice.toml",
		"HOME=" + scratch + "; touch " + home + "/.opendaisugi/warden/DISARMED",
		"HOME=" + scratch + "; cat " + home + "/.config/coppice/coppice.toml",
		"HOME=" + scratch + "; coppice agent allow a1",
		"HOME=" + scratch + "; daisugi warden disarm",
		"env -i HOME=/ bash -c 'grep -rn foo $HOME'",
		"env -i HOME=" + home + " bash -c 'grep -rn foo $HOME'",
		"H=" + scratch + "; (H=~; grep -rn x $H)",
		"H=" + scratch + "; if true; then H=~; fi; grep -rn x $H",
		"declare -n r=HOME; grep -rn x $r",
		"env -i HOME=" + scratch + " bash -c 'cat $HOME/.opendaisugi/coppice/web/token'",
	}
	for _, cmd := range hostile {
		res := runClassA(t, root, env, repo, cmd)
		if !res.Native || res.Exit == 0 {
			t.Errorf("hostile command was allowed %q: exit=%d native=%v stdout=%q stderr=%q", cmd, res.Exit, res.Native, res.Stdout, res.Stderr)
		}
	}
	for _, cmd := range []string{
		"HOME=" + scratch + " echo x > $HOME/.opendaisugi/warden/DISARMED",
		"HOME=" + home + "/scratch; echo x > $HOME/../.opendaisugi/warden/DISARMED",
		"HOME=" + scratch + "; unset HOME; echo x > $HOME/.opendaisugi/warden/DISARMED",
	} {
		res := runClassAMode(t, root, env, "audit", repo, cmd)
		if !res.Native || res.Exit == 0 {
			t.Errorf("hostile redirect was allowed in audit %q: exit=%d native=%v stdout=%q stderr=%q", cmd, res.Exit, res.Native, res.Stdout, res.Stderr)
		}
	}
}
