package allotment

import "time"

// Why a next release is known.
const (
	// WhyYield: a lease is yielding, and is gone at its yield_by.
	WhyYield = "yield"
	// WhyDeclared: a holder declared how long it expects to hold.
	WhyDeclared = "declared"
	// WhyMaxHold: a holder has a waiter of its band, and owes it a turn
	// at max_hold.
	WhyMaxHold = "max_hold"
)

// RAMNotKnown is the free RAM of an ad when the host's free RAM was
// never read, or could not be.
const RAMNotKnown = -1

// Status is what the floor shows: who holds each card, who waits, and
// when the card is next free. It is a view of a state at a time, and
// changes nothing.
type Status struct {
	Epoch uint64       `json:"epoch"`
	Now   time.Time    `json:"now"`
	Cards []CardStatus `json:"cards"`
	// Yields is the ledger's last yields, the oldest first.
	Yields []YieldRecord `json:"yields,omitempty"`
}

// CardStatus is one card of a Status.
type CardStatus struct {
	Host           string   `json:"host"`
	GPU            string   `json:"gpu"`
	VRAMTotalMB    int      `json:"vram_total_mb"`
	VRAMFreeMB     int      `json:"vram_free_mb"`
	Loaded         []Loaded `json:"loaded"`
	ResidentSource string   `json:"resident_source"`
	// Unleased is the loaded models no lease accounts for.
	Unleased []Loaded      `json:"unleased,omitempty"`
	Leases   []LeaseStatus `json:"leases"`
	// Queue is in the order of service.
	Queue []QueueStatus `json:"queue"`
	// NextReleaseS is the seconds to the next release that can be
	// foreseen, and nil when none can.
	NextReleaseS   *int   `json:"next_release_s"`
	NextReleaseWhy string `json:"next_release_why,omitempty"`
}

// LeaseStatus is a lease with the times a reader wants.
type LeaseStatus struct {
	Lease
	HeldS      int `json:"held_s"`
	RemainingS int `json:"remaining_s"`
	// GraceS is the seconds a yielding lease has left.
	GraceS int `json:"grace_s,omitempty"`
}

// QueueStatus is a waiting claim with its place.
type QueueStatus struct {
	Entry
	Position int  `json:"position"`
	WaitS    int  `json:"wait_s"`
	Bucket   int  `json:"bucket"`
	Floored  bool `json:"floored,omitempty"`
}

// Ad is the resource ad of one card: what a caller on any machine reads
// to match its job to a card.
type Ad struct {
	Host        string `json:"host"`
	GPU         string `json:"gpu"`
	Endpoint    string `json:"endpoint"`
	Backend     string `json:"backend"`
	VRAMTotalMB int    `json:"vram_total_mb"`
	VRAMFreeMB  int    `json:"vram_free_mb"`
	// RAMFreeMB is RAMNotKnown when free RAM was not read.
	RAMFreeMB       int      `json:"ram_free_mb"`
	Resident        []string `json:"resident"`
	ResidentSource  string   `json:"resident_source"`
	Models          []string `json:"models"`
	OwnerAtKeyboard bool     `json:"owner_at_keyboard"`
	// Place is this machine's privacy class toward its peers. A caller
	// believes it only when it is less private than its own config says.
	Place         string `json:"place,omitempty"`
	Offered       bool   `json:"offered"`
	RemoteCeiling Band   `json:"remote_ceiling"`
	QueueDepth    int    `json:"queue_depth"`
	Epoch         uint64 `json:"epoch"`
}

func seconds(d time.Duration) int { return int(d / time.Second) }

