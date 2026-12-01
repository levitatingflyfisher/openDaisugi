package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/detect"
	"github.com/opendaisugi/coppice/internal/layout"
)

// quickRecovery makes the recovery waits of one server short.
func quickRecovery(s *Server) {
	s.waits = recoverWaits{delay: 20 * time.Millisecond, step: 50 * time.Millisecond, poll: 10 * time.Millisecond}
}

// startKillable makes a pty pane whose process writes its pid to a file,
// and returns the pane id and the pid.
func startKillable(t *testing.T, s *Server, label string) (string, int) {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","cwd":"`+dir+
		`","cmd_argv":["sh","-c","echo $$ >> `+pidFile+`; exec sleep 600"],"kind":"pty","label":"`+label+`"}`)
	id := result(t, got[0])["pane"].(string)
	return id, lastPid(t, pidFile, 1)
}

// lastPid waits until pidFile holds n lines and returns the last pid.
func lastPid(t *testing.T, pidFile string, n int) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(pidFile)
		lines := strings.Fields(string(b))
		if len(lines) >= n {
			pid, err := strconv.Atoi(lines[len(lines)-1])
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never held %d pids", pidFile, n)
	return 0
}

// liveByLabel waits for a live pane with the label that is not one of the
// ids in not, and returns its record.
func liveByLabel(t *testing.T, s *Server, label string, not ...string) layout.Pane {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
	next:
		for _, p := range s.tree.Panes() {
			if p.Closed || p.Label != label {
				continue
			}
			for _, n := range not {
				if p.ID == n {
					continue next
				}
			}
			if _, ok := s.Live(p.ID); ok {
				return p
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no new live pane labelled %s", label)
	return layout.Pane{}
}

// eventually polls cond for up to five seconds. The server writes the
// layout to disk between two steps, so a fixed sleep is not a wait.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never happened: %s", what)
}

// queuedText is every prompt waiting for pane id, joined.
func queuedText(s *Server, id string) string {
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	q := s.prompts[id]
	if q == nil {
		return ""
	}
	var out []string
	for _, it := range q.items {
		out = append(out, it.text)
	}
	return strings.Join(out, "\n")
}

func waitQueued(t *testing.T, s *Server, id, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := queuedText(s, id); strings.Contains(got, want) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pane %s has no queued line with %q; it has %q", id, want, queuedText(s, id))
	return ""
}

func TestAPaneKilledBySignal9ComesBackByItselfWithOneLine(t *testing.T) {
	s := newPaneServer(t)
	quickRecovery(s)
	s.RegisterEndedCommands()
	s.cfg.Recover = RecoverConfig{Auto: true}
	id, pid := startKillable(t, s, "lead-a")
	other, _ := startKillable(t, s, "lead-b")
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	back := liveByLabel(t, s, "lead-a", id)
	if back.MemKills != 1 {
		t.Errorf("the pane that came back counts %d kills, want 1", back.MemKills)
	}
	line := waitQueued(t, s, back.ID, "killed")
	for _, want := range []string{"replay", "git status", "1 of 3"} {
		if !strings.Contains(line, want) {
			t.Errorf("the line does not say %q: %s", want, line)
		}
	}
	if strings.Count(line, "\n") != 0 {
		t.Errorf("the pane got more than one line: %q", line)
	}
	// The old record is gone and the other pane never noticed.
	if _, ok := s.tree.Pane(id); ok {
		t.Errorf("the ended record %s is still there", id)
	}
	if _, ok := s.Live(other); !ok {
		t.Errorf("the second pane %s died too", other)
	}
}

func TestAPaneThatExitsByItselfStaysEnded(t *testing.T) {
	s := newPaneServer(t)
	quickRecovery(s)
	s.cfg.Recover = RecoverConfig{Auto: true}
	got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","cwd":"`+t.TempDir()+
		`","cmd_argv":["sh","-c","exit 3"],"kind":"pty","label":"done"}`)
	id := result(t, got[0])["pane"].(string)
	eventually(t, "the record is ended by exit", func() bool {
		p, ok := s.tree.Pane(id)
		return ok && p.Closed && p.EndedBy == layout.EndedByExit
	})
	time.Sleep(150 * time.Millisecond)
	for _, q := range s.tree.Panes() {
		if q.ID != id {
			t.Fatalf("a pane came back for one that exited: %+v", q)
		}
	}
}

func TestWithRecoveryOffAKilledPaneIsMarkedAndStaysDown(t *testing.T) {
	s := newPaneServer(t)
	quickRecovery(s)
	id, pid := startKillable(t, s, "lead-a")
	_ = syscall.Kill(pid, syscall.SIGKILL)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p, _ := s.tree.Pane(id); p.EndedBy == layout.EndedByMemory {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	p, _ := s.tree.Pane(id)
	if !p.Closed || p.EndedBy != layout.EndedByMemory || len(s.tree.Panes()) != 1 {
		t.Fatalf("record = %+v with %d panes; want closed, ended by memory, alone", p, len(s.tree.Panes()))
	}
}

// The brief's rule: a pane killed three times in a row for memory stays
// down and the steward is told. No restart loop.
func TestThreeKillsInARowAndThePaneStaysDown(t *testing.T) {
	s := newPaneServer(t)
	quickRecovery(s)
	s.RegisterEndedCommands()
	s.cfg.Recover = RecoverConfig{Auto: true}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","cwd":"`+dir+
		`","cmd_argv":["sh","-c","echo $$ >> `+pidFile+`; exec sleep 600"],"kind":"pty","label":"hungry"}`)
	id := result(t, got[0])["pane"].(string)
	seen := []string{id}
	for n := 1; n <= 3; n++ {
		_ = syscall.Kill(lastPid(t, pidFile, n), syscall.SIGKILL)
		if n < 3 {
			seen = append(seen, liveByLabel(t, s, "hungry", seen...).ID)
		}
	}
	last := seen[len(seen)-1]
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p, _ := s.tree.Pane(last); p.Held {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	p, ok := s.tree.Pane(last)
	if !ok || !p.Closed || !p.Held || p.MemKills != 3 {
		t.Fatalf("after three kills the record is %+v, %v; want closed, held, 3 kills", p, ok)
	}
	if n := len(s.tree.Panes()); n != 1 {
		t.Fatalf("%d records after three kills; a fourth start happened", n)
	}
	eventually(t, "a note says the pane stays down", func() bool {
		s.notesMu.Lock()
		defer s.notesMu.Unlock()
		for _, n := range s.notes {
			if strings.Contains(n.Text, "hungry") && strings.Contains(n.Text, "stays down") {
				return true
			}
		}
		return false
	})
}

func TestAKillAfterALongLifeStartsTheCountAgain(t *testing.T) {
	if got := strikes(2, 100, 100+int64(strikeWindow/time.Second)); got != 1 {
		t.Errorf("a pane that lived the whole window counts %d, want 1", got)
	}
	if got := strikes(2, 100, 160); got != 3 {
		t.Errorf("a pane that lived a minute counts %d, want 3", got)
	}
}

// restartOn makes a second server on the first one's data dir, the way a
// restarted unit finds it.
func restartOn(t *testing.T, old *Server) *Server {
	t.Helper()
	dir := old.cfg.DataDir
	closeAndSettle(old)
	s, err := New(Config{SocketPath: filepath.Join(dir, "server.sock"), DataDir: dir,
		StewardDir: filepath.Join(dir, "state", "coppice", "steward"), HookHome: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AcquireStartLock(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeAndSettle(s) })
	s.RegisterPaneCommands()
	s.RegisterEndedCommands()
	quickRecovery(s)
	return s
}

func TestAfterTheServerStopsEveryPaneComesBackInTheOwnersOrder(t *testing.T) {
	a := newPaneServer(t)
	for _, label := range []string{"Alder", "Cedar", "Yew", "Larch"} {
		startKillable(t, a, label)
	}
	// One pane ended by itself before the stop. It must stay ended.
	got := roundTrip(t, a, `{"id":"9","cmd":"pane.create","cwd":"`+t.TempDir()+
		`","cmd_argv":["sh","-c","exit 0"],"kind":"pty","label":"finished"}`)
	fin := result(t, got[0])["pane"].(string)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p, _ := a.tree.Pane(fin); p.Closed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	b := restartOn(t, a)
	b.cfg.Recover = RecoverConfig{Auto: true, Order: []string{"Yew", "Cedar"}}
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	b.StartRecovery()
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && len(b.recoveredLabels()) < 4 {
		time.Sleep(10 * time.Millisecond)
	}
	if got, want := fmt.Sprint(b.recoveredLabels()), "[Yew Cedar Alder Larch]"; got != want {
		t.Fatalf("panes came back in the order %s, want %s", got, want)
	}
	for _, label := range []string{"Alder", "Cedar", "Yew", "Larch"} {
		p := liveByLabel(t, b, label)
		line := waitQueued(t, b, p.ID, "server stopped")
		for _, want := range []string{"replay", "git status"} {
			if !strings.Contains(line, want) {
				t.Errorf("%s: the line does not say %q: %s", label, want, line)
			}
		}
	}
	for _, p := range b.tree.Panes() {
		if p.Label == "finished" && !p.Closed {
			t.Errorf("the pane that ended by itself came back: %+v", p)
		}
	}
}

func TestRecoveryWaitsWhileMemoryIsBelowTheFloor(t *testing.T) {
	a := newPaneServer(t)
	startKillable(t, a, "Larch")
	b := restartOn(t, a)
	b.cfg.Recover = RecoverConfig{Auto: true, MemFloorMB: 8000}
	free := make(chan int, 1)
	now := 500
	b.memAvailableMB = func() (int, bool) {
		select {
		case now = <-free:
		default:
		}
		return now, true
	}
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	b.StartRecovery()
	time.Sleep(200 * time.Millisecond)
	if n := len(b.recoveredLabels()); n != 0 {
		t.Fatalf("%d panes came back with 500 MB free and a floor of 8000", n)
	}
	free <- 9000
	liveByLabel(t, b, "Larch")
}

// After the restart of 11 November only Yew and Cedar came
// back before the board resumed the rest by hand. A pane that comes back
// starts work on its line at once, so it reads working, not idle, and each
// step waited its whole length for an idle screen. A pane whose screen
// reads any state has loaded, and the next one starts.
func TestRecoveryGoesOnOnceAPaneHasLoadedEvenWhileItWorks(t *testing.T) {
	a := newPaneServer(t)
	for _, label := range []string{"Yew", "Cedar", "Larch", "Alder"} {
		startKillable(t, a, label)
	}
	b := restartOn(t, a)
	b.cfg.Recover = RecoverConfig{Auto: true}
	b.waits.step = 3 * time.Second
	b.screenVerdictFor = func(string) (detect.Result, bool) {
		return detect.Result{Matched: true, State: detect.StateWorking}, true
	}
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	b.StartRecovery()
	select {
	case <-b.recoveryDone:
	case <-time.After(8 * time.Second):
		t.Fatalf("recovery still running after 8 s; back: %v", b.recoveredLabels())
	}
	if n := len(b.recoveredLabels()); n != 4 {
		t.Fatalf("%d of 4 panes came back: %v", n, b.recoveredLabels())
	}
	if took := time.Since(t0); took > 2*time.Second {
		t.Fatalf("four working panes took %s: each step waited for an idle screen", took)
	}
}

// A pane whose screen matches nothing yet has not loaded: the step waits.
func TestAPaneStillLoadingHoldsTheNextStep(t *testing.T) {
	for _, c := range []struct {
		v    detect.Result
		want bool
	}{
		{detect.Result{Matched: true, State: detect.StateIdle}, true},
		{detect.Result{Matched: true, State: detect.StateWorking}, true},
		{detect.Result{Matched: true, State: detect.StateBlocked}, true},
		{detect.Result{Matched: true, State: detect.StateUnknown}, false},
		{detect.Result{State: detect.StateUnknown}, false},
	} {
		if got := loaded(c.v); got != c.want {
			t.Errorf("%+v: loaded %v, want %v", c.v, got, c.want)
		}
	}
}

// A recovery that waits for memory says so, with the numbers, once, and
// says when every pane is back.
func TestARecoveryThatWaitsForMemorySaysSo(t *testing.T) {
	a := newPaneServer(t)
	startKillable(t, a, "Larch")
	startKillable(t, a, "Alder")
	b := restartOn(t, a)
	b.cfg.Recover = RecoverConfig{Auto: true, MemFloorMB: 8000}
	free := make(chan int, 1)
	now := 500
	b.memAvailableMB = func() (int, bool) {
		select {
		case now = <-free:
		default:
		}
		return now, true
	}
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	b.StartRecovery()
	eventually(t, "a note about the wait", func() bool {
		for _, n := range noteTexts(b) {
			if strings.Contains(n, "8000 MB") && strings.Contains(n, "500 MB") && strings.Contains(n, "2 panes") {
				return true
			}
		}
		return false
	})
	time.Sleep(100 * time.Millisecond)
	waits := 0
	for _, n := range noteTexts(b) {
		if strings.Contains(n, "8000 MB") {
			waits++
		}
	}
	if waits != 1 {
		t.Errorf("%d notes about one wait, want 1", waits)
	}
	if st := b.recoveryStatus(); !strings.Contains(st, "waiting") || !strings.Contains(st, "500 MB") {
		t.Errorf("status while waiting: %q", st)
	}
	free <- 9000
	select {
	case <-b.recoveryDone:
	case <-time.After(10 * time.Second):
		t.Fatalf("recovery did not end; back: %v", b.recoveredLabels())
	}
	found := false
	for _, n := range noteTexts(b) {
		if strings.Contains(n, "2 of 2 panes are back") {
			found = true
		}
	}
	if !found {
		t.Errorf("no note that every pane is back: %v", noteTexts(b))
	}
	if st := b.recoveryStatus(); !strings.Contains(st, "2 of 2") {
		t.Errorf("status after: %q", st)
	}
}
