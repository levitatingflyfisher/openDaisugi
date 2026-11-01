package server

import (
	"testing"

	"daisugi-verify/allotment"
	"github.com/opendaisugi/coppice/internal/proto"
)

// ADR-0035, through the driver: a release reports its run, the ledger
// learns the kind's grant, and the run book survives a restart.

func withRAMCard(r *allotRig) {
	r.cards = append(r.cards, allotment.Card{Host: "box", GPU: allotment.RAMCard, Backend: allotment.BackendRAM, VRAMTotalMB: 12000})
}

func (r *allotRig) releaseRun(t *testing.T, token uint64, run map[string]any) proto.Response {
	t.Helper()
	return call(t, r.Server, map[string]any{"id": "x", "cmd": "allotment.release", "token": token, "run": run})
}

func (r *allotRig) grant(t *testing.T, kind string, fallback int) allotment.GrantReply {
	t.Helper()
	return as[allotment.GrantReply](t, call(t, r.Server, map[string]any{"id": "g", "cmd": "allotment.grant",
		"kind": kind, "fallback_mb": fallback}))
}

func TestTheLedgerLearnsAKindsGrantFromReleasedRuns(t *testing.T) {
	dir := t.TempDir()
	clock := &allotClock{now: allotT0}
	r := newAllotRigIn(t, dir, clock, true)
	withRAMCard(r)
	if g := r.grant(t, "go test", 4096); g.MB != 4096 || g.Runs != 0 {
		t.Fatalf("before any run the grant is %+v, want the fallback", g)
	}
	for _, peak := range []int{640, 1180, 905} {
		l := r.claim(t, map[string]any{"holder": "go-1", "gpu": "ram", "vram_mb": 4096})
		if !l.Granted {
			t.Fatalf("claim: %+v", l)
		}
		resp := r.releaseRun(t, l.Lease.Token, map[string]any{"kind": "go test", "peak_mb": peak, "end": "self"})
		if rel := as[allotment.ReleaseReply](t, resp); rel.Refused != nil {
			t.Fatalf("release: %+v", rel)
		}
	}
	// 1180 * 1.25 + 256, rounded up to 256.
	if g := r.grant(t, "go test", 4096); g.MB != 1792 || g.Runs != 3 {
		t.Fatalf("after three runs the grant is %+v, want 1792 from 3", g)
	}
	book := as[allotment.GrantsReply](t, call(t, r.Server, map[string]any{"id": "b", "cmd": "allotment.grants"}))
	if len(book.Kinds) != 1 || book.Kinds[0].Kind != "go test" || book.Kinds[0].PeakMB != 1180 {
		t.Fatalf("the run book is %+v", book.Kinds)
	}
	_ = r.Close()

	// The book is in the ledger file: a restart keeps it.
	again := newAllotRigIn(t, dir, clock, true)
	withRAMCard(again)
	if g := again.grant(t, "go test", 4096); g.MB != 1792 {
		t.Fatalf("after a restart the grant is %+v", g)
	}
}

func TestABadRunReportIsRefusedAndAGrantNeedsAKind(t *testing.T) {
	r := newAllotRig(t)
	withRAMCard(r)
	l := r.claim(t, map[string]any{"holder": "go-1", "gpu": "ram", "vram_mb": 2048})
	if resp := r.releaseRun(t, l.Lease.Token, map[string]any{"kind": "go test", "peak_mb": 9, "end": "lost"}); resp.OK {
		t.Fatalf("a run with an end the ledger does not know was taken: %+v", resp)
	}
	if resp := call(t, r.Server, map[string]any{"id": "g", "cmd": "allotment.grant", "fallback_mb": 2048}); resp.OK {
		t.Fatalf("a grant with no kind was answered: %+v", resp)
	}
}
