package allotment

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// Clock is the time a session reads. A test supplies its own.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Client reaches one arbiter on behalf of this process.
type Client struct {
	cfg        Config
	tr         Transport
	clock      Clock
	log        func(string)
	backendFor func(string) (Backend, error)
	// peers reach the arbiters of the other machines, and peerPlaces is
	// the privacy class of each, from this machine's config.
	peers      []Transport
	peerPlaces []Reach
	// owner is the owner this client's claims will have on its own
	// arbiter, for the owner's rules a caller applies itself.
	owner Owner
	// remote is set when the arbiter is on another machine.
	remote bool
	// out is set during an outage, so one outage is one log line.
	out atomic.Bool
}

// New is a client for a config section.
func New(cfg Config, env Env) *Client {
	log := env.Log
	if log == nil {
		log = func(string) {}
	}
	c := &Client{cfg: cfg, tr: newTransport(cfg, env), clock: realClock{}, log: log, backendFor: BackendFor,
		remote: cfg.Arbiter != ""}
	switch {
	case env.Pane != "":
		c.owner = Owner(KindPane + ":" + env.Pane)
	case env.Name != "":
		c.owner = Owner(KindLocal + ":" + env.Name)
	default:
		c.owner = KindLocal
	}
	for _, url := range cfg.Peers {
		peer := cfg
		peer.Arbiter = url
		c.peers = append(c.peers, newTransport(peer, env))
		place := cfg.PeerPlaces[url]
		if place == ReachUnset {
			place = House
		}
		c.peerPlaces = append(c.peerPlaces, place)
	}
	return c
}

// Config is the section this client was made from.
func (c *Client) Config() Config { return c.cfg }

// Call runs one verb, and writes one log line for each outage.
func (c *Client) Call(ctx context.Context, verb string, req, reply any) error {
	err := c.tr.Call(ctx, verb, req, reply)
	switch {
	case errors.Is(err, ErrUnreachable):
		if !c.out.Swap(true) {
			c.log("allotment: the arbiter does not answer: " + err.Error())
		}
	case err == nil:
		c.out.Store(false)
	}
	return err
}

// RefusedError is a claim the ledger would not take.
type RefusedError struct{ Code, Message string }

func (e *RefusedError) Error() string { return e.Code + ": " + e.Message }

// JobAd is what a caller asks for.
type JobAd struct {
	Holder, GPU, Model string
	Band               Band
	VRAMMB, EstimateS  int
	DueIn              time.Duration
	Yield              Yield
	// Serves is the endpoint of a serving claim (yield serve).
	Serves   string
	Operator bool
	// Reach is the least private place the job may run in (ADR-0032).
	Reach Reach
}

func (a JobAd) request() ClaimRequest {
	r := ClaimRequest{Holder: a.Holder, GPU: a.GPU, Model: a.Model, VRAMMB: a.VRAMMB,
		EstimateS: a.EstimateS, DueInS: a.DueIn.Seconds(), Yield: a.Yield, Operator: a.Operator,
		Serves: a.Serves, Reach: a.Reach.String()}
	if a.Band != BandUnset {
		r.Band = a.Band.String()
	}
	return r
}

// failsClosed is the rule for a ledger that does not answer: a person's
// call and a lead's go on as they do today, background work stops.
func failsClosed(b Band) bool { return b == Scavenger || b == Idle }

// Session is one lease on one card. It claims, waits in the queue, and
// renews on a goroutine.
type Session struct {
	c  *Client
	ad JobAd

	mu       sync.Mutex
	token    uint64
	band     Band
	renewIn  time.Duration
	held     bool // the ledger granted it
	free     bool // no arbiter here: every call proceeds
	open     bool // the ledger is silent and the band goes on
	yielding bool
	lost     bool
	// timing is set while the first call after a model swap is still to
	// be timed. loadS is its time, to go out with the next renew.
	timing bool
	loadS  float64

	// cancel closes when a background holder's call must end.
	cancel     chan struct{}
	cancelOnce sync.Once

	stop, done chan struct{}
	stopOnce   sync.Once
}

// Session makes a session for a job. Nothing is claimed until Acquire.
func (c *Client) Session(ad JobAd) *Session {
	band := ad.Band
	if band == BandUnset {
		band = Lead
	}
	return &Session{c: c, ad: ad, band: band, cancel: make(chan struct{})}
}

