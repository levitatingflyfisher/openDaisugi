package allotment

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"time"
)

// SameEndpoint reports whether a call's URL is on a model server's
// endpoint: the same scheme, host and port. The path is ignored. A bare
// loopback check would be wrong: the router also listens on loopback, so
// a call through it would claim twice.
func SameEndpoint(a, b string) bool {
	norm := func(s string) (string, bool) {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return "", false
		}
		host := u.Hostname()
		if host == "localhost" {
			host = "127.0.0.1"
		}
		return u.Scheme + "://" + host + ":" + u.Port(), true
	}
	x, okx := norm(a)
	y, oky := norm(b)
	return okx && oky && x == y
}

// A direct call waits this long for the card before it gives up.
const leaserWait = 10 * time.Minute

// admitWait is how long a new admission waits for a first answer. A grant on a
// free card comes well inside it; a queued claim does not.
const admitWait = 2 * time.Second

// leaseEntry is one session and the calls running on it.
type leaseEntry struct {
	s       *Session
	ready   chan struct{} // closed when Acquire has returned
	err     error
	refs    int
	waiting int
	keep    bool // an admission holds the place; no waiter may give it up
	cancel  context.CancelFunc
}

// Leaser turns calls into leases: calls of one holder and model share a
// session, and a lease lasts from the first call of a task to the end
// of the last. It is a hook's whole view of the ledger.
type Leaser struct {
	c         *Client
	band      Band
	holder    string
	admitWait time.Duration
	// size is the MiB to claim for a model, 0 for the whole card. Nil
	// means every claim is for the whole card.
	size func(model string) int

	mu sync.Mutex
	m  map[string]*leaseEntry
	// linger is the lease of each key left good after its last call, for
	// Close. One per key, so a long-lived leaser does not grow.
	linger map[string]*Session
}

// NewLeaser makes a leaser for calls of one band. holder labels them.
func NewLeaser(c *Client, band Band, holder string) *Leaser {
	return &Leaser{c: c, band: band, holder: holder, admitWait: admitWait, m: map[string]*leaseEntry{}}
}

// entry finds or starts the session of a key. The caller holds l.mu.
func (l *Leaser) entry(holder, model string) *leaseEntry {
	key := holder + "\x00" + model
	if e, ok := l.m[key]; ok {
		return e
	}
	ctx, cancel := context.WithCancel(context.Background())
	vram := 0
	if l.size != nil {
		vram = l.size(model)
	}
	// The ledger takes one owner, holder and card as one claim whatever
	// the model. Sessions here are per model, so the holder must say
	// which, or a second model would ride the first model's lease unseen.
	name := holder
	if model != "" {
		name += "/" + model
	}
	e := &leaseEntry{ready: make(chan struct{}), cancel: cancel,
		s: l.c.Session(JobAd{Holder: name, Model: model, Band: l.band, VRAMMB: vram})}
	l.m[key] = e
	go func() {
		err := e.s.Acquire(ctx)
		l.mu.Lock()
		e.err = err
		if err != nil && l.m[key] == e {
			delete(l.m, key)
		}
		l.mu.Unlock()
		close(e.ready)
	}()
	return e
}

func isReady(e *leaseEntry) bool {
	select {
	case <-e.ready:
		return true
	default:
		return false
	}
}

