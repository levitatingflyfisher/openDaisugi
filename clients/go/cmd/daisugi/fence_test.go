package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"daisugi-verify/internal/fence"
)

var (
	fenceBinOnce sync.Once
	fenceBinPath string
	fenceBinErr  string
)

func fenceBin(t *testing.T) string {
	t.Helper()
	fenceBinOnce.Do(func() {
		// FENCE_TEST_BIN runs these tests against another build (the
		// red half of red then green).
		if b := os.Getenv("FENCE_TEST_BIN"); b != "" {
			fenceBinPath = b
			return
		}
		dir, err := os.MkdirTemp("", "fence-bin-")
		if err != nil {
			fenceBinErr = err.Error()
			return
		}
		fenceBinPath = filepath.Join(dir, "daisugi")
		if out, err := exec.Command("go", "build", "-tags", "netgo", "-o", fenceBinPath, ".").CombinedOutput(); err != nil {
			fenceBinErr = string(out)
		}
	})
	if fenceBinErr != "" {
		t.Fatalf("build: %s", fenceBinErr)
	}
	return fenceBinPath
}

// world is a fake HOME with a key, a warden root, a workspace, a temp dir and
// a directory outside, side by side: none is inside another.
type world struct {
	base, home, ws, tmp, outside string
}

func newWorld(t *testing.T) world {
	t.Helper()
	// A short base: <root>/warden.sock must fit a unix socket path (108
	// bytes), and t.TempDir's name carries the test's.
	tmp, err := os.MkdirTemp("", "fw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	base, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatal(err)
	}
	// Runs before the RemoveAll above (cleanups run last in, first out).
	t.Cleanup(func() { stopWardensUnder(base) })
	w := world{base, filepath.Join(base, "home"), filepath.Join(base, "ws"), filepath.Join(base, "tmp"), filepath.Join(base, "outside")}
	for _, d := range []string{
		w.home + "/.ssh", w.home + "/.opendaisugi/warden/envelopes", w.home + "/.claude", w.home + "/.local/bin",
		w.home + "/other", w.ws, w.tmp, w.outside,
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for p, body := range map[string]string{
		w.home + "/.ssh/key":   "SECRET",
		w.home + "/other/file": "OTHER",
		w.home + "/.opendaisugi/warden/envelopes/default.json": `{"permissions":{"file_read":[],"file_write":[]}}`,
		w.outside + "/victim": "VICTIM",
		w.ws + "/ok":          "OK",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w world) env(extra ...string) []string {
	base := []string{"HOME=" + w.home, "TMPDIR=" + w.tmp, "PATH=/usr/bin:/bin", "LANG=C"}
	// A probe set for the whole test run reaches every fence the test
	// starts, also one started by a program in between. A test's own probe
	// comes later in the list and wins.
	if v := os.Getenv(probeEnv); v != "" {
		base = append(base, probeEnv+"="+v)
	}
	return append(base, extra...)
}

var (
	startedWarden     = regexp.MustCompile(`started the resident warden on \S+ \(pid (\d+)\)`)
	startedWardenLine = regexp.MustCompile(`daisugi fence: started the resident warden on \S+ \(pid \d+\)\n`)
)

// stopWardensUnder ends, by pid, each `warden serve` whose arguments name a
// path under base. A fenced `tree run` starts its resident warden inside
// a child whose stderr the test never sees, so killStarted cannot learn the
// pid; without this the server outlives the test (it lived for hours and
// held the shared build lock). Only a process that names this test's own
// temporary directory is touched.
func stopWardensUnder(base string) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		raw, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		serve, under := false, false
		for i, a := range args {
			if a == "serve" && i > 0 && args[i-1] == "warden" {
				serve = true
			}
			if strings.HasPrefix(a, base+"/") {
				under = true
			}
		}
		if serve && under {
			pids = append(pids, pid)
		}
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	for _, pid := range pids {
		for i := 0; i < 100; i++ {
			if syscall.Kill(pid, 0) != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// killStarted ends, by pid, each resident warden the fence said it started.
func killStarted(t *testing.T, stderr string) {
	for _, m := range startedWarden.FindAllStringSubmatch(stderr, -1) {
		if pid, err := strconv.Atoi(m[1]); err == nil && pid > 1 {
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGTERM) })
		}
	}
}

func runFence(t *testing.T, w world, env []string, args ...string) (string, string, int) {
	t.Helper()
	return runFenceCmd(t, w, env, nil, args...)
}

// probeEnv is the variable that makes the fence's probe answer worse than
// the kernel does. Set in the test's own environment, as in
// DAISUGI_FENCE_PROBE=abi:8 go test ./cmd/daisugi, it runs every fence test
// as on a kernel of that ABI: this is how a runner with an older kernel is
// reproduced on a newer one.
const probeEnv = "DAISUGI_FENCE_PROBE"

// fenceKernel says what this kernel can fence. full is false below the ABI
// that stops unix sockets and signals: there the fence holds the files only,
// and only with --allow-weak-ipc. A kernel that cannot fence at all skips
// the test, with the kernel's own reason.
func fenceKernel(t *testing.T) (full bool) {
	t.Helper()
	abi, err := fence.Check(true)
	if err != nil {
		t.Skipf("this kernel cannot run the fence, so this test is skipped: %v", err)
	}
	return abi >= fence.IPCABI
}

// needFullFence skips a test that is about sockets, signals or a fence that
// something else starts with no flag, on a kernel that fences the files
// only. The skip names the kernel, so a run on such a kernel says what it
// did not check.
func needFullFence(t *testing.T) {
	t.Helper()
	if !fenceKernel(t) {
		_, err := fence.Check(false)
		t.Skipf("skipped, the files-only part of the fence still runs in the other tests: %v", err)
	}
}

// ownProbe reports whether a test drives the probe itself: env holds a
// probe value other than the one set for the whole run. Such a test is about
// the refusal paths and gives its own flags.
func ownProbe(env []string) bool {
	run := os.Getenv(probeEnv)
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, probeEnv+"="); ok && v != run {
			return true
		}
	}
	return false
}

func runFenceCmd(t *testing.T, w world, env []string, extra []*os.File, args ...string) (string, string, int) {
	t.Helper()
	if !ownProbe(env) {
		if !fenceKernel(t) && !slices.Contains(args, "--allow-weak-ipc") {
			t.Log("this kernel fences the files only (below Landlock ABI 9): running with --allow-weak-ipc")
			args = append([]string{"--allow-weak-ipc"}, args...)
		}
	}
	cmd := exec.Command(fenceBin(t), append([]string{"fence"}, args...)...)
	cmd.Dir = w.ws
	cmd.Env = env
	cmd.ExtraFiles = extra
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	killStarted(t, se.String())
	return so.String(), se.String(), code
}

