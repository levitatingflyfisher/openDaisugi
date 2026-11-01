package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"daisugi-verify/allotment"
)

// The run's half of the run book (ADR-0035): run reads its own scope's
// memory peak and kills at the cap while the command runs, and tells the
// ledger at release.

// jobScope is the leaf of a cgroup that is a job's own scope: the one
// systemd-run makes (allotment-<holder>-<pid>.scope) or the one scope.join
// makes in the pane sandbox (allot-<epoch>-<token>.scope).
var jobScope = regexp.MustCompile(`^allot(ment)?-[A-Za-z0-9-]+\.scope$`)

// allotScopeUsage reads the memory peak (MB) and the kills at the cap of
// the job scope pid runs in. ok is false when pid is in no job scope. A
// test replaces it.
var allotScopeUsage = func(pid int) (peakMB, oomKills int, ok bool) {
	return readScopeUsage("/proc", "/sys/fs/cgroup", pid)
}

// readScopeUsage is allotScopeUsage under other roots.
func readScopeUsage(procRoot, cgroupRoot string, pid int) (peakMB, oomKills int, ok bool) {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return 0, 0, false
	}
	path := ""
	for _, line := range strings.Split(string(b), "\n") {
		if p, found := strings.CutPrefix(line, "0::"); found {
			path = p
		}
	}
	if path == "" || !jobScope.MatchString(filepath.Base(path)) {
		return 0, 0, false
	}
	dir := filepath.Join(cgroupRoot, filepath.Clean("/"+path))
	raw, err := os.ReadFile(filepath.Join(dir, "memory.peak"))
	if err != nil {
		return 0, 0, false
	}
	bytes, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if ev, err := os.ReadFile(filepath.Join(dir, "memory.events")); err == nil {
		for _, line := range strings.Split(string(ev), "\n") {
			if v, found := strings.CutPrefix(line, "oom_kill "); found {
				oomKills, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
	}
	return int((bytes + 1<<20 - 1) >> 20), oomKills, true
}

// scopeWatch keeps the largest reading of a job's scope while it runs.
// The peak is the kernel's own high mark, so the last reading is the run's
// peak up to one tick; the kills only rise.
type scopeWatch struct {
	pid      int
	peakMB   int
	oomKills int
	seen     bool
}

func (w *scopeWatch) read() {
	if w == nil {
		return
	}
	if peak, kills, ok := allotScopeUsage(w.pid); ok {
		w.peakMB, w.oomKills, w.seen = max(w.peakMB, peak), max(w.oomKills, kills), true
	}
}

// report is the run's report for the ledger, or nil when the scope was
// never read.
func (w *scopeWatch) report(kind string, waitErr error) *allotment.RunReport {
	if w == nil || !w.seen || kind == "" || w.peakMB <= 0 {
		return nil
	}
	return &allotment.RunReport{Kind: kind, PeakMB: w.peakMB, End: allotRunEnd(waitErr, w.oomKills)}
}

// allotRunEnd is how a run ended: at the cap when the kernel killed
// anything in its scope for memory, even when the command then exited by
// itself (go test exits 1 when its linker is killed); by a signal when the
// command was stopped; else by itself, whatever its exit code.
func allotRunEnd(waitErr error, oomKills int) allotment.RunEnd {
	if oomKills > 0 {
		return allotment.EndCap
	}
	if waitErr == nil {
		return allotment.EndSelf
	}
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return allotment.EndSignal
		}
		return allotment.EndSelf
	}
	return allotment.EndSignal
}

// allotGrantsCmd prints the run book (ADR-0035).
func (e *Env) allotGrantsCmd(cfg allotment.Config, args []string) error {
	asJSON := false
	for _, a := range args {
		if a != "--json" {
			return e.allotmentUsage()
		}
		asJSON = true
	}
	var book allotment.GrantsReply
	err := e.allotmentClient(cfg, "").Call(context.Background(), "allotment.grants", struct{}{}, &book)
	switch {
	case errors.Is(err, allotment.ErrNoArbiter):
		e.out("%s\n", noAllotArbiter)
		return nil
	case err != nil:
		return e.allotFail(err)
	case book.Refused != nil:
		return e.allotFail(fmt.Errorf("%s", book.Refused.Message))
	}
	if asJSON {
		b, err := json.Marshal(book)
		if err != nil {
			return e.allotFail(err)
		}
		e.out("%s\n", b)
		return nil
	}
	if len(book.Kinds) == 0 {
		e.out("No run has reported yet. A run of --ram auto or --ram SIZE reports at its end.\n")
		return nil
	}
	e.out("%-28s %5s %10s %10s  %s\n", "KIND", "RUNS", "PEAK", "GRANT", "NOTE")
	for _, k := range book.Kinds {
		var notes []string
		if k.Natural < 3 {
			notes = append(notes, "too few runs: the table's size")
		}
		if k.Killed > 0 {
			notes = append(notes, fmt.Sprintf("%d killed at the cap", k.Killed))
		}
		peak := "-"
		if k.PeakMB > 0 {
			peak = fmt.Sprintf("%d MB", k.PeakMB)
		}
		// With too few runs and no kill, --ram auto takes the kind's own
		// table size, which the ledger does not know.
		grant := fmt.Sprintf("%d MB", k.GrantMB)
		if k.Natural < 3 && k.Killed == 0 {
			grant = "table"
		}
		e.out("%-28s %5d %10s %10s  %s\n", k.Kind, k.Runs, peak, grant, strings.Join(notes, "; "))
	}
	return nil
}

// allotRepo is the name of the repository dir is in, for the kind of a
// run (ADR-0035): the base name of remote.origin.url without ".git",
// which every clone and worktree of one repo shares; with no origin, the
// base name of the folder that holds the git dir its worktrees share;
// outside a repo, or with no git, "". Only a hash of it is kept.
func allotRepo(git, dir string) string {
	if git == "" {
		return ""
	}
	out := func(args ...string) string {
		cmd := exec.Command(git, append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		b, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	common := out("rev-parse", "--path-format=absolute", "--git-common-dir")
	if common == "" {
		return ""
	}
	if url := out("config", "--get", "remote.origin.url"); url != "" {
		name := strings.TrimSuffix(strings.TrimRight(url, "/"), ".git")
		if i := strings.LastIndexAny(name, "/:"); i >= 0 {
			name = name[i+1:]
		}
		if name != "" {
			return name
		}
	}
	return filepath.Base(filepath.Dir(common))
}
