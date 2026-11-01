package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/opendaisugi/coppice/internal/detect"
	"github.com/opendaisugi/coppice/internal/proto"
)

// Only the person answers a permission prompt. A pane at one shows a
// question where "1", "y" or a bare Enter is an answer, so any text or key
// typed into it may approve a call that was put to the person. While a
// pane is at a prompt, the server holds every typing verb (pane.send_text,
// pane.send_keys, pane.run, agent.prompt) from anyone but the person, and
// sends what it held, in order, once the prompt is gone.
//
// The person is an operator connection attached to the pane, not view
// only: the floor's tiles, coppice attach and the phone's pane sheet. A
// pane, a plugin, a peer the kernel cannot place, and an operator program
// that is not attached to the pane (the steward's process, a script, a
// plain coppice pane send-text) are held. There is no flag that lets a
// sender past the hold. The person types at the pane itself.

// HeldNote is what a held message's reply says.
const HeldNote = "held: the pane is at a permission prompt; it will be delivered when the prompt is answered"

// maxHeld and maxHeldBytes cap what one pane holds. Past either a message
// is refused.
const (
	maxHeld      = 16
	maxHeldBytes = 64 << 10
)

// holdSettle is how long a pane must read clear of a prompt before the
// first held message goes. A screen redraw between two prompts, or a
// report that lags the screen, does not count as clear.
var holdSettle = time.Second

// holdPoll is how often a hold looks at its pane.
var holdPoll = 100 * time.Millisecond

// heldGoneWait is how long a hold waits for the record of a pane whose
// process is gone to say how it ended.
var heldGoneWait = 5 * time.Second

// heldMsg is one held request, with the connection that sent it.
type heldMsg struct {
	h    Handler
	c    *Client
	r    *proto.Request
	from string
	// fromLabel is the sender pane's label when it was held, for a note
	// a later server writes, when the sender's pane id may be gone.
	fromLabel string
	bytes     int
	verb      string
}

// heldQueue is one pane's held messages, oldest first.
type heldQueue struct {
	items   []heldMsg
	bytes   int
	running bool
	label   string
}

// holdFields is what the hold keeps. The map is made on first use.
type holdFields struct {
	heldMu sync.Mutex
	held   map[string]*heldQueue
}

// harnessAskID is the ask id daisugi's Notification hook sends for
// Claude Code's own permission prompt. The hook cannot know how long the
// prompt stays, so its deadline is a guess, and the hold ignores it.
const harnessAskID = "harness"

// atPermissionPrompt reports whether pane id shows a question to the
// person now. It reads two signals, and either one holds:
//
//   - the stored state is blocked: a warden ask, a harness's own ask, or
//     Claude Code's Notification hook (notification_type
//     permission_prompt, elicitation_dialog and the like);
//   - the screen, read now against the harness's manifest, shows a
//     question (Claude Code's and Codex's permission prompts, Codex's
//     "Action Required" title, a trust screen).
//
// A stored blocked that the screen tick wrote counts only when the screen
// cannot be read now; a fresh read wins over it. An ask past its deadline
// stops counting, except the Notification hook's, whose deadline is only
// a guess: that one stands until a later report replaces it.
func (s *Server) atPermissionPrompt(id string) bool {
	v, screenOK := s.screenVerdict(id)
	if screenOK && v.Matched && v.State == detect.StateBlocked {
		return true
	}
	cur, ok := s.states.Current(id)
	if !ok || cur.State != proto.StateBlocked {
		return false
	}
	if cur.Source == proto.SrcManifest && screenOK {
		return false
	}
	if cur.Ask != nil && cur.Ask.ID != harnessAskID && nowSeconds() >= cur.Ask.Deadline {
		return false
	}
	return true
}

// isPerson reports whether c is the person at pane id's own keyboard: an
// operator connection attached to the pane, not view only.
func isPerson(c *Client, id string) bool {
	if c == nil || c.roleOf().noAllow {
		return false
	}
	return c.Operator(id) && !c.viewOnlyOn(id)
}

