package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"daisugi-verify/allotment"

	"github.com/opendaisugi/coppice/internal/proto"
)

// The allotment verbs. Allotment shares each GPU among the callers of
// local models (ADR-0031). The ledger is one pure function,
// allotment.Step. This file is its driver: it maps a request to an
// event, runs the step, and performs the effects.
//
// The driver never loads, unloads or prompts a model. A holder frees
// the card. So the floor still supervises and does not act (ADR-0020).
//
// The arbiter of a data dir is the server that holds its start lock. A
// server that does not hold it answers every allotment verb with a
// not_arbiter refusal and touches nothing.
//
// A refusal of the ledger is part of an ok reply. The error codes of
// this protocol are a closed list, and a refusal is an answer.

// allotLedgerFile is the ledger file in the data dir.
const allotLedgerFile = "allotment-ledger.json"

// allotDriver is the state of the driver. mu guards all of it, and one
// allotment verb runs at a time.
type allotDriver struct {
	mu sync.Mutex
	// started is set at the first allotment verb. arbiter says whether
	// this server then held the start lock.
	started bool
	arbiter bool
	state   allotment.State
	// fileNote and policyNote go into every status reply: that the ledger
	// file was moved aside, or that the policy could not be read.
	fileNote   string
	policyNote string
	// dirty is set when the ledger file is behind the state, and lastSave
	// is when it was last written. The file is written at most once in
	// allotSaveEvery: this box has one spinning disk.
	dirty    bool
	lastSave time.Time
	// notify is set when the floor has something new to show.
	notify bool
	// at is the time of the last step. A reply is built at that instant,
	// so the times in it agree with the ledger to the second.
	at time.Time
	// policyAt is when the policy was last read.
	policyAt time.Time
	// stop ends the loop, and done says it has ended.
	stop chan struct{}
	done chan struct{}
	// tick and ticked are for a test: its own tick, and a signal after
	// each one is handled.
	tick   <-chan time.Time
	ticked chan struct{}
	// observedAt is when each card's backend was last asked what it has
	// loaded, by gpu.
	observedAt map[string]time.Time

	// The four below are what the driver reads from outside. A test
	// replaces them; a real server uses the defaults. A nil loadPolicy
	// means the real one: run daisugi allotment config.
	// card is the graphics card as the card watch reads it; nil means
	// the real one. strays is the processes on the card that no lease
	// covers, as of the last read, and strayNamed the ones already
	// named on the floor.
	cardWorld  cardWorld
	strays     []cardStray
	strayNamed map[int]bool
	now        func() time.Time
	ram        func() (int, bool)
	backendFor func(name string) (allotment.Backend, error)
	loadPolicy func() (allotment.Policy, []allotment.Card, error)
	// endScope stops the scope of a lease that ended (scope.join). nil
	// means the real one: allotScopeEnded, off the ledger's lock, since it
	// asks systemd. A test records the units.
	endScope func(unit string)
	// listScopes lists the user manager's lease scopes at a start whose
	// ledger file was moved aside. nil means the real one: scopeList.
	listScopes func() ([]string, error)
}

func newAllotDriver() *allotDriver {
	return &allotDriver{
		now:        func() time.Time { return time.Now().UTC() },
		ram:        func() (int, bool) { return ramFreeMB(meminfoPath) },
		backendFor: allotment.BackendFor,
	}
}

// The driver's own times. The ledger is brought up to the clock every
// allotTickEvery while it holds a lease or a waiter, so the floor's view
// moves without a caller. The ledger file is written at most once in
// allotSaveEvery. The policy is read again every allotPolicyEvery, so a
// change of the config takes effect within that time.
const (
	allotTickEvery   = 5 * time.Second
	allotSaveEvery   = 5 * time.Second
	allotPolicyEvery = 5 * time.Minute
)

// The status read of a backend: how long it may take, and how long an
// answer is good for. A claim waits for it, so it is short.
const (
	allotObserveTimeout = 500 * time.Millisecond
	allotObserveEvery   = 2 * time.Second
)

