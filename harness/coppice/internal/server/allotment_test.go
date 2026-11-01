package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/allotment"

	"github.com/opendaisugi/coppice/internal/proto"
)

// allotT0 is where an allotment test's clock starts.
var allotT0 = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

// allotClock is a clock a test moves by hand.
type allotClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *allotClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *allotClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeBackend is a model server that speaks no HTTP. It answers what a
// test set and counts its calls. No allotment test talks to a real one.
type fakeBackend struct {
	mu       sync.Mutex
	loaded   []allotment.Loaded
	err      error
	resident int
	released []string
}

func (f *fakeBackend) Name() string { return "fake" }

func (f *fakeBackend) Release(_ context.Context, _, model string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, model)
	return nil
}

func (f *fakeBackend) Resident(context.Context, string) ([]allotment.Loaded, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resident++
	return f.loaded, f.err
}

func (f *fakeBackend) calls() (resident int, released []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resident, append([]string(nil), f.released...)
}

func allotCard() allotment.Card {
	return allotment.Card{Host: "box", GPU: "0", Endpoint: "http://127.0.0.1:1", Backend: "fake", VRAMTotalMB: 10000}
}

// allotRig is a test server that is the arbiter of its own scratch data
// dir, with a clock, a backend, a RAM reading and a policy the test
// owns. It runs no daisugi and reads no real /proc.
type allotRig struct {
	*Server
	dir     string
	clock   *allotClock
	backend *fakeBackend
	policy  allotment.Policy
	cards   []allotment.Card
	ramMB   int
	ramOK   bool
}

func newAllotRigIn(t *testing.T, dir string, clock *allotClock, lock bool) *allotRig {
	t.Helper()
	s, err := New(Config{SocketPath: filepath.Join(dir, "server.sock"), DataDir: dir,
		StewardDir: filepath.Join(dir, "state", "coppice", "steward"), HookHome: dir})
	if err != nil {
		t.Fatal(err)
	}
	if lock {
		if err := s.AcquireStartLock(); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = s.Close() })
	r := &allotRig{Server: s, dir: dir, clock: clock, backend: &fakeBackend{},
		policy: allotment.DefaultPolicy(), cards: []allotment.Card{allotCard()}, ramMB: 20000, ramOK: true}
	s.allot.now = clock.Now
	s.allot.ram = func() (int, bool) { return r.ramMB, r.ramOK }
	s.allot.backendFor = func(string) (allotment.Backend, error) { return r.backend, nil }
	s.allot.loadPolicy = func() (allotment.Policy, []allotment.Card, error) { return r.policy, r.cards, nil }
	// A test never asks the real user manager for scopes, nor stops one.
	s.allot.listScopes = func() ([]string, error) { return nil, nil }
	s.allot.endScope = func(string) {}
	return r
}

func newAllotRig(t *testing.T) *allotRig {
	t.Helper()
	return newAllotRigIn(t, t.TempDir(), &allotClock{now: allotT0}, true)
}

// as decodes a reply's result into a wire struct, refusing any key the
// struct does not have.
func as[T any](t *testing.T, resp proto.Response) T {
	t.Helper()
	var v T
	if !resp.OK {
		t.Fatalf("the call failed: %+v", resp.Error)
	}
	b, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("the reply is not a %T: %v\n%s", v, err, b)
	}
	return v
}

func (r *allotRig) claim(t *testing.T, fields map[string]any) allotment.ClaimReply {
	t.Helper()
	req := map[string]any{"id": "c", "cmd": "allotment.claim"}
	for k, v := range fields {
		req[k] = v
	}
	return as[allotment.ClaimReply](t, call(t, r.Server, req))
}

func (r *allotRig) renew(t *testing.T, token uint64) allotment.RenewReply {
	t.Helper()
	return as[allotment.RenewReply](t, call(t, r.Server, map[string]any{"id": "r", "cmd": "allotment.renew", "token": token}))
}

func (r *allotRig) release(t *testing.T, token uint64) allotment.ReleaseReply {
	t.Helper()
	return as[allotment.ReleaseReply](t, call(t, r.Server, map[string]any{"id": "x", "cmd": "allotment.release", "token": token}))
}

// asPane sends a hello as a pane and then one request on the same
// connection, and answers the reply to the request.
func asPane(t *testing.T, s *Server, pane string, req map[string]any) proto.Response {
	t.Helper()
	hello, _ := json.Marshal(map[string]any{"id": "h", "cmd": "hello", "role": "pane", "pane": pane})
	body, _ := json.Marshal(req)
	got := roundTrip(t, s, string(hello), string(body))
	if !got[0].OK {
		t.Fatalf("hello: %+v", got[0].Error)
	}
	return got[1]
}

// asNamed is asPane for an operator connection that gave its name.
func asNamed(t *testing.T, s *Server, name string, req map[string]any) proto.Response {
	t.Helper()
	hello, _ := json.Marshal(map[string]any{"id": "h", "cmd": "hello", "name": name})
	body, _ := json.Marshal(req)
	got := roundTrip(t, s, string(hello), string(body))
	if !got[0].OK {
		t.Fatalf("hello: %+v", got[0].Error)
	}
	return got[1]
}

func TestNewRegistersTheAllotmentVerbs(t *testing.T) {
	s := newTestServer(t)
	for _, verb := range []string{"allotment.claim", "allotment.renew", "allotment.release",
		"allotment.status", "allotment.ads"} {
		if _, ok := s.handlers[verb]; !ok {
			t.Errorf("New did not register %s", verb)
		}
	}
}

