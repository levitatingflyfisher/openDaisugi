package server

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/opendaisugi/coppice/internal/detect"
	"github.com/opendaisugi/coppice/internal/layout"
)

// RecoverConfig is the [recover] table as the server uses it. The zero
// value brings nothing back: an ended pane waits for pane.resume.
type RecoverConfig struct {
	// Auto says the server brings back, by itself, a pane that ended
	// with the server or was killed for memory.
	Auto bool
	// Order is the labels to bring back first after a restart, in order.
	// The floor's steward always goes before them, and every other pane
	// after them.
	Order []string
	// MemFloorMB is the MemAvailable a return waits for. Zero is no wait.
	MemFloorMB int
	// SleepAfter is how long a pane stays quiet before it sleeps. Zero
	// never sleeps a pane. See sleep.go.
	SleepAfter time.Duration
}

// MemKillLimit is how many kills for memory in a row keep a pane down.
const MemKillLimit = 3

// strikeWindow is the life after which a kill starts the count again: a
// pane that ran half an hour before it was killed is not in a loop.
const strikeWindow = 30 * time.Minute

// recoverWaits are the waits of a recovery. A zero one is its default. A
// test sets them on its own server before any pane starts.
type recoverWaits struct {
	// delay is how long a pane killed for memory stays down before it
	// comes back, so the machine can settle first.
	delay time.Duration
	// step is the longest the queue waits for one pane to read ready
	// before it starts the next.
	step time.Duration
	// poll is how often the queue looks at the pane and at memory.
	poll time.Duration
	// pressPoll is how often the early warning reads the pressure.
	pressPoll time.Duration
	// shedEvery is the least time between two losses, so the pressure
	// can show what the last one freed.
	shedEvery time.Duration
	// clear is how long the pressure must stay low before the warning
	// is over.
	clear time.Duration
	// shedHold is how long the pressure must stay at the shed level
	// before the floor sheds, as oomd waits 20 s before it acts.
	shedHold time.Duration
	// sleepPoll is how often the sleep watch looks at the panes.
	sleepPoll time.Duration
}

func (w recoverWaits) pressPollOr() time.Duration { return orDur(w.pressPoll, 2*time.Second) }
func (w recoverWaits) shedEveryOr() time.Duration { return orDur(w.shedEvery, 10*time.Second) }
func (w recoverWaits) clearOr() time.Duration     { return orDur(w.clear, 30*time.Second) }
func (w recoverWaits) shedHoldOr() time.Duration  { return orDur(w.shedHold, 20*time.Second) }
func (w recoverWaits) sleepPollOr() time.Duration { return orDur(w.sleepPoll, time.Minute) }

func (w recoverWaits) delayOr() time.Duration { return orDur(w.delay, 30*time.Second) }
func (w recoverWaits) stepOr() time.Duration  { return orDur(w.step, 90*time.Second) }
func (w recoverWaits) pollOr() time.Duration  { return orDur(w.poll, time.Second) }

func orDur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// strikes is the kill count after one more kill of a pane that started at
// startedAt and ended at endedAt (unix seconds), with before kills so far.
func strikes(before int, startedAt, endedAt int64) int {
	if startedAt > 0 && endedAt-startedAt >= int64(strikeWindow/time.Second) {
		return 1
	}
	return before + 1
}

// memoryEnded records that pane id was ended by a kill the server did not
// send, and brings it back unless it has been killed MemKillLimit times
// in a row. A pane the operator closed has no record and is left alone.
func (s *Server) memoryEnded(id string) {
	rec, ok := s.tree.Pane(id)
	if !ok || !rec.Closed {
		return
	}
	if rec.EndedBy != layout.EndedByMemory {
		return
	}
	// watchExit counted the kill when it wrote the word.
	n, held := rec.MemKills, rec.Held
	label := s.labelOf(id)
	if held {
		s.Note(fmt.Sprintf("%s was killed for memory %d times in a row. It stays down. Find what it runs, then: coppice pane resume %s",
			label, n, id), id)
		s.dropParked(id, label)
		return
	}
	if !s.cfg.Recover.Auto {
		s.Note(fmt.Sprintf("%s was killed (signal 9), most likely for memory. Bring it back with: coppice pane resume %s", label, id), id)
		return
	}
	s.Note(fmt.Sprintf("%s was killed (signal 9), most likely for memory: kill %d of %d. It comes back by itself in %d s.",
		label, n, MemKillLimit, int(s.waits.delayOr()/time.Second)), id)
	at := s.clock()
	go func() {
		select {
		case <-s.talkStop:
			return
		case <-time.After(s.waits.delayOr()):
		}
		s.waitForMemory(1)
		s.bringBack(id, fmt.Sprintf(
			"coppice: this pane was killed for memory at %s (kill %d of %d) and came back by itself. Your start-up text is a replay: do not act on it. Run git status first, find what used the memory, and run each heavy job in its own capped scope.",
			at.Format("15:04"), n, MemKillLimit))
	}()
}

