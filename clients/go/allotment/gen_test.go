package allotment

import (
	"math/rand"
	"time"
)

// timedEvent is one line of a trace: an event and the time it came.
type timedEvent struct {
	At time.Time
	Ev Event
}

// propPolicy is the policy of the random traces. Its times are short,
// so a trace of a few minutes passes every limit: the TTL, the graces,
// max_hold, the declared hold, the floor and its window.
func propPolicy() Policy {
	p := DefaultPolicy()
	p.MaxHold = 120 * time.Second
	p.MaxDeclaredHold = 400 * time.Second
	p.ScavengerFloor = 240 * time.Second
	p.ScavengerFloorWindow = 60 * time.Second
	p.AgeFull = 100 * time.Second
	p.SwitchCost = 30 * time.Second
	p.UsageHalfLife = time.Hour
	p.Owners = map[string]OwnerRule{
		"local:phone": {Share: 1, Ceiling: Interactive, HasCeiling: true},
		"local:pando": {Share: 2, Ceiling: Scavenger, HasCeiling: true},
		// An entry above the remote ceiling: it must not lift the owner.
		"token:laptop": {Share: 1, Ceiling: Interactive, HasCeiling: true},
	}
	return p
}

func propCards() []Card {
	return []Card{
		{Host: "box", GPU: "0", Backend: "ollama", VRAMTotalMB: 10000},
		{Host: "box", GPU: "1", Backend: "ollama", VRAMTotalMB: 6000},
	}
}

var (
	// One owner of each kind, and two that can pass lead: local:phone by
	// its entry, local:op by the operator claim. The last is no owner.
	propOwners = []Owner{"pane:w1:p1", "pane:w1:p1", "plugin:notes", "local:phone", "local:pando",
		"local:pando", "local:op", "local:garden", "token:laptop", "token:laptop", "bogus"}
	propHolders = []string{"a", "b"}
	// Most claims name a card. A few name none or one that is not there.
	propGPUs   = []string{"0", "0", "0", "0", "0", "0", "1", "1", "1", "", "9"}
	propBands  = []Band{BandUnset, Idle, Idle, Scavenger, Scavenger, Scavenger, Lead, Lead, Lead, Interactive}
	propVRAM   = []int{0, 0, 0, 2000, 4000, 4000, 6000, 8000, 12000}
	propModels = []string{"", "gemma", "gemma", "granite", "granite", "phi"}
	propYields = []Yield{"", "", YieldInterruptible, YieldHold, YieldHold, "never"}
	propEst    = []int{0, 0, 100, 300, 99999}
	propDue    = []time.Duration{0, 0, 0, time.Minute, 10 * time.Minute}
	// The gaps between events. Most are short, so a caller that renews
	// stays alive. A few pass the TTL, a grace, max_hold or the floor in
	// one jump.
	propGaps = []time.Duration{0, time.Second, 2 * time.Second, 5 * time.Second, 5 * time.Second,
		10 * time.Second, 10 * time.Second, 15 * time.Second, 20 * time.Second, 20 * time.Second,
		25 * time.Second, 31 * time.Second}
	propJumps = []time.Duration{45 * time.Second, 61 * time.Second, 130 * time.Second, 250 * time.Second}
)

func pick[T any](r *rand.Rand, from []T) T { return from[r.Intn(len(from))] }

// genTrace makes a random trace of about n rounds. It plays the trace
// against the ledger as it writes it, only to know which leases and
// which waiters are alive: a live caller renews its lease and repeats
// its waiting claim, and without that no trace would ever reach the
// hold rule, the floor or an unload. What the trace must satisfy is
// checked elsewhere; here the ledger only steers the choice of events.
func genTrace(r *rand.Rand, n int) []timedEvent {
	now := t0
	s := NewState(propPolicy(), propCards())
	var out []timedEvent
	add := func(ev Event) {
		out = append(out, timedEvent{At: now, Ev: ev})
		s, _ = Step(s, ev, now)
	}
	repeat := func(e Entry) Claim {
		// The same owner, holder and card; the rest is the caller's to say
		// again, and the ledger keeps what it first admitted.
		return Claim{Owner: e.Owner, Holder: e.Holder, GPU: e.GPU, Model: e.Model, Band: e.Band,
			VRAMMB: e.VRAMMB, EstimateS: e.EstimateS, Yield: e.Yield}
	}
	for i := 0; i < n; i++ {
		if r.Intn(12) == 0 {
			now = now.Add(pick(r, propJumps))
		} else {
			now = now.Add(pick(r, propGaps))
		}
		switch k := r.Intn(100); {
		case k < 28:
			owner := pick(r, propOwners)
			add(EvClaim{Claim: Claim{
				Owner:     owner,
				Holder:    pick(r, propHolders),
				GPU:       pick(r, propGPUs),
				Model:     pick(r, propModels),
				Operator:  (owner == "local:op" && r.Intn(2) == 0) || r.Intn(20) == 0,
				Band:      pick(r, propBands),
				VRAMMB:    pick(r, propVRAM),
				EstimateS: pick(r, propEst),
				DueIn:     pick(r, propDue),
				Yield:     pick(r, propYields),
			}})
		case k < 63:
			// A heartbeat: every live holder renews and every waiter repeats
			// its claim. A holder that was asked to yield sometimes obeys.
			for _, l := range append([]Lease(nil), s.Leases...) {
				if l.State == Yielding && r.Intn(2) == 0 {
					add(EvRelease{Token: l.Token})
					continue
				}
				add(EvRenew{Token: l.Token, LoadS: float64(r.Intn(4)/3) * float64(10+r.Intn(60))})
			}
			for _, e := range append([]Entry(nil), s.Queue...) {
				add(EvClaim{Claim: repeat(e)})
			}
		case k < 72:
			if len(s.Leases) > 0 {
				add(EvRelease{Token: pick(r, s.Leases).Token})
			} else {
				add(EvTick{})
			}
		case k < 78:
			// A token that names no live lease: one never given, or an old one.
			add(pick(r, []Event{EvRelease{Token: s.NextToken + uint64(r.Intn(3))},
				EvRenew{Token: s.NextToken + uint64(r.Intn(3)), LoadS: 50},
				EvRelease{Token: uint64(1 + r.Intn(int(s.NextToken)))},
				EvRenew{Token: uint64(1 + r.Intn(int(s.NextToken))), LoadS: 50}}))
		case k < 84:
			add(EvTick{})
		case k < 96:
			o := EvObserve{GPU: pick(r, []string{"0", "0", "1", ""}), LoadedKnown: r.Intn(3) > 0,
				RAMKnown: r.Intn(5) > 0, RAMFreeMB: pick(r, []int{1000, 8000, 8000, 8000})}
			for _, m := range []string{"gemma", "granite", "phi"} {
				if r.Intn(3) == 0 {
					o.Loaded = append(o.Loaded, Loaded{Model: m, VRAMMB: 4000})
				}
			}
			add(o)
		default:
			// A restart, as runTrace plays it: through the ledger file.
			if b, err := s.Snapshot(); err == nil {
				if loaded, err := LoadState(b, s.Policy, s.Cards); err == nil {
					s = loaded
				}
			}
			add(EvArbiterStart{})
		}
	}
	return out
}