// allotObserve reads ground truth into the ledger before an event that
// may grant: what each card's backend has loaded, and the host's free
// RAM. It is a status read. The driver calls Resident on a backend and
// nothing else: it never loads, unloads or prompts a model.
//
// A backend that does not answer, or one this binary does not know,
// gives no reading, and the ledger falls back to what holders reported.
// The caller holds d.mu.
func (s *Server) allotObserve() {
	d := s.allot
	now := d.now()
	ram, ramKnown := s.allotRAM()
	fresh := false
	for _, card := range d.state.Cards {
		if at, ok := d.observedAt[card.GPU]; ok && now.Sub(at) < allotObserveEvery {
			continue
		}
		if d.observedAt == nil {
			d.observedAt = map[string]time.Time{}
		}
		d.observedAt[card.GPU] = now
		ev := allotment.EvObserve{GPU: card.GPU, RAMFreeMB: ram, RAMKnown: ramKnown}
		if backend, err := d.backendFor(card.Backend); err == nil && card.Endpoint != "" {
			ctx, cancel := context.WithTimeout(context.Background(), allotObserveTimeout)
			loaded, err := backend.Resident(ctx, card.Endpoint)
			cancel()
			if err == nil {
				ev.Loaded, ev.LoadedKnown = loaded, true
			}
		}
		s.allotStep(ev)
		fresh = true
	}
	if !fresh {
		// The cards' readings are still good; the RAM is read every time.
		s.allotStep(allotment.EvObserve{RAMFreeMB: ram, RAMKnown: ramKnown})
	}
}

// allotRAM is the host's free RAM as the ledger is told it. While the
// early warning is on (memory pressure over the warning level) it is
// zero: the ledger then grants no memory and takes no remote claim until
// the pressure has fallen. Free pages can look plentiful while the
// machine stalls in reclaim, which is what the pressure measures.
func (s *Server) allotRAM() (int, bool) {
	if s.MemoryHeld() {
		return 0, true
	}
	return s.allot.ram()
}

// allotConfigTimeout bounds the one daisugi run that reads the policy.
const allotConfigTimeout = 3 * time.Second

// allotConfigFromDaisugi reads the policy and the cards by running
// `daisugi allotment config --json`, so the allotment section of the
// config is parsed in one place. It runs in the steward's neutral
// directory, in a process group of its own that dies with the limit,
// with its output capped, the way floor.machines reads the profiles.
func (s *Server) allotConfigFromDaisugi() (allotment.Policy, []allotment.Card, error) {
	ctx, cancel := context.WithTimeout(context.Background(), allotConfigTimeout)
	defer cancel()
	if err := os.MkdirAll(s.neutralDir(), 0o700); err != nil {
		return allotment.Policy{}, nil, err
	}
	cmd := exec.CommandContext(ctx, daisugiBin(), "allotment", "config", "--json")
	cmd.Dir = s.neutralDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &limitedBuffer{b: &out, max: 1 << 20}
	if err := cmd.Run(); err != nil {
		return allotment.Policy{}, nil, fmt.Errorf("daisugi allotment config did not answer (%v)", err)
	}
	// A policy is read over the defaults, and a key this binary does not
	// know is an error: the arbiter never runs half a policy.
	reply := allotment.ConfigReply{Policy: allotment.DefaultPolicy()}
	dec := json.NewDecoder(bytes.NewReader(out.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reply); err != nil {
		return allotment.Policy{}, nil, fmt.Errorf("daisugi allotment config gave a reply this server cannot read (%v)", err)
	}
	return reply.Policy, reply.Cards, nil
}

// RegisterAllotmentCommands wires up the allotment verbs. New calls it.
func (s *Server) RegisterAllotmentCommands() {
	_ = s.Handle("allotment.claim", s.handleAllotClaim)
	_ = s.Handle("allotment.renew", s.handleAllotRenew)
	_ = s.Handle("allotment.release", s.handleAllotRelease)
	_ = s.Handle("allotment.status", s.handleAllotStatus)
	_ = s.Handle("allotment.grant", s.handleAllotGrant)
	_ = s.Handle("allotment.grants", s.handleAllotGrants)
	_ = s.Handle("allotment.ads", s.handleAllotAds)
	_ = s.Handle("scope.join", s.handleScopeJoin)
}

func allotNotArbiter() *allotment.Refusal {
	return &allotment.Refusal{Code: allotment.CodeNotArbiter,
		Message: "this server is not the arbiter of its data dir. Ask the coppice server that is running."}
}

// allotStart makes this server the arbiter at its first allotment verb:
// it reads the policy and the ledger file, and sends the start event,
// which raises the epoch and gives every lease a fresh TTL. It answers
// whether this server is the arbiter. The caller holds d.mu.
func (s *Server) allotStart() bool {
	d := s.allot
	if d.started {
		return d.arbiter
	}
	d.started = true
	d.arbiter = s.HoldsStartLock()
	if !d.arbiter {
		return false
	}
	load := d.loadPolicy
	if load == nil {
		load = s.allotConfigFromDaisugi
	}
	policy, cards, err := load()
	d.policyAt = d.now()
	if err != nil {
		policy, cards = allotment.DefaultPolicy(), nil
		d.policyNote = "the arbiter runs the default policy with no card: " + err.Error() +
			". Check the allotment section with: daisugi allotment config"
	}
	d.state = allotment.NewState(policy, cards)
	path := filepath.Join(s.cfg.DataDir, allotLedgerFile)
	if raw, err := os.ReadFile(path); err == nil {
		loaded, lerr := allotment.LoadState(raw, policy, cards)
		if lerr != nil {
			// A file this binary cannot read is kept for a person to look
			// at, and the ledger starts empty. That loses the fair-share
			// history and nothing else.
			aside := fmt.Sprintf("%s.bad-%d", path, d.now().Unix())
			moved := false
			s.writeData(func() { moved = os.Rename(path, aside) == nil })
			note := fmt.Sprintf("the ledger file could not be read and the ledger started empty: %v.", lerr)
			if moved {
				note += " The file is kept as " + filepath.Base(aside) + "."
			}
			log.Printf("allotment: %s", note)
			d.fileNote = note
			s.allotEndOrphanScopes()
		} else {
			d.state = loaded
		}
	}
	s.allotStep(allotment.EvArbiterStart{})
	d.stop, d.done = make(chan struct{}), make(chan struct{})
	go s.allotLoop(d.stop, d.done, d.tick, d.ticked)
	return true
}

// allotLoop keeps the ledger's time while nobody calls a verb. It is
// given its channels when it starts, so it reads no field of the driver
// outside the lock.
func (s *Server) allotLoop(stop <-chan struct{}, done chan<- struct{}, tick <-chan time.Time, ticked chan<- struct{}) {
	d := s.allot
	defer close(done)
	if tick == nil {
		t := time.NewTicker(allotTickEvery)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case <-stop:
			return
		case <-tick:
			d.mu.Lock()
			s.allotTick()
			s.allotAfter()
			d.mu.Unlock()
			if ticked != nil {
				select {
				case ticked <- struct{}{}:
				default:
				}
			}
		}
	}
}

