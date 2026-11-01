package allotment

import (
	"reflect"
	"testing"
	"time"
)

func TestClaimOnAFreeCardIsGranted(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:pando", Holder: "follower", Model: "gemma", VRAMMB: 6870, Band: Scavenger})
	if l.Owner != "local:pando" || l.Holder != "follower" || l.Model != "gemma" || l.VRAMMB != 6870 {
		t.Errorf("lease = %+v", l)
	}
	if l.Band != Scavenger || l.State != Held || l.Yield != YieldInterruptible {
		t.Errorf("band %v, state %q, yield %q", l.Band, l.State, l.Yield)
	}
	if l.Host != "box" || l.GPU != "0" {
		t.Errorf("card = %q %q", l.Host, l.GPU)
	}
	if !l.AcquiredAt.Equal(t0) || !l.ExpiresAt.Equal(t0.Add(60*time.Second)) {
		t.Errorf("acquired %v, expires %v", l.AcquiredAt, l.ExpiresAt)
	}
	if len(r.s.Leases) != 1 {
		t.Errorf("the state holds %d leases", len(r.s.Leases))
	}
}

func TestADeadlineIsKeptOnTheArbitersClock(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local", DueIn: 10 * time.Minute, EstimateS: 300})
	if !l.DueAt.Equal(t0.Add(10*time.Minute)) || l.EstimateS != 300 {
		t.Errorf("due %v, estimate %d", l.DueAt, l.EstimateS)
	}
}

func TestVRAMZeroReservesTheWholeCard(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a"})
	// Even the smallest second claim does not fit beside it.
	r.queue(Claim{Owner: "local:b", VRAMMB: 1})
}

func TestTwoClaimsThatFitAreBothGranted(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a", VRAMMB: 6000})
	r.grant(Claim{Owner: "local:b", VRAMMB: 4000})
	r.queue(Claim{Owner: "local:c", VRAMMB: 1})
}

func TestAClaimLargerThanTheCardIsRefused(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	fx := r.claim(Claim{Owner: "local", VRAMMB: cardMB + 1})
	if f, ok := find[FxRefuse](fx); !ok || f.Code != CodeBadClaim {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestClaimForAnUnknownCardIsRefused(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	fx := r.claim(Claim{Owner: "local", GPU: "7"})
	if f, ok := find[FxRefuse](fx); !ok || f.Code != CodeNoSuchCard {
		t.Fatalf("effects = %#v", fx)
	}
	// With two cards, a claim must name one.
	two := newRun(t, DefaultPolicy(), boxCard(), Card{Host: "box", GPU: "1", VRAMTotalMB: 6000})
	fx = two.claim(Claim{Owner: "local"})
	if f, ok := find[FxRefuse](fx); !ok || f.Code != CodeNoSuchCard {
		t.Fatalf("effects = %#v", fx)
	}
	two.grant(Claim{Owner: "local", GPU: "1"})
}

func TestTheSameOwnerHolderAndCardIsTheSameClaim(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	first := r.grant(Claim{Owner: "local:pando", Holder: "follower"})
	r.advance(20 * time.Second)
	again := r.grant(Claim{Owner: "local:pando", Holder: "follower"})
	if again.Token != first.Token {
		t.Fatalf("a repeated claim got token %d, the first was %d", again.Token, first.Token)
	}
	if !again.ExpiresAt.Equal(t0.Add(80 * time.Second)) {
		t.Errorf("the repeated claim did not extend the TTL: %v", again.ExpiresAt)
	}
	if !again.AcquiredAt.Equal(t0) {
		t.Errorf("the repeated claim moved acquired_at: %v", again.AcquiredAt)
	}
	if len(r.s.Leases) != 1 {
		t.Fatalf("the state holds %d leases", len(r.s.Leases))
	}
}

func TestTwoOwnersWithOneLabelAreTwoClaims(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	a := r.grant(Claim{Owner: "pane:w1:p1", Holder: "bench", VRAMMB: 4000})
	b := r.grant(Claim{Owner: "pane:w1:p2", Holder: "bench", VRAMMB: 4000})
	if a.Token == b.Token {
		t.Fatal("two owners with one label got one lease")
	}
}

func TestTokensRiseAndAreUnique(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	var last uint64
	for _, owner := range []Owner{"local:a", "local:b", "local:c"} {
		l := r.grant(Claim{Owner: owner, VRAMMB: 1000})
		if l.Token <= last {
			t.Fatalf("token %d after %d", l.Token, last)
		}
		last = l.Token
	}
}

func TestALoweredClaimCarriesItsNote(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	fx := r.claim(Claim{Owner: "pane:w1:p1", Band: Interactive})
	low := all[FxLower](fx)
	if len(low) != 1 || low[0].Note != "band lowered to lead" {
		t.Fatalf("notes = %#v", low)
	}
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Band != Lead {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestStepDoesNotChangeItsArgument(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a", VRAMMB: 6000})
	r.queue(Claim{Owner: "local:b", VRAMMB: 6000})
	before := r.s
	snap := cloneForTest(before)
	for _, e := range []Event{
		EvClaim{Claim: Claim{Owner: "local:c", VRAMMB: 1000}},
		EvRenew{Token: 1},
		EvRelease{Token: 1},
		EvTick{},
		EvObserve{GPU: "0", Loaded: []Loaded{{Model: "m", VRAMMB: 5}}, LoadedKnown: true},
		EvArbiterStart{},
	} {
		Step(before, e, t0.Add(time.Hour))
		if !reflect.DeepEqual(before, snap) {
			t.Fatalf("Step changed its argument on %T", e)
		}
	}
}

func TestAGrantEmitsPersistAndNotify(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	fx := r.claim(Claim{Owner: "local"})
	if !has[FxPersist](fx) || !has[FxNotify](fx) {
		t.Fatalf("effects = %#v", fx)
	}
	// A refusal changes nothing, so it persists nothing.
	fx = r.claim(Claim{Owner: "nobody"})
	if has[FxPersist](fx) || has[FxNotify](fx) {
		t.Fatalf("a refusal emitted %#v", fx)
	}
}

// cloneForTest copies a state with no shared slice, so a test can see a
// change Step made in place.
func cloneForTest(s State) State {
	c := s.clone()
	c.Cards = append([]Card(nil), s.Cards...)
	return c
}
