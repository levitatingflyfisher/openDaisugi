package steward

import (
	"strings"
	"testing"
)

// S35: a live runner with NoteOpen set gives every turn a Memory files
// line, in the shared part, that names the exact command; with none set
// (the shadow, whose draft has no tools) the turn has no such line. Both
// turns stay within the 24 KiB budget with a full view and recall.
func TestTheTurnSaysHowToOpenAMemoryFile(t *testing.T) {
	s, _ := newStore(t)
	send(t, s, "planner", "Shipped 1a2b3c4.")
	ev, _ := s.Claim()
	mem := &fakeMemory{view: strings.Repeat("a view line of the floor, some sixty bytes long, give or take\n", 2000),
		recall: strings.Repeat("1\t0.9\ta recall hit that is a fair bit longer than a view line, as hits are\n", 200)}
	r := &Runner{Store: s, Memory: mem, Caps: DefaultCaps(), Rules: DefaultRules, RecallK: 8,
		NoteOpen: "daisugi steward note-open NAME --state /srv/steward"}
	turn, err := r.Build(*ev)
	if err != nil {
		t.Fatal(err)
	}
	line := "run `daisugi steward note-open NAME --state /srv/steward`"
	if !strings.Contains(turn.Shared, "## Memory files\n") || !strings.Contains(turn.Shared, line) {
		t.Fatalf("no memory files line in the shared part:\n%s", turn.Shared)
	}
	if len(strings.TrimPrefix(turn.WithRetry(strings.Repeat("r", 2000)), turn.Shared)) > DefaultCaps().Budget() {
		t.Fatalf("the turn is %d bytes, over the budget", len(turn.Text))
	}
	r.NoteOpen = ""
	turn, err = r.Build(*ev)
	if err != nil || strings.Contains(turn.Text, "## Memory files") || strings.Contains(turn.Text, "note-open") {
		t.Fatalf("a turn with no note-open names it: %v\n%s", err, turn.Shared)
	}
}
