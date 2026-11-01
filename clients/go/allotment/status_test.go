package allotment

import (
	"reflect"
	"testing"
	"time"
)

func cardOf(t *testing.T, st Status) CardStatus {
	t.Helper()
	if len(st.Cards) != 1 {
		t.Fatalf("status has %d cards", len(st.Cards))
	}
	return st.Cards[0]
}

func TestStatusListsCardsLeasesAndQueueInOrder(t *testing.T) {
	r := newRun(t, bandPolicy())
	r.grant(Claim{Owner: "local:lead", Holder: "bench", Band: Lead, Model: "granite", VRAMMB: 7000})
	r.queue(Claim{Owner: "local:garden", Holder: "distill", Band: Idle, VRAMMB: 5000})
	r.advance(30 * time.Second)
	r.queue(Claim{Owner: "local:pando", Holder: "follower", Band: Scavenger, VRAMMB: 6870})
	r.step(observe("granite"))
	st := r.s.Status(r.now)
	c := cardOf(t, st)
	if c.Host != "box" || c.GPU != "0" || c.VRAMTotalMB != cardMB || c.VRAMFreeMB != 3000 {
		t.Errorf("card = %+v", c)
	}
	if len(c.Leases) != 1 || c.Leases[0].HeldS != 30 || c.Leases[0].RemainingS != 30 {
		t.Errorf("leases = %+v", c.Leases)
	}
	// The queue is in the order of service, not of arrival.
	if len(c.Queue) != 2 || c.Queue[0].Holder != "follower" || c.Queue[1].Holder != "distill" {
		t.Fatalf("queue = %+v", c.Queue)
	}
	if c.Queue[0].Position != 1 || c.Queue[1].Position != 2 || c.Queue[1].WaitS != 30 || c.Queue[0].WaitS != 0 {
		t.Errorf("queue = %+v", c.Queue)
	}
	if c.Queue[0].Bucket != 4 {
		t.Errorf("bucket = %d, want 4", c.Queue[0].Bucket)
	}
	if !st.Now.Equal(r.now) {
		t.Errorf("now = %v", st.Now)
	}
}

func TestStatusShowsOwnerAndHolder(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "pane:w1:p12", Holder: "bench-x"})
	r.queue(Claim{Owner: "local:pando", Holder: "follower", Band: Scavenger})
	c := cardOf(t, r.s.Status(r.now))
	if c.Leases[0].Owner != "pane:w1:p12" || c.Leases[0].Holder != "bench-x" {
		t.Errorf("lease = %+v", c.Leases[0])
	}
	if c.Queue[0].Owner != "local:pando" || c.Queue[0].Holder != "follower" {
		t.Errorf("waiter = %+v", c.Queue[0])
	}
}

func TestStatusShowsWhatIsLoadedAndWhatHasNoLease(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a", Model: "gemma", VRAMMB: 5000})
	c := cardOf(t, r.s.Status(r.now))
	if c.ResidentSource != SourceReported || len(c.Loaded) != 1 || len(c.Unleased) != 0 {
		t.Fatalf("card = %+v", c)
	}
	r.step(observe("gemma", "stray"))
	c = cardOf(t, r.s.Status(r.now))
	if c.ResidentSource != SourceObserved || len(c.Loaded) != 2 {
		t.Fatalf("card = %+v", c)
	}
	if want := []Loaded{{Model: "stray", VRAMMB: 5000}}; !reflect.DeepEqual(c.Unleased, want) {
		t.Fatalf("unleased = %+v", c.Unleased)
	}
}

func nextOf(t *testing.T, r *run) (int, string, bool) {
	t.Helper()
	c := cardOf(t, r.s.Status(r.now))
	if c.NextReleaseS == nil {
		return 0, "", false
	}
	return *c.NextReleaseS, c.NextReleaseWhy, true
}

func TestNextReleaseIsNotKnownOtherwise(t *testing.T) {
	r := newRun(t, bandPolicy())
	if _, _, ok := nextOf(t, r); ok {
		t.Fatal("an empty card has a next release")
	}
	r.grant(Claim{Owner: "local:lead", Band: Lead})
	if _, _, ok := nextOf(t, r); ok {
		t.Fatal("a holder with no waiter and no estimate has a next release")
	}
}