func TestClaimRenewReleaseOverTheSocket(t *testing.T) {
	r := newAllotRig(t)
	got := r.claim(t, map[string]any{"holder": "follower", "model": "gemma", "band": "scavenger", "vram_mb": 6870})
	if got.Refused != nil || !got.Granted || got.Lease == nil {
		t.Fatalf("claim = %+v", got)
	}
	l := got.Lease
	if l.Owner != "local" || l.Holder != "follower" || l.Band != allotment.Scavenger || l.GPU != "0" {
		t.Errorf("lease = %+v", l.Lease)
	}
	if l.RemainingS != 60 || l.RenewInS != 5 {
		t.Errorf("remaining %d, renew in %d; want 60 and the notice of 5", l.RemainingS, l.RenewInS)
	}
	if got.Card == nil || got.Card.Endpoint != "http://127.0.0.1:1" || got.Card.Backend != "fake" {
		t.Errorf("the reply does not name the card to release through: %+v", got.Card)
	}
	if !got.Now.Equal(allotT0) {
		t.Errorf("now = %v", got.Now)
	}

	r.clock.advance(20 * time.Second)
	rn := r.renew(t, l.Token)
	if rn.Refused != nil || rn.Lease == nil || rn.Lease.RemainingS != 60 || rn.Lease.State != allotment.Held {
		t.Fatalf("renew = %+v", rn)
	}

	rel := r.release(t, l.Token)
	if rel.Refused != nil || rel.Unload {
		t.Fatalf("release with nobody waiting = %+v", rel)
	}
	if lost := r.renew(t, l.Token); lost.Refused == nil || lost.Refused.Code != allotment.CodeLeaseLost || lost.Lease != nil {
		t.Fatalf("renew after the release = %+v", lost)
	}
}

func TestAWaiterIsQueuedThenGrantedAndTheHolderIsToldToUnload(t *testing.T) {
	r := newAllotRig(t)
	holder := r.claim(t, map[string]any{"holder": "a", "model": "gemma"})
	q := as[allotment.ClaimReply](t, asNamed(t, r.Server, "bench", map[string]any{
		"id": "c", "cmd": "allotment.claim", "holder": "b", "model": "granite"}))
	if q.Granted || q.Queued == nil || q.Queued.Position != 1 || q.Queued.Owner != "local:bench" {
		t.Fatalf("second claim = %+v", q)
	}
	// A waiter learns of its grant at its next claim, so a lead repeats
	// within 2 s (the live trial of 2026-11-10 found it waiting 20).
	if q.RetryInS < 1 || q.RetryInS > 2 {
		t.Errorf("a lead waiter repeats in %d s, want 1 to 2", q.RetryInS)
	}
	rel := r.release(t, holder.Lease.Token)
	if !rel.Unload || rel.Model != "gemma" || rel.Endpoint != "http://127.0.0.1:1" || rel.Backend != "fake" {
		t.Fatalf("release = %+v", rel)
	}
	// The waiter repeats its claim and has its lease.
	again := as[allotment.ClaimReply](t, asNamed(t, r.Server, "bench", map[string]any{
		"id": "c", "cmd": "allotment.claim", "holder": "b", "model": "granite"}))
	if !again.Granted || again.Lease.Owner != "local:bench" {
		t.Fatalf("the waiter's next claim = %+v", again)
	}
	// The arbiter itself unloaded nothing: the holder does that.
	if _, released := r.backend.calls(); len(released) != 0 {
		t.Fatalf("the arbiter called Release on the backend: %v", released)
	}
}

// Hole H1 of the board's review: the owner is what the connection is,
// never what the request says.
func TestTheOwnerIsThePaneNotWhatTheRequestSays(t *testing.T) {
	r := newAllotRig(t)
	got := as[allotment.ClaimReply](t, asPane(t, r.Server, "w1:p7", map[string]any{
		"id": "c", "cmd": "allotment.claim", "holder": "local:phone", "vram_mb": 1000}))
	if got.Lease == nil || got.Lease.Owner != "pane:w1:p7" || got.Lease.Holder != "local:phone" {
		t.Fatalf("claim = %+v", got)
	}
	// A body that names an owner is a malformed request.
	bad := asPane(t, r.Server, "w1:p7", map[string]any{"id": "c", "cmd": "allotment.claim", "owner": "local:phone"})
	if bad.OK || bad.Error.Code != proto.ErrBadRequest {
		t.Fatalf("a claim that names its owner = %+v", bad)
	}
}

func TestANamedOperatorConnectionIsLocalColonName(t *testing.T) {
	r := newAllotRig(t)
	got := as[allotment.ClaimReply](t, asNamed(t, r.Server, "pando", map[string]any{
		"id": "c", "cmd": "allotment.claim", "vram_mb": 1000}))
	if got.Lease == nil || got.Lease.Owner != "local:pando" {
		t.Fatalf("claim = %+v", got)
	}
}

func TestAPaneClaimIsCappedAtLead(t *testing.T) {
	r := newAllotRig(t)
	got := as[allotment.ClaimReply](t, asPane(t, r.Server, "w1:p7", map[string]any{
		"id": "c", "cmd": "allotment.claim", "band": "interactive", "operator": true}))
	if got.Lease == nil || got.Lease.Band != allotment.Lead {
		t.Fatalf("claim = %+v", got)
	}
	if len(got.Notes) != 1 || got.Notes[0] != "band lowered to lead" {
		t.Fatalf("notes = %q", got.Notes)
	}
	// The operator's own explicit claim does reach interactive.
	op := newAllotRig(t)
	top := op.claim(t, map[string]any{"band": "interactive", "operator": true})
	if top.Lease == nil || top.Lease.Band != allotment.Interactive {
		t.Fatalf("operator claim = %+v", top)
	}
}

