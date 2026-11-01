package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/allotment"
	"github.com/opendaisugi/coppice/internal/proto"
)

// scope.join: a sandboxed pane has no systemd user bus, so the server
// makes the memory scope of a heavy job around the caller's own pid,
// capped at its allotment lease (the broker of the pane sandbox plan,
// agreed with the allotment lead). Nothing starts outside the sandbox.

type scopeRig struct {
	leases   map[uint64]allotLeaseView
	joined   map[uint64]string
	started  []string
	stopped  []string
	failRun  error
	failWait error
	start    uint64
}

func newScopeRig(t *testing.T) (*Server, *scopeRig) {
	t.Helper()
	r := &scopeRig{leases: map[uint64]allotLeaseView{}, joined: map[uint64]string{}, start: 1000}
	oldL, oldJ, oldS, oldStop, oldP, oldW := allotLeaseLookup, allotLeaseJoin, scopeStart, scopeStop, scopeProcStart, scopeWait
	scopeWait = func(string, int) error { return r.failWait }
	allotLeaseLookup = func(_ *Server, token uint64) (allotLeaseView, error) {
		v, ok := r.leases[token]
		if !ok {
			return allotLeaseView{}, errors.New("no such lease")
		}
		return v, nil
	}
	allotLeaseJoin = func(_ *Server, token uint64, unit string) error {
		if _, ok := r.joined[token]; ok {
			return errors.New("the lease is joined")
		}
		r.joined[token] = unit
		return nil
	}
	scopeStart = func(unit string, pid, ramMB int) error {
		if r.failRun != nil {
			return r.failRun
		}
		r.started = append(r.started, strings.Join([]string{unit, itoa(pid), itoa(ramMB)}, " "))
		return nil
	}
	scopeStop = func(unit string) error {
		r.stopped = append(r.stopped, unit)
		return nil
	}
	scopeProcStart = func(int) (uint64, bool) { return r.start, true }
	t.Cleanup(func() {
		allotLeaseLookup, allotLeaseJoin, scopeStart, scopeStop, scopeProcStart, scopeWait = oldL, oldJ, oldS, oldStop, oldP, oldW
	})
	return newTestServer(t), r
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// paneCaller is a connection the kernel placed in a pane, with its pid and
// that pid's start time at connect.
func paneCaller(pane string, pid int, start uint64) *Client {
	c := newClient(io.Discard)
	c.facts = peerFacts{checked: true, pane: true, paneID: pane, pid: pid, pidStart: start}
	return c
}

func joinReq(token uint64) *proto.Request {
	raw, _ := json.Marshal(token)
	return &proto.Request{ID: "j", Cmd: "scope.join", Params: map[string]json.RawMessage{"token": raw}}
}

func live(owner string, ram int) allotLeaseView {
	return allotLeaseView{Live: true, Owner: allotment.Owner(owner), Holder: "go-test", RAMMB: ram, Epoch: 7}
}

func TestScopeJoinMakesAScopeAroundTheCallerCappedAtItsLease(t *testing.T) {
	s, r := newScopeRig(t)
	r.leases[42] = live("pane:w1:p7", 3000)
	resp := s.handleScopeJoin(paneCaller("w1:p7", 4242, r.start), joinReq(42))
	if !resp.OK {
		t.Fatalf("refused: %+v", resp.Error)
	}
	if got := resp.Result.(scopeJoinReply).Unit; got != "allot-7-42.scope" {
		t.Errorf("unit %q", got)
	}
	if !reflect.DeepEqual(r.started, []string{"allot-7-42.scope 4242 3000"}) || r.joined[42] != "allot-7-42.scope" {
		t.Errorf("started %v, joined %v", r.started, r.joined)
	}
	// The scope ends with the lease.
	s.allotScopeEnded("allot-7-42.scope")
	if !reflect.DeepEqual(r.stopped, []string{"allot-7-42.scope"}) {
		t.Errorf("stopped %v", r.stopped)
	}
}

func TestScopeJoinRefuses(t *testing.T) {
	cases := []struct {
		name  string
		lease allotLeaseView
		have  bool
		c     func(r *scopeRig) *Client
		pre   func(r *scopeRig)
	}{
		{"another pane's lease", live("pane:w1:p8", 3000), true, func(r *scopeRig) *Client { return paneCaller("w1:p7", 4242, r.start) }, nil},
		{"a lease that ended", allotLeaseView{Owner: "pane:w1:p7", RAMMB: 3000, Epoch: 7}, true, func(r *scopeRig) *Client { return paneCaller("w1:p7", 4242, r.start) }, nil},
		{"a lease joined already", func() allotLeaseView { v := live("pane:w1:p7", 3000); v.Joined = true; return v }(), true, func(r *scopeRig) *Client { return paneCaller("w1:p7", 4242, r.start) }, nil},
		{"a lease with no RAM", live("pane:w1:p7", 0), true, func(r *scopeRig) *Client { return paneCaller("w1:p7", 4242, r.start) }, nil},
		{"no such lease", allotLeaseView{}, false, func(r *scopeRig) *Client { return paneCaller("w1:p7", 4242, r.start) }, nil},
		{"a caller that is not a pane", live("local", 3000), true, func(r *scopeRig) *Client {
			c := newClient(io.Discard)
			c.facts = peerFacts{checked: true, pid: 4242, pidStart: r.start}
			return c
		}, nil},
		{"a caller with no pid", live("pane:w1:p7", 3000), true, func(r *scopeRig) *Client { return paneCaller("w1:p7", 0, 0) }, nil},
		{"a pid the kernel gave again", live("pane:w1:p7", 3000), true, func(r *scopeRig) *Client { return paneCaller("w1:p7", 4242, r.start-1) }, nil},
		{"systemd refuses the scope", live("pane:w1:p7", 3000), true, func(r *scopeRig) *Client { return paneCaller("w1:p7", 4242, r.start) }, func(r *scopeRig) { r.failRun = errors.New("bus says no") }},
		{"systemd never moves the process", live("pane:w1:p7", 3000), true, func(r *scopeRig) *Client { return paneCaller("w1:p7", 4242, r.start) }, func(r *scopeRig) { r.failWait = errors.New("not moved") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, r := newScopeRig(t)
			if tc.have {
				r.leases[42] = tc.lease
			}
			if tc.pre != nil {
				tc.pre(r)
			}
			resp := s.handleScopeJoin(tc.c(r), joinReq(42))
			if resp.OK {
				t.Fatalf("joined: %+v", resp.Result)
			}
			if resp.Error == nil || strings.Contains(resp.Error.Message, "\n") {
				t.Fatalf("error %+v", resp.Error)
			}
			// Nothing is joined, and a scope that was made is ended again.
			if len(r.joined) != 0 || len(r.stopped) != len(r.started) {
				t.Fatalf("started %v, stopped %v, joined %v", r.started, r.stopped, r.joined)
			}
		})
	}
}

func TestNewRegistersScopeJoin(t *testing.T) {
	s := newTestServer(t)
	if _, ok := s.handlers["scope.join"]; !ok {
		t.Fatal("scope.join is not registered")
	}
}

// The systemd call: a transient scope with exactly the caller's pid, the
// lease's RAM as MemoryMax and 1G of swap.
func TestTheScopeIsAskedOfTheUserManager(t *testing.T) {
	got := scopeStartArgs("allot-7-42.scope", 4242, 3000)
	want := []string{"--user", "call", "org.freedesktop.systemd1", "/org/freedesktop/systemd1",
		"org.freedesktop.systemd1.Manager", "StartTransientUnit", "ssa(sv)a(sa(sv))",
		"allot-7-42.scope", "fail", "3",
		"PIDs", "au", "1", "4242",
		"MemoryMax", "t", "3145728000",
		"MemorySwapMax", "t", "1073741824",
		"0"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// On the real machine (COPPICE_REAL_SCOPE=1): the busctl call makes a
// scope that holds the pid with the cap, and the stop ends it. It wraps a
// sleep this test started, and nothing else.
func TestOnTheRealMachineScopeJoinWrapsTheCaller(t *testing.T) {
	if os.Getenv("COPPICE_REAL_SCOPE") != "1" {
		t.Skip("set COPPICE_REAL_SCOPE=1 to ask the user manager for a real scope")
	}
	c := exec.Command("sleep", "60")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	unit := fmt.Sprintf("allot-test-%d.scope", c.Process.Pid)
	if err := scopeStart(unit, c.Process.Pid, 256); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = scopeStop(unit) }()
	if err := scopeWait(unit, c.Process.Pid); err != nil {
		t.Fatal(err)
	}
	cg, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", c.Process.Pid))
	if err != nil || !strings.Contains(string(cg), unit) {
		t.Fatalf("cgroup %q %v", cg, err)
	}
	path := "/sys/fs/cgroup" + strings.TrimSpace(strings.SplitN(string(cg), "::", 2)[1])
	max, err := os.ReadFile(path + "/memory.max")
	if err != nil || strings.TrimSpace(string(max)) != "268435456" {
		t.Fatalf("memory.max %q %v", max, err)
	}
	if err := scopeStop(unit); err != nil {
		t.Fatal(err)
	}
}
