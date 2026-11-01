package allotment

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// wireFixture is testdata/wire.json: one example of each request and
// each reply of the five verbs.
type wireFixture struct {
	ClaimRequest   ClaimRequest   `json:"claim_request"`
	ClaimGranted   ClaimReply     `json:"claim_granted"`
	ClaimQueued    ClaimReply     `json:"claim_queued"`
	ClaimRefused   ClaimReply     `json:"claim_refused"`
	RenewRequest   RenewRequest   `json:"renew_request"`
	RenewYielding  RenewReply     `json:"renew_yielding"`
	RenewLost      RenewReply     `json:"renew_lost"`
	ReleaseRequest ReleaseRequest `json:"release_request"`
	ReleaseReply   ReleaseReply   `json:"release_reply"`
	Status         StatusReply    `json:"status"`
	Ads            AdsReply       `json:"ads"`
	Config         ConfigReply    `json:"config"`
	// ADR-0035: a release that reports its run, and the grant verbs.
	ReleaseRun   ReleaseRequest `json:"release_run"`
	GrantRequest GrantRequest   `json:"grant_request"`
	GrantReply   GrantReply     `json:"grant_reply"`
	Grants       GrantsReply    `json:"grants"`
}

const wireFile = "testdata/wire.json"

// sampleWire builds the fixture's values from a real run of the ledger,
// so the examples are replies the ledger gives. It is used only to
// write the file again with -update.
func sampleWire(t *testing.T) wireFixture {
	t.Helper()
	card := boxCard()
	card.Models = []string{"gemma4-12b:q4_0", "granite4.2:8b"}
	r := newRun(t, bandPolicy(), card)
	p := r.s.Policy
	req := ClaimRequest{Holder: "follower", GPU: "0", Model: "gemma4-12b:q4_0", Band: "scavenger", VRAMMB: 6870}
	c, err := req.Claim("local:pando")
	if err != nil {
		t.Fatal(err)
	}
	pando := r.grant(c)
	r.step(EvObserve{GPU: "0", LoadedKnown: true, Loaded: []Loaded{{Model: "gemma4-12b:q4_0", VRAMMB: 6870}}, RAMFreeMB: 21480, RAMKnown: true})
	loaded, source := r.s.resident("0")
	granted := ClaimReply{Granted: true, Lease: ptr(NewLeaseReply(pando, p, r.now)), Card: &card,
		Resident: loaded, ResidentSource: source, Now: r.now}

	r.advance(40 * time.Second)
	r.step(EvRenew{Token: pando.Token})
	bench := Claim{Owner: "pane:w1:p12", Holder: "bench-x", Model: "granite4.2:8b", Band: Interactive,
		EstimateS: 2400, Yield: YieldHold, DueIn: time.Hour}
	fx := r.claim(bench)
	q, _ := find[FxQueue](fx)
	status := r.s.Status(r.now)
	queued := ClaimReply{Queued: &status.Cards[0].Queue[0], RetryInS: 20, Notes: []string{all[FxLower](fx)[0].Note},
		Card: &card, Resident: loaded, ResidentSource: source, Now: r.now}
	if q.Entry.Seq != queued.Queued.Seq {
		t.Fatal("the queued example is not the claim just made")
	}

	r.advance(5 * time.Second)
	fx = r.step(EvRenew{Token: pando.Token, LoadS: 2})
	renewed, _ := find[FxRenewed](fx)
	yielding := RenewReply{Lease: ptr(NewLeaseReply(renewed.Lease, p, r.now)), Now: r.now}

	// A remote claim with free RAM not known is refused, and a renew of a
	// token that names no lease is lost.
	// It is made on a ledger of its own, so the other examples keep
	// their one waiter.
	remote := ClaimRequest{Holder: "router", Model: "phi", VRAMMB: 4000, Remote: true}
	rc, _ := remote.Claim("token:laptop")
	guarded := newRun(t, bandPolicy(), card)
	guarded.now = r.now
	refuse, ok := find[FxRefuse](guarded.claim(rc))
	if !ok {
		t.Fatal("the refused example was not refused")
	}
	refused := ClaimReply{Refused: &Refusal{Code: refuse.Code, Message: refuse.Message}, Now: r.now}
	lost := RenewReply{Refused: &Refusal{Code: CodeLeaseLost, Message: "lease 99 is gone: it ran out, or it was revoked."}, Now: r.now}

	st := StatusReply{Status: r.s.Status(r.now), Notes: []string{"the arbiter runs the default policy: daisugi allotment config did not answer."}}
	ads := AdsReply{Ads: r.s.Ads(r.now, true), Now: r.now}

	r.advance(time.Second)
	fx = r.step(EvRelease{Token: pando.Token})
	u, _ := find[FxUnload](fx)
	released := ReleaseReply{Unload: true, Model: u.Model, Endpoint: card.Endpoint, Backend: card.Backend, Now: r.now}

	// A job on the memory card that reports its run, three times: the
	// kind's grant is then learned.
	mem := newRun(t, bandPolicy(), card, ramCard(20000))
	mem.now = r.now
	run := RunWire{Kind: "go test", PeakMB: 1180, End: "self"}
	for _, peak := range []int{640, 1180, 905} {
		l := mem.grant(ramClaim("go-12", 5120))
		rep := &RunReport{Kind: run.Kind, PeakMB: peak, End: EndSelf}
		mem.step(EvRelease{Token: l.Token, Run: rep})
	}
	mb, natural := mem.s.LearnedGrantMB("go test", 2048)

	return wireFixture{
		ReleaseRun:   ReleaseRequest{Token: 7, Run: &run},
		GrantRequest: GrantRequest{Kind: "go test", FallbackMB: 2048},
		GrantReply:   GrantReply{MB: mb, Runs: natural, Now: mem.now},
		Grants:       GrantsReply{Kinds: mem.s.KindGrants(), Now: mem.now},
		ClaimRequest: req, ClaimGranted: granted, ClaimQueued: queued, ClaimRefused: refused,
		RenewRequest: RenewRequest{Token: pando.Token, LoadS: 2}, RenewYielding: yielding, RenewLost: lost,
		ReleaseRequest: ReleaseRequest{Token: pando.Token}, ReleaseReply: released,
		Status: st, Ads: ads,
		Config: ConfigReply{Mode: "auto", Policy: p, Cards: []Card{card}},
	}
}