// Acquire claims the card and waits in the queue until it is granted. It
// returns nil when the caller may go on: granted, no arbiter here, or a
// silent ledger for a band that goes on.
func (s *Session) Acquire(ctx context.Context) error {
	for {
		var reply ClaimReply
		err := s.c.Call(ctx, "allotment.claim", s.ad.request(), &reply)
		if err == nil && reply.Refused != nil && reply.Refused.Code == CodeNotArbiter {
			err = fmt.Errorf("%w: %s", ErrUnreachable, reply.Refused.Message)
		}
		switch {
		case errors.Is(err, ErrNoArbiter):
			s.mu.Lock()
			s.free = true
			s.mu.Unlock()
			return nil
		case errors.Is(err, ErrUnreachable):
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if failsClosed(s.band) {
				return err
			}
			s.mu.Lock()
			s.open = true
			s.mu.Unlock()
			return nil
		case err != nil:
			return err
		case reply.Refused != nil:
			return &RefusedError{Code: reply.Refused.Code, Message: reply.Refused.Message}
		case reply.Granted && reply.Lease != nil:
			s.granted(reply)
			s.clearCard(reply)
			return nil
		case reply.Queued == nil:
			return fmt.Errorf("the arbiter neither granted nor queued the claim")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.c.clock.After(time.Duration(max(reply.RetryInS, 1)) * time.Second):
		}
	}
}

func (s *Session) granted(reply ClaimReply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held, s.token, s.band = true, reply.Lease.Token, reply.Lease.Band
	// A repeated claim can find its lease already asked to yield.
	s.yielding = reply.Lease.State == Yielding
	s.renewIn = time.Duration(max(reply.Lease.RenewInS, 1)) * time.Second
	// A load is timed only when the backend itself said the model is not
	// there. A holder's report says nothing about what is on the card.
	s.timing = s.ad.Model != "" && reply.ResidentSource == SourceObserved && !holds(reply.Resident, s.ad.Model)
	s.stop, s.done = make(chan struct{}), make(chan struct{})
	go s.renewLoop(s.stop, s.done)
}

// clearCard unloads what a dead holder or a stray load left on the card,
// when this holder needs another model.
func (s *Session) clearCard(reply ClaimReply) {
	if reply.Card == nil {
		return
	}
	for _, m := range reply.Unleased {
		if m.Model != s.ad.Model {
			s.unload(reply.Card.Backend, reply.Card.Endpoint, m.Model)
		}
	}
}

// loopbackURL reports whether a URL names the machine that reads it.
func loopbackURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// unloadLimit bounds one unload. The model server unloads a model only
// after its calls in flight have ended.
const unloadLimit = 10 * time.Second

// unload frees a model through the backend of its card. A failure is
// logged and not returned: the next load evicts what is there anyway.
func (s *Session) unload(backend, endpoint, model string) {
	// A loopback endpoint means the card's own machine. Read on another
	// machine it would name that machine's model server, so a peer leaves
	// the unload to the next load there.
	if s.c.remote && loopbackURL(endpoint) {
		s.c.log("allotment: " + model + " was not unloaded: the card's endpoint is a loopback address. " +
			"Set allotment.endpoint on the card's machine to an address its peers can reach.")
		return
	}
	b, err := s.c.backendFor(backend)
	if err != nil {
		s.c.log("allotment: cannot unload " + model + ": " + err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), unloadLimit)
	defer cancel()
	if err := b.Release(ctx, endpoint, model); err != nil {
		s.c.log("allotment: the unload failed: " + err.Error())
	}
}

// Release stops the renewals and drops the lease, and unloads the model
// when the ledger says so: it says no when the next holder wants the
// same model. A session that holds no lease calls nothing. It is safe to
// call twice.
func (s *Session) Release(ctx context.Context) error {
	return s.ReleaseRun(ctx, nil)
}

