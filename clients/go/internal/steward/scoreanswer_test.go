package steward

import (
	"strings"
	"testing"
)

func all(s TurnScore) [3]int { return [3]int{s.All.TP, s.All.Predicted, s.All.Expected} }

// An id the question already gave is not a prediction: saying it back is
// not a claim.
func TestScoreAnswerSkipsTheQuestionsOwnIDs(t *testing.T) {
	got := ScoreAnswer("Which lead did board-0172 name?", "Tombo, named in board-0172.", []string{"Tombo"}, nil, nil)
	if all(got) != [3]int{1, 1, 1} {
		t.Fatalf("score %v", all(got))
	}
}

// A quote is evidence, not an id.
func TestScoreAnswerDoesNotCountQuotes(t *testing.T) {
	got := ScoreAnswer("What price?", `It is $49: the ruling says "every printed book is $49 a copy".`, []string{"49"}, nil, nil)
	if all(got) != [3]int{1, 1, 1} {
		t.Fatalf("score %v", all(got))
	}
}

// A key word only mentioned in a sentence marked as context (mentions,
// later, older, other, earlier, nearest, closest) is not credited.
func TestScoreAnswerCreditsOnlyWhatTheAnswerAsserts(t *testing.T) {
	q := "What company name did the owner rule?"
	a := "The owner ruled \"Intergenerational Symbolic Systems\" in board-0183.\n\n" +
		"The summary also mentions a \"Lamplighter Family LLC\", which I read as a label."
	got := ScoreAnswer(q, a, []string{"Lamplighter Family LLC"}, nil, nil)
	if all(got) != [3]int{0, 1, 1} {
		t.Fatalf("passing mention credited: %v", all(got))
	}
	q2 := "From which commit was the demo to restart?"
	a2 := "From master at commit aaccfe9.\n\nFuku's later note says the work was committed up to d06e675."
	if got := ScoreAnswer(q2, a2, []string{"d06e675"}, nil, nil); all(got) != [3]int{0, 1, 1} {
		t.Fatalf("later note credited: %v", all(got))
	}
	// The same word asserted is credited.
	if got := ScoreAnswer(q2, "From master at d06e675.", []string{"d06e675"}, nil, nil); all(got) != [3]int{1, 1, 1} {
		t.Fatalf("asserted id: %v", all(got))
	}
	// An id named only as context is no claim either way.
	if got := ScoreAnswer(q2, "From d06e675. Later lines mention other heads such as aaccfe9.", []string{"d06e675"}, nil,
		nil); all(got) != [3]int{1, 1, 1} {
		t.Fatalf("context id counted: %v", all(got))
	}
}

// The key's also list holds ids that are right but not asked for: an
// answer that names one is not marked down.
func TestScoreAnswerAcceptsTheKeysAlsoList(t *testing.T) {
	a := "GitHub master is at 952096c. Local master 22f2634 is clean."
	if got := ScoreAnswer("Which commit is GitHub master at?", a, []string{"952096c"}, []string{"22f2634"},
		nil); all(got) != [3]int{1, 1, 1} {
		t.Fatalf("also id counted: %v", all(got))
	}
	if got := ScoreAnswer("Which commit is GitHub master at?", a, []string{"952096c"}, nil, nil); all(got) != [3]int{1, 2, 1} {
		t.Fatalf("without also: %v", all(got))
	}
}

// An id that holds an expected text is that hit, counted once: board-0168
// answers "0168".
func TestScoreAnswerAnIDHoldingTheExpectedTextIsTheHit(t *testing.T) {
	if got := ScoreAnswer("Which board number?", "It is board-0168.", []string{"0168"}, nil, nil); all(got) != [3]int{1, 1, 1} {
		t.Fatalf("score %v", all(got))
	}
}

// The write-back line is not the plain answer the exam asked for.
func TestScoreAnswerIgnoresThePandoLine(t *testing.T) {
	a := "It is 952096c.\n\n<pando-line>Answered: 952096c, local 22f2634.</pando-line>"
	if got := ScoreAnswer("Which commit?", a, []string{"952096c"}, nil, nil); all(got) != [3]int{1, 1, 1} {
		t.Fatalf("score %v", all(got))
	}
}

// Rescore scores a saved report again from its answers and the question
// set (matched by question text), with no call.
func TestRescoreUsesTheSavedAnswers(t *testing.T) {
	rep := ShapeReport{Results: []ShapeResult{
		{Q: "Which commit?", Kind: "shipped", Expect: []string{"952096c"}, Status: StatusDone,
			Answer: "It is 952096c. Local master 22f2634 is clean."},
		{Q: "Which lead?", Kind: "who", Expect: []string{"Omi"}, Status: StatusDone, Answer: "Omi."},
	}}
	qs := []ShapeQuestion{{Q: "Which commit?", Expect: []string{"952096c"}, Also: []string{"22f2634"}},
		{Q: "Which lead?", Expect: []string{"Omi"}}}
	out, err := Rescore(rep, qs, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if all(out.All.Score) != [3]int{2, 2, 2} || out.ByKind["who"].Questions != 1 {
		t.Fatalf("rescored %v %+v", all(out.All.Score), out.ByKind)
	}
	if _, err := Rescore(rep, qs[:1], nil, nil); err == nil || !strings.Contains(err.Error(), "Which lead?") {
		t.Fatalf("a result with no question: %v", err)
	}
}