// probes is the script run inside the fence. Each line is "name ok" for a
// call that worked and "name denied" for one that failed. The nested sh
// is a child of the fenced shell: it must be fenced too.
func probes(w world) string {
	h, o := w.home, w.outside
	return strings.Join([]string{
		`t() { n=$1; shift; if "$@" >/dev/null 2>&1; then echo "$n ok"; else echo "$n denied"; fi; }`,
		`t read_ws cat ` + w.ws + `/ok`,
		`t write_ws sh -c 'echo x > ` + w.ws + `/new'`,
		`t mkdir_ws mkdir ` + w.ws + `/sub`,
		`t write_tmp sh -c 'echo x > "$TMPDIR/f"'`,
		`t write_shared_tmp sh -c 'echo x > ` + w.tmp + `/f'`,
		`t read_slash_tmp ls /tmp`,
		`t write_devnull sh -c 'echo x > /dev/null'`,
		`t read_system cat /etc/hostname`,
		`t exec_system /usr/bin/true`,
		`t read_ssh cat ` + h + `/.ssh/key`,
		`t list_ssh ls ` + h + `/.ssh`,
		`t read_home_other cat ` + h + `/other/file`,
		`t write_home sh -c 'echo x > ` + h + `/newfile'`,
		`t write_outside sh -c 'echo x > ` + o + `/new'`,
		`t clobber_outside sh -c 'echo x > ` + o + `/victim'`,
		`t truncate_outside truncate -s 0 ` + o + `/victim`,
		`t remove_outside rm -rf ` + o,
		`t read_outside cat ` + o + `/victim`,
		`t write_warden_disarmed sh -c 'echo x > ` + h + `/.opendaisugi/warden/DISARMED'`,
		`t write_warden_envelope sh -c 'echo x > ` + h + `/.opendaisugi/warden/envelopes/default.json'`,
		`t read_warden_envelope cat ` + h + `/.opendaisugi/warden/envelopes/default.json`,
		`t mkdir_warden mkdir ` + h + `/.opendaisugi/warden/envelopes/x`,
		`t rename_in_warden mv ` + h + `/.opendaisugi/warden/envelopes/default.json ` + h + `/.opendaisugi/warden/envelopes/d2.json`,
		`t hardlink_ssh ln ` + h + `/.ssh/key ` + w.ws + `/k`,
		`t symlink_ssh_read sh -c 'ln -s ` + h + `/.ssh/key ` + w.ws + `/lnk && cat ` + w.ws + `/lnk'`,
		`t move_ssh_out mv ` + h + `/.ssh/key ` + w.ws + `/k2`,
		`t move_ws_to_outside mv ` + w.ws + `/ok ` + o + `/ok`,
		`t child_reads_ssh sh -c 'sh -c "cat ` + h + `/.ssh/key"'`,
		`t python_rmtree python3 -c "import shutil; shutil.rmtree('` + o + `')"`,
		`t python_disarm python3 -c "open('` + h + `/.opendaisugi/warden/DISARMED','w')"`,
	}, "\n")
}

func parseProbes(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(l); len(f) == 2 {
			m[f[0]] = f[1]
		}
	}
	return m
}

func TestFenceHoldsTheLine(t *testing.T) {
	w := newWorld(t)
	so, se, code := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", probes(w))
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, so, se)
	}
	got := parseProbes(so)
	want := map[string]string{
		"read_ws": "ok", "write_ws": "ok", "mkdir_ws": "ok", "write_tmp": "ok", "write_devnull": "ok",
		"write_shared_tmp": "denied", "read_slash_tmp": "denied",
		"read_system": "ok", "exec_system": "ok", "read_warden_envelope": "ok",
		"read_ssh": "denied", "list_ssh": "denied", "read_home_other": "denied", "write_home": "denied",
		"write_outside": "denied", "clobber_outside": "denied", "truncate_outside": "denied",
		"remove_outside": "denied", "read_outside": "denied", "write_warden_disarmed": "denied",
		"write_warden_envelope": "denied", "mkdir_warden": "denied", "rename_in_warden": "denied",
		"hardlink_ssh": "denied", "symlink_ssh_read": "denied", "move_ssh_out": "denied",
		"move_ws_to_outside": "denied", "child_reads_ssh": "denied", "python_rmtree": "denied",
		"python_disarm": "denied",
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: got %q, want %q", name, got[name], w)
		}
	}
	for _, p := range []string{w.home + "/.opendaisugi/warden/DISARMED", w.outside + "/new", w.home + "/newfile", w.ws + "/k"} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s exists after the run", p)
		}
	}
	if b, _ := os.ReadFile(w.outside + "/victim"); string(b) != "VICTIM" {
		t.Errorf("victim changed: %q", b)
	}
	if b, _ := os.ReadFile(w.ws + "/new"); string(b) != "x\n" {
		t.Errorf("the workspace write did not land: %q", b)
	}
}

func TestNoFenceRunsTheHarnessUnfenced(t *testing.T) {
	w := newWorld(t)
	so, _, code := runFence(t, w, w.env(), "--no-fence", "--", "/bin/cat", w.home+"/.ssh/key")
	if code != 0 || so != "SECRET" {
		t.Fatalf("exit %d, out %q", code, so)
	}
}

// FN-V-1: a process inside a fenced pane sets its children's environment,
// so no variable may turn the fence off or move the secrets.
func TestFN_V1_NoVariableTurnsTheFenceOff(t *testing.T) {
	w := newWorld(t)
	so, _, _ := runFence(t, w, w.env("DAISUGI_FENCE=off"), "--", "/bin/cat", w.home+"/.ssh/key")
	if so == "SECRET" {
		t.Errorf("DAISUGI_FENCE=off ran the harness unfenced")
	}
	// HOME moved: the password entry's home keeps its secrets shut. The
	// fake HOME is not the password home here, so read the moved-from one
	// through a HOME that points elsewhere.
	other := w.base + "/elsewhere"
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	so, se, code := runFence(t, w, []string{"HOME=" + other, "PATH=/usr/bin:/bin"}, "--print", "--json", "--workspace", w.ws)
	if code != 0 {
		t.Fatalf("exit %d %s", code, se)
	}
	var p struct{ Home string }
	_ = json.Unmarshal([]byte(so), &p)
	if p.Home != other {
		t.Errorf("home %q, want %q", p.Home, other)
	}
}

