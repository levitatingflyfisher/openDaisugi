package allotment

import (
	"testing"
	"time"
)

func ram(mb int) EvObserve { return EvObserve{RAMFreeMB: mb, RAMKnown: true} }

var remoteClaim = Claim{Owner: "token:box", Holder: "router", Model: "phi", VRAMMB: 4000}

func TestATokenClaimIsGrantedOnAnOfferedCardWithFreeRAM(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.step(ram(8000))
	l := r.grant(remoteClaim)
	// The remote ceiling of the default policy is scavenger.
	if l.Band != Scavenger || l.Owner != "token:box" {
		t.Fatalf("lease = %+v", l)
	}
}

func TestATokenClaimIsRefusedWhenNotOffered(t *testing.T) {
	p := DefaultPolicy()
	p.Offered = false
	r := newRun(t, p)
	r.step(ram(8000))
	fx := r.claim(remoteClaim)
	if f, ok := find[FxRefuse](fx); !ok || f.Code != CodeNotOffered {
		t.Fatalf("effects = %#v", fx)
	}
	if len(r.s.Queue)+len(r.s.Leases) != 0 {
		t.Fatal("a refused claim left something in the ledger")
	}
	// The machine's own callers are untouched.
	r.grant(Claim{Owner: "local:pando"})
}

func TestATokenClaimIsRefusedUnderLowRAM(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.step(ram(4095))
	fx := r.claim(remoteClaim)
	if f, ok := find[FxRefuse](fx); !ok || f.Code != CodeLowRAM {
		t.Fatalf("effects = %#v", fx)
	}
	r.step(ram(4096))
	r.grant(remoteClaim)
}

// The guard protects the machine's owner, so it fails closed.
func TestATokenClaimIsRefusedWhenRAMIsNotKnown(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	fx := r.claim(remoteClaim) // no observation yet
	if f, ok := find[FxRefuse](fx); !ok || f.Code != CodeLowRAM {
		t.Fatalf("effects = %#v", fx)
	}
	r.step(ram(8000))
	r.step(EvObserve{RAMKnown: false})
	fx = r.claim(remoteClaim)
	if f, ok := find[FxRefuse](fx); !ok || f.Code != CodeLowRAM {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestALocalClaimIgnoresTheRAMGuard(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.step(ram(100))
	r.grant(Claim{Owner: "local:pando"})
	n := newRun(t, DefaultPolicy()) // free RAM never observed
	n.grant(Claim{Owner: "pane:w1:p1"})
}

// I4, cause (c): the RAM guard of the host asks a remote lease to
// yield, with the grace of its band.
func TestRenewOfATokenLeaseUnderLowRAMStartsAYield(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.step(ram(8000))
	l := r.grant(remoteClaim)
	r.advance(20 * time.Second)
	if fx := r.step(EvRenew{Token: l.Token}); has[FxYield](fx) {
		t.Fatal("a remote lease was asked to yield with free RAM")
	}
	r.step(ram(2000))
	fx := r.step(EvRenew{Token: l.Token})
	y, ok := find[FxYield](fx)
	if !ok || y.Token != l.Token || !y.By.Equal(r.now.Add(30*time.Second)) {
		t.Fatalf("effects = %#v", fx)
	}
	got, ok := find[FxRenewed](fx)
	if !ok || got.Lease.State != Yielding || got.Lease.Cooperative {
		t.Fatalf("the renew did not carry a forced yield: %#v", fx)
	}
	// It is not asked twice.
	r.advance(5 * time.Second)
	if fx := r.step(EvRenew{Token: l.Token}); has[FxYield](fx) {
		t.Fatal("a yielding remote lease was asked again")
	}
}

func TestRenewOfALocalLeaseUnderLowRAMChangesNothing(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:pando"})
	r.step(ram(100))
	r.advance(20 * time.Second)
	fx := r.step(EvRenew{Token: l.Token})
	if has[FxYield](fx) {
		t.Fatalf("a local lease was asked to yield for the host's RAM: %#v", fx)
	}
}

func TestAQueuedTokenClaimIsRefusedWhenRAMFalls(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.step(ram(8000))
	r.grant(Claim{Owner: "local:lead"})
	r.queue(remoteClaim)
	r.step(ram(1000))
	// Repeating the claim to keep its place now meets the guard.
	fx := r.claim(remoteClaim)
	if f, ok := find[FxRefuse](fx); !ok || f.Code != CodeLowRAM {
		t.Fatalf("effects = %#v", fx)
	}
	if len(r.s.Queue) != 0 {
		t.Fatal("a remote claim kept its place under low RAM")
	}
}
