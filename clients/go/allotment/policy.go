package allotment

import (
	"fmt"
	"time"
)

// OwnerRule is one entry of the owners section: the share of an owner,
// or of a kind of owner, and its ceiling. HasCeiling is false when the
// entry gave none, so the next rule down decides.
type OwnerRule struct {
	Share      float64
	Ceiling    Band
	HasCeiling bool
	// Reach makes the reach of the owner's jobs more private, never less.
	Reach Reach
}

// Policy is the owner's settings for one arbiter. It is part of the
// state: the driver sets it when it builds the state and when the
// config is read again.
type Policy struct {
	// TTL is how long a lease or a queue entry lives without a renew.
	TTL time.Duration
	// Notice is how often a scavenger or idle holder renews. A renew is
	// how it learns it must yield.
	Notice time.Duration
	// The grace of a band is the time from a yield to the revocation.
	GraceLead, GraceScavenger, GraceIdle time.Duration
	// MinRun protects a just-granted scavenger from lead claims.
	MinRun time.Duration
	// AgeFull is the wait after which the age factor is one.
	AgeFull time.Duration
	// UsageHalfLife is the half-life of an owner's usage.
	UsageHalfLife time.Duration
	// SwitchCost is the cost of a model swap before any is measured.
	SwitchCost time.Duration
	// MaxHold is how long an interruptible holder keeps the card once a
	// waiter of its band exists.
	MaxHold time.Duration
	// MaxDeclaredHold caps the estimate a holder may declare.
	MaxDeclaredHold time.Duration
	// ScavengerFloor is the wait after which a scavenger takes the next
	// vacancy, for one window.
	ScavengerFloor, ScavengerFloorWindow time.Duration

	WeightFairshare, WeightAge float64

	// Offered, RemoteCeiling and MinRAMFreeMB are the guard on a card
	// that peers may claim.
	Offered       bool
	RemoteCeiling Band
	MinRAMFreeMB  int
	// Place is this machine's privacy class toward its peers: house, or
	// rented for a machine the household pays for. Never device.
	Place Reach

	// RAMBudgetMB is the size of the memory card: what heavy jobs may
	// hold together. Zero means this arbiter has no memory card.
	RAMBudgetMB int
	// RAMReserveMB is what the machine must still have free after a
	// memory grant.
	RAMReserveMB int

	// Owners maps an owner, or a kind of owner, to its rule.
	Owners map[string]OwnerRule
}

// DefaultPolicy is the policy before anything is configured.
func DefaultPolicy() Policy {
	return Policy{
		TTL:                  60 * time.Second,
		Notice:               5 * time.Second,
		GraceLead:            60 * time.Second,
		GraceScavenger:       30 * time.Second,
		GraceIdle:            30 * time.Second,
		MinRun:               30 * time.Second,
		AgeFull:              600 * time.Second,
		UsageHalfLife:        4 * time.Hour,
		SwitchCost:           60 * time.Second,
		MaxHold:              30 * time.Minute,
		MaxDeclaredHold:      2 * time.Hour,
		ScavengerFloor:       2 * time.Hour,
		ScavengerFloorWindow: 10 * time.Minute,
		WeightFairshare:      1,
		WeightAge:            1,
		Offered:              true,
		Place:                House,
		RemoteCeiling:        Scavenger,
		MinRAMFreeMB:         4096,
		RAMReserveMB:         6000,
	}
}

// Grace is the grace of a lease of band b. An interactive lease is
// never asked to yield; it gets the lead's grace if the RAM guard of an
// offered card ever asks it.
func (p Policy) Grace(b Band) time.Duration {
	switch b {
	case Scavenger:
		return p.GraceScavenger
	case Idle:
		return p.GraceIdle
	}
	return p.GraceLead
}

// RenewEvery is how often a holder of band b renews. A lead renews at a
// third of the TTL. A scavenger or idle holder renews every notice: a
// renew is how it learns it must yield, and it must learn fast.
func (p Policy) RenewEvery(b Band) time.Duration {
	d := p.TTL / 3
	if b == Scavenger || b == Idle {
		d = p.Notice
	}
	return max(d, time.Second)
}

