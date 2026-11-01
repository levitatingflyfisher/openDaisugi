package allotment

import (
	"bytes"
	"reflect"
	"testing"
	"time"
)

// busy is a ledger with a lease, a waiter, usage, a switch cost and a
// resident record.
func busy(t *testing.T) *run {
	t.Helper()
	r := newRun(t, bandPolicy())
	l := r.grant(Claim{Owner: "local:lead", Holder: "bench", Band: Lead, Model: "granite", EstimateS: 2400, DueIn: time.Hour})
	r.advance(20 * time.Second)
	r.step(EvRenew{Token: l.Token, LoadS: 41})
	r.queue(Claim{Owner: "local:pando", Holder: "follower", Band: Scavenger, Model: "gemma", VRAMMB: 6870})
	return r
}

func reload(t *testing.T, s State) State {
	t.Helper()
	b, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(b, s.Policy, s.Cards)
	if err != nil {
		t.Fatalf("LoadState: %v\n%s", err, b)
	}
	return got
}

func TestSnapshotRoundTripKeepsLeasesQueueUsageSwitchCostsAndResident(t *testing.T) {
	r := busy(t)
	got := reload(t, r.s)
	for _, c := range []struct {
		name      string
		got, want any
	}{
		{"leases", got.Leases, r.s.Leases},
		{"queue", got.Queue, r.s.Queue},
		{"usage", got.Usage, r.s.Usage},
		{"usage time", got.UsageAt, r.s.UsageAt},
		{"switch costs", got.SwitchCosts, r.s.SwitchCosts},
		{"card states", got.CardStates, r.s.CardStates},
		{"epoch", got.Epoch, r.s.Epoch},
		{"next token", got.NextToken, r.s.NextToken},
		{"next seq", got.NextSeq, r.s.NextSeq},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, c.got, c.want)
		}
	}
	if len(got.Leases) != 1 || len(got.Queue) != 1 || len(got.Usage) == 0 || len(got.SwitchCosts) != 1 {
		t.Fatalf("the fixture is too thin to prove anything: %+v", got)
	}
}

// I8: after a start, the epoch is above any epoch in the file.
func TestArbiterStartRaisesTheEpochAboveTheFile(t *testing.T) {
	r := busy(t)
	for i := uint64(1); i <= 3; i++ {
		r.s = reload(t, r.s)
		r.advance(time.Second)
		fx := r.step(EvArbiterStart{})
		if r.s.Epoch != i {
			t.Fatalf("after start %d the epoch is %d", i, r.s.Epoch)
		}
		if !has[FxPersist](fx) {
			t.Fatal("a start must write the new epoch")
		}
	}
}

// I8: after a start, every lease expires in the future. The arbiter was
// down for ten minutes, ten times the TTL: a live holder must get the
// chance to renew.
func TestArbiterStartGivesEveryLeaseAFreshTTL(t *testing.T) {
	r := busy(t)
	r.s = reload(t, r.s)
	r.advance(10 * time.Minute)
	r.step(EvArbiterStart{})
	if len(r.s.Leases) != 1 || len(r.s.Queue) != 1 {
		t.Fatalf("the restart lost a lease or a waiter: %d leases, %d waiters", len(r.s.Leases), len(r.s.Queue))
	}
	want := r.now.Add(60 * time.Second)
	if !r.s.Leases[0].ExpiresAt.Equal(want) || !r.s.Queue[0].ExpiresAt.Equal(want) {
		t.Fatalf("expires: lease %v, waiter %v, want %v", r.s.Leases[0].ExpiresAt, r.s.Queue[0].ExpiresAt, want)
	}
	// A dead holder still clears, one TTL after the start.
	r.advance(60 * time.Second)
	r.step(EvTick{})
	if len(r.s.Leases) != 0 {
		t.Fatal("a holder that never renewed after the restart kept its lease")
	}
}

func TestDowntimeIsNotChargedAsUsage(t *testing.T) {
	r := busy(t)
	before := r.s.usageOf("local:lead")
	r.s = reload(t, r.s)
	r.advance(10 * time.Minute)
	r.step(EvArbiterStart{})
	if got := r.s.usageOf("local:lead"); got > before {
		t.Fatalf("usage rose from %v to %v while the arbiter was down", before, got)
	}
}

func TestTokensKeepRisingAcrossAStart(t *testing.T) {
	r := busy(t)
	old := r.s.Leases[0].Token
	r.s = reload(t, r.s)
	r.advance(time.Second)
	r.step(EvArbiterStart{})
	fx := r.step(EvRelease{Token: old})
	g, ok := find[FxGrant](fx)
	if !ok || g.Lease.Token <= old {
		t.Fatalf("after a restart the next token is not above %d: %#v", old, fx)
	}
	if g.Lease.Epoch != 1 {
		t.Fatalf("the new lease carries epoch %d, want 1", g.Lease.Epoch)
	}
}

func TestLoadOfBadBytesIsAnError(t *testing.T) {
	for name, b := range map[string]string{
		"empty":         "",
		"not json":      "ledger",
		"wrong version": `{"v": 99}`,
		"no version":    `{"leases": []}`,
		"unknown field": `{"v": 1, "surprise": true}`,
		"bad band":      `{"v": 1, "leases": [{"token": 1, "gpu": "0", "owner": "local", "band": "boss"}]}`,
	} {
		if _, err := LoadState([]byte(b), DefaultPolicy(), []Card{boxCard()}); err == nil {
			t.Errorf("%s: LoadState took it", name)
		}
	}
}

func TestLoadDropsALeaseOnACardThatIsGone(t *testing.T) {
	two := newRun(t, DefaultPolicy(), boxCard(), Card{Host: "box", GPU: "1", VRAMTotalMB: 6000})
	two.grant(Claim{Owner: "local:a", GPU: "0"})
	two.grant(Claim{Owner: "local:b", GPU: "1", Model: "phi"})
	two.queue(Claim{Owner: "local:c", GPU: "1"})
	b, err := two.s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(b, DefaultPolicy(), []Card{boxCard()}) // card 1 was removed
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Leases) != 1 || got.Leases[0].GPU != "0" || len(got.Queue) != 0 || len(got.CardStates) != 0 {
		t.Fatalf("leases %+v, queue %+v, cards %+v", got.Leases, got.Queue, got.CardStates)
	}
	if got.NextToken != two.s.NextToken {
		t.Fatal("dropping a lease must not move the next token back")
	}
}

func TestTheSnapshotIsStableBytes(t *testing.T) {
	r := busy(t)
	a, err := r.s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := reload(t, r.s).Snapshot()
	if !bytes.Equal(a, b) {
		t.Fatalf("a snapshot of a loaded snapshot differs:\n%s\n%s", a, b)
	}
	if !bytes.HasSuffix(a, []byte("\n")) {
		t.Fatal("the file must end in a newline")
	}
}

// What the backend had loaded before the restart is not known after it.
func TestAnObservationDoesNotSurviveARestart(t *testing.T) {
	r := busy(t)
	r.step(observe("granite", "stray"))
	got := reload(t, r.s)
	loaded, source := got.resident("0")
	want := []Loaded{{Model: "granite", VRAMMB: 0}}
	if source != SourceReported || !reflect.DeepEqual(loaded, want) {
		t.Fatalf("resident after a restart = %+v from %q", loaded, source)
	}
	if got.RAMKnown {
		t.Fatal("free RAM from before the restart was kept")
	}
}
