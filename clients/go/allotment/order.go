package allotment

import (
	"math"
	"sort"
	"time"
)

// bucketStep is the width of a bucket of the effective priority.
// Without buckets a continuous number would always break the tie, and
// nothing after it in the tuple would ever decide.
const bucketStep = 0.25

// orderKey is the place of a waiting claim in its card's queue. Priority
// is this tuple, never one number:
//
//	(band, bucket, laxity, affinity, enqueued, seq)
//
// A higher rank and a higher bucket go first, then the least laxity,
// then affinity, then the earlier arrival. Seq is unique, so the order
// is strict and total.
type orderKey struct {
	rank     int
	bucket   int
	laxity   float64
	affinity int
	enqueued time.Time
	seq      uint64
}

// less reports whether k is served before o.
func (k orderKey) less(o orderKey) bool {
	switch {
	case k.rank != o.rank:
		return k.rank > o.rank
	case k.bucket != o.bucket:
		return k.bucket > o.bucket
	case k.laxity != o.laxity:
		return k.laxity < o.laxity
	case k.affinity != o.affinity:
		return k.affinity > o.affinity
	case !k.enqueued.Equal(o.enqueued):
		return k.enqueued.Before(o.enqueued)
	}
	return k.seq < o.seq
}

// ageFactor is how far a claim has aged, from 0 to 1 at full. Aging
// works inside a band only: it moves the bucket, never the band.
func ageFactor(wait, full time.Duration) float64 {
	if wait <= 0 {
		return 0
	}
	if full <= 0 || wait >= full {
		return 1
	}
	return wait.Seconds() / full.Seconds()
}

// bucketOf rounds an effective priority down to its bucket.
func bucketOf(effective float64) int {
	return int(math.Floor(effective / bucketStep))
}

// laxityOf is the slack of a claim in seconds: its deadline, less now,
// less the time it expects to hold. A claim with no deadline has
// infinite slack, whatever it estimates.
func laxityOf(e Entry, now time.Time) float64 {
	if e.DueAt.IsZero() {
		return math.Inf(1)
	}
	return e.DueAt.Sub(now).Seconds() - float64(e.EstimateS)
}

// orderKey computes the key of one waiting claim at one time.
func (s State) orderKey(e Entry, now time.Time) orderKey {
	p := s.Policy
	effective := p.WeightFairshare*s.fairShare(e.Owner, now) +
		p.WeightAge*ageFactor(now.Sub(e.EnqueuedAt), p.AgeFull)
	return orderKey{
		rank:     s.rank(e, now),
		bucket:   bucketOf(effective),
		laxity:   laxityOf(e, now),
		affinity: s.affinity(e, now),
		enqueued: e.EnqueuedAt,
		seq:      e.Seq,
	}
}

// ordered is the queue of one card in the order of service at now.
func (s State) ordered(card Card, now time.Time) []Entry {
	var out []Entry
	var keys []orderKey
	for _, e := range s.Queue {
		if e.GPU == card.GPU {
			out = append(out, e)
			keys = append(keys, s.orderKey(e, now))
		}
	}
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool { return keys[idx[a]].less(keys[idx[b]]) })
	sorted := make([]Entry, len(out))
	for i, j := range idx {
		sorted[i] = out[j]
	}
	return sorted
}