// ReleaseRun releases with what the holder measured of its run, which
// the ledger keeps for a memory lease (ADR-0035). A nil run is a plain
// release.
func (s *Session) ReleaseRun(ctx context.Context, run *RunReport) error {
	s.stopLoop()
	s.mu.Lock()
	held, lost, token := s.held, s.lost, s.token
	s.held, s.free, s.open = false, false, false
	s.lost = true // nothing more may start on this session
	s.mu.Unlock()
	if !held || lost {
		return nil
	}
	req := ReleaseRequest{Token: token}
	if run != nil {
		req.Run = &RunWire{Kind: run.Kind, PeakMB: run.PeakMB, End: string(run.End)}
	}
	var reply ReleaseReply
	if err := s.c.Call(ctx, "allotment.release", req, &reply); err != nil {
		return err // the lease runs out by itself
	}
	if reply.Unload {
		s.unload(reply.Backend, reply.Endpoint, reply.Model)
	}
	return nil
}

// renewLoop keeps the lease alive, and is how a holder learns it must
// yield.
func (s *Session) renewLoop(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	for {
		s.mu.Lock()
		wait := s.renewIn
		s.mu.Unlock()
		select {
		case <-stop:
			return
		case <-s.c.clock.After(wait):
		}
		if !s.renewOnce() {
			return
		}
	}
}

// renewOnce renews, and answers whether the loop goes on.
func (s *Session) renewOnce() bool {
	s.mu.Lock()
	req := RenewRequest{Token: s.token, LoadS: s.loadS}
	s.loadS = 0
	s.mu.Unlock()
	var reply RenewReply
	err := s.c.Call(context.Background(), "allotment.renew", req, &reply)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err != nil || (reply.Refused != nil && reply.Refused.Code == CodeNotArbiter):
		// A ledger that went silent: the band's rule decides.
		if failsClosed(s.band) {
			s.lose()
			return false
		}
		return true
	case reply.Refused != nil:
		s.lose()
		return false
	case reply.Lease == nil:
		return true
	}
	s.renewIn = time.Duration(max(reply.Lease.RenewInS, 1)) * time.Second
	if reply.Lease.State == Yielding {
		s.yielding = true
		if failsClosed(s.band) && !reply.Lease.Cooperative {
			s.endCall()
		}
	}
	return true
}

// lose marks the lease gone. The caller holds s.mu.
func (s *Session) lose() {
	s.lost = true
	if failsClosed(s.band) {
		s.endCall()
	}
}

// endCall cancels a background holder's call. A lead's call is never
// cancelled (board ruling, 2026-11-08): it may carry a tool result that
// is costly to redo, so a lead finishes it and then stops.
func (s *Session) endCall() {
	if failsClosed(s.band) {
		s.cancelOnce.Do(func() { close(s.cancel) })
	}
}

func holds(loaded []Loaded, model string) bool {
	for _, l := range loaded {
		if l.Model == model {
			return true
		}
	}
	return false
}

// CallContext is the context for one model call. For a scavenger or idle
// holder it ends the moment the holder learns it must yield, unless the
// yield is cooperative. For a lead it ends only with its parent. Call
// done when the model call is over.
func (s *Session) CallContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		select {
		case <-s.cancel:
			cancel()
		case <-ctx.Done():
		}
	}()
	s.mu.Lock()
	timed := s.timing
	s.timing = false
	s.mu.Unlock()
	start := s.c.clock.Now()
	return ctx, func() {
		if timed {
			s.mu.Lock()
			if ctx.Err() == nil {
				s.loadS = s.c.clock.Now().Sub(start).Seconds()
			} else {
				s.timing = true // a cancelled call says nothing; time the next
			}
			s.mu.Unlock()
		}
		cancel()
	}
}

// Token is the token of the lease the ledger granted this session, and
// false while it holds none: before the grant, with no arbiter, or after
// a loss. scope.join names the lease by it.
func (s *Session) Token() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.held || s.lost || s.token == 0 {
		return 0, false
	}
	return s.token, true
}

// Proceed reports whether the holder may start another call. It is false
// when the lease is yielding or lost, when the band fails closed and the
// ledger is silent, and before anything was acquired.
func (s *Session) Proceed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.free {
		return true
	}
	if s.lost || s.yielding {
		return false
	}
	return s.held || s.open
}

// stopLoop ends the renew loop and waits for it.
func (s *Session) stopLoop() {
	s.mu.Lock()
	stop, done := s.stop, s.done
	s.mu.Unlock()
	if stop == nil {
		return
	}
	s.stopOnce.Do(func() { close(stop) })
	<-done
}