// allotTick is one tick of the loop. It reads the policy again when
// that is due. An empty ledger is not stepped and reads no backend. The
// caller holds d.mu.
func (s *Server) allotTick() {
	d := s.allot
	if d.now().Sub(d.policyAt) >= allotPolicyEvery {
		s.allotReload()
	}
	if len(d.state.Leases)+len(d.state.Queue) == 0 {
		return
	}
	if len(d.state.Queue) > 0 {
		// A tick may grant a waiter, so ground truth is read first.
		s.allotObserve()
	}
	s.allotStep(allotment.EvTick{})
}

// allotReload reads the policy again. A policy that cannot be read does
// not replace the one in force. The caller holds d.mu.
func (s *Server) allotReload() {
	d := s.allot
	load := d.loadPolicy
	if load == nil {
		load = s.allotConfigFromDaisugi
	}
	d.policyAt = d.now()
	policy, cards, err := load()
	if err != nil {
		d.policyNote = "the arbiter keeps the policy it has: " + err.Error() +
			". Check the allotment section with: daisugi allotment config"
		return
	}
	d.policyNote = ""
	next := d.state.WithPolicy(policy, cards)
	s.allotEndScopes(d.state, next)
	d.state = next
	d.notify = true
}

// allotAfter runs at the end of every verb and every tick: it writes
// the ledger file when that is due, and tells the floor what changed.
// The caller holds d.mu.
func (s *Server) allotAfter() {
	d := s.allot
	if !d.arbiter {
		return
	}
	if d.dirty && (d.lastSave.IsZero() || d.now().Sub(d.lastSave) >= allotSaveEvery) {
		s.allotSave()
	}
	if d.notify {
		d.notify = false
		s.Broadcast("allotment", "", allotEvent{Event: "allotment", Status: s.allotStatus()})
	}
}

// allotEvent tells a subscriber that the ledger changed, with the whole
// status, so the floor does not poll.
type allotEvent struct {
	Event  string                `json:"event"`
	Status allotment.StatusReply `json:"status"`
}

