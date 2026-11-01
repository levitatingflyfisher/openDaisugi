package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"daisugi-verify/allotment"
	"github.com/opendaisugi/coppice/internal/proto"
)

// The ledger's half of scope.join (agreed with the pane sandbox's owner,
// 14 Nov): the lease a token names, if it is a live memory lease; the mark
// that it has a scope, once, kept in the ledger file; and the scope's stop
// when the lease ends.

func ramRigCard() allotment.Card {
	return allotment.Card{Host: "box", GPU: allotment.RAMCard, Backend: allotment.BackendRAM, VRAMTotalMB: 12000}
}

// scopeLedgerRig is an arbiter with a graphics card and the memory card,
// whose systemd calls are recorded, not made.
type scopeLedgerRig struct {
	*allotRig
	started []string
	ended   []string
}

func newScopeLedgerRig(t *testing.T) *scopeLedgerRig {
	t.Helper()
	return scopeLedgerRigIn(t, t.TempDir(), &allotClock{now: allotT0})
}

func scopeLedgerRigIn(t *testing.T, dir string, clock *allotClock) *scopeLedgerRig {
	t.Helper()
	r := &scopeLedgerRig{allotRig: newAllotRigIn(t, dir, clock, true)}
	r.cards = []allotment.Card{allotCard(), ramRigCard()}
	r.allot.endScope = func(unit string) { r.ended = append(r.ended, unit) }
	oldS, oldStop, oldP, oldW := scopeStart, scopeStop, scopeProcStart, scopeWait
	scopeStart = func(unit string, pid, ramMB int) error {
		r.started = append(r.started, fmt.Sprintf("%s %d %d", unit, pid, ramMB))
		return nil
	}
	scopeStop = func(string) error { return nil }
	scopeProcStart = func(int) (uint64, bool) { return 1000, true }
	scopeWait = func(string, int) error { return nil }
	t.Cleanup(func() { scopeStart, scopeStop, scopeProcStart, scopeWait = oldS, oldStop, oldP, oldW })
	return r
}

func paramsOf(t *testing.T, cmd string, v any) *proto.Request {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]json.RawMessage
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return &proto.Request{ID: "q", Cmd: cmd, Params: p}
}

// claimAs claims for the pane w1:<pane> and answers the granted lease.
func (r *scopeLedgerRig) claimAs(t *testing.T, pane string, req allotment.ClaimRequest) allotment.LeaseReply {
	t.Helper()
	resp := r.handleAllotClaim(paneCaller("w1:"+pane, 4242, 1000), paramsOf(t, "allotment.claim", req))
	if !resp.OK {
		t.Fatalf("claim: %+v", resp.Error)
	}
	reply := resp.Result.(allotment.ClaimReply)
	if !reply.Granted || reply.Lease == nil {
		t.Fatalf("claim not granted: %+v", reply)
	}
	return *reply.Lease
}

func (r *scopeLedgerRig) join(pane string, token uint64) proto.Response {
	return r.handleScopeJoin(paneCaller("w1:"+pane, 4242, 1000), joinReq(token))
}

func joinRefusedWith(t *testing.T, resp proto.Response, want string) {
	t.Helper()
	if resp.OK {
		t.Fatalf("joined; want a refusal with %q", want)
	}
	if !strings.Contains(resp.Error.Message, want) {
		t.Fatalf("refused with %q, want %q", resp.Error.Message, want)
	}
}

func TestAPaneJoinsItsMemoryLeaseOnce(t *testing.T) {
	r := newScopeLedgerRig(t)
	l := r.claimAs(t, "p7", allotment.ClaimRequest{Holder: "go-test", GPU: allotment.RAMCard, VRAMMB: 3000})
	resp := r.join("p7", l.Token)
	if !resp.OK {
		t.Fatalf("refused: %+v", resp.Error)
	}
	unit := fmt.Sprintf("allot-%d-%d.scope", l.Epoch, l.Token)
	if got := resp.Result.(scopeJoinReply).Unit; got != unit {
		t.Fatalf("unit %q, want %q", got, unit)
	}
	if want := []string{unit + " 4242 3000"}; !reflect.DeepEqual(r.started, want) {
		t.Fatalf("scopes started %v, want %v: the cap is the lease's grant", r.started, want)
	}
	// A second join would double the grant.
	joinRefusedWith(t, r.join("p7", l.Token), "has a scope already")
	if len(r.started) != 1 {
		t.Fatalf("a second scope was started: %v", r.started)
	}
}

func TestAJoinIsRefusedForALeaseThatIsNotTheCallersMemory(t *testing.T) {
	r := newScopeLedgerRig(t)
	gpu := r.claimAs(t, "p7", allotment.ClaimRequest{Holder: "bench", GPU: "0", Model: "m", VRAMMB: 4000})
	joinRefusedWith(t, r.join("p7", gpu.Token), "is not a memory lease")
	mem := r.claimAs(t, "p8", allotment.ClaimRequest{Holder: "go-test", GPU: allotment.RAMCard, VRAMMB: 2000})
	joinRefusedWith(t, r.join("p7", mem.Token), "is not yours")
	joinRefusedWith(t, r.join("p7", 999), "lease 999 is gone")
	if len(r.started) != 0 {
		t.Fatalf("scopes started for refused joins: %v", r.started)
	}
}

