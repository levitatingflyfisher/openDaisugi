package allotment

import (
	"fmt"
	"time"
)

// FxGrant gives a lease, or confirms one for a repeated claim.
type FxGrant struct{ Lease Lease }

// FxQueue says a claim waits, with its place in the order, from 1.
type FxQueue struct {
	Entry    Entry
	Position int
}

// FxPersist asks the driver to write the ledger file. A renew never
// emits it.
type FxPersist struct{}

// FxNotify asks the driver to tell the floor that the ledger changed.
type FxNotify struct{}

// FxRenewed answers a renew with the lease as it now stands. Its State
// and YieldBy are how a holder learns it must yield.
type FxRenewed struct{ Lease Lease }

// FxLeaseLost answers a renew whose token names no live lease: it
// expired, or it was revoked. The holder must stop.
type FxLeaseLost struct{ Token uint64 }

// FxUnload tells the holder that released to unload its model: the
// next holder wants another one. It comes only with a live token.
type FxUnload struct{ GPU, Model string }

func (FxUnload) effect()    {}
func (FxGrant) effect()     {}
func (FxQueue) effect()     {}
func (FxPersist) effect()   {}
func (FxNotify) effect()    {}
func (FxRenewed) effect()   {}
func (FxLeaseLost) effect() {}

// stepper is one run of Step: the state it builds and the effects.
type stepper struct {
	s   State
	now time.Time
	fx  []Effect
	// changed is set when a lease or a queue entry came or went.
	changed bool
	// notify is set when the floor has something new to show that the
	// ledger file does not hold.
	notify bool
	// renewed is the token of the lease this step renewed. Its answer is
	// given at the end, so it carries a yield this same step began.
	renewed uint64
	// granted is the leases this step gave, in order.
	granted []Lease
	// ramGranted is the memory granted on the memory card in this step.
	// The machine's free figure is from the last observation, so it does
	// not show these grants yet.
	ramGranted int
}

// Step is the whole ledger: the next state and the effects of one event
// at one time. It is a function. It does no I/O, reads no clock, and
// never changes the state it is given, so a recorded trace replays
// exactly.
func Step(s State, e Event, now time.Time) (State, []Effect) {
	st := &stepper{s: s.clone(), now: now}
	if _, ok := e.(EvArbiterStart); ok {
		// A start comes before the sweep: the old expiry times are those of
		// a process that is gone.
		st.start()
	}
	// Every step first brings the state up to the time: usage is charged
	// to now, then what ran out of time is dropped.
	st.s.accrue(now)
	st.sweep()
	switch e := e.(type) {
	case EvTick:
		// The sweep is all a tick does.
	case EvClaim:
		st.claim(e.Claim)
	case EvRenew:
		st.renew(e)
	case EvRelease:
		st.release(e)
	case EvObserve:
		st.observe(e)
	case EvArbiterStart:
		// Handled above.
	default:
		// An event this ledger does not know changes nothing.
		st.emit(FxRefuse{Code: CodeBadClaim, Message: fmt.Sprintf("the ledger does not know the event %T.", e)})
	}
	// Whatever the event freed goes to the queue, in order.
	st.schedule()
	if st.renewed != 0 {
		for _, l := range st.s.Leases {
			if l.Token == st.renewed {
				st.emit(FxRenewed{Lease: l})
			}
		}
	}
	switch {
	case st.changed:
		st.emit(FxPersist{}, FxNotify{})
	case st.notify:
		st.emit(FxNotify{})
	}
	return st.s, st.fx
}

func (st *stepper) emit(fx ...Effect) { st.fx = append(st.fx, fx...) }

// sweep drops what has run out of time: a lease or a queue entry nobody
// renewed. A dead holder or a dead waiter clears within one TTL.
func (st *stepper) sweep() {
	leases := st.s.Leases[:0]
	for _, l := range st.s.Leases {
		if !l.ExpiresAt.After(st.now) {
			st.changed = true
			continue
		}
		// A yielding lease at the end of its grace is revoked. The ledger
		// can do no more: a holder that ignored the yield still has its
		// call on the card.
		if l.State == Yielding && !l.YieldBy.After(st.now) {
			st.changed = true
			st.emit(FxRevoke{Token: l.Token})
			continue
		}
		leases = append(leases, l)
	}
	st.s.Leases = leases

	queue := st.s.Queue[:0]
	for _, e := range st.s.Queue {
		if !e.ExpiresAt.After(st.now) {
			st.changed = true
			continue
		}
		queue = append(queue, e)
	}
	st.s.Queue = queue
}