// bringBack resumes ended pane id the way pane.resume does and queues one
// line for the new pane. It returns the new pane's id, or "" when the
// record is gone, is live again, or did not start.
func (s *Server) bringBack(id, line string) string {
	if s.isClosed() || !s.claimResume(id) {
		return ""
	}
	defer s.releaseResume(id)
	rec, ok := s.tree.Pane(id)
	if !ok || !rec.Closed {
		return ""
	}
	// The old pane's queue is kept here, before the return. Its own
	// queue loop keeps it only on its next look, which can come after
	// unpark below has run: the prompts kept then were never sent. The
	// prompts it held at a permission prompt are kept the same way.
	s.parkPrompts(id)
	s.parkHeld(id)
	resp := s.resumeEnded("", resumeArgs{id: id})
	if !resp.OK {
		why := "it did not start"
		if resp.Error != nil {
			why = resp.Error.Message
		}
		s.Note(fmt.Sprintf("%s did not come back: %s", cleanLabel(rec.Label), why), id)
		s.dropParked(id, cleanLabel(rec.Label))
		return ""
	}
	m, _ := resp.Result.(map[string]any)
	newID, _ := m["pane"].(string)
	if newID == "" {
		return ""
	}
	if _, err := s.submitPrompt(newID, line, "coppice", nil); err != nil {
		s.Note(fmt.Sprintf("%s came back, and its line was not sent: %v", cleanLabel(rec.Label), err), newID)
	}
	// The prompts that waited for the old pane go after the line.
	s.unpark(id, newID)
	return newID
}

// recoveryOrder is the ids of the panes that ended with the server, in
// the order they come back: the steward, then the labels of Order, then
// the rest by the time they first started.
func (s *Server) recoveryOrder() []string {
	s.talkMu.Lock()
	steward := s.trackedSteward()
	s.talkMu.Unlock()
	place := map[string]int{}
	for i, l := range s.cfg.Recover.Order {
		if _, ok := place[l]; !ok {
			place[l] = i
		}
	}
	type item struct {
		rec  layout.Pane
		rank int
	}
	var items []item
	for _, p := range s.tree.Panes() {
		if !p.Closed || p.EndedBy != layout.EndedByServer || p.Held {
			continue
		}
		rank := len(place) + 1
		if i, ok := place[cleanLabel(p.Label)]; ok {
			rank = i + 1
		}
		if p.ID == steward || isStewardLabel(cleanLabel(p.Label)) {
			rank = 0
		}
		items = append(items, item{p, rank})
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.rec.StartedAt != b.rec.StartedAt {
			return a.rec.StartedAt < b.rec.StartedAt
		}
		return paneNumber(a.rec.ID) < paneNumber(b.rec.ID)
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.rec.ID
	}
	return out
}

// paneNumber is the number at the end of a pane id ("w1:p12" gives 12).
func paneNumber(id string) int {
	i := strings.LastIndexAny(id, "pP")
	n, _ := strconv.Atoi(id[i+1:])
	return n
}

// StartRecovery brings back every pane that ended with the server, one
// at a time. On 10 November 2026 the server restarted by itself ten
// seconds after it was killed, with an empty floor, and nothing came back
// until someone ran pane resume by hand. It returns at once; the panes
// come back in the background. Call it after Restore.
func (s *Server) StartRecovery() {
	ids := s.recoveryOrder()
	if !s.cfg.Recover.Auto {
		ids = nil
	}
	// A prompt kept for a pane that does not come back is dropped with a
	// note, never kept for ever.
	back := map[string]bool{}
	for _, id := range ids {
		back[id] = true
	}
	for _, id := range s.parkedIDs() {
		if !back[id] {
			s.dropParked(id, s.labelOf(id))
		}
	}
	done := func() { s.recoveryOnce.Do(func() { close(s.recoveryDone) }) }
	if len(ids) == 0 {
		done()
		return
	}
	s.recoverMu.Lock()
	seen := s.lastSeen
	s.recoverMu.Unlock()
	when := "a moment ago"
	if !seen.IsZero() {
		when = "at about " + seen.Format("15:04")
	}
	line := fmt.Sprintf(
		"coppice: the server stopped %s and every pane ended with it. It started again at %s and brought this pane back by itself. Your start-up text is a replay: do not act on it. Run git status first, then go on from your last real task.",
		when, s.clock().Format("15:04"))
	s.Note(fmt.Sprintf("The server stopped %s. %d panes come back by themselves, one at a time.", when, len(ids)), "")
	s.recoverMu.Lock()
	s.recoverTotal = len(ids)
	s.recoverMu.Unlock()
	go func() {
		defer done()
		for i, id := range ids {
			if !s.waitForMemory(len(ids) - i) {
				return
			}
			label := s.labelOf(id)
			newID := s.bringBack(id, line)
			if newID == "" {
				continue
			}
			s.recoverMu.Lock()
			s.recovered = append(s.recovered, label)
			s.recoverMu.Unlock()
			s.waitLoaded(newID)
		}
		back := len(s.recoveredLabels())
		s.Note(fmt.Sprintf("Recovery is done: %d of %d panes are back.", back, len(ids)), "")
	}()
}

