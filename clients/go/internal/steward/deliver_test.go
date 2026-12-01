package steward

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// L15 (S26): a reply is in the outbox before coppice is asked to deliver
// it, and a coppice failure loses no reply.
func TestL15AReplyIsInTheOutboxFirst(t *testing.T) {
	dir := t.TempDir()
	var calls [][]string
	o := &Outbox{Dir: dir, Coppice: "coppice", Panes: map[string]string{"worker": "Worker (Trefoil)"},
		Run: func(name string, args ...string) error {
			// The file is there before the command runs.
			if _, err := os.Stat(filepath.Join(dir, "worker", "7-0.md")); err != nil && args[0] == "pane" {
				t.Fatalf("coppice was asked first: %v", err)
			}
			calls = append(calls, append([]string{name}, args...))
			if args[0] == "floor" {
				return errors.New("no server")
			}
			return nil
		}}
	how := o.Deliver(7, 0, "worker", "Ship it.\nThen tell me.")
	if how != "pane Worker (Trefoil)" {
		t.Fatalf("how %q", how)
	}
	if got := strings.Join(calls[0], "|"); got != "coppice|pane|send-text|Worker (Trefoil)|From the steward (event 7): Ship it.\nThen tell me." {
		t.Fatalf("command %q", got)
	}
	// The owner's floor note fails: the reply stays in the outbox, and how says why.
	how = o.Deliver(7, 1, Owner, "One question for you.\nDetails follow.")
	if !strings.HasPrefix(how, "outbox only: no server") {
		t.Fatalf("how %q", how)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "owner", "7-1.md")); err != nil || string(b) != "One question for you.\nDetails follow.\n" {
		t.Fatalf("outbox: %q %v", b, err)
	}
	if got := calls[1]; got[1] != "floor" || got[2] != "note" || got[3] != "steward: One question for you. (outbox owner/7-1.md)" {
		t.Fatalf("floor note %q", got)
	}
	// No coppice: outbox only.
	if how = (&Outbox{Dir: dir}).Deliver(8, 0, "alder", "x"); how != "outbox only" {
		t.Fatalf("how %q", how)
	}
}

// S26: the runner records how each reply went.
func TestTheReplyRowSaysHowItWent(t *testing.T) {
	s, dir := newStore(t)
	send(t, s, "worker", "hi")
	m := &fakeModel{answers: []fakeAnswer{{text: block(okBlock)}}}
	r, _, _ := newRunner(s, m)
	r.Deliver = &Outbox{Dir: filepath.Join(dir, "outbox"), Coppice: "coppice",
		Run: func(string, ...string) error { return errors.New("connection refused") }}
	out, err := r.RunOnce(ctx)
	if err != nil || out.Status != StatusDone {
		t.Fatalf("%+v %v", out, err)
	}
	rows, _ := s.Replies(out.Event.ID)
	if len(rows) != 1 || !strings.HasPrefix(rows[0].How, "outbox only: connection refused") || rows[0].SentAt == "" {
		t.Fatalf("rows %+v", rows)
	}
}

// A reply's addressee becomes a folder name in the outbox, so it may hold
// only [A-Za-z0-9._-] and never be "." or "..": a name like "../x" must not
// write outside the outbox (security release check, 18 Nov).
func TestDeliverRefusesAnAddresseeThatIsNotAPlainName(t *testing.T) {
	dir := t.TempDir()
	o := &Outbox{Dir: filepath.Join(dir, "outbox")}
	for _, to := range []string{"../x", "..", ".", "a/b", "", "lead x", "x\n"} {
		how := o.Deliver(1, 0, to, "hello")
		if !strings.HasPrefix(how, "refused:") {
			t.Errorf("%q: %s", to, how)
		}
	}
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			t.Errorf("wrote %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if how := o.Deliver(1, 0, "lead-ehon_f2.x", "hello"); strings.HasPrefix(how, "refused:") {
		t.Fatalf("a plain name was refused: %s", how)
	}
}
