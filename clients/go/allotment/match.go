package allotment

import (
	"context"
	"errors"
	"fmt"
	"sort"
)

// The closed set of rank names. A rank is a list of these, the first
// name deciding and the next breaking its tie. This is matchmaking
// without an expression language: a closed set cannot grow a parser.
const (
	RankResident     = "resident"
	RankLocal        = "local"
	RankMostFree     = "most_free"
	RankNotOwnerBusy = "not_owner_busy"
)

// Requirements are what a job needs of a card.
type Requirements struct {
	MinVRAMMB int
	Models    []string
	Backend   string
	// Reach is the least private place the job may run in.
	Reach Reach
}

// Placement is a card a job could go on, and how to reach its arbiter.
type Placement struct {
	Ad    Ad
	Local bool
	// Place is the privacy class of the card. Unset reads as this machine
	// for a local card and as the house for a peer's.
	Place Reach
	via   *Client
}

// fits reports whether a card can take a job. A card that lists its
// models must list one the job wants. A remote card must be offered. A
// card whose backend this binary cannot release is left out, since a
// holder there could never free it.
func fits(p Placement, r Requirements) bool {
	a := p.Ad
	place := p.Place
	if place == ReachUnset {
		place = placeOf(p.Local, ReachUnset, "")
	}
	if place > r.Reach.orDefault() {
		return false
	}
	if _, err := BackendFor(a.Backend); err != nil {
		return false
	}
	if a.VRAMTotalMB < r.MinVRAMMB || (r.Backend != "" && a.Backend != r.Backend) || (!p.Local && !a.Offered) {
		return false
	}
	if len(a.Models) == 0 || len(r.Models) == 0 {
		return true
	}
	for _, want := range r.Models {
		for _, have := range a.Models {
			if want == have {
				return true
			}
		}
	}
	return false
}

// score is one rank name's value for a card: more is better.
func score(name string, p Placement, r Requirements) int {
	flag := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	switch name {
	case RankLocal:
		return flag(p.Local)
	case RankMostFree:
		return p.Ad.VRAMFreeMB
	case RankNotOwnerBusy:
		return flag(!p.Ad.OwnerAtKeyboard)
	}
	for _, want := range r.Models { // RankResident
		for _, have := range p.Ad.Resident {
			if want == have {
				return 1
			}
		}
	}
	return 0
}

// Rank keeps the cards that can take a job and sorts them, best first.
// Cards that tie keep the order they came in. A name outside the closed
// set is an error.
func Rank(in []Placement, r Requirements, rank []string) ([]Placement, error) {
	for _, name := range rank {
		switch name {
		case RankResident, RankLocal, RankMostFree, RankNotOwnerBusy:
		default:
			return nil, fmt.Errorf("%q is not a rank. The ranks are resident, local, most_free and not_owner_busy", name)
		}
	}
	out := []Placement{}
	for _, p := range in {
		if fits(p, r) {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		for _, name := range rank {
			a, b := score(name, out[i], r), score(name, out[j], r)
			if a != b {
				return a > b
			}
		}
		return false
	})
	return out, nil
}

// readAds reads the ads of one arbiter. One that does not answer is
// skipped: only the cards that answer count.
func (c *Client) readAds(ctx context.Context, local bool, place Reach) []Placement {
	var reply AdsReply
	if err := c.Call(ctx, "allotment.ads", struct{}{}, &reply); err != nil || reply.Refused != nil {
		return nil
	}
	out := make([]Placement, 0, len(reply.Ads))
	for _, a := range reply.Ads {
		out = append(out, Placement{Ad: a, Local: local, Place: placeOf(local, place, a.Place), via: c})
	}
	return out
}

// AcquireBest reads the ads of this machine's arbiter and of the peers,
// and claims the best card that can take the job. Matching is the
// caller's: the arbiter only validates. A claim that is refused because
// the state moved tries the next card.
func (c *Client) AcquireBest(ctx context.Context, ad JobAd, r Requirements, rank []string) (*Session, Placement, error) {
	all := c.readAds(ctx, true, Device)
	for i, tr := range c.peers {
		peer := &Client{cfg: c.cfg, tr: tr, clock: c.clock, log: c.log, backendFor: c.backendFor, remote: true}
		place := House
		if i < len(c.peerPlaces) {
			place = c.peerPlaces[i]
		}
		all = append(all, peer.readAds(ctx, false, place)...)
	}
	reach := c.reachOf(ad)
	ad.Reach, r.Reach = reach, reach
	ranked, err := Rank(all, r, rank)
	if err != nil {
		return nil, Placement{}, err
	}
	if len(ranked) == 0 {
		// Say why when a card past the reach could have taken the job:
		// the job waits for its own places, it is not sent further out.
		wide := r
		wide.Reach = Cloud
		if more, _ := Rank(all, wide, rank); len(more) > 0 {
			return nil, Placement{}, fmt.Errorf("no card inside the job's reach (%s) can take it; it is not sent further", reach)
		}
	}
	var last error = errors.New("no card can take this job")
	for _, p := range ranked {
		job := ad
		job.GPU = p.Ad.GPU
		s := p.via.Session(job)
		err := s.Acquire(ctx)
		if err == nil {
			return s, p, nil
		}
		if ctx.Err() != nil {
			return nil, Placement{}, ctx.Err()
		}
		last = err
	}
	return nil, Placement{}, last
}
