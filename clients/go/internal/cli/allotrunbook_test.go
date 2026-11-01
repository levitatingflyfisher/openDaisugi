package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/allotment"
)

// ADR-0035: run measures its scope and tells the ledger at release, and
// --ram auto asks the ledger for the grant of the kind of job.

// fakeSystemdRun is a stand-in for systemd-run that runs what follows
// "--": a test never makes a real scope.
func fakeSystemdRun(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "systemd-run"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// withScopeUsage makes the scope read give peakMB and oomKills.
func withScopeUsage(t *testing.T, peakMB, oomKills int) {
	t.Helper()
	old := allotScopeUsage
	allotScopeUsage = func(int) (int, int, bool) { return peakMB, oomKills, true }
	t.Cleanup(func() { allotScopeUsage = old })
}

func TestRAMAutoAsksTheLedgerForTheGrantOfTheKind(t *testing.T) {
	a := newAllotArbiter(t, func(cmd string, n int) any {
		if cmd == "allotment.grant" {
			return allotment.GrantReply{MB: 1536, Runs: 4}
		}
		return grantThenHeld(cmd, n)
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + t.TempDir()}, "run", "--ram", "auto", "--",
		filepath.Join(dir, "go"), "test", "./...")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	g := a.last("allotment.grant")
	// PATH has no git, so the kind has no repo part.
	want := allotment.KindOf([]string{filepath.Join(dir, "go"), "test", "./..."}, "")
	if g == nil || g["kind"] != want || !strings.HasPrefix(want, "go test #") || g["fallback_mb"] != float64(4096) {
		t.Fatalf("the grant request was %v", g)
	}
	if c := a.last("allotment.claim"); c["gpu"] != "ram" || c["vram_mb"] != float64(1536) {
		t.Fatalf("the claim was %v, want the learned 1536", c)
	}
}

func TestANamedSizeDoesNotAskTheLedger(t *testing.T) {
	a := newAllotArbiter(t, grantThenHeld)
	// No systemd-run on PATH: a test never makes a real scope.
	if code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + t.TempDir()}, "run", "--ram", "3G", "--", "/bin/sh", "-c", "exit 0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if a.count("allotment.grant") != 0 {
		t.Fatal("--ram 3G asked the ledger for a grant")
	}
	if c := a.last("allotment.claim"); c["vram_mb"] != float64(3072) {
		t.Fatalf("the claim was %v", c)
	}
}

func TestRunTellsTheLedgerItsPeakAndHowItEnded(t *testing.T) {
	for _, c := range []struct {
		name     string
		script   string
		oomKills int
		code     int
		end      string
	}{
		{"exit 0", "exit 0", 0, 0, "self"},
		{"a failing test is still a natural end", "exit 1", 0, 1, "self"},
		// go test ./... on 12 November: the linker died at the cap and go
		// test itself exited 1.
		{"a kill at the cap inside", "exit 1", 1, 1, "cap"},
	} {
		t.Run(c.name, func(t *testing.T) {
			withScopeUsage(t, 812, c.oomKills)
			a := newAllotArbiter(t, grantThenHeld)
			path := fakeSystemdRun(t) + ":/usr/bin:/bin"
			code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + path},
				"run", "--ram", "2G", "--", "/bin/sh", "-c", c.script)
			if code != c.code {
				t.Fatalf("exit %d: %s", code, errb)
			}
			rel := a.last("allotment.release")
			run, _ := rel["run"].(map[string]any)
			// The run finds git on its PATH and names the repo it runs in.
			gitBin, _ := lookIn(path, "git")
			cwd, _ := os.Getwd()
			kind := allotment.KindOf([]string{"/bin/sh", "-c", c.script}, allotRepo(gitBin, cwd))
			if run == nil || run["kind"] != kind || run["peak_mb"] != float64(812) || run["end"] != c.end {
				t.Fatalf("the release was %v", rel)
			}
		})
	}
}

func TestARunWithNoScopeReportsNothing(t *testing.T) {
	withScopeUsage(t, 812, 0)
	a := newAllotArbiter(t, grantThenHeld)
	// No systemd-run on PATH: the job has no scope of its own to measure.
	// PATH holds an empty folder only: /usr/bin has the real systemd-run,
	// and a test never makes a real scope.
	if code, _, errb := allotRun(t, "", a.path, []string{"PATH=" + t.TempDir()},
		"run", "--ram", "2G", "--", "/bin/sh", "-c", "exit 0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if rel := a.last("allotment.release"); rel == nil || rel["run"] != nil {
		t.Fatalf("the release was %v", rel)
	}
}

