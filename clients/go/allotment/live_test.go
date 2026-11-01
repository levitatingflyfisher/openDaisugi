package allotment

import (
	"fmt"
	"testing"
	"time"
)

// The liveness properties L1 to L5 of docs/spec/allotment.md, each as a
// trace with a clock the test moves. They hold under fairness: a live
// caller renews its lease and repeats its waiting claim.

// until steps the clock by 5 s, with the given leases renewing and the
// given waiters repeating, until done reports true or the limit passes.
// It returns the time it took.
func (r *run) until(limit time.Duration, tokens func() []uint64, waiters func() []Claim, done func(fx []Effect) bool) (time.Duration, bool) {
	r.t.Helper()
	start := r.now
	for r.now.Sub(start) <= limit {
		var fx []Effect
		for _, tok := range tokens() {
			fx = append(fx, r.step(EvRenew{Token: tok})...)
		}
		for _, w := range waiters() {
			fx = append(fx, r.claim(w)...)
		}
		if done(fx) {
			return r.now.Sub(start), true
		}
		r.advance(5 * time.Second)
	}
	return r.now.Sub(start), false
}

func granted(owner Owner) func(fx []Effect) bool {
	return func(fx []Effect) bool {
		for _, g := range all[FxGrant](fx) {
			if g.Lease.Owner == owner {
				return true
			}
		}
		return false
	}
}

func none() []uint64 { return nil }

// L1, the ledger's half: an interactive claim puts the holder in
// yielding in the same step, and the card is the claimer's no later
// than the end of the holder's grace, even when the holder never
// answers. The holder's half, cancelling its call, is the session's.
func TestL1LedgerHalf(t *testing.T) {
	for band, grace := range map[Band]time.Duration{Lead: 60 * time.Second, Scavenger: 30 * time.Second, Idle: 30 * time.Second} {
		r, victim := settled(t, band)
		phone := Claim{Owner: "local:phone", Band: Interactive, Model: "granite"}
		fx := r.claim(phone)
		if y, ok := find[FxYield](fx); !ok || y.Token != victim.Token {
			t.Fatalf("%v holder: not asked in the step of the claim: %#v", band, fx)
		}
		// The holder is deaf: it renews and never releases.
		took, ok := r.until(2*time.Minute, func() []uint64 { return []uint64{victim.Token} },
			func() []Claim { return []Claim{phone} }, granted("local:phone"))
		if !ok || took > grace {
			t.Errorf("%v holder: the claimer waited %v, want at most the grace %v", band, took, grace)
		}
	}
	// A holder that obeys hands the card over at once.
	r, victim := settled(t, Scavenger)
	phone := Claim{Owner: "local:phone", Band: Interactive}
	r.claim(phone)
	r.advance(5 * time.Second) // one notice later it learns of the yield
	if fx := r.step(EvRelease{Token: victim.Token}); !granted("local:phone")(fx) {
		t.Fatalf("a release by the victim did not grant the claimer: %#v", fx)
	}
}

// L2: a lease whose holder stops renewing is gone within the TTL, and
// its capacity goes to the waiter at that step.
func TestL2ADeadHolderIsGoneWithinTTL(t *testing.T) {
	for _, lastRenew := range []time.Duration{0, 13 * time.Second, 59 * time.Second, 5 * time.Minute} {
		r := newRun(t, DefaultPolicy())
		l := r.grant(Claim{Owner: "local:dead"})
		if lastRenew > 0 {
			r.keep(lastRenew, []uint64{l.Token})
		}
		waiter := Claim{Owner: "local:waiter"}
		took, ok := r.until(2*time.Minute, none, func() []Claim { return []Claim{waiter} }, granted("local:waiter"))
		if !ok || took > 60*time.Second {
			t.Errorf("last renew at %v: the waiter got the card after %v, want within the TTL", lastRenew, took)
		}
	}
}

