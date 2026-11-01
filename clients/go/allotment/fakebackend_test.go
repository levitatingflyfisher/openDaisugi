package allotment

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

// fakeBackend is a second backend that speaks no HTTP. A session that
// runs on it proves that nothing on the path is specific to Ollama.
type fakeBackend struct {
	mu       sync.Mutex
	released []string
	err      error
}

func (f *fakeBackend) Name() string { return "fake" }

func (f *fakeBackend) Release(_ context.Context, endpoint, model string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, endpoint+" "+model)
	return f.err
}

func (f *fakeBackend) Resident(context.Context, string) ([]Loaded, error) {
	return nil, errors.New("not used")
}

// releaseRig is a session granted on a card of the fake backend, whose
// release reply the test sets.
func releaseRig(t *testing.T, reply ReleaseReply, unleased []Loaded) (*Session, *fakeTransport, *fakeBackend, *[]string) {
	t.Helper()
	tr := &fakeTransport{answer: func(verb string, n int) (any, error) {
		switch verb {
		case "allotment.claim":
			g := grantedAs(Lead, 5)
			g.Card = &Card{GPU: "0", Endpoint: "http://box:1", Backend: "fake"}
			g.Unleased = unleased
			return g, nil
		case "allotment.renew":
			return renewAs(leaseIs(Lead, Held, 5)), nil
		}
		return reply, nil
	}}
	fb := &fakeBackend{}
	var lines []string
	c := testClient(tr, newFakeClock(), &lines)
	c.backendFor = func(name string) (Backend, error) {
		if name != "fake" {
			return nil, errors.New("the session did not use the backend of its card")
		}
		return fb, nil
	}
	s := c.Session(JobAd{Band: Lead, Model: "gemma"})
	if err := s.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stopLoop)
	return s, tr, fb, &lines
}

func TestReleaseUnloadsOnlyWhenTheReplySaysSo(t *testing.T) {
	s, tr, fb, _ := releaseRig(t, ReleaseReply{}, nil)
	if err := s.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tr.last("allotment.release").(ReleaseRequest).Token != 7 || len(fb.released) != 0 {
		t.Fatalf("release %v, unloads %v", tr.last("allotment.release"), fb.released)
	}
	s, _, fb, _ = releaseRig(t, ReleaseReply{Unload: true, Model: "gemma", Endpoint: "http://box:1", Backend: "fake"}, nil)
	if err := s.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fb.released) != 1 || fb.released[0] != "http://box:1 gemma" {
		t.Fatalf("unloads = %v", fb.released)
	}
}

func TestAFailedUnloadIsLoggedNotReturned(t *testing.T) {
	s, _, fb, lines := releaseRig(t, ReleaseReply{Unload: true, Model: "gemma", Endpoint: "http://box:1", Backend: "fake"}, nil)
	fb.err = errors.New("boom")
	if err := s.Release(context.Background()); err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(*lines) != 1 {
		t.Fatalf("log = %q", *lines)
	}
}

func TestReleaseStopsTheRenewLoopAndRunsOnce(t *testing.T) {
	s, tr, _, _ := releaseRig(t, ReleaseReply{}, nil)
	s.Release(context.Background())
	s.Release(context.Background())
	select {
	case <-s.done:
	default:
		t.Fatal("the renew loop outlived the release")
	}
	if s.Proceed() || tr.count("allotment.release") != 1 {
		t.Fatalf("proceed %v, %d releases", s.Proceed(), tr.count("allotment.release"))
	}
}

func TestAReleaseWithNoLeaseCallsNothing(t *testing.T) {
	tr := &fakeTransport{answer: func(string, int) (any, error) { return nil, ErrNoArbiter }}
	s := testClient(tr, newFakeClock(), nil).Session(JobAd{Band: Lead})
	s.Acquire(context.Background())
	if err := s.Release(context.Background()); err != nil || tr.count("allotment.release") != 0 {
		t.Fatalf("err %v, %d releases", err, tr.count("allotment.release"))
	}
}

// A dead holder or a stray load left a model on the card. The claimant
// that needs another one frees it first.
func TestAcquireUnloadsAStaleResidentModelFirst(t *testing.T) {
	_, _, fb, _ := releaseRig(t, ReleaseReply{}, []Loaded{{Model: "stray"}, {Model: "gemma"}})
	if len(fb.released) != 1 || fb.released[0] != "http://box:1 stray" {
		t.Fatalf("unloads = %v", fb.released)
	}
}

func TestAFullSessionRunsOnTheFakeBackend(t *testing.T) {
	s, _, fb, lines := releaseRig(t, ReleaseReply{Unload: true, Model: "gemma", Endpoint: "http://box:1", Backend: "fake"}, []Loaded{{Model: "old"}})
	ctx, done := s.CallContext(context.Background())
	if ctx.Err() != nil || !s.Proceed() {
		t.Fatal("the session cannot work")
	}
	done()
	if err := s.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fb.released) != 2 || len(*lines) != 0 {
		t.Fatalf("unloads %v, log %q", fb.released, *lines)
	}
}

// A card's endpoint on loopback means "this machine" to whoever reads
// it. A holder on another machine must not unload there: it would hit
// its own model server.
func TestAPeerNeverUnloadsAtALoopbackEndpoint(t *testing.T) {
	for _, endpoint := range []string{"http://127.0.0.1:11435", "http://localhost:11435", "http://[::1]:11435"} {
		s, _, fb, lines := releaseRig(t, ReleaseReply{Unload: true, Model: "gemma", Endpoint: endpoint, Backend: "fake"}, nil)
		s.c.remote = true
		if err := s.Release(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(fb.released) != 0 {
			t.Errorf("%s: a peer unloaded at a loopback endpoint: %v", endpoint, fb.released)
		}
		if len(*lines) != 1 || !strings.Contains((*lines)[0], "allotment.endpoint") {
			t.Errorf("%s: log = %q", endpoint, *lines)
		}
	}
	// A holder on the card's own machine does unload there.
	s, _, fb, _ := releaseRig(t, ReleaseReply{Unload: true, Model: "gemma", Endpoint: "http://127.0.0.1:11435", Backend: "fake"}, nil)
	if err := s.Release(context.Background()); err != nil || len(fb.released) != 1 {
		t.Fatalf("err %v, unloads %v", err, fb.released)
	}
	// A peer does unload at an address it can reach.
	s, _, fb, _ = releaseRig(t, ReleaseReply{Unload: true, Model: "gemma", Endpoint: "http://box:11435", Backend: "fake"}, nil)
	s.c.remote = true
	if err := s.Release(context.Background()); err != nil || len(fb.released) != 1 {
		t.Fatalf("err %v, unloads %v", err, fb.released)
	}
}