// A claim marked remote is a token owner, whoever sent it. The mark can
// only lower: here it brings the remote ceiling and the RAM guard.
func TestARemoteMarkMakesATokenOwner(t *testing.T) {
	r := newAllotRig(t)
	got := as[allotment.ClaimReply](t, asNamed(t, r.Server, "laptop", map[string]any{
		"id": "c", "cmd": "allotment.claim", "band": "lead", "vram_mb": 4000, "remote": true}))
	if got.Lease == nil || got.Lease.Owner != "token:laptop" || got.Lease.Band != allotment.Scavenger {
		t.Fatalf("claim = %+v", got)
	}
	low := newAllotRig(t)
	low.ramMB = 1000
	refused := low.claim(t, map[string]any{"vram_mb": 4000, "remote": true})
	if refused.Refused == nil || refused.Refused.Code != allotment.CodeLowRAM || refused.Granted {
		t.Fatalf("a remote claim under low RAM = %+v", refused)
	}
	// The machine's own caller is not guarded.
	if own := low.claim(t, map[string]any{"vram_mb": 4000}); !own.Granted {
		t.Fatalf("a local claim under low RAM = %+v", own)
	}
}

func TestARemoteLeaseYieldsWhenRAMFalls(t *testing.T) {
	r := newAllotRig(t)
	got := r.claim(t, map[string]any{"vram_mb": 4000, "remote": true})
	r.clock.advance(5 * time.Second)
	r.ramMB = 1000
	rn := r.renew(t, got.Lease.Token)
	if rn.Lease == nil || rn.Lease.State != allotment.Yielding || rn.Lease.YieldInS == nil || *rn.Lease.YieldInS != 30 {
		t.Fatalf("renew under low RAM = %+v", rn.Lease)
	}
}

// Each yield the ledger asks for goes to the server's log as one line,
// with the lease, the waiter and the rule, and the status keeps it.
func TestAYieldIsLoggedWithItsWaiterAndKeptInTheStatus(t *testing.T) {
	r := newAllotRig(t)
	var logged strings.Builder
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	held := r.claim(t, map[string]any{"holder": "llama-server", "band": "scavenger"})
	// The holder renews as a live one does, for past max_hold.
	for i := 0; i < 93; i++ {
		r.clock.advance(20 * time.Second)
		r.renew(t, held.Lease.Token)
	}
	r.claim(t, map[string]any{"holder": "pando-7", "band": "scavenger"})
	want := "llama-server (scavenger, interruptible, held 31 m) asked to yield to local pando-7 (scavenger): the hold rule, past its limit of 30 m"
	if !strings.Contains(logged.String(), want) {
		t.Fatalf("the log lacks %q:\n%s", want, logged.String())
	}
	st := as[allotment.StatusReply](t, call(t, r.Server, map[string]any{"id": "s", "cmd": "allotment.status"}))
	if len(st.Yields) != 1 || st.Yields[0].WaiterHolder != "pando-7" || st.Yields[0].Rule != allotment.RuleHold {
		t.Fatalf("status yields = %+v", st.Yields)
	}
}

func TestAMalformedAllotmentRequestIsBadRequest(t *testing.T) {
	r := newAllotRig(t)
	for name, req := range map[string]map[string]any{
		"a band outside the four": {"cmd": "allotment.claim", "band": "boss"},
		"an unknown key":          {"cmd": "allotment.claim", "priority": 9},
		"a yield that is not one": {"cmd": "allotment.claim", "yield": "never"},
		"a negative figure":       {"cmd": "allotment.claim", "vram_mb": -1},
		"a card that is not here": {"cmd": "allotment.claim", "gpu": "7"},
		"more than the card":      {"cmd": "allotment.claim", "vram_mb": 99999},
		"a renew with no token":   {"cmd": "allotment.renew"},
		"a release with no token": {"cmd": "allotment.release"},
		"a token that is text":    {"cmd": "allotment.renew", "token": "one"},
	} {
		req["id"] = "b"
		got := call(t, r.Server, req)
		if got.OK || got.Error.Code != proto.ErrBadRequest || got.Error.Message == "" {
			t.Errorf("%s: reply = %+v", name, got)
		}
	}
}

// The coppice error codes are a closed list. A refusal of the ledger is
// an answer inside an ok reply, never a new error code.
func TestLeaseLostIsARefusalNotAnErrorCode(t *testing.T) {
	r := newAllotRig(t)
	resp := call(t, r.Server, map[string]any{"id": "r", "cmd": "allotment.renew", "token": 42})
	if !resp.OK {
		t.Fatalf("a renew of a lost lease must be an ok reply: %+v", resp.Error)
	}
	got := as[allotment.RenewReply](t, resp)
	if got.Refused == nil || got.Refused.Code != allotment.CodeLeaseLost || got.Refused.Message == "" {
		t.Fatalf("renew = %+v", got)
	}
	// A late release is no refusal at all: it is normal after an expiry.
	if rel := r.release(t, 42); rel.Refused != nil || rel.Unload {
		t.Fatalf("release of an unknown token = %+v", rel)
	}
}

func TestSecondServerOnOneDataDirIsNotTheArbiter(t *testing.T) {
	first := newAllotRig(t)
	if got := first.claim(t, map[string]any{}); !got.Granted {
		t.Fatalf("the arbiter refused: %+v", got)
	}
	// A second server on the same data dir cannot take the start lock.
	second := newAllotRigIn(t, first.dir, first.clock, false)
	if err := second.AcquireStartLock(); err == nil {
		t.Fatal("two servers hold the start lock of one data dir")
	}
	for _, verb := range []string{"allotment.claim", "allotment.renew", "allotment.release"} {
		req := map[string]any{"id": "n", "cmd": verb}
		if verb != "allotment.claim" {
			req["token"] = 1
		}
		resp := call(t, second.Server, req)
		if !resp.OK {
			t.Fatalf("%s on a server that is not the arbiter: %+v", verb, resp.Error)
		}
		var body struct {
			Refused *allotment.Refusal `json:"refused"`
		}
		b, _ := json.Marshal(resp.Result)
		if err := json.Unmarshal(b, &body); err != nil || body.Refused == nil || body.Refused.Code != allotment.CodeNotArbiter {
			t.Errorf("%s = %s, want a not_arbiter refusal", verb, b)
		}
	}
	// It wrote nothing and changed nothing.
	if got := first.renew(t, 1); got.Lease == nil {
		t.Fatalf("the arbiter's lease was disturbed: %+v", got)
	}
}