// allotStatus is the status reply at now. The caller holds d.mu.
func (s *Server) allotStatus() allotment.StatusReply {
	d := s.allot
	st := d.state.Status(d.at)
	if st.Cards == nil {
		st.Cards = []allotment.CardStatus{}
	}
	var notes []string
	for _, n := range []string{d.policyNote, d.fileNote} {
		if n != "" {
			notes = append(notes, n)
		}
	}
	for _, c := range d.strays {
		notes = append(notes, s.strayLine(c))
	}
	return allotment.StatusReply{Status: st, Notes: notes}
}

// closeAllotment stops the loop and writes a ledger that is behind,
// whatever the debounce says. Close calls it before the data dir shuts.
func (s *Server) closeAllotment() {
	d := s.allot
	d.mu.Lock()
	running := d.stop != nil
	if running {
		close(d.stop)
		d.stop = nil
	}
	done := d.done
	d.mu.Unlock()
	if !running {
		return
	}
	<-done
	d.mu.Lock()
	s.allotSave()
	d.mu.Unlock()
}

// allotStep runs one event through the ledger and performs the effects
// that are the driver's own. It returns the effects, for the handler to
// build its reply from. The caller holds d.mu.
func (s *Server) allotStep(ev allotment.Event) []allotment.Effect {
	d := s.allot
	d.at = d.now()
	next, fx := allotment.Step(d.state, ev, d.at)
	s.allotEndScopes(d.state, next)
	d.state = next
	for _, f := range fx {
		switch f := f.(type) {
		case allotment.FxPersist:
			d.dirty = true
		case allotment.FxNotify:
			d.notify = true
		case allotment.FxYield:
			// One line per yield, with who asked and the rule, so the next
			// yield can be traced. The ledger keeps the last ones too
			// (daisugi allotment status --yields N).
			log.Printf("allotment: %s", f.Why.Line())
		}
	}
	return fx
}

// allotSave writes the ledger file when it is behind the state: a
// temporary file, then a rename, so a reader never sees half a file.
// The caller holds d.mu.
func (s *Server) allotSave() {
	d := s.allot
	if !d.dirty {
		return
	}
	raw, err := d.state.Snapshot()
	if err != nil {
		log.Printf("allotment: the ledger could not be written: %v", err)
		return
	}
	path := filepath.Join(s.cfg.DataDir, allotLedgerFile)
	var werr error
	ran := s.writeData(func() {
		tmp := path + ".tmp"
		if werr = os.WriteFile(tmp, raw, 0o600); werr != nil {
			return
		}
		if werr = os.Rename(tmp, path); werr != nil {
			_ = os.Remove(tmp)
		}
	})
	if !ran {
		return // the server is closing; the data dir is shut
	}
	if werr != nil {
		log.Printf("allotment: the ledger could not be written: %v", werr)
		return
	}
	d.dirty = false
	d.lastSave = d.now()
}

// allotOwner is the owner of a connection: what the server knows the
// peer is, never what a request says. A pane is pane:<id>, a plugin is
// plugin:<id>, and any other process of this user is local, or
// local:<name> when its hello gave a name. A claim marked remote came
// over HTTP, and is a token owner whoever forwarded it.
func allotOwner(c *Client, remote bool) allotment.Owner {
	name, from := c.Who()
	if remote {
		if name == "" || from == "pane" || from == "plugin" {
			return "token:operator"
		}
		return allotment.Owner("token:" + name)
	}
	switch from {
	case "pane", "plugin":
		if o := allotment.Owner(name); o.Valid() {
			return o
		}
		// A pane the server could not name by id.
		return "pane:unnamed"
	}
	if name == "" {
		return "local"
	}
	return allotment.Owner("local:" + name)
}

