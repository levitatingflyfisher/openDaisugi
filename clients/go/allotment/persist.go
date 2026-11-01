package allotment

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// snapshotVersion is the version of the ledger file. A file of another
// version is refused, and the driver moves it aside.
const snapshotVersion = 1

// snapshot is the ledger file. It holds what must survive a restart:
// the leases, the queue, the usage that fair-share needs, the measured
// switch costs, and what holders said is loaded. The policy and the
// cards come from the config, and what the backend had loaded and the
// host's free RAM are read again, so none of those is here.
type snapshot struct {
	V           int           `json:"v"`
	Epoch       uint64        `json:"epoch"`
	NextToken   uint64        `json:"next_token"`
	NextSeq     uint64        `json:"next_seq"`
	Leases      []Lease       `json:"leases,omitempty"`
	Queue       []Entry       `json:"queue,omitempty"`
	Usage       []Account     `json:"usage,omitempty"`
	UsageAt     time.Time     `json:"usage_at,omitzero"`
	CardStates  []CardState   `json:"card_states,omitempty"`
	SwitchCosts []ModelCost   `json:"switch_costs,omitempty"`
	Runs        []KindRuns    `json:"runs,omitempty"`
	Yields      []YieldRecord `json:"yields,omitempty"`
}

// Snapshot is the ledger file for this state. The same state always
// gives the same bytes.
func (s State) Snapshot() ([]byte, error) {
	snap := snapshot{
		V:           snapshotVersion,
		Epoch:       s.Epoch,
		NextToken:   s.NextToken,
		NextSeq:     s.NextSeq,
		Leases:      s.Leases,
		Queue:       s.Queue,
		Usage:       s.Usage,
		UsageAt:     s.UsageAt,
		SwitchCosts: s.SwitchCosts,
		Runs:        s.Runs,
		Yields:      s.Yields,
	}
	for _, cs := range s.CardStates {
		if len(cs.Reported) > 0 {
			snap.CardStates = append(snap.CardStates, CardState{GPU: cs.GPU, Reported: cs.Reported})
		}
	}
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// LoadState reads a ledger file under the policy and the cards of the
// config as it is now. A lease or a waiter on a card that is gone is
// dropped. Bytes this version did not write are an error: the driver
// moves the file aside and starts empty, which costs the fair-share
// history and nothing else.
//
// The driver sends EvArbiterStart next. Until then the leases carry the
// expiry times of the old process.
func LoadState(b []byte, p Policy, cards []Card) (State, error) {
	var snap snapshot
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&snap); err != nil {
		return State{}, fmt.Errorf("the ledger file cannot be read: %w", err)
	}
	if snap.V != snapshotVersion {
		return State{}, fmt.Errorf("the ledger file has version %d; this binary reads version %d", snap.V, snapshotVersion)
	}
	s := NewState(p, cards)
	s.Epoch = snap.Epoch
	s.NextToken = max(snap.NextToken, 1)
	s.NextSeq = max(snap.NextSeq, 1)
	s.UsageAt = snap.UsageAt
	s.Usage = snap.Usage
	s.SwitchCosts = snap.SwitchCosts
	s.Runs = snap.Runs
	s.Yields = snap.Yields
	for _, l := range snap.Leases {
		if _, ok := s.card(l.GPU); ok && l.GPU != "" {
			s.Leases = append(s.Leases, l)
		}
		// A token is never given twice, even when its lease was dropped.
		s.NextToken = max(s.NextToken, l.Token+1)
	}
	for _, e := range snap.Queue {
		if _, ok := s.card(e.GPU); ok && e.GPU != "" {
			s.Queue = append(s.Queue, e)
		}
		s.NextSeq = max(s.NextSeq, e.Seq+1)
	}
	for _, cs := range snap.CardStates {
		if _, ok := s.card(cs.GPU); ok && cs.GPU != "" {
			s.CardStates = append(s.CardStates, CardState{GPU: cs.GPU, Reported: cs.Reported})
		}
	}
	return s, nil
}

// start handles EvArbiterStart, before anything else in the step. The
// epoch rises above the one in the file. Every lease and every waiter
// gets a fresh TTL, so a holder that is still alive can renew and one
// that died clears one TTL later. The time the arbiter was down is not
// charged to anyone.
func (st *stepper) start() {
	st.s.Epoch++
	expires := st.now.Add(st.s.Policy.TTL)
	for i := range st.s.Leases {
		st.s.Leases[i].ExpiresAt = expires
	}
	for i := range st.s.Queue {
		st.s.Queue[i].ExpiresAt = expires
	}
	st.s.decay(st.now)
	st.s.UsageAt = st.now
	st.changed = true
}
