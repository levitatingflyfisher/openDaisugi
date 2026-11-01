package allotment

import (
	"testing"
	"time"
)

func TestABlockedClaimIsQueuedWithItsPosition(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:holder", Band: Lead})
	if q := r.queue(Claim{Owner: "local:b", Band: Lead}); q.Position != 1 {
		t.Fatalf("the first waiter is at %d", q.Position)
	}
	if q := r.queue(Claim{Owner: "local:c", Band: Idle}); q.Position != 2 {
		t.Fatalf("the idle waiter is at %d", q.Position)
	}
	// A lead that comes later goes ahead of the idle claim.
	if q := r.queue(Claim{Owner: "local:d", Band: Lead}); q.Position != 2 {
		t.Fatalf("the later lead is at %d, want 2", q.Position)
	}
	// The idle waiter repeats its claim and learns its new place.
	if q := r.queue(Claim{Owner: "local:c", Band: Idle}); q.Position != 3 {
		t.Fatalf("the idle waiter is now at %d, want 3", q.Position)
	}
}

func TestTheQueueIsServedInOrderNotInArrivalOrder(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	holder := r.grant(Claim{Owner: "local:holder", Band: Lead})
	r.queue(Claim{Owner: "local:first", Band: Idle})
	r.advance(time.Second)
	r.queue(Claim{Owner: "local:second", Band: Lead})
	fx := r.step(EvRelease{Token: holder.Token})
	grants := all[FxGrant](fx)
	if len(grants) != 1 || grants[0].Lease.Owner != "local:second" {
		t.Fatalf("grants = %#v", grants)
	}
}

// The queue is served strictly in order: free capacity never goes to a
// claim behind a blocked one.
func TestASmallClaimNeverSlipsPastABlockedOne(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:holder", Band: Lead, VRAMMB: 6000})
	r.queue(Claim{Owner: "local:big", Band: Lead, VRAMMB: 8000})
	r.advance(time.Second)
	// 4000 MiB are free and this claim needs 2000, but it is behind.
	r.queue(Claim{Owner: "local:small", Band: Lead, VRAMMB: 2000})
	r.queue(Claim{Owner: "local:tiny", Band: Idle, VRAMMB: 1})
	if len(r.s.Leases) != 1 {
		t.Fatalf("a claim slipped past a blocked one: %+v", r.s.Leases)
	}
}

func TestAClaimAheadOfABlockedOneIsGrantedWhenItFits(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:holder", Band: Lead, VRAMMB: 6000})
	r.queue(Claim{Owner: "local:big", Band: Idle, VRAMMB: 8000})
	r.advance(time.Second)
	// A lead is ahead of the blocked idle claim, and it fits.
	r.grant(Claim{Owner: "local:small", Band: Lead, VRAMMB: 2000})
}

func TestAReleaseGrantsEveryClaimAtTheHeadThatFits(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	holder := r.grant(Claim{Owner: "local:holder", Band: Lead})
	r.queue(Claim{Owner: "local:a", Band: Lead, VRAMMB: 4000})
	r.queue(Claim{Owner: "local:b", Band: Lead, VRAMMB: 4000})
	r.queue(Claim{Owner: "local:c", Band: Lead, VRAMMB: 4000})
	fx := r.step(EvRelease{Token: holder.Token})
	if got := len(all[FxGrant](fx)); got != 2 {
		t.Fatalf("%d grants, want 2", got)
	}
	if len(r.s.Queue) != 1 || r.s.Queue[0].Owner != "local:c" {
		t.Fatalf("queue = %+v", r.s.Queue)
	}
}
