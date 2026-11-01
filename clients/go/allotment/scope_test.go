package allotment

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// scope.join (ADR-0034, agreed with the pane sandbox's owner, 14 Nov): a
// sandboxed pane asks the server to put its process in a memory scope
// capped at its lease's grant. The ledger answers three things: what a
// lease grants, if it is a memory lease; the mark that it has a scope,
// once; and which scopes lost their lease after a step.

func TestAMemoryLeaseIsFoundWithItsGrant(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	l := r.grant(ramClaim("1", 5000))
	got, err := r.s.MemoryLease(l.Token)
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != l.Token || got.VRAMMB != 5000 || got.Epoch != l.Epoch || got.Owner != l.Owner {
		t.Fatalf("the lease found is %+v, want %+v", got, l)
	}
}

func TestAGraphicsLeaseIsNoMemoryLease(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	l := r.grant(Claim{Owner: "pane:w1:p1", Holder: "bench", Model: "m", VRAMMB: 4000})
	_, err := r.s.MemoryLease(l.Token)
	if err == nil || !strings.Contains(err.Error(), "is not a memory lease") {
		t.Fatalf("a graphics lease gave %v; its size must never become a memory cap", err)
	}
}

func TestAnUnknownTokenIsNoLease(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	_, err := r.s.MemoryLease(99)
	if err == nil || !strings.Contains(err.Error(), "lease 99 is gone") {
		t.Fatalf("an unknown token gave %v", err)
	}
}

func TestALeaseTakesOneScopeOnly(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	l := r.grant(ramClaim("1", 5000))
	before := r.s
	next, err := r.s.WithScope(l.Token, "allot-1-1.scope")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := next.MemoryLease(l.Token); got.Scope != "allot-1-1.scope" {
		t.Fatalf("the scope was not marked: %+v", got)
	}
	// The state is a value: the one before the mark is unchanged.
	if got, _ := before.MemoryLease(l.Token); got.Scope != "" {
		t.Fatal("WithScope changed the state it was called on")
	}
	if _, err := next.WithScope(l.Token, "allot-1-1.scope"); err == nil ||
		!strings.Contains(err.Error(), "has a scope already") {
		t.Fatalf("a second join gave %v; two scopes would double the grant", err)
	}
}

func TestOnlyALiveMemoryLeaseTakesAScope(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	g := r.grant(Claim{Owner: "pane:w1:p1", Holder: "bench", Model: "m", VRAMMB: 4000})
	if _, err := r.s.WithScope(g.Token, "u.scope"); err == nil {
		t.Fatal("a graphics lease took a scope")
	}
	if _, err := r.s.WithScope(77, "u.scope"); err == nil {
		t.Fatal("an unknown token took a scope")
	}
}

func TestTheMarkIsKeptInTheLedgerFile(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	l := r.grant(ramClaim("1", 5000))
	s, err := r.s.WithScope(l.Token, "allot-1-1.scope")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	back, err := LoadState(b, s.Policy, s.Cards)
	if err != nil {
		t.Fatal(err)
	}
	// A server that restarts must not let a lease join twice.
	if _, err := back.WithScope(l.Token, "allot-1-1.scope"); err == nil {
		t.Fatal("the mark was lost in the ledger file")
	}
}

func TestAScopeEndsWithItsLease(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	a := r.grant(ramClaim("1", 5000))
	b := r.grant(ramClaim("2", 5000))
	c := r.grant(ramClaim("3", 1000))
	var err error
	for _, x := range []struct {
		tok  uint64
		unit string
	}{{a.Token, "ua.scope"}, {b.Token, "ub.scope"}} {
		if r.s, err = r.s.WithScope(x.tok, x.unit); err != nil {
			t.Fatal(err)
		}
	}
	prev := r.s
	r.step(EvRelease{Token: a.Token})
	r.step(EvRelease{Token: c.Token})
	if got := ScopesEnded(prev, r.s); !slices.Equal(got, []string{"ua.scope"}) {
		t.Fatalf("after a release the ended scopes are %v, want [ua.scope]", got)
	}
	// A lease that runs out ends its scope too.
	prev = r.s
	r.advance(24 * time.Hour)
	r.step(EvTick{})
	if got := ScopesEnded(prev, r.s); !slices.Equal(got, []string{"ub.scope"}) {
		t.Fatalf("after the lease ran out the ended scopes are %v, want [ub.scope]", got)
	}
	if got := ScopesEnded(r.s, r.s); len(got) != 0 {
		t.Fatalf("a step that ends nothing ended %v", got)
	}
}
