package allotment

import (
	"testing"
	"time"
)

// bandPolicy lets local:phone reach interactive, so a test can make a
// claim in each of the four bands.
func bandPolicy() Policy {
	return policyWith(map[string]OwnerRule{"local:phone": {Share: 1, Ceiling: Interactive, HasCeiling: true}})
}

// ownerFor is an owner that can claim in band b under bandPolicy.
func ownerFor(b Band, name string) Owner {
	if b == Interactive {
		return "local:phone"
	}
	return Owner("local:" + name)
}

// settled is a run with one holder of the whole card that is past its
// minimum run window.
func settled(t *testing.T, band Band) (*run, Lease) {
	t.Helper()
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: ownerFor(band, "holder"), Holder: "holder", Band: band, Model: "gemma"})
	r.advance(40 * time.Second)
	r.step(EvRenew{Token: l.Token})
	return r, l
}

func leaseOf(t *testing.T, s State, token uint64) Lease {
	t.Helper()
	for _, l := range s.Leases {
		if l.Token == token {
			return l
		}
	}
	t.Fatalf("no lease %d in %+v", token, s.Leases)
	return Lease{}
}

func TestAClaimThatFitsPreemptsNobody(t *testing.T) {
	r := newRun(t, bandPolicy())
	r.grant(Claim{Owner: "local:scav", Band: Scavenger, VRAMMB: 4000})
	r.advance(40 * time.Second)
	fx := r.claim(Claim{Owner: "local:phone", Band: Interactive, VRAMMB: 4000})
	if !has[FxGrant](fx) || has[FxYield](fx) {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestLeadPreemptsScavengerWhenBlocked(t *testing.T) {
	r, victim := settled(t, Scavenger)
	fx := r.claim(Claim{Owner: "local:lead", Band: Lead, Model: "granite"})
	y, ok := find[FxYield](fx)
	if !ok || y.Token != victim.Token || !y.By.Equal(r.now.Add(30*time.Second)) {
		t.Fatalf("effects = %#v", fx)
	}
	if !has[FxQueue](fx) || has[FxGrant](fx) {
		t.Fatalf("the preemptor must wait for the victim: %#v", fx)
	}
	got := leaseOf(t, r.s, victim.Token)
	if got.State != Yielding || !got.YieldBy.Equal(y.By) || got.Cooperative {
		t.Fatalf("victim = %+v", got)
	}
}

func TestScavengerPreemptsOnlyIdle(t *testing.T) {
	for _, c := range []struct {
		holder Band
		yields bool
	}{{Idle, true}, {Scavenger, false}, {Lead, false}, {Interactive, false}} {
		r, _ := settled(t, c.holder)
		fx := r.claim(Claim{Owner: "local:claimer", Band: Scavenger})
		if got := has[FxYield](fx); got != c.yields {
			t.Errorf("a scavenger claim against a %v holder: yield = %v, want %v", c.holder, got, c.yields)
		}
	}
}

// I5: idle is idle.
func TestIdlePreemptsNobody(t *testing.T) {
	for _, holder := range []Band{Idle, Scavenger, Lead, Interactive} {
		r, _ := settled(t, holder)
		if fx := r.claim(Claim{Owner: "local:claimer", Band: Idle}); has[FxYield](fx) {
			t.Errorf("an idle claim made a %v holder yield", holder)
		}
	}
}

// I4: no preemption inside a band, in any of the four.
func TestNoPreemptionInsideABand(t *testing.T) {
	for _, band := range []Band{Idle, Scavenger, Lead, Interactive} {
		r, _ := settled(t, band)
		claimer := Owner("local:claimer")
		if band == Interactive {
			claimer = "local:phone"
		}
		fx := r.claim(Claim{Owner: claimer, Holder: "second", Band: band})
		if has[FxYield](fx) {
			t.Errorf("a %v claim made a %v holder yield", band, band)
		}
		// Nor much later, short of the hold rule's first limit.
		r.advance(20 * time.Second)
		if fx := r.step(EvTick{}); has[FxYield](fx) {
			t.Errorf("a %v waiter made a %v holder yield on a tick", band, band)
		}
	}
}

func TestVictimsAreLowestBandFirst(t *testing.T) {
	r := newRun(t, bandPolicy())
	scav := r.grant(Claim{Owner: "local:scav", Band: Scavenger, VRAMMB: 5000})
	idle := r.grant(Claim{Owner: "local:idle", Band: Idle, VRAMMB: 5000})
	r.advance(40 * time.Second)
	fx := r.claim(Claim{Owner: "local:lead", Band: Lead, VRAMMB: 5000})
	ys := all[FxYield](fx)
	if len(ys) != 1 || ys[0].Token != idle.Token {
		t.Fatalf("yields = %#v, want only the idle lease %d (scavenger is %d)", ys, idle.Token, scav.Token)
	}
}

func TestTheSmallestVictimSetIsChosen(t *testing.T) {
	for _, order := range [][2]int{{2000, 6000}, {6000, 2000}} {
		r := newRun(t, bandPolicy())
		tokens := map[int]uint64{}
		for i, mb := range order {
			tokens[mb] = r.grant(Claim{Owner: Owner("local:idle"), Holder: string(rune('a' + i)), Band: Idle, VRAMMB: mb}).Token
		}
		r.advance(time.Second)
		// 2000 MiB are free. The claim needs 8000, so 6000 more: the large
		// lease alone is enough, and the small one must be spared.
		fx := r.claim(Claim{Owner: "local:lead", Band: Lead, VRAMMB: 8000})
		ys := all[FxYield](fx)
		if len(ys) != 1 || ys[0].Token != tokens[6000] {
			t.Fatalf("grant order %v: yields = %#v, want only lease %d", order, ys, tokens[6000])
		}
	}
}

func TestNoYieldWhenEvictingWouldNotHelp(t *testing.T) {
	r := newRun(t, bandPolicy())
	r.grant(Claim{Owner: "local:lead", Band: Lead, VRAMMB: 6000})
	r.grant(Claim{Owner: "local:idle", Band: Idle, VRAMMB: 2000})
	r.advance(time.Second)
	// Evicting the idle lease frees 4000 in all; the claim needs 8000.
	fx := r.claim(Claim{Owner: "local:lead2", Band: Lead, VRAMMB: 8000})
	if has[FxYield](fx) {
		t.Fatalf("a victim was asked to yield for nothing: %#v", fx)
	}
}

func TestAVictimGetsYieldByFromItsOwnGrace(t *testing.T) {
	for band, grace := range map[Band]time.Duration{
		Lead: 60 * time.Second, Scavenger: 30 * time.Second, Idle: 30 * time.Second,
	} {
		r, victim := settled(t, band)
		fx := r.claim(Claim{Owner: "local:phone", Band: Interactive})
		y, ok := find[FxYield](fx)
		if !ok || y.Token != victim.Token || !y.By.Equal(r.now.Add(grace)) {
			t.Errorf("%v victim: effects = %#v", band, fx)
		}
	}
}

func TestThePreemptorHoldsAReservation(t *testing.T) {
	r, _ := settled(t, Scavenger)
	q := r.queue(Claim{Owner: "local:lead", Band: Lead})
	if !q.Entry.Reserved {
		t.Fatalf("entry = %+v", q.Entry)
	}
	// A waiter that caused no yield holds none.
	s, _ := settled(t, Lead)
	if q := s.queue(Claim{Owner: "local:lead2", Band: Lead}); q.Entry.Reserved {
		t.Fatalf("a plain waiter holds a reservation: %+v", q.Entry)
	}
}

// I6: capacity a claim caused to be freed goes to it, or to a claim
// ahead of it, never to one behind.
func TestFreedCapacityNeverGoesToAClaimBehindTheReserver(t *testing.T) {
	r := newRun(t, bandPolicy())
	victim := r.grant(Claim{Owner: "local:scav", Band: Scavenger, VRAMMB: 6000})
	r.advance(40 * time.Second)
	r.step(EvRenew{Token: victim.Token})
	r.queue(Claim{Owner: "local:big", Band: Lead, VRAMMB: 8000})
	r.advance(time.Second)
	// 4000 MiB are free already, and this later claim needs 2000.
	r.queue(Claim{Owner: "local:small", Band: Lead, VRAMMB: 2000})
	fx := r.step(EvRelease{Token: victim.Token})
	grants := all[FxGrant](fx)
	if len(grants) != 2 || grants[0].Lease.Owner != "local:big" || grants[1].Lease.Owner != "local:small" {
		t.Fatalf("grants = %#v", grants)
	}
}

func TestLeadCannotTakeAScavengerInsideMinRun(t *testing.T) {
	r := newRun(t, bandPolicy())
	victim := r.grant(Claim{Owner: "local:scav", Band: Scavenger})
	r.advance(10 * time.Second)
	if fx := r.claim(Claim{Owner: "local:lead", Band: Lead}); has[FxYield](fx) {
		t.Fatalf("a lead took a scavenger 10 s after its grant: %#v", fx)
	}
	r.advance(19 * time.Second)
	if fx := r.step(EvRenew{Token: victim.Token}); has[FxYield](fx) {
		t.Fatalf("a lead took a scavenger 29 s after its grant: %#v", fx)
	}
	r.advance(time.Second)
	fx := r.step(EvRenew{Token: victim.Token})
	if y, ok := find[FxYield](fx); !ok || y.Token != victim.Token {
		t.Fatalf("at the end of the window: effects = %#v", fx)
	}
	// The renew that brought the news carries it.
	if got, ok := find[FxRenewed](fx); !ok || got.Lease.State != Yielding {
		t.Fatalf("the renew did not carry the yield: %#v", fx)
	}
}

func TestInteractiveIgnoresMinRun(t *testing.T) {
	r := newRun(t, bandPolicy())
	victim := r.grant(Claim{Owner: "local:scav", Band: Scavenger})
	r.advance(time.Second)
	fx := r.claim(Claim{Owner: "local:phone", Band: Interactive})
	if y, ok := find[FxYield](fx); !ok || y.Token != victim.Token {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestIdleHasNoMinRun(t *testing.T) {
	r := newRun(t, bandPolicy())
	victim := r.grant(Claim{Owner: "local:idle", Band: Idle})
	r.advance(time.Second)
	fx := r.claim(Claim{Owner: "local:lead", Band: Lead})
	if y, ok := find[FxYield](fx); !ok || y.Token != victim.Token {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestAYieldingLeaseIsRevokedAtYieldBy(t *testing.T) {
	r, victim := settled(t, Scavenger)
	r.queue(Claim{Owner: "local:lead", Band: Lead})
	r.advance(29 * time.Second)
	if fx := r.claim(Claim{Owner: "local:lead", Band: Lead}); has[FxRevoke](fx) || has[FxGrant](fx) {
		t.Fatalf("before the grace ended: %#v", fx)
	}
	r.advance(time.Second)
	fx := r.claim(Claim{Owner: "local:lead", Band: Lead})
	if rv, ok := find[FxRevoke](fx); !ok || rv.Token != victim.Token {
		t.Fatalf("effects = %#v", fx)
	}
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:lead" {
		t.Fatalf("the waiter was not granted: %#v", fx)
	}
	// The holder that ignored the yield learns it at its next renew.
	if fx := r.step(EvRenew{Token: victim.Token}); !has[FxLeaseLost](fx) {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestRenewOfAYieldingLeaseCarriesYieldBy(t *testing.T) {
	r, victim := settled(t, Scavenger)
	q := r.claim(Claim{Owner: "local:lead", Band: Lead})
	y, _ := find[FxYield](q)
	r.advance(5 * time.Second)
	fx := r.step(EvRenew{Token: victim.Token})
	got, ok := find[FxRenewed](fx)
	if !ok || got.Lease.State != Yielding || !got.Lease.YieldBy.Equal(y.By) {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestAVictimIsNotAskedTwice(t *testing.T) {
	r, victim := settled(t, Scavenger)
	r.queue(Claim{Owner: "local:lead", Band: Lead})
	r.advance(5 * time.Second)
	if fx := r.step(EvRenew{Token: victim.Token}); has[FxYield](fx) {
		t.Fatalf("a yielding lease was asked again: %#v", fx)
	}
	if got := leaseOf(t, r.s, victim.Token); !got.YieldBy.Equal(r.now.Add(25 * time.Second)) {
		t.Fatalf("yield_by moved: %v", got.YieldBy)
	}
}

func TestAVictimThatReleasesHandsTheCardOver(t *testing.T) {
	r, victim := settled(t, Scavenger)
	r.queue(Claim{Owner: "local:lead", Band: Lead, Model: "granite"})
	r.advance(2 * time.Second)
	fx := r.step(EvRelease{Token: victim.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:lead" {
		t.Fatalf("effects = %#v", fx)
	}
	if u, ok := find[FxUnload](fx); !ok || u.Model != "gemma" {
		t.Fatalf("the victim was not told to unload: %#v", fx)
	}
}
