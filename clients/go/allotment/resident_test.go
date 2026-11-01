package allotment

import (
	"reflect"
	"testing"
	"time"
)

func observe(models ...string) EvObserve {
	ev := EvObserve{GPU: "0", LoadedKnown: true, RAMFreeMB: 20000, RAMKnown: true}
	for _, m := range models {
		ev.Loaded = append(ev.Loaded, Loaded{Model: m, VRAMMB: 5000})
	}
	return ev
}

func TestObserveSetsTheResidentRecordAsObserved(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.step(observe("granite", "gemma"))
	loaded, source := r.s.resident("0")
	want := []Loaded{{Model: "gemma", VRAMMB: 5000}, {Model: "granite", VRAMMB: 5000}}
	if source != SourceObserved || !reflect.DeepEqual(loaded, want) {
		t.Fatalf("resident = %+v from %q", loaded, source)
	}
	if !r.s.RAMKnown || r.s.RAMFreeMB != 20000 {
		t.Fatalf("free RAM = %d, known %v", r.s.RAMFreeMB, r.s.RAMKnown)
	}
}

func TestWithNoObservationTheRecordIsWhatHoldersReported(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a", Model: "gemma", VRAMMB: 6870})
	loaded, source := r.s.resident("0")
	want := []Loaded{{Model: "gemma", VRAMMB: 6870}}
	if source != SourceReported || !reflect.DeepEqual(loaded, want) {
		t.Fatalf("resident = %+v from %q", loaded, source)
	}
	// The model stays loaded after the release, so the record stays.
	r.step(EvRelease{Token: l.Token})
	if loaded, _ := r.s.resident("0"); !reflect.DeepEqual(loaded, want) {
		t.Fatalf("resident after the release = %+v", loaded)
	}
	// A backend that stops answering falls back to the reports.
	r.step(observe("granite"))
	r.step(EvObserve{GPU: "0", LoadedKnown: false})
	if loaded, source := r.s.resident("0"); source != SourceReported || !reflect.DeepEqual(loaded, want) {
		t.Fatalf("resident with a silent backend = %+v from %q", loaded, source)
	}
}

func TestAnObservedModelWithNoLeaseIsListedAsUnleased(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a", Model: "gemma", VRAMMB: 5000})
	r.step(observe("gemma", "stray"))
	got := r.s.unleased("0")
	if want := []Loaded{{Model: "stray", VRAMMB: 5000}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unleased = %+v", got)
	}
}

func TestAChangeOfWhatIsLoadedNotifiesAndWritesNothing(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	fx := r.step(observe("gemma"))
	if !has[FxNotify](fx) || has[FxPersist](fx) {
		t.Fatalf("a first observation emitted %#v", fx)
	}
	if fx := r.step(observe("gemma")); len(fx) != 0 {
		t.Fatalf("the same observation again emitted %#v", fx)
	}
}

func TestRenewWithLoadSSetsTheSwitchCostOfThatModel(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a", Model: "gemma"})
	r.step(EvRenew{Token: l.Token, LoadS: 93})
	if got := r.s.switchCost("gemma"); got != 93*time.Second {
		t.Fatalf("switch cost = %v, want 93s", got)
	}
	// A wild figure is held to the range a load can take.
	r.step(EvRenew{Token: l.Token, LoadS: 100000})
	if got := r.s.switchCost("gemma"); got != maxSwitchCost {
		t.Fatalf("switch cost = %v, want the cap %v", got, maxSwitchCost)
	}
	// A renew with no figure leaves it.
	r.step(EvRenew{Token: l.Token})
	if got := r.s.switchCost("gemma"); got != maxSwitchCost {
		t.Fatalf("a renew with no load time changed the switch cost to %v", got)
	}
}

func TestTheSwitchCostDefaultsToThePolicy(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	if got := r.s.switchCost("never-seen"); got != 60*time.Second {
		t.Fatalf("switch cost = %v, want 60s", got)
	}
}

// loadedGemma is a card held by a gemma lease, seen by the backend.
func loadedGemma(t *testing.T) (*run, Lease) {
	r := newRun(t, DefaultPolicy())
	holder := r.grant(Claim{Owner: "local:holder", Model: "gemma"})
	r.step(observe("gemma"))
	return r, holder
}

