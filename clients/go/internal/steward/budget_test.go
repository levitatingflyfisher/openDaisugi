package steward

import (
	"bytes"
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

// S36: a failed call keeps its reason (what claude -p said) on the
// question's line, and is priced from the usage it reported. Only a call
// that reported no usage at all is not priced, and the report counts it.
func TestShapeKeepsAFailedCallsReasonAndPricesItsUsage(t *testing.T) {
	m := &fakeModel{answers: []fakeAnswer{
		{err: errors.New("claude -p exited 1; subtype error_max_turns; stderr: OUT-OF-TURNS"),
			usage: &Usage{Input: 1000, Output: 100}},
		{text: "The epub fix.", usage: &Usage{Input: 1000, Output: 100}},
		{err: errors.New("claude -p exited 1; no JSON on stdout; stderr: CRASHED")},
	}}
	set := `{"q": "a?", "expect": ["x"]}
{"q": "b?", "expect": ["epub fix"]}
{"q": "c?", "expect": ["y"]}
`
	var out bytes.Buffer
	o := ShapeOptions{Questions: writeShapeSet(t, set), Dir: filepath.Join(t.TempDir(), "shape"), Model: m,
		Memory: &fakeMemory{view: "v"}, Caps: DefaultCaps(), ViewBytes: 32 << 10, Rules: DefaultRules,
		Prices: DefaultPrices(), Out: &out}
	rep, err := Shape(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	r := rep.Results
	if r[0].Status != StatusFailed || !strings.Contains(r[0].Reason, "error_max_turns") ||
		!strings.Contains(r[0].Reason, "OUT-OF-TURNS") || r[1].Reason != "" || !strings.Contains(r[2].Reason, "CRASHED") {
		t.Fatalf("reasons %q %q %q", r[0].Reason, r[1].Reason, r[2].Reason)
	}
	lines := strings.Split(out.String(), "\n")
	if !strings.HasPrefix(lines[0], "q1 ") || !strings.Contains(lines[0], "error_max_turns") ||
		!strings.Contains(lines[0], "OUT-OF-TURNS") || !strings.Contains(lines[2], "CRASHED") {
		t.Fatalf("the question lines lack the reason:\n%s", out.String())
	}
	c := rep.All.Cost
	want := 2 * (1000*3.0 + 100*15.0) / 1e6
	if c.Usage != (Usage{Input: 2000, Output: 200}) || math.Abs(c.Dollars-want) > 1e-9 || c.Unknown != 1 || c.Calls != 3 {
		t.Fatalf("cost %+v; the failed call with usage is priced, the one without is not", c)
	}
	if !strings.Contains(out.String(), "cost at view 32768 bytes: $0.0090, 3 calls, 1 not priced") {
		t.Fatalf("no cost line for the size:\n%s", out.String())
	}
}

// S36: --max-dollars stops the run before a question that could pass the
// cap: the dollars spent (from usage) plus the dearest question so far,
// so a whole question never passes it. Spent and Dearest carry what
// earlier sizes of the exam cost.
func TestShapeStopsOnceSpendingPassesMaxDollars(t *testing.T) {
	// Each call: 1000 output tokens, $0.015 at the default prices.
	each := func() fakeAnswer { return fakeAnswer{text: "x", usage: &Usage{Output: 1000}} }
	set := `{"q": "a?", "expect": ["x"]}
{"q": "b?", "expect": ["x"]}
{"q": "c?", "expect": ["x"]}
`
	run := func(spent, dearest float64) (ShapeReport, *fakeModel, string) {
		m := &fakeModel{answers: []fakeAnswer{each(), each(), each()}}
		var out bytes.Buffer
		o := ShapeOptions{Questions: writeShapeSet(t, set), Dir: filepath.Join(t.TempDir(), "shape"), Model: m,
			Memory: &fakeMemory{view: "v"}, Caps: DefaultCaps(), Rules: DefaultRules, Prices: DefaultPrices(),
			MaxDollars: 0.02, Spent: spent, Dearest: dearest, Out: &out}
		rep, err := Shape(context.Background(), o)
		if err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		return rep, m, out.String()
	}
	rep, m, out := run(0, 0)
	// After q1 $0.015; q2 could reach $0.030, past $0.02: it is not asked,
	// and the run never passes the cap.
	if m.calls() != 1 || len(rep.Results) != 1 || rep.Stopped == "" || math.Abs(rep.Dearest-0.015) > 1e-9 ||
		!strings.Contains(out, "stopped before question 2 of 3: $0.0150 spent, and the next could pass --max-dollars $0.0200 (the dearest question so far cost $0.0150)") {
		t.Fatalf("%d calls, stopped %q\n%s", m.calls(), rep.Stopped, out)
	}
	if math.Abs(rep.All.Cost.Dollars-0.015) > 1e-9 {
		t.Fatalf("cost %+v", rep.All.Cost)
	}
	// An earlier size's dearest question counts: $0.01 spent plus $0.015
	// passes $0.02, so nothing is asked.
	if rep, m, out = run(0.01, 0.015); m.calls() != 0 || len(rep.Results) != 0 ||
		!strings.Contains(out, "stopped before question 1 of 3") {
		t.Fatalf("dearest carried: %d calls\n%s", m.calls(), out)
	}
	// An exam that already spent past the cap on an earlier size asks nothing.
	rep, m, out = run(0.05, 0)
	if m.calls() != 0 || len(rep.Results) != 0 || !strings.Contains(out, "stopped before question 1 of 3") {
		t.Fatalf("%d calls\n%s", m.calls(), out)
	}
}

// S32: the shadow run prices its drafts from usage, says how many calls
// were not priced, and stops before an event that could pass
// --max-dollars: the spend so far plus the dearest event so far.
func TestShadowStopsOnceSpendingPassesMaxDollars(t *testing.T) {
	ans := func() fakeAnswer {
		return fakeAnswer{text: block(`{"replies": [], "ledger": [], "notes": [], "summary": "s"}`),
			usage: &Usage{Output: 1000}}
	}
	m := &fakeModel{answers: []fakeAnswer{ans(), ans(), ans()}}
	var out bytes.Buffer
	o := ShadowOptions{Transcript: syntheticTranscript(t), Dir: t.TempDir(), Model: m, Memory: &fakeMemory{view: "v"},
		Caps: DefaultCaps(), Rules: DefaultRules, Prices: DefaultPrices(), MaxDollars: 0.02, Out: &out}
	rep, err := Shadow(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	// Like shape's guard: after event 1 ($0.015), event 2 could reach
	// $0.030, past $0.02, so it is not run and the cap is never passed.
	if rep.Ran != 1 || m.calls() != 1 || !rep.Stopped || math.Abs(rep.Dollars-0.015) > 1e-9 ||
		!strings.Contains(out.String(), "stopped before the next event: $0.0150 spent, and the next could pass --max-dollars $0.0200 (the dearest event so far cost $0.0150)") ||
		!strings.Contains(out.String(), "cost: $0.0150, 1 calls, 0 not priced") {
		t.Fatalf("%+v, %d calls\n%s", rep, m.calls(), out.String())
	}
}
