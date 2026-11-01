package allotment

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"testing/quick"
	"time"
)

// The property tests hold the invariants I1 to I8 of
// docs/spec/allotment.md over random traces. Each test checks its
// invariant after every step of every trace. The traces come from
// testing/quick with a fixed seed, so a failure names a seed that
// replays it.

// stepCheck looks at one step of a trace and returns what is wrong.
type stepCheck func(c *propCtx, before State, te timedEvent, after State, fx []Effect) error

// propCtx is what a check may remember across the steps of one trace.
type propCtx struct {
	// allowed is the ceiling each live claim was admitted under, by its
	// owner, holder and card.
	allowed map[string]Band
	// bandOf is the band each lease and each waiter was first seen with.
	leaseBand, entryBand map[uint64]Band
	// fileEpoch is the epoch in the ledger file at the last restart.
	fileEpoch uint64
}

func claimKey(o Owner, holder, gpu string) string { return string(o) + "|" + holder + "|" + gpu }

// propRounds is the rounds of one random trace. A round is one event,
// or a heartbeat of all live callers.
const propRounds = 60

func traceCount() int {
	if testing.Short() {
		return 200
	}
	return 5000
}

// forTraces runs check over random traces.
func forTraces(t *testing.T, check stepCheck) {
	t.Helper()
	prop := func(seed int64) bool {
		trace := genTrace(rand.New(rand.NewSource(seed)), propRounds)
		if _, err := runTrace(trace, check); err != nil {
			t.Errorf("seed %d: %v", seed, err)
			return false
		}
		return true
	}
	cfg := &quick.Config{MaxCount: traceCount(), Rand: rand.New(rand.NewSource(1))}
	if err := quick.Check(prop, cfg); err != nil {
		t.Fatal(err)
	}
}

// restart is what a restart of the arbiter does to a state: it is
// written to the ledger file and read back.
func restart(s State) (State, error) {
	b, err := s.Snapshot()
	if err != nil {
		return State{}, err
	}
	return LoadState(b, s.Policy, s.Cards)
}

// runTrace replays a trace from an empty ledger. An EvArbiterStart is a
// real restart: the state goes through the ledger file first.
func runTrace(trace []timedEvent, check stepCheck) (State, error) {
	c := &propCtx{allowed: map[string]Band{}, leaseBand: map[uint64]Band{}, entryBand: map[uint64]Band{}}
	s := NewState(propPolicy(), propCards())
	for i, te := range trace {
		before := s
		if _, ok := te.Ev.(EvArbiterStart); ok {
			var err error
			if before, err = restart(s); err != nil {
				return s, fmt.Errorf("step %d: restart: %w", i, err)
			}
			c.fileEpoch = before.Epoch
		}
		after, fx := Step(before, te.Ev, te.At)
		if check != nil {
			if err := check(c, before, te, after, fx); err != nil {
				return s, fmt.Errorf("step %d, %T at +%v: %w\nevent: %+v\neffects: %+v",
					i, te.Ev, te.At.Sub(t0), err, te.Ev, fx)
			}
		}
		s = after
	}
	return s, nil
}

// liveAt finds the lease a token names, if it survives the sweep of a
// step at now.
func liveAt(s State, token uint64, now time.Time) (Lease, bool) {
	for _, l := range s.Leases {
		if l.Token != token {
			continue
		}
		if !l.ExpiresAt.After(now) || (l.State == Yielding && !l.YieldBy.After(now)) {
			return Lease{}, false
		}
		return l, true
	}
	return Lease{}, false
}

func leaseIn(s State, token uint64) (Lease, bool) {
	for _, l := range s.Leases {
		if l.Token == token {
			return l, true
		}
	}
	return Lease{}, false
}

// I1: on every card, the leases never hold more than the card has.
func checkI1(_ *propCtx, _ State, _ timedEvent, after State, _ []Effect) error {
	for _, card := range after.Cards {
		used := 0
		for _, l := range after.Leases {
			if l.GPU == card.GPU {
				used += need(l.VRAMMB, card)
			}
		}
		if used > card.VRAMTotalMB {
			return fmt.Errorf("I1: card %s holds %d MiB of %d", card.GPU, used, card.VRAMTotalMB)
		}
	}
	return nil
}