// allotParams reads the parameters of a request into a wire struct. A
// key the struct does not have is an error, so a request cannot carry
// what the ledger would ignore, such as an owner.
func allotParams(r *proto.Request, v any) error {
	params := make(map[string]json.RawMessage, len(r.Params))
	for k, raw := range r.Params {
		if k == "id" || k == "cmd" {
			continue
		}
		params[k] = raw
	}
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func allotBad(r *proto.Request, verb string, err error) proto.Response {
	return proto.ErrResp(r.ID, proto.ErrBadRequest, fmt.Sprintf("%s: %v", verb, err))
}

// allotCard finds a card of the ledger by its gpu name.
func (d *allotDriver) card(gpu string) *allotment.Card {
	for _, c := range d.state.Cards {
		if c.GPU == gpu {
			c := c
			return &c
		}
	}
	return nil
}

func (s *Server) handleAllotClaim(c *Client, r *proto.Request) proto.Response {
	var req allotment.ClaimRequest
	if err := allotParams(r, &req); err != nil {
		return allotBad(r, "allotment.claim", err)
	}
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return proto.OKResp(r.ID, allotment.ClaimReply{Refused: allotNotArbiter(), Now: d.now()})
	}
	claim, err := req.Claim(allotOwner(c, req.Remote))
	if err != nil {
		return allotBad(r, "allotment.claim", err)
	}
	// Ground truth is read before a claim: what is loaded decides the
	// order, and the host's free RAM is the guard of an offered card.
	s.allotObserve()
	fx := s.allotStep(allotment.EvClaim{Claim: claim})

	now := d.at
	reply := allotment.ClaimReply{Now: now}
	gpu := ""
	for _, f := range fx {
		switch f := f.(type) {
		case allotment.FxRefuse:
			// A claim the ledger cannot read is a malformed request. A claim
			// it reads and will not take is a refusal.
			if f.Code == allotment.CodeBadClaim || f.Code == allotment.CodeNoSuchCard {
				return proto.ErrResp(r.ID, proto.ErrBadRequest, "allotment.claim: "+f.Message)
			}
			reply.Refused = &allotment.Refusal{Code: f.Code, Message: f.Message}
		case allotment.FxLower:
			reply.Notes = append(reply.Notes, f.Note)
		case allotment.FxGrant:
			// A step can grant other waiters too. This one is the claimer's.
			if f.Lease.Owner == claim.Owner && f.Lease.Holder == claim.Holder {
				reply.Granted = true
				reply.Lease = ptrTo(allotment.NewLeaseReply(f.Lease, d.state.Policy, now))
				gpu = f.Lease.GPU
			}
		case allotment.FxQueue:
			gpu = f.Entry.GPU
			for _, card := range d.state.Status(now).Cards {
				for i := range card.Queue {
					if card.Queue[i].Seq == f.Entry.Seq {
						reply.Queued = &card.Queue[i]
					}
				}
			}
			reply.RetryInS = int(d.state.Policy.WaitEvery(f.Entry.Band) / time.Second)
		}
	}
	if card := d.card(gpu); card != nil {
		reply.Card = card
		for _, cs := range d.state.Status(now).Cards {
			if cs.GPU == gpu {
				reply.Resident, reply.ResidentSource = cs.Loaded, cs.ResidentSource
				reply.Unleased = cs.Unleased
			}
		}
	}
	return proto.OKResp(r.ID, reply)
}

func (s *Server) handleAllotRenew(c *Client, r *proto.Request) proto.Response {
	var req allotment.RenewRequest
	if err := allotParams(r, &req); err != nil {
		return allotBad(r, "allotment.renew", err)
	}
	if req.Token == 0 {
		return proto.ErrResp(r.ID, proto.ErrBadRequest, "allotment.renew needs the token of the lease.")
	}
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return proto.OKResp(r.ID, allotment.RenewReply{Refused: allotNotArbiter(), Now: d.now()})
	}
	// A renew is where the host's RAM guard asks a remote lease to yield.
	// It reads the RAM and never the backend: a background holder renews
	// every few seconds.
	ram, known := s.allotRAM()
	s.allotStep(allotment.EvObserve{RAMFreeMB: ram, RAMKnown: known})
	fx := s.allotStep(allotment.EvRenew{Token: req.Token, LoadS: req.LoadS})
	now := d.at
	reply := allotment.RenewReply{Now: now}
	for _, f := range fx {
		switch f := f.(type) {
		case allotment.FxRenewed:
			reply.Lease = ptrTo(allotment.NewLeaseReply(f.Lease, d.state.Policy, now))
		case allotment.FxLeaseLost:
			reply.Refused = &allotment.Refusal{Code: allotment.CodeLeaseLost,
				Message: fmt.Sprintf("lease %d is gone: it ran out, or it was revoked. Stop, and claim again.", f.Token)}
		}
	}
	return proto.OKResp(r.ID, reply)
}