func TestNextReleaseIsTheEarliestYieldBy(t *testing.T) {
	r, _ := settled(t, Scavenger)
	r.queue(Claim{Owner: "local:lead", Band: Lead})
	r.advance(10 * time.Second)
	s, why, ok := nextOf(t, r)
	if !ok || s != 20 || why != WhyYield {
		t.Fatalf("next release = %d s (%q), known %v; want 20 s, yield", s, why, ok)
	}
}

func TestNextReleaseUsesADeclaredEstimate(t *testing.T) {
	r := newRun(t, bandPolicy())
	r.grant(Claim{Owner: "local:lead", Band: Lead, EstimateS: 2400})
	r.advance(21 * time.Minute)
	s, why, ok := nextOf(t, r)
	if !ok || s != 19*60 || why != WhyDeclared {
		t.Fatalf("next release = %d s (%q), known %v; want 1140 s, declared", s, why, ok)
	}
	// An estimate that has passed says nothing more.
	r.advance(time.Hour)
	if _, _, ok := nextOf(t, r); ok {
		t.Fatal("a passed estimate still gives a next release")
	}
}

func TestNextReleaseUsesMaxHoldOnlyWithAWaiter(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Band: Lead})
	r.keep(10*time.Minute, []uint64{l.Token})
	if _, _, ok := nextOf(t, r); ok {
		t.Fatal("max_hold counted with no waiter")
	}
	r.queue(Claim{Owner: "local:idle", Band: Idle})
	if _, _, ok := nextOf(t, r); ok {
		t.Fatal("max_hold counted for a waiter of a lower band")
	}
	r.queue(Claim{Owner: "local:other", Band: Lead})
	s, why, ok := nextOf(t, r)
	if !ok || s != 20*60 || why != WhyMaxHold {
		t.Fatalf("next release = %d s (%q), known %v; want 1200 s, max_hold", s, why, ok)
	}
}

func TestAdCarriesFreeVRAMFreeRAMResidentSourceAndTheGuardKeys(t *testing.T) {
	p := bandPolicy()
	p.RemoteCeiling = Lead
	card := boxCard()
	card.Models = []string{"gemma", "granite"}
	r := newRun(t, p, card)
	r.grant(Claim{Owner: "local:lead", Model: "gemma", VRAMMB: 6870})
	r.queue(Claim{Owner: "local:other", VRAMMB: 6000})
	ads := r.s.Ads(r.now, true)
	if len(ads) != 1 {
		t.Fatalf("%d ads", len(ads))
	}
	a := ads[0]
	if a.Host != "box" || a.GPU != "0" || a.Endpoint != card.Endpoint || a.Backend != "ollama" {
		t.Errorf("ad = %+v", a)
	}
	if a.VRAMTotalMB != cardMB || a.VRAMFreeMB != 3130 || a.QueueDepth != 1 {
		t.Errorf("ad = %+v", a)
	}
	if a.RAMFreeMB != RAMNotKnown {
		t.Errorf("free RAM before any observation = %d, want the not-known mark", a.RAMFreeMB)
	}
	if !reflect.DeepEqual(a.Resident, []string{"gemma"}) || a.ResidentSource != SourceReported {
		t.Errorf("resident = %v from %q", a.Resident, a.ResidentSource)
	}
	if !reflect.DeepEqual(a.Models, card.Models) || !a.OwnerAtKeyboard || !a.Offered || a.RemoteCeiling != Lead {
		t.Errorf("ad = %+v", a)
	}
	r.step(observe("gemma"))
	a = r.s.Ads(r.now, false)[0]
	if a.RAMFreeMB != 20000 || a.ResidentSource != SourceObserved || a.OwnerAtKeyboard {
		t.Errorf("ad after an observation = %+v", a)
	}
}

func TestAdEpochMatchesTheLedger(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.step(EvArbiterStart{})
	r.step(EvArbiterStart{})
	if a := r.s.Ads(r.now, false)[0]; a.Epoch != 2 {
		t.Fatalf("ad epoch = %d, want 2", a.Epoch)
	}
	if st := r.s.Status(r.now); st.Epoch != 2 {
		t.Fatalf("status epoch = %d, want 2", st.Epoch)
	}
}
