package server

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
)

// The pane sandbox (the plan of 14 Nov 2026): bubblewrap in front of the
// fence, asked for with `daisugi fence --sandbox`. "auto" sandboxes a
// fenced pane when the probe says a sandbox can start here; "on" fails
// closed; "off" never. The steward session is never sandboxed.

// probeSays swaps the sandbox probe for the test and counts its calls.
func probeSays(t *testing.T, ok bool, why string) *int {
	t.Helper()
	n := 0
	old := sandboxProbe
	sandboxProbe = func(string) (bool, string) {
		n++
		return ok, why
	}
	t.Cleanup(func() { sandboxProbe = old })
	return &n
}

func sandboxed(w []string) bool {
	return len(w) > 2 && w[1] == "fence" && w[2] == "--sandbox"
}

func TestAutoSandboxesAFencedPaneWhenTheProbePasses(t *testing.T) {
	fakeFenceBin(t)
	calls := probeSays(t, true, "")
	s := newTestServer(t)
	armWarden(t, s)
	for i := 0; i < 3; i++ {
		w, err := s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work"}, s.fenceTmp("w1:p1"))
		if err != nil || !sandboxed(w) {
			t.Fatalf("wrap = %v, err %v", w, err)
		}
	}
	if *calls != 1 {
		t.Errorf("the probe ran %d times, want once", *calls)
	}
	if s.SandboxNotice() != "" {
		t.Errorf("notice %q", s.SandboxNotice())
	}
}

func TestAutoRunsFencedOnlyWhenTheProbeFails(t *testing.T) {
	fakeFenceBin(t)
	probeSays(t, false, "no bwrap (bubblewrap) on PATH")
	s := newTestServer(t)
	armWarden(t, s)
	w, err := s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work"}, s.fenceTmp("w1:p1"))
	if err != nil || sandboxed(w) || len(w) < 2 || w[1] != "fence" {
		t.Fatalf("wrap = %v, err %v", w, err)
	}
	if n := s.SandboxNotice(); !strings.Contains(n, "not sandboxed") || !strings.Contains(n, "no bwrap") || strings.Contains(n, "\n") {
		t.Errorf("notice %q", n)
	}
}

func TestOnFailsClosedWhenNoSandboxCanStart(t *testing.T) {
	fakeFenceBin(t)
	probeSays(t, false, "no bwrap (bubblewrap) on PATH")
	s := newTestServer(t)
	s.cfg.Sandbox = "on"
	armWarden(t, s)
	_, err := s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work"}, s.fenceTmp("w1:p1"))
	if err == nil || !strings.Contains(err.Error(), "no bwrap") || !strings.Contains(err.Error(), `sandbox = "auto"`) {
		t.Fatalf("err %v", err)
	}
}

func TestOffNeverSandboxes(t *testing.T) {
	fakeFenceBin(t)
	calls := probeSays(t, true, "")
	s := newTestServer(t)
	s.cfg.Sandbox = "off"
	armWarden(t, s)
	w, err := s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work"}, s.fenceTmp("w1:p1"))
	if err != nil || sandboxed(w) || *calls != 0 {
		t.Fatalf("wrap = %v, err %v, probe calls %d", w, err, *calls)
	}
	if s.SandboxNotice() != "" {
		t.Errorf("off says %q", s.SandboxNotice())
	}
}

// The board's one must: the steward session is never sandboxed, whatever
// the setting. It stays fenced as before.
func TestTheStewardIsNeverSandboxed(t *testing.T) {
	fakeFenceBin(t)
	probeSays(t, false, "no bwrap (bubblewrap) on PATH")
	s := newTestServer(t)
	s.cfg.Sandbox = "on"
	armWarden(t, s)
	w, err := s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work", Label: "steward"}, s.fenceTmp("w1:p1"))
	if err != nil || sandboxed(w) || len(w) < 2 || w[1] != "fence" {
		t.Fatalf("steward wrap = %v, err %v", w, err)
	}
	w, _ = s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work", Label: "Steward "}, s.fenceTmp("w1:p2"))
	if sandboxed(w) {
		t.Fatalf("steward label spelled another way was sandboxed: %v", w)
	}
}

func TestAPaneThatIsNotFencedIsNotSandboxed(t *testing.T) {
	fakeFenceBin(t)
	probeSays(t, true, "")
	s := newTestServer(t)
	s.cfg.Sandbox = "on"
	armWarden(t, s)
	if w, err := s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work", Fence: "off", FenceByOperator: true}, s.fenceTmp("w1:p1")); err != nil || w != nil {
		t.Fatalf("unfenced pane: %v %v", w, err)
	}
}

// The steward's workers are its helpers, not its session: they follow the
// setting like any pane.
func TestTheStewardsWorkersFollowTheSetting(t *testing.T) {
	fakeFenceBin(t)
	probeSays(t, true, "")
	s := newTestServer(t)
	armWarden(t, s)
	w, err := s.fenceCmd("", "/repo/wt", nil, true)
	if err != nil || !sandboxed(w) {
		t.Fatalf("worker wrap = %v, err %v", w, err)
	}
	sw, err := s.sprigFence("/repo/wt", s.cfg.WardenRoot)
	if err != nil || !sandboxed(sw) {
		t.Fatalf("sprig worker wrap = %v, err %v", sw, err)
	}
}

// A probe that hangs is a sandbox that cannot start: it never holds up a
// pane start.
func TestAProbeThatHangsIsNoSandbox(t *testing.T) {
	dir := t.TempDir()
	bin := dir + "/daisugi"
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ok, why := sandboxProbeWithin(bin, 200*time.Millisecond)
	if ok || !strings.Contains(why, "did not answer") || time.Since(start) > 5*time.Second {
		t.Fatalf("ok %v, why %q, after %v", ok, why, time.Since(start))
	}
}