// waitPoll is how often a waiting interactive or lead claim is repeated.
// The ledger grants a waiter the moment the card is free, but the waiter
// learns of it only at its next claim. At a holder's renew interval a lead
// started 10 and 15 s after the card was free (live trial, 2026-11-10).
// A repeated claim is one call on a local socket and asks for no write.
const waitPoll = 2 * time.Second

// WaitEvery is how often a waiter of band b repeats its claim, to keep its
// place and to learn of its grant. It is never slower than a holder of the
// band renews. The two lower bands keep the notice.
func (p Policy) WaitEvery(b Band) time.Duration {
	d := p.RenewEvery(b)
	if b == Interactive || b == Lead {
		d = min(d, waitPoll)
	}
	return max(d, time.Second)
}

// policyWire is the policy as JSON: times in whole seconds, bands as
// words. It is what `daisugi allotment config --json` prints, what the
// coppice server reads, and the header of a trace.
type policyWire struct {
	TTLS                  int                  `json:"ttl_s"`
	NoticeS               int                  `json:"notice_s"`
	GraceLeadS            int                  `json:"grace_lead_s"`
	GraceScavengerS       int                  `json:"grace_scavenger_s"`
	GraceIdleS            int                  `json:"grace_idle_s"`
	MinRunS               int                  `json:"min_run_s"`
	AgeFullS              int                  `json:"age_full_s"`
	UsageHalfLifeS        int                  `json:"usage_half_life_s"`
	SwitchCostS           int                  `json:"switch_cost_s"`
	MaxHoldS              int                  `json:"max_hold_s"`
	MaxDeclaredHoldS      int                  `json:"max_declared_hold_s"`
	ScavengerFloorS       int                  `json:"scavenger_floor_s"`
	ScavengerFloorWindowS int                  `json:"scavenger_floor_window_s"`
	WeightFairshare       float64              `json:"weight_fairshare"`
	WeightAge             float64              `json:"weight_age"`
	Offered               bool                 `json:"offered"`
	RemoteCeiling         Band                 `json:"remote_ceiling"`
	Place                 string               `json:"place"`
	MinRAMFreeMB          int                  `json:"min_ram_free_mb"`
	RAMBudgetMB           int                  `json:"ram_budget_mb"`
	RAMReserveMB          int                  `json:"ram_reserve_mb"`
	Owners                map[string]ownerWire `json:"owners,omitempty"`
}

type ownerWire struct {
	Share   float64 `json:"share,omitempty"`
	Ceiling string  `json:"ceiling,omitempty"`
	Reach   string  `json:"reach,omitempty"`
}

func (p Policy) wire() policyWire {
	secs := func(d time.Duration) int { return int(d / time.Second) }
	w := policyWire{
		TTLS: secs(p.TTL), NoticeS: secs(p.Notice), GraceLeadS: secs(p.GraceLead),
		GraceScavengerS: secs(p.GraceScavenger), GraceIdleS: secs(p.GraceIdle), MinRunS: secs(p.MinRun),
		AgeFullS: secs(p.AgeFull), UsageHalfLifeS: secs(p.UsageHalfLife), SwitchCostS: secs(p.SwitchCost),
		MaxHoldS: secs(p.MaxHold), MaxDeclaredHoldS: secs(p.MaxDeclaredHold),
		ScavengerFloorS: secs(p.ScavengerFloor), ScavengerFloorWindowS: secs(p.ScavengerFloorWindow),
		WeightFairshare: p.WeightFairshare, WeightAge: p.WeightAge,
		Offered: p.Offered, RemoteCeiling: p.RemoteCeiling, MinRAMFreeMB: p.MinRAMFreeMB,
		RAMBudgetMB: p.RAMBudgetMB, RAMReserveMB: p.RAMReserveMB, Place: p.Place.orDefault().String(),
	}
	for key, r := range p.Owners {
		if w.Owners == nil {
			w.Owners = map[string]ownerWire{}
		}
		o := ownerWire{Share: r.Share, Reach: r.Reach.String()}
		if r.HasCeiling {
			o.Ceiling = r.Ceiling.String()
		}
		w.Owners[key] = o
	}
	return w
}

// MarshalJSON writes the policy with every key, so a reader never has
// to know a default.
func (p Policy) MarshalJSON() ([]byte, error) {
	if _, ok := bandNames[p.RemoteCeiling]; !ok {
		return nil, fmt.Errorf("the policy has no remote ceiling")
	}
	return jsonMarshal(p.wire())
}

