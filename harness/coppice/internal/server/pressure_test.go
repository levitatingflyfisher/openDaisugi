package server

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/pane"
)

// An order of loss, first to last.
var ownersOrder = []string{"Ash", "the security review", "Birch", "Pine", "Maple", "Hermes", "Alder", "Hazel", "Sumac", "Larch", "Cedar", "Yew"}

func TestTheNewestHeavyJobGoesFirstAndNeverItsPane(t *testing.T) {
	t0 := time.Unix(1000, 0)
	jobs := []shedJob{
		{cgroup: "/cg/run-old.scope", pane: "w1:p2", created: t0},
		{cgroup: "/cg/run-new.scope", pane: "w1:p1", created: t0.Add(time.Minute)},
	}
	panes := []shedPane{
		{id: "w1:p1", label: "Ash", curMB: 9000, highMB: 4000, cgroup: "/cg/ash.scope"},
		{id: "w1:p2", label: "Yew", curMB: 300, cgroup: "/cg/yew.scope"},
	}
	v, ok := pickVictim(jobs, panes, ownersOrder)
	if !ok || v.kind != "job" || v.cgroup != "/cg/run-new.scope" || v.pane != "w1:p1" {
		t.Fatalf("victim = %+v, %v; want the newest job", v, ok)
	}
}

func TestWithNoJobThePaneOverItsOwnCapGoesBeforeTheOrder(t *testing.T) {
	panes := []shedPane{
		{id: "w1:p1", label: "Ash", curMB: 300, highMB: 4000, cgroup: "/cg/ash.scope"},
		{id: "w1:p2", label: "Cedar", curMB: 4500, highMB: 4000, cgroup: "/cg/cedar.scope"},
		{id: "w1:p3", label: "Larch", curMB: 5200, highMB: 4000, cgroup: "/cg/larch.scope"},
	}
	v, _ := pickVictim(nil, panes, ownersOrder)
	// Larch is furthest over, though Ash is first in the order.
	if v.kind != "over" || v.label != "Larch" {
		t.Fatalf("victim = %+v; want Larch, over its cap", v)
	}
}

func TestWholePanesGoInTheOwnersOrderAndBantoIsLast(t *testing.T) {
	var panes []shedPane
	// Built in the reverse order, so the answer cannot come from the input.
	for i := len(ownersOrder) - 1; i >= 0; i-- {
		panes = append(panes, shedPane{id: "w1:p" + string(rune('a'+i)), label: ownersOrder[i],
			curMB: 400, highMB: 4000, cgroup: "/cg/" + ownersOrder[i] + ".scope"})
	}
	var got []string
	for len(panes) > 0 {
		v, ok := pickVictim(nil, panes, ownersOrder)
		if !ok || v.kind != "pane" {
			t.Fatalf("victim = %+v, %v", v, ok)
		}
		got = append(got, v.label)
		kept := panes[:0]
		for _, p := range panes {
			if p.label != v.label {
				kept = append(kept, p)
			}
		}
		panes = kept
	}
	if strings.Join(got, " ") != strings.Join(ownersOrder, " ") {
		t.Fatalf("the panes went in the order %v", got)
	}
}

func TestAPaneNotInTheOrderGoesBeforeAnyThatIsAndIdleBeforeWorking(t *testing.T) {
	panes := []shedPane{
		{id: "w1:p1", label: "Ash", curMB: 400, cgroup: "/cg/a.scope"},
		{id: "w1:p2", label: "helper", working: true, curMB: 900, cgroup: "/cg/h1.scope"},
		{id: "w1:p3", label: "helper", curMB: 200, cgroup: "/cg/h2.scope"},
	}
	v, _ := pickVictim(nil, panes, ownersOrder)
	if v.pane != "w1:p3" {
		t.Fatalf("victim = %+v; want the idle pane that is not in the order", v)
	}
	if _, ok := pickVictim(nil, nil, ownersOrder); ok {
		t.Fatal("a victim was picked with nothing to pick")
	}
}

func TestThePressureFileIsReadAtItsFullLine(t *testing.T) {
	got, ok := parsePressureFull("some avg10=12.50 avg60=1.00 avg300=0.10 total=1\nfull avg10=80.69 avg60=40.00 avg300=9.00 total=2\n")
	if !ok || got != 80.69 {
		t.Fatalf("full avg10 = %v, %v", got, ok)
	}
	if _, ok := parsePressureFull("some avg10=1.00\n"); ok {
		t.Fatal("a file with no full line was read")
	}
}