// renew handles EvRenew. A token that names no live lease answers
// lease_lost and changes nothing.
func (st *stepper) renew(e EvRenew) {
	for i := range st.s.Leases {
		l := &st.s.Leases[i]
		if l.Token != e.Token {
			continue
		}
		l.ExpiresAt = st.now.Add(st.s.Policy.TTL)
		// The holder timed its first call after a swap: that is the cost
		// of loading its model.
		st.s.setSwitchCost(l.Model, e.LoadS)
		st.renewed = l.Token
		// The host's RAM guard: a remote lease gives way when the owner's
		// machine runs short.
		if l.Owner.Remote() && st.lowRAM() {
			st.startYield(l.Token, RuleLowRAM, nil, 0)
		}
		return
	}
	st.emit(FxLeaseLost{Token: e.Token})
}

// observe handles EvObserve: what the backend has loaded on a card, and
// the host's free RAM. Ground truth enters the core here as data.
func (st *stepper) observe(e EvObserve) {
	st.s.RAMFreeMB, st.s.RAMKnown = e.RAMFreeMB, e.RAMKnown
	if _, ok := st.s.card(e.GPU); !ok || e.GPU == "" {
		return
	}
	before, source := st.s.resident(e.GPU)
	cs := st.s.cardState(e.GPU)
	if e.LoadedKnown {
		cs.Loaded = append([]Loaded(nil), e.Loaded...)
		sortLoaded(cs.Loaded)
		cs.Observed = true
	} else {
		cs.Loaded, cs.Observed = nil, false
	}
	after, now := st.s.resident(e.GPU)
	if source != now || !sameLoaded(before, after) {
		st.notify = true
	}
}

// claim handles EvClaim: admit, find the card, then grant or queue.
func (st *stepper) claim(c Claim) {
	c, notes, refuse := admit(st.s.Policy, c)
	if refuse != nil {
		st.emit(*refuse)
		return
	}
	card, ok := st.s.card(c.GPU)
	if !ok {
		st.emit(FxRefuse{Code: CodeNoSuchCard, Message: fmt.Sprintf("this arbiter has no card %q.", c.GPU)})
		return
	}
	c.GPU = card.GPU
	if isRAM(card) {
		if c.VRAMMB <= 0 {
			st.emit(FxRefuse{Code: CodeBadClaim, Message: "a claim on memory must say how much: give the size in MiB."})
			return
		}
		if c.Owner.Remote() {
			st.emit(FxRefuse{Code: CodeNotOffered, Message: "this machine does not offer its memory to peers."})
			return
		}
	}
	if n := need(c.VRAMMB, card); n > card.VRAMTotalMB {
		st.emit(FxRefuse{Code: CodeBadClaim,
			Message: fmt.Sprintf("the claim needs %d MiB and card %s has %d.", n, card.GPU, card.VRAMTotalMB)})
		return
	}
	if refuse := st.guard(c.Owner); refuse != nil {
		// A remote claim that waited does not keep its place either.
		for _, q := range st.s.Queue {
			if q.Owner == c.Owner && q.Holder == c.Holder && q.GPU == c.GPU {
				st.unqueue(q.Seq)
			}
		}
		st.emit(*refuse)
		return
	}
	for _, note := range notes {
		st.emit(FxLower{Note: note})
	}

	// The same owner, holder and card is the same claim: it keeps its
	// lease, and the TTL starts again.
	for i := range st.s.Leases {
		l := &st.s.Leases[i]
		if l.Owner == c.Owner && l.Holder == c.Holder && l.GPU == c.GPU {
			l.ExpiresAt = st.now.Add(st.s.Policy.TTL)
			st.emit(FxGrant{Lease: *l})
			return
		}
	}

	// A waiter repeats its claim to keep its place: the same seq and the
	// same arrival, with a new TTL.
	for i := range st.s.Queue {
		q := &st.s.Queue[i]
		if q.Owner == c.Owner && q.Holder == c.Holder && q.GPU == c.GPU {
			q.ExpiresAt = st.now.Add(st.s.Policy.TTL)
			st.answer(card, q.Seq)
			return
		}
	}

	st.s.account(c.Owner).SeenAt = st.now
	share, _ := st.s.Policy.rule(c.Owner)
	e := Entry{
		Seq:        st.s.NextSeq,
		EnqueuedAt: st.now,
		ExpiresAt:  st.now.Add(st.s.Policy.TTL),
		GPU:        c.GPU,
		Owner:      c.Owner,
		Holder:     c.Holder,
		Band:       c.Band,
		Share:      share,
		EstimateS:  c.EstimateS,
		Yield:      c.Yield,
		Serves:     c.Serves,
		Model:      c.Model,
		VRAMMB:     c.VRAMMB,
	}
	if c.DueIn > 0 {
		e.DueAt = st.now.Add(c.DueIn)
	}
	st.s.NextSeq++
	st.changed = true

	// Every claim goes through the queue, so one rule decides who is
	// served. A claim that fits at the head is granted in this step.
	st.s.Queue = append(st.s.Queue, e)
	st.answer(card, e.Seq)
}

