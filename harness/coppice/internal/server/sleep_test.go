package server

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/config"
	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/proto"
)

// quiet is the facts of a pane that may sleep.
func quiet() sleepFacts {
	return sleepFacts{turnIdle: true, cpuKnown: true, cpuMsPerMin: 300}
}

func TestOnlyAQuietPaneMaySleep(t *testing.T) {
	if why := sleepBlock(quiet()); why != "" {
		t.Fatalf("a quiet pane is held awake: %s", why)
	}
	cases := []struct {
		name string
		f    func(*sleepFacts)
	}{
		{"the steward", func(f *sleepFacts) { f.steward = true }},
		{"a pane held down", func(f *sleepFacts) { f.held = true }},
		{"a pane with no session to resume", func(f *sleepFacts) { f.noResume = true }},
		{"a pane whose turn has not ended", func(f *sleepFacts) { f.turnIdle = false }},
		{"a pane whose screen reads working (background agents)", func(f *sleepFacts) { f.screenWorking = true }},
		{"a pane on a prompt or question", func(f *sleepFacts) { f.question = true }},
		{"a pane with prompts waiting", func(f *sleepFacts) { f.queued = true }},
		{"a pane with a half-typed line", func(f *sleepFacts) { f.typed = true }},
		{"a pane with a subagent running", func(f *sleepFacts) { f.children = true }},
		{"a pane whose CPU is unknown", func(f *sleepFacts) { f.cpuKnown = false }},
		{"a pane with a background job using CPU", func(f *sleepFacts) { f.cpuMsPerMin = sleepCPUMsPerMin + 1 }},
	}
	for _, c := range cases {
		f := quiet()
		c.f(&f)
		if sleepBlock(f) == "" {
			t.Errorf("%s may sleep; it must stay awake", c.name)
		}
	}
}

func TestTheSleepWaitIsTwoHoursUnlessSet(t *testing.T) {
	if got := (config.Recover{}).SleepAfter(); got != 2*time.Hour {
		t.Fatalf("the default sleep wait is %v, want 2h", got)
	}
	zero := 0
	if got := (config.Recover{SleepAfterMinutes: &zero}).SleepAfter(); got != 0 {
		t.Fatalf("sleep_after_minutes = 0 gives %v, want 0 (off)", got)
	}
	neg := -1
	if err := (config.Config{Recover: config.Recover{SleepAfterMinutes: &neg}}).CheckRecover(); err == nil {
		t.Fatal("a negative sleep_after_minutes is taken")
	}
}

// sleepServer is a server whose sleep watch runs fast, with a fake harness
// that resumes by session id, and guard facts the test sets per pane.
func sleepServer(t *testing.T) (*Server, *fakeFacts) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.Save(config.Config{Harness: map[string]config.Harness{
		"fakeh": {Command: "sh", Args: []string{"-c"}, ResumeArgs: []string{"echo RESUMED-{session}; exec sleep 600"}},
	}}); err != nil {
		t.Fatal(err)
	}
	s := newEndedServer(t)
	quickRecovery(s)
	s.cfg.Recover = RecoverConfig{Auto: true, SleepAfter: 60 * time.Millisecond}
	s.waits.sleepPoll = 10 * time.Millisecond
	ff := &fakeFacts{quiet: map[string]bool{}}
	s.sleepFactsFn = ff.of
	return s, ff
}

type fakeFacts struct {
	mu    sync.Mutex
	quiet map[string]bool
}

func (ff *fakeFacts) set(id string, q bool) {
	ff.mu.Lock()
	ff.quiet[id] = q
	ff.mu.Unlock()
}

func (ff *fakeFacts) of(id string) sleepFacts {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	if ff.quiet[id] {
		return quiet()
	}
	return sleepFacts{}
}

// startResumable makes a fakeh pane with a session id.
func startResumable(t *testing.T, s *Server, label, sid string) string {
	t.Helper()
	got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","cwd":"`+t.TempDir()+
		`","harness":"fakeh","kind":"pty","args":["exec sleep 600"],"label":"`+label+`"}`)
	id := result(t, got[0])["pane"].(string)
	if err := s.updatePane(id, func(p *layout.Pane) { p.HarnessSessionID = sid }); err != nil {
		t.Fatal(err)
	}
	return id
}