// I2: a release or a renew with a token that names no live lease does
// what a tick does, and no more: no unload, no lease changed.
func checkI2(_ *propCtx, before State, te timedEvent, after State, fx []Effect) error {
	var token uint64
	switch e := te.Ev.(type) {
	case EvRelease:
		token = e.Token
	case EvRenew:
		token = e.Token
	default:
		return nil
	}
	if _, live := liveAt(before, token, te.At); live {
		return nil
	}
	if has[FxUnload](fx) {
		return fmt.Errorf("I2: a stale token %d produced an unload", token)
	}
	if has[FxRenewed](fx) {
		return fmt.Errorf("I2: a stale token %d was renewed", token)
	}
	if _, ok := te.Ev.(EvRenew); ok && !has[FxLeaseLost](fx) {
		return fmt.Errorf("I2: a stale renew of %d was not answered lease_lost", token)
	}
	tick, _ := Step(before, EvTick{}, te.At)
	if !reflect.DeepEqual(tick, after) {
		return fmt.Errorf("I2: a stale token %d changed the ledger", token)
	}
	return nil
}

// propCeiling is the ceiling of an owner of the property traces,
// written out by hand so it does not lean on the code under test.
func propCeiling(o Owner, operator bool) Band {
	switch {
	case o == "token:laptop":
		return Scavenger // the remote ceiling, whatever its entry says
	case o == "local:phone":
		return Interactive
	case o == "local:pando":
		if operator {
			return Interactive
		}
		return Scavenger
	case o.Kind() == KindLocal && operator:
		return Interactive
	}
	return Lead
}

// I3: no lease and no waiter is above the ceiling its claim was
// admitted under, and a band never changes after admission.
func checkI3(c *propCtx, before State, te timedEvent, after State, _ []Effect) error {
	live := func(s State) map[string]bool {
		m := map[string]bool{}
		for _, l := range s.Leases {
			m[claimKey(l.Owner, l.Holder, l.GPU)] = true
		}
		for _, e := range s.Queue {
			m[claimKey(e.Owner, e.Holder, e.GPU)] = true
		}
		return m
	}
	is := live(after)
	if e, ok := te.Ev.(EvClaim); ok {
		// A claim is a new one when nothing with its key was alive when the
		// step handled it. A lease or a waiter of the same key that ran out
		// of time in this same step does not count: its claim is over.
		k := claimKey(e.Claim.Owner, e.Claim.Holder, e.Claim.GPU)
		alive := false
		for _, l := range before.Leases {
			if _, ok := liveAt(before, l.Token, te.At); ok && claimKey(l.Owner, l.Holder, l.GPU) == k {
				alive = true
			}
		}
		for _, q := range before.Queue {
			if q.ExpiresAt.After(te.At) && claimKey(q.Owner, q.Holder, q.GPU) == k {
				alive = true
			}
		}
		if !alive && is[k] {
			c.allowed[k] = propCeiling(e.Claim.Owner, e.Claim.Operator)
		}
	}
	for k := range c.allowed {
		if !is[k] {
			delete(c.allowed, k)
		}
	}
	check := func(what string, id uint64, o Owner, holder, gpu string, band Band, seen map[uint64]Band) error {
		ceiling, ok := c.allowed[claimKey(o, holder, gpu)]
		if !ok {
			return fmt.Errorf("I3: %s %d of %s was never admitted", what, id, o)
		}
		if band > ceiling {
			return fmt.Errorf("I3: %s %d of %s is %v, above its ceiling %v", what, id, o, band, ceiling)
		}
		if first, ok := seen[id]; ok && first != band {
			return fmt.Errorf("I3: %s %d changed band from %v to %v", what, id, first, band)
		}
		seen[id] = band
		return nil
	}
	for _, l := range after.Leases {
		if err := check("lease", l.Token, l.Owner, l.Holder, l.GPU, l.Band, c.leaseBand); err != nil {
			return err
		}
	}
	for _, e := range after.Queue {
		if err := check("waiter", e.Seq, e.Owner, e.Holder, e.GPU, e.Band, c.entryBand); err != nil {
			return err
		}
	}
	return nil
}