func ptr[T any](v T) *T { return &v }

func encodeWire(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestTheWireFixtureRoundTripsByteForByte pins the wire. It decodes the
// one golden file into the wire structs, refusing any key they do not
// have, encodes it again, and compares the bytes. A field added,
// renamed, retyped or reordered fails here, in the module that changed
// it. Read the diff of the file line by line before committing an
// update.
func TestTheWireFixtureRoundTripsByteForByte(t *testing.T) {
	if *update {
		if err := os.WriteFile(wireFile, encodeWire(t, sampleWire(t)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(wireFile)
	if err != nil {
		t.Fatal(err)
	}
	// A policy is read over the one already there, so the fixture is read
	// over the defaults, as the arbiter reads it.
	fix := wireFixture{Config: ConfigReply{Policy: DefaultPolicy()}}
	if err := strict(raw, &fix); err != nil {
		t.Fatalf("the wire structs cannot read the fixture: %v", err)
	}
	if got := encodeWire(t, fix); !bytes.Equal(got, raw) {
		t.Fatalf("the fixture does not round-trip byte for byte.\n--- encoded again ---\n%s", got)
	}
	// The file must hold a real example of each thing, not zero values.
	if !fix.ClaimGranted.Granted || fix.ClaimGranted.Lease == nil || fix.ClaimQueued.Queued == nil ||
		fix.RenewYielding.Lease == nil || fix.RenewYielding.Lease.YieldInS == nil || !fix.ReleaseReply.Unload ||
		fix.ClaimRefused.Refused == nil || fix.ClaimRefused.Refused.Code == "" || fix.ClaimRefused.Refused.Message == "" ||
		fix.RenewLost.Refused == nil || fix.RenewLost.Refused.Code != CodeLeaseLost || fix.RenewLost.Lease != nil ||
		len(fix.Status.Cards[0].Queue) != 1 || len(fix.Config.Cards) != 1 || fix.Config.Mode == "" ||
		fix.Config.Policy.Owners["local:phone"].Ceiling != Interactive ||
		len(fix.Status.Cards) != 1 || len(fix.Status.Cards[0].Leases) == 0 || len(fix.Status.Cards[0].Queue) == 0 ||
		len(fix.Ads.Ads) != 1 || fix.ClaimRequest.Model == "" || fix.RenewRequest.Token == 0 {
		t.Fatalf("the fixture is too thin to pin anything: %+v", fix)
	}
}

// The fixture is what the ledger says today, not only what it once
// said: building the examples again gives the same bytes.
func TestTheWireFixtureIsWhatTheLedgerSays(t *testing.T) {
	raw, err := os.ReadFile(wireFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := encodeWire(t, sampleWire(t)); !bytes.Equal(got, raw) {
		t.Fatalf("the ledger's replies differ from the fixture. Read the diff, then run with -update.\n%s", got)
	}
}

func TestAClaimRequestNamesNoOwner(t *testing.T) {
	// A body that tries to name its owner is refused by the strict reader.
	var req ClaimRequest
	if err := strict([]byte(`{"owner": "local:phone", "band": "interactive"}`), &req); err == nil {
		t.Fatal("a claim request took an owner from its body")
	}
	c, err := ClaimRequest{Holder: "h", Band: "idle", DueInS: 1.5, Yield: YieldHold}.Claim("pane:w1:p3")
	if err != nil {
		t.Fatal(err)
	}
	if c.Owner != "pane:w1:p3" || c.Band != Idle || c.DueIn != 1500*time.Millisecond || c.Yield != YieldHold {
		t.Fatalf("claim = %+v", c)
	}
	if _, err := (ClaimRequest{Band: "boss"}).Claim("local"); err == nil {
		t.Fatal("a band outside the four was taken")
	}
}

func TestALeaseReplyTellsTheHolderWhenToRenew(t *testing.T) {
	p := DefaultPolicy()
	now := t0.Add(10 * time.Second)
	held := Lease{Band: Lead, State: Held, ExpiresAt: t0.Add(60 * time.Second)}
	r := NewLeaseReply(held, p, now)
	if r.RemainingS != 50 || r.RenewInS != 20 || r.YieldInS != nil {
		t.Fatalf("lead reply = %+v", r)
	}
	for _, band := range []Band{Scavenger, Idle} {
		held.Band = band
		if r := NewLeaseReply(held, p, now); r.RenewInS != 5 {
			t.Errorf("%v renews in %d s, want the notice of 5", band, r.RenewInS)
		}
	}
	held.State, held.YieldBy = Yielding, t0.Add(25*time.Second)
	if r := NewLeaseReply(held, p, now); r.YieldInS == nil || *r.YieldInS != 15 {
		t.Fatalf("a yielding reply = %+v", r)
	}
	// A grace that has passed reads as zero, never as a negative time.
	if r := NewLeaseReply(held, p, t0.Add(2*time.Minute)); *r.YieldInS != 0 || r.RemainingS != 0 {
		t.Fatalf("a late reply = %+v", r)
	}
}
