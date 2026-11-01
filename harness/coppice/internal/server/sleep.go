package server

// The sleep watch (owner's ruling, 12 November 2026): a pane that stays
// quiet for the sleep wait (two hours unless [recover] sleep_after_minutes
// says otherwise) is ended to free its memory. One Claude session holds
// about 290 MB. Its record stays, ended "sleep", and keeps its session id.
// A send, a message or a timer for it wakes it on the same session, and
// what was sent waits in the kept prompts until it is back, so nothing is
// lost.
//
// A pane sleeps only when nothing can be lost: its turn has ended, nothing
// waits for it or in it, and its own scope uses next to no CPU. See
// sleepBlock for every rule.

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/opendaisugi/coppice/internal/detect"
	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/proto"
)

// sleepCPUMsPerMin is the most CPU a quiet pane's scope may use, in
// milliseconds per minute. On the floor of 13 November 2026 nineteen idle
// Claude panes used 120 to 500 ms a minute; a build or a test run in the
// background uses tens of seconds.
const sleepCPUMsPerMin = 2000

// sleepFacts is what the floor knows of one live pane when it asks
// whether the pane may sleep.
type sleepFacts struct {
	steward  bool // the floor's steward never sleeps: the talk queue waits on it
	held     bool
	noResume bool // no session id, or its harness has no resume_args
	// turnIdle: the warden or the headless stream said the turn ended.
	turnIdle      bool
	screenWorking bool // the screen reads working, background agents included
	question      bool // on a prompt or a question
	queued        bool // prompts wait for it or are going to it
	typed         bool // a half line sits in its input box
	children      bool // a subagent of it has not finished
	cpuKnown      bool
	cpuMsPerMin   int64
}

// sleepBlock is why a pane with facts f must stay awake, or "" when it may
// sleep.
func sleepBlock(f sleepFacts) string {
	switch {
	case f.steward:
		return "it is the steward"
	case f.held:
		return "it is held down"
	case f.noResume:
		return "it has no session to wake on"
	case !f.turnIdle:
		return "its turn has not ended"
	case f.screenWorking:
		return "its screen reads working"
	case f.question:
		return "it waits on a prompt or a question"
	case f.queued:
		return "prompts wait for it"
	case f.typed:
		return "a line is half typed in it"
	case f.children:
		return "a subagent of it runs"
	case !f.cpuKnown:
		return "its CPU use is unknown"
	case f.cpuMsPerMin > sleepCPUMsPerMin:
		return "something in it uses CPU"
	}
	return ""
}

// sleepFields is the sleep watch's state on the Server.
type sleepFields struct {
	sleepMu sync.Mutex
	// quietSince is when each live pane was first seen quiet in a row.
	quietSince map[string]time.Time
	// cpuSeen is the last CPU reading of each pane's scope.
	cpuSeen map[string]cpuSample
	// wokeAs maps a pane that slept to the pane that woke in its place,
	// so a send to the old id still arrives.
	wokeAs map[string]string
	// sleepFactsFn reads a pane's facts. Nil reads the real ones; a test
	// sets its own.
	sleepFactsFn func(id string) sleepFacts
	// wakeMu runs one wake at a time, start to end, so a send kept while
	// another wake hands on the kept prompts is handed on by the next.
	wakeMu sync.Mutex
	// waking holds each id a wake was started for. A send to such an id
	// that finds its record gone waits for the wake to end, then follows
	// it to the pane that woke.
	waking map[string]bool
}

type cpuSample struct {
	usec int64
	at   time.Time
}

// StartSleepWatch runs the sleep watch until the server closes. It does
// nothing when the sleep wait is zero or the floor brings nothing back by
// itself: a pane that slept must be able to wake.
func (s *Server) StartSleepWatch() {
	after := s.cfg.Recover.SleepAfter
	if after <= 0 || !s.cfg.Recover.Auto {
		return
	}
	go func() {
		for {
			select {
			case <-s.talkStop:
				return
			case <-time.After(s.waits.sleepPollOr()):
			}
			if s.isClosed() {
				return
			}
			s.sleepPass(time.Now(), after)
		}
	}()
}

