package allotment

import "fmt"

// Reach is a privacy class, ordered from the most private. A place has
// one; a job has the least private class it may run in (ADR-0032). The
// household's law (DomovoiDiscernment ADR-0004): moving work to a less
// private place is the user's decision, every time. So a job never runs
// past its reach, and there is no fallback to a place further out.
type Reach int

const (
	// ReachUnset is a job that named no reach. It may go to the house.
	ReachUnset Reach = iota
	// Device is this machine only.
	Device
	// House is any machine of the household.
	House
	// Rented is a machine the household pays for or borrows.
	Rented
	// Cloud is a model service.
	Cloud
)

var reachNames = map[Reach]string{Device: "device", House: "house", Rented: "rented", Cloud: "cloud"}

func (r Reach) String() string {
	if n, ok := reachNames[r]; ok {
		return n
	}
	return ""
}

// ParseReach reads a reach by its word.
func ParseReach(s string) (Reach, error) {
	for r, n := range reachNames {
		if n == s {
			return r, nil
		}
	}
	return ReachUnset, fmt.Errorf("%q is not a reach. The reaches are device, house, rented and cloud", s)
}

// orDefault is the reach a job has: its own, or the house, which is how
// far every job could go before reaches existed.
func (r Reach) orDefault() Reach {
	if r == ReachUnset {
		return House
	}
	return r
}

// tighter is the more private of two reaches. Unset counts as no limit.
func tighter(a, b Reach) Reach {
	switch {
	case a == ReachUnset:
		return b
	case b == ReachUnset:
		return a
	}
	return min(a, b)
}

// reachOf is the reach a job of this client has: its own, made more
// private by its owner's rule. A job may be stricter than its owner and
// never looser.
func (c *Client) reachOf(ad JobAd) Reach {
	rule := ReachUnset
	for _, key := range []string{string(c.owner), c.owner.Kind()} {
		if r, ok := c.cfg.Policy.Owners[key]; ok && r.Reach != ReachUnset {
			rule = r.Reach
			break
		}
	}
	return tighter(ad.Reach, rule).orDefault()
}

// placeOf is where a placement is. A local card is this machine. A
// peer's class is the one the caller's config gives it; its ad can only
// make it less private. An ad's word this binary does not know counts as
// the least private.
func placeOf(local bool, configured Reach, adPlace string) Reach {
	if local {
		return Device
	}
	p := configured
	if p == ReachUnset {
		p = House
	}
	if adPlace != "" {
		said, err := ParseReach(adPlace)
		if err != nil {
			said = Cloud
		}
		p = max(p, said)
	}
	return p
}
