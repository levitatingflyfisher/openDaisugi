package steward

import (
	"math"
	"testing"
)

// S17b: each call row keeps its four token counts; the cost report prices
// them per event and in all, and a call that reported no usage is counted
// as unknown, never as free.
func TestTheCostReportPricesEachKindOfToken(t *testing.T) {
	s, _ := newStore(t)
	m := &fakeModel{answers: []fakeAnswer{
		{text: "no block", usage: &Usage{Input: 1_000_000}},
		{text: block(eventBlock), usage: &Usage{Input: 1000, CacheWrite: 100_000, CacheRead: 0, Output: 2000}},
		{text: block(eventBlock), usage: &Usage{Input: 1000, CacheRead: 100_000, Output: 1000}},
	}}
	r, _, _ := newRunner(s, m)
	a := send(t, s, "lead-a", "one")
	b := send(t, s, "lead-b", "two")
	for range 2 {
		if out, err := r.RunOnce(ctx); err != nil || out.Status != StatusDone {
			t.Fatalf("%+v %v", out, err)
		}
	}
	calls, _ := s.Calls(a)
	if len(calls) != 2 || *calls[1].Usage != (Usage{Input: 1000, CacheWrite: 100_000, Output: 2000}) {
		t.Fatalf("calls %+v", calls)
	}
	// A row with no usage, as a call that failed before it reported one.
	if err := s.logCall(CallRow{EventID: b, Attempt: 9, Model: "x", StartedAt: "t", Outcome: OutcomeCallFailed}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Cost(DefaultPrices())
	if err != nil {
		t.Fatal(err)
	}
	near := func(x, y float64) bool { return math.Abs(x-y) < 1e-9 }
	// a: 1.001M input at $3, 100k writes at $3.75, 2k output at $15.
	wantA := (1_001_000*3 + 100_000*3.75 + 2000*15) / 1e6
	// b: 1k input, 100k reads at $0.30, 1k output.
	wantB := (1000*3 + 100_000*0.30 + 1000*15) / 1e6
	if len(rep.Events) != 2 || rep.Events[0].EventID != a || !near(rep.Events[0].Dollars, wantA) ||
		rep.Events[0].Calls != 2 || rep.Events[0].Unknown != 0 || rep.Events[1].Unknown != 1 || !near(rep.Events[1].Dollars, wantB) {
		t.Fatalf("events %+v", rep.Events)
	}
	if !near(rep.Dollars, wantA+wantB) || rep.Usage.CacheRead != 100_000 || rep.Usage.Input != 1_002_000 || rep.Unknown != 1 {
		t.Fatalf("total %+v", rep)
	}
}
