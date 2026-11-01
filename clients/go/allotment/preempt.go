package allotment

import (
	"fmt"
	"sort"
	"time"
)

// FxYield asks a lease to yield. The holder learns it at its next
// renew. At By the lease is revoked.
type FxYield struct {
	Token uint64
	By    time.Time
	// Why is the record the ledger keeps of this yield.
	Why YieldRecord
}

// The rules that ask a lease to yield.
const (
	// RulePreempt: a blocked claim of a higher band.
	RulePreempt = "preempt"
	// RuleHold: a waiter of the lease's own band, or a floored scavenger
	// for a lead, after the lease held past its limit.
	RuleHold = "hold"
	// RuleLowRAM: the host's RAM guard, for a remote lease.
	RuleLowRAM = "low_ram"
)

// YieldLogKeep is how many yield records the ledger keeps.
const YieldLogKeep = 50

// YieldRecord is one yield the ledger asked for: when, the lease that
// must yield, the waiter that caused it, and the rule. It holds owners
// and holder labels, never a key or a token's secret.
type YieldRecord struct {
	At    time.Time `json:"at"`
	GPU   string    `json:"gpu"`
	Token uint64    `json:"token"`
	Owner Owner     `json:"owner"`
	// Holder is the yielding lease's label.
	Holder string `json:"holder,omitempty"`
	Band   Band   `json:"band"`
	Yield  Yield  `json:"yield"`
	// HeldS is how long the lease had held.
	HeldS int `json:"held_s"`
	// The waiter whose claim caused the yield; empty for the RAM guard.
	WaiterOwner  Owner  `json:"waiter_owner,omitempty"`
	WaiterHolder string `json:"waiter_holder,omitempty"`
	WaiterBand   Band   `json:"waiter_band,omitempty"`
	Rule         string `json:"rule"`
	// LimitS is the hold limit that had passed, for the hold rule.
	LimitS int `json:"limit_s,omitempty"`
}

// FxRevoke says a yielding lease reached the end of its grace and is
// gone. Its holder's next renew answers lease_lost.
type FxRevoke struct{ Token uint64 }

func (FxYield) effect()  {}
func (FxRevoke) effect() {}

// protected reports whether a lease is safe from a claim of band by,
// though by's band may preempt its own. A scavenger gets a minimum run
// window against lead claims, so a just-loaded model does some work
// before it is displaced, and a floored scavenger gets its floor
// window. An interactive claim honours neither: a person is waiting.
// An idle lease has none.
func (st *stepper) protected(l Lease, by Band) bool {
	if l.Band != Scavenger || by != Lead {
		return false
	}
	return st.now.Before(l.AcquiredAt.Add(st.s.Policy.MinRun)) || st.now.Before(l.FloorUntil)
}

// startYield moves a held lease to yielding, with the grace of its own
// band, and records why: the rule, the waiter (nil for none) and, for the
// hold rule, the limit that passed. The hold rule is the cooperative one.
func (st *stepper) startYield(token uint64, rule string, waiter *Entry, limit time.Duration) {
	for i := range st.s.Leases {
		l := &st.s.Leases[i]
		if l.Token != token || l.State != Held {
			continue
		}
		l.State = Yielding
		l.YieldBy = st.now.Add(st.s.Policy.Grace(l.Band))
		l.Cooperative = rule == RuleHold
		st.changed = true
		why := YieldRecord{At: st.now, GPU: l.GPU, Token: l.Token, Owner: l.Owner, Holder: l.Holder, Band: l.Band,
			Yield: l.Yield, HeldS: seconds(st.now.Sub(l.AcquiredAt)), Rule: rule}
		if waiter != nil {
			why.WaiterOwner, why.WaiterHolder, why.WaiterBand = waiter.Owner, waiter.Holder, waiter.Band
		}
		if rule == RuleHold {
			why.LimitS = seconds(limit)
		}
		st.s.Yields = append(st.s.Yields, why)
		if n := len(st.s.Yields); n > YieldLogKeep {
			st.s.Yields = append([]YieldRecord(nil), st.s.Yields[n-YieldLogKeep:]...)
		}
		st.emit(FxYield{Token: l.Token, By: l.YieldBy, Why: why})
	}
}

// choose picks, from candidates in the order given, the fewest leases
// that free at least shortfall MiB. It returns nil when all of them
// together would not be enough: nobody is asked to yield for nothing.
func choose(candidates []Lease, card Card, shortfall int) []Lease {
	var picked []Lease
	freed := 0
	for _, l := range candidates {
		if freed >= shortfall {
			break
		}
		picked = append(picked, l)
		freed += need(l.VRAMMB, card)
	}
	if freed < shortfall {
		return nil
	}
	// Spare any lease the rest can do without, the first picked first.
	for i := 0; i < len(picked); {
		if n := need(picked[i].VRAMMB, card); freed-n >= shortfall {
			freed -= n
			picked = append(picked[:i], picked[i+1:]...)
			continue
		}
		i++
	}
	return picked
}