func TestTheLedgerFileIsWrittenAtomically(t *testing.T) {
	r := newAllotRig(t)
	r.claim(t, map[string]any{"holder": "a", "model": "gemma"})
	path := filepath.Join(r.dir, "allotment-ledger.json")
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("no ledger file after a grant: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("the ledger file has mode %v, want 0600", st.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	loaded, err := allotment.LoadState(raw, allotment.DefaultPolicy(), []allotment.Card{allotCard()})
	if err != nil || len(loaded.Leases) != 1 {
		t.Fatalf("the ledger file does not load: %v, %+v", err, loaded.Leases)
	}
	left, _ := filepath.Glob(filepath.Join(r.dir, "allotment-ledger.json.tmp*"))
	if len(left) != 0 {
		t.Errorf("a temporary file was left behind: %v", left)
	}
}

func TestABadLedgerFileIsMovedAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "allotment-ledger.json")
	if err := os.WriteFile(path, []byte("not a ledger"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newAllotRigIn(t, dir, &allotClock{now: allotT0}, true)
	if got := r.claim(t, map[string]any{}); !got.Granted {
		t.Fatalf("the arbiter did not start empty after a bad file: %+v", got)
	}
	aside, _ := filepath.Glob(path + ".bad-*")
	if len(aside) != 1 {
		t.Fatalf("the bad file was not moved aside: %v", aside)
	}
	if b, _ := os.ReadFile(aside[0]); string(b) != "not a ledger" {
		t.Errorf("the file moved aside is not the bad one: %q", b)
	}
}

// I8, through the driver: a restart raises the epoch and loses nobody.
func TestARestartRaisesTheEpoch(t *testing.T) {
	dir := t.TempDir()
	clock := &allotClock{now: allotT0}
	first := newAllotRigIn(t, dir, clock, true)
	got := first.claim(t, map[string]any{"holder": "a", "model": "gemma"})
	if got.Lease.Epoch != 1 {
		t.Fatalf("the first start has epoch %d, want 1", got.Lease.Epoch)
	}
	_ = first.Close()

	clock.advance(10 * time.Minute) // far past the TTL
	second := newAllotRigIn(t, dir, clock, true)
	rn := second.renew(t, got.Lease.Token)
	if rn.Lease == nil || rn.Lease.RemainingS != 60 {
		t.Fatalf("the live holder lost its lease across the restart: %+v", rn)
	}
	next := second.claim(t, map[string]any{"holder": "b", "vram_mb": 0})
	if next.Queued == nil {
		t.Fatalf("second claim = %+v", next)
	}
	rel := second.release(t, got.Lease.Token)
	if rel.Refused != nil {
		t.Fatalf("release = %+v", rel)
	}
	again := second.claim(t, map[string]any{"holder": "b"})
	if !again.Granted || again.Lease.Epoch != 2 || again.Lease.Token <= got.Lease.Token {
		t.Fatalf("after the restart: %+v", again.Lease)
	}
}

func (r *allotRig) status(t *testing.T) allotment.StatusReply {
	t.Helper()
	return as[allotment.StatusReply](t, call(t, r.Server, map[string]any{"id": "s", "cmd": "allotment.status"}))
}

func (r *allotRig) ads(t *testing.T) allotment.AdsReply {
	t.Helper()
	return as[allotment.AdsReply](t, call(t, r.Server, map[string]any{"id": "a", "cmd": "allotment.ads"}))
}

func TestStatusOverTheSocket(t *testing.T) {
	r := newAllotRig(t)
	empty := r.status(t)
	if empty.Refused != nil || len(empty.Cards) != 1 || len(empty.Cards[0].Leases) != 0 || empty.Epoch != 1 {
		t.Fatalf("status of an empty ledger = %+v", empty)
	}
	r.claim(t, map[string]any{"holder": "bench", "model": "granite", "estimate_s": 2400})
	asNamed(t, r.Server, "pando", map[string]any{"id": "c", "cmd": "allotment.claim", "holder": "follower", "band": "scavenger"})
	r.clock.advance(21 * time.Second)
	st := r.status(t)
	c := st.Cards[0]
	if len(c.Leases) != 1 || c.Leases[0].Holder != "bench" || c.Leases[0].HeldS != 21 {
		t.Fatalf("leases = %+v", c.Leases)
	}
	if len(c.Queue) != 1 || c.Queue[0].Owner != "local:pando" || c.Queue[0].WaitS != 21 {
		t.Fatalf("queue = %+v", c.Queue)
	}
	if c.NextReleaseS == nil || *c.NextReleaseS != 2400-21 || c.NextReleaseWhy != allotment.WhyDeclared {
		t.Fatalf("next release = %v (%s)", c.NextReleaseS, c.NextReleaseWhy)
	}
	// A status read drops what ran out of time: nobody renewed for a minute.
	r.clock.advance(60 * time.Second)
	if st := r.status(t); len(st.Cards[0].Leases) != 0 || len(st.Cards[0].Queue) != 0 {
		t.Fatalf("status kept a dead lease or a dead waiter: %+v", st.Cards[0])
	}
}

func TestAdsCarryThePolicyKeys(t *testing.T) {
	r := newAllotRig(t)
	r.policy.RemoteCeiling = allotment.Lead
	got := r.ads(t)
	if got.Refused != nil || len(got.Ads) != 1 {
		t.Fatalf("ads = %+v", got)
	}
	a := got.Ads[0]
	if a.Host != "box" || a.GPU != "0" || a.Backend != "fake" || a.VRAMTotalMB != 10000 || a.VRAMFreeMB != 10000 {
		t.Errorf("ad = %+v", a)
	}
	if !a.Offered || a.RemoteCeiling != allotment.Lead || a.RAMFreeMB != 20000 || a.OwnerAtKeyboard || a.Epoch != 1 {
		t.Errorf("ad = %+v", a)
	}
	if !got.Now.Equal(allotT0) {
		t.Errorf("now = %v", got.Now)
	}
}

func TestStatusAndAdsOfAServerThatIsNotTheArbiter(t *testing.T) {
	first := newAllotRig(t)
	first.status(t)
	second := newAllotRigIn(t, first.dir, first.clock, false)
	if got := second.status(t); got.Refused == nil || got.Refused.Code != allotment.CodeNotArbiter {
		t.Fatalf("status = %+v", got)
	}
	if got := second.ads(t); got.Refused == nil || got.Refused.Code != allotment.CodeNotArbiter || len(got.Ads) != 0 {
		t.Fatalf("ads = %+v", got)
	}
}

func TestStatusAndAdsTakeNoParameters(t *testing.T) {
	r := newAllotRig(t)
	for _, verb := range []string{"allotment.status", "allotment.ads"} {
		got := call(t, r.Server, map[string]any{"id": "s", "cmd": verb, "reload": true})
		if got.OK || got.Error.Code != proto.ErrBadRequest {
			t.Errorf("%s with a parameter = %+v", verb, got)
		}
	}
}

func TestNoDaisugiMeansDefaultsAndANote(t *testing.T) {
	r := newAllotRig(t)
	r.Server.allot.loadPolicy = func() (allotment.Policy, []allotment.Card, error) {
		return allotment.Policy{}, nil, os.ErrNotExist
	}
	st := r.status(t)
	if st.Refused != nil || len(st.Cards) != 0 {
		t.Fatalf("status = %+v", st)
	}
	if len(st.Notes) != 1 || !strings.Contains(st.Notes[0], "default policy") {
		t.Fatalf("notes = %q", st.Notes)
	}
	// With no card a claim has nothing to claim, and says so.
	got := call(t, r.Server, map[string]any{"id": "c", "cmd": "allotment.claim"})
	if got.OK || got.Error.Code != proto.ErrBadRequest {
		t.Fatalf("claim with no card = %+v", got)
	}
}

// fakeAllotDaisugi makes COPPICE_DAISUGI_BIN a script that logs its argv
// and prints body. No test runs a real daisugi.
func fakeAllotDaisugi(t *testing.T, body string, exit int) (logPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "argv.log")
	out := filepath.Join(dir, "out.json")
	if err := os.WriteFile(out, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + logPath + "'\ncat '" + out + "'\nexit " + fmt.Sprint(exit) + "\n"
	bin := filepath.Join(dir, "daisugi")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPPICE_DAISUGI_BIN", bin)
	return logPath
}

// realLoader is a rig that reads its policy the way a real server does:
// by running the daisugi binary, which here is a fake.
func realLoader(t *testing.T) *allotRig {
	t.Helper()
	r := newAllotRig(t)
	r.Server.allot.loadPolicy = nil
	return r
}

func TestThePolicyComesFromDaisugiAllotmentConfig(t *testing.T) {
	policy := allotment.DefaultPolicy()
	policy.MaxHold = 100 * time.Second
	policy.Owners = map[string]allotment.OwnerRule{"pane": {Share: 2, Ceiling: allotment.Scavenger, HasCeiling: true}}
	body, err := json.Marshal(allotment.ConfigReply{Mode: "on", Policy: policy, Cards: []allotment.Card{allotCard()}})
	if err != nil {
		t.Fatal(err)
	}
	logPath := fakeAllotDaisugi(t, string(body), 0)
	r := realLoader(t)
	st := r.status(t)
	if len(st.Notes) != 0 || len(st.Cards) != 1 || st.Cards[0].GPU != "0" {
		t.Fatalf("status = %+v", st)
	}
	argv, _ := os.ReadFile(logPath)
	if strings.TrimSpace(string(argv)) != "allotment config --json" {
		t.Fatalf("daisugi was run with %q", argv)
	}
	// The policy is in force: a pane is capped at scavenger here.
	got := as[allotment.ClaimReply](t, asPane(t, r.Server, "w1:p1", map[string]any{"id": "c", "cmd": "allotment.claim", "band": "lead"}))
	if got.Lease == nil || got.Lease.Band != allotment.Scavenger || got.Lease.Share != 2 {
		t.Fatalf("claim = %+v", got.Lease)
	}
}

func TestABadConfigReplyMeansDefaultsAndANote(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		exit int
	}{
		"not json":       {"allotment is not in this binary yet.", 0},
		"exit 2":         {"", 2},
		"an unknown key": {`{"mode":"on","policy":{"max_call_s":30},"cards":[]}`, 0},
		"a bad band":     {`{"mode":"on","policy":{"remote_ceiling":"boss"},"cards":[]}`, 0},
		"extra top key":  {`{"mode":"on","policy":{},"cards":[],"secret":1}`, 0},
	} {
		fakeAllotDaisugi(t, c.body, c.exit)
		r := realLoader(t)
		st := r.status(t)
		if len(st.Cards) != 0 || len(st.Notes) != 1 || !strings.Contains(st.Notes[0], "default policy") {
			t.Errorf("%s: status = %+v", name, st)
		}
	}
}

