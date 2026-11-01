package steward

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// shapeSet is a small synthetic question set: two kinds, three questions.
const shapeSet = `{"q": "Who ruled on night card claims?", "expect": ["lead-b", "\"no card claims at night\""], "kind": "who-ruled"}

{"q": "What shipped on the reader?", "expect": ["1a2b3c4", "epub fix"], "kind": "what-shipped"}
{"q": "What shipped on the box?", "expect": ["cmd-00ff00ff00ff00ff"], "kind": "what-shipped"}
`

func writeShapeSet(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "shape.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// S36: the shape run asks every question in one store, on one frozen
// view, for a plain answer: no write-back block, no ledger, notes or
// replies, no recall and no retry. The system prompt is the same bytes for
// every question, so the prompt cache is written once a run. Each answer
// is scored by containment of its expected strings, pooled by kind.
func TestShapeAsksEachQuestionForAPlainAnswerInOneStore(t *testing.T) {
	m := &fakeModel{answers: []fakeAnswer{
		// Both expected, plus a board id nobody asked for. No block.
		{text: "lead-b ruled \"no card claims at night\" in board-0238.\n"},
		// The call fails: the question fails, once, and queues nothing.
		{err: errors.New("the call broke")},
		// One of one, as plain text.
		{text: "cmd-00ff00ff00ff00ff ran on the box."},
	}}
	mem := &fakeMemory{view: pandoView([]string{"0+4|SHAPE-VIEW the old work\n", "4+1|the newest line\n"}), recall: "RECALL-HIT"}
	var out bytes.Buffer
	dir := filepath.Join(t.TempDir(), "shape")
	o := ShapeOptions{Questions: writeShapeSet(t, shapeSet), Dir: dir, Model: m,
		Memory: mem, Caps: DefaultCaps(), ViewBytes: 32 << 10, Rules: DefaultRules, Roster: []string{"lead-a", "lead-b"},
		Out: &out}
	rep, err := Shape(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if mem.recalls != 0 || mem.nAdds != 0 {
		t.Fatalf("recall %d, adds %d", mem.recalls, mem.nAdds)
	}
	if len(m.prompts) != 3 {
		t.Fatalf("%d calls; one a question, no retry", len(m.prompts))
	}
	for i, p := range m.prompts {
		if m.systems[i] != m.systems[0] {
			t.Fatalf("call %d has another system prompt:\n%s\n---\n%s", i, m.systems[i], m.systems[0])
		}
		if !has(m.systems[i], "SHAPE-VIEW") || has(p+m.systems[i], "RECALL-HIT") || has(p, "## Pando recall") ||
			has(p+m.systems[i], "## Write-back") || has(p+m.systems[i], "```json") || has(p, "## Ledger") ||
			has(p, "## Notes") || has(p, "Write replies only to") || has(m.systems[i], "zoom(") {
			t.Fatalf("call %d is not a plain question on the view alone:\n%s\n%s", i, m.systems[i], p)
		}
		if !has(p, "## Answer") && !has(m.systems[i], "## Answer") {
			t.Fatalf("call %d does not ask for a plain answer:\n%s\n%s", i, m.systems[i], p)
		}
	}
	if !has(m.prompts[2], "What shipped on the box?") || has(m.prompts[2], "the reader") {
		t.Fatalf("the third prompt:\n%s", m.prompts[2])
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "steward.db" {
		t.Fatalf("the run's folder holds %v; one store a run", ents)
	}
	s, err := OpenStore(filepath.Join(dir, "steward.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	evs, _ := s.Events(true)
	threads, _ := s.Threads(true)
	notes, _ := s.Notes()
	if len(evs) != 3 || len(threads) != 0 || len(notes) != 0 {
		t.Fatalf("events %d, threads %d, notes %d", len(evs), len(threads), len(notes))
	}
	for _, ev := range evs {
		if rp, _ := s.Replies(ev.ID); len(rp) != 0 {
			t.Fatalf("event %d has replies %v", ev.ID, rp)
		}
	}
	if len(rep.Results) != 3 || rep.Results[0].Status != StatusDone || rep.Results[1].Status != StatusFailed ||
		rep.Results[1].Answer != "" || rep.Results[2].Answer != "cmd-00ff00ff00ff00ff ran on the box." {
		t.Fatalf("results %+v", rep.Results)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	who, what := rep.ByKind["who-ruled"].Score.All, rep.ByKind["what-shipped"].Score.All
	// who-ruled: 2 of 2 found, 3 predicted (the stray board id): P 2/3, R 1.
	if who.TP != 2 || who.Expected != 2 || who.Predicted != 3 || !near(who.Recall, 1) || !near(who.Precision, 2.0/3) {
		t.Fatalf("who-ruled %+v", who)
	}
	// what-shipped: the cmd id found of 3 expected; nothing stray.
	if what.TP != 1 || what.Expected != 3 || !near(what.Recall, 1.0/3) || !near(what.Precision, 1) {
		t.Fatalf("what-shipped %+v", what)
	}
	if rep.All.Score.All.TP != 3 || rep.All.Score.All.Expected != 5 || rep.All.Questions != 3 {
		t.Fatalf("all %+v", rep.All)
	}
	for _, want := range []string{"who-ruled", "what-shipped", "all: P "} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("the report lacks %q:\n%s", want, out.String())
		}
	}
	// A second run into the same folder is refused: its store is not fresh.
	if _, err := Shape(context.Background(), o); err == nil {
		t.Fatal("a second run into a used folder")
	}
}

// S36: with the lookup on, the turn says how to open a line, and the run
// reads the lookup server's log after each question: how many zoom and
// date calls it made, and whether a zoom's range [id, id+n) of the main
// store held one of the question's source ids. A question with no source
// ids scores that part as n/a. The cost of each kind and of the run is
// priced from the call rows, each kind of token apart.
func TestShapeScoresWhereTheCallZoomedAndWhatItCost(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shape")
	zlog := filepath.Join(dir, "zoom.jsonl")
	look := func(lines ...string) func() {
		return func() {
			f, err := os.OpenFile(zlog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			for _, l := range lines {
				f.WriteString(l + "\n")
			}
		}
	}
	m := &fakeModel{answers: []fakeAnswer{
		{text: "lead-b ruled.", usage: &Usage{Input: 100, CacheWrite: 10000, Output: 50},
			during: look(`{"tool":"zoom","id":40,"n":4,"ok":true}`, `{"tool":"date","id":42,"ok":true}`)},
		{text: "The epub fix.", usage: &Usage{Input: 100, CacheRead: 10000, Output: 60},
			during: look(`{"tool":"zoom","id":0,"n":7,"ok":true}`, `{"tool":"zoom","id":200,"n":1,"ok":true}`,
				`{"tool":"zoom","id":7,"n":1,"branch":"other","ok":true}`)},
		{text: "Not in the view.", usage: &Usage{Input: 100, CacheRead: 10000, Output: 40},
			during: look(`{"tool":"zoom","id":1,"n":1,"ok":true}`)},
	}}
	set := `{"q": "Who ruled?", "expect": ["lead-b"], "kind": "who-ruled", "source_ids": [42]}
{"q": "What shipped?", "expect": ["epub fix"], "kind": "what-shipped", "source_ids": [7, 100]}
{"q": "What ran?", "expect": ["cmd-00ff00ff00ff00ff"], "kind": "what-shipped"}
`
	var out bytes.Buffer
	o := ShapeOptions{Questions: writeShapeSet(t, set), Dir: dir, Model: m, Memory: &fakeMemory{view: pandoView(
		[]string{"0+50|the old work\n"})}, Caps: DefaultCaps(), Rules: DefaultRules, Roster: []string{"lead-b"},
		Lookup: true, ZoomLog: zlog, Prices: DefaultPrices(), Out: &out}
	rep, err := Shape(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !has(m.systems[0], "zoom(id, n)") {
		t.Fatalf("the turn does not say how to zoom:\n%s", m.systems[0])
	}
	r := rep.Results
	if r[0].ZoomHit == nil || !*r[0].ZoomHit || r[0].ZoomCalls != 1 || r[0].DateCalls != 1 ||
		r[1].ZoomHit == nil || *r[1].ZoomHit || r[1].ZoomCalls != 3 ||
		r[2].ZoomHit != nil || r[2].ZoomCalls != 1 {
		t.Fatalf("zooms %+v", r)
	}
	who, what, all := rep.ByKind["who-ruled"], rep.ByKind["what-shipped"], rep.All
	if who.Located != 1 || who.Hits != 1 || who.HitRate == nil || *who.HitRate != 1 ||
		what.Located != 1 || what.Hits != 0 || *what.HitRate != 0 || what.ZoomsPerQuestion != 2 ||
		all.Located != 2 || all.Hits != 1 || *all.HitRate != 0.5 || all.ZoomCalls != 5 || all.DateCalls != 1 {
		t.Fatalf("kinds %+v %+v %+v", who, what, all)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	c := all.Cost
	if c.Usage != (Usage{Input: 300, CacheWrite: 10000, CacheRead: 20000, Output: 150}) || !near(c.Input, 0.0009) ||
		!near(c.CacheWrite, 0.0375) || !near(c.CacheRead, 0.006) || !near(c.Output, 0.00225) ||
		!near(c.Dollars, 0.04665) || c.Unknown != 0 {
		t.Fatalf("cost %+v", c)
	}
	if !near(who.Cost.Dollars, (100*3+10000*3.75+50*15)/1e6) {
		t.Fatalf("who-ruled cost %+v", who.Cost)
	}
	for _, want := range []string{"zoomed to the right place 1 of 2", "right place n/a",
		"5 zoom calls", fmt.Sprintf("$%.4f", c.Dollars)} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("the report lacks %q:\n%s", want, out.String())
		}
	}
}

// S36: a bad line refuses the whole set, each bad line named.
func TestShapeRefusesABadSet(t *testing.T) {
	for _, bad := range []string{`{"q": "", "expect": ["x"]}`, `{"q": "x", "expect": []}`, `not json`,
		`{"q": "x", "expect": ["y"], "extra": 1}`, `{"q": "x", "expect": [""]}`} {
		_, err := ReadShapeQuestions(strings.NewReader(`{"q": "fine", "expect": ["a"]}` + "\n" + bad + "\n"))
		if err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Fatalf("%s: %v", bad, err)
		}
	}
}

// S36: a question with an "at" reads the memory as of that time.
func TestShapeReadsTheMemoryAsOfAQuestionsTime(t *testing.T) {
	m := &fakeModel{answers: []fakeAnswer{{text: block(eventBlock)}}}
	mem := &fakeMemory{view: "v"}
	o := ShapeOptions{Questions: writeShapeSet(t, `{"q": "x?", "expect": ["y"], "at": "2026-11-18T10:00:00Z"}`),
		Dir: filepath.Join(t.TempDir(), "s"), Model: m, Memory: mem, Caps: DefaultCaps(), Rules: DefaultRules, Out: &bytes.Buffer{}}
	if _, err := Shape(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(mem.asOf) != 1 || !mem.asOf[0].Equal(time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("as of %v", mem.asOf)
	}
	// One run is one frozen view, so its questions share one time or none.
	o.Questions = writeShapeSet(t, `{"q": "x?", "expect": ["y"], "at": "2026-11-18T10:00:00Z"}
{"q": "z?", "expect": ["y"]}`)
	o.Dir = filepath.Join(t.TempDir(), "s2")
	if _, err := Shape(context.Background(), o); err == nil || !strings.Contains(err.Error(), "one time") {
		t.Fatalf("mixed times: %v", err)
	}
}

// S36: source_ids is a list of whole message ids; a bad one refuses the set.
func TestShapeReadsSourceIDs(t *testing.T) {
	qs, err := ReadShapeQuestions(strings.NewReader(`{"q": "x", "expect": ["a"], "source_ids": [3, 9]}`))
	if err != nil || len(qs) != 1 || len(qs[0].SourceIDs) != 2 || qs[0].SourceIDs[1] != 9 {
		t.Fatalf("%+v %v", qs, err)
	}
	for _, bad := range []string{`{"q": "x", "expect": ["a"], "source_ids": [-1]}`,
		`{"q": "x", "expect": ["a"], "source_ids": [1.5]}`, `{"q": "x", "expect": ["a"], "source_ids": "7"}`} {
		if _, err := ReadShapeQuestions(strings.NewReader(bad)); err == nil {
			t.Fatalf("%s: read", bad)
		}
	}
}
