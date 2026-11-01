package allotment

import "fmt"

// A memory scope (ADR-0034, scope.join): a sandboxed pane has no systemd
// user bus, so the server puts the pane's process in a transient scope
// capped at its lease's grant. The ledger answers what a lease grants, if
// it is a memory lease; keeps the mark that the lease has a scope, so it
// takes one only, even across a restart of the server; and says which
// scopes lost their lease in a step, for the server to stop.

// MemoryLease is the live lease of token, when it is a lease on the memory
// card. A graphics lease has a size too, and must never become a memory
// cap, so it is refused. Each error is one plain line.
func (s State) MemoryLease(token uint64) (Lease, error) {
	for _, l := range s.Leases {
		if l.Token != token {
			continue
		}
		c, ok := s.card(l.GPU)
		if !ok || !isRAM(c) {
			return Lease{}, fmt.Errorf("lease %d is not a memory lease", token)
		}
		return l, nil
	}
	return Lease{}, fmt.Errorf("lease %d is gone: it ran out, or it was released or revoked", token)
}

// WithScope is the state with the memory lease of token marked as joined
// to unit. A lease takes one scope only: two processes each moved into a
// scope capped at the grant would double it. The state it is called on is
// not changed.
func (s State) WithScope(token uint64, unit string) (State, error) {
	l, err := s.MemoryLease(token)
	if err != nil {
		return s, err
	}
	if l.Scope != "" {
		return s, fmt.Errorf("lease %d has a scope already", token)
	}
	leases := make([]Lease, len(s.Leases))
	copy(leases, s.Leases)
	for i := range leases {
		if leases[i].Token == token {
			leases[i].Scope = unit
		}
	}
	s.Leases = leases
	return s, nil
}

// ScopesEnded is the scope of each lease in prev that next no longer
// holds: released, revoked or run out. Tokens are never given twice, so a
// token that is gone is a lease that ended. In the order of prev.
func ScopesEnded(prev, next State) []string {
	live := make(map[uint64]bool, len(next.Leases))
	for _, l := range next.Leases {
		live[l.Token] = true
	}
	var out []string
	for _, l := range prev.Leases {
		if l.Scope != "" && !live[l.Token] {
			out = append(out, l.Scope)
		}
	}
	return out
}
