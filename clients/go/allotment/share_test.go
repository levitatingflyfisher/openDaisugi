package allotment

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// Hole H1 of the board's review: ten labels under one owner are one
// account, so a caller cannot split itself to draw ten shares.
func TestUsageIsChargedToTheOwnerNotTheHolder(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	for i := 0; i < 10; i++ {
		r.grant(Claim{Owner: "pane:w1:p1", Holder: fmt.Sprintf("part-%d", i), VRAMMB: 1000})
	}
	r.advance(10 * time.Second)
	r.step(EvTick{})
	if len(r.s.Usage) != 1 || r.s.Usage[0].Owner != "pane:w1:p1" {
		t.Fatalf("usage accounts = %+v", r.s.Usage)
	}
	// Ten leases of a tenth of the card for ten seconds.
	if got := r.s.usageOf("pane:w1:p1"); !near(got, 10) {
		t.Fatalf("usage = %v, want 10", got)
	}
}

func TestUsageCountsHeldSecondsByVRAMFraction(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a", VRAMMB: cardMB / 2})
	r.advance(50 * time.Second)
	r.step(EvTick{})
	if got := r.s.usageOf("local:a"); !near(got, 25) {
		t.Fatalf("usage = %v, want 25", got)
	}
	// A claim with no figure holds the whole card.
	w := newRun(t, DefaultPolicy())
	w.grant(Claim{Owner: "local:a"})
	w.advance(50 * time.Second)
	w.step(EvTick{})
	if got := w.s.usageOf("local:a"); !near(got, 50) {
		t.Fatalf("usage of a whole-card lease = %v, want 50", got)
	}
}

func TestUsageStopsAtTheExpiryOfALease(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a"})
	r.advance(5 * time.Minute) // it ran out after one minute
	r.step(EvTick{})
	if got := r.s.usageOf("local:a"); !near(got, 60) {
		t.Fatalf("usage = %v, want 60", got)
	}
}

func TestUsageHalvesAfterOneHalfLife(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a"})
	r.advance(40 * time.Second)
	r.step(EvRelease{Token: l.Token})
	before := r.s.usageOf("local:a")
	r.advance(4 * time.Hour)
	r.step(EvTick{})
	if got := r.s.usageOf("local:a"); !near(got, before/2) {
		t.Fatalf("usage after one half-life = %v, want %v", got, before/2)
	}
}

func TestFairShareFactorIsOneForNoUsage(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	if got := r.s.fairShare("local:a", t0); got != 1 {
		t.Fatalf("factor = %v, want 1", got)
	}
}

// With usage in proportion to its share, an owner's factor is one half.
func TestFairShareFactorIsAHalfAtItsShare(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a", VRAMMB: 5000})
	r.grant(Claim{Owner: "local:b", VRAMMB: 5000})
	r.advance(30 * time.Second)
	r.step(EvTick{})
	for _, owner := range []Owner{"local:a", "local:b"} {
		if got := r.s.fairShare(owner, r.now); !near(got, 0.5) {
			t.Fatalf("factor of %s = %v, want 0.5", owner, got)
		}
	}
}

func TestAHeavierUserGetsALowerFactor(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:heavy", VRAMMB: 8000})
	r.grant(Claim{Owner: "local:light", VRAMMB: 2000})
	r.advance(30 * time.Second)
	r.step(EvTick{})
	heavy, light := r.s.fairShare("local:heavy", r.now), r.s.fairShare("local:light", r.now)
	if !(heavy < light) {
		t.Fatalf("heavy %v, light %v", heavy, light)
	}
}

func TestAHigherShareGivesAHigherFactor(t *testing.T) {
	p := policyWith(map[string]OwnerRule{"local:big": {Share: 3}})
	r := newRun(t, p)
	r.grant(Claim{Owner: "local:big", VRAMMB: 5000})
	r.grant(Claim{Owner: "local:small", VRAMMB: 5000})
	r.advance(30 * time.Second)
	r.step(EvTick{})
	big, small := r.s.fairShare("local:big", r.now), r.s.fairShare("local:small", r.now)
	if !(big > small) {
		t.Fatalf("share 3 got %v, share 1 got %v", big, small)
	}
}

// An owner last seen more than a half-life ago does not thin the shares
// of those who are here now.
func TestOnlyOwnersSeenInTheLastHalfLifeCount(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	gone := r.grant(Claim{Owner: "local:gone", VRAMMB: 1000})
	r.advance(10 * time.Second)
	r.step(EvRelease{Token: gone.Token})
	r.advance(5 * time.Hour)
	r.grant(Claim{Owner: "local:a", VRAMMB: 5000})
	r.grant(Claim{Owner: "local:b", VRAMMB: 5000})
	r.advance(30 * time.Second)
	r.step(EvTick{})
	// local:gone's old usage is small beside 15 each, and its share is not
	// counted, so the two present owners sit near one half.
	got := r.s.fairShare("local:a", r.now)
	if math.Abs(got-0.5) > 0.02 {
		t.Fatalf("factor of local:a = %v, want about 0.5", got)
	}
	withGone := r.s
	withGone.Usage = append([]Account(nil), r.s.Usage...)
	for i := range withGone.Usage {
		if withGone.Usage[i].Owner == "local:gone" {
			withGone.Usage[i].SeenAt = r.now
		}
	}
	if thinned := withGone.fairShare("local:a", r.now); !(thinned < got) {
		t.Fatalf("an owner seen now did not thin the share: %v then %v", got, thinned)
	}
}