func asleep(s *Server, id string) bool {
	p, ok := s.tree.Pane(id)
	return ok && p.Closed && p.EndedBy == layout.EndedBySleep
}

func TestAQuietPaneSleepsAndAMessageWakesItOnTheSameSession(t *testing.T) {
	s, ff := sleepServer(t)
	larch := startResumable(t, s, "Larch", "sess-larch")
	busy := startResumable(t, s, "Sumac", "sess-sumac")
	ff.set(larch, true)
	s.StartSleepWatch()
	eventually(t, "Larch falls asleep", func() bool { return asleep(s, larch) })
	if !hasNote(s, "Larch", "asleep") {
		t.Fatal("the floor did not say Larch fell asleep")
	}
	if _, ok := s.Live(busy); !ok || asleep(s, busy) {
		t.Fatal("a pane that is not quiet fell asleep")
	}
	// The pane list names it by label as asleep.
	got := roundTrip(t, s, `{"id":"2","cmd":"pane.list"}`)
	rows, _ := result(t, got[0])["asleep"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["label"] != "Larch" {
		t.Fatalf("pane.list asleep = %v, want one row for Larch", rows)
	}
	// Two sends while it sleeps: both are taken, and arrive in order.
	ff.set(larch, false)
	for i, text := range []string{"first line", "second line"} {
		got = roundTrip(t, s, `{"id":"3","cmd":"agent.prompt","pane":"`+larch+`","text":"`+text+`"}`)
		if !got[0].OK {
			t.Fatalf("send %d to a sleeping pane was refused: %+v", i+1, got[0].Error)
		}
	}
	back := liveByLabel(t, s, "Larch", larch)
	if back.HarnessSessionID != "sess-larch" {
		t.Fatalf("Larch woke on session %q, want sess-larch", back.HarnessSessionID)
	}
	got = roundTrip(t, s, `{"id":"4","cmd":"pane.wait_output","pane":"`+back.ID+`","contains":"RESUMED-sess-larch","timeout_ms":5000}`)
	if !got[0].OK {
		t.Fatalf("the woken pane did not run the resume line: %+v", got[0].Error)
	}
	q := waitQueued(t, s, back.ID, "second line")
	if strings.Index(q, "first line") < 0 || strings.Index(q, "first line") > strings.Index(q, "second line") {
		t.Fatalf("the sends are not both there in order: %q", q)
	}
	if strings.Count(q, "first line") != 1 {
		t.Fatalf("a send was delivered twice: %q", q)
	}
	// A send to the old id after the wake goes to the new pane.
	got = roundTrip(t, s, `{"id":"5","cmd":"agent.prompt","pane":"`+larch+`","text":"third line"}`)
	if !got[0].OK {
		t.Fatalf("a send to the slept id after the wake was refused: %+v", got[0].Error)
	}
	waitQueued(t, s, back.ID, "third line")
}

func TestATimerWakesASleepingPane(t *testing.T) {
	s, ff := sleepServer(t)
	larch := startResumable(t, s, "Larch", "sess-larch")
	ff.set(larch, true)
	s.StartSleepWatch()
	eventually(t, "Larch falls asleep", func() bool { return asleep(s, larch) })
	ff.set(larch, false)
	if !s.fireTimer(Timer{ID: "t1", Label: "Larch", Text: "the hour"}) {
		t.Fatal("the timer found no pane to take its line")
	}
	back := liveByLabel(t, s, "Larch", larch)
	waitQueued(t, s, back.ID, "the hour")
}

func TestASleepingPaneStaysAsleepOverARestartAndWakesAfter(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.Save(config.Config{Harness: map[string]config.Harness{
		"fakeh": {Command: "sh", Args: []string{"-c"}, ResumeArgs: []string{"echo RESUMED-{session}; exec sleep 600"}},
	}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s1, err := New(Config{SocketPath: filepath.Join(dir, "a.sock"), DataDir: dir,
		Recover: RecoverConfig{Auto: true, SleepAfter: 60 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s1.Close() })
	if err := s1.AcquireStartLock(); err != nil {
		t.Fatal(err)
	}
	s1.RegisterPaneCommands()
	s1.RegisterEndedCommands()
	s1.waits.sleepPoll = 10 * time.Millisecond
	ff := &fakeFacts{quiet: map[string]bool{}}
	s1.sleepFactsFn = ff.of
	larch := startResumable(t, s1, "Larch", "sess-larch")
	ff.set(larch, true)
	s1.StartSleepWatch()
	eventually(t, "Larch falls asleep", func() bool { return asleep(s1, larch) })
	s1.saveLayoutNow()
	_ = s1.Close()

	s2, err := New(Config{SocketPath: filepath.Join(dir, "b.sock"), DataDir: dir,
		Recover: RecoverConfig{Auto: true}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	if err := s2.AcquireStartLock(); err != nil {
		t.Fatal(err)
	}
	s2.RegisterPaneCommands()
	s2.RegisterEndedCommands()
	if err := s2.Restore(); err != nil {
		t.Fatal(err)
	}
	if !asleep(s2, larch) {
		p, _ := s2.tree.Pane(larch)
		t.Fatalf("after the restart Larch is %+v, want still asleep", p)
	}
	got := roundTrip(t, s2, `{"id":"1","cmd":"agent.prompt","pane":"`+larch+`","text":"after the restart"}`)
	if !got[0].OK {
		t.Fatalf("a send to a pane asleep over a restart was refused: %+v", got[0].Error)
	}
	back := liveByLabel(t, s2, "Larch", larch)
	waitQueued(t, s2, back.ID, "after the restart")
}

func TestThePaneFactsSeeAQueueAndATurnThatHasNotEnded(t *testing.T) {
	s, _ := sleepServer(t)
	s.sleepFactsFn = nil
	larch := startResumable(t, s, "Larch", "sess-larch")
	if f := s.sleepFactsOf(larch); f.turnIdle {
		t.Fatal("a pane with no turn-end report reads idle")
	}
	s.ApplyState(larch, proto.PaneStateEvent{V: 1, TS: nowSeconds(), SessionID: larch, Harness: "fakeh",
		Pane: &larch, State: proto.StateIdle, Source: proto.SrcWarden})
	if f := s.sleepFactsOf(larch); !f.turnIdle || f.noResume {
		t.Fatalf("after the warden's idle the facts are %+v, want a resumable idle turn", f)
	}
	// A process idle after it replaces the merged state; the turn still
	// ended by the warden's word.
	s.ApplyState(larch, proto.PaneStateEvent{V: 1, TS: nowSeconds(), SessionID: larch, Harness: "fakeh",
		Pane: &larch, State: proto.StateIdle, Source: proto.SrcProcess})
	if f := s.sleepFactsOf(larch); !f.turnIdle {
		t.Fatal("a process idle after the warden's idle hid the turn's end")
	}
	// A new turn starts: the pane is not idle.
	s.ApplyState(larch, proto.PaneStateEvent{V: 1, TS: nowSeconds(), SessionID: larch, Harness: "fakeh",
		Pane: &larch, State: proto.StateWorking, Source: proto.SrcWarden})
	if f := s.sleepFactsOf(larch); f.turnIdle {
		t.Fatal("a working pane reads as an ended turn")
	}
	s.ApplyState(larch, proto.PaneStateEvent{V: 1, TS: nowSeconds(), SessionID: larch, Harness: "fakeh",
		Pane: &larch, State: proto.StateIdle, Source: proto.SrcWarden})
	s.promptMu.Lock()
	s.prompts[larch] = &promptQueue{label: "Larch", items: []queuedPrompt{{text: "x", done: make(chan error, 1)}}}
	s.promptMu.Unlock()
	if f := s.sleepFactsOf(larch); !f.queued {
		t.Fatal("a pane with a prompt waiting does not read queued")
	}
}
