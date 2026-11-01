package allotment

import (
	"testing"
	"time"
)

// A waiter learns of its grant only when it repeats its claim. The live
// trial of 2026-11-10 showed a lead that started 10 and 15 s after the card
// was free, because it repeated at a holder's renew interval (20 s).
func TestAWaitingLeadOrInteractiveClaimRepeatsWithinTwoSeconds(t *testing.T) {
	p := DefaultPolicy()
	for _, b := range []Band{Interactive, Lead} {
		if got := p.WaitEvery(b); got > 2*time.Second || got < time.Second {
			t.Errorf("a waiting %v claim repeats every %v, want 1 to 2 s", b, got)
		}
	}
}

// The two lower bands keep the notice: they are not waited on by a person,
// and the board asked for the change in the two upper bands only.
func TestAWaitingScavengerOrIdleClaimRepeatsEveryNotice(t *testing.T) {
	p := DefaultPolicy()
	for _, b := range []Band{Scavenger, Idle} {
		if got := p.WaitEvery(b); got != p.Notice {
			t.Errorf("a waiting %v claim repeats every %v, want the notice %v", b, got, p.Notice)
		}
	}
}

// A waiter never repeats slower than a holder of its band renews, or its
// place could end before it asks again.
func TestAWaiterNeverRepeatsSlowerThanAHolderRenews(t *testing.T) {
	p := DefaultPolicy()
	p.TTL = 3 * time.Second
	for _, b := range []Band{Interactive, Lead, Scavenger, Idle} {
		if got, renew := p.WaitEvery(b), p.RenewEvery(b); got > renew {
			t.Errorf("a waiting %v claim repeats every %v, slower than the renew %v", b, got, renew)
		}
	}
}

// A holder's renew interval is not changed by this.
func TestAHolderStillRenewsAtAThirdOfTheTTL(t *testing.T) {
	p := DefaultPolicy()
	if got := p.RenewEvery(Lead); got != p.TTL/3 {
		t.Errorf("a lead holder renews every %v, want %v", got, p.TTL/3)
	}
}

// The box has one spinning disk, and a waiter now repeats every 2 s: a
// repeated claim must never ask for a write.
func TestARepeatedWaitingClaimEmitsNoPersist(t *testing.T) {
	r := newRun(t, DefaultPolicy())
	r.grant(Claim{Owner: "local", Holder: "a", Model: "m1"})
	r.step(EvClaim{Claim: Claim{Owner: "local", Holder: "b", Model: "m2"}})
	r.advance(2 * time.Second)
	fx := r.step(EvClaim{Claim: Claim{Owner: "local", Holder: "b", Model: "m2"}})
	if _, ok := find[FxQueue](fx); !ok {
		t.Fatalf("the repeated claim was not answered with its place: %#v", fx)
	}
	if _, ok := find[FxPersist](fx); ok {
		t.Errorf("a repeated waiting claim asked for a write: %#v", fx)
	}
}