// The real Kill writes to cgroup.kill. It must refuse anything that is
// not a scope, so a bug above it can never end a service or a slice.
func TestTheRealKillRefusesWhatIsNotAScope(t *testing.T) {
	for _, cg := range []string{"/sys/fs/cgroup/user.slice/x/app.slice", "/sys/fs/cgroup/user.slice/x/app.slice/coppice-server.service", ""} {
		if err := (procWorld{}).Kill(cg); err == nil {
			t.Errorf("Kill(%q) did not refuse", cg)
		}
	}
}

// fakeWorld is a machine whose pressure a test sets. Its Kill of a pane's
// cgroup kills that pane's real process with signal 9, as cgroup.kill does.
type fakeWorld struct {
	mu       sync.Mutex
	pressure float64
	// availMB is MemAvailable. A new fake machine is short of memory.
	availMB int
	jobs    []shedJob
	memMB   map[string][2]int // unit -> cur, high
	pids    map[string]int    // cgroup -> pane pid
	killed  []string
	// left is scopes nobody holds: unit name -> cgroup.
	left map[string]string
	// units is every pane scope the server asked about: unit -> cgroup.
	units map[string]string
}

func (f *fakeWorld) PaneScopes(prefix string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, m := range []map[string]string{f.left, f.units} {
		for unit, cg := range m {
			if strings.HasPrefix(unit, prefix) {
				out[unit] = cg
			}
		}
	}
	return out
}

func (f *fakeWorld) set(p float64)   { f.mu.Lock(); f.pressure = p; f.mu.Unlock() }
func (f *fakeWorld) setAvail(mb int) { f.mu.Lock(); f.availMB = mb; f.mu.Unlock() }
func (f *fakeWorld) AvailableMB() (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.availMB, true
}
func (f *fakeWorld) Pressure() (float64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pressure, true
}
func (f *fakeWorld) PaneCgroup(pid int, unit string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cg := "/fake/" + unit
	f.pids[cg] = pid
	if f.units == nil {
		f.units = map[string]string{}
	}
	f.units[unit] = cg
	return cg, true
}
func (f *fakeWorld) MemMB(cgroup string) (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for unit, v := range f.memMB {
		if strings.Contains(cgroup, unit) {
			return v[0], v[1]
		}
	}
	return 300, 4000
}
func (f *fakeWorld) Jobs(map[int]string, map[string]bool) []shedJob {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]shedJob(nil), f.jobs...)
}
func (f *fakeWorld) Kill(cgroup string) error {
	f.mu.Lock()
	f.killed = append(f.killed, cgroup)
	pid := f.pids[cgroup]
	kept := f.jobs[:0]
	for _, j := range f.jobs {
		if j.cgroup != cgroup {
			kept = append(kept, j)
		}
	}
	f.jobs = kept
	f.mu.Unlock()
	if pid > 0 {
		return syscall.Kill(pid, syscall.SIGKILL)
	}
	return nil
}
func (f *fakeWorld) killedList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.killed...)
}

func pressureServer(t *testing.T) (*Server, *fakeWorld) {
	t.Helper()
	s := newPaneServer(t)
	quickRecovery(s)
	s.waits.pressPoll, s.waits.shedEvery, s.waits.clear = 10*time.Millisecond, 150*time.Millisecond, 50*time.Millisecond
	s.waits.shedHold = 30 * time.Millisecond
	s.RegisterEndedCommands()
	s.cfg.Recover = RecoverConfig{Auto: true}
	s.cfg.Memory = MemoryConfig{Scopes: true, RunBin: fakeScopeRun(t, t.TempDir()+"/log"),
		Pane: pane.Caps{High: "4G", Max: "6G"}, WarnPressure: 15, ShedPressure: 25,
		ShedOrder: []string{"Ash", "Larch", "Yew"}, ShedBelowMB: 8000}
	w := &fakeWorld{memMB: map[string][2]int{}, pids: map[string]int{}, availMB: 1000}
	s.world = w
	return s, w
}