// I4: every yield has a lawful cause, recomputed here from the state: a
// blocked claim of a strictly higher band, the hold rule for a waiter
// of the lease's own band (or a floored scavenger, for a lead), or the
// host's RAM guard for a remote owner. An interactive lease never
// yields.
func checkI4(_ *propCtx, _ State, te timedEvent, after State, fx []Effect) error {
	p := after.Policy
	now := te.At
	for _, y := range all[FxYield](fx) {
		v, ok := leaseIn(after, y.Token)
		if !ok || v.State != Yielding {
			return fmt.Errorf("I4: yield of %d, but the lease is not yielding", y.Token)
		}
		if !v.YieldBy.Equal(now.Add(p.Grace(v.Band))) || !y.By.Equal(v.YieldBy) {
			return fmt.Errorf("I4: lease %d of band %v yields by %v, not by now plus its grace", v.Token, v.Band, v.YieldBy.Sub(now))
		}
		if v.Band == Interactive {
			return fmt.Errorf("I4: interactive lease %d was asked to yield", v.Token)
		}
		card, _ := after.card(v.GPU)
		cause := ""
		if e, ok := te.Ev.(EvRenew); ok && e.Token == v.Token && v.Owner.Remote() &&
			after.RAMKnown && after.RAMFreeMB < p.MinRAMFreeMB && !v.Cooperative {
			cause = "ram guard"
		}
		limit := p.MaxHold
		if v.Yield == YieldHold {
			limit = time.Duration(v.EstimateS) * time.Second
		}
		for _, w := range after.Queue {
			if cause != "" || w.GPU != v.GPU {
				continue
			}
			floored := w.Band == Scavenger && now.Sub(w.EnqueuedAt) >= p.ScavengerFloor
			switch {
			case !v.Cooperative && w.Band > v.Band:
				shielded := w.Band == Lead && v.Band == Scavenger &&
					(now.Before(v.AcquiredAt.Add(p.MinRun)) || now.Before(v.FloorUntil))
				if !shielded {
					cause = "preemption"
				}
			case v.Cooperative && (w.Band == v.Band || (v.Band == Lead && floored)):
				if now.Sub(v.AcquiredAt) >= limit {
					cause = "hold rule"
				}
			}
			if cause != "" && need(w.VRAMMB, card) <= after.free(card) {
				return fmt.Errorf("I4: lease %d yields for waiter %d, which is not blocked", v.Token, w.Seq)
			}
		}
		if cause == "" {
			return fmt.Errorf("I4: lease %d (band %v, cooperative %v) was asked to yield with no lawful cause", v.Token, v.Band, v.Cooperative)
		}
	}
	return nil
}

// I5: idle is idle. An idle claim causes no yield and never takes the
// floor: when a lease yields, a waiter above idle is there to cause it,
// and no idle lease has a floor window.
func checkI5(_ *propCtx, _ State, te timedEvent, after State, fx []Effect) error {
	for _, l := range after.Leases {
		if l.Band == Idle && !l.FloorUntil.IsZero() {
			return fmt.Errorf("I5: idle lease %d has a floor window", l.Token)
		}
	}
	for _, e := range after.Queue {
		if e.Band == Idle && after.floored(e, te.At) {
			return fmt.Errorf("I5: idle waiter %d is floored", e.Seq)
		}
	}
	for _, y := range all[FxYield](fx) {
		v, ok := leaseIn(after, y.Token)
		if !ok {
			continue
		}
		if e, isRenew := te.Ev.(EvRenew); isRenew && e.Token == v.Token && v.Owner.Remote() {
			continue // the RAM guard needs no waiter
		}
		causer := false
		for _, w := range after.Queue {
			if w.GPU == v.GPU && w.Band != Idle && (w.Band > v.Band || v.Cooperative) {
				causer = true
			}
		}
		if !causer && v.Band != Idle {
			return fmt.Errorf("I5: lease %d of band %v yields with only idle claims waiting", v.Token, v.Band)
		}
		if !causer && v.Band == Idle && !v.Cooperative {
			return fmt.Errorf("I5: idle lease %d was preempted with only idle claims waiting", v.Token)
		}
	}
	return nil
}