// UnmarshalJSON reads a policy over the one already in p: a key that is
// absent keeps its value, so a short document over DefaultPolicy is a
// whole policy. A key it does not know, an owner key of no known kind,
// a band outside the four and a negative number are errors.
func (p *Policy) UnmarshalJSON(b []byte) error {
	w := p.wire()
	w.Owners = nil
	if err := strict(b, &w); err != nil {
		return err
	}
	for name, v := range map[string]int{
		"ttl_s": w.TTLS, "notice_s": w.NoticeS, "grace_lead_s": w.GraceLeadS,
		"grace_scavenger_s": w.GraceScavengerS, "grace_idle_s": w.GraceIdleS, "min_run_s": w.MinRunS,
		"age_full_s": w.AgeFullS, "usage_half_life_s": w.UsageHalfLifeS, "switch_cost_s": w.SwitchCostS,
		"max_hold_s": w.MaxHoldS, "max_declared_hold_s": w.MaxDeclaredHoldS,
		"scavenger_floor_s": w.ScavengerFloorS, "scavenger_floor_window_s": w.ScavengerFloorWindowS,
		"min_ram_free_mb": w.MinRAMFreeMB, "ram_budget_mb": w.RAMBudgetMB, "ram_reserve_mb": w.RAMReserveMB,
	} {
		if v < 0 {
			return fmt.Errorf("%s cannot be negative", name)
		}
	}
	if w.WeightFairshare < 0 || w.WeightAge < 0 {
		return fmt.Errorf("a weight cannot be negative")
	}
	secs := func(n int) time.Duration { return time.Duration(n) * time.Second }
	next := Policy{
		TTL: secs(w.TTLS), Notice: secs(w.NoticeS), GraceLead: secs(w.GraceLeadS),
		GraceScavenger: secs(w.GraceScavengerS), GraceIdle: secs(w.GraceIdleS), MinRun: secs(w.MinRunS),
		AgeFull: secs(w.AgeFullS), UsageHalfLife: secs(w.UsageHalfLifeS), SwitchCost: secs(w.SwitchCostS),
		MaxHold: secs(w.MaxHoldS), MaxDeclaredHold: secs(w.MaxDeclaredHoldS),
		ScavengerFloor: secs(w.ScavengerFloorS), ScavengerFloorWindow: secs(w.ScavengerFloorWindowS),
		WeightFairshare: w.WeightFairshare, WeightAge: w.WeightAge,
		Offered: w.Offered, RemoteCeiling: w.RemoteCeiling, MinRAMFreeMB: w.MinRAMFreeMB,
		RAMBudgetMB: w.RAMBudgetMB, RAMReserveMB: w.RAMReserveMB,
		Owners: p.Owners,
	}
	place, err := ParseReach(w.Place)
	if err != nil {
		return fmt.Errorf("place: %w", err)
	}
	if place == Device {
		return fmt.Errorf("place is the class this machine has toward its peers: house, rented or cloud, never device")
	}
	next.Place = place
	if w.Owners != nil {
		next.Owners = map[string]OwnerRule{}
		for key, o := range w.Owners {
			if !ownerKey(key) {
				return fmt.Errorf("%q is not an owner or a kind of owner", key)
			}
			if o.Share < 0 {
				return fmt.Errorf("the share of %s cannot be negative", key)
			}
			r := OwnerRule{Share: o.Share}
			if o.Ceiling != "" {
				band, err := ParseBand(o.Ceiling)
				if err != nil {
					return fmt.Errorf("owner %s: %w", key, err)
				}
				r.Ceiling, r.HasCeiling = band, true
			}
			if o.Reach != "" {
				reach, err := ParseReach(o.Reach)
				if err != nil {
					return fmt.Errorf("owner %s: %w", key, err)
				}
				r.Reach = reach
			}
			next.Owners[key] = r
		}
	}
	*p = next
	return nil
}

// ownerKey reports whether a key of the owners section is an owner or a
// kind of owner.
func ownerKey(key string) bool {
	switch key {
	case KindPane, KindPlugin, KindLocal, KindToken:
		return true
	}
	return Owner(key).Valid()
}