// sleepPass looks at every live pane once and sleeps each that has been
// quiet for after.
func (s *Server) sleepPass(now time.Time, after time.Duration) {
	s.liveMu.RLock()
	ids := make([]string, 0, len(s.live))
	for id := range s.live {
		ids = append(ids, id)
	}
	s.liveMu.RUnlock()
	read := s.sleepFactsFn
	if read == nil {
		read = s.sleepFactsOf
	}
	s.sleepMu.Lock()
	if s.quietSince == nil {
		s.quietSince = map[string]time.Time{}
	}
	seen := map[string]bool{}
	s.sleepMu.Unlock()
	for _, id := range ids {
		rec, ok := s.tree.Pane(id)
		if !ok || rec.Closed {
			continue
		}
		if lp, ok := s.Live(id); ok && lp.sleep.Load() {
			continue // falling asleep already
		}
		seen[id] = true
		why := sleepBlock(read(id))
		s.sleepMu.Lock()
		since, was := s.quietSince[id]
		switch {
		case why != "":
			delete(s.quietSince, id)
		case !was:
			s.quietSince[id] = now
		}
		s.sleepMu.Unlock()
		if why == "" && was && now.Sub(since) >= after {
			s.sleepPane(id, now.Sub(since))
		}
	}
	s.sleepMu.Lock()
	for id := range s.quietSince {
		if !seen[id] {
			delete(s.quietSince, id)
		}
	}
	for id := range s.cpuSeen {
		if !seen[id] {
			delete(s.cpuSeen, id)
		}
	}
	s.sleepMu.Unlock()
}

// sleepFactsOf reads the real facts of live pane id.
func (s *Server) sleepFactsOf(id string) sleepFacts {
	var f sleepFacts
	rec, ok := s.tree.Pane(id)
	if !ok {
		return sleepFacts{noResume: true}
	}
	f.steward = s.isTrackedSteward(id) || isStewardLabel(cleanLabel(rec.Label))
	f.held = rec.Held
	f.noResume = !resumable(rec)
	// The turn ended by the hook's own report, and nothing has run since.
	// The merged state forgets a hook idle once a process or manifest idle
	// replaces it, so the pane's own stamp is read (CP-R-56).
	if lp, ok := s.Live(id); ok && lp.wardenIdleSince.Load() != 0 {
		if ev, ok := s.effectiveState(id); ok && ev.State == proto.StateIdle {
			f.turnIdle = true
		}
	}
	if v, ok := s.screenRaw(id); ok && v.Matched {
		f.screenWorking = v.State == detect.StateWorking
		f.question = s.waitsOnQuestion(id, v)
	}
	if ev, ok := s.effectiveCurrent(id); ok && ev.State == proto.StateBlocked {
		f.question = true
	}
	f.queued = !s.queueIdle(id)
	s.holdsMu.Lock()
	f.typed = s.typed[id]
	s.holdsMu.Unlock()
	for _, k := range s.childrenOf(id) {
		if k["state"] != proto.StateDone {
			f.children = true
		}
	}
	f.cpuMsPerMin, f.cpuKnown = s.cpuRate(id)
	return f
}

// resumable reports whether ended record rec would come back on its own
// session: what pane.resume does with it.
func resumable(rec layout.Pane) bool {
	if rec.HarnessSessionID == "" {
		return false
	}
	if rec.Kind == layout.KindHeadless {
		return true
	}
	_, ok := resumeArgvFor(rec.Harness, rec.HarnessSessionID, rec.ExtraArgs)
	return ok
}

// cpuRate is the CPU pane id's scope used per minute since the last pass,
// in milliseconds. ok is false on the first reading and for a pane with no
// scope of its own.
func (s *Server) cpuRate(id string) (int64, bool) {
	lp, ok := s.Live(id)
	if !ok || lp.scope == "" || lp.PTY == nil || lp.ptyGone() {
		return 0, false
	}
	cg, ok := s.memWorldOr().PaneCgroup(lp.PTY.Pid(), lp.scope)
	if !ok {
		return 0, false
	}
	usec, ok := cgroupCPUUsec(cg)
	if !ok {
		return 0, false
	}
	now := time.Now()
	s.sleepMu.Lock()
	defer s.sleepMu.Unlock()
	if s.cpuSeen == nil {
		s.cpuSeen = map[string]cpuSample{}
	}
	last, had := s.cpuSeen[id]
	s.cpuSeen[id] = cpuSample{usec: usec, at: now}
	mins := now.Sub(last.at).Minutes()
	if !had || mins <= 0 || usec < last.usec {
		return 0, false
	}
	return int64(float64(usec-last.usec) / 1000 / mins), true
}