// I6: capacity never goes to a claim behind one that still waits. So a
// claim that caused a yield gets what it freed, or a claim ahead of it
// does. And the first waiter of a card is always one that does not fit.
func checkI6(_ *propCtx, before State, te timedEvent, after State, fx []Effect) error {
	now := te.At
	for _, card := range after.Cards {
		if q := after.ordered(card, now); len(q) > 0 && need(q[0].VRAMMB, card) <= after.free(card) {
			return fmt.Errorf("I6: the first waiter %d of card %s fits and was not granted", q[0].Seq, card.GPU)
		}
	}
	if _, ok := te.Ev.(EvObserve); ok {
		return nil // what is loaded changed in this step, and with it the order
	}
	// The order as the step saw it: with what was loaded before any grant.
	ref := after
	ref.CardStates = before.CardStates
	for _, g := range all[FxGrant](fx) {
		if g.Lease.Token < before.NextToken {
			continue // a repeated claim that kept its lease
		}
		ge := Entry{Seq: before.NextSeq, EnqueuedAt: now, GPU: g.Lease.GPU, Owner: g.Lease.Owner,
			Holder: g.Lease.Holder, Band: g.Lease.Band, Share: g.Lease.Share, DueAt: g.Lease.DueAt,
			EstimateS: g.Lease.EstimateS, Yield: g.Lease.Yield, Model: g.Lease.Model, VRAMMB: g.Lease.VRAMMB}
		for _, e := range before.Queue {
			if e.Owner == g.Lease.Owner && e.Holder == g.Lease.Holder && e.GPU == g.Lease.GPU {
				ge = e
			}
		}
		kg := ref.orderKey(ge, now)
		for _, w := range after.Queue {
			if w.GPU == g.Lease.GPU && ref.orderKey(w, now).less(kg) {
				return fmt.Errorf("I6: lease %d was granted while waiter %d, ahead of it, still waits", g.Lease.Token, w.Seq)
			}
		}
	}
	return nil
}

// I7: Step is a function.
func checkI7(_ *propCtx, before State, te timedEvent, after State, fx []Effect) error {
	again, fx2 := Step(before, te.Ev, te.At)
	if !reflect.DeepEqual(again, after) {
		return fmt.Errorf("I7: the same step gave two states")
	}
	if !reflect.DeepEqual(fx2, fx) {
		return fmt.Errorf("I7: the same step gave two lists of effects:\n%+v\n%+v", fx, fx2)
	}
	return nil
}

// I8: after a start the epoch is above the one in the file, and every
// lease and every waiter of the file is still there and expires in the
// future. A restart loses nobody: a holder that is alive gets the
// chance to renew.
func checkI8(c *propCtx, before State, te timedEvent, after State, _ []Effect) error {
	if _, ok := te.Ev.(EvArbiterStart); !ok {
		return nil
	}
	if after.Epoch <= c.fileEpoch {
		return fmt.Errorf("I8: epoch %d after a start, and %d in the file", after.Epoch, c.fileEpoch)
	}
	for _, l := range before.Leases {
		if l.State == Yielding && !l.YieldBy.After(te.At) {
			continue // its grace ended while the arbiter was down
		}
		if _, ok := leaseIn(after, l.Token); !ok {
			return fmt.Errorf("I8: lease %d of the file is gone after a start", l.Token)
		}
	}
	if len(after.Queue)+len(after.Leases) < len(before.Queue)+len(before.Leases)-yieldedOut(before, te.At) {
		return fmt.Errorf("I8: a start lost a claim: %d leases and %d waiters before, %d and %d after",
			len(before.Leases), len(before.Queue), len(after.Leases), len(after.Queue))
	}
	for _, l := range after.Leases {
		if !l.ExpiresAt.After(te.At) {
			return fmt.Errorf("I8: lease %d does not expire in the future after a start", l.Token)
		}
	}
	for _, e := range after.Queue {
		if !e.ExpiresAt.After(te.At) {
			return fmt.Errorf("I8: waiter %d does not expire in the future after a start", e.Seq)
		}
	}
	return nil
}

// yieldedOut counts the leases whose grace ended at or before now.
func yieldedOut(s State, now time.Time) int {
	n := 0
	for _, l := range s.Leases {
		if l.State == Yielding && !l.YieldBy.After(now) {
			n++
		}
	}
	return n
}