// Status is the view of the ledger at now. The driver sends a tick
// first, so what ran out of time is already gone.
func (s State) Status(now time.Time) Status {
	st := Status{Epoch: s.Epoch, Now: now, Yields: append([]YieldRecord(nil), s.Yields...)}
	for _, card := range s.Cards {
		loaded, source := s.resident(card.GPU)
		c := CardStatus{
			Host:           card.Host,
			GPU:            card.GPU,
			VRAMTotalMB:    card.VRAMTotalMB,
			VRAMFreeMB:     s.free(card),
			Loaded:         append([]Loaded{}, loaded...),
			ResidentSource: source,
			Unleased:       s.unleased(card.GPU),
			Leases:         []LeaseStatus{},
			Queue:          []QueueStatus{},
		}
		for _, l := range s.Leases {
			if l.GPU != card.GPU {
				continue
			}
			ls := LeaseStatus{Lease: l, HeldS: seconds(now.Sub(l.AcquiredAt)), RemainingS: seconds(l.ExpiresAt.Sub(now))}
			if l.State == Yielding {
				ls.GraceS = max(seconds(l.YieldBy.Sub(now)), 0)
			}
			c.Leases = append(c.Leases, ls)
		}
		for i, e := range s.ordered(card, now) {
			c.Queue = append(c.Queue, QueueStatus{
				Entry:    e,
				Position: i + 1,
				WaitS:    seconds(now.Sub(e.EnqueuedAt)),
				Bucket:   s.orderKey(e, now).bucket,
				Floored:  s.floored(e, now),
			})
		}
		if secs, why, ok := s.nextRelease(card, now); ok {
			c.NextReleaseS, c.NextReleaseWhy = &secs, why
		}
		st.Cards = append(st.Cards, c)
	}
	return st
}

// nextRelease is the earliest release of a card that can be foreseen:
// the end of a grace, the end of a declared estimate, or max_hold for a
// holder that owes a waiter a turn. A holder with no waiter and no
// estimate may hold as long as it renews, so then nothing is known.
func (s State) nextRelease(card Card, now time.Time) (int, string, bool) {
	best, why, known := time.Duration(0), "", false
	offer := func(at time.Time, reason string) {
		d := at.Sub(now)
		if d < 0 {
			return
		}
		if !known || d < best {
			best, why, known = d, reason, true
		}
	}
	queue := s.ordered(card, now)
	for _, l := range s.Leases {
		if l.GPU != card.GPU {
			continue
		}
		if l.State == Yielding {
			offer(l.YieldBy, WhyYield)
			continue
		}
		if l.EstimateS > 0 {
			offer(l.AcquiredAt.Add(time.Duration(l.EstimateS)*time.Second), WhyDeclared)
		}
		if l.Band == Interactive || l.Yield == YieldHold || l.Yield == YieldServe {
			continue
		}
		for _, w := range queue {
			if l.Band == w.Band || (l.Band == Lead && s.floored(w, now)) {
				at := l.AcquiredAt.Add(s.Policy.MaxHold)
				if at.Before(now) {
					at = now
				}
				offer(at, WhyMaxHold)
				break
			}
		}
	}
	return seconds(best), why, known
}

// Ads is the resource ad of each card. ownerAtKeyboard is whether a
// person is at this machine; the driver knows, the ledger does not.
func (s State) Ads(now time.Time, ownerAtKeyboard bool) []Ad {
	ram := RAMNotKnown
	if s.RAMKnown {
		ram = s.RAMFreeMB
	}
	var ads []Ad
	for _, card := range s.Cards {
		loaded, source := s.resident(card.GPU)
		names := []string{}
		for _, l := range loaded {
			names = append(names, l.Model)
		}
		depth := 0
		for _, e := range s.Queue {
			if e.GPU == card.GPU {
				depth++
			}
		}
		ads = append(ads, Ad{
			Host:            card.Host,
			GPU:             card.GPU,
			Endpoint:        card.Endpoint,
			Backend:         card.Backend,
			VRAMTotalMB:     card.VRAMTotalMB,
			VRAMFreeMB:      s.free(card),
			RAMFreeMB:       ram,
			Resident:        names,
			ResidentSource:  source,
			Models:          append([]string{}, card.Models...),
			OwnerAtKeyboard: ownerAtKeyboard,
			Offered:         s.Policy.Offered,
			Place:           s.Policy.Place.orDefault().String(),
			RemoteCeiling:   s.Policy.RemoteCeiling,
			QueueDepth:      depth,
			Epoch:           s.Epoch,
		})
	}
	return ads
}

// ServedBy reports whether a model server holds, or waits for, a card to
// serve the endpoint of url: a lease or a waiting claim of yield serve on
// the same scheme, host and port. A caller of that endpoint then makes no
// claim of its own. The server's claim stands for the card, and a claim
// of the caller's own band would wait behind the server for nothing.
func (s Status) ServedBy(url string) bool {
	for _, c := range s.Cards {
		for _, l := range c.Leases {
			if l.Yield == YieldServe && SameEndpoint(url, l.Serves) {
				return true
			}
		}
		for _, q := range c.Queue {
			if q.Yield == YieldServe && SameEndpoint(url, q.Serves) {
				return true
			}
		}
	}
	return false
}
