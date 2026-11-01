package allotment

import (
	"context"
	"strings"
	"testing"
)

// The owner's ruling of 10 November 2026: more than one heavy job may
// run at a time, but RAM must be managed. Memory is a card named "ram"
// whose size is the budget, so several grants share it by size.

func ramCard(budgetMB int) Card {
	return Card{Host: "box", GPU: RAMCard, Backend: BackendRAM, VRAMTotalMB: budgetMB}
}

func ramClaim(holder string, mb int) Claim {
	return Claim{Owner: Owner("pane:w1:p" + holder), Holder: holder, GPU: RAMCard, VRAMMB: mb}
}

func TestHeavyJobsRunTogetherWhileTheirGrantsFitTheBudget(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	a := r.grant(ramClaim("1", 5000))
	b := r.grant(ramClaim("2", 5000))
	if a.Token == b.Token {
		t.Fatal("two jobs share one lease")
	}
	// The third does not fit 12000, so it waits. Nothing is asked to yield.
	q := r.queue(ramClaim("3", 5000))
	if q.Position != 1 {
		t.Fatalf("the third job is at place %d", q.Position)
	}
	// One job ends, and the waiter is granted when it claims again.
	r.step(EvRelease{Token: a.Token})
	if c := r.grant(ramClaim("3", 5000)); c.GPU != RAMCard {
		t.Fatalf("the third job got %+v", c)
	}
}

func TestAClaimThatNamesNoCardStillMeansTheGraphicsCard(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(12000))
	l := r.grant(Claim{Owner: "pane:w1:p1", Holder: "bench", Model: "m"})
	if l.GPU != "0" {
		t.Fatalf("a claim with no card went to %q; the ram card must not take the old default", l.GPU)
	}
	// With two graphics cards an empty name is still refused.
	two := newRun(t, DefaultPolicy(), boxCard(), Card{Host: "box", GPU: "1", Backend: "ollama", VRAMTotalMB: cardMB}, ramCard(12000))
	if _, ok := find[FxRefuse](two.claim(Claim{Owner: "pane:w1:p1", Holder: "bench"})); !ok {
		t.Fatal("an empty card name was taken with two graphics cards")
	}
}

func TestAGrantWaitsWhileTheMachineHasLessFreeThanTheGrantAndTheReserve(t *testing.T) {
	p := DefaultPolicy()
	p.RAMReserveMB = 6000
	r := newRun(t, p, boxCard(), ramCard(20000))
	// 9000 free: a 5000 grant would leave 4000, under the reserve.
	r.step(EvObserve{RAMFreeMB: 9000, RAMKnown: true})
	r.queue(ramClaim("1", 5000))
	// The graphics card is not held up by it.
	r.grant(Claim{Owner: "pane:w1:p9", Holder: "bench", GPU: "0", Model: "m"})
	r.step(EvObserve{RAMFreeMB: 11000, RAMKnown: true})
	r.grant(ramClaim("1", 5000))
}

func TestWhenFreeMemoryCannotBeReadTheBudgetAloneDecides(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(8000))
	r.grant(ramClaim("1", 5000))
	r.queue(ramClaim("2", 5000))
}

func TestARemoteOwnerCannotClaimThisMachinesMemory(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	r.step(EvObserve{RAMFreeMB: 30000, RAMKnown: true})
	fx := r.claim(Claim{Owner: "token:laptop", Holder: "x", GPU: RAMCard, VRAMMB: 1000})
	ref, ok := find[FxRefuse](fx)
	if !ok || ref.Code != CodeNotOffered {
		t.Fatalf("a remote claim on ram: %#v", fx)
	}
}

func TestAMemoryClaimMustSayHowMuch(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	ref, ok := find[FxRefuse](r.claim(ramClaim("1", 0)))
	if !ok || ref.Code != CodeBadClaim || !strings.Contains(ref.Message, "how much") {
		t.Fatalf("a ram claim with no size: %+v, %v", ref, ok)
	}
}

func TestTheRAMBackendHasNothingToUnload(t *testing.T) {
	b, err := BackendFor(BackendRAM)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Release(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Resident(context.Background(), ""); err != nil || len(got) != 0 {
		t.Fatalf("Resident = %v, %v", got, err)
	}
}

func TestThePolicyReadsTheMemoryBudgetAndReserve(t *testing.T) {
	c, err := ParseConfig([]byte(`{"ram_budget_mb": 20000, "ram_reserve_mb": 6000}`))
	if err != nil || c.Policy.RAMBudgetMB != 20000 || c.Policy.RAMReserveMB != 6000 {
		t.Fatalf("policy = %+v, err = %v", c.Policy, err)
	}
	if d := DefaultPolicy(); d.RAMBudgetMB != 0 || d.RAMReserveMB != 6000 {
		t.Fatalf("defaults: budget %d reserve %d", d.RAMBudgetMB, d.RAMReserveMB)
	}
	if _, err := ParseConfig([]byte(`{"ram_budget_mb": -1}`)); err == nil {
		t.Fatal("a negative budget was taken")
	}
}

// The memory card has no backend to observe, so a model a ram lease named
// stayed as its "reported" resident for good: the status showed
// gemma3:4b loaded and unleased on the ram card on 14 Nov, with nothing
// loaded at all, and every claimant was told to unload it. A job frees
// its memory by ending; the ram card never keeps a reported model.
func ramCardStatus(t *testing.T, s State) CardStatus {
	t.Helper()
	for _, c := range s.Status(t0).Cards {
		if c.GPU == RAMCard {
			return c
		}
	}
	t.Fatal("no ram card in the status")
	return CardStatus{}
}

func TestARamLeaseThatNamesAModelLeavesNoReportBehind(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	c := ramClaim("1", 8192)
	c.Model = "gemma3:4b"
	l := r.grant(c)
	if got := ramCardStatus(t, r.s); len(got.Loaded) != 0 {
		t.Fatalf("while held, the ram card shows %v loaded", got.Loaded)
	}
	r.step(EvRelease{Token: l.Token})
	got := ramCardStatus(t, r.s)
	if len(got.Loaded) != 0 || len(got.Unleased) != 0 {
		t.Fatalf("after the release the ram card shows %v loaded, %v unleased", got.Loaded, got.Unleased)
	}
	// The graphics card keeps its reports: there a model outlives its lease.
	g := r.grant(Claim{Owner: "pane:w1:p1", Holder: "bench", Model: "m", VRAMMB: 4000})
	r.step(EvRelease{Token: g.Token})
	if loaded, _ := r.s.resident("0"); len(loaded) != 1 || loaded[0].Model != "m" {
		t.Fatalf("the graphics card lost its report: %v", loaded)
	}
}

func TestAReportOnTheRamCardInALedgerFileIsIgnored(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	r.s.cardState(RAMCard).Reported = []Loaded{{Model: "gemma3:4b", VRAMMB: 8192}}
	b, err := r.s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	back, err := LoadState(b, r.s.Policy, r.s.Cards)
	if err != nil {
		t.Fatal(err)
	}
	if got := ramCardStatus(t, back); len(got.Loaded) != 0 || len(got.Unleased) != 0 {
		t.Fatalf("a report on the ram card from the file shows %v loaded, %v unleased", got.Loaded, got.Unleased)
	}
}
