package allotment

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeClock is a clock a test moves. A timer fires only when the test
// says so, and a test can wait until the code under test has set one.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
	added  chan struct{}
}

type fakeTimer struct {
	d  time.Duration
	ch chan time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: t0, added: make(chan struct{}, 64)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, fakeTimer{d, ch})
	c.added <- struct{}{}
	return ch
}

// fire waits for the code to set a timer, moves the clock by its time,
// fires it, and returns its time.
func (c *fakeClock) fire(t *testing.T) time.Duration {
	t.Helper()
	select {
	case <-c.added:
	case <-time.After(5 * time.Second):
		t.Fatal("the session set no timer")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	tm := c.timers[0]
	c.timers = c.timers[1:]
	c.now = c.now.Add(tm.d)
	tm.ch <- c.now
	return tm.d
}

// settle waits until the code has set its next timer, and leaves it
// unfired, so what the last renew did can be read.
func (c *fakeClock) settle(t *testing.T) {
	t.Helper()
	select {
	case <-c.added:
		c.added <- struct{}{}
	case <-time.After(5 * time.Second):
		t.Fatal("the session set no timer")
	}
}

// fakeTransport answers each verb from a function and logs the requests.
type fakeTransport struct {
	mu     sync.Mutex
	calls  []fakeCall
	answer func(verb string, n int) (any, error)
}

type fakeCall struct {
	Verb string
	Req  any
}

func (f *fakeTransport) Call(_ context.Context, verb string, req, reply any) error {
	f.mu.Lock()
	n := 0
	for _, c := range f.calls {
		if c.Verb == verb {
			n++
		}
	}
	f.calls = append(f.calls, fakeCall{verb, req})
	answer := f.answer
	f.mu.Unlock()
	v, err := answer(verb, n)
	if err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, reply)
}

func (f *fakeTransport) count(verb string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Verb == verb {
			n++
		}
	}
	return n
}

func (f *fakeTransport) last(verb string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].Verb == verb {
			return f.calls[i].Req
		}
	}
	return nil
}

func testClient(tr Transport, clock *fakeClock, log *[]string) *Client {
	c := &Client{cfg: DefaultConfig(), tr: tr, clock: clock, backendFor: BackendFor}
	c.log = func(s string) {
		if log != nil {
			*log = append(*log, s)
		}
	}
	return c
}

func leaseIs(band Band, state LeaseState, renewIn int) LeaseReply {
	return LeaseReply{Lease: Lease{Token: 7, Band: band, State: state, Model: "gemma"}, RemainingS: 60, RenewInS: renewIn}
}

func grantedAs(band Band, renewIn int) ClaimReply {
	l := leaseIs(band, Held, renewIn)
	return ClaimReply{Granted: true, Lease: &l, Card: &Card{GPU: "0", Endpoint: "http://stub", Backend: "ollama"}}
}

func renewAs(l LeaseReply) RenewReply { return RenewReply{Lease: &l} }

// heldSession is an acquired session whose renews answer from renew.
func heldSession(t *testing.T, band Band, renew func(n int) (any, error)) (*Session, *fakeTransport, *fakeClock) {
	t.Helper()
	tr := &fakeTransport{answer: func(verb string, n int) (any, error) {
		switch verb {
		case "allotment.claim":
			return grantedAs(band, 5), nil
		case "allotment.renew":
			return renew(n)
		}
		return ReleaseReply{}, nil
	}}
	clock := newFakeClock()
	s := testClient(tr, clock, nil).Session(JobAd{Holder: "h", Band: band, Model: "gemma"})
	if err := s.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stopLoop)
	return s, tr, clock
}

func TestAcquireReturnsOnAGrant(t *testing.T) {
	s, tr, _ := heldSession(t, Lead, func(int) (any, error) { return renewAs(leaseIs(Lead, Held, 20)), nil })
	if !s.Proceed() {
		t.Fatal("a granted session does not proceed")
	}
	req := tr.last("allotment.claim").(ClaimRequest)
	if req.Holder != "h" || req.Band != "lead" || req.Model != "gemma" {
		t.Fatalf("claim = %+v", req)
	}
}