// checkShape holds what every state must be, whatever the rules: lists
// in their fixed order, numbers that are unique and rise, one claim for
// each owner, holder and card.
func checkShape(_ *propCtx, before State, _ timedEvent, after State, _ []Effect) error {
	seen := map[string]bool{}
	var last uint64
	for _, l := range after.Leases {
		if l.Token <= last || l.Token >= after.NextToken {
			return fmt.Errorf("shape: lease tokens are not unique and rising: %d after %d, next %d", l.Token, last, after.NextToken)
		}
		last = l.Token
		k := claimKey(l.Owner, l.Holder, l.GPU)
		if seen[k] {
			return fmt.Errorf("shape: two claims for %s", k)
		}
		seen[k] = true
		if _, ok := after.card(l.GPU); !ok || l.GPU == "" {
			return fmt.Errorf("shape: lease %d is on no card", l.Token)
		}
		if l.State != Held && l.State != Yielding {
			return fmt.Errorf("shape: lease %d has state %q", l.Token, l.State)
		}
		if (l.State == Yielding) == l.YieldBy.IsZero() {
			return fmt.Errorf("shape: lease %d is %s with yield_by %v", l.Token, l.State, l.YieldBy)
		}
	}
	last = 0
	for _, e := range after.Queue {
		if e.Seq <= last || e.Seq >= after.NextSeq {
			return fmt.Errorf("shape: queue seqs are not unique and rising: %d after %d", e.Seq, last)
		}
		last = e.Seq
		k := claimKey(e.Owner, e.Holder, e.GPU)
		if seen[k] {
			return fmt.Errorf("shape: two claims for %s", k)
		}
		seen[k] = true
	}
	if after.NextToken < before.NextToken || after.NextSeq < before.NextSeq || after.Epoch < before.Epoch {
		return fmt.Errorf("shape: a counter went back")
	}
	if !sort.SliceIsSorted(after.Usage, func(i, j int) bool { return after.Usage[i].Owner < after.Usage[j].Owner }) ||
		!sort.SliceIsSorted(after.CardStates, func(i, j int) bool { return after.CardStates[i].GPU < after.CardStates[j].GPU }) ||
		!sort.SliceIsSorted(after.SwitchCosts, func(i, j int) bool { return after.SwitchCosts[i].Model < after.SwitchCosts[j].Model }) {
		return fmt.Errorf("shape: a list is out of its fixed order")
	}
	for _, a := range after.Usage {
		if a.Value < 0 {
			return fmt.Errorf("shape: usage of %s is negative", a.Owner)
		}
	}
	return nil
}

func TestPropI1Capacity(t *testing.T)                  { forTraces(t, checkI1) }
func TestPropI2StaleTokensChangeNothing(t *testing.T)  { forTraces(t, checkI2) }
func TestPropI3NoLeaseAboveItsCeiling(t *testing.T)    { forTraces(t, checkI3) }
func TestPropI4EveryYieldHasALawfulCause(t *testing.T) { forTraces(t, checkI4) }
func TestPropI5IdleCausesNoYieldAndNoFloor(t *testing.T) {
	forTraces(t, checkI5)
}
func TestPropI6ReservedCapacityGoesToTheReserverOrAhead(t *testing.T) { forTraces(t, checkI6) }
func TestPropI7StepIsAFunction(t *testing.T)                          { forTraces(t, checkI7) }
func TestPropI8StartRaisesEpochAndRefreshesTTLs(t *testing.T)         { forTraces(t, checkI8) }
func TestPropEveryStateIsWellFormed(t *testing.T)                     { forTraces(t, checkShape) }

// I7, the other half: replaying the event log from the empty ledger
// gives the same state, down to the bytes of the ledger file.
func TestPropI7ReplayGivesTheSameState(t *testing.T) {
	prop := func(seed int64) bool {
		trace := genTrace(rand.New(rand.NewSource(seed)), propRounds)
		a, err := runTrace(trace, nil)
		if err != nil {
			t.Errorf("seed %d: %v", seed, err)
			return false
		}
		b, _ := runTrace(trace, nil)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("seed %d: two replays gave two states", seed)
			return false
		}
		sa, _ := a.Snapshot()
		sb, _ := b.Snapshot()
		if string(sa) != string(sb) {
			t.Errorf("seed %d: two replays gave two ledger files", seed)
			return false
		}
		return true
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: traceCount(), Rand: rand.New(rand.NewSource(1))}); err != nil {
		t.Fatal(err)
	}
}