func TestALeaseThatRanOutCannotBeJoined(t *testing.T) {
	r := newScopeLedgerRig(t)
	l := r.claimAs(t, "p7", allotment.ClaimRequest{Holder: "go-test", GPU: allotment.RAMCard, VRAMMB: 3000})
	// Past the TTL with no tick yet: the lease is still in the state.
	r.clock.advance(2 * time.Minute)
	joinRefusedWith(t, r.join("p7", l.Token), "has ended")
}

func TestTheScopeIsStoppedWhenItsLeaseEnds(t *testing.T) {
	r := newScopeLedgerRig(t)
	a := r.claimAs(t, "p7", allotment.ClaimRequest{Holder: "a", GPU: allotment.RAMCard, VRAMMB: 3000})
	b := r.claimAs(t, "p7", allotment.ClaimRequest{Holder: "b", GPU: allotment.RAMCard, VRAMMB: 3000})
	ua := r.join("p7", a.Token).Result.(scopeJoinReply).Unit
	ub := r.join("p7", b.Token).Result.(scopeJoinReply).Unit
	r.release(t, a.Token)
	if !reflect.DeepEqual(r.ended, []string{ua}) {
		t.Fatalf("after the release the stopped scopes are %v, want [%s]", r.ended, ua)
	}
	// A lease that runs out stops its scope at the next tick.
	r.clock.advance(2 * time.Minute)
	r.allot.mu.Lock()
	r.allotTick()
	r.allot.mu.Unlock()
	if !reflect.DeepEqual(r.ended, []string{ua, ub}) {
		t.Fatalf("after the lease ran out the stopped scopes are %v, want [%s %s]", r.ended, ua, ub)
	}
}

func TestTheJoinMarkOutlivesARestartOfTheServer(t *testing.T) {
	dir := t.TempDir()
	clock := &allotClock{now: allotT0}
	r := scopeLedgerRigIn(t, dir, clock)
	l := r.claimAs(t, "p7", allotment.ClaimRequest{Holder: "go-test", GPU: allotment.RAMCard, VRAMMB: 3000})
	if resp := r.join("p7", l.Token); !resp.OK {
		t.Fatalf("refused: %+v", resp.Error)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	again := scopeLedgerRigIn(t, dir, clock)
	// The first verb makes the new server the arbiter and reads the file.
	again.claimAs(t, "p9", allotment.ClaimRequest{Holder: "other", GPU: allotment.RAMCard, VRAMMB: 1000})
	joinRefusedWith(t, again.join("p7", l.Token), "has a scope already")
}

// A ledger file that cannot be read is moved aside, and the ledger starts
// empty. The scopes it held are then known to nobody, so the arbiter stops
// every allot-<epoch>-<token>.scope at that start, and logs each by name.
// Never a pane's scope, never a test's allot-test-* unit, and never at an
// ordinary start, where the ledger knows its scopes.
func TestABadLedgerFileStopsTheScopesItHeld(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, allotLedgerFile), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := scopeLedgerRigIn(t, dir, &allotClock{now: allotT0})
	r.allot.listScopes = func() ([]string, error) {
		return []string{"allot-3-41.scope", "allot-test-9.scope", "coppice-pane-w1-p7.scope", "allot-x-1.scope", "allot-12-7.scope"}, nil
	}
	var logged strings.Builder
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	r.claimAs(t, "p7", allotment.ClaimRequest{Holder: "go-test", GPU: allotment.RAMCard, VRAMMB: 1000})
	if want := []string{"allot-3-41.scope", "allot-12-7.scope"}; !reflect.DeepEqual(r.ended, want) {
		t.Fatalf("stopped %v, want %v", r.ended, want)
	}
	for _, u := range []string{"allot-3-41.scope", "allot-12-7.scope"} {
		if !strings.Contains(logged.String(), u) || !strings.Contains(logged.String(), "lost with the bad ledger") {
			t.Fatalf("the log does not name %s as lost with the bad ledger: %q", u, logged.String())
		}
	}
}

func TestAnOrdinaryStartStopsNoScope(t *testing.T) {
	r := newScopeLedgerRig(t)
	listed := false
	r.allot.listScopes = func() ([]string, error) { listed = true; return []string{"allot-3-41.scope"}, nil }
	r.claimAs(t, "p7", allotment.ClaimRequest{Holder: "go-test", GPU: allotment.RAMCard, VRAMMB: 1000})
	if listed || len(r.ended) != 0 {
		t.Fatalf("an ordinary start listed %v and stopped %v", listed, r.ended)
	}
}
