package allotment

import (
	"math"
	"testing"
	"time"
)

// entryAt is a queue entry for the order tests: owner local:<name>,
// enqueued the given time before now.
func entryAt(name string, band Band, seq uint64, enqueued time.Time) Entry {
	return Entry{Seq: seq, EnqueuedAt: enqueued, GPU: "0", Owner: Owner("local:" + name), Band: band, Share: 1}
}

// first reports whether a is served before b.
func first(s State, now time.Time, a, b Entry) bool {
	return s.orderKey(a, now).less(s.orderKey(b, now))
}

func TestHigherBandGoesFirst(t *testing.T) {
	s := NewState(DefaultPolicy(), []Card{boxCard()})
	now := t0.Add(time.Hour)
	// The scavenger has waited an hour and the lead has just come: the
	// band still decides.
	old := entryAt("old", Scavenger, 1, t0)
	fresh := entryAt("fresh", Lead, 2, now)
	if !first(s, now, fresh, old) || first(s, now, old, fresh) {
		t.Fatal("a lead claim must go ahead of a scavenger claim")
	}
	bands := []Band{Interactive, Lead, Scavenger, Idle}
	for i := 0; i+1 < len(bands); i++ {
		hi, lo := entryAt("hi", bands[i], 9, now), entryAt("lo", bands[i+1], 1, t0)
		if !first(s, now, hi, lo) {
			t.Errorf("%v must go ahead of %v", bands[i], bands[i+1])
		}
	}
}

func TestAgingReachesOneAtAgeFull(t *testing.T) {
	full := 600 * time.Second
	for wait, want := range map[time.Duration]float64{
		0: 0, 150 * time.Second: 0.25, 300 * time.Second: 0.5, full: 1, 2 * full: 1, -time.Second: 0,
	} {
		if got := ageFactor(wait, full); !near(got, want) {
			t.Errorf("ageFactor(%v) = %v, want %v", wait, got, want)
		}
	}
	if got := ageFactor(time.Second, 0); got != 1 {
		t.Errorf("with no age_full the factor is %v, want 1", got)
	}
}

func TestBucketRoundsDownToQuarters(t *testing.T) {
	for e, want := range map[float64]int{0: 0, 0.24: 0, 0.25: 1, 0.99: 3, 1: 4, 1.24: 4, 1.5: 6, 2: 8} {
		if got := bucketOf(e); got != want {
			t.Errorf("bucketOf(%v) = %d, want %d", e, got, want)
		}
	}
}

func TestBucketUsesTheTwoWeights(t *testing.T) {
	now := t0.Add(300 * time.Second) // age 0.5, and no usage: fair-share 1
	e := entryAt("a", Lead, 1, t0)
	for _, c := range []struct {
		wf, wa float64
		want   int
	}{
		{1, 1, 6}, // 1 + 0.5
		{2, 1, 10},
		{1, 0, 4},
		{0, 1, 2},
		{0, 2, 4},
	} {
		p := DefaultPolicy()
		p.WeightFairshare, p.WeightAge = c.wf, c.wa
		s := NewState(p, []Card{boxCard()})
		if got := s.orderKey(e, now).bucket; got != c.want {
			t.Errorf("weights %v, %v: bucket %d, want %d", c.wf, c.wa, got, c.want)
		}
	}
}

func TestLaxityIsDueLessNowLessEstimate(t *testing.T) {
	now := t0.Add(100 * time.Second)
	e := entryAt("a", Lead, 1, t0)
	e.DueAt, e.EstimateS = t0.Add(1000*time.Second), 300
	if got := laxityOf(e, now); !near(got, 600) {
		t.Fatalf("laxity = %v, want 600", got)
	}
}

func TestLaxityWithNoEstimateIsDueLessNow(t *testing.T) {
	now := t0.Add(100 * time.Second)
	e := entryAt("a", Lead, 1, t0)
	e.DueAt = t0.Add(1000 * time.Second)
	if got := laxityOf(e, now); !near(got, 900) {
		t.Fatalf("laxity = %v, want 900", got)
	}
}

func TestNoDeadlineIsInfiniteLaxity(t *testing.T) {
	e := entryAt("a", Lead, 1, t0)
	e.EstimateS = 300 // an estimate alone gives no laxity
	if got := laxityOf(e, t0); !math.IsInf(got, 1) {
		t.Fatalf("laxity = %v, want +Inf", got)
	}
}

func TestLeastLaxityGoesFirstInOneBucket(t *testing.T) {
	s := NewState(DefaultPolicy(), []Card{boxCard()})
	now := t0.Add(10 * time.Second)
	early := entryAt("early", Lead, 1, t0)
	urgent := entryAt("urgent", Lead, 2, t0.Add(5*time.Second))
	urgent.DueAt = now.Add(10 * time.Minute)
	if !first(s, now, urgent, early) {
		t.Fatal("a claim with a deadline must go ahead of one with none, in one bucket")
	}
	// Of two deadlines, the one with less slack goes first: a later
	// deadline with a long estimate beats an earlier one with none.
	long := entryAt("long", Lead, 3, t0.Add(6*time.Second))
	long.DueAt, long.EstimateS = now.Add(15*time.Minute), 600
	if !first(s, now, long, urgent) {
		t.Fatal("least laxity must go first, not earliest deadline")
	}
}

func TestLaxityNeverBeatsAHigherBucket(t *testing.T) {
	s := NewState(DefaultPolicy(), []Card{boxCard()})
	now := t0.Add(10 * time.Minute)
	aged := entryAt("aged", Lead, 1, t0) // age 1: bucket 8
	urgent := entryAt("urgent", Lead, 2, now)
	urgent.DueAt = now.Add(time.Second) // age 0: bucket 4
	if !first(s, now, aged, urgent) {
		t.Fatal("the bucket is compared before the laxity")
	}
}

func TestAgingNeverCrossesABand(t *testing.T) {
	s := NewState(DefaultPolicy(), []Card{boxCard()})
	now := t0.Add(24 * time.Hour)
	ancient := entryAt("ancient", Idle, 1, t0)
	fresh := entryAt("fresh", Scavenger, 2, now)
	if !first(s, now, fresh, ancient) {
		t.Fatal("a day of waiting lifted an idle claim over a scavenger claim")
	}
}

func TestEstimateChangesTheOrderOnlyThroughLaxity(t *testing.T) {
	s := NewState(DefaultPolicy(), []Card{boxCard()})
	a := entryAt("a", Lead, 1, t0)
	b := entryAt("b", Lead, 2, t0)
	b.EstimateS = 7200 // no deadline: the estimate decides nothing
	if !first(s, t0, a, b) {
		t.Fatal("an estimate with no deadline changed the order")
	}
}

func TestSeqBreaksTheLastTie(t *testing.T) {
	s := NewState(DefaultPolicy(), []Card{boxCard()})
	a := entryAt("same", Lead, 1, t0)
	b := entryAt("same", Lead, 2, t0)
	if !first(s, t0, a, b) || first(s, t0, b, a) {
		t.Fatal("two claims of one instant must be ordered by seq")
	}
	if first(s, t0, a, a) {
		t.Fatal("a claim is not before itself")
	}
}