// L3: a scavenger that has waited scavenger_floor is served at the next
// vacancy ahead of the leads. Two leads take turns on the card for
// ever; without the floor the scavenger would never run. Its wait is
// bounded by the floor plus one hold of a lead plus that lead's grace.
func TestL3TheFlooredScavengerIsServedAtTheNextVacancy(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	leads := map[Owner]Claim{
		"local:a": {Owner: "local:a", Band: Lead, Model: "granite"},
		"local:b": {Owner: "local:b", Band: Lead, Model: "granite"},
	}
	held := map[Owner]uint64{}
	held["local:a"] = r.grant(leads["local:a"]).Token
	scav := Claim{Owner: "local:pando", Band: Scavenger, Model: "gemma"}
	start := r.now
	var got Lease
	for r.now.Sub(start) < 4*time.Hour && got.Token == 0 {
		r.advance(5 * time.Second)
		var fx []Effect
		for owner, tok := range held {
			out := r.step(EvRenew{Token: tok})
			if has[FxLeaseLost](out) {
				delete(held, owner)
			}
			// A lead that is asked to yield obeys at its call boundary.
			if rn, ok := find[FxRenewed](out); ok && rn.Lease.State == Yielding {
				out = append(out, r.step(EvRelease{Token: tok})...)
				delete(held, owner)
			}
			fx = append(fx, out...)
		}
		// Both leads always want the card; the scavenger always waits.
		for _, owner := range []Owner{"local:a", "local:b"} {
			if _, ok := held[owner]; !ok {
				fx = append(fx, r.claim(leads[owner])...)
			}
		}
		fx = append(fx, r.claim(scav)...)
		for _, g := range all[FxGrant](fx) {
			switch g.Lease.Owner {
			case "local:pando":
				got = g.Lease
			default:
				held[g.Lease.Owner] = g.Lease.Token
			}
		}
	}
	if got.Token == 0 {
		t.Fatal("two leads taking turns starved the scavenger for four hours")
	}
	waited := r.now.Sub(start)
	bound := 7200*time.Second + 1800*time.Second + 60*time.Second + 10*time.Second
	if waited < 7200*time.Second || waited > bound {
		t.Errorf("the scavenger waited %v, want between the floor and %v", waited, bound)
	}
	if got.FloorUntil.IsZero() {
		t.Error("the grant carries no floor window")
	}
}

// L4: a holder with a waiter of its own band is asked within max_hold,
// or within its capped estimate when it declared hold.
func TestL4InterruptibleIsAskedWithinMaxHold(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a", Band: Lead})
	waiter := Claim{Owner: "local:b", Band: Lead}
	took, ok := r.until(time.Hour, func() []uint64 { return []uint64{l.Token} },
		func() []Claim { return []Claim{waiter} }, func(fx []Effect) bool { return has[FxYield](fx) })
	if !ok || took != 1800*time.Second {
		t.Fatalf("asked after %v, want max_hold", took)
	}
}

func TestL4HoldIsAskedWithinItsCappedEstimate(t *testing.T) {
	for declared, want := range map[int]time.Duration{
		900:    900 * time.Second,
		0:      1800 * time.Second, // a hold with no estimate gets max_hold
		100000: 7200 * time.Second, // capped at max_declared_hold
	} {
		r := newRun(t, DefaultPolicy())
		l := r.grant(Claim{Owner: "local:a", Band: Lead, Yield: YieldHold, EstimateS: declared})
		waiter := Claim{Owner: "local:b", Band: Lead}
		took, ok := r.until(3*time.Hour, func() []uint64 { return []uint64{l.Token} },
			func() []Claim { return []Claim{waiter} }, func(fx []Effect) bool { return has[FxYield](fx) })
		if !ok || took != want {
			t.Errorf("declared %d: asked after %v, want %v", declared, took, want)
		}
	}
}

// L5: no claim is passed for ever by later claims of its own band and
// bucket. A new claim for the loaded model arrives every 20 s, and the
// card changes hands every 40 s. The one claim for another model is
// passed while it is inside its switch cost, and no longer.
func TestL5NoClaimIsPassedForEverInItsBandAndBucket(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	holder := r.grant(Claim{Owner: "local:g0", Model: "gemma"})
	r.step(observe("gemma"))
	other := Claim{Owner: "local:other", Model: "granite"}
	r.queue(other)
	waiting := []Claim{other}
	start := r.now
	passed := 0
	for i := 1; r.now.Sub(start) < 10*time.Minute; i++ {
		r.advance(20 * time.Second)
		r.step(observe("gemma"))
		r.step(EvRenew{Token: holder.Token})
		waiting = append(waiting, Claim{Owner: Owner(fmt.Sprintf("local:g%d", i)), Model: "gemma"})
		var fx []Effect
		for _, w := range waiting {
			fx = append(fx, r.claim(w)...)
		}
		if i%2 == 0 {
			fx = append(fx, r.step(EvRelease{Token: holder.Token})...)
		}
		g, ok := find[FxGrant](fx)
		if !ok {
			continue
		}
		if g.Lease.Owner == "local:other" {
			waited := r.now.Sub(start)
			// Its switch cost is 60 s, and the next vacancy after that is at 80 s.
			if waited != 80*time.Second || passed != 1 {
				t.Fatalf("granted after %v, passed %d times; want 80 s and once", waited, passed)
			}
			return
		}
		passed++
		holder = g.Lease
		for j, w := range waiting {
			if w.Owner == g.Lease.Owner {
				waiting = append(waiting[:j], waiting[j+1:]...)
				break
			}
		}
	}
	t.Fatal("later claims for the loaded model passed the claim for another model for ten minutes")
}
