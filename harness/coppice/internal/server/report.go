package server

import (
	"sync"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
)

// The report event. When a pane's turn ends, the server sends the last
// words the agent said in that turn. It is the one piece of a transcript a
// plugin may get, and only for the panes the operator listed for it:
// pane.messages stays refused to every plugin, since a transcript holds
// the owner's whole working life.

const (
	// reportRunes caps a report's text. It is far above messageRunes: a
	// report is what the owner reads, and one of a few pages arrives whole.
	reportRunes = 48000
	// reportSettleDefault is the wait before the first read of the
	// transcript, and reportTries how many reads a turn gets, each after
	// twice the wait before it. The harness can write the last message a
	// moment after its hook reports the turn's end.
	reportSettleDefault = 300 * time.Millisecond
	reportTries         = 3
)

// reportFields is what the report event keeps.
type reportFields struct {
	reportMu sync.Mutex
	// reported is the message each pane's last report carried, as
	// "path#id", so one message is sent once.
	reported map[string]string
	// reportSettle is reportSettleDefault unless a test sets it.
	reportSettle time.Duration
}

// reportEvent is the last agent message of a turn that ended.
type reportEvent struct {
	Event string `json:"event"`
	Pane  string `json:"pane"`
	Label string `json:"label"`
	// ID is the message's id, as pane.messages gives it.
	ID   string  `json:"id"`
	Text string  `json:"text"`
	At   float64 `json:"at,omitempty"`
	TS   float64 `json:"ts"`
}

// reportTurn sends pane id's report once its turn ended, when a client
// listens for reports. It returns at once; the read waits for the
// transcript to settle.
func (s *Server) reportTurn(id string) {
	if !s.anyReportListener() {
		return
	}
	go s.sendReport(id)
}

// anyReportListener reports whether a client subscribed to report.
func (s *Server) anyReportListener() bool {
	s.mu.Lock()
	clients := make([]*Client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.mu.Lock()
		want := c.Subs["report"]
		c.mu.Unlock()
		if want {
			return true
		}
	}
	return false
}

// sendReport reads pane id's last words and sends them, when they are new.
func (s *Server) sendReport(id string) {
	wait := s.reportSettle
	if wait <= 0 {
		wait = reportSettleDefault
	}
	for try := 0; try < reportTries; try++ {
		select {
		case <-s.talkStop:
			return
		case <-time.After(wait):
		}
		wait *= 2
		p, ok := s.tree.Pane(id)
		if !ok {
			return
		}
		path, kind := s.transcriptOf(p)
		if path == "" {
			return
		}
		m, ok := lastWords(path, kind, float64(s.started.UnixNano())/1e9)
		if !ok {
			continue
		}
		key := path + "#" + m.ID
		s.reportMu.Lock()
		if s.reported == nil {
			s.reported = map[string]string{}
		}
		seen := s.reported[id] == key
		s.reported[id] = key
		s.reportMu.Unlock()
		if seen {
			continue
		}
		s.broadcastReport(p, reportEvent{
			Event: "report", Pane: id, Label: p.Label, ID: m.ID, Text: m.Text, At: m.At, TS: nowSeconds(),
		})
		return
	}
}

// lastWords is the last text the agent wrote after the owner's last
// words in the transcript at path. ok is false when the agent wrote none
// there, and when the text was written before since: a server that has
// just started must not send an old turn's words as news. A message with
// no time is taken.
func lastWords(path string, kind transcriptKind, since float64) (message, bool) {
	msgs, _, err := readMessagesN(path, kind, reportRunes)
	if err != nil {
		return message{}, false
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == "owner" {
			return message{}, false
		}
		if m.Role == "agent" && m.Tool == "" && m.Text != "" {
			if m.At > 0 && m.At < since {
				return message{}, false
			}
			return m, true
		}
	}
	return message{}, false
}

// broadcastReport sends ev to each client that subscribed to report for
// pane p and may read it.
func (s *Server) broadcastReport(p layout.Pane, ev reportEvent) {
	s.mu.Lock()
	clients := make([]*Client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.mu.Lock()
		want := c.Subs["report"] && (c.SubPanes["*"] || c.SubPanes[p.ID])
		c.mu.Unlock()
		if want && s.mayGetReport(c, p) {
			c.Emit(ev)
		}
	}
}

// mayGetReport reports whether connection c may get pane p's report. The
// operator gets every pane's. A plugin gets it for a pane whose label the
// operator listed for it. A pane gets its own. A named web token and a
// peer the server cannot place get none, as for pane.messages.
func (s *Server) mayGetReport(c *Client, p layout.Pane) bool {
	if c.tokenNamed() {
		return false
	}
	ro := c.roleOf()
	switch {
	case ro.plugin != "":
		sp, ok := s.pluginSpec(ro.plugin)
		if !ok || p.Label == "" {
			return false
		}
		for _, l := range sp.Reports {
			if l == p.Label {
				return true
			}
		}
		return false
	case ro.unknown:
		return false
	case ro.pane:
		return ro.paneID != "" && ro.paneID == p.ID
	}
	return true
}
