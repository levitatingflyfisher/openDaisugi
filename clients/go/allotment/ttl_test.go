package allotment

import (
	"reflect"
	"testing"
	"time"
)

func TestRenewExtendsTheTTL(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local"})
	r.advance(50 * time.Second)
	fx := r.step(EvRenew{Token: l.Token})
	got, ok := find[FxRenewed](fx)
	if !ok {
		t.Fatalf("effects = %#v", fx)
	}
	if !got.Lease.ExpiresAt.Equal(t0.Add(110*time.Second)) || got.Lease.State != Held {
		t.Errorf("lease after renew = %+v", got.Lease)
	}
	// It is still there a full TTL after the first one would have ended.
	r.advance(50 * time.Second)
	r.step(EvTick{})
	if len(r.s.Leases) != 1 {
		t.Fatal("a renewed lease expired")
	}
}

// The box has one spinning disk: a renew must never ask for a write.
func TestARenewEmitsNoPersist(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local"})
	r.advance(10 * time.Second)
	fx := r.step(EvRenew{Token: l.Token})
	if has[FxPersist](fx) || has[FxNotify](fx) {
		t.Fatalf("a renew emitted %#v", fx)
	}
}

func TestAnUnrenewedLeaseExpiresOnATick(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local"})
	r.advance(59 * time.Second)
	if fx := r.step(EvTick{}); len(fx) != 0 || len(r.s.Leases) != 1 {
		t.Fatalf("before the TTL: effects %#v, %d leases", fx, len(r.s.Leases))
	}
	r.advance(time.Second)
	fx := r.step(EvTick{})
	if len(r.s.Leases) != 0 {
		t.Fatal("the lease outlived its TTL")
	}
	if !has[FxPersist](fx) || !has[FxNotify](fx) {
		t.Fatalf("an expiry emitted %#v", fx)
	}
}

func TestRenewAfterExpiryIsLeaseLost(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local"})
	r.advance(61 * time.Second)
	fx := r.step(EvRenew{Token: l.Token})
	if lost, ok := find[FxLeaseLost](fx); !ok || lost.Token != l.Token {
		t.Fatalf("effects = %#v", fx)
	}
	if has[FxRenewed](fx) {
		t.Fatal("an expired lease was renewed")
	}
}

// I2: a renew with a token that names no live lease changes no lease.
func TestRenewWithAnUnknownTokenIsLeaseLostAndChangesNothing(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local"})
	r.advance(time.Second)
	before := cloneForTest(r.s)
	fx := r.step(EvRenew{Token: 99})
	if !has[FxLeaseLost](fx) {
		t.Fatalf("effects = %#v", fx)
	}
	if !reflect.DeepEqual(r.s.Leases, before.Leases) {
		t.Fatalf("a stale renew changed the leases:\n%+v\n%+v", r.s.Leases, before.Leases)
	}
}

func TestAnUnrenewedQueueEntryDropsOut(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	holder := r.grant(Claim{Owner: "local:a"})
	r.queue(Claim{Owner: "local:b"})
	r.advance(30 * time.Second)
	r.step(EvRenew{Token: holder.Token})
	r.advance(31 * time.Second) // the waiter never repeated its claim
	fx := r.step(EvRenew{Token: holder.Token})
	if len(r.s.Queue) != 0 {
		t.Fatal("a dead waiter kept its place")
	}
	if !has[FxNotify](fx) {
		t.Fatalf("a dropped waiter emitted %#v", fx)
	}
}

func TestRepeatingAQueuedClaimKeepsItAlive(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	holder := r.grant(Claim{Owner: "local:a"})
	first := r.queue(Claim{Owner: "local:b"})
	for i := 0; i < 5; i++ {
		r.advance(20 * time.Second)
		r.step(EvRenew{Token: holder.Token})
		again := r.queue(Claim{Owner: "local:b"})
		if again.Entry.Seq != first.Entry.Seq || !again.Entry.EnqueuedAt.Equal(t0) {
			t.Fatalf("a repeated claim lost its place: %+v", again.Entry)
		}
	}
	if len(r.s.Queue) != 1 {
		t.Fatalf("the queue holds %d entries", len(r.s.Queue))
	}
}

func TestATickWithNothingDueEmitsNothing(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	if fx := r.step(EvTick{}); len(fx) != 0 {
		t.Fatalf("a tick on an empty ledger emitted %#v", fx)
	}
	r.grant(Claim{Owner: "local"})
	r.advance(time.Second)
	if fx := r.step(EvTick{}); len(fx) != 0 {
		t.Fatalf("a tick with nothing due emitted %#v", fx)
	}
}
