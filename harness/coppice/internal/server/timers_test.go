package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/proto"
)

func timerServer(t *testing.T) *Server {
	t.Helper()
	s := newPaneServer(t)
	quickRecovery(s)
	s.RegisterEndedCommands()
	return s
}

func TestATimerNextTimeIsTheNextTimeOfDayAfterNow(t *testing.T) {
	loc := time.FixedZone("x", -7*3600)
	at := Timer{At: "04:30"}
	before := time.Date(2026, 11, 10, 3, 0, 0, 0, loc)
	after := time.Date(2026, 11, 10, 4, 30, 0, 0, loc)
	if got := time.Unix(at.nextAfter(before), 0).In(loc).Format("01-02 15:04"); got != "11-10 04:30" {
		t.Errorf("from 03:00 the next is %s", got)
	}
	// At the minute itself the next one is tomorrow's: it never goes twice.
	if got := time.Unix(at.nextAfter(after), 0).In(loc).Format("01-02 15:04"); got != "11-11 04:30" {
		t.Errorf("from 04:30 the next is %s", got)
	}
	// An interval missed many times comes once, then keeps its beat.
	ev := Timer{EveryS: 600, Next: 1000}
	if got := ev.nextAfter(time.Unix(2750, 0)); got != 2800 {
		t.Errorf("every 600 from 1000, at 2750: next = %d, want 2800", got)
	}
}

func TestATimerSendsItsLineToThePaneWithTheLabelAndAOnceTimerIsThenGone(t *testing.T) {
	s := timerServer(t)
	id, _ := startKillable(t, s, "Yew")
	got := roundTrip(t, s, `{"id":"1","cmd":"timer.add","label":"Yew","in":"1s","text":"check the daily brief"}`)
	tid := result(t, got[0])["id"].(string)
	close(s.recoveryDone)
	s.StartTimers()
	waitQueued(t, s, id, "check the daily brief")
	eventually(t, "the once timer is removed", func() bool {
		m := result(t, roundTrip(t, s, `{"id":"2","cmd":"timer.list"}`)[0])
		return len(m["timers"].([]any)) == 0
	})
	if n := strings.Count(queuedText(s, id), "check the daily brief"); n != 1 {
		t.Fatalf("the line went %d times", n)
	}
	_ = tid
}

func TestTimerAddRefusesWhatItCannotRun(t *testing.T) {
	s := timerServer(t)
	for _, req := range []string{
		`{"id":"1","cmd":"timer.add","label":"Yew","text":"x"}`,
		`{"id":"1","cmd":"timer.add","label":"Yew","at":"04:30","every":"1h","text":"x"}`,
		`{"id":"1","cmd":"timer.add","label":"Yew","at":"4.30","text":"x"}`,
		`{"id":"1","cmd":"timer.add","label":"Yew","at":"25:00","text":"x"}`,
		`{"id":"1","cmd":"timer.add","label":"Yew","every":"soon","text":"x"}`,
		`{"id":"1","cmd":"timer.add","label":"Yew","every":"10ms","text":"x"}`,
		`{"id":"1","cmd":"timer.add","at":"04:30","text":"x"}`,
		`{"id":"1","cmd":"timer.add","label":"Yew","at":"04:30"}`,
		`{"id":"1","cmd":"timer.remove","id":"t9"}`,
	} {
		if got := roundTrip(t, s, req); got[0].OK {
			t.Errorf("%s was taken", req)
		}
	}
}

// The steward's 04:30 check died with its pane. A timer is in the data
// dir, so the next server has it, and one that came due while the server
// was down goes once, to the pane that came back, after its line.
func TestATimerLastsThroughARestartAndAMissedOneGoesOnce(t *testing.T) {
	a := timerServer(t)
	startKillable(t, a, "Yew")
	result(t, roundTrip(t, a, `{"id":"1","cmd":"timer.add","label":"Yew","every":"1h","text":"the missed check"}`)[0])
	// As if the server had been down for three hours: three beats missed.
	a.timerMu.Lock()
	a.timers[0].Next = time.Now().Add(-3 * time.Hour).Unix()
	if err := a.saveTimersLocked(); err != nil {
		t.Fatal(err)
	}
	a.timerMu.Unlock()
	result(t, roundTrip(t, a, `{"id":"2","cmd":"timer.add","label":"Yew","at":"04:30","text":"the daily one"}`)[0])
	b := restartOn(t, a)
	b.cfg.Recover = RecoverConfig{Auto: true}
	if err := b.Restore(); err != nil {
		t.Fatal(err)
	}
	b.StartRecovery()
	b.StartTimers()
	m := result(t, roundTrip(t, b, `{"id":"3","cmd":"timer.list"}`)[0])
	if n := len(m["timers"].([]any)); n != 2 {
		t.Fatalf("%d timers after the restart, want 2", n)
	}
	back := liveByLabel(t, b, "Yew")
	got := waitQueued(t, b, back.ID, "the missed check")
	if line := strings.Index(got, "server stopped"); line < 0 || strings.Index(got, "the missed check") < line {
		t.Fatalf("the missed line is not after the recovery line: %q", got)
	}
	time.Sleep(300 * time.Millisecond)
	if n := strings.Count(queuedText(b, back.ID), "the missed check"); n != 1 {
		t.Fatalf("a timer missed three times went %d times at start, want 1", n)
	}
}

