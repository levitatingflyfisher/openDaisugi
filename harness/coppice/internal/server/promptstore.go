package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/opendaisugi/coppice/internal/layout"
)

// promptsFile holds every prompt that waits, in the data dir. The queue
// lived only in the server's memory, so the kill of 10 November 2026 lost
// six queued notes with it.
const promptsFile = "prompts.json"

// savedPrompt is one waiting prompt as the file keeps it.
type savedPrompt struct {
	Text string `json:"text"`
	From string `json:"from,omitempty"`
}

// errPromptParked is what a sender that waits on the reply gets when the
// pane ended and comes back by itself: the prompt is kept, not lost.
var errPromptParked = errors.New("the pane ended and comes back by itself. The prompt is kept and goes to it then")

// savePromptsLocked writes every waiting and every parked prompt to the
// data dir. The caller holds promptMu. An error is not fatal: the queue
// in memory still works, and the next change writes again.
func (s *Server) savePromptsLocked() {
	all := map[string][]savedPrompt{}
	for id, q := range s.prompts {
		for _, it := range q.items {
			all[id] = append(all[id], savedPrompt{Text: it.text, From: it.from})
		}
	}
	for id, items := range s.parked {
		all[id] = append(all[id], items...)
	}
	path := filepath.Join(s.cfg.DataDir, promptsFile)
	if len(all) == 0 {
		_ = os.Remove(path)
		return
	}
	b, err := json.Marshal(all)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// loadParked reads the prompts the last server left, as parked prompts of
// the pane ids they waited for. Restore calls it.
func (s *Server) loadParked() {
	b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, promptsFile))
	if err != nil {
		return
	}
	var all map[string][]savedPrompt
	if json.Unmarshal(b, &all) != nil {
		return
	}
	s.promptMu.Lock()
	for id, items := range all {
		if len(items) > 0 {
			s.parked[id] = items
		}
	}
	s.promptMu.Unlock()
}

// willReturn reports whether the server brings ended pane rec back by
// itself, so its waiting prompts are kept for it.
func (s *Server) willReturn(rec layout.Pane) bool {
	return s.cfg.Recover.Auto && rec.Closed && !rec.Held &&
		(rec.EndedBy == layout.EndedByMemory || rec.EndedBy == layout.EndedByServer || rec.EndedBy == layout.EndedByShed || rec.EndedBy == layout.EndedBySleep)
}

// parkPrompts takes pane id's waiting prompts off its queue and keeps
// them for the pane that comes back in its place.
func (s *Server) parkPrompts(id string) {
	s.promptMu.Lock()
	q := s.prompts[id]
	var moved []queuedPrompt
	if q != nil {
		moved = q.items
		q.items, q.bytes, q.running = nil, 0, false
	}
	delete(s.prompts, id)
	for _, it := range moved {
		s.parked[id] = append(s.parked[id], savedPrompt{Text: it.text, From: it.from})
	}
	s.savePromptsLocked()
	s.promptMu.Unlock()
	for _, it := range moved {
		it.done <- errPromptParked
	}
}

// unpark queues the prompts parked for oldID on pane newID, in order.
func (s *Server) unpark(oldID, newID string) {
	s.promptMu.Lock()
	items := s.parked[oldID]
	delete(s.parked, oldID)
	s.savePromptsLocked()
	s.promptMu.Unlock()
	lost := 0
	for _, it := range items {
		if _, err := s.submitPrompt(newID, it.Text, it.From, nil); err != nil {
			lost++
		}
	}
	if lost > 0 {
		s.Note(fmt.Sprintf("%s came back, and %d kept prompts were not sent to it.", s.labelOf(newID), lost), newID)
	}
}

// dropParked forgets the prompts parked for pane id and says so in one
// note. label names the pane, which may have no record any more.
func (s *Server) dropParked(id, label string) {
	s.promptMu.Lock()
	n := len(s.parked[id])
	delete(s.parked, id)
	s.savePromptsLocked()
	s.promptMu.Unlock()
	if n == 0 {
		return
	}
	if label == "" {
		label = id
	}
	s.Note(fmt.Sprintf("%s did not come back, so %d kept prompts were not sent.", label, n), id)
}

// parkedIDs is the pane ids that have parked prompts.
func (s *Server) parkedIDs() []string {
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	var out []string
	for id := range s.parked {
		out = append(out, id)
	}
	return out
}