func TestAcquireRepeatsAQueuedClaimUntilGranted(t *testing.T) {
	tr := &fakeTransport{answer: func(verb string, n int) (any, error) {
		if verb == "allotment.claim" {
			if n < 2 {
				return ClaimReply{Queued: &QueueStatus{Entry: Entry{Band: Lead}, Position: 1}, RetryInS: 7}, nil
			}
			return grantedAs(Lead, 20), nil
		}
		return renewAs(leaseIs(Lead, Held, 20)), nil
	}}
	clock := newFakeClock()
	s := testClient(tr, clock, nil).Session(JobAd{Holder: "h", Band: Lead})
	defer s.stopLoop()
	done := make(chan error, 1)
	go func() { done <- s.Acquire(context.Background()) }()
	for i := 0; i < 2; i++ {
		if d := clock.fire(t); d != 7*time.Second {
			t.Fatalf("the waiter repeated after %v, want retry_in_s", d)
		}
	}
	if err := <-done; err != nil || tr.count("allotment.claim") != 3 {
		t.Fatalf("err %v, %d claims", err, tr.count("allotment.claim"))
	}
}

func TestAcquireEndsWithTheContext(t *testing.T) {
	tr := &fakeTransport{answer: func(string, int) (any, error) {
		return ClaimReply{Queued: &QueueStatus{Entry: Entry{Band: Lead}, Position: 1}, RetryInS: 7}, nil
	}}
	clock := newFakeClock()
	s := testClient(tr, clock, nil).Session(JobAd{Band: Lead})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Acquire(ctx) }()
	clock.settle(t)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || s.Proceed() {
		t.Fatalf("err %v, proceed %v", err, s.Proceed())
	}
}

func TestTheSessionRenewsWhenTheReplySays(t *testing.T) {
	s, tr, clock := heldSession(t, Scavenger, func(int) (any, error) { return renewAs(leaseIs(Scavenger, Held, 9)), nil })
	if d := clock.fire(t); d != 5*time.Second {
		t.Fatalf("first renew after %v, want the claim's renew_in_s", d)
	}
	if d := clock.fire(t); d != 9*time.Second {
		t.Fatalf("second renew after %v, want the renew's renew_in_s", d)
	}
	if tr.count("allotment.renew") < 1 || !s.Proceed() {
		t.Fatalf("%d renews, proceed %v", tr.count("allotment.renew"), s.Proceed())
	}
}

func TestProceedIsFalseWhileYielding(t *testing.T) {
	s, _, clock := heldSession(t, Lead, func(int) (any, error) { return renewAs(leaseIs(Lead, Yielding, 20)), nil })
	clock.fire(t)
	clock.settle(t)
	if s.Proceed() {
		t.Fatal("a yielding session proceeds")
	}
}

func TestProceedIsFalseAfterLeaseLost(t *testing.T) {
	s, _, clock := heldSession(t, Lead, func(int) (any, error) {
		return RenewReply{Refused: &Refusal{Code: CodeLeaseLost, Message: "gone"}}, nil
	})
	clock.fire(t)
	<-s.done
	if s.Proceed() {
		t.Fatal("a lost session proceeds")
	}
}

func TestNoArbiterMeansEveryCallProceeds(t *testing.T) {
	for _, band := range []Band{Interactive, Lead, Scavenger, Idle} {
		tr := &fakeTransport{answer: func(string, int) (any, error) { return nil, ErrNoArbiter }}
		s := testClient(tr, newFakeClock(), nil).Session(JobAd{Band: band})
		if err := s.Acquire(context.Background()); err != nil || !s.Proceed() {
			t.Errorf("%v: err %v, proceed %v", band, err, s.Proceed())
		}
	}
}

func TestUnreachableFailsOpenForInteractiveAndLead(t *testing.T) {
	for _, band := range []Band{Interactive, Lead, BandUnset} {
		tr := &fakeTransport{answer: func(string, int) (any, error) { return nil, ErrUnreachable }}
		s := testClient(tr, newFakeClock(), nil).Session(JobAd{Band: band})
		if err := s.Acquire(context.Background()); err != nil || !s.Proceed() {
			t.Errorf("%v: err %v, proceed %v", band, err, s.Proceed())
		}
	}
}

func TestUnreachableFailsClosedForScavengerAndIdle(t *testing.T) {
	for _, band := range []Band{Scavenger, Idle} {
		tr := &fakeTransport{answer: func(string, int) (any, error) { return nil, ErrUnreachable }}
		s := testClient(tr, newFakeClock(), nil).Session(JobAd{Band: band})
		if err := s.Acquire(context.Background()); !errors.Is(err, ErrUnreachable) || s.Proceed() {
			t.Errorf("%v: err %v, proceed %v", band, err, s.Proceed())
		}
	}
	// A lease already held fails the same way when the ledger goes silent.
	s, _, clock := heldSession(t, Scavenger, func(int) (any, error) { return nil, ErrUnreachable })
	clock.fire(t)
	<-s.done
	if s.Proceed() {
		t.Fatal("a scavenger went on with no ledger")
	}
	l, _, lclock := heldSession(t, Lead, func(int) (any, error) { return nil, ErrUnreachable })
	lclock.fire(t)
	lclock.settle(t)
	if !l.Proceed() {
		t.Fatal("a lead stopped because the ledger went silent")
	}
}