// The traces must reach the rules they are meant to test. A generator
// that never makes a lease yield would prove nothing about yields.
func TestPropTracesReachEveryRule(t *testing.T) {
	seen := map[string]int{}
	count := func(c *propCtx, before State, te timedEvent, after State, fx []Effect) error {
		for _, f := range fx {
			seen[fmt.Sprintf("%T", f)]++
		}
		for _, y := range all[FxYield](fx) {
			if v, ok := leaseIn(after, y.Token); ok {
				if v.Cooperative {
					seen["cooperative yield"]++
				} else {
					seen["forced yield"]++
				}
			}
		}
		for _, l := range after.Leases {
			if !l.FloorUntil.IsZero() {
				seen["floor grant"]++
			}
			if l.Band == Interactive {
				seen["interactive lease"]++
			}
		}
		if len(after.Queue) > 1 {
			seen["two waiters"]++
		}
		if e, ok := te.Ev.(EvRelease); ok {
			if _, live := liveAt(before, e.Token, te.At); live {
				seen["live release"]++
			} else {
				seen["stale release"]++
			}
		}
		return nil
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 400; i++ {
		if _, err := runTrace(genTrace(rand.New(rand.NewSource(rng.Int63())), propRounds), count); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{
		"allotment.FxGrant", "allotment.FxQueue", "allotment.FxLower", "allotment.FxRefuse",
		"allotment.FxYield", "allotment.FxRevoke", "allotment.FxUnload", "allotment.FxRenewed",
		"allotment.FxLeaseLost", "allotment.FxPersist", "allotment.FxNotify",
		"cooperative yield", "forced yield", "floor grant", "interactive lease", "two waiters",
		"live release", "stale release",
	} {
		if seen[want] == 0 {
			t.Errorf("400 random traces never reached: %s", want)
		}
	}
	t.Logf("reach over 400 traces: %v", seen)
}

// The order must be strict and total, or the queue has no single head.
func TestPropTheOrderIsStrictAndTotal(t *testing.T) {
	prop := func(seed int64) bool {
		r := rand.New(rand.NewSource(seed))
		s := NewState(propPolicy(), propCards())
		s.Usage = []Account{{Owner: "local:pando", Value: float64(r.Intn(100)), SeenAt: t0},
			{Owner: "pane:w1:p1", Value: float64(r.Intn(100)), SeenAt: t0}}
		s.CardStates = []CardState{{GPU: "0", Reported: []Loaded{{Model: "gemma"}}}}
		now := t0.Add(time.Duration(r.Intn(900)) * time.Second)
		var es []Entry
		for i := 0; i < 12; i++ {
			e := Entry{Seq: uint64(i + 1), GPU: "0", Owner: pick(r, propOwners[:6]),
				Band: pick(r, []Band{Idle, Scavenger, Lead, Interactive}), Model: pick(r, propModels),
				EnqueuedAt: now.Add(-time.Duration(r.Intn(4)*250) * time.Second), EstimateS: pick(r, propEst)}
			if d := pick(r, propDue); d > 0 {
				e.DueAt = now.Add(d)
			}
			es = append(es, e)
		}
		less := func(a, b Entry) bool { return s.orderKey(a, now).less(s.orderKey(b, now)) }
		for _, a := range es {
			if less(a, a) {
				t.Errorf("seed %d: entry %d is before itself", seed, a.Seq)
				return false
			}
			for _, b := range es {
				if a.Seq != b.Seq && less(a, b) == less(b, a) {
					t.Errorf("seed %d: entries %d and %d are not ordered one way", seed, a.Seq, b.Seq)
					return false
				}
				for _, c := range es {
					if less(a, b) && less(b, c) && !less(a, c) {
						t.Errorf("seed %d: the order is not transitive over %d, %d, %d", seed, a.Seq, b.Seq, c.Seq)
						return false
					}
				}
			}
		}
		return true
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 500, Rand: rand.New(rand.NewSource(1))}); err != nil {
		t.Fatal(err)
	}
}
