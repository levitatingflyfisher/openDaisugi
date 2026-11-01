package allotment

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestReachesAreOrderedFromMostPrivate(t *testing.T) {
	order := []string{"device", "house", "rented", "cloud"}
	prev := ReachUnset
	for _, name := range order {
		r, err := ParseReach(name)
		if err != nil {
			t.Fatal(err)
		}
		if r <= prev || r.String() != name {
			t.Fatalf("%s: %d after %d", name, r, prev)
		}
		prev = r
	}
	if _, err := ParseReach("anywhere"); err == nil {
		t.Fatal("a reach outside the four was read")
	}
	// A job that names no reach may go as far as the house, as before.
	if ReachUnset.orDefault() != House {
		t.Fatal("the default reach is not the house")
	}
}

// The one filter: a place past the job's reach is never ranked, so no
// rank can choose it, however free it is.
func TestAPlacePastTheReachIsNeverRanked(t *testing.T) {
	near := Placement{Ad: ad("box", 10000, 100), Local: true, Place: Device}
	far := Placement{Ad: ad("rented", 24000, 24000), Place: Rented}
	for _, reach := range []Reach{ReachUnset, Device, House} {
		got, err := Rank([]Placement{far, near}, Requirements{Reach: reach}, []string{RankMostFree})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Ad.Host != "box" {
			t.Errorf("reach %v ranked %v", reach, hosts(got))
		}
	}
	got, _ := Rank([]Placement{far, near}, Requirements{Reach: Rented}, []string{RankMostFree})
	if len(got) != 2 || got[0].Ad.Host != "rented" {
		t.Fatalf("reach rented ranked %v", hosts(got))
	}
}

// No fallback: a job whose reach holds no free place is not placed
// further out. It gets an error that says why.
func TestADeviceJobIsNotSentToAPeerWhenItsOwnCardIsFull(t *testing.T) {
	own := adsTransport([]Ad{ad("box", 6000, 6000)}, func(int) (any, error) { return grantedAs(Lead, 5), nil })
	peer := adsTransport([]Ad{ad("laptop", 24000, 24000)}, func(int) (any, error) { return grantedAs(Lead, 5), nil })
	c := testClient(own, newFakeClock(), nil)
	c.peers, c.peerPlaces = []Transport{peer}, []Reach{House}
	_, _, err := c.AcquireBest(context.Background(), JobAd{Band: Lead, Reach: Device}, Requirements{MinVRAMMB: 9000}, nil)
	if err == nil || !strings.Contains(err.Error(), "reach") {
		t.Fatalf("err = %v", err)
	}
	if peer.count("allotment.claim") != 0 {
		t.Fatal("a device job was claimed on a peer")
	}
}

// A peer's class comes from the caller's config. Its ad can make it look
// less private, never more.
func TestAPeerCannotMakeItselfLookMorePrivate(t *testing.T) {
	liar := ad("rented", 24000, 24000)
	liar.Place = "house"
	honest := ad("cloudy", 24000, 24000)
	honest.Place = "cloud"
	own := adsTransport(nil, nil)
	c := testClient(own, newFakeClock(), nil)
	rented := adsTransport([]Ad{liar}, nil)
	house := adsTransport([]Ad{honest}, nil)
	c.peers, c.peerPlaces = []Transport{rented, house}, []Reach{Rented, House}
	var got []Placement
	for i, tr := range c.peers {
		peer := &Client{cfg: c.cfg, tr: tr, clock: c.clock, log: c.log, backendFor: c.backendFor, remote: true}
		got = append(got, peer.readAds(context.Background(), false, c.peerPlaces[i])...)
	}
	if len(got) != 2 || got[0].Place != Rented || got[1].Place != Cloud {
		t.Fatalf("places = %v, %v", got[0].Place, got[1].Place)
	}
}