func hasNote(s *Server, parts ...string) bool {
	s.notesMu.Lock()
	defer s.notesMu.Unlock()
next:
	for _, n := range s.notes {
		for _, p := range parts {
			if !strings.Contains(n.Text, p) {
				continue next
			}
		}
		return true
	}
	return false
}

func TestAtTheWarningTheFloorHoldsGrantsAndNamesTheLargestPane(t *testing.T) {
	s, w := pressureServer(t)
	id, _ := startKillable(t, s, "Larch")
	lp, _ := s.Live(id)
	w.mu.Lock()
	w.memMB[lp.scope] = [2]int{2500, 4000}
	w.mu.Unlock()
	startKillable(t, s, "Yew")
	s.StartPressureWatch()
	time.Sleep(60 * time.Millisecond)
	if s.MemoryHeld() {
		t.Fatal("grants are held with no pressure")
	}
	w.set(18)
	eventually(t, "the warning names the largest pane", func() bool {
		return s.MemoryHeld() && hasNote(s, "Memory pressure is 18 %", "largest pane is Larch with 2500 MB")
	})
	// Below the shed level nothing is ended.
	time.Sleep(200 * time.Millisecond)
	if k := w.killedList(); len(k) != 0 {
		t.Fatalf("something was ended at the warning level: %v", k)
	}
	w.set(2)
	eventually(t, "the warning is over", func() bool {
		return !s.MemoryHeld() && hasNote(s, "back to 2 %")
	})
}

func TestAboveTheShedLevelTheFloorShedsInOrderOneAtATimeAndEachPaneComesBack(t *testing.T) {
	s, w := pressureServer(t)
	ash, _ := startKillable(t, s, "Ash")
	larch, _ := startKillable(t, s, "Larch")
	yew, _ := startKillable(t, s, "Yew")
	w.mu.Lock()
	w.jobs = []shedJob{{cgroup: "/fake/run-job.scope", pane: larch, created: time.Now(), curMB: 5000}}
	w.mu.Unlock()
	s.StartPressureWatch()
	w.set(30)
	// First the job, and only the job: its pane lives and is told.
	eventually(t, "the job is ended first", func() bool { return len(w.killedList()) >= 1 })
	if k := w.killedList(); k[0] != "/fake/run-job.scope" {
		t.Fatalf("the first loss was %v, want the job", k)
	}
	if _, ok := s.Live(larch); !ok {
		t.Fatal("the job's pane died with it")
	}
	waitQueued(t, s, larch, "ended your heavy job")
	// Then whole panes in the order: Ash, then Larch. Yew is last.
	eventually(t, "Ash is ended next", func() bool {
		p, _ := s.tree.Pane(ash)
		return p.Closed && p.EndedBy == layout.EndedByShed
	})
	if p, _ := s.tree.Pane(larch); p.Closed {
		t.Fatal("Larch was ended in the same step as Ash")
	}
	eventually(t, "Larch is ended after Ash", func() bool {
		p, _ := s.tree.Pane(larch)
		return p.Closed && p.EndedBy == layout.EndedByShed
	})
	w.set(3)
	if _, ok := s.Live(yew); !ok {
		t.Fatal("Yew was ended though the pressure fell first")
	}
	if !hasNote(s, "The floor ended Ash", "order of loss") || !hasNote(s, "The floor ended a heavy job of Larch") {
		s.notesMu.Lock()
		var texts []string
		for _, n := range s.notes {
			texts = append(texts, n.Text)
		}
		s.notesMu.Unlock()
		t.Fatalf("a loss has no note. The notes:\n%s", strings.Join(texts, "\n"))
	}
	// Both come back once the pressure is down, with one line, and the
	// loss is not counted against them.
	for _, c := range []struct{ label, old string }{{"Ash", ash}, {"Larch", larch}} {
		back := liveByLabel(t, s, c.label, c.old)
		waitQueued(t, s, back.ID, "short of memory")
		if back.MemKills != 0 || back.Held {
			t.Errorf("%s came back with %d kills, held %v; a shed pane is not at fault", c.label, back.MemKills, back.Held)
		}
	}
}

