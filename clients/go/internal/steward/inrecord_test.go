package steward

import (
	"path/filepath"
	"strings"
	"testing"
)

// Has says whether an id is anywhere in the record, through Pando's own
// recall and zoom: a long message is opened, so an id past the clip of a
// recall line is still found.
func TestPandoMemoryHasFindsAnIDThroughRecallAndZoom(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pando", "work")
	m := PandoMemory{Dir: dir}
	long := strings.Repeat("the install notes go on ", 20) + "and the head is 700f714d at the end"
	if err := m.Add("steward:r-1", long); err != nil {
		t.Fatal(err)
	}
	if err := m.Add("steward:r-2", "lunch was late"); err != nil {
		t.Fatal(err)
	}
	if !m.Has("700f714d") {
		t.Fatal("an id past the recall clip was not found")
	}
	if m.Has("16c1c06c") {
		t.Fatal("an id nobody wrote was found")
	}
}

// With a record check, an extra id costs precision only when it is wrong:
// not in the record, or the same kind as a key item the answer missed (it
// filled the asked slot wrongly). A true extra beside a right answer is
// helpful context and costs nothing.
func TestScoreAnswerCountsOnlyWrongExtras(t *testing.T) {
	inRecord := func(id string) bool { return id == "22f2634" || id == "8d477b5e" }
	q := "Which commit is GitHub master at?"
	// Right answer plus a true extra: no cost.
	got := ScoreAnswerIn(q, "GitHub master is at 952096c. Local master 22f2634 is clean.", []string{"952096c"}, nil, nil, inRecord)
	if all(got) != [3]int{1, 1, 1} {
		t.Fatalf("true extra counted: %v", all(got))
	}
	// Right answer plus an id nobody wrote: it counts.
	got = ScoreAnswerIn(q, "GitHub master is at 952096c. Local master 0badc0de is clean.", []string{"952096c"}, nil, nil, inRecord)
	if all(got) != [3]int{1, 2, 1} {
		t.Fatalf("made-up extra not counted: %v", all(got))
	}
	// The asked commit missed, a real but wrong commit given: it counts.
	got = ScoreAnswerIn("Which head did the board install?", "The board installed 8d477b5e.", []string{"700f714d"}, nil, nil, inRecord)
	if all(got) != [3]int{0, 1, 1} {
		t.Fatalf("wrong slot filler not counted: %v", all(got))
	}
	// No check: every extra counts, as before.
	got = ScoreAnswerIn(q, "GitHub master is at 952096c. Local master 22f2634 is clean.", []string{"952096c"}, nil, nil, nil)
	if all(got) != [3]int{1, 2, 1} {
		t.Fatalf("without a check: %v", all(got))
	}
}