func TestTheOwnersRuleLowersAJobsReach(t *testing.T) {
	c := testClient(adsTransport(nil, nil), newFakeClock(), nil)
	c.owner = "pane:w1:p7"
	c.cfg.Policy.Owners = map[string]OwnerRule{"pane:w1:p7": {Reach: Device}}
	if got := c.reachOf(JobAd{Reach: Rented}); got != Device {
		t.Fatalf("a rented job of a device owner: %v", got)
	}
	if got := c.reachOf(JobAd{}); got != Device {
		t.Fatalf("a job with no reach of a device owner: %v", got)
	}
	c.cfg.Policy.Owners = nil
	if got := c.reachOf(JobAd{}); got != House {
		t.Fatalf("a job with no reach and no rule: %v", got)
	}
	// A job may be stricter than its owner.
	c.cfg.Policy.Owners = map[string]OwnerRule{"pane": {Reach: Rented}}
	if got := c.reachOf(JobAd{Reach: Device}); got != Device {
		t.Fatalf("a device job of a rented owner: %v", got)
	}
}

// The arbiter checks too, so a caller with a wrong config cannot send a
// job past its reach.
func TestTheArbiterRefusesARemoteClaimWhoseReachDoesNotIncludeIt(t *testing.T) {
	p := DefaultPolicy()
	s := State{Policy: p, Cards: []Card{{Host: "box", GPU: "0", Backend: "ollama", VRAMTotalMB: 10000}}}
	now := time.Unix(1_800_000_000, 0)
	claim := func(st State, reach Reach) []Effect {
		_, fx := Step(st, EvClaim{Claim: Claim{Owner: "token:laptop", Holder: "h", VRAMMB: 1000, Reach: reach}}, now)
		return fx
	}
	refused := func(fx []Effect) bool {
		for _, f := range fx {
			if r, ok := f.(FxRefuse); ok && r.Code == CodeNotOffered && strings.Contains(r.Message, "reach") {
				return true
			}
		}
		return false
	}
	if !refused(claim(s, Device)) {
		t.Fatal("a device job was taken from another machine")
	}
	if refused(claim(s, ReachUnset)) || refused(claim(s, House)) {
		t.Fatal("a house job was refused by a house machine")
	}
	s.Policy.Place = Rented
	if !refused(claim(s, House)) {
		t.Fatal("a rented machine took a house job")
	}
	if refused(claim(s, Rented)) {
		t.Fatal("a rented machine refused a rented job")
	}
	// A claim of this machine's own is on its own card: always inside any reach.
	_, fx := Step(s, EvClaim{Claim: Claim{Owner: "pane:w1:p2", Holder: "h", VRAMMB: 1000, Reach: Device}}, now)
	if refused(fx) {
		t.Fatal("a local device job was refused")
	}
}

func TestTheConfigReadsPlacesAndReaches(t *testing.T) {
	c, err := ParseConfig([]byte(`{"peers":["http://a:1","http://b:1"],"peer_places":{"http://b:1":"rented"},"place":"rented","owners":{"pane":{"reach":"device"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.PeerPlaces["http://b:1"] != Rented || c.Policy.Place != Rented || c.Policy.Owners["pane"].Reach != Device {
		t.Fatalf("config = %+v", c)
	}
	cl := New(c, Env{})
	if len(cl.peerPlaces) != 2 || cl.peerPlaces[0] != House || cl.peerPlaces[1] != Rented {
		t.Fatalf("peer places = %v", cl.peerPlaces)
	}
	for _, bad := range []string{
		`{"place":"device"}`,
		`{"place":"moon"}`,
		`{"peer_places":{"http://b:1":"house"}}`,
		`{"peers":["http://b:1"],"peer_places":{"http://b:1":"device"}}`,
		`{"owners":{"pane":{"reach":"far"}}}`,
	} {
		if _, err := ParseConfig([]byte(bad)); err == nil {
			t.Errorf("%s was read", bad)
		}
	}
}

func TestAClaimCarriesItsReachOverTheWire(t *testing.T) {
	req := JobAd{Holder: "h", Reach: Device}.request()
	if req.Reach != "device" {
		t.Fatalf("request = %+v", req)
	}
	c, err := req.Claim("token:x")
	if err != nil || c.Reach != Device {
		t.Fatalf("claim = %+v, %v", c, err)
	}
	if _, err := (ClaimRequest{Reach: "moon"}).Claim("token:x"); err == nil {
		t.Fatal("a reach outside the four was read")
	}
}
