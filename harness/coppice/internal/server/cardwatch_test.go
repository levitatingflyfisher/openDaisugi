package server

import (
	"os"
	"strings"
	"testing"

	"daisugi-verify/allotment"

	"github.com/opendaisugi/coppice/internal/pane"
)

// fakeCard is the graphics card of a card watch test: the processes that
// hold memory on it, the pane of each, and which are the model server's.
type fakeCard struct {
	procs  []cardProc
	ok     bool
	scopes map[int]string
	server map[int]bool
}

func (f *fakeCard) Procs() ([]cardProc, bool) { return f.procs, f.ok }
func (f *fakeCard) PaneScope(pid int) string  { return f.scopes[pid] }
func (f *fakeCard) ModelServer(pid int) bool  { return f.server[pid] }

// inPane puts a process in the scope this server gives a pane.
func (r *allotRig) inPane(f *fakeCard, pid int, paneID string) {
	f.scopes[pid] = pane.ScopeUnit(r.scopeTag(), paneID, 1794342830193681245)
}

func cardRig(t *testing.T) (*allotRig, *fakeCard) {
	t.Helper()
	r := newAllotRig(t)
	f := &fakeCard{ok: true, scopes: map[int]string{}, server: map[int]bool{}}
	r.allot.cardWorld = f
	// The first status makes this server the arbiter and loads the cards.
	r.status(t)
	return r, f
}

func (r *allotRig) cardNotes() []string {
	r.notesMu.Lock()
	defer r.notesMu.Unlock()
	var out []string
	for _, n := range r.notes {
		if strings.Contains(n.Text, "graphics card") {
			out = append(out, n.Text)
		}
	}
	return out
}

func TestAProcessOnTheCardWithNoLeaseIsNamedOnceOnTheFloor(t *testing.T) {
	r, f := cardRig(t)
	f.procs = []cardProc{{PID: 4242, MB: 4100, Name: "/venv/bin/python"}}
	r.inPane(f, 4242, "w1:p7")
	r.cardWatchOnce()
	r.cardWatchOnce()
	notes := r.cardNotes()
	if len(notes) != 1 {
		t.Fatalf("%d notes for one stray seen twice: %q", len(notes), notes)
	}
	for _, want := range []string{"python", "pid 4242", "4100 MB", "w1-p7", "daisugi allotment run"} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("the note lacks %q: %s", want, notes[0])
		}
	}
	// The process ends and another takes its number: that is a new stray.
	f.procs = nil
	r.cardWatchOnce()
	f.procs = []cardProc{{PID: 4242, MB: 900, Name: "python"}}
	r.cardWatchOnce()
	if n := len(r.cardNotes()); n != 2 {
		t.Fatalf("%d notes after the number was used again", n)
	}
}

func TestACardProcessOfAPaneThatHoldsALeaseIsNotAStray(t *testing.T) {
	r, f := cardRig(t)
	got := as[allotment.ClaimReply](t, asPane(t, r.Server, "w1:p7", map[string]any{
		"id": "c", "cmd": "allotment.claim", "holder": "train", "vram_mb": 4000}))
	if got.Lease == nil {
		t.Fatalf("claim = %+v", got)
	}
	f.procs = []cardProc{{PID: 10, MB: 3900, Name: "python"}, {PID: 11, MB: 800, Name: "python"}}
	r.inPane(f, 10, "w1:p7")
	r.inPane(f, 11, "w1:p9")
	r.cardWatchOnce()
	notes := r.cardNotes()
	if len(notes) != 1 || !strings.Contains(notes[0], "pid 11") || !strings.Contains(notes[0], "w1-p9") {
		t.Fatalf("notes = %q", notes)
	}
}

func TestAProcessOutsideEveryPaneIsCoveredByALeaseOutsideEveryPane(t *testing.T) {
	r, f := cardRig(t)
	f.procs = []cardProc{{PID: 30, MB: 500, Name: "whisper"}}
	r.cardWatchOnce()
	if n := len(r.cardNotes()); n != 1 {
		t.Fatalf("%d notes for a process of no pane with no lease", n)
	}
	// A claim from outside every pane, such as the door's or a service's.
	r.claim(t, map[string]any{"holder": "speech", "vram_mb": 1000})
	f.procs = []cardProc{{PID: 31, MB: 500, Name: "whisper"}}
	r.cardWatchOnce()
	if n := len(r.cardNotes()); n != 1 {
		t.Fatalf("%d notes: a process of no pane was named beside a lease of no pane", n)
	}
}

