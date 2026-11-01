package allotment

import (
	"context"
	"reflect"
	"testing"
)

func ad(host string, total, free int, resident ...string) Ad {
	return Ad{Host: host, GPU: "0", Backend: "ollama", VRAMTotalMB: total, VRAMFreeMB: free, Resident: resident, Offered: true, RemoteCeiling: Scavenger}
}

func hosts(ps []Placement) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Ad.Host)
	}
	return out
}

func local(a Ad) Placement  { return Placement{Ad: a, Local: true} }
func remote(a Ad) Placement { return Placement{Ad: a} }

func TestRequirementsFilterCards(t *testing.T) {
	small := ad("laptop", 6000, 6000)
	mac := ad("mac", 32000, 32000)
	mac.Backend = "ollama"
	withModels := ad("box", 10000, 10000)
	withModels.Models = []string{"gemma"}
	all := []Placement{remote(small), remote(mac), remote(withModels)}

	got, err := Rank(all, Requirements{MinVRAMMB: 8000}, nil)
	if err != nil || !reflect.DeepEqual(hosts(got), []string{"mac", "box"}) {
		t.Fatalf("min vram: %v, %v", hosts(got), err)
	}
	// A card that lists its models must list the one wanted; a card that
	// lists none may serve anything.
	got, _ = Rank(all, Requirements{Models: []string{"granite"}}, nil)
	if !reflect.DeepEqual(hosts(got), []string{"laptop", "mac"}) {
		t.Fatalf("models: %v", hosts(got))
	}
	got, _ = Rank(all, Requirements{Backend: "vllm"}, nil)
	if len(got) != 0 {
		t.Fatalf("backend: %v", hosts(got))
	}
}

func TestAnUnknownRankNameIsRefused(t *testing.T) {
	if _, err := Rank(nil, Requirements{}, []string{"cheapest"}); err == nil {
		t.Fatal("a rank name outside the closed set was taken")
	}
}

func TestRankOrders(t *testing.T) {
	busy := ad("busy", 10000, 9000)
	busy.OwnerAtKeyboard = true
	cases := []struct {
		rank []string
		in   []Placement
		want []string
	}{
		{[]string{RankResident}, []Placement{remote(ad("a", 10000, 10000)), remote(ad("b", 10000, 10, "gemma"))}, []string{"b", "a"}},
		{[]string{RankLocal}, []Placement{remote(ad("a", 10000, 10000)), local(ad("b", 10000, 10))}, []string{"b", "a"}},
		{[]string{RankMostFree}, []Placement{remote(ad("a", 10000, 100)), remote(ad("b", 10000, 200))}, []string{"b", "a"}},
		{[]string{RankNotOwnerBusy}, []Placement{remote(busy), remote(ad("b", 10000, 10))}, []string{"b", "busy"}},
		// The first name decides, and the next breaks its tie.
		{[]string{RankLocal, RankMostFree}, []Placement{remote(ad("r", 10000, 9000)), local(ad("l1", 10000, 1)), local(ad("l2", 10000, 2))}, []string{"l2", "l1", "r"}},
	}
	for _, c := range cases {
		got, err := Rank(c.in, Requirements{Models: []string{"gemma"}}, c.rank)
		if err != nil || !reflect.DeepEqual(hosts(got), c.want) {
			t.Errorf("%v: %v, %v", c.rank, hosts(got), err)
		}
	}
}

func TestACardThatIsNotOfferedIsSkippedForRemote(t *testing.T) {
	a := ad("a", 10000, 10000)
	a.Offered = false
	got, _ := Rank([]Placement{remote(a), local(a)}, Requirements{}, nil)
	if len(got) != 1 || !got[0].Local {
		t.Fatalf("placements = %+v", got)
	}
}

func TestACardWhoseBackendThisBinaryCannotReleaseIsSkipped(t *testing.T) {
	a := ad("mac", 32000, 32000)
	a.Backend = "mlx"
	if got, _ := Rank([]Placement{remote(a)}, Requirements{}, nil); len(got) != 0 {
		t.Fatalf("placements = %+v", got)
	}
}

// adsTransport answers ads and claims for one machine.
func adsTransport(ads []Ad, claim func(n int) (any, error)) *fakeTransport {
	return &fakeTransport{answer: func(verb string, n int) (any, error) {
		switch verb {
		case "allotment.ads":
			return AdsReply{Ads: ads}, nil
		case "allotment.claim":
			return claim(n)
		case "allotment.renew":
			return renewAs(leaseIs(Lead, Held, 5)), nil
		}
		return ReleaseReply{}, nil
	}}
}

func TestAnUnreachablePeerIsSkipped(t *testing.T) {
	own := adsTransport([]Ad{ad("box", 10000, 10000)}, func(int) (any, error) { return grantedAs(Lead, 5), nil })
	dead := &fakeTransport{answer: func(string, int) (any, error) { return nil, ErrUnreachable }}
	c := testClient(own, newFakeClock(), nil)
	c.peers = []Transport{dead}
	s, p, err := c.AcquireBest(context.Background(), JobAd{Band: Lead}, Requirements{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stopLoop()
	if p.Ad.Host != "box" || !p.Local || !s.Proceed() {
		t.Fatalf("placement = %+v", p)
	}
}

func TestARefusedClaimTriesTheNextCard(t *testing.T) {
	own := adsTransport([]Ad{ad("box", 10000, 10000)}, func(int) (any, error) {
		return ClaimReply{Refused: &Refusal{Code: CodeLowRAM, Message: "short"}}, nil
	})
	peer := adsTransport([]Ad{ad("laptop", 6000, 100)}, func(int) (any, error) { return grantedAs(Scavenger, 5), nil })
	c := testClient(own, newFakeClock(), nil)
	c.peers = []Transport{peer}
	s, p, err := c.AcquireBest(context.Background(), JobAd{Band: Scavenger}, Requirements{}, []string{RankLocal})
	if err != nil {
		t.Fatal(err)
	}
	defer s.stopLoop()
	if p.Ad.Host != "laptop" || p.Local {
		t.Fatalf("placement = %+v", p)
	}
	if own.count("allotment.claim") != 1 || peer.count("allotment.claim") != 1 {
		t.Fatalf("claims: own %d, peer %d", own.count("allotment.claim"), peer.count("allotment.claim"))
	}
	if got := peer.last("allotment.claim").(ClaimRequest); got.GPU != "0" {
		t.Fatalf("the claim does not name the card: %+v", got)
	}
}

func TestNoCardFitsIsAnError(t *testing.T) {
	own := adsTransport([]Ad{ad("box", 6000, 6000)}, func(int) (any, error) { return grantedAs(Lead, 5), nil })
	c := testClient(own, newFakeClock(), nil)
	if _, _, err := c.AcquireBest(context.Background(), JobAd{Band: Lead}, Requirements{MinVRAMMB: 9000}, nil); err == nil {
		t.Fatal("a job no card can take was placed")
	}
	if own.count("allotment.claim") != 0 {
		t.Fatal("a card that cannot take the job was claimed")
	}
}