func TestOwnerAtKeyboardFollowsPresence(t *testing.T) {
	r := newAllotRig(t)
	if r.ads(t).Ads[0].OwnerAtKeyboard {
		t.Fatal("nobody is attached, and the ad says the owner is at the keyboard")
	}
	// A named operator connection that looks at a pane is a person here.
	_, _, stop := named(t, r.Server, "alice")
	defer stop()
	r.Server.mu.Lock()
	for c := range r.Server.clients {
		if name, _ := c.Who(); name == "alice" {
			c.mu.Lock()
			c.Attached["w1:p1"] = nil
			c.mu.Unlock()
		}
	}
	r.Server.mu.Unlock()
	if !r.ads(t).Ads[0].OwnerAtKeyboard {
		t.Fatal("a named operator is attached to a pane, and the ad does not say so")
	}
}

func (r *allotRig) load(models ...string) {
	r.backend.mu.Lock()
	defer r.backend.mu.Unlock()
	r.backend.loaded = nil
	for _, m := range models {
		r.backend.loaded = append(r.backend.loaded, allotment.Loaded{Model: m, VRAMMB: 5000})
	}
}

// The board's review, section 2.2: the resident record is ground truth
// from the backend, read before a grant.
func TestAClaimIsPrecededByAnObservation(t *testing.T) {
	r := newAllotRig(t)
	r.load("gemma")
	got := r.claim(t, map[string]any{"holder": "a", "model": "granite"})
	if got.ResidentSource != allotment.SourceObserved || len(got.Resident) != 1 || got.Resident[0].Model != "gemma" {
		t.Fatalf("the grant does not say what is loaded: %+v from %q", got.Resident, got.ResidentSource)
	}
	if n, _ := r.backend.calls(); n != 1 {
		t.Fatalf("the backend was read %d times before one claim, want 1", n)
	}
}

