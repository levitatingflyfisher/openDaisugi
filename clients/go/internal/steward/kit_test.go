package steward

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a fixed clock that moves one second per read, so rows made in
// a test have distinct, ordered times.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Second)
	return c.t
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := OpenStore(filepath.Join(dir, "steward.db"))
	if err != nil {
		t.Fatal(err)
	}
	s.Now = newClock().Now
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func send(t *testing.T, s *Store, sender, body string) int64 {
	t.Helper()
	id, dup, err := s.Send(SourceLead, sender, "", body)
	if err != nil || dup {
		t.Fatalf("send: %v dup=%v", err, dup)
	}
	return id
}

// seed applies a write-back as event 0's would be, the one way the ledger
// changes. It sends a seed event first so the log has an event to name.
func seed(t *testing.T, s *Store, wb string) {
	t.Helper()
	id := send(t, s, "seed", "seed the ledger")
	ev, err := s.Claim()
	if err != nil || ev == nil || ev.ID != id {
		t.Fatalf("claim the seed event: %v %v", ev, err)
	}
	parsed, why := ParseWriteback(wb, s.threadExists)
	if why != "" {
		t.Fatalf("seed block: %s", why)
	}
	if err := s.apply(ev.ID, parsed); err != nil {
		t.Fatal(err)
	}
	if err := s.finish(ev.ID); err != nil {
		t.Fatal(err)
	}
}

// fakeModel answers each call from a script, and records the prompts.
type fakeModel struct {
	mu      sync.Mutex
	answers []fakeAnswer
	prompts []string
	systems []string
}

type fakeAnswer struct {
	text   string
	err    error
	tokens int64  // uncached input; 0: a quarter of the prompt's bytes
	usage  *Usage // when set, the whole usage, in place of tokens
	// during, when set, runs inside the call (a lookup server's log).
	during func()
}

func (f *fakeModel) Call(_ context.Context, c Call) (Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prompts = append(f.prompts, c.Prompt)
	f.systems = append(f.systems, c.System)
	if len(f.answers) == 0 {
		return Answer{}, errors.New("the fake model has no answer left")
	}
	a := f.answers[0]
	f.answers = f.answers[1:]
	if a.during != nil {
		a.during()
	}
	if a.err != nil {
		// A failed call may still report its usage (claude -p prints it
		// for a call out of turns).
		return Answer{Usage: a.usage}, a.err
	}
	u := Usage{Input: int64(len(c.Prompt) / 4)}
	if a.tokens > 0 {
		u.Input = a.tokens
	}
	if a.usage != nil {
		u = *a.usage
	}
	return Answer{Text: a.text, Usage: &u, Model: "fake"}, nil
}

func (f *fakeModel) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.prompts)
}

// fakeDeliverer records each reply.
type fakeDeliverer struct {
	mu   sync.Mutex
	sent []string
}

func (d *fakeDeliverer) Deliver(eventID int64, n int, to, text string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sent = append(d.sent, fmt.Sprintf("%d/%d %s: %s", eventID, n, to, text))
	return "fake " + to
}

// fakeMemory is a Pando with a fixed view and recall, that records adds.
type fakeMemory struct {
	mu      sync.Mutex
	view    string
	recall  string
	err     error
	adds    map[string]string
	nAdds   int
	recalls int
	asOf    []time.Time
}

// AsOf records the bound and answers as before.
func (m *fakeMemory) AsOf(t time.Time) Memory {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asOf = append(m.asOf, t)
	return m
}

func (m *fakeMemory) View() (string, error) { return m.view, m.err }
func (m *fakeMemory) Recall(q string, k int) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recalls++
	return m.recall, m.err
}
func (m *fakeMemory) Add(act, line string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.adds == nil {
		m.adds = map[string]string{}
	}
	m.adds[act] = line
	m.nAdds++
	return nil
}

func block(body string) string { return "Done.\n\n```json\n" + body + "\n```\n" }

const okBlock = `{"replies": [{"to": "worker", "text": "Go ahead."}], "ledger": [], "notes": [], "summary": "told worker to go ahead"}`

func newRunner(s *Store, m *fakeModel) (*Runner, *fakeDeliverer, *fakeMemory) {
	d := &fakeDeliverer{}
	mem := &fakeMemory{view: "the view", recall: "no match"}
	return &Runner{Store: s, Model: m, Deliver: d, Memory: mem, Caps: DefaultCaps(), Rules: DefaultRules,
		RecallK: 8, ModelName: "fake"}, d, mem
}

func has(s, sub string) bool { return strings.Contains(s, sub) }