// Hold waits for the lease of a holder and model, and answers the
// context for one call on it and the function to call when that call is
// over. It waits no longer than ctx. A waiter that gives up gives up the
// place in the queue, unless an admission holds it.
func (l *Leaser) Hold(ctx context.Context, holder, model string) (context.Context, func(), error) {
	key := holder + "\x00" + model
	for {
		l.mu.Lock()
		e := l.entry(holder, model)
		e.waiting++
		l.mu.Unlock()
		select {
		case <-e.ready:
		case <-ctx.Done():
			l.mu.Lock()
			e.waiting--
			if e.waiting == 0 && e.refs == 0 && !e.keep && !isReady(e) {
				e.cancel()
			}
			l.mu.Unlock()
			return nil, nil, ctx.Err()
		}
		l.mu.Lock()
		e.waiting--
		if e.err != nil {
			err := e.err
			l.mu.Unlock()
			return nil, nil, err
		}
		if e.s.Proceed() {
			e.refs++
			l.mu.Unlock()
			callCtx, callDone := e.s.CallContext(context.Background())
			return callCtx, func() { callDone(); l.finish(key, e) }, nil
		}
		// The lease is yielding or lost. With no call on it, give it up
		// and claim again, which takes a place in the queue.
		if e.refs == 0 {
			if l.m[key] == e {
				delete(l.m, key)
			}
			l.mu.Unlock()
			e.s.Release(context.Background())
			continue
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// finish runs when a call is over. After the last call a good lease
// lingers through its TTL with no more renewals, so the next task finds
// the model on the card. One that was asked to yield is released.
func (l *Leaser) finish(key string, e *leaseEntry) {
	l.mu.Lock()
	e.refs--
	if e.refs > 0 || e.waiting > 0 {
		l.mu.Unlock()
		return
	}
	if l.m[key] == e {
		delete(l.m, key)
	}
	l.mu.Unlock()
	if e.s.Proceed() {
		e.s.stopLoop()
		l.mu.Lock()
		if l.linger == nil {
			l.linger = map[string]*Session{}
		}
		l.linger[key] = e.s
		l.mu.Unlock()
		return
	}
	e.s.Release(context.Background())
}

// statusWait bounds the status read that asks whether a server holds
// the card for the endpoint.
const statusWait = 2 * time.Second

// served reports whether a model server holds, or waits for, the card to
// serve this leaser's endpoint (a lease of yield serve). A call there then
// makes no claim of its own: the server's lease stands for the card, and
// a claim of the caller's band would wait behind it for nothing, or ask
// it to yield. Any place this leaser kept for the model is given up. A
// ledger that does not answer says no, and the claim goes on as before.
func (l *Leaser) served(ctx context.Context, model string) bool {
	ctx, cancel := context.WithTimeout(ctx, statusWait)
	defer cancel()
	var st StatusReply
	if err := l.c.Call(ctx, "allotment.status", struct{}{}, &st); err != nil || st.Refused != nil {
		return false
	}
	if !st.ServedBy(l.c.cfg.Endpoint) {
		return false
	}
	key := l.holder + "\x00" + model
	l.mu.Lock()
	e, ok := l.m[key]
	drop := ok && e.refs == 0 && e.waiting == 0
	if drop {
		delete(l.m, key)
	}
	l.mu.Unlock()
	if drop {
		e.cancel()
		e.s.Release(context.Background())
	}
	return true
}

// Before is llm.Leaser: a lease for a call to this machine's model
// server, and nothing for a call to anywhere else or to an endpoint a
// model server holds the card for.
func (l *Leaser) Before(url, model string) (context.Context, func(), error) {
	if !SameEndpoint(url, l.c.cfg.Endpoint) || l.served(context.Background(), model) {
		return context.Background(), func() {}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), leaserWait)
	defer cancel()
	callCtx, done, err := l.Hold(ctx, l.holder, model)
	if err != nil {
		return nil, nil, fmt.Errorf("allotment: no lease on the card: %w", err)
	}
	return callCtx, done, nil
}

// Turn is the router's hook: a lease for one turn, waiting no longer
// than router_wait.
func (l *Leaser) Turn(ctx context.Context, holder, model string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, l.c.cfg.RouterWait)
	defer cancel()
	_, done, err := l.Hold(ctx, holder, model)
	return done, err
}

// Admit says whether a model call may start now. It does not wait in the
// queue: Pando's capture loop calls it. A claim that must wait keeps its
// place in the background and Admit says no until it is granted. A
// lease that was asked to yield is given up.
func (l *Leaser) Admit(ctx context.Context, model string) bool {
	if l.served(ctx, model) {
		return true
	}
	key := l.holder + "\x00" + model
	l.mu.Lock()
	_, existed := l.m[key]
	e := l.entry(l.holder, model)
	e.keep = true
	l.mu.Unlock()
	if !existed {
		select {
		case <-e.ready:
		case <-ctx.Done():
			return false
		case <-time.After(l.admitWait):
		}
	}
	l.mu.Lock()
	if !isReady(e) || e.err != nil {
		l.mu.Unlock()
		return false
	}
	if e.s.Proceed() {
		l.mu.Unlock()
		return true
	}
	release := e.refs == 0
	if release && l.m[key] == e {
		delete(l.m, key)
	}
	l.mu.Unlock()
	if release {
		e.s.Release(context.Background())
	}
	return false
}

// WaitAdmit is Admit that waits in the queue: a run that must use the card
// (a trial, the night's tend) waits for a held card, no longer than ctx.
// When ctx ends first it says no and the claim gives up its place. A
// lease asked to yield is given up and claimed again.
func (l *Leaser) WaitAdmit(ctx context.Context, model string) bool {
	if l.served(ctx, model) {
		return true
	}
	key := l.holder + "\x00" + model
	for {
		l.mu.Lock()
		e := l.entry(l.holder, model)
		e.waiting++
		l.mu.Unlock()
		select {
		case <-e.ready:
		case <-ctx.Done():
			l.mu.Lock()
			e.waiting--
			if e.waiting == 0 && e.refs == 0 && !isReady(e) {
				// Given up: the place in the queue goes too, even one a
				// admission kept.
				if l.m[key] == e {
					delete(l.m, key)
				}
				e.cancel()
			}
			l.mu.Unlock()
			return false
		}
		l.mu.Lock()
		e.waiting--
		if e.err != nil {
			l.mu.Unlock()
			return false
		}
		if e.s.Proceed() {
			e.keep = true
			l.mu.Unlock()
			return true
		}
		release := e.refs == 0
		if release && l.m[key] == e {
			delete(l.m, key)
		}
		l.mu.Unlock()
		if release {
			e.s.Release(context.Background())
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Close ends every claim of this leaser: a queued claim leaves the queue,
// and a held lease, one that lingers after its last call included, is
// released. A process calls it when its run ends, so the next run does not
// queue behind a lease nobody uses until its TTL runs out.
func (l *Leaser) Close(ctx context.Context) {
	l.mu.Lock()
	var held []*Session
	for k, e := range l.m {
		delete(l.m, k)
		e.cancel()
		held = append(held, e.s)
	}
	for _, s := range l.linger {
		held = append(held, s)
	}
	l.linger = nil
	l.mu.Unlock()
	for _, s := range held {
		s.Release(ctx)
	}
}