func TestTheObservationIsCachedForTwoSeconds(t *testing.T) {
	r := newAllotRig(t)
	r.claim(t, map[string]any{"holder": "a", "vram_mb": 1000})
	r.clock.advance(time.Second)
	r.claim(t, map[string]any{"holder": "b", "vram_mb": 1000})
	r.status(t)
	if n, _ := r.backend.calls(); n != 1 {
		t.Fatalf("the backend was read %d times in two seconds, want 1", n)
	}
	r.clock.advance(2 * time.Second)
	r.status(t)
	if n, _ := r.backend.calls(); n != 2 {
		t.Fatalf("the backend was read %d times, want 2 once the reading is old", n)
	}
}

// A renew is the hot path: a background holder renews every five
// seconds. It reads the host's RAM and never the backend.
func TestARenewNeverReadsTheBackend(t *testing.T) {
	r := newAllotRig(t)
	got := r.claim(t, map[string]any{"holder": "a"})
	before, _ := r.backend.calls()
	for i := 0; i < 5; i++ {
		r.clock.advance(5 * time.Second)
		r.renew(t, got.Lease.Token)
	}
	if after, _ := r.backend.calls(); after != before {
		t.Fatalf("five renews read the backend %d times", after-before)
	}
}

func TestASilentBackendFallsBackToReports(t *testing.T) {
	r := newAllotRig(t)
	r.backend.err = context.DeadlineExceeded
	got := r.claim(t, map[string]any{"holder": "a", "model": "gemma", "vram_mb": 6870})
	if got.ResidentSource != allotment.SourceReported || len(got.Resident) != 1 || got.Resident[0].Model != "gemma" {
		t.Fatalf("with a silent backend: %+v from %q", got.Resident, got.ResidentSource)
	}
	if st := r.status(t); st.Cards[0].ResidentSource != allotment.SourceReported {
		t.Fatalf("status source = %q", st.Cards[0].ResidentSource)
	}
	// It answers again, and the record is ground truth again.
	r.backend.err = nil
	r.load("gemma", "phi")
	r.clock.advance(3 * time.Second)
	if st := r.status(t); st.Cards[0].ResidentSource != allotment.SourceObserved || len(st.Cards[0].Loaded) != 2 {
		t.Fatalf("status once the backend answers = %+v", st.Cards[0])
	}
}

func TestABackendThisBinaryDoesNotKnowIsNotObserved(t *testing.T) {
	r := newAllotRig(t)
	r.Server.allot.backendFor = allotment.BackendFor // the real registry: it has no "fake"
	got := r.claim(t, map[string]any{"holder": "a", "model": "gemma"})
	if !got.Granted || got.ResidentSource != allotment.SourceReported {
		t.Fatalf("claim on a card of an unknown backend = %+v", got)
	}
}

func TestAStrayModelShowsAsNoLease(t *testing.T) {
	r := newAllotRig(t)
	r.load("gemma", "stray")
	r.claim(t, map[string]any{"holder": "a", "model": "gemma", "vram_mb": 5000})
	st := r.status(t)
	c := st.Cards[0]
	if len(c.Unleased) != 1 || c.Unleased[0].Model != "stray" {
		t.Fatalf("unleased = %+v", c.Unleased)
	}
	// The next claimant is told, so it can free the card.
	next := r.claim(t, map[string]any{"holder": "b", "model": "granite", "vram_mb": 1000})
	if len(next.Unleased) != 1 || next.Unleased[0].Model != "stray" {
		t.Fatalf("the claim reply's unleased = %+v", next.Unleased)
	}
}