// holdLimit is how long a lease may keep the card once a waiter of its
// own band exists: its declared estimate when it asked to hold, else
// max_hold. Admission already capped the estimate, and gave a hold with
// no estimate max_hold.
func (st *stepper) holdLimit(l Lease) time.Duration {
	if l.Yield == YieldHold {
		return time.Duration(l.EstimateS) * time.Second
	}
	return st.s.Policy.MaxHold
}

// turn reports whether lease l owes the waiter w a turn under the hold
// rule: w is of l's own band, and l has held past its limit. A floored
// scavenger counts as a waiter for a lead as well: without that, one
// lead with no other lead waiting would hold for ever, and the vacancy
// the floor waits for would never come. An interactive lease owes
// nobody a turn, and nor does a serving lease: a model server runs until
// a higher band preempts it, and a caller of its own band uses it.
func (st *stepper) turn(l Lease, w Entry) bool {
	counts := l.Band == w.Band || (l.Band == Lead && st.s.floored(w, st.now))
	if l.Band == Interactive || l.Yield == YieldServe || !counts {
		return false
	}
	return st.now.Sub(l.AcquiredAt) >= st.holdLimit(l)
}

// makeRoom runs for the first blocked claim of a card. It asks the
// fewest leases to yield that make room for it, from two groups.
//
// The first group is preemption: leases of a band below the claim's,
// the lowest band first, then the heaviest user, then the newest lease.
// A claim preempts only when it is blocked.
//
// The second group is the hold rule: leases of the claim's own band
// that have held past their limit, the oldest first. Such a yield is
// cooperative: nobody above the holder waits, so it finishes its call.
//
// Nobody is asked unless the leases asked would be enough. A claim that
// caused a preemption then holds a reservation.
func (st *stepper) makeRoom(card Card, head Entry) {
	shortfall := need(head.VRAMMB, card) - st.s.free(card)
	var lower, same []Lease
	for _, l := range st.s.Leases {
		if l.GPU != card.GPU {
			continue
		}
		if l.State == Yielding {
			// Capacity already on its way counts toward the claim.
			shortfall -= need(l.VRAMMB, card)
			continue
		}
		switch {
		case head.Band.MayPreempt(l.Band):
			if !st.protected(l, head.Band) {
				lower = append(lower, l)
			}
		case st.turn(l, head):
			same = append(same, l)
		}
	}
	if shortfall <= 0 || len(lower)+len(same) == 0 {
		return
	}
	factor := make(map[uint64]float64, len(lower))
	for _, l := range lower {
		factor[l.Token] = st.s.fairShare(l.Owner, st.now)
	}
	sort.Slice(lower, func(i, j int) bool {
		a, b := lower[i], lower[j]
		switch {
		case a.Band != b.Band:
			return a.Band < b.Band
		case factor[a.Token] != factor[b.Token]:
			return factor[a.Token] < factor[b.Token]
		}
		return a.Token > b.Token
	})
	sort.Slice(same, func(i, j int) bool {
		a, b := same[i], same[j]
		if !a.AcquiredAt.Equal(b.AcquiredAt) {
			return a.AcquiredAt.Before(b.AcquiredAt)
		}
		return a.Token < b.Token
	})
	cooperative := make(map[uint64]bool, len(same))
	for _, l := range same {
		cooperative[l.Token] = true
	}
	victims := choose(append(lower, same...), card, shortfall)
	preempted := false
	for _, v := range victims {
		if cooperative[v.Token] {
			st.startYield(v.Token, RuleHold, &head, st.holdLimit(v))
		} else {
			st.startYield(v.Token, RulePreempt, &head, 0)
		}
		preempted = preempted || !cooperative[v.Token]
	}
	if !preempted {
		return
	}
	for i := range st.s.Queue {
		if st.s.Queue[i].Seq == head.Seq {
			st.s.Queue[i].Reserved = true
		}
	}
}

// Line is the record as one line for a person: when, the lease that must
// yield, the waiter that caused it, and the rule.
func (y YieldRecord) Line() string {
	who := func(o Owner, holder string) string {
		if holder == "" {
			return string(o)
		}
		return string(o) + " " + holder
	}
	s := fmt.Sprintf("%s gpu%s lease %d %s (%s, %s, held %s) asked to yield", y.At.UTC().Format(time.RFC3339), y.GPU, y.Token,
		who(y.Owner, y.Holder), y.Band, y.Yield, HumanDur(y.HeldS))
	if y.WaiterOwner != "" {
		s += fmt.Sprintf(" to %s (%s)", who(y.WaiterOwner, y.WaiterHolder), y.WaiterBand)
	}
	switch y.Rule {
	case RulePreempt:
		s += ": preempted by a higher band"
	case RuleHold:
		s += ": the hold rule, past its limit of " + HumanDur(y.LimitS)
	case RuleLowRAM:
		s += ": the host ran short of RAM"
	default:
		s += ": " + y.Rule
	}
	return s
}

// HumanDur is a number of seconds as a person reads it: 45 s, 30 m,
// 2 h 1 m.
func HumanDur(s int) string {
	switch {
	case s < 60:
		return fmt.Sprintf("%d s", max(s, 0))
	case s < 3600:
		return fmt.Sprintf("%d m", s/60)
	}
	return fmt.Sprintf("%d h %d m", s/3600, (s%3600)/60)
}