// holdable wraps a typing verb. A message from anyone but the person, to
// a live pane that is at a permission prompt or already holds messages,
// is held and answered with HeldNote. Every other message goes to h as
// before.
func (s *Server) holdable(h Handler) Handler {
	return func(c *Client, r *proto.Request) proto.Response {
		id := paneOf(r)
		if id == "" || isPerson(c, id) {
			return h(c, r)
		}
		rec, ok := s.tree.Pane(id)
		if !ok || rec.Closed {
			return h(c, r)
		}
		if _, live := s.Live(id); !live {
			return h(c, r)
		}
		if c.viewOnlyOn(id) {
			return refuseViewOnly(r, id)
		}
		if msg := typingArgsError(r); msg != "" {
			return proto.ErrResp(r.ID, proto.ErrBadRequest, msg)
		}
		s.heldMu.Lock()
		q := s.held[id]
		holding := q != nil && len(q.items) > 0
		s.heldMu.Unlock()
		if !holding && !s.atPermissionPrompt(id) {
			return h(c, r)
		}
		n, err := s.hold(id, h, c, r)
		if err != "" {
			return proto.ErrResp(r.ID, proto.ErrBadRequest, err)
		}
		return proto.OKResp(r.ID, map[string]any{"sent": 0, "held": n, "note": HeldNote})
	}
}

// typingArgsError is the bad_request a typing verb's handler would give
// for its arguments, or "". A held message is checked now, so a sender
// hears of a mistake at once and not when the prompt is answered.
func typingArgsError(r *proto.Request) string {
	switch r.Cmd {
	case "pane.send_text":
		if _, ok := r.Str("text"); !ok {
			return `pane.send_text needs text. Pass "" explicitly to send a bare Enter.`
		}
	case "agent.prompt":
		if _, ok := r.Str("text"); !ok {
			return "agent.prompt needs text."
		}
	case "pane.run":
		if _, ok := r.Str("line"); !ok {
			return "pane.run needs line. Pass the line to type."
		}
	case "pane.send_keys":
		keys, ok := r.StrSlice("keys")
		if !ok || len(keys) == 0 {
			return "pane.send_keys needs keys. Known keys: " + keyNames()
		}
		for _, k := range keys {
			if _, ok := namedKeys[strings.ToLower(k)]; !ok && len([]rune(k)) != 1 {
				return fmt.Sprintf("key %q is not known. Known keys: %s", k, keyNames())
			}
		}
	}
	return ""
}

// heldSize is what a held request counts against maxHeldBytes.
func heldSize(r *proto.Request) int {
	n := 0
	for _, k := range []string{"text", "line", "keys"} {
		n += len(r.Params[k])
	}
	return n
}

// hold queues r for pane id and starts the pane's delivery when it is not
// running. It answers the message's place in the queue, or why it was
// refused.
func (s *Server) hold(id string, h Handler, c *Client, r *proto.Request) (int, string) {
	size := heldSize(r)
	label := s.labelOf(id)
	from := senderPane(c)
	fromLabel := ""
	if from != "" {
		fromLabel = s.labelOf(from)
	}
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	if s.held == nil {
		s.held = map[string]*heldQueue{}
	}
	q := s.held[id]
	if q == nil {
		q = &heldQueue{}
		s.held[id] = q
	}
	q.label = label
	if len(q.items) >= maxHeld || q.bytes+size > maxHeldBytes {
		return 0, fmt.Sprintf("%s is at a permission prompt and holds %d messages, %d bytes, already. "+
			"It holds %d messages and %d bytes at most. Send again once the prompt is answered.",
			label, len(q.items), q.bytes, maxHeld, maxHeldBytes)
	}
	q.items = append(q.items, heldMsg{h: h, c: c, r: deliveryCopy(r), from: from, fromLabel: fromLabel, bytes: size, verb: r.Cmd})
	q.bytes += size
	s.saveHeldLocked()
	if !q.running {
		q.running = true
		go s.runHeld(id)
	}
	return len(q.items), ""
}

// deliveryCopy is r for delivery later: its own params, and no wait, so a
// held agent.prompt never keeps the messages behind it waiting on a turn.
func deliveryCopy(r *proto.Request) *proto.Request {
	out := &proto.Request{ID: r.ID, Cmd: r.Cmd, RawID: r.RawID, Params: map[string]json.RawMessage{}}
	for k, v := range r.Params {
		if k == "wait" {
			continue
		}
		out.Params[k] = v
	}
	return out
}