// cgroupCPUUsec is the usage_usec of a cgroup's cpu.stat.
func cgroupCPUUsec(cg string) (int64, bool) {
	b, err := os.ReadFile(filepath.Join(cgroupRoot, cg, "cpu.stat"))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// sleepPane ends quiet pane id to free its memory. Its record stays,
// ended "sleep".
func (s *Server) sleepPane(id string, quiet time.Duration) {
	lp, ok := s.Live(id)
	if !ok || lp.PTY == nil {
		return
	}
	label := s.labelOf(id)
	mins := int(quiet / time.Minute)
	s.Note(fmt.Sprintf("%s was quiet for %d min and is asleep now, to free its memory. A send or a timer for it wakes it on the same session.", label, mins), id)
	log.Printf("sleep: %s (%s) asleep after %d min quiet", label, id, mins)
	lp.sleep.Store(true)
	s.sleepMu.Lock()
	delete(s.quietSince, id)
	s.sleepMu.Unlock()
	go func() { _ = lp.PTY.Close() }()
}

// sleptEnded runs once a pane that was put to sleep has ended. A prompt
// that came in between the last look and the end was kept for it: then it
// wakes at once.
func (s *Server) sleptEnded(id string) {
	s.promptMu.Lock()
	n := len(s.parked[id])
	s.promptMu.Unlock()
	if n > 0 {
		s.markWaking(id)
		go s.wake(id, "a send that came as it fell asleep")
	}
}

// markWaking records that a wake was started for id.
func (s *Server) markWaking(id string) {
	s.sleepMu.Lock()
	if s.waking == nil {
		s.waking = map[string]bool{}
	}
	s.waking[id] = true
	s.sleepMu.Unlock()
}

func (s *Server) wakeStarted(id string) bool {
	s.sleepMu.Lock()
	defer s.sleepMu.Unlock()
	return s.waking[id]
}

// wake brings back sleeping pane id on its session. Every send kept for it
// follows the wake line, in order.
func (s *Server) wake(id, why string) string {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	if _, ok := s.tree.Pane(id); !ok {
		// An earlier wake brought it back: what was kept since goes to
		// the pane that woke.
		if newID := s.wokenAs(id); newID != "" {
			s.unpark(id, newID)
			return newID
		}
		return ""
	}
	newID := s.bringBack(id, fmt.Sprintf(
		"coppice: this pane was asleep to free memory and woke for %s. Your start-up text is a replay: do not act on it. Run git status first, then read what follows.", why))
	if newID == "" {
		return ""
	}
	s.sleepMu.Lock()
	if s.wokeAs == nil {
		s.wokeAs = map[string]string{}
	}
	s.wokeAs[id] = newID
	s.sleepMu.Unlock()
	log.Printf("sleep: %s woke as %s for %s", id, newID, why)
	// A send that was kept after bringBack handed on the kept prompts.
	s.unpark(id, newID)
	return newID
}

// wokenAs is the pane that woke in place of id, followed through each
// later sleep, or "" when id never slept and woke.
func (s *Server) wokenAs(id string) string {
	s.sleepMu.Lock()
	defer s.sleepMu.Unlock()
	cur := ""
	for i := 0; i < 64; i++ {
		next, ok := s.wokeAs[id]
		if !ok {
			break
		}
		cur, id = next, next
	}
	return cur
}

// sendAsleep takes a prompt for pane id when id is asleep, or slept and
// woke under a new id. ok is false when id is neither: the caller goes on
// as before.
func (s *Server) sendAsleep(c *Client, r *proto.Request, id, text string) (proto.Response, bool) {
	rec, ok := s.tree.Pane(id)
	if !ok || !rec.Closed {
		if ok {
			return proto.Response{}, false
		}
		newID := s.wokenAs(id)
		if newID == "" && s.wakeStarted(id) {
			// The wake removed the record and has not yet said where
			// the pane went: wait for it to end.
			s.wakeMu.Lock()
			s.wakeMu.Unlock() //nolint:staticcheck // a wait, not a guard
			newID = s.wokenAs(id)
		}
		if newID == "" {
			return proto.Response{}, false
		}
		return s.promptReply(c, r, newID, text), true
	}
	if rec.EndedBy != layout.EndedBySleep {
		return proto.Response{}, false
	}
	s.keepFor(id, text, senderPane(c))
	label := s.labelOf(id)
	s.markWaking(id)
	go s.wake(id, "a send")
	return proto.OKResp(r.ID, map[string]any{
		"pane": id, "sent": 0, "queued": 1, "asleep": true,
		"note": fmt.Sprintf("%s was asleep. It wakes on its session now and gets this when it is back.", label),
	}), true
}

// keepFor keeps one prompt for ended pane id, after any kept already, and
// saves the kept prompts to disk at once.
func (s *Server) keepFor(id, text, from string) {
	s.promptMu.Lock()
	s.parked[id] = append(s.parked[id], savedPrompt{Text: text, From: from})
	s.savePromptsLocked()
	s.promptMu.Unlock()
}

// asleepRows is one row for each pane asleep now, newest label first by
// the time it fell asleep.
func (s *Server) asleepRows() []map[string]any {
	out := []map[string]any{}
	for _, p := range s.tree.Panes() {
		if !p.Closed || p.EndedBy != layout.EndedBySleep {
			continue
		}
		out = append(out, map[string]any{"id": p.ID, "label": cleanLabel(p.Label), "since": p.EndedAt})
	}
	return out
}