// What is loaded changes the order: a waiter for the loaded model goes
// first. Through the driver, this is the observation doing its work.
func TestAWaiterForTheObservedModelGoesFirst(t *testing.T) {
	r := newAllotRig(t)
	r.load("gemma")
	holder := r.claim(t, map[string]any{"holder": "h", "model": "gemma"})
	asNamed(t, r.Server, "other", map[string]any{"id": "c", "cmd": "allotment.claim", "model": "granite"})
	r.clock.advance(10 * time.Second)
	asNamed(t, r.Server, "same", map[string]any{"id": "c", "cmd": "allotment.claim", "model": "gemma"})
	rel := r.release(t, holder.Lease.Token)
	if rel.Unload {
		t.Fatalf("the release unloaded the model the next holder wants: %+v", rel)
	}
	st := r.status(t)
	if len(st.Cards[0].Leases) != 1 || st.Cards[0].Leases[0].Owner != "local:same" {
		t.Fatalf("leases = %+v", st.Cards[0].Leases)
	}
}

// ADR-0020: the floor supervises and does not act. The arbiter reads
// what is loaded, and never frees a card.
func TestTheDriverNeverCallsRelease(t *testing.T) {
	r := newAllotRig(t)
	r.load("gemma")
	a := r.claim(t, map[string]any{"holder": "a", "model": "gemma"})
	asNamed(t, r.Server, "b", map[string]any{"id": "c", "cmd": "allotment.claim", "model": "granite"})
	r.clock.advance(5 * time.Second)
	r.renew(t, a.Lease.Token)
	rel := r.release(t, a.Lease.Token)
	r.status(t)
	r.ads(t)
	r.clock.advance(2 * time.Minute)
	r.status(t)
	if !rel.Unload {
		t.Fatalf("the scenario did not reach an unload: %+v", rel)
	}
	if _, released := r.backend.calls(); len(released) != 0 {
		t.Fatalf("the arbiter called Release on the backend: %v", released)
	}
}

// ticking is a rig whose 5 s tick is a channel the test feeds. tick
// sends one and waits until the driver has handled it.
func ticking(t *testing.T) (r *allotRig, tick func()) {
	t.Helper()
	r = newAllotRig(t)
	ch := make(chan time.Time)
	done := make(chan struct{}, 16)
	r.Server.allot.tick = ch
	r.Server.allot.ticked = done
	return r, func() {
		t.Helper()
		select {
		case ch <- r.clock.Now():
		case <-time.After(5 * time.Second):
			t.Fatal("the driver's loop did not take the tick")
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the driver's loop did not finish the tick")
		}
	}
}

// writes counts the writes a server makes into its data dir.
func writes(s *Server) *int {
	n := new(int)
	var mu sync.Mutex
	s.beforeDataWrite = func() { mu.Lock(); *n++; mu.Unlock() }
	return n
}

func TestTheSaveIsDebounced(t *testing.T) {
	r, tick := ticking(t)
	n := writes(r.Server)
	r.claim(t, map[string]any{"holder": "a", "vram_mb": 1000})
	if *n != 1 {
		t.Fatalf("the first grant made %d writes, want 1", *n)
	}
	// Three more changes within five seconds: nothing more is written.
	for _, h := range []string{"b", "c", "d"} {
		r.clock.advance(time.Second)
		r.claim(t, map[string]any{"holder": h, "vram_mb": 1000})
	}
	if *n != 1 {
		t.Fatalf("four grants in three seconds made %d writes, want 1", *n)
	}
	r.clock.advance(2 * time.Second)
	tick()
	if *n != 2 {
		t.Fatalf("after five seconds and a tick there are %d writes, want 2", *n)
	}
	raw, _ := os.ReadFile(filepath.Join(r.dir, "allotment-ledger.json"))
	loaded, err := allotment.LoadState(raw, r.policy, r.cards)
	if err != nil || len(loaded.Leases) != 4 {
		t.Fatalf("the file after the tick holds %d leases (%v), want 4", len(loaded.Leases), err)
	}
	// A tick with nothing new writes nothing.
	r.clock.advance(5 * time.Second)
	tick()
	if *n != 2 {
		t.Fatalf("a tick with nothing new made a write: %d", *n)
	}
}

// The box has one spinning disk. A renew must never write the file.
func TestARenewNeverWritesTheFile(t *testing.T) {
	r, tick := ticking(t)
	got := r.claim(t, map[string]any{"holder": "a"})
	n := writes(r.Server)
	for i := 0; i < 6; i++ {
		r.clock.advance(10 * time.Second)
		r.renew(t, got.Lease.Token)
		tick()
	}
	if *n != 0 {
		t.Fatalf("a minute of renews and ticks made %d writes", *n)
	}
}