func TestATimerWakesAPaneThatHadEnded(t *testing.T) {
	s := timerServer(t)
	got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","cwd":"`+t.TempDir()+
		`","cmd_argv":["sh","-c","[ -e ran ] && exec sleep 600; touch ran"],"kind":"pty","label":"Yew"}`)
	id := result(t, got[0])["pane"].(string)
	eventually(t, "the pane ended by itself", func() bool {
		p, _ := s.tree.Pane(id)
		return p.Closed
	})
	result(t, roundTrip(t, s, `{"id":"2","cmd":"timer.add","label":"Yew","in":"1s","text":"wake up"}`)[0])
	close(s.recoveryDone)
	s.StartTimers()
	back := liveByLabel(t, s, "Yew", id)
	q := waitQueued(t, s, back.ID, "wake up")
	if line := strings.Index(q, "woke this pane"); line < 0 || strings.Index(q, "wake up") < line {
		t.Fatalf("the queue is not the wake line, then the timer's line: %q", q)
	}
}

func TestATimerWithNoPaneWaitsAndDoesNotSpin(t *testing.T) {
	s := timerServer(t)
	result(t, roundTrip(t, s, `{"id":"1","cmd":"timer.add","label":"Nobody","in":"1s","text":"hello"}`)[0])
	close(s.recoveryDone)
	s.StartTimers()
	time.Sleep(1300 * time.Millisecond)
	// Inside the grace it is kept and tried again; no note yet.
	m := result(t, roundTrip(t, s, `{"id":"2","cmd":"timer.list"}`)[0])
	if n := len(m["timers"].([]any)); n != 1 {
		t.Fatalf("%d timers; the due timer with no pane must wait", n)
	}
	// A pane with the label that starts now gets the line.
	id, _ := startKillable(t, s, "Nobody")
	waitQueued(t, s, id, "hello")
}

// A timer types into a pane later and can wake an ended one, so a named
// web token (a child's, say) may read the list and not change it.
func TestANamedWebTokenMayListTimersAndNotSetOrRemoveThem(t *testing.T) {
	s := timerServer(t)
	kid := &Client{name: "kid", nameFixed: true}
	add := proto.Request{ID: "1", Cmd: "timer.add", Params: map[string]json.RawMessage{
		"label": json.RawMessage(`"Yew"`), "at": json.RawMessage(`"04:30"`), "text": json.RawMessage(`"x"`)}}
	if resp := s.handleTimerAdd(kid, &add); resp.OK || resp.Error.Code != proto.ErrUnauthorized {
		t.Fatalf("a named token added a timer: %+v", resp)
	}
	tid := result(t, s.handleTimerAdd(nil, &add))["id"].(string)
	rm := proto.Request{ID: "2", Cmd: "timer.remove", Params: map[string]json.RawMessage{"id": json.RawMessage(`"` + tid + `"`)}}
	if resp := s.handleTimerRemove(kid, &rm); resp.OK || resp.Error.Code != proto.ErrUnauthorized {
		t.Fatalf("a named token removed a timer: %+v", resp)
	}
	if resp := s.handleTimerList(kid, &proto.Request{ID: "3", Cmd: "timer.list"}); !resp.OK {
		t.Fatalf("a named token could not list: %+v", resp)
	}
}

// The steward's daily report text carries {date}, which the systemd script
// it comes from fills in with today's date. A timer that sent it as it is
// would hand the steward a literal "{date}", so the timer fills it in too.
func TestATimersDatePlaceholderIsTodaysDateWhenItFires(t *testing.T) {
	s := timerServer(t)
	id, _ := startKillable(t, s, "Yew")
	roundTrip(t, s, `{"id":"1","cmd":"timer.add","label":"Yew","in":"1s","text":"the brief for {date}, and {date} again"}`)
	close(s.recoveryDone)
	s.StartTimers()
	today := time.Now().Format("2006-01-02")
	waitQueued(t, s, id, "the brief for "+today+", and "+today+" again")
	if strings.Contains(queuedText(s, id), "{date}") {
		t.Fatal("the placeholder reached the pane")
	}
	// The stored text keeps the placeholder, so tomorrow's line has tomorrow's date.
	m := result(t, roundTrip(t, s, `{"id":"2","cmd":"timer.list"}`)[0])
	if rows := m["timers"].([]any); len(rows) != 0 {
		t.Fatalf("a once timer is still listed: %v", rows)
	}
}

func TestTimerTextFillsInTheDateAndNothingElse(t *testing.T) {
	at := time.Date(2026, 11, 12, 4, 30, 0, 0, time.Local)
	for in, want := range map[string]string{
		"brief {date}":   "brief 2026-11-12",
		"no placeholder": "no placeholder",
		"{Date} {dates}": "{Date} {dates}",
		"{date}{date}":   "2026-11-122026-11-12",
	} {
		if got := timerText(in, at); got != want {
			t.Errorf("timerText(%q) = %q, want %q", in, got, want)
		}
	}
}