func TestAPaneOverItsOwnCapIsEndedBeforeTheOrderAndTheKillCounts(t *testing.T) {
	s, w := pressureServer(t)
	ash, _ := startKillable(t, s, "Ash")
	yew, _ := startKillable(t, s, "Yew")
	lp, _ := s.Live(yew)
	w.mu.Lock()
	w.memMB[lp.scope] = [2]int{4700, 4000}
	w.mu.Unlock()
	s.StartPressureWatch()
	w.set(40)
	eventually(t, "the pane over its cap is ended", func() bool {
		p, ok := s.tree.Pane(yew)
		return !ok || (p.Closed && p.EndedBy == layout.EndedByMemory)
	})
	w.set(0)
	if p, _ := s.tree.Pane(ash); p.Closed {
		t.Fatal("Ash, first in the order, was ended before the pane over its cap")
	}
	back := liveByLabel(t, s, "Yew", yew)
	if back.MemKills != 1 {
		t.Errorf("the pane over its cap came back with %d kills, want 1", back.MemKills)
	}
}

func TestWithNoWarningLevelTheWatchDoesNotRun(t *testing.T) {
	s, w := pressureServer(t)
	s.cfg.Memory.WarnPressure = 0
	startKillable(t, s, "Ash")
	s.StartPressureWatch()
	w.set(90)
	time.Sleep(200 * time.Millisecond)
	if s.MemoryHeld() || len(w.killedList()) != 0 {
		t.Fatal("the watch ran with the warning level at zero")
	}
}

// The first proof run, 10 November 2026: a server was killed and three
// panes ran on in their scopes. A pane scope is outside the server's
// cgroup, so systemd does not end it with the server. The next server
// must, before it starts the same sessions again.
func TestAtStartTheServerEndsThePaneScopesTheLastOneLeft(t *testing.T) {
	s, w := pressureServer(t)
	mine := s.scopePrefix()
	w.left = map[string]string{
		mine + "w1-p1-1.scope":              "/fake/mine-1",
		mine + "w1-p5-2.scope":              "/fake/mine-2",
		"coppice-pane-ffffff-w1-p1-3.scope": "/fake/another-servers",
		"run-p1-i2.scope":                   "/fake/a-job",
	}
	if err := s.Restore(); err != nil {
		t.Fatal(err)
	}
	got := w.killedList()
	sort.Strings(got)
	if strings.Join(got, " ") != "/fake/mine-1 /fake/mine-2" {
		t.Fatalf("at start the server ended %v; want its own two leftovers and nothing else", got)
	}
	if !hasNote(s, "left 2 pane scopes running") {
		t.Fatal("no note says leftovers were ended")
	}
}

func TestWithScopesOffNothingIsSwept(t *testing.T) {
	s, w := pressureServer(t)
	w.left = map[string]string{s.scopePrefix() + "w1-p1-1.scope": "/fake/mine-1"}
	s.cfg.Memory.Scopes = false
	if err := s.Restore(); err != nil {
		t.Fatal(err)
	}
	if k := w.killedList(); len(k) != 0 {
		t.Fatalf("swept %v with scopes off", k)
	}
}

// A pane the operator closes leaves nothing behind in its scope, and a
// live pane's scope is never swept.
func TestClosingAPaneEndsItsScopeAndASweepLeavesLivePanesAlone(t *testing.T) {
	s, w := pressureServer(t)
	a, _ := startKillable(t, s, "Ash")
	b, _ := startKillable(t, s, "Yew")
	la, _ := s.Live(a)
	lb, _ := s.Live(b)
	// The server learns each pane's cgroup when it first looks.
	s.shedPanes(w)
	if n := s.sweepScopes(); n != 0 || len(w.killedList()) != 0 {
		t.Fatalf("a sweep ended %d scopes of live panes: %v", n, w.killedList())
	}
	result(t, roundTrip(t, s, `{"id":"1","cmd":"pane.close","pane":"`+a+`"}`)[0])
	eventually(t, "the closed pane's scope is ended", func() bool {
		for _, k := range w.killedList() {
			if k == "/fake/"+la.scope {
				return true
			}
		}
		return false
	})
	for _, k := range w.killedList() {
		if k == "/fake/"+lb.scope {
			t.Fatal("the other pane's scope was ended too")
		}
	}
}

