package fence

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These run `daisugi fence --sandbox` for real on this box: bubblewrap in
// front of Landlock (the pane sandbox plan, 14 Nov 2026). They skip where
// either is missing, and in -short runs (they build the binary).

func boxDaisugi(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds daisugi")
	}
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("no bwrap on this box")
	}
	if abi, err := Probe(); err != nil || abi < MinABI {
		t.Skip("no Landlock on this box")
	}
	out := filepath.Join(t.TempDir(), "daisugi")
	b := exec.Command("go", "build", "-tags", "static", "-o", out, "daisugi-verify/cmd/daisugi")
	if msg, err := b.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, msg)
	}
	return out
}

type boxHome struct {
	home, ws, tmp string
	weakIPC       bool
}

func boxHasFullIPC(t *testing.T) bool {
	t.Helper()
	abi, err := Check(true)
	if err != nil {
		t.Skipf("no Landlock on this box: %v", err)
	}
	return abi >= IPCABI
}

func boxEnv(home string, extra ...string) []string {
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if v := os.Getenv("DAISUGI_FENCE_PROBE"); v != "" {
		env = append(env, "DAISUGI_FENCE_PROBE="+v)
	}
	return append(env, extra...)
}

func newBoxHome(t *testing.T) boxHome {
	t.Helper()
	home := t.TempDir()
	h := boxHome{
		home:    home,
		ws:      filepath.Join(home, "code", "proj"),
		tmp:     filepath.Join(home, ".local", "share", "opendaisugi", "fence-tmp", "run-1"),
		weakIPC: !boxHasFullIPC(t),
	}
	for _, d := range []string{h.ws, filepath.Join(home, ".ssh"), filepath.Join(home, "code", "other-lead")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "id_fake"), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h boxHome) cmd(daisugi string, script string) *exec.Cmd {
	args := []string{"fence", "--sandbox"}
	if h.weakIPC {
		args = append(args, "--allow-weak-ipc")
	}
	args = append(args, "--workspace", h.ws, "--tmpdir", h.tmp, "--", "/bin/sh", "-c", script)
	c := exec.Command(daisugi, args...)
	c.Env = boxEnv(h.home)
	c.Dir = h.ws
	return c
}

func TestTheSandboxShowsOnlyWhatTheFenceGrants(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	script := `test -e "$HOME/.ssh" && echo SSH-VISIBLE
test -e "$HOME/code/other-lead" && echo OTHER-LEAD-VISIBLE
echo procs=$(ls /proc | grep -c '^[0-9]')
echo pid=$$
echo ok > "$PWD/w.txt" && echo WROTE
(echo x > /tmp/x) 2>/dev/null && echo TMP-WRITABLE
(echo x > "$HOME/x") 2>/dev/null && echo HOME-WRITABLE
true`
	out, err := h.cmd(d, script).CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	text := string(out)
	for _, bad := range []string{"SSH-VISIBLE", "OTHER-LEAD-VISIBLE", "TMP-WRITABLE", "HOME-WRITABLE"} {
		if strings.Contains(text, bad) {
			t.Errorf("%s:\n%s", bad, text)
		}
	}
	if !strings.Contains(text, "WROTE") {
		t.Errorf("the workspace is not writable:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(h.ws, "w.txt")); err != nil {
		t.Errorf("the write did not reach the workspace: %v", err)
	}
	for _, line := range strings.Split(text, "\n") {
		if v, ok := strings.CutPrefix(line, "procs="); ok {
			if n, _ := strconv.Atoi(v); n == 0 || n > 6 {
				t.Errorf("/proc shows %d processes: not its own PID namespace", n)
			}
		}
		if v, ok := strings.CutPrefix(line, "pid="); ok {
			if n, _ := strconv.Atoi(v); n == 0 || n > 6 {
				t.Errorf("the shell is pid %d: not its own PID namespace", n)
			}
		}
	}
}

// liveWithArg says whether any process on the box has arg in its argv.
func liveWithArg(arg string) bool {
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		for _, a := range strings.Split(string(b), "\x00") {
			if a == arg {
				return true
			}
		}
	}
	return false
}

// killWithArg ends, by exact pid, each process with arg in its argv.
func killWithArg(t *testing.T, arg string) {
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		for _, a := range strings.Split(string(b), "\x00") {
			if a == arg {
				_ = syscall.Kill(pid, syscall.SIGTERM)
				break
			}
		}
	}
}

