package steward

import (
	"math"
	"testing"
)

// S34a: the turn scorer counts each expected item by its kind, and counts
// every item of a kind in the text that is not expected against precision.
func TestScoreTurnCountsEachKind(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	roster := []string{"wren", "wrenna", "orrin"}
	text := `th-3 [open] lead=wren | the harbor map | refs: 3f9a2c1d7e0b, cmd-00aa11bb22cc33dd, board-7411, "no deploys on a sunday evening"
th-9 [open] lead=wrenna | a decoy | refs: 3f9a2c1d70ff, board-7412
n-4 2026-11-18 orrin said the tide table is late`
	want := []string{"3f9a2c1d7e0b", "cmd-00aa11bb22cc33dd", "board-7411", `"no deploys on a sunday evening"`, "wren",
		"the tide table is late", "cmd-ffffffffffffffff"}
	sc := ScoreTurn(text, want, roster, "orrin")
	got := map[string][3]int{}
	for k, s := range sc.ByKind {
		got[k] = [3]int{s.TP, s.Predicted, s.Expected}
	}
	wantCounts := map[string][3]int{
		KindCommit: {1, 2, 1},
		KindCmd:    {1, 1, 2},
		KindBoard:  {1, 2, 1},
		KindRuling: {1, 1, 1},
		KindName:   {1, 2, 1}, // orrin is the sender: never counted
		KindText:   {1, 1, 1}, // a whole string counts by containment, never against precision
	}
	for k, w := range wantCounts {
		if got[k] != w {
			t.Errorf("%s: got tp/pred/exp %v, want %v", k, got[k], w)
		}
	}
	if a := sc.All; a.TP != 6 || a.Predicted != 9 || a.Expected != 7 || !near(a.Precision, 6.0/9) || !near(a.Recall, 6.0/7) {
		t.Fatalf("all: %+v", a)
	}
	// Pooling adds the counts and computes the rates again.
	var pool TurnScore
	pool.Add(sc)
	pool.Add(ScoreTurn("nothing here", []string{"board-7411"}, roster, ""))
	if b := pool.ByKind[KindBoard]; b.TP != 1 || b.Predicted != 2 || b.Expected != 2 || !near(b.Recall, 0.5) || !near(b.F1, 0.5) {
		t.Fatalf("pooled board: %+v", b)
	}
	// A short commit form is not its long form; a name inside a longer
	// name is not the name.
	sc = ScoreTurn("lead=wrenna 3f9a2c1", []string{"3f9a2c1d7e0b", "wren"}, roster, "")
	if sc.ByKind[KindCommit].TP != 0 || sc.ByKind[KindName].TP != 0 || sc.ByKind[KindName].Predicted != 1 {
		t.Fatalf("%+v", sc.ByKind)
	}
	// Nothing expected and nothing said: perfect.
	if sc = ScoreTurn("fine", nil, roster, ""); !near(sc.All.F1, 1) {
		t.Fatalf("%+v", sc.All)
	}
}

// A roster name with a hyphen is found as a whole name, and only so: a
// lead named lead-b is not found in "lead-bx" or in "lead b".
func TestScoreTurnFindsHyphenatedNames(t *testing.T) {
	roster := []string{"lead-b", "lead-ab-2"}
	sc := ScoreTurn("ask lead-b, then Lead-Ab-2.", []string{"lead-b", "lead-ab-2"}, roster, "owner")
	if sc.ByKind[KindName].TP != 2 || sc.ByKind[KindName].Predicted != 2 {
		t.Fatalf("%+v", sc.ByKind[KindName])
	}
	sc = ScoreTurn("ask lead-bx or lead b", []string{"lead-b"}, roster, "owner")
	if sc.ByKind[KindName].TP != 0 || sc.ByKind[KindName].Predicted != 0 {
		t.Fatalf("%+v", sc.ByKind[KindName])
	}
}