func (s *Server) handleAllotRelease(c *Client, r *proto.Request) proto.Response {
	var req allotment.ReleaseRequest
	if err := allotParams(r, &req); err != nil {
		return allotBad(r, "allotment.release", err)
	}
	if req.Token == 0 {
		return proto.ErrResp(r.ID, proto.ErrBadRequest, "allotment.release needs the token of the lease.")
	}
	run, err := req.Run.Report()
	if err != nil {
		return allotBad(r, "allotment.release", err)
	}
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return proto.OKResp(r.ID, allotment.ReleaseReply{Refused: allotNotArbiter(), Now: d.now()})
	}
	// A release may grant the next waiter, so ground truth is read first.
	s.allotObserve()
	fx := s.allotStep(allotment.EvRelease{Token: req.Token, Run: run})
	reply := allotment.ReleaseReply{Now: d.at}
	for _, f := range fx {
		// Only a token that named a live lease gets an unload. The holder
		// does it; the arbiter never calls the backend to free a card.
		if u, ok := f.(allotment.FxUnload); ok {
			reply.Unload, reply.Model = true, u.Model
			if card := d.card(u.GPU); card != nil {
				reply.Endpoint, reply.Backend = card.Endpoint, card.Backend
			}
		}
	}
	return proto.OKResp(r.ID, reply)
}

// allotOwnerAtKeyboard reports whether a person is at this machine: a
// named operator connection is attached to a pane. It is the same
// reading the presence event gives.
func (s *Server) allotOwnerAtKeyboard() bool {
	s.mu.Lock()
	clients := make([]*Client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		if c.Dead() {
			continue
		}
		c.mu.Lock()
		attached := len(c.Attached) > 0
		c.mu.Unlock()
		if !attached {
			continue
		}
		if name, from := c.Who(); name != "" && from != "pane" && from != "plugin" {
			return true
		}
	}
	return false
}

// allotNoParams refuses a parameter on a verb that takes none.
func allotNoParams(r *proto.Request, verb string) *proto.Response {
	var none struct{}
	if err := allotParams(r, &none); err != nil {
		resp := allotBad(r, verb, err)
		return &resp
	}
	return nil
}

// allotLook brings the ledger up to now for a read: ground truth is
// read again, and what ran out of time is dropped. The caller holds
// d.mu.
func (s *Server) allotLook() {
	s.allotObserve()
	s.allotStep(allotment.EvTick{})
}

func (s *Server) handleAllotStatus(c *Client, r *proto.Request) proto.Response {
	if bad := allotNoParams(r, "allotment.status"); bad != nil {
		return *bad
	}
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return proto.OKResp(r.ID, allotment.StatusReply{Refused: allotNotArbiter(),
			Status: allotment.Status{Now: d.now(), Cards: []allotment.CardStatus{}}})
	}
	s.allotLook()
	return proto.OKResp(r.ID, s.allotStatus())
}

// handleAllotGrant answers the memory grant of --ram auto for a kind of
// command, from the run book (ADR-0035).
func (s *Server) handleAllotGrant(c *Client, r *proto.Request) proto.Response {
	var req allotment.GrantRequest
	if err := allotParams(r, &req); err != nil {
		return allotBad(r, "allotment.grant", err)
	}
	if req.Kind == "" || req.FallbackMB <= 0 {
		return proto.ErrResp(r.ID, proto.ErrBadRequest, "allotment.grant needs a kind and a fallback_mb above 0.")
	}
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return proto.OKResp(r.ID, allotment.GrantReply{Refused: allotNotArbiter(), Now: d.now()})
	}
	mb, runs := d.state.LearnedGrantMB(req.Kind, req.FallbackMB)
	return proto.OKResp(r.ID, allotment.GrantReply{MB: mb, Runs: runs, Now: d.now()})
}

// handleAllotGrants is the run book, kind by kind.
func (s *Server) handleAllotGrants(c *Client, r *proto.Request) proto.Response {
	if bad := allotNoParams(r, "allotment.grants"); bad != nil {
		return *bad
	}
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return proto.OKResp(r.ID, allotment.GrantsReply{Refused: allotNotArbiter(), Kinds: []allotment.KindGrant{}, Now: d.now()})
	}
	return proto.OKResp(r.ID, allotment.GrantsReply{Kinds: d.state.KindGrants(), Now: d.now()})
}