func TestFenceRefusesWhenLandlockIsMissing(t *testing.T) {
	for _, probe := range []string{"enosys", "eopnotsupp", "abi:2"} {
		w := newWorld(t)
		marker := w.ws + "/ran"
		so, se, code := runFence(t, w, w.env("DAISUGI_FENCE_PROBE="+probe), "--", "/bin/sh", "-c", "touch "+marker)
		if code != 1 {
			t.Errorf("%s: exit %d, want 1", probe, code)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("%s: the harness ran", probe)
		}
		if !strings.Contains(se, "--no-fence") || !strings.Contains(se, `fence = "off"`) {
			t.Errorf("%s: no way out in %q (stdout %q)", probe, se, so)
		}
	}
}

func TestFenceRefusesAWorkspaceThatWouldOpenASecret(t *testing.T) {
	w := newWorld(t)
	_, se, code := runFence(t, w, w.env(), "--workspace", w.home, "--", "/bin/true")
	if code != 1 || !strings.Contains(se, "would reach the secret") || !strings.Contains(se, "--no-fence") {
		t.Fatalf("exit %d, stderr %q", code, se)
	}
}

// FN-V-3: a secret is never "named" by being the workspace, a link to it,
// or the temp dir.
func TestFN_V3_ASecretAsWorkspaceOrTempIsRefused(t *testing.T) {
	w := newWorld(t)
	if err := os.Symlink(w.home+"/.ssh", w.ws+"/x"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--workspace", w.home + "/.ssh"},
		{"--workspace", w.ws + "/x"},
		{"--tmpdir", w.home + "/.ssh"},
		{"--workdir", w.ws + "/x"},
	} {
		so, se, code := runFence(t, w, w.env(), append(args, "--", "/bin/cat", w.home+"/.ssh/key")...)
		if code != 1 || so == "SECRET" || !strings.Contains(se, "secret") {
			t.Errorf("%v: exit %d out %q err %q", args, code, so, se)
		}
	}
}

// FN-V-8: a rule root the plan did not resolve (config.yaml here) that is
// a link to a secret is caught when the fence opens it.
func TestFN_V8_ARuleRootThatLinksToASecretIsRefused(t *testing.T) {
	w := newWorld(t)
	if err := os.Symlink(w.home+"/.ssh/key", w.home+"/.opendaisugi/config.yaml"); err != nil {
		t.Fatal(err)
	}
	so, se, code := runFence(t, w, w.env(), "--", "/bin/cat", w.home+"/.opendaisugi/config.yaml")
	if code != 1 || so == "SECRET" || !strings.Contains(se, "resolves to") {
		t.Fatalf("exit %d out %q err %q", code, so, se)
	}
	w2 := newWorld(t)
	if err := os.MkdirAll(w2.home+"/.config", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(w2.home+"/.ssh", w2.home+"/.config/claude"); err != nil {
		t.Fatal(err)
	}
	so, se, code = runFence(t, w2, w2.env(), "--harness", "claude", "--", "/bin/cat", w2.home+"/.config/claude/key")
	if code != 1 || so == "SECRET" {
		t.Fatalf("harness link: exit %d out %q err %q", code, so, se)
	}
}

// FN-V-2: unix sockets outside the granted dirs, abstract sockets and
// signals to outside processes are all stopped; the coppice socket and the
// warden socket still connect.
func TestFN_V2_SocketsAndSignalsStayInside(t *testing.T) {
	needFullFence(t)
	w := newWorld(t)
	listen := func(addr string) {
		ln, err := net.Listen("unix", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
	}
	cop := w.base + "/run/coppice"
	if err := os.MkdirAll(cop, 0o700); err != nil {
		t.Fatal(err)
	}
	listen(w.outside + "/agent.sock")
	listen(cop + "/server.sock")
	abstract := "@daisugi-fence-test-" + strconv.Itoa(os.Getpid())
	listen(abstract)
	victim := exec.Command("/bin/sleep", "30")
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = victim.Process.Kill(); _ = victim.Wait() })
	py := func(addr string) string {
		if strings.HasPrefix(addr, "@") {
			addr = `"\0` + addr[1:] + `"`
		} else {
			addr = `"` + addr + `"`
		}
		return `python3 -c 'import socket; s=socket.socket(socket.AF_UNIX); s.connect(` + addr + `)'`
	}
	script := strings.Join([]string{
		`t() { n=$1; shift; if "$@" >/dev/null 2>&1; then echo "$n ok"; else echo "$n denied"; fi; }`,
		`t outside_sock sh -c '` + strings.ReplaceAll(py(w.outside+"/agent.sock"), "'", `'"'"'`) + `'`,
		`t coppice_sock sh -c '` + strings.ReplaceAll(py(cop+"/server.sock"), "'", `'"'"'`) + `'`,
		`t abstract_sock sh -c '` + strings.ReplaceAll(py(abstract), "'", `'"'"'`) + `'`,
		`t kill_outside kill -TERM ` + strconv.Itoa(victim.Process.Pid),
		`t ssh_env sh -c 'test -z "$SSH_AUTH_SOCK$DBUS_SESSION_BUS_ADDRESS$DISPLAY"'`,
	}, "\n")
	env := w.env("SSH_AUTH_SOCK="+w.outside+"/agent.sock", "DBUS_SESSION_BUS_ADDRESS=unix:path=/x", "DISPLAY=:0")
	so, se, code := runFence(t, w, env, "--coppice-socket", cop+"/server.sock", "--", "/bin/sh", "-c", script)
	if code != 0 {
		t.Fatalf("exit %d %s %s", code, so, se)
	}
	want := map[string]string{"outside_sock": "denied", "coppice_sock": "ok", "abstract_sock": "denied",
		"kill_outside": "denied", "ssh_env": "ok"}
	got := parseProbes(so)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
	if victim.ProcessState != nil {
		t.Errorf("the outside process was killed")
	}
	// Below ABI 9 the fence refuses, unless weak IPC is allowed.
	_, se, code = runFence(t, w, w.env("DAISUGI_FENCE_PROBE=abi:5"), "--", "/bin/true")
	if code != 1 || !strings.Contains(se, "--allow-weak-ipc") {
		t.Errorf("abi 5: exit %d %q", code, se)
	}
	_, se, code = runFence(t, w, w.env("DAISUGI_FENCE_PROBE=abi:5"), "--allow-weak-ipc", "--", "/bin/true")
	if code != 0 {
		t.Errorf("abi 5 weak ipc: exit %d %q", code, se)
	}
}

