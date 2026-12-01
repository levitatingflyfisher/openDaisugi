package allotment

import "time"

// LeaseState is where a lease stands. A revoked lease is not kept: it
// leaves the state, and its holder's next renew answers lease_lost.
type LeaseState string

const (
	Held     LeaseState = "held"
	Yielding LeaseState = "yielding"
)

// Lease is one grant of a part of a card. Token names it and fences it:
// tokens rise over every grant of the arbiter, across restarts.
type Lease struct {
	Token  uint64 `json:"token"`
	Epoch  uint64 `json:"epoch"`
	Host   string `json:"host"`
	GPU    string `json:"gpu"`
	Owner  Owner  `json:"owner"`
	Holder string `json:"holder"`
	Band   Band   `json:"band"`
	// Share is the owner's weight when the lease was granted.
	Share float64 `json:"share"`
	// DueAt is the deadline on the arbiter's clock, zero for none.
	DueAt     time.Time `json:"due_at,omitzero"`
	EstimateS int       `json:"estimate_s,omitempty"`
	Yield     Yield     `json:"yield"`
	// Serves is the endpoint of a serving lease, "" for none.
	Serves     string     `json:"serves,omitempty"`
	AcquiredAt time.Time  `json:"acquired_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	Model      string     `json:"model"`
	VRAMMB     int        `json:"vram_mb"`
	State      LeaseState `json:"state"`
	// YieldBy is when a yielding lease is revoked.
	YieldBy time.Time `json:"yield_by,omitzero"`
	// Cooperative marks a yield under the hold rule: nobody above the
	// holder waits, so it finishes its call whatever its band.
	Cooperative bool `json:"cooperative,omitempty"`
	// FloorUntil is the end of a scavenger's floor window, zero for none.
	FloorUntil time.Time `json:"floor_until,omitzero"`
	// Scope is the systemd scope a memory lease's process joined
	// (scope.join), "" for none. A lease takes one only.
	Scope string `json:"scope,omitempty"`
	// Backfill marks a memory lease granted ahead of a head that waited
	// for the machine, not for a lease (see backfill).
	Backfill bool `json:"backfill,omitempty"`
}

// Entry is a claim that waits. Seq is unique for the arbiter and ends
// the order, so no two entries tie.
type Entry struct {
	Seq        uint64    `json:"seq"`
	EnqueuedAt time.Time `json:"enqueued_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	GPU        string    `json:"gpu"`
	Owner      Owner     `json:"owner"`
	Holder     string    `json:"holder"`
	Band       Band      `json:"band"`
	Share      float64   `json:"share"`
	DueAt      time.Time `json:"due_at,omitzero"`
	EstimateS  int       `json:"estimate_s,omitempty"`
	Yield      Yield     `json:"yield"`
	Serves     string    `json:"serves,omitempty"`
	Model      string    `json:"model"`
	VRAMMB     int       `json:"vram_mb"`
	// Reserved is set when this claim caused a yield: the freed capacity
	// is its own.
	Reserved bool `json:"reserved,omitempty"`
}

// State is everything the ledger knows. Every list is kept in a fixed
// order, so the same events always give the same bytes.
type State struct {
	Policy Policy
	Cards  []Card
	// Leases are the held and yielding leases, by token.
	Leases []Lease
	// Queue is the waiting claims, by seq. The order of service is
	// computed when it is needed.
	Queue []Entry
	// Usage is one account for each owner, by owner. UsageAt is the time
	// the accounts were last brought up to.
	Usage   []Account
	UsageAt time.Time
	// CardStates is what is loaded on each card, by gpu.
	CardStates []CardState
	// SwitchCosts is the measured load time of each model, by model.
	SwitchCosts []ModelCost
	// RAMFreeMB is the host's free RAM as last observed. It guards a
	// card that peers may claim.
	RAMFreeMB int
	RAMKnown  bool
	// Runs is the run book (ADR-0035): each kind of capped job's last
	// runs, by kind.
	Runs []KindRuns
	// Yields is the last YieldLogKeep yields the ledger asked for, the
	// oldest first: who had to yield, for whom, and by which rule.
	Yields []YieldRecord
	// Epoch rises at each start of the arbiter.
	Epoch uint64
	// NextToken and NextSeq are the next numbers to give.
	NextToken uint64
	NextSeq   uint64
}

// NewState is an empty ledger for these cards.
func NewState(p Policy, cards []Card) State {
	return State{Policy: p, Cards: append([]Card(nil), cards...), NextToken: 1, NextSeq: 1}
}

// WithPolicy is the same ledger under a policy and a set of cards read
// again from the config.
func (s State) WithPolicy(p Policy, cards []Card) State {
	c := s.clone()
	c.Policy = p
	c.Cards = append([]Card(nil), cards...)
	return c
}

// clone copies every list Step may change. The policy and the cards are
// read only inside Step, so they are shared.
func (s State) clone() State {
	c := s
	c.Leases = append([]Lease(nil), s.Leases...)
	c.Queue = append([]Entry(nil), s.Queue...)
	c.Usage = append([]Account(nil), s.Usage...)
	c.CardStates = append([]CardState(nil), s.CardStates...)
	c.SwitchCosts = append([]ModelCost(nil), s.SwitchCosts...)
	// recordRun replaces a kind's runs and never changes them in place.
	c.Runs = append([]KindRuns(nil), s.Runs...)
	c.Yields = append([]YieldRecord(nil), s.Yields...)
	return c
}

// card finds a card by its gpu name. An empty name means the only
// graphics card; with more than one a claim must name its own.
func (s State) card(gpu string) (Card, bool) {
	if gpu == "" {
		// The memory card is never the default: a claim from before it
		// existed names no card and means the graphics card.
		var only *Card
		for i := range s.Cards {
			if isRAM(s.Cards[i]) {
				continue
			}
			if only != nil {
				return Card{}, false
			}
			only = &s.Cards[i]
		}
		if only == nil {
			return Card{}, false
		}
		return *only, true
	}
	for _, c := range s.Cards {
		if c.GPU == gpu {
			return c, true
		}
	}
	return Card{}, false
}

// need is the VRAM a claim takes on a card: its own figure, or the
// whole card when it gave none.
func need(vramMB int, c Card) int {
	if vramMB <= 0 {
		return c.VRAMTotalMB
	}
	return vramMB
}

// free is the VRAM of a card that no lease holds. A yielding lease
// still holds its part.
func (s State) free(c Card) int {
	free := c.VRAMTotalMB
	for _, l := range s.Leases {
		if l.GPU == c.GPU {
			free -= need(l.VRAMMB, c)
		}
	}
	return free
}