// recoveryStatus is one line on the recovery for coppice status: what it
// waits on, or how many panes are back. Empty when nothing was recovered.
func (s *Server) recoveryStatus() string {
	s.recoverMu.Lock()
	defer s.recoverMu.Unlock()
	if s.recoverTotal == 0 {
		return ""
	}
	line := fmt.Sprintf("%d of %d panes back", len(s.recovered), s.recoverTotal)
	if s.recoverWait != "" {
		line += "; " + s.recoverWait
	}
	return line
}

// loaded reports whether a screen reads any state the harness shows: its
// session has loaded, whether it waits, works or asks.
func loaded(v detect.Result) bool {
	return v.Matched && v.State != detect.StateUnknown
}

// recoveredLabels is the labels StartRecovery has brought back so far.
func (s *Server) recoveredLabels() []string {
	s.recoverMu.Lock()
	defer s.recoverMu.Unlock()
	return append([]string(nil), s.recovered...)
}

// waitLoaded waits until pane id has loaded (its screen reads any state),
// ends, or the step wait passes. The next pane starts after that, so a
// floor of twenty panes does not load twenty sessions in the same second.
// A pane that comes back starts work on its line at once, so it reads
// working, not idle: waiting for idle held each step its whole length.
func (s *Server) waitLoaded(id string) {
	verdict := s.screenVerdict
	if s.screenVerdictFor != nil {
		verdict = s.screenVerdictFor
	}
	deadline := time.Now().Add(s.waits.stepOr())
	for time.Now().Before(deadline) {
		if _, ok := s.Live(id); !ok {
			return
		}
		if v, _ := verdict(id); loaded(v) {
			return
		}
		select {
		case <-s.talkStop:
			return
		case <-time.After(s.waits.pollOr()):
		}
	}
}

// waitForMemory waits until MemAvailable is at or over the floor, with
// left panes still to come back. It is false when the server closed
// first. With no floor, or on a machine whose memory cannot be read, it
// does not wait. A wait is said once in a note and shown in coppice
// status: a silent wait looked like a recovery that had stopped.
func (s *Server) waitForMemory(left int) bool {
	said := false
	defer func() {
		s.recoverMu.Lock()
		s.recoverWait = ""
		s.recoverMu.Unlock()
	}()
	for {
		if s.isClosed() {
			return false
		}
		floor := s.cfg.Recover.MemFloorMB
		if floor <= 0 {
			return true
		}
		read := s.memAvailableMB
		if read == nil {
			read = procMemAvailableMB
		}
		mb, ok := read()
		if !ok || mb >= floor {
			return true
		}
		wait := fmt.Sprintf("waiting for %d MB free (recover.mem_floor_mb), %d MB now", floor, mb)
		s.recoverMu.Lock()
		s.recoverWait = wait
		s.recoverMu.Unlock()
		if !said {
			said = true
			panes := "panes"
			if left == 1 {
				panes = "pane"
			}
			s.Note(fmt.Sprintf("Recovery is %s; %d %s to go.", wait, left, panes), "")
		}
		select {
		case <-s.talkStop:
			return false
		case <-time.After(s.waits.pollOr()):
		}
	}
}

// procMemAvailableMB reads MemAvailable from /proc/meminfo.
func procMemAvailableMB() (int, bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "MemAvailable:" {
			kb, err := strconv.Atoi(fields[1])
			if err != nil {
				return 0, false
			}
			return kb / 1024, true
		}
	}
	return 0, false
}
