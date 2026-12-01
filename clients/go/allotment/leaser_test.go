package allotment

import (
	"context"
	"errors"
	"testing"
	"time"
)

func grantClaim(band Band) func(string, int) (any, error) {
	return func(verb string, n int) (any, error) {
		switch verb {
		case "allotment.claim":
			return grantedAs(band, 5), nil
		case "allotment.renew":
			return renewAs(leaseIs(band, Held, 5)), nil
		}
		return ReleaseReply{}, nil
	}
}

func leaserOn(tr Transport, band Band) *Leaser {
	c := testClient(tr, newFakeClock(), nil)
	return NewLeaser(c, band, "h")
}

func TestSameEndpoint(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"http://127.0.0.1:11435/v1/chat/completions", "http://127.0.0.1:11435", true},
		{"http://localhost:11435/api/chat", "http://127.0.0.1:11435", true},
		{"http://127.0.0.1:8787/v1/messages", "http://127.0.0.1:11435", false}, // the router, also on loopback
		{"https://api.example.com/v1", "http://127.0.0.1:11435", false},
		{"not a url", "http://127.0.0.1:11435", false},
	} {
		if got := SameEndpoint(c.a, c.b); got != c.want {
			t.Errorf("SameEndpoint(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// A bare loopback check would claim twice for a call through the router.
func TestARouterURLOnLoopbackIsNotClaimed(t *testing.T) {
	tr := &fakeTransport{answer: grantClaim(Lead)}
	l := leaserOn(tr, Lead)
	_, done, err := l.Before("http://127.0.0.1:8787/v1/messages", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	done()
	if tr.count("allotment.claim") != 0 {
		t.Fatal("a call to another port took a lease")
	}
}

func TestTheEndpointURLIsClaimedAndNamesTheHolderAndModel(t *testing.T) {
	tr := &fakeTransport{answer: grantClaim(Lead)}
	l := leaserOn(tr, Lead)
	ctx, done, err := l.Before(DefaultEndpoint+"/v1/chat/completions", "gemma")
	if err != nil || ctx.Err() != nil {
		t.Fatalf("err %v", err)
	}
	done()
	got := tr.last("allotment.claim").(ClaimRequest)
	if got.Holder != "h/gemma" || got.Model != "gemma" || got.Band != "lead" {
		t.Fatalf("claim = %+v", got)
	}
}

func TestTwoCallsAtOnceShareOneSession(t *testing.T) {
	tr := &fakeTransport{answer: grantClaim(Lead)}
	l := leaserOn(tr, Lead)
	_, done1, err := l.Hold(context.Background(), "h", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	_, done2, err := l.Hold(context.Background(), "h", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	if tr.count("allotment.claim") != 1 {
		t.Fatalf("%d claims", tr.count("allotment.claim"))
	}
	done1()
	done2()
}

// A lease swaps per task: when the last call ends with the lease still
// good, it is not released. It lingers through its TTL, so the next
// call finds the model on the card.
func TestALeaseLingersAfterItsLastCall(t *testing.T) {
	tr := &fakeTransport{answer: grantClaim(Lead)}
	l := leaserOn(tr, Lead)
	_, done, _ := l.Hold(context.Background(), "h", "gemma")
	done()
	if tr.count("allotment.release") != 0 {
		t.Fatal("the lease was released after one call")
	}
	if len(l.m) != 0 {
		t.Fatal("the session still renews with no call running")
	}
}

func TestAYieldingLeaseIsReleasedAfterItsLastCall(t *testing.T) {
	tr := &fakeTransport{answer: func(verb string, n int) (any, error) {
		if verb == "allotment.renew" {
			return renewAs(yieldAs(Scavenger, false)), nil
		}
		return grantClaim(Scavenger)(verb, n)
	}}
	clock := newFakeClock()
	l := NewLeaser(testClient(tr, clock, nil), Scavenger, "h")
	ctx, done, err := l.Hold(context.Background(), "h", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	clock.fire(t)
	if !ended(ctx) {
		t.Fatal("the scavenger's call went on")
	}
	done()
	if tr.count("allotment.release") != 1 {
		t.Fatalf("%d releases", tr.count("allotment.release"))
	}
}

func TestAHoldThatWaitsTooLongGivesUpItsPlace(t *testing.T) {
	tr := &fakeTransport{answer: func(string, int) (any, error) {
		return ClaimReply{Queued: &QueueStatus{Entry: Entry{Band: Lead}, Position: 1}, RetryInS: 7}, nil
	}}
	l := leaserOn(tr, Lead)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, _, err := l.Hold(ctx, "h", "gemma"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		n := len(l.m)
		l.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("an abandoned claim kept its place")
		}
	}
}

func TestAClosedBandErrorComesBack(t *testing.T) {
	tr := &fakeTransport{answer: func(string, int) (any, error) { return nil, ErrUnreachable }}
	l := leaserOn(tr, Scavenger)
	if _, _, err := l.Hold(context.Background(), "h", "gemma"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
	if len(l.m) != 0 {
		t.Fatal("a failed claim left an entry")
	}
}

// Admit never blocks the caller for long: Pando's capture loop calls it.
func TestAdmitKeepsAQueuePlaceWithoutBlocking(t *testing.T) {
	granted := make(chan struct{})
	tr := &fakeTransport{answer: func(verb string, n int) (any, error) {
		if verb == "allotment.claim" {
			select {
			case <-granted:
				return grantedAs(Scavenger, 5), nil
			default:
				return ClaimReply{Queued: &QueueStatus{Entry: Entry{Band: Scavenger}, Position: 1}, RetryInS: 1}, nil
			}
		}
		return grantClaim(Scavenger)(verb, n)
	}}
	clock := newFakeClock()
	l := NewLeaser(testClient(tr, clock, nil), Scavenger, "h")
	l.admitWait = 5 * time.Millisecond
	if l.Admit(context.Background(), "gemma") {
		t.Fatal("a queued claim was admitted")
	}
	if l.Admit(context.Background(), "gemma") {
		t.Fatal("a queued claim was admitted, the second time")
	}
	close(granted)
	clock.fire(t)
	for end := time.Now().Add(2 * time.Second); !l.Admit(context.Background(), "gemma"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the claim was not admitted once granted")
		}
	}
	_, done, err := l.Hold(context.Background(), "h", "gemma")
	if err != nil {
		t.Fatal(err)
	}
	done()
	if n := tr.count("allotment.claim"); n != 2 {
		t.Fatalf("%d claims, want one queued and one granted", n)
	}
}

func TestAdmitSaysYesAtOnceOnAFreeCardAndWithNoArbiter(t *testing.T) {
	tr := &fakeTransport{answer: grantClaim(Scavenger)}
	l := leaserOn(tr, Scavenger)
	if !l.Admit(context.Background(), "gemma") {
		t.Fatal("the call was not admitted on a free card")
	}
	none := &fakeTransport{answer: func(string, int) (any, error) { return nil, ErrNoArbiter }}
	if !leaserOn(none, Scavenger).Admit(context.Background(), "gemma") {
		t.Fatal("the call was not admitted with no arbiter")
	}
	silent := &fakeTransport{answer: func(string, int) (any, error) { return nil, ErrUnreachable }}
	if leaserOn(silent, Scavenger).Admit(context.Background(), "gemma") {
		t.Fatal("a scavenger was admitted with a silent ledger")
	}
}

func TestTheLeaserWorksWithTheFakeBackend(t *testing.T) {
	s, _, fb, _ := releaseRig(t, ReleaseReply{Unload: true, Model: "gemma", Endpoint: "http://box:1", Backend: "fake"}, nil)
	if err := s.Release(context.Background()); err != nil || len(fb.released) != 1 {
		t.Fatalf("err %v, unloads %v", err, fb.released)
	}
}

// The ledger takes one owner, holder and card as one claim whatever the
// model. A second model under the same holder name would then ride the
// first model's lease, and the ledger would not know it was on the card.
func TestALeaserNamesTheModelInItsClaimsHolder(t *testing.T) {
	clock := newFakeClock()
	var log []string
	tr := &fakeTransport{answer: func(string, int) (any, error) { return grantedAs(Lead, 1000), nil }}
	l := NewLeaser(testClient(tr, clock, &log), Lead, "door")
	seen := map[string]bool{}
	for _, model := range []string{"a:1b", "b:1b"} {
		_, done, err := l.Hold(context.Background(), "door", model)
		if err != nil {
			t.Fatal(err)
		}
		done()
		got, _ := tr.last("allotment.claim").(ClaimRequest)
		seen[got.Holder] = true
	}
	if !seen["door/a:1b"] || !seen["door/b:1b"] {
		t.Fatalf("the holders were %v", seen)
	}
}

// queuedUntil answers a claim with a queue place until granted is closed,
// then with a grant.
func queuedUntil(granted <-chan struct{}, band Band) func(string, int) (any, error) {
	return func(verb string, n int) (any, error) {
		if verb == "allotment.claim" {
			select {
			case <-granted:
				return grantedAs(band, 5), nil
			default:
				return ClaimReply{Queued: &QueueStatus{Entry: Entry{Band: band}, Position: 1}, RetryInS: 1}, nil
			}
		}
		return grantClaim(band)(verb, n)
	}
}

// A run that must use the card (a trial, the night's tend) waits in the
// queue for a held card and goes on once it is granted.
func TestWaitAdmitWaitsForAHeldCardAndThenAdmits(t *testing.T) {
	granted := make(chan struct{})
	tr := &fakeTransport{answer: queuedUntil(granted, Scavenger)}
	clock := newFakeClock()
	l := NewLeaser(testClient(tr, clock, nil), Scavenger, "h")
	l.admitWait = 5 * time.Millisecond // the wait is not Admit's short look
	got := make(chan bool, 1)
	go func() { got <- l.WaitAdmit(context.Background(), "gemma") }()
	clock.fire(t) // the first claim was queued; it asks again
	select {
	case <-got:
		t.Fatal("the wait ended while the card was held")
	case <-time.After(50 * time.Millisecond):
	}
	close(granted)
	clock.fire(t)
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("the call was not admitted once the card was granted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not end once the card was granted")
	}
	l.Close(context.Background())
}

// The wait has an upper bound (the caller's context). Past it WaitAdmit
// says no and the claim gives up its place.
func TestWaitAdmitGivesUpAfterItsWaitAndLeavesTheQueue(t *testing.T) {
	tr := &fakeTransport{answer: queuedUntil(make(chan struct{}), Scavenger)}
	l := leaserOn(tr, Scavenger)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if l.WaitAdmit(ctx, "gemma") {
		t.Fatal("a call was admitted on a held card")
	}
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		n := len(l.m)
		l.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(end) {
			t.Fatal("a claim that gave up kept its place")
		}
	}
}

// When the run ends, its claims end with it: a lease Admit took, and
// one that lingers after its last call, are released at once, not left
// held on the ledger until their TTL runs out.
func TestCloseReleasesEveryLeaseOfTheRun(t *testing.T) {
	tr := &fakeTransport{answer: grantClaim(Scavenger)}
	l := leaserOn(tr, Scavenger)
	if !l.Admit(context.Background(), "gemma") {
		t.Fatal("the call was not admitted on a free card")
	}
	_, done, err := l.Hold(context.Background(), "h", "other")
	if err != nil {
		t.Fatal(err)
	}
	done() // lingers through its TTL
	l.Close(context.Background())
	if n := tr.count("allotment.release"); n != 2 {
		t.Fatalf("%d releases at close, want 2", n)
	}
	l.Close(context.Background())
	if n := tr.count("allotment.release"); n != 2 {
		t.Fatalf("a second close released again: %d", n)
	}
}
