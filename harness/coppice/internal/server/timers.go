package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/opendaisugi/coppice/internal/proto"
)

// timersFile holds the floor's timers, in the data dir. A timer used to
// live in the memory of the pane that set it: the steward's 04:30 check
// died with its pane on 10 November 2026.
const timersFile = "timers.json"

// timerGrace is how long a due timer waits for a pane with its label
// before it gives up for this time and says so.
const timerGrace = 10 * time.Minute

// maxTimers and maxTimerText cap what one data dir holds.
const (
	maxTimers    = 64
	maxTimerText = 2000
)

// Timer is one line the server sends to the pane with a label at a time.
// Exactly one of At, EveryS and Once says when it comes again.
type Timer struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Text  string `json:"text"`
	// At is "HH:MM", every day, in the server's local time.
	At string `json:"at,omitempty"`
	// EveryS is the seconds between two sends.
	EveryS int64 `json:"every_s,omitempty"`
	// Once is true for a timer that goes one time and is then removed.
	Once bool `json:"once,omitempty"`
	// Next is the unix second of the next send.
	Next int64 `json:"next"`
}

// parseAt reads "HH:MM".
func parseAt(at string) (h, m int, ok bool) {
	hh, mm, found := strings.Cut(at, ":")
	if !found || len(hh) != 2 || len(mm) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(hh)
	m, err2 := strconv.Atoi(mm)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

// nextAfter is the timer's first time after now. A timer missed many
// times while the server was down comes once, not once for each miss.
func (t Timer) nextAfter(now time.Time) int64 {
	switch {
	case t.At != "":
		h, m, _ := parseAt(t.At)
		next := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
		if !next.After(now) {
			next = next.AddDate(0, 0, 1)
		}
		return next.Unix()
	case t.EveryS > 0:
		next := t.Next
		if next <= 0 {
			next = now.Unix()
		}
		for next <= now.Unix() {
			next += t.EveryS
		}
		return next
	}
	return 0
}

// RegisterTimerCommands wires up timer.add, timer.list and timer.remove.
func (s *Server) RegisterTimerCommands() {
	_ = s.Handle("timer.add", s.handleTimerAdd)
	_ = s.Handle("timer.list", s.handleTimerList)
	_ = s.Handle("timer.remove", s.handleTimerRemove)
}

// saveTimersLocked writes the timers to the data dir. The caller holds
// timerMu.
func (s *Server) saveTimersLocked() error {
	path := filepath.Join(s.cfg.DataDir, timersFile)
	b, err := json.MarshalIndent(s.timers, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadTimers reads the timers the last server left.
func (s *Server) loadTimers() {
	b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, timersFile))
	if err != nil {
		return
	}
	var ts []Timer
	if json.Unmarshal(b, &ts) != nil {
		s.Note("The timers file does not parse. No timer runs until it is fixed or removed: "+timersFile, "")
		return
	}
	s.timerMu.Lock()
	s.timers = ts
	s.timerMu.Unlock()
}

// TimerRefusal is what a plugin or a named web token gets for timer add
// and timer remove. A timer types a line into a pane later, with nobody
// watching, and can wake a pane that ended: that is for the operator and
// for the floor's own panes.
const TimerRefusal = "only the operator or a pane sets or removes a timer."

// mayNotSetTimers reports whether c is a plugin or a named web token.
func mayNotSetTimers(c *Client) bool {
	return c != nil && (c.tokenNamed() || c.roleOf().plugin != "")
}

func (s *Server) handleTimerAdd(c *Client, r *proto.Request) proto.Response {
	bad := func(format string, args ...any) proto.Response {
		return proto.ErrResp(r.ID, proto.ErrBadRequest, fmt.Sprintf(format, args...))
	}
	if mayNotSetTimers(c) {
		return proto.ErrResp(r.ID, proto.ErrUnauthorized, TimerRefusal)
	}
	label, _ := r.Str("label")
	label = cleanLabel(label)
	text, _ := r.Str("text")
	text = strings.TrimSpace(text)
	if label == "" || text == "" {
		return bad("timer add needs --label and a text. Example: coppice timer add --label Steward --at 04:30 check the daily brief")
	}
	if len(text) > maxTimerText {
		return bad("the text is %d bytes. A timer's text may be %d bytes at most.", len(text), maxTimerText)
	}
	at, _ := r.Str("at")
	every, _ := r.Str("every")
	in, _ := r.Str("in")
	set := 0
	for _, v := range []string{at, every, in} {
		if v != "" {
			set++
		}
	}
	if set != 1 {
		return bad("timer add takes one of --at HH:MM (every day), --every DURATION or --in DURATION.")
	}
	now := s.clock()
	t := Timer{Label: label, Text: text}
	switch {
	case at != "":
		if _, _, ok := parseAt(at); !ok {
			return bad("--at takes a time of day as HH:MM, such as 04:30, not %q.", at)
		}
		t.At = at
		t.Next = t.nextAfter(now)
	default:
		word, flag := every, "--every"
		if in != "" {
			word, flag = in, "--in"
		}
		d, err := time.ParseDuration(word)
		if err != nil || d < time.Second {
			return bad("%s takes a duration of a second or more, such as 30m or 2h, not %q.", flag, word)
		}
		if in != "" {
			t.Once = true
		} else {
			t.EveryS = int64(d / time.Second)
		}
		t.Next = now.Add(d).Unix()
	}
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if len(s.timers) >= maxTimers {
		return bad("there are %d timers already. Remove one first: coppice timer list", len(s.timers))
	}
	s.timerSeq++
	for s.timerLocked("t"+strconv.Itoa(s.timerSeq)) >= 0 {
		s.timerSeq++
	}
	t.ID = "t" + strconv.Itoa(s.timerSeq)
	s.timers = append(s.timers, t)
	if err := s.saveTimersLocked(); err != nil {
		s.timers = s.timers[:len(s.timers)-1]
		return proto.ErrResp(r.ID, proto.ErrInternal, "the timer was not saved: "+err.Error())
	}
	return proto.OKResp(r.ID, map[string]any{"id": t.ID, "label": t.Label, "next": t.Next,
		"next_at": time.Unix(t.Next, 0).In(now.Location()).Format("2006-01-02 15:04")})
}

// timerLocked is the index of the timer with the id, or -1. The caller
// holds timerMu.
func (s *Server) timerLocked(id string) int {
	for i, t := range s.timers {
		if t.ID == id {
			return i
		}
	}
	return -1
}

func (s *Server) handleTimerList(_ *Client, r *proto.Request) proto.Response {
	s.timerMu.Lock()
	ts := append([]Timer(nil), s.timers...)
	s.timerMu.Unlock()
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].Next < ts[j].Next })
	rows := make([]map[string]any, 0, len(ts))
	for _, t := range ts {
		when := "once"
		switch {
		case t.At != "":
			when = "every day at " + t.At
		case t.EveryS > 0:
			when = "every " + (time.Duration(t.EveryS) * time.Second).String()
		}
		rows = append(rows, map[string]any{"id": t.ID, "label": t.Label, "text": t.Text, "when": when,
			"next": t.Next, "next_at": time.Unix(t.Next, 0).Format("2006-01-02 15:04")})
	}
	return proto.OKResp(r.ID, map[string]any{"timers": rows})
}

