package allotment

import (
	"testing"
	"time"
)

func TestReleaseFreesTheCard(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a", Model: "gemma"})
	fx := r.step(EvRelease{Token: l.Token})
	if len(r.s.Leases) != 0 {
		t.Fatal("the lease outlived its release")
	}
	if !has[FxPersist](fx) || !has[FxNotify](fx) {
		t.Fatalf("a release emitted %#v", fx)
	}
	r.grant(Claim{Owner: "local:b", Model: "granite"})
}

func TestAReleaseGrantsTheHeadOfTheQueue(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a", Model: "gemma"})
	r.queue(Claim{Owner: "local:b", Model: "granite"})
	fx := r.step(EvRelease{Token: l.Token})
	g, ok := find[FxGrant](fx)
	if !ok || g.Lease.Owner != "local:b" {
		t.Fatalf("effects = %#v", fx)
	}
	if len(r.s.Queue) != 0 || len(r.s.Leases) != 1 {
		t.Fatalf("queue %d, leases %d", len(r.s.Queue), len(r.s.Leases))
	}
	// The waiter repeats its claim and finds its lease.
	again := r.grant(Claim{Owner: "local:b", Model: "granite"})
	if again.Token != g.Lease.Token {
		t.Fatalf("the waiter's next claim got token %d, the grant was %d", again.Token, g.Lease.Token)
	}
}

func TestReleaseUnloadsWhenTheNextGrantWantsAnotherModel(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a", Model: "gemma"})
	r.queue(Claim{Owner: "local:b", Model: "granite"})
	fx := r.step(EvRelease{Token: l.Token})
	u, ok := find[FxUnload](fx)
	if !ok || u.GPU != "0" || u.Model != "gemma" {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestReleaseKeepsTheModelWhenTheNextGrantWantsIt(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a", Model: "gemma"})
	r.queue(Claim{Owner: "local:b", Model: "gemma"})
	fx := r.step(EvRelease{Token: l.Token})
	if has[FxUnload](fx) {
		t.Fatalf("a release unloaded the model the next holder wants: %#v", fx)
	}
}

// With nobody waiting the model stays warm for the next task.
func TestReleaseKeepsTheModelWhenNobodyWaits(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	l := r.grant(Claim{Owner: "local:a", Model: "gemma"})
	if fx := r.step(EvRelease{Token: l.Token}); has[FxUnload](fx) {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestReleaseKeepsAModelAnotherLeaseStillUses(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	a := r.grant(Claim{Owner: "local:a", Model: "gemma", VRAMMB: 5000})
	r.grant(Claim{Owner: "local:b", Model: "gemma", VRAMMB: 5000})
	r.queue(Claim{Owner: "local:c", Model: "granite", VRAMMB: 8000})
	if fx := r.step(EvRelease{Token: a.Token}); has[FxUnload](fx) {
		t.Fatalf("a release unloaded a model another lease holds: %#v", fx)
	}
}

// I2: a release with a token that names no live lease produces no
// unload, so a late holder cannot unload the next holder's model.
func TestAStaleTokenNeverUnloads(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	old := r.grant(Claim{Owner: "local:a", Model: "gemma"})
	r.queue(Claim{Owner: "local:b", Model: "gemma"})
	r.queue(Claim{Owner: "local:c", Model: "granite"})
	r.advance(61 * time.Second) // local:a died; its lease and both waiters ran out
	b := r.grant(Claim{Owner: "local:b", Model: "gemma"})
	r.queue(Claim{Owner: "local:c", Model: "granite"})
	fx := r.step(EvRelease{Token: old.Token})
	if has[FxUnload](fx) {
		t.Fatalf("a stale release produced an unload: %#v", fx)
	}
	if len(r.s.Leases) != 1 || r.s.Leases[0].Token != b.Token {
		t.Fatalf("a stale release changed the leases: %+v", r.s.Leases)
	}
}

// A late release after an expiry is normal. It is not a refusal.
func TestReleaseOfAnUnknownTokenIsNotARefusal(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	fx := r.step(EvRelease{Token: 42})
	if len(fx) != 0 {
		t.Fatalf("effects = %#v", fx)
	}
}

func TestAnExpiryGrantsTheHeadOfTheQueue(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local:a"})
	r.advance(45 * time.Second)
	r.queue(Claim{Owner: "local:b"})
	r.advance(15 * time.Second) // local:a never renewed
	fx := r.step(EvTick{})
	if g, ok := find[FxGrant](fx); !ok || g.Lease.Owner != "local:b" {
		t.Fatalf("effects = %#v", fx)
	}
}