// answer serves the queue and then tells a claimer where it stands. A
// claim that was granted has its FxGrant from the schedule; one that
// still waits gets its place.
func (st *stepper) answer(card Card, seq uint64) {
	st.schedule()
	for i, q := range st.ordered(card) {
		if q.Seq == seq {
			st.emit(FxQueue{Entry: q, Position: i + 1})
			return
		}
	}
}

// ordered is the queue of one card in the order of service.
func (st *stepper) ordered(card Card) []Entry { return st.s.ordered(card, st.now) }

// schedule grants, on each card, the longest prefix of the order that
// fits, and stops at the first claim that does not. A small claim never
// slips past a claim blocked by leases, so freed capacity can only go to
// the claim it was freed for, or to one ahead of it. The one exception
// is backfill: a memory head that waits for the machine itself.
func (st *stepper) schedule() {
	for _, card := range st.s.Cards {
		ordered := st.ordered(card)
		for i, e := range ordered {
			if need(e.VRAMMB, card) > st.s.free(card) {
				st.makeRoom(card, e)
				break
			}
			// A memory grant also waits for the machine itself. Nobody
			// is asked to yield for it: the shortage is not a lease's.
			if isRAM(card) && st.ramShort(need(e.VRAMMB, card)) {
				st.backfill(card, e, ordered[i+1:])
				break
			}
			st.unqueue(e.Seq)
			st.emit(FxGrant{Lease: st.grant(e, card)})
		}
	}
}

// unqueue removes one entry from the queue.
func (st *stepper) unqueue(seq uint64) {
	queue := st.s.Queue[:0]
	for _, e := range st.s.Queue {
		if e.Seq != seq {
			queue = append(queue, e)
		}
	}
	st.s.Queue = queue
	st.changed = true
}

// release handles EvRelease. A token that names no live lease changes
// nothing and unloads nothing: a late release from a holder that was
// revoked must never unload the next holder's model.
func (st *stepper) release(e EvRelease) {
	at := -1
	for i, l := range st.s.Leases {
		if l.Token == e.Token {
			at = i
		}
	}
	if at < 0 {
		return
	}
	gone := st.s.Leases[at]
	st.s.Leases = append(st.s.Leases[:at], st.s.Leases[at+1:]...)
	st.changed = true
	if gone.GPU == RAMCard {
		st.recordRun(gone.VRAMMB, e.Run)
	}
	card, ok := st.s.card(gone.GPU)
	if !ok {
		return
	}
	before := len(st.granted)
	st.schedule()
	if st.mustUnload(gone, card, st.granted[before:]) {
		st.emit(FxUnload{GPU: gone.GPU, Model: gone.Model})
	}
}

// mustUnload decides whether the holder that released should unload its
// model. It should when the next holder of the card wants another
// model. It should not when nobody waits, since the model then stays
// warm for the next task, or when another lease still uses the model.
func (st *stepper) mustUnload(gone Lease, card Card, granted []Lease) bool {
	if gone.Model == "" {
		return false
	}
	for _, l := range st.s.Leases {
		if l.GPU == card.GPU && l.Model == gone.Model {
			return false
		}
	}
	for _, l := range granted {
		if l.GPU == card.GPU {
			return l.Model != gone.Model
		}
	}
	if q := st.ordered(card); len(q) > 0 {
		return q[0].Model != gone.Model
	}
	return false
}

// grant turns a claim into a lease on its card.
func (st *stepper) grant(e Entry, card Card) Lease {
	l := Lease{
		Token:      st.s.NextToken,
		Epoch:      st.s.Epoch,
		Host:       card.Host,
		GPU:        card.GPU,
		Owner:      e.Owner,
		Holder:     e.Holder,
		Band:       e.Band,
		Share:      e.Share,
		DueAt:      e.DueAt,
		EstimateS:  e.EstimateS,
		Yield:      e.Yield,
		Serves:     e.Serves,
		AcquiredAt: st.now,
		ExpiresAt:  st.now.Add(st.s.Policy.TTL),
		Model:      e.Model,
		VRAMMB:     e.VRAMMB,
		State:      Held,
	}
	if st.s.floored(e, st.now) {
		l.FloorUntil = st.now.Add(st.s.Policy.ScavengerFloorWindow)
	}
	if isRAM(card) {
		st.ramGranted += need(e.VRAMMB, card)
	}
	st.s.NextToken++
	st.s.Leases = append(st.s.Leases, l)
	st.s.report(card.GPU)
	st.granted = append(st.granted, l)
	st.changed = true
	return l
}
