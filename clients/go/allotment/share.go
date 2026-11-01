package allotment

import (
	"math"
	"sort"
	"time"
)

// Account is the usage of one owner. Usage is charged to the owner the
// connection proved, never to a label, so a caller cannot split itself
// into many names to draw many shares.
type Account struct {
	Owner Owner `json:"owner"`
	// Value is a decayed sum of held seconds times the part of the card
	// held.
	Value float64 `json:"value"`
	// SeenAt is when the owner last held a lease or made a claim.
	SeenAt time.Time `json:"seen_at"`
}

// account returns the owner's account, making it when there is none.
// The list stays sorted by owner.
func (s *State) account(o Owner) *Account {
	i := sort.Search(len(s.Usage), func(i int) bool { return s.Usage[i].Owner >= o })
	if i < len(s.Usage) && s.Usage[i].Owner == o {
		return &s.Usage[i]
	}
	s.Usage = append(s.Usage, Account{})
	copy(s.Usage[i+1:], s.Usage[i:])
	s.Usage[i] = Account{Owner: o}
	return &s.Usage[i]
}

// usageOf is the decayed usage of an owner, as of the last step.
func (s State) usageOf(o Owner) float64 {
	for _, a := range s.Usage {
		if a.Owner == o {
			return a.Value
		}
	}
	return 0
}

// accrue brings the usage table up to now: every value decays with the
// half-life, then each lease adds the seconds it held since the last
// step, times the part of the card it holds. A lease stops counting at
// its expiry.
func (s *State) accrue(now time.Time) {
	if s.UsageAt.IsZero() {
		s.UsageAt = now
		return
	}
	if !now.After(s.UsageAt) {
		return
	}
	s.decay(now)
	for _, l := range s.Leases {
		card, ok := s.card(l.GPU)
		if !ok || card.VRAMTotalMB <= 0 {
			continue
		}
		from, to := s.UsageAt, now
		if l.AcquiredAt.After(from) {
			from = l.AcquiredAt
		}
		if l.ExpiresAt.Before(to) {
			to = l.ExpiresAt
		}
		if !to.After(from) {
			continue
		}
		a := s.account(l.Owner)
		a.Value += to.Sub(from).Seconds() * float64(need(l.VRAMMB, card)) / float64(card.VRAMTotalMB)
		a.SeenAt = to
	}
	s.UsageAt = now
}

// decay lets every account fade from the last accounting time to now,
// by the half-life. It does not move that time.
func (s *State) decay(now time.Time) {
	half := s.Policy.UsageHalfLife
	if half <= 0 || s.UsageAt.IsZero() || !now.After(s.UsageAt) {
		return
	}
	factor := math.Pow(0.5, now.Sub(s.UsageAt).Seconds()/half.Seconds())
	for i := range s.Usage {
		s.Usage[i].Value *= factor
	}
}

// fairShare is the classic fair-share factor F = 2^(-U/S). S is the
// owner's share over the shares of the owners seen in the last
// half-life. U is the owner's usage over all usage. An owner at its
// share gets one half; one with no usage gets one.
func (s State) fairShare(o Owner, now time.Time) float64 {
	var total float64
	for _, a := range s.Usage {
		total += a.Value
	}
	if total <= 0 {
		return 1
	}
	share, _ := s.Policy.rule(o)
	shares := share
	for _, a := range s.Usage {
		if a.Owner == o || now.Sub(a.SeenAt) > s.Policy.UsageHalfLife {
			continue
		}
		other, _ := s.Policy.rule(a.Owner)
		shares += other
	}
	return math.Pow(2, -(s.usageOf(o)/total)/(share/shares))
}