func (s *Server) handleAllotAds(c *Client, r *proto.Request) proto.Response {
	if bad := allotNoParams(r, "allotment.ads"); bad != nil {
		return *bad
	}
	// Who is at the keyboard is read before the ledger's lock is taken.
	here := s.allotOwnerAtKeyboard()
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return proto.OKResp(r.ID, allotment.AdsReply{Refused: allotNotArbiter(), Ads: []allotment.Ad{}, Now: d.now()})
	}
	s.allotLook()
	ads := d.state.Ads(d.at, here)
	if ads == nil {
		ads = []allotment.Ad{}
	}
	return proto.OKResp(r.ID, allotment.AdsReply{Ads: ads, Now: d.at})
}

func ptrTo[T any](v T) *T { return &v }

// The ledger's half of scope.join (scopejoin.go): the lease a token names,
// and the mark that it has a scope.
func init() {
	allotLeaseLookup = (*Server).allotLease
	allotLeaseJoin = (*Server).allotMarkJoined
}

// allotLease is what the ledger says of the lease of token, for
// scope.join: only a lease on the memory card, whose grant is its size. A
// lease past its expiry that no tick has dropped yet is not live.
func (s *Server) allotLease(token uint64) (allotLeaseView, error) {
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return allotLeaseView{}, errors.New(allotNotArbiter().Message)
	}
	l, err := d.state.MemoryLease(token)
	if err != nil {
		return allotLeaseView{}, err
	}
	return allotLeaseView{
		Live:   d.now().Before(l.ExpiresAt),
		Owner:  l.Owner,
		Holder: l.Holder,
		RAMMB:  l.VRAMMB,
		Epoch:  l.Epoch,
		Joined: l.Scope != "",
	}, nil
}

// allotMarkJoined marks the lease of token as joined to unit. A lease
// takes one scope only; the mark is in the ledger file, so a restart of
// the server does not allow a second.
func (s *Server) allotMarkJoined(token uint64, unit string) error {
	d := s.allot
	d.mu.Lock()
	defer d.mu.Unlock()
	defer s.allotAfter()
	if !s.allotStart() {
		return errors.New(allotNotArbiter().Message)
	}
	next, err := d.state.WithScope(token, unit)
	if err != nil {
		return err
	}
	d.state = next
	d.dirty = true
	return nil
}

// scopeList lists the user manager's scope units by name, loaded or not.
// A test swaps it.
var scopeList = func() ([]string, error) {
	if err := systemBin(systemctlPath); err != nil {
		return nil, err
	}
	out, err := exec.Command(systemctlPath, "--user", "list-units", "--type=scope", "--all",
		"--plain", "--no-legend", "allot-*.scope").Output()
	if err != nil {
		return nil, fmt.Errorf("systemd did not list the scopes: %w", err)
	}
	var units []string
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			units = append(units, f[0])
		}
	}
	return units, nil
}

// allotScopeUnit is the name scope.join gives a lease's scope:
// allot-<epoch>-<token>.scope. A pane's scope and a test's allot-test-*
// unit never match.
var allotScopeUnit = regexp.MustCompile(`^allot-[0-9]+-[0-9]+\.scope$`)

// allotEndOrphanScopes stops every lease scope at an arbiter start whose
// ledger file was moved aside: the ledger starts empty, so nobody knows
// those scopes, and their processes would keep a cap the ledger no longer
// counts. Only then: at an ordinary start the ledger knows its scopes.
// The caller holds d.mu.
func (s *Server) allotEndOrphanScopes() {
	list := s.allot.listScopes
	if list == nil {
		list = scopeList
	}
	units, err := list()
	if err != nil {
		log.Printf("allotment: %v", err)
		return
	}
	for _, unit := range units {
		if !allotScopeUnit.MatchString(unit) {
			continue
		}
		log.Printf("allotment: stopping %s: its lease was lost with the bad ledger", unit)
		if end := s.allot.endScope; end != nil {
			end(unit)
			continue
		}
		go s.allotScopeEnded(unit)
	}
}

// allotEndScopes stops the scope of each lease that prev holds and next
// does not: released, revoked, run out, or on a card the policy dropped.
// A pane never keeps a cap after the ledger gave the memory to someone
// else. The caller holds d.mu.
func (s *Server) allotEndScopes(prev, next allotment.State) {
	for _, unit := range allotment.ScopesEnded(prev, next) {
		if end := s.allot.endScope; end != nil {
			end(unit)
			continue
		}
		go s.allotScopeEnded(unit)
	}
}