// Hole H3 of the board's review, the tie-break: on this box a swap
// costs up to 164 s, so a waiter for the loaded model goes first.
func TestAWaiterForTheLoadedModelGoesFirstInOneBucket(t *testing.T) {
	r, holder := loadedGemma(t)
	r.queue(Claim{Owner: "local:other", Model: "granite"})
	r.advance(10 * time.Second)
	r.queue(Claim{Owner: "local:same", Model: "gemma"})
	r.advance(10 * time.Second)
	fx := r.step(EvRelease{Token: holder.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:same" {
		t.Fatalf("effects = %#v", fx)
	}
	if has[FxUnload](fx) {
		t.Fatal("the release unloaded the model the next holder wants")
	}
}

// Hole H3, the hysteresis: the waiter for another model is passed only
// during the first switch-cost seconds of its wait.
func TestAWaiterForAnotherModelIsPassedOnlyUntilItsSwitchCost(t *testing.T) {
	r, holder := loadedGemma(t)
	r.queue(Claim{Owner: "local:other", Model: "granite"})
	r.advance(10 * time.Second)
	r.queue(Claim{Owner: "local:same", Model: "gemma"})
	// 70 s after the granite waiter came: more than its switch cost of 60.
	r.advance(30 * time.Second)
	r.step(EvRenew{Token: holder.Token})
	r.queue(Claim{Owner: "local:other", Model: "granite"})
	r.queue(Claim{Owner: "local:same", Model: "gemma"})
	r.advance(30 * time.Second)
	fx := r.step(EvRelease{Token: holder.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:other" {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestAMeasuredSwitchCostSetsHowLongAWaiterIsPassed(t *testing.T) {
	r, holder := loadedGemma(t)
	r.step(EvRenew{Token: holder.Token, LoadS: 20}) // gemma itself
	// granite was measured at 20 s too, by an earlier holder.
	r.s.SwitchCosts = []ModelCost{{Model: "gemma", Seconds: 20}, {Model: "granite", Seconds: 20}}
	r.queue(Claim{Owner: "local:other", Model: "granite"})
	r.advance(10 * time.Second)
	r.queue(Claim{Owner: "local:same", Model: "gemma"})
	r.advance(15 * time.Second) // the granite waiter has waited 25 s
	fx := r.step(EvRelease{Token: holder.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:other" {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestAClaimWithADeadlineIsNeverPassedByAffinity(t *testing.T) {
	r, holder := loadedGemma(t)
	r.queue(Claim{Owner: "local:other", Model: "granite", DueIn: 10 * time.Minute})
	r.advance(10 * time.Second)
	r.queue(Claim{Owner: "local:same", Model: "gemma"})
	r.advance(10 * time.Second)
	fx := r.step(EvRelease{Token: holder.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:other" {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestAffinityNeverCrossesABandOrABucket(t *testing.T) {
	r, holder := loadedGemma(t)
	r.queue(Claim{Owner: "local:lead", Model: "granite", Band: Lead})
	r.queue(Claim{Owner: "local:scav", Model: "gemma", Band: Scavenger})
	r.advance(time.Second)
	fx := r.step(EvRelease{Token: holder.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:lead" {
		t.Fatalf("affinity lifted a scavenger over a lead: %#v", fx)
	}

	// One bucket apart in the same band: the aged claim for another model
	// stays ahead of the fresh claim for the loaded one.
	b, bholder := loadedGemma(t)
	b.queue(Claim{Owner: "local:aged", Model: "granite"})
	for i := 0; i < 5; i++ { // 150 s: one bucket of aging
		b.advance(30 * time.Second)
		b.step(EvRenew{Token: bholder.Token})
		b.queue(Claim{Owner: "local:aged", Model: "granite"})
	}
	b.s.SwitchCosts = []ModelCost{{Model: "granite", Seconds: 600}} // still inside its switch cost
	b.queue(Claim{Owner: "local:fresh", Model: "gemma"})
	fx = b.step(EvRelease{Token: bholder.Token})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:aged" {
		t.Fatalf("affinity lifted a claim over a higher bucket: %#v", fx)
	}
}
