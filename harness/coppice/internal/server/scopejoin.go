package server

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"daisugi-verify/allotment"
	"github.com/opendaisugi/coppice/internal/proto"
)

// scope.join is the broker of the pane sandbox (ADR-0034), agreed with
// the allotment's owner. A sandboxed pane has no systemd user bus: with
// one it could ask systemd to start a process outside every sandbox. So
// `daisugi allotment run` in a pane makes its claim as always, then asks
// the server to put the caller itself in a memory scope capped at the
// lease's grant. The server, outside, makes a transient scope holding just
// the caller's pid; the caller then execs its command, still inside its
// sandbox and fence. Nothing starts outside.
//
// The cap is the lease's, never the request's: moving into the new scope
// takes the pid out of its pane's own scope, and the ledger keeps the sum
// of grants under its budget. Only the lease's owner may join it, once.

// allotLeaseView is what the ledger says of a lease, for scope.join. RAMMB
// is the grant of a lease on the memory card; the ledger refuses any
// other lease.
type allotLeaseView struct {
	Live   bool
	Owner  allotment.Owner
	Holder string
	RAMMB  int
	Epoch  uint64
	Joined bool
}

var errNoLeaseLookup = errors.New("the ledger cannot look up leases yet")

// allotLeaseLookup and allotLeaseJoin are the ledger's half (allotment.go
// assigns them): the lease of a token, and the mark that it is joined,
// which refuses a second join.
var (
	allotLeaseLookup = func(*Server, uint64) (allotLeaseView, error) { return allotLeaseView{}, errNoLeaseLookup }
	allotLeaseJoin   = func(*Server, uint64, string) error { return errNoLeaseLookup }
)

// scopeStart asks the user manager for the scope; scopeStop ends it;
// scopeProcStart reads a pid's start time. Tests swap them.
var (
	scopeStart = realScopeStart
	scopeStop  = func(unit string) error {
		if err := systemBin(busctlPath); err != nil {
			return err
		}
		out, err := exec.Command(busctlPath, "--user", "call", "org.freedesktop.systemd1", "/org/freedesktop/systemd1",
			"org.freedesktop.systemd1.Manager", "StopUnit", "ss", unit, "fail").CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemd did not stop %s: %s", unit, firstLineOf(string(out), err))
		}
		return nil
	}
	scopeProcStart = procStartTime
	// scopeWait waits until pid is in unit's cgroup. systemd answers
	// StartTransientUnit before it moves the pid, and a caller that execs
	// and forks before the move would leave children outside the cap.
	scopeWait = func(unit string, pid int) error {
		deadline := time.Now().Add(scopeMoveTimeout)
		for {
			b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
			if err == nil && strings.Contains(string(b), "/"+unit+"\n") {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("systemd did not move the process into %s in %s", unit, scopeMoveTimeout)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
)

// scopeMoveTimeout bounds the wait for systemd's move.
const scopeMoveTimeout = 5 * time.Second

// realScopeStart asks the user manager for a transient scope holding pid,
// through the system's busctl only.
func realScopeStart(unit string, pid, ramMB int) error {
	if err := systemBin(busctlPath); err != nil {
		return err
	}
	out, err := exec.Command(busctlPath, scopeStartArgs(unit, pid, ramMB)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemd did not make the scope: %s", firstLineOf(string(out), err))
	}
	return nil
}

// scopeSwapMaxBytes is the swap cap, as allotment run's own scopes have.
const scopeSwapMaxBytes = 1 << 30

// scopeStartArgs is busctl's argv for a transient scope holding exactly
// pid, with MemoryMax the grant and MemorySwapMax 1G.
func scopeStartArgs(unit string, pid, ramMB int) []string {
	return []string{"--user", "call", "org.freedesktop.systemd1", "/org/freedesktop/systemd1",
		"org.freedesktop.systemd1.Manager", "StartTransientUnit", "ssa(sv)a(sa(sv))",
		unit, "fail", "3",
		"PIDs", "au", "1", strconv.Itoa(pid),
		"MemoryMax", "t", strconv.FormatUint(uint64(ramMB)*1024*1024, 10),
		"MemorySwapMax", "t", strconv.Itoa(scopeSwapMaxBytes),
		"0"}
}

func firstLineOf(out string, err error) string {
	for i := 0; i < len(out); i++ {
		if out[i] == '\n' {
			out = out[:i]
			break
		}
	}
	if out == "" {
		return err.Error()
	}
	return out
}

type scopeJoinRequest struct {
	Token uint64 `json:"token"`
}

type scopeJoinReply struct {
	Unit string `json:"unit"`
}

func scopeRefused(r *proto.Request, why string) proto.Response {
	return proto.ErrResp(r.ID, proto.ErrUnauthorized, "scope.join: "+why)
}

func (s *Server) handleScopeJoin(c *Client, r *proto.Request) proto.Response {
	var req scopeJoinRequest
	if err := allotParams(r, &req); err != nil {
		return allotBad(r, "scope.join", err)
	}
	f := c.facts
	if !f.pane || f.paneID == "" {
		return scopeRefused(r, "only a pane the server can name may join a scope")
	}
	if f.pid <= 0 || f.pidStart == 0 {
		return scopeRefused(r, "the server cannot name your process")
	}
	if now, ok := scopeProcStart(f.pid); !ok || now != f.pidStart {
		return scopeRefused(r, "your process is not the one that connected")
	}
	lease, err := allotLeaseLookup(s, req.Token)
	switch {
	case err != nil:
		return scopeRefused(r, err.Error())
	case lease.Owner != allotOwner(c, false):
		return scopeRefused(r, fmt.Sprintf("lease %d is not yours", req.Token))
	case !lease.Live:
		return scopeRefused(r, fmt.Sprintf("lease %d has ended", req.Token))
	case lease.Joined:
		return scopeRefused(r, fmt.Sprintf("lease %d has a scope already", req.Token))
	case lease.RAMMB <= 0:
		return scopeRefused(r, fmt.Sprintf("lease %d grants no memory", req.Token))
	}
	unit := fmt.Sprintf("allot-%d-%d.scope", lease.Epoch, req.Token)
	if err := scopeStart(unit, f.pid, lease.RAMMB); err != nil {
		return scopeRefused(r, err.Error())
	}
	if err := scopeWait(unit, f.pid); err != nil {
		_ = scopeStop(unit)
		return scopeRefused(r, err.Error())
	}
	if err := allotLeaseJoin(s, req.Token, unit); err != nil {
		// The scope stands for a lease the ledger did not mark: end it.
		_ = scopeStop(unit)
		return scopeRefused(r, err.Error())
	}
	return proto.OKResp(r.ID, scopeJoinReply{Unit: unit})
}

// allotScopeEnded stops a lease's scope when the lease ends (released,
// revoked or run out): a pane never keeps a cap after the ledger gave the
// memory to someone else. The ledger calls it.
func (s *Server) allotScopeEnded(unit string) {
	if err := scopeStop(unit); err != nil {
		log.Printf("coppice: %v", err)
	}
}