func TestShutdownWritesADirtyLedger(t *testing.T) {
	r, _ := ticking(t)
	r.claim(t, map[string]any{"holder": "a", "vram_mb": 1000})
	r.clock.advance(time.Second)
	r.claim(t, map[string]any{"holder": "b", "vram_mb": 1000}) // inside the debounce: not on disk yet
	_ = r.Close()
	raw, err := os.ReadFile(filepath.Join(r.dir, "allotment-ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := allotment.LoadState(raw, r.policy, r.cards)
	if err != nil || len(loaded.Leases) != 2 {
		t.Fatalf("the file after Close holds %d leases (%v), want 2", len(loaded.Leases), err)
	}
}

func TestATickDropsADeadLeaseAndServesTheWaiter(t *testing.T) {
	r, tick := ticking(t)
	r.claim(t, map[string]any{"holder": "dead"})
	r.clock.advance(50 * time.Second)
	asNamed(t, r.Server, "waiter", map[string]any{"id": "c", "cmd": "allotment.claim"})
	r.clock.advance(10 * time.Second)
	tick() // nobody called a verb: the tick alone moves the ledger
	r.Server.allot.mu.Lock()
	leases := r.Server.allot.state.Leases
	r.Server.allot.mu.Unlock()
	if len(leases) != 1 || leases[0].Owner != "local:waiter" {
		t.Fatalf("after the tick: %+v", leases)
	}
}

func TestAnIdleLedgerDoesNotTick(t *testing.T) {
	r, tick := ticking(t)
	r.status(t) // start the arbiter; the ledger is empty
	before, _ := r.backend.calls()
	r.Server.allot.mu.Lock()
	was := r.Server.allot.state
	r.Server.allot.mu.Unlock()
	for i := 0; i < 3; i++ {
		r.clock.advance(5 * time.Second)
		tick()
	}
	r.Server.allot.mu.Lock()
	is := r.Server.allot.state
	r.Server.allot.mu.Unlock()
	if !is.UsageAt.Equal(was.UsageAt) {
		t.Fatal("an empty ledger was stepped by a tick")
	}
	if after, _ := r.backend.calls(); after != before {
		t.Fatalf("an empty ledger read the backend %d times on its ticks", after-before)
	}
}

func TestAnExpiryEmitsAnEvent(t *testing.T) {
	r, tick := ticking(t)
	send, next, stop := stream(t, r.Server)
	defer stop()
	send(`{"id":"s","cmd":"events.subscribe","kinds":["allotment"]}`)
	okReply(t, next())

	r.claim(t, map[string]any{"holder": "a", "model": "gemma"})
	ev := next()
	if ev["event"] != "allotment" {
		t.Fatalf("after a grant the subscriber got %v", ev)
	}
	b, _ := json.Marshal(ev["status"])
	var st allotment.StatusReply
	if err := json.Unmarshal(b, &st); err != nil || len(st.Cards) != 1 || len(st.Cards[0].Leases) != 1 {
		t.Fatalf("the event does not carry the status: %s", b)
	}

	r.clock.advance(61 * time.Second)
	tick()
	ev = next()
	b, _ = json.Marshal(ev["status"])
	st = allotment.StatusReply{}
	if err := json.Unmarshal(b, &st); err != nil || ev["event"] != "allotment" || len(st.Cards[0].Leases) != 0 {
		t.Fatalf("after the expiry the subscriber got %s", b)
	}
}

func TestThePolicyIsReadAgainEveryFiveMinutes(t *testing.T) {
	r, tick := ticking(t)
	if a := r.ads(t).Ads[0]; a.RemoteCeiling != allotment.Scavenger {
		t.Fatalf("ad = %+v", a)
	}
	r.policy.RemoteCeiling = allotment.Lead // the owner edits the config
	r.clock.advance(4 * time.Minute)
	tick()
	if a := r.ads(t).Ads[0]; a.RemoteCeiling != allotment.Scavenger {
		t.Fatal("the policy was read again before five minutes had passed")
	}
	r.clock.advance(time.Minute)
	tick()
	if a := r.ads(t).Ads[0]; a.RemoteCeiling != allotment.Lead {
		t.Fatal("the policy was not read again after five minutes")
	}
	// A config that turns bad keeps the policy in force, and says so.
	r.Server.allot.loadPolicy = func() (allotment.Policy, []allotment.Card, error) {
		return allotment.Policy{}, nil, os.ErrInvalid
	}
	r.clock.advance(5 * time.Minute)
	tick()
	st := r.status(t)
	if len(st.Cards) != 1 || len(st.Notes) != 1 || !strings.Contains(st.Notes[0], "keeps the policy") {
		t.Fatalf("status after a bad reload = %+v", st)
	}
	if a := r.ads(t).Ads[0]; a.RemoteCeiling != allotment.Lead {
		t.Fatal("a bad reload replaced the policy in force")
	}
}

// The memory guard, part A: two heavy jobs hold memory together, a third
// waits for the budget, and while the early warning is on nothing more
// is granted.
func TestTheLedgerGrantsMemoryByBudgetAndHoldsItWhileTheWarningIsOn(t *testing.T) {
	r := newAllotRig(t)
	r.policy.RAMBudgetMB, r.policy.RAMReserveMB = 12000, 6000
	r.cards = append(r.cards, allotment.Card{Host: "box", GPU: allotment.RAMCard, Backend: allotment.BackendRAM, VRAMTotalMB: 12000})
	r.ramMB = 30000
	one := r.claim(t, map[string]any{"holder": "build-1", "gpu": "ram", "vram_mb": 5000})
	two := r.claim(t, map[string]any{"holder": "shard-2", "gpu": "ram", "vram_mb": 5000})
	if !one.Granted || !two.Granted {
		t.Fatalf("two jobs that fit the budget: %+v, %+v", one, two)
	}
	if three := r.claim(t, map[string]any{"holder": "bench-3", "gpu": "ram", "vram_mb": 5000}); three.Granted || three.Queued == nil {
		t.Fatalf("a third job over the budget: %+v", three)
	}
	// The warning comes on. A job ends, so the budget now fits the
	// waiter, but it still waits: at the release and at its next claim.
	r.memHeld.Store(true)
	r.release(t, one.Lease.Token)
	if three := r.claim(t, map[string]any{"holder": "bench-3", "gpu": "ram", "vram_mb": 5000}); three.Granted {
		t.Fatalf("memory was granted while the warning is on: %+v", three)
	}
	// The graphics card is not held up by the warning.
	if gpu := r.claim(t, map[string]any{"holder": "bench", "model": "m"}); !gpu.Granted {
		t.Fatalf("the graphics card was held by the memory warning: %+v", gpu)
	}
	r.memHeld.Store(false)
	if three := r.claim(t, map[string]any{"holder": "bench-3", "gpu": "ram", "vram_mb": 5000}); !three.Granted {
		t.Fatalf("after the warning the job still waits: %+v", three)
	}
}