// Proof runs 1 and 2, 10 November 2026: the sweep at start found nothing,
// because the server looked for the user's app.slice inside its own cgroup
// path. A server started from a login shell is in a session scope, which
// has no app.slice in its path, while its panes' scopes are still made
// under the user manager's app.slice.
func TestTheAppSliceIsFoundWhereverTheServerItselfRuns(t *testing.T) {
	const want = "/sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/app.slice"
	for _, own := range []string{
		"/user.slice/user-1000.slice/user@1000.service/app.slice/coppice-server.service",
		"/user.slice/user-1000.slice/user@1000.service/app.slice/app-x.slice/run-p1-i2.scope",
		"/user.slice/user-1000.slice/session-c6906.scope",
		"/user.slice/user-1000.slice/user@1000.service/session.slice/foo.service",
		"/system.slice/sshd.service",
		"",
	} {
		if got := appRootFor(own, 1000); got != want {
			t.Errorf("appRootFor(%q) = %q, want %q", own, got, want)
		}
	}
}

// The one test of the real cgroup code. It makes one real scope that runs
// sleep, so it runs only when asked for:
//
//	COPPICE_REAL_SCOPE_TEST=1 go test ./internal/server -run RealMachine
//
// Every other test uses a fake machine, and the fakes passed while two
// proof runs failed on the real one.
func TestOnTheRealMachineAPaneScopeIsFoundAndEnded(t *testing.T) {
	if os.Getenv("COPPICE_REAL_SCOPE_TEST") != "1" {
		t.Skip("set COPPICE_REAL_SCOPE_TEST=1 to make one real systemd scope")
	}
	prefix := fmt.Sprintf("coppice-pane-realtest%d-", os.Getpid())
	unit := prefix + "w1-p1-1.scope"
	cmd := exec.Command("systemd-run", "--user", "--scope", "-q", "--collect", "--unit="+unit,
		"-p", "MemoryMax=64M", "--", "sleep", "300")
	// The package's tests run with a scratch runtime dir. This one test
	// needs the real user manager.
	cmd.Env = append(os.Environ(), fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	var errb strings.Builder
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	w := procWorld{}
	var cg string
	deadline := time.Now().Add(5 * time.Second)
	for cg == "" && time.Now().Before(deadline) {
		cg = w.PaneScopes(prefix)[unit]
		time.Sleep(20 * time.Millisecond)
	}
	if cg == "" {
		root, ok := appRoot()
		t.Fatalf("the real scope was not found. app root %q (%v); systemd-run said: %q", root, ok, errb.String())
	}
	if cur, _ := w.MemMB(cg); cur < 0 {
		t.Fatalf("memory of %s = %d", cg, cur)
	}
	if err := w.Kill(cg); err != nil {
		t.Fatalf("Kill(%s): %v", cg, err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the scope's process was not ended")
	}
	eventually(t, "the scope is gone", func() bool { return w.PaneScopes(prefix)[unit] == "" })
}

// On 11 November the floor shed a test suite three times while the box
// had 28 GB free: one ten-second reading of pressure was over the shed
// level. A spike of "full" pressure with that much free is a few tasks
// waiting on swap, not a shortage. So the floor sheds only when memory is
// truly short and the pressure has held.
func TestTheFloorShedsNothingWhileMemoryIsPlentiful(t *testing.T) {
	s, w := pressureServer(t)
	larch, _ := startKillable(t, s, "Larch")
	w.mu.Lock()
	w.jobs = []shedJob{{cgroup: "/fake/run-job.scope", pane: larch, created: time.Now(), curMB: 1800}}
	w.mu.Unlock()
	w.setAvail(28000)
	s.StartPressureWatch()
	w.set(40)
	time.Sleep(600 * time.Millisecond)
	if k := w.killedList(); len(k) != 0 {
		t.Fatalf("the floor shed %v with 28 GB free", k)
	}
	// Memory runs short: now the same pressure sheds.
	w.setAvail(2000)
	eventually(t, "the job is ended once memory is short", func() bool { return len(w.killedList()) == 1 })
}

func TestASpikeShorterThanTheHoldShedsNothing(t *testing.T) {
	s, w := pressureServer(t)
	larch, _ := startKillable(t, s, "Larch")
	w.mu.Lock()
	w.jobs = []shedJob{{cgroup: "/fake/run-job.scope", pane: larch, created: time.Now(), curMB: 1800}}
	w.mu.Unlock()
	s.waits.shedHold = 400 * time.Millisecond
	s.StartPressureWatch()
	for i := 0; i < 3; i++ {
		w.set(40)
		time.Sleep(150 * time.Millisecond)
		w.set(2)
		time.Sleep(100 * time.Millisecond)
	}
	if k := w.killedList(); len(k) != 0 {
		t.Fatalf("spikes of 150 ms shed %v under a 400 ms hold", k)
	}
	w.set(40)
	eventually(t, "pressure that holds sheds", func() bool { return len(w.killedList()) == 1 })
}

// A heavy job run through the allotment holds a memory claim the ledger
// granted inside its budget. It keeps to its cap, so it goes after the
// jobs nobody claimed for and after a pane over its own cap: a job that
// kept its grant should not be the first to pay for memory others took.
func TestAClaimedJobGoesAfterUnclaimedJobsAndAPaneOverItsCap(t *testing.T) {
	t0 := time.Unix(1000, 0)
	claimed := shedJob{cgroup: "/cg/allotment-suite-1.scope", pane: "w1:p2", created: t0.Add(time.Hour), claimed: true}
	unclaimed := shedJob{cgroup: "/cg/run-old.scope", pane: "w1:p1", created: t0}
	over := shedPane{id: "w1:p3", label: "Larch", curMB: 5200, highMB: 4000, cgroup: "/cg/larch.scope"}
	quiet := shedPane{id: "w1:p4", label: "Ash", curMB: 300, highMB: 4000, cgroup: "/cg/ash.scope"}

	// The unclaimed job goes first, though the claimed one is newer.
	if v, _ := pickVictim([]shedJob{claimed, unclaimed}, []shedPane{over, quiet}, ownersOrder); v.cgroup != unclaimed.cgroup {
		t.Fatalf("victim = %+v; want the unclaimed job", v)
	}
	// With only the claimed job left, the pane over its cap goes first.
	if v, _ := pickVictim([]shedJob{claimed}, []shedPane{over, quiet}, ownersOrder); v.kind != "over" || v.label != "Larch" {
		t.Fatalf("victim = %+v; want the pane over its cap", v)
	}
	// The claimed job still goes before any whole pane.
	if v, _ := pickVictim([]shedJob{claimed}, []shedPane{quiet}, ownersOrder); v.kind != "job" || v.cgroup != claimed.cgroup {
		t.Fatalf("victim = %+v; want the claimed job before a whole pane", v)
	}
}

func TestAJobScopeNamedByTheAllotmentIsClaimed(t *testing.T) {
	for name, want := range map[string]bool{
		"allotment-sim-1234.scope":    true,
		"run-p123-i456.scope":         false,
		"allotmentx.scope":            false,
		"coppice-pane-ab-w1-p2.scope": false,
	} {
		if got := claimedJobScope(name); got != want {
			t.Errorf("claimedJobScope(%q) = %v, want %v", name, got, want)
		}
	}
}

// syncBuf is a log sink a test reads while the server writes to it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// The floor's notes live only in memory. On 11 November eight jobs were
// shed in one night and nobody could read back what the floor saw. So each
// shed also goes to the server's log, which is the journal, with the
// pressure, MemAvailable and the scope; and the pane's own line says them.
func TestEachShedIsLoggedWithWhatTheFloorRead(t *testing.T) {
	var buf syncBuf
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s, w := pressureServer(t)
	larch, _ := startKillable(t, s, "Larch")
	w.mu.Lock()
	w.availMB = 3000
	w.jobs = []shedJob{{cgroup: "/fake/run-job.scope", pane: larch, created: time.Now(), curMB: 5000}}
	w.mu.Unlock()
	s.StartPressureWatch()
	w.set(30)
	eventually(t, "the job is ended", func() bool { return len(w.killedList()) >= 1 })
	w.set(3)
	eventually(t, "the shed is in the log", func() bool {
		return strings.Contains(buf.String(), "memory guard: ended a heavy job of Larch (5000 MB, run-job.scope): pressure 30 %, MemAvailable 3000 MB")
	})
	waitQueued(t, s, larch, "memory pressure was 30 % and 3000 MB was free")
}