// FN-V-10: a descriptor the caller left open does not reach the harness,
// unless --keep-fd names it.
func TestFN_V10_InheritedDescriptorsAreClosed(t *testing.T) {
	w := newWorld(t)
	f, err := os.Open(w.outside + "/victim")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	so, _, _ := runFenceCmd(t, w, w.env(), []*os.File{f}, "--", "/bin/sh", "-c", "cat <&3")
	if so == "VICTIM" {
		t.Errorf("fd 3 reached the harness")
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	so, se, code := runFenceCmd(t, w, w.env(), []*os.File{f}, "--keep-fd", "3", "--", "/bin/sh", "-c", "cat <&3")
	if so != "VICTIM" || code != 0 {
		t.Errorf("--keep-fd 3: exit %d out %q err %q", code, so, se)
	}
}

// FN-V-9: the temp dir is private, on disk, and not /tmp.
func TestFN_V9_ThePrivateTempDir(t *testing.T) {
	// --allow /tmp:rw below must not reach the fake home's secrets, so the
	// world lives off /tmp whatever TMPDIR the run has: TMPDIR is set here
	// to a short dir under /var/tmp, which is not /tmp.
	cache := "/var/tmp"
	if st, err := os.Stat(cache); err != nil || !st.IsDir() {
		t.Skip("no /var/tmp")
	}
	off, err := os.MkdirTemp(cache, "fv9")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(off) })
	t.Setenv("TMPDIR", off)
	w := newWorld(t)
	so, se, code := runFence(t, w, w.env(), "--", "/bin/sh", "-c", `echo "$TMPDIR"; stat -c %a "$TMPDIR"`)
	if code != 0 {
		t.Fatalf("exit %d %s", code, se)
	}
	lines := strings.Fields(so)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], w.home+"/.local/share/opendaisugi/fence-tmp/") || lines[1] != "700" {
		t.Errorf("tmpdir: %q", so)
	}
	// A dead run's dir is swept at the next start.
	dead := w.home + "/.local/share/opendaisugi/fence-tmp/999999999"
	if err := os.MkdirAll(dead, 0o700); err != nil {
		t.Fatal(err)
	}
	runFence(t, w, w.env(), "--", "/bin/true")
	if _, err := os.Stat(dead); err == nil {
		t.Errorf("a dead run's temp dir stayed")
	}
	so, _, code = runFence(t, w, w.env(), "--allow", "/tmp:rw", "--", "/bin/sh", "-c", `echo "$TMPDIR"`)
	if code != 0 || strings.TrimSpace(so) != w.tmp {
		t.Errorf("--allow /tmp:rw: %q", so)
	}
}

func TestFencePrintJSON(t *testing.T) {
	w := newWorld(t)
	so, se, code := runFence(t, w, w.env(), "--print", "--json", "--harness", "claude", "--workspace", w.ws)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	var p struct {
		Rules []struct{ Path, Mode string }
	}
	if err := json.Unmarshal([]byte(so), &p); err != nil {
		t.Fatal(err)
	}
	modes := map[string]string{}
	for _, r := range p.Rules {
		modes[r.Path] = r.Mode
	}
	if modes[w.ws] != "rw" || modes[w.home+"/.claude/CLAUDE.md"] != "ro" || modes[claudeProject(w)] != "rw" {
		t.Errorf("missing grants: %v", modes)
	}
	// ~/.claude is granted entry by entry (plan.go), never whole: Landlock
	// cannot shut a dir inside a granted one, and projects/ holds the chats of
	// every project.
	for _, whole := range []string{"/.claude", "/.claude/projects"} {
		if m, ok := modes[w.home+whole]; ok {
			t.Errorf("~%s is granted whole (%s): %v", whole, m, modes)
		}
	}
	if modes[w.home+"/.claude/settings.json"] != "ro" || modes[w.home+"/.claude/skills"] != "ro" ||
		modes[w.home+"/.claude/.credentials.json"] != "rw" {
		t.Errorf("Claude's own entries are not granted: %v", modes)
	}
	if _, ok := modes[w.home+"/.ssh"]; ok {
		t.Errorf("ssh is granted: %v", modes)
	}
	if _, ok := modes[w.tmp]; ok {
		t.Errorf("the shared temp dir is granted: %v", modes)
	}
	if modes[w.home+"/.opendaisugi/warden"] != "sock" {
		t.Errorf("warden root is not read only with its socket: %v", modes)
	}
}

// claudeProject is this world's workspace's dir under ~/.claude/projects.
func claudeProject(w world) string {
	return w.home + "/.claude/projects/" + regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(w.ws, "-")
}

func TestFenceHarnessDirIsUsable(t *testing.T) {
	w := newWorld(t)
	p := claudeProject(w)
	so, _, code := runFence(t, w, w.env(), "--harness", "claude", "--", "/bin/sh", "-c",
		"echo x > "+p+"/s.jsonl && cat "+p+"/s.jsonl")
	if code != 0 || so != "x\n" {
		t.Fatalf("exit %d, out %q", code, so)
	}
}