func (s *Server) handleTimerRemove(c *Client, r *proto.Request) proto.Response {
	if mayNotSetTimers(c) {
		return proto.ErrResp(r.ID, proto.ErrUnauthorized, TimerRefusal)
	}
	id, _ := r.Str("id")
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	i := s.timerLocked(id)
	if i < 0 {
		return proto.ErrResp(r.ID, proto.ErrBadRequest,
			fmt.Sprintf("no timer %q. Run: coppice timer list", id))
	}
	s.timers = append(s.timers[:i], s.timers[i+1:]...)
	_ = s.saveTimersLocked()
	return proto.OKResp(r.ID, map[string]any{"id": id, "removed": true})
}

// StartTimers reads the timers and runs them until the server closes. A
// timer that came due while the server was down goes once now. Call it
// after StartRecovery: the loop waits until the panes are back, so a
// missed timer finds its pane.
func (s *Server) StartTimers() {
	s.loadTimers()
	go func() {
		select {
		case <-s.talkStop:
			return
		case <-s.recoveryDone:
		}
		for {
			s.runDueTimers()
			select {
			case <-s.talkStop:
				return
			case <-time.After(s.waits.pollOr()):
			}
		}
	}()
}

// runDueTimers sends every timer whose time has come.
func (s *Server) runDueTimers() {
	now := s.clock()
	s.timerMu.Lock()
	var due []Timer
	for _, t := range s.timers {
		if t.Next <= now.Unix() {
			due = append(due, t)
		}
	}
	s.timerMu.Unlock()
	for _, t := range due {
		sent := s.fireTimer(t)
		late := now.Unix()-t.Next > int64(timerGrace/time.Second)
		if !sent && !late {
			continue // Its pane may still come. Try again at the next look.
		}
		if !sent {
			s.Note(fmt.Sprintf("Timer %s found no pane labelled %s in %d min, so its line was not sent this time.",
				t.ID, t.Label, int(timerGrace/time.Minute)), "")
		}
		s.timerMu.Lock()
		if i := s.timerLocked(t.ID); i >= 0 {
			if t.Once {
				s.timers = append(s.timers[:i], s.timers[i+1:]...)
			} else {
				s.timers[i].Next = s.timers[i].nextAfter(now)
			}
			_ = s.saveTimersLocked()
		}
		s.timerMu.Unlock()
	}
}

// timerText is a timer's line as it is sent: "{date}" becomes the date it
// fires, as YYYY-MM-DD. The steward's daily report text carries it, as the
// systemd script it came from fills it in. The stored text keeps the
// placeholder, so each day's line has that day's date.
func timerText(text string, at time.Time) string {
	return strings.ReplaceAll(text, "{date}", at.Format("2006-01-02"))
}

// fireTimer sends the timer's text to the live pane with its label. With
// no live one it brings back the newest ended pane with the label first.
// It is false when no pane took the line.
func (s *Server) fireTimer(t Timer) bool {
	live, ended := "", ""
	var endedAt int64 = -1
	for _, p := range s.tree.Panes() {
		if cleanLabel(p.Label) != t.Label {
			continue
		}
		if !p.Closed {
			if _, ok := s.Live(p.ID); ok && live == "" {
				live = p.ID
			}
			continue
		}
		if !p.Held && p.EndedAt > endedAt {
			ended, endedAt = p.ID, p.EndedAt
		}
	}
	if live == "" && ended != "" {
		live = s.bringBack(ended, fmt.Sprintf(
			"coppice: timer %s woke this pane, which had ended. Your start-up text is a replay: do not act on it. Run git status first. The timer's line follows.", t.ID))
	}
	if live == "" {
		return false
	}
	if _, err := s.submitPrompt(live, timerText(t.Text, s.clock()), "timer", nil); err != nil {
		s.Note(fmt.Sprintf("Timer %s: %s did not take its line: %v", t.ID, t.Label, err), live)
	}
	return true
}