func TestNotArbiterReadsAsAnOutage(t *testing.T) {
	tr := &fakeTransport{answer: func(string, int) (any, error) {
		return ClaimReply{Refused: &Refusal{Code: CodeNotArbiter, Message: "m"}}, nil
	}}
	if s := testClient(tr, newFakeClock(), nil).Session(JobAd{Band: Scavenger}); !errors.Is(s.Acquire(context.Background()), ErrUnreachable) {
		t.Fatal("a scavenger went on with a server that is not the arbiter")
	}
}

func TestARefusalOfTheGuardIsReturned(t *testing.T) {
	tr := &fakeTransport{answer: func(string, int) (any, error) {
		return ClaimReply{Refused: &Refusal{Code: CodeLowRAM, Message: "short"}}, nil
	}}
	s := testClient(tr, newFakeClock(), nil).Session(JobAd{Band: Lead})
	var r *RefusedError
	if err := s.Acquire(context.Background()); !errors.As(err, &r) || r.Code != CodeLowRAM || s.Proceed() {
		t.Fatalf("err %v, proceed %v", err, s.Proceed())
	}
}

func TestOneLogLineForEachOutage(t *testing.T) {
	var lines []string
	fail := true
	var mu sync.Mutex
	tr := &fakeTransport{answer: func(string, int) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return nil, ErrUnreachable
		}
		return grantedAs(Lead, 20), nil
	}}
	c := testClient(tr, newFakeClock(), &lines)
	for i := 0; i < 3; i++ {
		c.Session(JobAd{Band: Lead}).Acquire(context.Background())
	}
	if len(lines) != 1 {
		t.Fatalf("three failures in one outage logged %d lines", len(lines))
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	s := c.Session(JobAd{Band: Lead})
	s.Acquire(context.Background())
	s.stopLoop()
	mu.Lock()
	fail = true
	mu.Unlock()
	c.Session(JobAd{Band: Lead}).Acquire(context.Background())
	if len(lines) != 2 {
		t.Fatalf("a second outage logged %d lines in all, want 2", len(lines))
	}
}

func yieldAs(band Band, cooperative bool) LeaseReply {
	l := leaseIs(band, Yielding, 5)
	l.Cooperative = cooperative
	return l
}

func ended(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}

func stillRunning(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(30 * time.Millisecond):
		return true
	}
}

// Hole H2 of the board's review: a background holder's call does not
// keep the card once it is asked to yield.
func TestABackgroundCallContextEndsAtOnceOnAYield(t *testing.T) {
	for _, band := range []Band{Scavenger, Idle} {
		s, _, clock := heldSession(t, band, func(int) (any, error) { return renewAs(yieldAs(band, false)), nil })
		ctx, done := s.CallContext(context.Background())
		defer done()
		if !stillRunning(ctx) {
			t.Fatalf("%v: the call ended before any yield", band)
		}
		clock.fire(t)
		if !ended(ctx) {
			t.Fatalf("%v: the call went on after a yield", band)
		}
	}
}

// Board ruling, 2026-11-08: a lead is not cancelled, not at a yield, not
// at yield_by, not when its lease is lost.
func TestALeadCallContextIsNeverCancelled(t *testing.T) {
	s, _, clock := heldSession(t, Lead, func(n int) (any, error) {
		if n == 0 {
			return renewAs(yieldAs(Lead, false)), nil
		}
		return RenewReply{Refused: &Refusal{Code: CodeLeaseLost, Message: "gone"}}, nil
	})
	ctx, done := s.CallContext(context.Background())
	defer done()
	clock.fire(t)
	clock.fire(t)
	<-s.done
	if !stillRunning(ctx) {
		t.Fatal("a lead's call was cancelled")
	}
	if s.Proceed() {
		t.Fatal("a lost lead may start another call")
	}
}

// A yield under the hold rule is cooperative: nobody above waits, so
// the holder finishes its call, whatever its band.
func TestACooperativeYieldCancelsNoCall(t *testing.T) {
	s, _, clock := heldSession(t, Scavenger, func(int) (any, error) { return renewAs(yieldAs(Scavenger, true)), nil })
	ctx, done := s.CallContext(context.Background())
	defer done()
	clock.fire(t)
	clock.settle(t)
	if s.Proceed() {
		t.Fatal("a yielding holder may start another call")
	}
	if !stillRunning(ctx) {
		t.Fatal("a cooperative yield cancelled the call")
	}
}

