package allotment

import (
	"testing"
	"time"
)

var scavWaiter = Claim{Owner: "local:pando", Holder: "follower", Band: Scavenger, Model: "gemma"}

func TestAScavengerIsFlooredAfterScavengerFloor(t *testing.T) {
	r := newRun(t, bandPolicy())
	holder := r.grant(Claim{Owner: "local:phone", Band: Interactive})
	r.queue(scavWaiter)
	r.keep(7199*time.Second, []uint64{holder.Token}, scavWaiter)
	if r.s.floored(r.s.Queue[0], r.now) {
		t.Fatal("floored one second early")
	}
	r.keep(time.Second, []uint64{holder.Token}, scavWaiter)
	if !r.s.floored(r.s.Queue[0], r.now) {
		t.Fatal("not floored after scavenger_floor")
	}
}

func TestBeforeTheFloorALeadGoesFirst(t *testing.T) {
	r := newRun(t, bandPolicy())
	holder := r.grant(Claim{Owner: "local:phone", Band: Interactive})
	r.queue(scavWaiter)
	lead := Claim{Owner: "local:lead", Band: Lead}
	r.keep(time.Hour, []uint64{holder.Token}, scavWaiter, lead)
	fx := r.step(EvRelease{Token: holder.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:lead" {
		t.Fatalf("effects = %#v", fx)
	}
}

// L3: a scavenger that has waited scavenger_floor is served at the next
// vacancy ahead of the leads, for one window.
func TestAFlooredScavengerTakesTheVacancyAheadOfLeads(t *testing.T) {
	r := newRun(t, bandPolicy())
	holder := r.grant(Claim{Owner: "local:phone", Band: Interactive})
	r.queue(scavWaiter)
	lead := Claim{Owner: "local:lead", Band: Lead}
	r.keep(2*time.Hour, []uint64{holder.Token}, scavWaiter, lead)
	fx := r.step(EvRelease{Token: holder.Token})
	g, ok := find[FxGrant](fx)
	if !ok || g.Lease.Owner != "local:pando" {
		t.Fatalf("effects = %#v", fx)
	}
	if !g.Lease.FloorUntil.Equal(r.now.Add(10 * time.Minute)) {
		t.Fatalf("floor_until = %v, want the grant plus the window", g.Lease.FloorUntil)
	}
	// It does not go ahead of a person.
	p := newRun(t, bandPolicy())
	holder = p.grant(Claim{Owner: "local:phone", Holder: "first", Band: Interactive})
	p.queue(scavWaiter)
	second := Claim{Owner: "local:phone", Holder: "second", Band: Interactive}
	p.keep(2*time.Hour, []uint64{holder.Token}, scavWaiter, second)
	fx = p.step(EvRelease{Token: holder.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Band != Interactive {
		t.Fatalf("a floored scavenger went ahead of an interactive claim: %#v", fx)
	}
}

// L3, the other half: the floor evicts nothing. A lead inside its
// declared hold is not asked.
func TestAFlooredScavengerCausesNoYield(t *testing.T) {
	r := newRun(t, bandPolicy())
	first := r.grant(Claim{Owner: "local:phone", Band: Interactive})
	r.queue(scavWaiter)
	r.keep(time.Hour, []uint64{first.Token}, scavWaiter)
	// A lead takes over and declares a two-hour hold.
	lead := Claim{Owner: "local:lead", Band: Lead, Yield: YieldHold, EstimateS: 7200}
	r.queue(lead)
	fx := r.step(EvRelease{Token: first.Token})
	g, ok := find[FxGrant](fx)
	if !ok || g.Lease.Owner != "local:lead" {
		t.Fatalf("effects = %#v", fx)
	}
	// The scavenger is floored an hour later. The lead still has an hour
	// of its hold, and is left alone for all of it.
	if fx := r.keep(7199*time.Second, []uint64{g.Lease.Token}, scavWaiter); has[FxYield](fx) {
		t.Fatalf("a floored scavenger made a lead inside its hold yield: %#v", all[FxYield](fx))
	}
}

// Without this, one interruptible lead with no other lead waiting holds
// for ever, and the next vacancy never comes.
func TestAFlooredScavengerCountsAsAWaiterForALead(t *testing.T) {
	r := newRun(t, bandPolicy())
	lead := r.grant(Claim{Owner: "local:lead", Band: Lead})
	r.queue(scavWaiter)
	if fx := r.keep(7199*time.Second, []uint64{lead.Token}, scavWaiter); has[FxYield](fx) {
		t.Fatal("a scavenger that is not floored made a lead yield")
	}
	fx := r.keep(time.Second, []uint64{lead.Token}, scavWaiter)
	y, ok := find[FxYield](fx)
	if !ok || y.Token != lead.Token {
		t.Fatalf("yields = %#v", all[FxYield](fx))
	}
	if got := leaseOf(t, r.s, lead.Token); !got.Cooperative {
		t.Fatal("the lead's yield to a floored scavenger must be cooperative")
	}
}

// floorGranted is a run in which a floored scavenger has just been
// granted the card.
func floorGranted(t *testing.T) (*run, Lease) {
	t.Helper()
	r := newRun(t, bandPolicy())
	holder := r.grant(Claim{Owner: "local:phone", Band: Interactive})
	r.queue(scavWaiter)
	r.keep(2*time.Hour, []uint64{holder.Token}, scavWaiter)
	fx := r.step(EvRelease{Token: holder.Token})
	g, ok := find[FxGrant](fx)
	if !ok || g.Lease.FloorUntil.IsZero() {
		t.Fatalf("no floor grant: %#v", fx)
	}
	return r, g.Lease
}

func TestInTheWindowALeadCannotPreemptIt(t *testing.T) {
	r, scav := floorGranted(t)
	lead := Claim{Owner: "local:lead", Band: Lead}
	// Well past min_run, and one second short of the window's end.
	if fx := r.keep(599*time.Second, []uint64{scav.Token}, lead); has[FxYield](fx) {
		t.Fatalf("a lead preempted a scavenger inside its floor window: %#v", all[FxYield](fx))
	}
}

func TestInTheWindowInteractiveCan(t *testing.T) {
	r, scav := floorGranted(t)
	r.keep(100*time.Second, []uint64{scav.Token})
	fx := r.claim(Claim{Owner: "local:phone", Band: Interactive})
	if y, ok := find[FxYield](fx); !ok || y.Token != scav.Token {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestAfterTheWindowItIsAnOrdinaryScavenger(t *testing.T) {
	r, scav := floorGranted(t)
	lead := Claim{Owner: "local:lead", Band: Lead}
	r.keep(599*time.Second, []uint64{scav.Token}, lead)
	fx := r.keep(time.Second, []uint64{scav.Token}, lead)
	y, ok := find[FxYield](fx)
	if !ok || y.Token != scav.Token {
		t.Fatalf("yields = %#v", all[FxYield](fx))
	}
	if got := leaseOf(t, r.s, scav.Token); got.Cooperative {
		t.Fatal("after the window a lead preempts; the yield is not cooperative")
	}
}

// I5: idle never takes the floor.
func TestIdleIsNeverFloored(t *testing.T) {
	r := newRun(t, bandPolicy())
	holder := r.grant(Claim{Owner: "local:phone", Band: Interactive})
	idle := Claim{Owner: "local:garden", Band: Idle}
	r.queue(idle)
	lead := Claim{Owner: "local:lead", Band: Lead}
	fx := r.keep(5*time.Hour, []uint64{holder.Token}, idle, lead)
	if has[FxYield](fx) {
		t.Fatal("an idle waiter caused a yield")
	}
	if r.s.floored(r.s.Queue[0], r.now) || r.s.floored(r.s.Queue[1], r.now) {
		t.Fatal("an idle or a lead claim was floored")
	}
	fx = r.step(EvRelease{Token: holder.Token})
	g, ok := find[FxGrant](fx)
	if !ok || g.Lease.Owner != "local:lead" || !g.Lease.FloorUntil.IsZero() {
		t.Fatalf("effects = %#v", fx)
	}
}