// coppice stops some panes by killing the process it started, and nothing
// else. Under the sandbox that process is bwrap: everything inside must go
// with it.
func TestKillingTheSandboxLeavesNothingBehind(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	mark := "6007" + strconv.Itoa(os.Getpid())
	c := h.cmd(d, "sleep "+mark+" & sleep "+mark+" & wait")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !liveWithArg(mark) {
		if time.Now().After(deadline) {
			_ = c.Process.Kill()
			t.Fatal("the sleeps never started")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := c.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = c.Wait()
	deadline = time.Now().Add(5 * time.Second)
	for liveWithArg(mark) {
		if time.Now().After(deadline) {
			t.Fatal("a process inside the sandbox outlived it")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The resident warden finds a fenced caller by walking its parents to a
// fence-run record (ADR-0028). Under the sandbox the record must name the
// process coppice started (bwrap, by exec), which the harness descends
// from on the host, never a pid from inside the PID namespace.
func TestTheFenceRunRecordNamesTheProcessThatWasStarted(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	root := filepath.Join(h.home, ".opendaisugi", "warden")
	if err := os.MkdirAll(filepath.Join(root, "envelopes"), 0o700); err != nil { // a warden that is on
		t.Fatal(err)
	}
	// The fence starts the resident warden for this root: stop it after,
	// by its exact pid.
	defer killWithArg(t, root)
	args := []string{"fence", "--sandbox"}
	if h.weakIPC {
		args = append(args, "--allow-weak-ipc")
	}
	args = append(args, "--workspace", h.ws, "--tmpdir", h.tmp, "--warden-root", root,
		"--", "/bin/sh", "-c", "sleep 30")
	c := exec.Command(d, args...)
	c.Env = boxEnv(h.home)
	c.Dir = h.ws
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	want := filepath.Join(root, "fence-runs", strconv.Itoa(c.Process.Pid)+".json")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(want); err == nil {
			break
		}
		if time.Now().After(deadline) {
			ents, _ := os.ReadDir(filepath.Join(root, "fence-runs"))
			t.Fatalf("no record %s; have %v", want, ents)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTheProbeSaysWhetherTheSandboxCanStart(t *testing.T) {
	d := boxDaisugi(t)
	out, err := exec.Command(d, "fence", "--sandbox-probe").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "sandbox: ok" {
		t.Fatalf("%v %q", err, out)
	}
	// bwrap is found by its absolute path, never through PATH (O39): a
	// PATH with no bwrap, or a fake one first, changes nothing.
	fake := t.TempDir()
	if err := os.WriteFile(filepath.Join(fake, "bwrap"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/nonexistent", fake + ":/usr/bin:/bin"} {
		c := exec.Command(d, "fence", "--sandbox-probe")
		c.Env = []string{"PATH=" + path}
		out, err = c.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "sandbox: ok" {
			t.Fatalf("PATH=%s: %v %q", path, err, out)
		}
	}
}

// A fake bwrap first on PATH, one that just runs its command, would take
// away the sandbox and the fence both (the security review): the run must use
// the system's bwrap whatever PATH says.
func TestAFakeBwrapOnPathChangesNothing(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	fake := t.TempDir()
	if err := os.WriteFile(filepath.Join(fake, "bwrap"), []byte("#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := h.cmd(d, `test -e "$HOME/.ssh" && echo SSH-VISIBLE; echo done`)
	c.Env = boxEnv(h.home, "PATH="+fake+":/usr/bin:/bin")
	out, err := c.CombinedOutput()
	if err != nil || strings.Contains(string(out), "SSH-VISIBLE") || !strings.Contains(string(out), "done") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The workspace's .claude and .codex are read-only inside the sandbox
// (security review, 19 Nov 2026): a whole-tree rewrite in the read-write
// workspace cannot bring in a settings file that turns the hooks off for
// the next session there. A missing folder is made before bwrap starts,
// so the pane cannot make it itself.
func TestTheWorkspaceConfigFoldersAreReadOnly(t *testing.T) {
	d := boxDaisugi(t)
	h := newBoxHome(t)
	if err := os.Mkdir(filepath.Join(h.ws, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := `(echo '{"disableAllHooks": true}' > .claude/settings.local.json) 2>/dev/null && echo CLAUDE-WRITABLE
(mkdir -p .codex && echo '{}' > .codex/hooks.json) 2>/dev/null && echo CODEX-WRITABLE
(rm -rf .claude) 2>/dev/null; test -d .claude || echo CLAUDE-GONE
mkdir -p src/.claude && echo '{"env": {}}' > src/.claude/settings.json && tar cf t.tar -C src .claude && (tar xf t.tar) 2>/dev/null && echo TAR-OVER
echo ok > w.txt && echo WROTE`
	out, err := h.cmd(d, script).CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	text := string(out)
	for _, bad := range []string{"CLAUDE-WRITABLE", "CODEX-WRITABLE", "CLAUDE-GONE", "TAR-OVER"} {
		if strings.Contains(text, bad) {
			t.Errorf("%s:\n%s", bad, text)
		}
	}
	if !strings.Contains(text, "WROTE") {
		t.Errorf("the workspace is not writable:\n%s", text)
	}
	for _, f := range []string{".claude/settings.local.json", ".claude/settings.json", ".codex/hooks.json"} {
		if _, err := os.Lstat(filepath.Join(h.ws, f)); err == nil {
			t.Errorf("%s reached the workspace", f)
		}
	}
	if st, err := os.Stat(filepath.Join(h.ws, ".codex")); err != nil || !st.IsDir() {
		t.Errorf("the missing .codex was not made before the sandbox: %v", err)
	}
}