func TestALostBackgroundLeaseEndsItsCall(t *testing.T) {
	s, _, clock := heldSession(t, Scavenger, func(int) (any, error) {
		return RenewReply{Refused: &Refusal{Code: CodeLeaseLost, Message: "gone"}}, nil
	})
	ctx, done := s.CallContext(context.Background())
	defer done()
	clock.fire(t)
	if !ended(ctx) {
		t.Fatal("a scavenger's call went on after its lease was lost")
	}
}

func TestACallContextFollowsItsParentAndDoneEndsIt(t *testing.T) {
	s, _, _ := heldSession(t, Scavenger, func(int) (any, error) { return renewAs(leaseIs(Scavenger, Held, 5)), nil })
	parent, cancel := context.WithCancel(context.Background())
	ctx, done := s.CallContext(parent)
	cancel()
	if !ended(ctx) {
		t.Fatal("the call did not end with its parent")
	}
	done()
	ctx2, done2 := s.CallContext(context.Background())
	done2()
	if !ended(ctx2) {
		t.Fatal("done did not end the context")
	}
}

// L1, the holder's half: from the yield to the cancel is one renew.
func TestL1HolderHalf(t *testing.T) {
	s, _, clock := heldSession(t, Scavenger, func(int) (any, error) { return renewAs(yieldAs(Scavenger, false)), nil })
	ctx, done := s.CallContext(context.Background())
	defer done()
	if d := clock.fire(t); d > 5*time.Second {
		t.Fatalf("the holder learned of the yield after %v, want at most the notice", d)
	}
	if !ended(ctx) {
		t.Fatal("the call was not cancelled at the renew that told of the yield")
	}
}

// swapSession is a session granted on a card where its model is not
// loaded, as the backend reported.
func swapSession(t *testing.T, resident []Loaded, source string) (*Session, *fakeTransport, *fakeClock) {
	t.Helper()
	tr := &fakeTransport{answer: func(verb string, n int) (any, error) {
		if verb == "allotment.claim" {
			g := grantedAs(Lead, 5)
			g.Resident, g.ResidentSource = resident, source
			return g, nil
		}
		return renewAs(leaseIs(Lead, Held, 5)), nil
	}}
	clock := newFakeClock()
	s := testClient(tr, clock, nil).Session(JobAd{Band: Lead, Model: "gemma"})
	if err := s.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stopLoop)
	return s, tr, clock
}

func TestTheFirstCallAfterASwapIsTimedAndSentAsLoadS(t *testing.T) {
	s, tr, clock := swapSession(t, []Loaded{{Model: "granite"}}, SourceObserved)
	_, done := s.CallContext(context.Background())
	clock.mu.Lock()
	clock.now = clock.now.Add(43 * time.Second)
	clock.mu.Unlock()
	done()
	clock.fire(t)
	clock.settle(t)
	if got := tr.last("allotment.renew").(RenewRequest); got.LoadS != 43 {
		t.Fatalf("renew = %+v, want load_s 43", got)
	}
	// It is sent once, and the second call is not timed.
	_, done = s.CallContext(context.Background())
	done()
	clock.fire(t)
	clock.settle(t)
	if got := tr.last("allotment.renew").(RenewRequest); got.LoadS != 0 {
		t.Fatalf("the next renew = %+v, want no load_s", got)
	}
}

func TestNoLoadSIsSentWhenTheModelWasAlreadyLoaded(t *testing.T) {
	for name, c := range map[string]struct {
		resident []Loaded
		source   string
	}{
		"loaded":        {[]Loaded{{Model: "gemma"}}, SourceObserved},
		"only reported": {nil, SourceReported},
	} {
		s, tr, clock := swapSession(t, c.resident, c.source)
		_, done := s.CallContext(context.Background())
		done()
		clock.fire(t)
		clock.settle(t)
		if got := tr.last("allotment.renew").(RenewRequest); got.LoadS != 0 {
			t.Errorf("%s: renew = %+v", name, got)
		}
	}
}

// A cancelled call says nothing about how long a load takes.
func TestACancelledCallIsNotALoadTime(t *testing.T) {
	s, tr, clock := swapSession(t, []Loaded{{Model: "granite"}}, SourceObserved)
	parent, cancel := context.WithCancel(context.Background())
	_, done := s.CallContext(parent)
	cancel()
	done()
	clock.fire(t)
	clock.settle(t)
	if got := tr.last("allotment.renew").(RenewRequest); got.LoadS != 0 {
		t.Fatalf("renew = %+v", got)
	}
}
