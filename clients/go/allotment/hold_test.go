package allotment

import (
	"testing"
	"time"
)

// keep moves the clock forward by d in steps of 20 s. At each step the
// given leases renew and the given waiters repeat their claims, as live
// callers do. It returns every effect it saw.
func (r *run) keep(d time.Duration, tokens []uint64, waiters ...Claim) []Effect {
	r.t.Helper()
	var fx []Effect
	end := r.now.Add(d)
	for r.now.Before(end) {
		step := 20 * time.Second
		if left := end.Sub(r.now); left < step {
			step = left
		}
		r.advance(step)
		for _, tok := range tokens {
			fx = append(fx, r.step(EvRenew{Token: tok})...)
		}
		for _, w := range waiters {
			fx = append(fx, r.claim(w)...)
		}
	}
	return fx
}

func TestAHolderWithNoWaiterIsNeverAsked(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead})
	if fx := r.keep(3*time.Hour, []uint64{l.Token}); has[FxYield](fx) {
		t.Fatal("a holder with no waiter was asked to yield")
	}
}

func TestInterruptibleIsNotAskedBeforeMaxHold(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead})
	waiter := Claim{Owner: "local:other", Band: Lead}
	if fx := r.keep(1799*time.Second, []uint64{l.Token}, waiter); has[FxYield](fx) {
		t.Fatal("an interruptible holder was asked before max_hold")
	}
}

func TestInterruptibleYieldsToASameBandWaiterAfterMaxHold(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead})
	waiter := Claim{Owner: "local:other", Band: Lead}
	fx := r.keep(1800*time.Second, []uint64{l.Token}, waiter)
	y, ok := find[FxYield](fx)
	if !ok || y.Token != l.Token || !y.By.Equal(t0.Add(1860*time.Second)) {
		t.Fatalf("yields = %#v", all[FxYield](fx))
	}
}

func TestAHoldRuleYieldIsMarkedCooperative(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:scav", Band: Scavenger})
	r.keep(1800*time.Second, []uint64{l.Token}, Claim{Owner: "local:other", Band: Scavenger})
	got := leaseOf(t, r.s, l.Token)
	if got.State != Yielding || !got.Cooperative {
		t.Fatalf("lease = %+v", got)
	}
	// A preemption is not cooperative.
	p, victim := settled(t, Scavenger)
	p.queue(Claim{Owner: "local:lead", Band: Lead})
	if got := leaseOf(t, p.s, victim.Token); got.Cooperative {
		t.Fatalf("a preempted lease is marked cooperative: %+v", got)
	}
}

func TestAHolderPastItsLimitIsAskedAsSoonAsAWaiterComes(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead})
	r.keep(2*time.Hour, []uint64{l.Token})
	fx := r.claim(Claim{Owner: "local:other", Band: Lead})
	if y, ok := find[FxYield](fx); !ok || y.Token != l.Token {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestHoldIsNotAskedBeforeItsEstimate(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead, Yield: YieldHold, EstimateS: 3600})
	waiter := Claim{Owner: "local:other", Band: Lead}
	if fx := r.keep(3599*time.Second, []uint64{l.Token}, waiter); has[FxYield](fx) {
		t.Fatal("a hold was interrupted before its estimate")
	}
}

func TestHoldIsAskedOnceItsEstimateHasPassed(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead, Yield: YieldHold, EstimateS: 3600})
	fx := r.keep(3600*time.Second, []uint64{l.Token}, Claim{Owner: "local:other", Band: Lead})
	if y, ok := find[FxYield](fx); !ok || y.Token != l.Token {
		t.Fatalf("yields = %#v", all[FxYield](fx))
	}
	// A hold with no estimate is held to max_hold, and no declaration is
	// longer than max_declared_hold.
	r = newRun(t, bandPolicy())
	l = r.grant(Claim{Owner: "local:lead", Band: Lead, Yield: YieldHold})
	if fx := r.keep(1800*time.Second, []uint64{l.Token}, Claim{Owner: "local:other", Band: Lead}); !has[FxYield](fx) {
		t.Fatal("a hold with no estimate outlived max_hold")
	}
	r = newRun(t, bandPolicy())
	l = r.grant(Claim{Owner: "local:lead", Band: Lead, Yield: YieldHold, EstimateS: 999999})
	if fx := r.keep(7200*time.Second, []uint64{l.Token}, Claim{Owner: "local:other", Band: Lead}); !has[FxYield](fx) {
		t.Fatal("a hold outlived max_declared_hold")
	}
}

func TestHoldDoesNotStopAHigherBand(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead, Yield: YieldHold, EstimateS: 3600})
	r.keep(100*time.Second, []uint64{l.Token})
	fx := r.claim(Claim{Owner: "local:phone", Band: Interactive})
	if y, ok := find[FxYield](fx); !ok || y.Token != l.Token {
		t.Fatalf("effects = %#v", fx)
	}
	if got := leaseOf(t, r.s, l.Token); got.Cooperative {
		t.Fatal("a preemption of a hold lease was marked cooperative")
	}
}

func TestInteractiveHoldersAreNeverAsked(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:phone", Holder: "first", Band: Interactive})
	waiter := Claim{Owner: "local:phone", Holder: "second", Band: Interactive}
	if fx := r.keep(3*time.Hour, []uint64{l.Token}, waiter); has[FxYield](fx) {
		t.Fatal("an interactive holder was asked to yield")
	}
}

func TestALowerBandWaiterDoesNotCount(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead})
	// An idle waiter never counts, however long it waits.
	if fx := r.keep(3*time.Hour, []uint64{l.Token}, Claim{Owner: "local:idle", Band: Idle}); has[FxYield](fx) {
		t.Fatal("an idle waiter made a lead yield")
	}
}

func TestTheRuleHoldsInScavengerAndIdle(t *testing.T) {
	for _, band := range []Band{Scavenger, Idle} {
		r := newRun(t, bandPolicy())
		l := r.grant(Claim{Owner: "local:holder", Band: band})
		waiter := Claim{Owner: "local:other", Band: band}
		if fx := r.keep(1799*time.Second, []uint64{l.Token}, waiter); has[FxYield](fx) {
			t.Errorf("%v: asked before max_hold", band)
		}
		if fx := r.keep(time.Second, []uint64{l.Token}, waiter); !has[FxYield](fx) {
			t.Errorf("%v: not asked at max_hold", band)
		}
	}
}

func TestOnlyAsManyHoldersAreAskedAsTheWaiterNeeds(t *testing.T) {
	r := newRun(t, bandPolicy())
	a := r.grant(Claim{Owner: "local:a", Band: Lead, VRAMMB: 5000})
	r.advance(time.Second)
	b := r.grant(Claim{Owner: "local:b", Band: Lead, VRAMMB: 5000})
	fx := r.keep(2*time.Hour, []uint64{a.Token, b.Token}, Claim{Owner: "local:c", Band: Lead, VRAMMB: 4000})
	ys := all[FxYield](fx)
	// The oldest lease is asked, and one is enough.
	if len(ys) != 1 || ys[0].Token != a.Token {
		t.Fatalf("yields = %#v", ys)
	}
}
