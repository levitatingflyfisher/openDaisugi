package server

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
)

// idleReportLine is a warden report that pane's turn ended.
func idleReportLine(id, pane string) string {
	return strings.Replace(wardenReportLine(id, pane, ""), `"state":"working"`, `"state":"idle"`, 1)
}

// reportServer is a server whose pane w1:p1 is labelled Sumac and has
// reported the chat fixture as its transcript. It returns the transcript.
func reportServer(t *testing.T) (*Server, string) {
	t.Helper()
	s := newFactsServer(t)
	s.reportSettle = 10 * time.Millisecond
	if err := s.updatePane("w1:p1", func(p *layout.Pane) { p.Label = "Sumac" }); err != nil {
		t.Fatal(err)
	}
	path := chatFixture(t, s, "claude-chat.jsonl")
	reportTranscript(t, s, "w1:p1", path)
	return s, path
}

// endTurn has pane w1:p1 report working and then idle, as its hooks do.
func endTurn(t *testing.T, s *Server) {
	t.Helper()
	send, next, stop := ownPane(t, s, "w1:p1")
	defer stop()
	send(wardenReportLine("w", "w1:p1", ""))
	mustOK(t, next())
	send(idleReportLine("i", "w1:p1"))
	mustOK(t, next())
}

// noEvent fails when an event of kind came on the connection within the
// wait. It waits, then sends a hello and reads up to its reply: an event
// sent in the wait comes before that reply.
func noEvent(t *testing.T, send func(string), next func() map[string]any, kind string, wait time.Duration) {
	t.Helper()
	time.Sleep(wait)
	send(`{"id":"mark","cmd":"hello"}`)
	for {
		m := next()
		if m["event"] == kind {
			t.Fatalf("got a %s event that must not come: %v", kind, m)
		}
		if m["id"] == "mark" {
			return
		}
	}
}

// When a pane's turn ends, the operator's subscription gets the last words
// the agent said in that turn, with the pane's label.
func TestAReportEventCarriesTheLastWordsOfATurn(t *testing.T) {
	s, _ := reportServer(t)
	send, next, stop := streamFacts(t, s, nil)
	defer stop()
	send(`{"id":"s","cmd":"events.subscribe","kinds":["report"],"panes":"*"}`)
	mustOK(t, next())
	endTurn(t, s)
	ev := waitEvent(t, next, "report", "w1:p1", 5*time.Second)
	if ev["text"] != "A fake reply with no time." || ev["label"] != "Sumac" || ev["id"] != "2792" {
		t.Fatalf("report = %v", ev)
	}
	if strings.Contains(ev["text"].(string), "FAKE-") {
		t.Fatalf("the report holds text it must never show: %v", ev)
	}
}

// A turn that ends with no new words from the agent makes no second
// report: one report for one turn's last message.
func TestATurnWithNoNewWordsMakesNoReport(t *testing.T) {
	s, _ := reportServer(t)
	send, next, stop := streamFacts(t, s, nil)
	defer stop()
	send(`{"id":"s","cmd":"events.subscribe","kinds":["report"],"panes":"*"}`)
	mustOK(t, next())
	endTurn(t, s)
	waitEvent(t, next, "report", "w1:p1", 5*time.Second)
	endTurn(t, s)
	noEvent(t, send, next, "report", 400*time.Millisecond)
}

// A turn in which the agent only ran tools after the owner's last words
// has nothing to report.
func TestATurnOfToolsAloneMakesNoReport(t *testing.T) {
	s, path := reportServer(t)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"user","timestamp":"2099-01-01T00:01:00Z","message":{"role":"user","content":"and again"}}` + "\n" +
		`{"type":"assistant","timestamp":"2099-01-01T00:01:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"true"}}]}}` + "\n")
	_ = f.Close()
	send, next, stop := streamFacts(t, s, nil)
	defer stop()
	send(`{"id":"s","cmd":"events.subscribe","kinds":["report"],"panes":"*"}`)
	mustOK(t, next())
	endTurn(t, s)
	noEvent(t, send, next, "report", 400*time.Millisecond)
}