// runHeld sends pane id's held messages, oldest first. Each goes once the
// pane has read clear of a prompt for holdSettle, and once the pane's
// ready queue is empty, so a held prompt and the keys after it keep their
// order. A pane that ends drops what it holds and says so, or keeps its
// held prompts for the pane that comes back (dropHeld). A server that
// closes leaves the hold on disk for the next one (heldstore.go).
func (s *Server) runHeld(id string) {
	var clearSince, goneSince time.Time
	sent := 0
	for {
		s.heldMu.Lock()
		q := s.held[id]
		if q == nil || len(q.items) == 0 {
			delete(s.held, id)
			label := id
			if q != nil && q.label != "" {
				label = q.label
			}
			s.heldMu.Unlock()
			if sent > 0 {
				s.Note(fmt.Sprintf("%s's prompt was answered, so %s went.", label, heldCount(sent)), id)
			}
			return
		}
		s.heldMu.Unlock()
		rec, ok := s.tree.Pane(id)
		_, live := s.Live(id)
		switch {
		case !ok || rec.Closed:
			s.dropHeld(id)
			return
		case !live:
			// The process is gone and the record does not say why yet.
			// Wait a little for it: a pane that comes back by itself
			// keeps its held prompts.
			if goneSince.IsZero() {
				goneSince = time.Now()
			} else if time.Since(goneSince) >= heldGoneWait {
				s.dropHeld(id)
				return
			}
			select {
			case <-s.talkStop:
				return
			case <-time.After(holdPoll):
			}
			continue
		}
		goneSince = time.Time{}
		switch {
		case s.atPermissionPrompt(id) || !s.queueIdle(id):
			clearSince = time.Time{}
		case clearSince.IsZero():
			clearSince = time.Now()
		case time.Since(clearSince) >= holdSettle:
			s.heldMu.Lock()
			head := q.items[0]
			q.items = q.items[1:]
			q.bytes -= head.bytes
			s.saveHeldLocked()
			s.heldMu.Unlock()
			resp := head.h(head.c, head.r)
			sent++
			if !resp.OK && resp.Error != nil {
				s.tellHeld(id, head, fmt.Sprintf("a held %s to %s did not go: %s",
					head.verb, s.labelOf(id), resp.Error.Message))
			}
			clearSince = time.Time{}
			continue
		}
		select {
		case <-s.talkStop:
			return
		case <-time.After(holdPoll):
		}
	}
}

// heldCount is "1 held message" or "N held messages".
func heldCount(n int) string {
	if n == 1 {
		return "1 held message"
	}
	return fmt.Sprintf("%d held messages", n)
}

// dropHeld ends pane id's hold: the floor gets one note, and each sender
// pane and each open sender connection hears of it. A pane that comes
// back by itself keeps its held prompts (parkHeld). A server that is
// closing leaves the hold as it is, on disk, for the next server.
func (s *Server) dropHeld(id string) {
	if s.isClosed() {
		return
	}
	if rec, ok := s.tree.Pane(id); ok && s.willReturn(rec) {
		s.parkHeld(id)
		return
	}
	s.heldMu.Lock()
	q := s.held[id]
	delete(s.held, id)
	s.saveHeldLocked()
	s.heldMu.Unlock()
	if q == nil || len(q.items) == 0 {
		return
	}
	label := q.label
	if label == "" {
		label = id
	}
	text := fmt.Sprintf("%s ended at its prompt, so %s did not go.", label, heldCount(len(q.items)))
	s.Note(text, id)
	told := map[string]bool{}
	clients := map[*Client]bool{}
	for _, m := range q.items {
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

// tellHeld tells one held message's sender why it did not go.
func (s *Server) tellHeld(id string, m heldMsg, text string) {
	if m.from != "" && m.from != id {
		s.NoteTo(text, id, m.from)
	} else {
		s.Note(text, id)
	}
	if m.c != nil && !m.c.Dead() {
		m.c.Emit(note{Event: "note", Text: text, Pane: id, To: m.from, TS: nowSeconds()})
	}
}