func TestTheScopeIsReadFromTheChildsCgroup(t *testing.T) {
	proc, cg := t.TempDir(), t.TempDir()
	scope := "/user.slice/user-1000.slice/user@1000.service/app.slice/allotment-go-42.scope"
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(proc, "42"), 0o755))
	must(os.WriteFile(filepath.Join(proc, "42", "cgroup"), []byte("0::"+scope+"\n"), 0o644))
	must(os.MkdirAll(filepath.Join(cg, scope), 0o755))
	must(os.WriteFile(filepath.Join(cg, scope, "memory.peak"), []byte("851443712\n"), 0o644))
	must(os.WriteFile(filepath.Join(cg, scope, "memory.events"),
		[]byte("low 0\nhigh 0\nmax 3\noom 1\noom_kill 1\noom_group_kill 0\n"), 0o644))
	peak, kills, ok := readScopeUsage(proc, cg, 42)
	if !ok || peak != 812 || kills != 1 {
		t.Fatalf("read peak %d MB, %d kills, ok %v", peak, kills, ok)
	}
	// A pane's own scope is not the job's: nothing is read.
	must(os.WriteFile(filepath.Join(proc, "42", "cgroup"), []byte("0::/user.slice/coppice-pane-7.scope\n"), 0o644))
	if _, _, ok := readScopeUsage(proc, cg, 42); ok {
		t.Fatal("a scope that is not the job's was read")
	}
}

func TestHowARunEnded(t *testing.T) {
	signaled := exec.Command("/bin/sh", "-c", "kill -9 $$").Run()
	exited := exec.Command("/bin/sh", "-c", "exit 3").Run()
	for _, c := range []struct {
		err   error
		kills int
		want  allotment.RunEnd
	}{
		{nil, 0, allotment.EndSelf},
		{exited, 0, allotment.EndSelf},
		{signaled, 0, allotment.EndSignal},
		{signaled, 1, allotment.EndCap},
		{exited, 2, allotment.EndCap},
		{errors.New("wait failed"), 0, allotment.EndSignal},
	} {
		if got := allotRunEnd(c.err, c.kills); got != c.want {
			t.Errorf("allotRunEnd(%v, %d) = %s, want %s", c.err, c.kills, got, c.want)
		}
	}
}

func TestGrantsPrintsTheRunBook(t *testing.T) {
	a := newAllotArbiter(t, func(cmd string, n int) any {
		if cmd == "allotment.grants" {
			return allotment.GrantsReply{Kinds: []allotment.KindGrant{
				{Kind: "go test", Runs: 5, Natural: 4, Killed: 1, PeakMB: 1180, GrantMB: 4096},
				{Kind: "pytest", Runs: 2, Natural: 2, PeakMB: 300, GrantMB: 5120},
			}}
		}
		return grantThenHeld(cmd, n)
	})
	code, out, errb := allotRun(t, "", a.path, nil, "grants")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	for _, want := range []string{"KIND", "go test", "1180 MB", "4096 MB", "1 killed at the cap",
		"pytest", "too few runs: the table's size"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	code, out, _ = allotRun(t, "", a.path, nil, "grants", "--json")
	if code != 0 || !strings.Contains(out, `"grant_mb":4096`) {
		t.Fatalf("exit %d, json %s", code, out)
	}
	// With no arbiter it says so, as status does.
	if code, out, _ := allotRun(t, "", "", nil, "grants"); code != 0 || out == "" {
		t.Fatalf("no arbiter: exit %d, %q", code, out)
	}
}

// The repo of a run, for its kind: the name of origin, which every clone
// and worktree of one repo shares; with no origin, the folder that holds
// the git dir all its worktrees share; outside a repo, nothing.
func TestTheRepoOfARunIsItsOriginsName(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	base := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(git, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	big := filepath.Join(base, "big")
	small := filepath.Join(base, "small")
	for _, d := range []string{big, small} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		run(d, "init", "-q")
		run(d, "commit", "-q", "--allow-empty", "-m", "x")
	}
	run(big, "remote", "add", "origin", "/srv/git/openDaisugi.git")
	clone := filepath.Join(base, "lead-clone")
	run(base, "clone", "-q", "--shared", big, clone)
	tree := filepath.Join(base, "big-tree")
	run(big, "worktree", "add", "-q", tree)

	if got := allotRepo(git, filepath.Join(big)); got != "openDaisugi" {
		t.Fatalf("the repo with an origin is %q", got)
	}
	if got := allotRepo(git, tree); got != "openDaisugi" {
		t.Fatalf("its worktree is %q", got)
	}
	// A clone's origin is the repo it came from, by path.
	if got := allotRepo(git, clone); got != "big" {
		t.Fatalf("the clone of big is %q", got)
	}
	if got := allotRepo(git, small); got != "small" {
		t.Fatalf("a repo with no origin is %q, want the folder of its git dir", got)
	}
	if got := allotRepo(git, base); got != "" {
		t.Fatalf("outside a repo the repo is %q", got)
	}
	if got := allotRepo("", big); got != "" {
		t.Fatalf("with no git the repo is %q", got)
	}
}
