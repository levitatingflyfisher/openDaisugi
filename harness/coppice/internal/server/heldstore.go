package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// heldFile holds every message held at a permission prompt, in the data
// dir. The hold lived only in the server's memory, so a server stop, or a
// pane killed for memory, lost what it held with no word to anyone.
//
// What happens to a held message when its pane goes:
//
//   - a held prompt (agent.prompt) is kept like a waiting prompt: it goes
//     to the pane that comes back in its place, after that pane's line, or
//     is dropped with the kept prompts' note when no pane comes back;
//   - held keys and text (pane.send_text, pane.send_keys, pane.run) are
//     never typed into a new session, where a "1" or a "y" could answer a
//     new prompt. One note says how many did not go, for which pane, and
//     from whom.
//
// The file is written on every change, so a kill keeps it as well as a
// clean stop. The next server reads it once, at Restore, and removes it.
const heldFile = "held.json"

// savedHeld is one pane's held messages as the file keeps them.
type savedHeld struct {
	Label string         `json:"label,omitempty"`
	Items []savedHeldMsg `json:"items"`
}

// savedHeldMsg is one held message as the file keeps it. Text is the
// prompt's or the typed text, the run line, or the keys joined by spaces.
type savedHeldMsg struct {
	Verb      string `json:"verb"`
	Text      string `json:"text"`
	From      string `json:"from,omitempty"`
	FromLabel string `json:"from_label,omitempty"`
}

// heldText is what a held request types, for the file and a kept prompt.
func heldText(m heldMsg) string {
	if m.r == nil {
		return ""
	}
	if m.verb == "pane.send_keys" {
		keys, _ := m.r.StrSlice("keys")
		return strings.Join(keys, " ")
	}
	if m.verb == "pane.run" {
		line, _ := m.r.Str("line")
		return line
	}
	text, _ := m.r.Str("text")
	return text
}

func savedOf(m heldMsg) savedHeldMsg {
	return savedHeldMsg{Verb: m.verb, Text: heldText(m), From: m.from, FromLabel: m.fromLabel}
}

// saveHeldLocked writes every held message to the data dir. The caller
// holds heldMu. An error is not fatal: the hold in memory still works, and
// the next change writes again.
func (s *Server) saveHeldLocked() {
	if s.cfg.DataDir == "" {
		return
	}
	all := map[string]savedHeld{}
	for id, q := range s.held {
		if q == nil || len(q.items) == 0 {
			continue
		}
		sh := savedHeld{Label: q.label}
		for _, m := range q.items {
			sh.Items = append(sh.Items, savedOf(m))
		}
		all[id] = sh
	}
	path := filepath.Join(s.cfg.DataDir, heldFile)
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

// keepHeldPrompts adds the held prompts among items to the prompts kept
// for pane id, in order, and returns the rest.
func (s *Server) keepHeldPrompts(id string, items []savedHeldMsg) []savedHeldMsg {
	var rest []savedHeldMsg
	var kept []savedPrompt
	for _, m := range items {
		if m.Verb == "agent.prompt" {
			kept = append(kept, savedPrompt{Text: m.Text, From: m.From})
			continue
		}
		rest = append(rest, m)
	}
	if len(kept) > 0 {
		s.promptMu.Lock()
		s.parked[id] = append(s.parked[id], kept...)
		s.savePromptsLocked()
		s.promptMu.Unlock()
	}
	return rest
}

// fromWords is " from A and B" for the senders of items, or "".
func fromWords(items []savedHeldMsg) string {
	seen := map[string]bool{}
	var names []string
	for _, m := range items {
		name := m.FromLabel
		if name == "" {
			name = m.From
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	return " from " + strings.Join(names, " and ")
}

// parkHeld takes pane id's held messages off its hold, for a pane that
// comes back by itself. The held prompts are kept for the pane that comes
// back; the floor and each sender hear of the rest.
func (s *Server) parkHeld(id string) {
	s.heldMu.Lock()
	q := s.held[id]
	delete(s.held, id)
	var msgs []heldMsg
	label := id
	if q != nil {
		msgs = q.items
		if q.label != "" {
			label = q.label
		}
	}
	s.saveHeldLocked()
	s.heldMu.Unlock()
	if len(msgs) == 0 {
		return
	}
	items := make([]savedHeldMsg, 0, len(msgs))
	for _, m := range msgs {
		items = append(items, savedOf(m))
	}
	rest := s.keepHeldPrompts(id, items)
	if len(rest) == 0 {
		return
	}
	text := fmt.Sprintf("%s ended at its prompt, so %s%s did not go. Its held prompts go to the pane that comes back.",
		label, heldCount(len(rest)), fromWords(rest))
	s.Note(text, id)
	told := map[string]bool{}
	clients := map[*Client]bool{}
	for _, m := range msgs {
		if m.verb == "agent.prompt" {
			continue
		}
		if m.from != "" && m.from != id && !told[m.from] {
			told[m.from] = true
			s.NoteTo(text, id, m.from)
		}
		if m.c != nil && !m.c.Dead() && !clients[m.c] {
			clients[m.c] = true
			m.c.Emit(note{Event: "note", Text: text, Pane: id, To: m.from, TS: nowSeconds()})
		}
	}
}

// loadHeld reads the messages the last server held. Restore calls it,
// after loadParked: a held prompt joins the prompts kept for its pane, and
// one note per pane names what else did not go. The file goes.
func (s *Server) loadHeld() {
	path := filepath.Join(s.cfg.DataDir, heldFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = os.Remove(path)
	var all map[string]savedHeld
	if json.Unmarshal(b, &all) != nil {
		s.Note("coppice: the last server's file of held messages could not be read, so they were not sent.", "")
		return
	}
	ids := make([]string, 0, len(all))
	for id := range all {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		sh := all[id]
		rest := s.keepHeldPrompts(id, sh.Items)
		if len(rest) == 0 {
			continue
		}
		label := sh.Label
		if label == "" {
			label = id
		}
		s.Note(fmt.Sprintf("The server stopped while %s was at its prompt, so %s%s did not go. Send again if it still matters.",
			label, heldCount(len(rest)), fromWords(rest)), id)
	}
}