func TestTheModelServersProcessesAreNeverStrays(t *testing.T) {
	r, f := cardRig(t)
	f.procs = []cardProc{{PID: 50, MB: 8900, Name: "/usr/lib/ollama/llama-server"}}
	f.server[50] = true
	r.cardWatchOnce()
	if notes := r.cardNotes(); len(notes) != 0 {
		// What the model server loads is the door's and the ledger's
		// "unleased" list to judge, by model and not by process.
		t.Fatalf("the model server was named a stray: %q", notes)
	}
}

func TestStatusNotesListTheStraysOfNow(t *testing.T) {
	r, f := cardRig(t)
	f.procs = []cardProc{{PID: 4242, MB: 4100, Name: "python"}}
	r.inPane(f, 4242, "w1:p7")
	r.cardWatchOnce()
	st := r.status(t)
	if len(st.Notes) != 1 || !strings.Contains(st.Notes[0], "pid 4242") {
		t.Fatalf("status notes = %q", st.Notes)
	}
	f.procs = nil
	r.cardWatchOnce()
	if st := r.status(t); len(st.Notes) != 0 {
		t.Fatalf("status notes after the process ended = %q", st.Notes)
	}
}

func TestTheCardWatchSaysNothingWhenTheCardCannotBeRead(t *testing.T) {
	r, f := cardRig(t)
	f.procs, f.ok = []cardProc{{PID: 1, MB: 1, Name: "x"}}, false
	r.cardWatchOnce()
	if notes := r.cardNotes(); len(notes) != 0 {
		t.Fatalf("notes with no reading: %q", notes)
	}
}

func TestParseCardProcsReadsTheCardToolsLines(t *testing.T) {
	got := parseCardProcs("604426, 3904, /usr/lib/ollama/llama-server\n616659, 810, /home/u/.venv/bin/python\n\nbad line\n7, [N/A], x\n")
	if len(got) != 2 || got[0] != (cardProc{PID: 604426, MB: 3904, Name: "/usr/lib/ollama/llama-server"}) || got[1].PID != 616659 || got[1].MB != 810 {
		t.Fatalf("parsed = %+v", got)
	}
}

// Another server's pane scope is no pane of this floor: its process is
// outside every pane here.
func TestAnotherServersPaneScopeIsOutsideEveryPane(t *testing.T) {
	r, f := cardRig(t)
	f.procs = []cardProc{{PID: 77, MB: 500, Name: "python"}}
	f.scopes[77] = pane.ScopeUnit("ffffff", "w1:p7", 1)
	r.cardWatchOnce()
	notes := r.cardNotes()
	if len(notes) != 1 || !strings.Contains(notes[0], "outside every pane") {
		t.Fatalf("notes = %q", notes)
	}
}

// The reader of the real card runs only when asked: it reads the card
// with nvidia-smi and starts no job on it.
func TestTheRealCardReaderReadsTheCard(t *testing.T) {
	if os.Getenv("COPPICE_REAL_CARD_TEST") != "1" {
		t.Skip("set COPPICE_REAL_CARD_TEST=1 to read the real card")
	}
	procs, ok := realCard{}.Procs()
	if !ok {
		t.Fatal("the card could not be read")
	}
	for _, p := range procs {
		if p.PID <= 1 || p.MB < 0 || p.Name == "" {
			t.Errorf("a row read badly: %+v", p)
		}
		t.Logf("pid %d, %d MB, %s, model server %v, pane scope %q", p.PID, p.MB, p.Name,
			realCard{}.ModelServer(p.PID), realCard{}.PaneScope(p.PID))
	}
	// This test's own process descends from whatever started it; the
	// walk must end, and must not take a non-pane unit for a pane.
	if u := (realCard{}).PaneScope(os.Getpid()); u != "" && !strings.HasPrefix(u, "coppice-pane-") {
		t.Fatalf("PaneScope of this test = %q", u)
	}
}