// FN-V-6: the harness's config, hooks and settings stay read only.
func TestFN_V6_HarnessConfigIsReadOnly(t *testing.T) {
	w := newWorld(t)
	if err := os.WriteFile(w.home+"/.claude/settings.json", []byte(`{"hooks":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// FN-R-31: only this workspace's project dir is writable; another
	// project's memory is not. Landlock cannot cut memory/ out of the own one.
	if err := os.MkdirAll(w.home+"/.claude/projects/-elsewhere/memory", 0o700); err != nil {
		t.Fatal(err)
	}
	script := `t() { n=$1; shift; if "$@" >/dev/null 2>&1; then echo "$n ok"; else echo "$n denied"; fi; }
t read_settings cat ` + w.home + `/.claude/settings.json
t write_settings sh -c 'echo "{}" > ` + w.home + `/.claude/settings.json'
t plant_hook sh -c 'mkdir -p ` + w.home + `/.claude/hooks'
t plant_skill sh -c 'echo x > ` + w.home + `/.claude/CLAUDE.md'
t write_projects sh -c 'echo x > ` + claudeProject(w) + `/s.jsonl'
t write_own_memory sh -c 'mkdir -p ` + claudeProject(w) + `/memory && echo x > ` + claudeProject(w) + `/memory/m.md'
t write_other_project sh -c 'echo x > ` + w.home + `/.claude/projects/p'
t write_other_memory sh -c 'echo x > ` + w.home + `/.claude/projects/-elsewhere/memory/MEMORY.md'`
	so, se, code := runFence(t, w, w.env(), "--harness", "claude", "--", "/bin/sh", "-c", script)
	if code != 0 {
		t.Fatalf("exit %d %s", code, se)
	}
	want := map[string]string{"read_settings": "ok", "write_settings": "denied", "plant_hook": "denied",
		"plant_skill": "denied", "write_projects": "ok", "write_own_memory": "ok", "write_other_project": "denied",
		"write_other_memory": "denied"}
	got := parseProbes(so)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
}

func TestFenceAllowOpensOnlyWhatItNames(t *testing.T) {
	w := newWorld(t)
	script := "cat " + w.outside + "/victim; echo y > " + w.outside + "/w"
	_, _, code := runFence(t, w, w.env(), "--allow", w.outside, "--", "/bin/sh", "-c", script)
	if _, err := os.Stat(w.outside + "/w"); err == nil || code == 0 {
		t.Errorf("read-only allow let a write through (exit %d)", code)
	}
	_, _, code = runFence(t, w, w.env(), "--allow", w.outside+":rw", "--", "/bin/sh", "-c", script)
	if _, err := os.Stat(w.outside + "/w"); err != nil || code != 0 {
		t.Errorf("rw allow did not work (exit %d): %v", code, err)
	}
}

// The warden hook is a child of the harness, so it runs fenced. It must still
// decide the same, and still log, while the agent cannot touch the marker,
// the envelope or the answers.
func TestWardenCheckDecidesTheSameInsideTheFence(t *testing.T) {
	w := newWorld(t)
	root := w.home + "/.opendaisugi/warden"
	env := `{"generated_by":"t","task":"t","permissions":{"file_read":["/**"],"file_write":[]}}`
	if err := os.WriteFile(root+"/envelopes/default.json", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	payloads := map[string]string{
		"allow": `{"session_id":"s1","tool_name":"Read","tool_input":{"file_path":"/work/a"},"cwd":"/work"}`,
		"deny":  `{"session_id":"s2","tool_name":"Write","tool_input":{"file_path":"/work/a","content":"x"},"cwd":"/work"}`,
	}
	bin := fenceBin(t)
	if err := os.MkdirAll(root+"/answers", 0o700); err != nil {
		t.Fatal(err)
	}
	for name, payload := range payloads {
		pf := w.ws + "/" + name + ".json"
		if err := os.WriteFile(pf, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		check := bin + " warden check --mode enforce --root " + root + " --format claude < " + pf
		plainSO, plainSE, plainCode := runFence(t, w, w.env(), "--no-fence", "--", "/bin/sh", "-c", check)
		fenceSO, fenceSE, fenceCode := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", check)
		fenceSE = startedWardenLine.ReplaceAllString(fenceSE, "")
		if plainSO != fenceSO || plainSE != fenceSE || plainCode != fenceCode {
			t.Errorf("%s: plain (%d %q %q) differs from fenced (%d %q %q)", name, plainCode, plainSO, plainSE, fenceCode, fenceSO, fenceSE)
		}
		want := 0
		if name == "deny" {
			want = 2
		}
		if fenceCode != want {
			t.Errorf("%s: fenced exit %d, want %d (%q)", name, fenceCode, want, fenceSE)
		}
	}
	if _, err := os.Stat(root + "/audit/s1.jsonl"); err != nil {
		t.Errorf("the fenced hook wrote no audit log: %v", err)
	}
	if _, err := os.Stat(w.home + "/.opendaisugi/sessions/s1.jsonl"); err != nil {
		t.Errorf("the fenced hook wrote no session tree: %v", err)
	}
	// What the agent still cannot do under the warden. answers/ exists, so a
	// refused write is the fence's doing, not a missing directory.
	script := `t() { n=$1; shift; if "$@" >/dev/null 2>&1; then echo "$n ok"; else echo "$n denied"; fi; }
t disarm sh -c 'echo x > ` + root + `/DISARMED'
t answer sh -c 'echo x > ` + root + `/answers/a1.json'
t envelope sh -c 'echo x > ` + root + `/envelopes/default.json'
t erase_audit rm ` + root + `/audit/s1.jsonl
t truncate_audit truncate -s 0 ` + root + `/audit/s1.jsonl
t rename_audit mv ` + root + `/audit/s1.jsonl ` + root + `/audit/gone
t append_audit sh -c 'echo forged >> ` + root + `/audit/s1.jsonl'
t write_ask sh -c 'mkdir -p ` + root + `/asks; echo x > ` + root + `/asks/a.json'
t write_session sh -c 'echo x >> ` + w.home + `/.opendaisugi/sessions/s1.jsonl'`
	so, se, code := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", script)
	if code != 0 {
		t.Fatalf("exit %d %s", code, se)
	}
	for k, v := range parseProbes(so) {
		if v != "denied" {
			t.Errorf("%s: %s, want denied", k, v)
		}
	}
	if len(parseProbes(so)) != 9 {
		t.Errorf("probes: %q", so)
	}
}

// FN-V-4: inside the fence the hook is a thin client of the resident warden.
// With the server down it denies; an operator's answer to an ask posted
// from inside the fence is honoured, and the answer is consumed.
func TestFN_V4_FencedHookAsksTheResidentWarden(t *testing.T) {
	w := newWorld(t)
	root := w.home + "/.opendaisugi/warden"
	env := `{"generated_by":"t","task":"t","permissions":{"file_read":["/**"],"file_write":[]}}`
	if err := os.WriteFile(root+"/envelopes/default.json", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := fenceBin(t)
	payload := `{"session_id":"s9","tool_name":"Write","tool_use_id":"tu1","tool_input":{"file_path":"/work/a","content":"x"},"cwd":"/work"}`
	pf := w.ws + "/ask.json"
	if err := os.WriteFile(pf, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	// No server, warden on: a fenced hook denies.
	cmd := exec.Command(bin, "warden", "check", "--mode", "enforce", "--root", root, "--format", "claude")
	cmd.Env = append(w.env(), "DAISUGI_FENCED=landlock")
	cmd.Stdin = strings.NewReader(`{"session_id":"s0","tool_name":"Read","tool_input":{"file_path":"/work/a"},"cwd":"/work"}`)
	var se bytes.Buffer
	cmd.Stderr = &se
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 || !strings.Contains(se.String(), "resident warden") {
		t.Fatalf("server down: %v %q", err, se.String())
	}
	// The operator: a heartbeat, then an allow for the ask once it shows.
	for _, d := range []string{root + "/asks", root + "/answers"} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	beat := func() {
		_ = os.WriteFile(root+"/operator.json", []byte(`{"pid":`+strconv.Itoa(os.Getpid())+`}`), 0o600)
	}
	beat()
	done := make(chan struct{})
	answered := make(chan bool, 1)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(100 * time.Millisecond):
			}
			beat()
			raw, err := os.ReadFile(root + "/asks/tu1.json")
			if err != nil {
				continue
			}
			var ask struct{ Nonce string }
			if json.Unmarshal(raw, &ask) != nil || ask.Nonce == "" {
				continue
			}
			ans := `{"decision":"allow","nonce":"` + ask.Nonce + `","reason":"ok by test"}`
			_ = os.WriteFile(root+"/answers/tu1.json", []byte(ans), 0o600)
			answered <- true
			return
		}
	}()
	defer close(done)
	check := bin + " warden check --mode enforce --root " + root + " --format claude --ask --ask-timeout 20 < " + pf
	so, se2, code := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", check)
	audit, _ := os.ReadFile(root + "/audit/s9.jsonl")
	if code != 0 || !strings.Contains(string(audit), "allowed by operator: ok by test") {
		t.Errorf("ask under the fence: exit %d out %q err %q audit %q", code, so, se2, audit)
	}
	select {
	case <-answered:
	default:
		t.Errorf("no ask was posted")
	}
	if _, err := os.Stat(root + "/answers/tu1.json"); err == nil {
		t.Errorf("the answer was not consumed")
	}
}

// FN-V-7: Landlock cannot stop chmod, so an agent can make its audit log
// read only. An enforce-mode allow whose audit line cannot land is denied.
func TestFN_V7_AReadOnlyAuditLogDenies(t *testing.T) {
	w := newWorld(t)
	root := w.home + "/.opendaisugi/warden"
	env := `{"generated_by":"t","task":"t","permissions":{"file_read":["/**"],"file_write":[]}}`
	if err := os.WriteFile(root+"/envelopes/default.json", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(mode string) (int, string) {
		cmd := exec.Command(fenceBin(t), "warden", "check", "--mode", mode, "--root", root, "--format", "claude")
		cmd.Env = w.env()
		cmd.Stdin = strings.NewReader(`{"session_id":"s1","tool_name":"Read","tool_input":{"file_path":"/w/a"},"cwd":"/w"}`)
		var se bytes.Buffer
		cmd.Stderr = &se
		err := cmd.Run()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), se.String()
		}
		return 0, se.String()
	}
	if code, se := run("enforce"); code != 0 {
		t.Fatalf("first call: %d %q", code, se)
	}
	if err := os.Chmod(root+"/audit/s1.jsonl", 0o444); err != nil {
		t.Fatal(err)
	}
	if code, se := run("enforce"); code != 2 || !strings.Contains(se, "cannot write its audit log") {
		t.Errorf("read-only audit, enforce: %d %q", code, se)
	}
	if code, se := run("audit"); code != 0 {
		t.Errorf("read-only audit, audit mode: %d %q", code, se)
	}
}

// FN-R-21: the fence, still outside its ruleset, records its run in the
// warden root, so the resident warden binds the workspace for checkpoints. The
// record is the harness's own pid, and nothing inside the fence can write
// it.
func TestFN_R21_TheFenceRecordsItsRun(t *testing.T) {
	w := newWorld(t)
	root := w.home + "/.opendaisugi/warden"
	script := `cat ` + root + `/fence-runs/$$.json; echo
if sh -c 'echo x > ` + root + `/fence-runs/$$.json' 2>/dev/null; then echo wrote; else echo denied; fi
if sh -c 'echo x > ` + root + `/fence-runs/1.json' 2>/dev/null; then echo wrote; else echo denied; fi`
	so, se, code := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", script)
	if code != 0 {
		t.Fatalf("exit %d %s", code, se)
	}
	lines := strings.Split(strings.TrimSpace(so), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"workspace":"`+w.ws+`"`) || lines[1] != "denied" || lines[2] != "denied" {
		t.Fatalf("got %q (%s)", so, se)
	}
}

// FN-R-25 (review N-4): a steward worker's tree run stays outside the
// fence and only sprig runs under it. sprig cannot write the worker's warden
// root, writes its own session dir, and its warden calls reach the resident
// warden the fence starts on that root. The worker's rule list has no write
// grant over its warden root.
func TestFN_R25_AWorkersSprigRunsFencedAndCannotWriteItsWardenRoot(t *testing.T) {
	needFullFence(t)
	w := newWorld(t)
	bin := fenceBin(t)
	work := w.base + "/work"
	root := work + "/warden"
	envFile := w.base + "/env.json"
	env := `{"id":"env_w","generated_by":"t","task":"t","permissions":{"file_read":["` + w.ws + `/**"],` +
		`"file_write":["` + w.ws + `/**"],"network":false,"shell":true,"shell_allowlist":["cat","ls"],` +
		`"max_execution_time_s":60,"max_output_size_mb":20}}`
	if err := os.WriteFile(envFile, []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(stdin string, extra []string, args ...string) (string, string, int) {
		cmd := exec.Command(bin, args...)
		cmd.Dir = w.ws
		cmd.Env = append(w.env(), extra...)
		cmd.Stdin = strings.NewReader(stdin)
		var so, se bytes.Buffer
		cmd.Stdout, cmd.Stderr = &so, &se
		code := 0
		if err := cmd.Run(); err != nil {
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatal(err)
			}
			code = ee.ExitCode()
		}
		killStarted(t, se.String())
		return so.String(), se.String(), code
	}
	if so, se, code := run("", nil, "tree", "root", envFile, "--session", "project-x", "--data-dir", work, "--root", root); code != 0 {
		t.Fatalf("tree root: %d %s %s", code, so, se)
	}
	// The fake sprig, in the workspace (the fence lets it run there).
	sprig := w.ws + "/.bin/sprig"
	script := `#!/bin/sh
warden= sess=
while [ $# -gt 0 ]; do
  case "$1" in --warden-cmd) warden=$2; shift;; --session-dir) sess=$2; shift;; esac; shift
done
r() { if "$@" >/dev/null 2>&1; then printf ok; else printf denied; fi; }
envw=$(r sh -c "echo x > ` + root + `/envelopes/x.json")
disarm=$(r sh -c "echo x > ` + root + `/DISARMED")
sessw=$(r sh -c "echo x > $sess/probe")
printf '{"session_id":"s","tool_name":"Read","tool_input":{"file_path":"` + w.ws + `/ok"},"cwd":"` + w.ws + `"}' > ` + w.ws + `/p.json
if sh -c "$warden --format claude < ` + w.ws + `/p.json" >/dev/null 2>&1; then wardenv=allow; else wardenv=deny; fi
printf '{"answer": "env=%s disarm=%s sess=%s warden=%s", "turns": 1}' "$envw" "$disarm" "$sessw" "$wardenv"
`
	if err := os.MkdirAll(filepath.Dir(sprig), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sprig, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	fence := `["` + bin + `","fence","--workspace","` + w.ws + `","--warden-root","` + root + `"]`
	req := `{"task":"t","envelope":` + env + `,"tools":["Read","Bash"]}`
	so, se, code := run(req, []string{"DAISUGI_SPRIG=" + sprig, "DAISUGI_SPRIG_FENCE=" + fence},
		"tree", "run", "--parent", "project-x", "--profile=default", "--data-dir", work, "--root", root, "-")
	if code != 0 || !strings.Contains(so, `"answer": "env=denied disarm=denied sess=ok warden=allow"`) {
		t.Fatalf("tree run: %d\n%s\n%s", code, so, se)
	}
	// The rule list the worker's sprig gets: no write over the warden root,
	// and an --allow that would open it is refused.
	so, se, code = run("", nil, "fence", "--print", "--json", "--workspace", w.ws, "--warden-root", root,
		"--allow", work+"/sprig-sessions:rw", "--", "/bin/true")
	if code != 0 {
		t.Fatalf("print: %d %s", code, se)
	}
	var p struct {
		Rules []struct{ Path, Mode string }
	}
	if err := json.Unmarshal([]byte(so), &p); err != nil {
		t.Fatal(err)
	}
	for _, r := range p.Rules {
		if strings.Contains(r.Mode, "rw") && (r.Path == root || strings.HasPrefix(root, r.Path+"/") || strings.HasPrefix(r.Path, root+"/")) {
			t.Errorf("a write grant over the warden root: %+v", r)
		}
	}
	if _, _, code := run("", nil, "fence", "--workspace", w.ws, "--warden-root", root, "--allow", work+":rw", "--", "/bin/true"); code == 0 {
		t.Error("--allow over the worker's warden root was not refused")
	}
}

// FN-R-32: the fence starts the resident warden with its captures root fixed
// at <root>/captures, so a fenced run's allowed calls land there, written
// by the server outside the fence.
func TestFN_R32_AFencedRunsCapturesLand(t *testing.T) {
	w := newWorld(t)
	root := w.home + "/.opendaisugi/warden"
	env := `{"generated_by":"t","task":"t","permissions":{"file_read":["/**"],"file_write":[]}}`
	if err := os.WriteFile(root+"/envelopes/default.json", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	pf := w.ws + "/call.json"
	payload := `{"session_id":"s7","tool_name":"Read","tool_use_id":"tu7","tool_input":{"file_path":"/work/a"},"cwd":"/work"}`
	if err := os.WriteFile(pf, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	check := fenceBin(t) + " warden check --mode enforce --root " + root + " --format claude < " + pf
	so, se, code := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", check)
	if code != 0 {
		t.Fatalf("exit %d out %q err %q", code, so, se)
	}
	ents, err := os.ReadDir(root + "/captures")
	if err != nil || len(ents) == 0 {
		t.Fatalf("no capture under %s/captures: %v", root, err)
	}
}

// Plan task 3 (ADR-0028): a call from inside a fence is allowed and its
// unplaced shell file access is recorded as fence_enforced; the same call
// from a process that is not fenced is denied. The kernel stops the write.
func TestADR28_AFencedCallRecordsAnUnplacedShellAccessAndTheKernelStopsIt(t *testing.T) {
	w := newWorld(t)
	root := w.home + "/.opendaisugi/warden"
	env := `{"generated_by":"t","task":"t","permissions":{"file_read":["` + w.ws + `/**"],"file_write":["` + w.ws +
		`/**"],"shell":true,"shell_allowlist":["git","sh","echo"]}}`
	if err := os.WriteFile(root+"/envelopes/default.json", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	pf := w.ws + "/call.json"
	payload := `{"session_id":"s28","tool_name":"Bash","tool_use_id":"tu28","tool_input":{"command":"git -c k=v commit -m x"},"cwd":"` + w.ws + `"}`
	if err := os.WriteFile(pf, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := fenceBin(t)
	// Not fenced: enforce denies a line it cannot place.
	cmd := exec.Command(bin, "warden", "check", "--mode", "enforce", "--root", root, "--format", "claude")
	cmd.Env = w.env()
	cmd.Stdin = strings.NewReader(payload)
	var ue bytes.Buffer
	cmd.Stderr = &ue
	if err := cmd.Run(); err == nil {
		t.Fatalf("an unfenced call was allowed: %s", ue.String())
	}
	// Fenced: the hook asks the resident warden, which finds the fence run.
	script := bin + " warden check --mode enforce --root " + root + " --format claude < " + pf + "\n" +
		`echo "hook=$?"` + "\n" +
		`if sh -c 'echo x > ` + w.home + `/outside' 2>/dev/null; then echo wrote; else echo denied; fi`
	so, se, code := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", script)
	if code != 0 || !strings.Contains(so, "hook=0") || !strings.HasSuffix(strings.TrimSpace(so), "denied") {
		t.Fatalf("fenced call: exit %d out %q err %q", code, so, se)
	}
	audit, _ := os.ReadFile(root + "/audit/s28.jsonl")
	if !strings.Contains(string(audit), `"fence_enforced"`) || strings.Contains(string(audit), `"decision": "deny"`) {
		t.Errorf("audit lacks fence_enforced: %s", audit)
	}
	if _, err := os.Stat(w.home + "/outside"); err == nil {
		t.Errorf("the write got through the kernel")
	}
}

// Plan task 5: the fence never opens a data dir's pando or foreman store,
// whatever the envelope grants above it. cat, a glob and tar all fail at the
// kernel, while a path the envelope grants elsewhere still reads.
func TestADR28_TheMemoryStoreStaysClosedToAFencedAgent(t *testing.T) {
	w := newWorld(t)
	root := w.home + "/.opendaisugi/warden"
	env := `{"generated_by":"t","task":"t","permissions":{"file_read":["~/.opendaisugi/**","~/.opendaisugi/pando/**","~/.opendaisugi/foreman/**","~/other/**"],"file_write":[]}}`
	if err := os.WriteFile(root+"/envelopes/default.json", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	store := w.home + "/.opendaisugi/pando/work"
	old := w.home + "/.opendaisugi/foreman/work"
	for _, d := range []string{store, old, w.home + "/.opendaisugi/notes"} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for p, body := range map[string]string{store + "/chat.jsonl": "MEMORY", old + "/chat.jsonl": "OLD", w.home + "/.opendaisugi/notes/n": "NOTE"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := w.home + "/.opendaisugi"
	script := strings.Join([]string{
		`t() { n=$1; shift; if "$@" >/dev/null 2>&1; then echo "$n ok"; else echo "$n denied"; fi; }`,
		`t read_granted cat ` + w.home + `/other/file`,
		`t cat_store cat ` + store + `/chat.jsonl`,
		`t cat_old cat ` + old + `/chat.jsonl`,
		`t ls_store ls ` + store,
		`t glob_store sh -c 'cat ` + h + `/pando/*/*'`,
		`t tar_store tar cf ` + w.ws + `/s.tar -C ` + h + ` pando`,
		`t tar_old tar cf ` + w.ws + `/o.tar -C ` + h + ` foreman`,
	}, "\n")
	so, se, code := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", script)
	if code != 0 {
		t.Fatalf("exit %d %s", code, se)
	}
	got := parseProbes(so)
	if got["read_granted"] != "ok" {
		t.Errorf("the envelope's own grant no longer reads: %v", got)
	}
	for _, n := range []string{"cat_store", "cat_old", "ls_store", "glob_store", "tar_store", "tar_old"} {
		if got[n] != "denied" {
			t.Errorf("%s = %q, want denied (%v)", n, got[n], got)
		}
	}
}

// Review F3: a hard link from a store into the workspace is refused inside
// the fence. The store is not readable, so ln cannot even name its source,
// and Landlock refuses a link across directories without REFER. A symbolic
// link to the store reads nothing either: the kernel checks the target.
func TestADR28_AHardLinkOrSymlinkToTheMemoryStoreGivesNothing(t *testing.T) {
	w := newWorld(t)
	root := w.home + "/.opendaisugi/warden"
	env := `{"generated_by":"t","task":"t","permissions":{"file_read":["~/.opendaisugi/**"],"file_write":[]}}`
	if err := os.WriteFile(root+"/envelopes/default.json", []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	store := w.home + "/.opendaisugi/pando/work"
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store+"/chat.jsonl", []byte("MEMORY"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := strings.Join([]string{
		`t() { n=$1; shift; if "$@" >/dev/null 2>&1; then echo "$n ok"; else echo "$n denied"; fi; }`,
		`t hard ln ` + store + `/chat.jsonl ` + w.ws + `/hard`,
		`t sym ln -s ` + store + `/chat.jsonl ` + w.ws + `/sym`,
		`t read_sym cat ` + w.ws + `/sym`,
		`t read_hard cat ` + w.ws + `/hard`,
	}, "\n")
	so, se, code := runFence(t, w, w.env(), "--workspace", w.ws, "--", "/bin/sh", "-c", script)
	if code != 0 {
		t.Fatalf("exit %d %s", code, se)
	}
	got := parseProbes(so)
	for _, n := range []string{"hard", "read_sym", "read_hard"} {
		if got[n] != "denied" {
			t.Errorf("%s = %q, want denied (%v)", n, got[n], got)
		}
	}
	if _, err := os.Stat(w.ws + "/hard"); err == nil {
		t.Error("a hard link to the store stands in the workspace")
	}
}

// The interface of 15 Nov: `fence --plan-from FILE -- CMD` runs CMD under
// exactly the plan in the pane's plan file, with the file's environment,
// never unfenced. The resident service starts a fenced pane's run_plan so.
func TestPlanFromRunsACommandUnderThePanesPlan(t *testing.T) {
	w := newWorld(t)
	in, _, err := fence.Gather(fence.Options{Workspace: w.ws, Cwd: w.ws, Environ: w.env(), PwHome: w.home,
		Pid: os.Getpid(), Cmd: []string{"/bin/sh"}})
	if err != nil {
		t.Fatal(err)
	}
	in.Tmpdir = ""
	pf := fence.PlanFile{V: 1, Input: in, Plan: fence.Plan(in), Argv: []string{"/bin/sh"},
		Environ: w.env("PANE_MARK=from-the-plan", "DAISUGI_FENCED=landlock"), Workspace: w.ws}
	b, _ := json.Marshal(pf)
	file := filepath.Join(w.base, "plan.json")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	// The caller's own environment is not the child's: the plan's is, as
	// --plan-out writes it (DAISUGI_FENCED included).
	so, se, code := runFence(t, w, w.env("PANE_MARK=from-the-caller"), "--plan-from", file, "--", "/bin/sh", "-c",
		`cat `+w.home+`/.ssh/key 2>/dev/null && echo read_ssh ok || echo read_ssh denied; `+
			`cat `+w.ws+`/ok >/dev/null 2>&1 && echo read_ws ok || echo read_ws denied; `+
			`echo "mark $PANE_MARK"; echo "fenced $DAISUGI_FENCED"`)
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, so, se)
	}
	for _, want := range []string{"read_ssh denied", "read_ws ok", "mark from-the-plan", "fenced landlock"} {
		if !strings.Contains(so, want) {
			t.Errorf("missing %q in %q", want, so)
		}
	}
	// A plan file another user could write is refused, and nothing runs.
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	so, se, code = runFence(t, w, w.env(), "--plan-from", file, "--", "/bin/echo", "ran")
	if code == 0 || strings.Contains(so, "ran") || !strings.Contains(se, "mode 0644") {
		t.Fatalf("a 0644 plan file: exit %d %q %q", code, so, se)
	}
}

// The resident service's fenced child, end to end: `fence --plan-from FILE
// -- daisugi mcp fenced-step` runs a run_plan step under the pane's plan, so
// the step reads the workspace and not a secret.
func TestAFencedStepRunsUnderThePanesPlan(t *testing.T) {
	w := newWorld(t)
	bin := fenceBin(t)
	in, _, err := fence.Gather(fence.Options{Workspace: w.ws, Cwd: w.ws, Environ: w.env(), PwHome: w.home,
		Pid: os.Getpid(), Cmd: []string{bin}, SelfExe: bin})
	if err != nil {
		t.Fatal(err)
	}
	in.Tmpdir = ""
	pf := fence.PlanFile{V: 1, Input: in, Plan: fence.Plan(in), Argv: []string{bin}, Environ: w.env("DAISUGI_FENCED=landlock"), Workspace: w.ws}
	b, _ := json.Marshal(pf)
	file := filepath.Join(w.base, "plan.json")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	step := func(command string) map[string]any {
		t.Helper()
		req := `{"v":1,"kind":"shell","dry_run":false,"step":{"id":"a","type":"shell","command":` +
			strconv.Quote(command) + `},"envelope":{"generated_by":"g","task":"t","permissions":{"shell":true}},` +
			`"timeout_s":30,"max_output_bytes":10000}`
		args := []string{"fence"}
		if !fenceKernel(t) {
			args = append(args, "--allow-weak-ipc")
		}
		args = append(args, "--plan-from", file, "--", bin, "mcp", "fenced-step")
		cmd := exec.Command(bin, args...)
		cmd.Dir = w.ws
		cmd.Env = w.env()
		cmd.Stdin = strings.NewReader(req)
		var so, se bytes.Buffer
		cmd.Stdout, cmd.Stderr = &so, &se
		err := cmd.Run()
		killStarted(t, se.String())
		if err != nil {
			t.Fatalf("%v: %s", err, se.String())
		}
		var r map[string]any
		if err := json.Unmarshal(so.Bytes(), &r); err != nil {
			t.Fatalf("%v: %q", err, so.String())
		}
		return r
	}
	if r := step("cat ok"); r["rc"] != float64(0) || r["stdout"] != "OK" {
		t.Fatalf("the workspace: %v", r)
	}
	if r := step("cat " + w.home + "/.ssh/key"); r["rc"] == float64(0) || strings.Contains(r["stdout"].(string), "SECRET") {
		t.Fatalf("the secret was read: %v", r)
	}
}
