package allotment

import (
	"testing"
	"time"
)

// Each yield the ledger asks for is kept with who asked and why, so the
// next one can be traced to its waiter.
func TestAHoldRuleYieldRecordsTheWaiterAndTheLimit(t *testing.T) {
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:serve", Holder: "llama-server", Band: Scavenger})
	waiter := Claim{Owner: "local:drain", Holder: "pando-7", Band: Scavenger}
	fx := r.keep(1800*time.Second, []uint64{l.Token}, waiter)
	y, ok := find[FxYield](fx)
	if !ok {
		t.Fatal("no yield")
	}
	want := YieldRecord{At: r.now, GPU: "0", Token: l.Token, Owner: "local:serve", Holder: "llama-server", Band: Scavenger,
		Yield: YieldInterruptible, HeldS: 1800, WaiterOwner: "local:drain", WaiterHolder: "pando-7", WaiterBand: Scavenger,
		Rule: RuleHold, LimitS: 1800}
	if y.Why != want {
		t.Fatalf("effect record = %+v\nwant %+v", y.Why, want)
	}
	if got := r.s.Status(r.now).Yields; len(got) != 1 || got[0] != want {
		t.Fatalf("status yields = %+v", got)
	}
}

func TestAPreemptionRecordsTheHigherBand(t *testing.T) {
	r, victim := settled(t, Scavenger)
	r.queue(Claim{Owner: "local:payments", Holder: "tts", Band: Lead})
	got := r.s.Yields
	if len(got) != 1 {
		t.Fatalf("yields = %+v", got)
	}
	y := got[0]
	if y.Token != victim.Token || y.Rule != RulePreempt || y.WaiterBand != Lead || y.WaiterHolder != "tts" ||
		y.LimitS != 0 || y.HeldS != 40 {
		t.Fatalf("record = %+v", y)
	}
}

func TestTheRAMGuardRecordsNoWaiter(t *testing.T) {
	p := bandPolicy()
	p.Offered, p.MinRAMFreeMB = true, 2000
	r := newRun(t, p)
	r.step(EvObserve{GPU: "0", RAMFreeMB: 8000, RAMKnown: true})
	l := r.grant(Claim{Owner: "token:laptop", Band: Lead})
	r.step(EvObserve{GPU: "0", RAMFreeMB: 100, RAMKnown: true})
	r.step(EvRenew{Token: l.Token})
	got := r.s.Yields
	if len(got) != 1 || got[0].Rule != RuleLowRAM || got[0].WaiterOwner != "" || got[0].WaiterBand != BandUnset {
		t.Fatalf("yields = %+v", got)
	}
}

// The log keeps the last YieldLogKeep records and survives a restart.
func TestTheYieldLogIsBoundedAndPersisted(t *testing.T) {
	r := newRun(t, bandPolicy())
	for i := 0; i < YieldLogKeep+5; i++ {
		l := r.grant(Claim{Owner: "local:scav", Band: Scavenger})
		r.advance(40 * time.Second)
		r.queue(Claim{Owner: "local:lead", Band: Lead})
		r.step(EvRelease{Token: l.Token})
		// The lead now holds; let it go so the next scavenger is granted.
		for _, held := range r.s.Leases {
			r.step(EvRelease{Token: held.Token})
		}
	}
	if n := len(r.s.Yields); n != YieldLogKeep {
		t.Fatalf("%d records, want %d", n, YieldLogKeep)
	}
	b, err := r.s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	back, err := LoadState(b, r.s.Policy, r.s.Cards)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Yields) != YieldLogKeep || back.Yields[0] != r.s.Yields[0] || back.Yields[YieldLogKeep-1] != r.s.Yields[YieldLogKeep-1] {
		t.Fatalf("the log did not survive a restart: %d records", len(back.Yields))
	}
}

// A record reads as one line: when, who yields, for whom, and why.
func TestAYieldRecordReadsAsOneLine(t *testing.T) {
	at := time.Date(2026, 11, 21, 23, 40, 5, 0, time.UTC)
	hold := YieldRecord{At: at, GPU: "0", Token: 12, Owner: "local", Holder: "llama-server", Band: Scavenger, Yield: YieldInterruptible,
		HeldS: 7260, WaiterOwner: "local:drain", WaiterHolder: "pando-7", WaiterBand: Scavenger, Rule: RuleHold, LimitS: 1800}
	want := "2026-11-21T23:40:05Z gpu0 lease 12 local llama-server (scavenger, interruptible, held 2 h 1 m) asked to yield to local:drain pando-7 (scavenger): the hold rule, past its limit of 30 m"
	if got := hold.Line(); got != want {
		t.Fatalf("line = %q\nwant   %q", got, want)
	}
	pre := YieldRecord{At: at, GPU: "ram", Token: 3, Owner: "local", Band: Scavenger, Yield: YieldServe, HeldS: 45,
		WaiterOwner: "pane:w1:p2", WaiterBand: Lead, Rule: RulePreempt}
	want = "2026-11-21T23:40:05Z gpuram lease 3 local (scavenger, serve, held 45 s) asked to yield to pane:w1:p2 (lead): preempted by a higher band"
	if got := pre.Line(); got != want {
		t.Fatalf("line = %q\nwant   %q", got, want)
	}
	ram := YieldRecord{At: at, GPU: "0", Token: 4, Owner: "token:laptop", Band: Lead, Yield: YieldHold, HeldS: 600, Rule: RuleLowRAM}
	want = "2026-11-21T23:40:05Z gpu0 lease 4 token:laptop (lead, hold, held 10 m) asked to yield: the host ran short of RAM"
	if got := ram.Line(); got != want {
		t.Fatalf("line = %q\nwant   %q", got, want)
	}
}
