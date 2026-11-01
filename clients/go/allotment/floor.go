package allotment

import "time"

// floored reports whether a waiting claim has the scavenger floor: it
// is a scavenger, and it has waited scavenger_floor. A floored claim
// takes the next vacancy on its card ahead of every lead, runs for one
// window in which a lead cannot preempt it, and then is an ordinary
// scavenger again. It evicts nothing. Idle has no floor: it may wait
// for ever.
func (s State) floored(e Entry, now time.Time) bool {
	return e.Band == Scavenger && s.Policy.ScavengerFloor > 0 &&
		now.Sub(e.EnqueuedAt) >= s.Policy.ScavengerFloor
}

// rank is the first key of the order: the band, with a floored
// scavenger placed between lead and interactive. It goes ahead of the
// leads and never ahead of a person.
func (s State) rank(e Entry, now time.Time) int {
	if s.floored(e, now) {
		return 2*int(Lead) + 1
	}
	return 2 * int(e.Band)
}
