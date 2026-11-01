package allotment

import (
	"testing"
	"time"
)

// t0 is where every test's clock starts. It is UTC with no monotonic
// part, so a state compares equal after a JSON round trip.
var t0 = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

const cardMB = 10000

func boxCard() Card {
	return Card{Host: "box", GPU: "0", Endpoint: "http://127.0.0.1:11435", Backend: "ollama", VRAMTotalMB: cardMB}
}

// run drives Step for a test: it keeps the state and a clock the test
// moves by hand.
type run struct {
	t   *testing.T
	s   State
	now time.Time
}

func newRun(t *testing.T, p Policy, cards ...Card) *run {
	t.Helper()
	if len(cards) == 0 {
		cards = []Card{boxCard()}
	}
	return &run{t: t, s: NewState(p, cards), now: t0}
}

func (r *run) step(e Event) []Effect {
	r.t.Helper()
	next, fx := Step(r.s, e, r.now)
	r.s = next
	return fx
}

func (r *run) advance(d time.Duration) { r.now = r.now.Add(d) }

func (r *run) claim(c Claim) []Effect {
	r.t.Helper()
	return r.step(EvClaim{Claim: c})
}

// grant claims and fails the test unless a lease comes back.
func (r *run) grant(c Claim) Lease {
	r.t.Helper()
	fx := r.claim(c)
	g, ok := find[FxGrant](fx)
	if !ok {
		r.t.Fatalf("claim %+v was not granted: %#v", c, fx)
	}
	return g.Lease
}

// queue claims and fails the test unless the claim is queued.
func (r *run) queue(c Claim) FxQueue {
	r.t.Helper()
	fx := r.claim(c)
	q, ok := find[FxQueue](fx)
	if !ok {
		r.t.Fatalf("claim %+v was not queued: %#v", c, fx)
	}
	return q
}

// find returns the first effect of type T.
func find[T Effect](fx []Effect) (T, bool) {
	for _, f := range fx {
		if v, ok := f.(T); ok {
			return v, true
		}
	}
	var zero T
	return zero, false
}

// all returns every effect of type T, in order.
func all[T Effect](fx []Effect) []T {
	var out []T
	for _, f := range fx {
		if v, ok := f.(T); ok {
			out = append(out, v)
		}
	}
	return out
}

func has[T Effect](fx []Effect) bool {
	_, ok := find[T](fx)
	return ok
}