// A report is cut far later than a message of pane.messages: it is what
// the owner reads, and a report of a few pages must arrive whole.
func TestAReportIsLongerThanAMessage(t *testing.T) {
	s, path := reportServer(t)
	long := strings.Repeat("word ", 1000)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"assistant","timestamp":"2099-01-01T00:01:01Z","message":{"role":"assistant","content":[{"type":"text","text":"` + long + `"}]}}` + "\n")
	_ = f.Close()
	send, next, stop := streamFacts(t, s, nil)
	defer stop()
	send(`{"id":"s","cmd":"events.subscribe","kinds":["report"],"panes":"*"}`)
	mustOK(t, next())
	endTurn(t, s)
	ev := waitEvent(t, next, "report", "w1:p1", 5*time.Second)
	if got := ev["text"].(string); got != strings.TrimSpace(long) {
		t.Fatalf("the report has %d bytes, want %d", len(got), len(strings.TrimSpace(long)))
	}
}

// A plugin gets a report only for a pane whose label the operator listed
// for it. It still may not read the transcript.
func TestAPluginGetsReportsOnlyForThePanesTheOperatorListed(t *testing.T) {
	s, _ := reportServer(t)
	s.SetPlugins(map[string]PluginSpec{
		"door":  {Listens: []string{"report"}, Reports: []string{"Sumac"}},
		"other": {Listens: []string{"report"}, Reports: []string{"Yew"}},
		"none":  {Listens: []string{"report"}},
	})
	type conn struct {
		send func(string)
		next func() map[string]any
	}
	open := func(id string) conn {
		send, next, stop := streamFacts(t, s, &peerFacts{checked: true, plugin: id})
		t.Cleanup(stop)
		send(`{"id":"s","cmd":"events.subscribe","kinds":["report"],"panes":"*"}`)
		mustOK(t, next())
		return conn{send, next}
	}
	door, other, none := open("door"), open("other"), open("none")
	endTurn(t, s)
	ev := waitEvent(t, door.next, "report", "w1:p1", 5*time.Second)
	if ev["text"] != "A fake reply with no time." {
		t.Fatalf("report = %v", ev)
	}
	noEvent(t, other.send, other.next, "report", 300*time.Millisecond)
	noEvent(t, none.send, none.next, "report", 100*time.Millisecond)
	door.send(`{"id":"m","cmd":"pane.messages","pane":"w1:p1"}`)
	if r := door.next(); r["ok"] != false {
		t.Fatalf("a plugin read a transcript: %v", r)
	}
}

// A plugin whose manifest does not listen to report may not subscribe.
func TestAPluginThatDoesNotListenToReportMayNotSubscribe(t *testing.T) {
	s, _ := reportServer(t)
	s.SetPlugins(map[string]PluginSpec{"quiet": {Listens: []string{"state"}, Reports: []string{"Sumac"}}})
	send, next, stop := streamFacts(t, s, &peerFacts{checked: true, plugin: "quiet"})
	defer stop()
	send(`{"id":"s","cmd":"events.subscribe","kinds":["report"],"panes":"*"}`)
	r := next()
	e, _ := r["error"].(map[string]any)
	if r["ok"] != false || !strings.Contains(e["message"].(string), "does not listen to report") {
		t.Fatalf("reply = %v", r)
	}
}

// A pane gets its own report and no other pane's. A peer the server cannot
// place gets none.
func TestAPaneGetsOnlyItsOwnReport(t *testing.T) {
	s, _ := reportServer(t)
	type conn struct {
		send func(string)
		next func() map[string]any
	}
	open := func(f *peerFacts) conn {
		send, next, stop := streamFacts(t, s, f)
		t.Cleanup(stop)
		send(`{"id":"s","cmd":"events.subscribe","kinds":["report"],"panes":"*"}`)
		mustOK(t, next())
		return conn{send, next}
	}
	own := open(&peerFacts{checked: true, pane: true, paneID: "w1:p1"})
	stranger := open(&peerFacts{checked: true, pane: true, paneID: "w1:p9"})
	unknown := open(&peerFacts{checked: true, unknown: true})
	endTurn(t, s)
	waitEvent(t, own.next, "report", "w1:p1", 5*time.Second)
	noEvent(t, stranger.send, stranger.next, "report", 300*time.Millisecond)
	noEvent(t, unknown.send, unknown.next, "report", 100*time.Millisecond)
}
