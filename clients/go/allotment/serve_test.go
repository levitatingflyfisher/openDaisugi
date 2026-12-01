package allotment

import (
	"encoding/json"
	"testing"
	"time"
)

const inklingURL = "http://127.0.0.1:8091"

func serving(band Band) Claim {
	return Claim{Owner: "local:serve", Holder: "llama-server", Band: band, VRAMMB: 9000, Yield: YieldServe, Serves: inklingURL}
}

// A model server holds the card for as long as it runs. A waiter of its
// own band never makes it yield, however long it has held.
func TestAServingLeaseIsNeverAskedByAWaiterOfItsOwnBand(t *testing.T) {
	for _, band := range []Band{Lead, Scavenger, Idle} {
		r := newRun(t, bandPolicy())
		l := r.grant(serving(band))
		waiter := Claim{Owner: "local:drain", Holder: "pando", Band: band}
		if fx := r.keep(6*time.Hour, []uint64{l.Token}, waiter); has[FxYield](fx) {
			t.Errorf("%v: a serving lease yielded to a waiter of its own band", band)
		}
	}
}

// A floored scavenger gets a turn from a lead that holds past max_hold,
// but not from a lead that serves.
func TestAServingLeadOwesAFlooredScavengerNoTurn(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(serving(Lead))
	waiter := Claim{Owner: "local:scav", Band: Scavenger}
	if fx := r.keep(6*time.Hour, []uint64{l.Token}, waiter); has[FxYield](fx) {
		t.Fatal("a serving lead yielded to a floored scavenger")
	}
}

// A higher band still preempts a serving lease, at once and with no
// cooperation, as it preempts any lease below it.
func TestAHigherBandPreemptsAServingLease(t *testing.T) {
	for _, by := range []Band{Lead, Interactive} {
		r := newRun(t, bandPolicy())
		l := r.grant(serving(Scavenger))
		r.keep(3*time.Hour, []uint64{l.Token})
		fx := r.claim(Claim{Owner: ownerFor(by, "payments"), Holder: "payments", Band: by})
		y, ok := find[FxYield](fx)
		if !ok || y.Token != l.Token {
			t.Fatalf("%v: effects = %#v", by, fx)
		}
		if got := leaseOf(t, r.s, l.Token); got.Cooperative {
			t.Fatalf("%v: a preempted serving lease is marked cooperative", by)
		}
	}
}

// Admission takes a serving claim with no estimate cap: a server has no
// planned end, so any estimate it gives is dropped with no note.
func TestAdmissionTakesAServingClaimAndDropsItsEstimate(t *testing.T) {
	c := serving(Scavenger)
	c.EstimateS = 14400
	got, notes, refuse := admit(bandPolicy(), c)
	if refuse != nil || len(notes) != 0 || got.Yield != YieldServe || got.EstimateS != 0 || got.Serves != inklingURL {
		t.Fatalf("admit = %+v %v %v", got, notes, refuse)
	}
	// A serving claim must name what it serves.
	c.Serves = ""
	if _, _, refuse := admit(bandPolicy(), c); refuse == nil || refuse.Code != CodeBadClaim {
		t.Fatalf("a serving claim with no endpoint was taken: %v", refuse)
	}
	// Only a serving claim may name an endpoint.
	c = Claim{Owner: "local:x", Band: Lead, Serves: inklingURL}
	if _, _, refuse := admit(bandPolicy(), c); refuse == nil || refuse.Code != CodeBadClaim {
		t.Fatalf("a claim that does not serve named an endpoint: %v", refuse)
	}
}

// The status shows when a serving lease is next free: it is not known,
// since only a higher band ends it. Its endpoint travels with it.
func TestTheStatusOfAServingLease(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(serving(Scavenger))
	r.keep(time.Hour, []uint64{l.Token}, Claim{Owner: "local:drain", Band: Scavenger})
	st := r.s.Status(r.now)
	c := st.Cards[0]
	if c.NextReleaseS != nil {
		t.Fatalf("next release = %d (%s), want not known", *c.NextReleaseS, c.NextReleaseWhy)
	}
	if len(c.Leases) != 1 || c.Leases[0].Serves != inklingURL || c.Leases[0].Yield != YieldServe {
		t.Fatalf("leases = %+v", c.Leases)
	}
}

// The endpoint of a serving claim reaches the lease through the wire and
// the queue.
func TestTheServedEndpointCrossesTheWireAndTheQueue(t *testing.T) {
	var req ClaimRequest
	if err := json.Unmarshal([]byte(`{"band":"scavenger","yield":"serve","serves":"`+inklingURL+`"}`), &req); err != nil {
		t.Fatal(err)
	}
	c, err := req.Claim("local:serve")
	if err != nil || c.Serves != inklingURL || c.Yield != YieldServe {
		t.Fatalf("claim = %+v, %v", c, err)
	}
	r := newRun(t, bandPolicy())
	r.grant(Claim{Owner: "local:lead", Band: Lead})
	q := r.queue(serving(Scavenger))
	if q.Entry.Serves != inklingURL {
		t.Fatalf("entry = %+v", q.Entry)
	}
}

// ServedBy finds the lease or the waiting claim of a server on an
// endpoint, by scheme, host and port.
func TestServedByFindsAServerOnTheEndpoint(t *testing.T) {
	r := newRun(t, bandPolicy())
	if r.s.Status(r.now).ServedBy(inklingURL + "/v1") {
		t.Fatal("served with no server")
	}
	l := r.grant(serving(Scavenger))
	st := r.s.Status(r.now)
	if !st.ServedBy("http://localhost:8091/v1/chat/completions") || st.ServedBy("http://127.0.0.1:11435") {
		t.Fatal("ServedBy does not match by endpoint")
	}
	// A server that waits for the card still serves its endpoint: a caller
	// must not claim ahead of it.
	r.step(EvRelease{Token: l.Token})
	r.grant(Claim{Owner: "local:lead", Band: Lead})
	r.queue(serving(Scavenger))
	if !r.s.Status(r.now).ServedBy(inklingURL) {
		t.Fatal("a queued server does not serve its endpoint")
	}
}
