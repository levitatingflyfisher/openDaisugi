package server

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/adapters"
	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/pane"
)

// O43: after an install no agent pane was fenced or sandboxed, and nothing
// showed it per pane. The fence and the sandbox decision is one function
// that gives the answer and the rule; the start log, pane.list and the
// start itself read it.

func disarmWarden(t *testing.T, s *Server) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(s.cfg.WardenRoot, "envelopes")); err != nil {
		t.Fatal(err)
	}
}

func TestTheFenceDecisionNamesItsRule(t *testing.T) {
	fakeFenceBin(t)
	s := newTestServer(t)
	cases := []struct {
		cfg, own string
		byOp     bool
		harness  string
		warden   bool
		abi      int
		want     bool
		rule     string
	}{
		{"auto", "on", false, "claude", false, 9, true, "the pane's own fence = on"},
		{"on", "off", true, "claude", true, 9, false, "the operator set this pane's fence off"},
		{"on", "", false, "shell", true, 9, false, "a shell pane is the operator's own"},
		{"on", "", false, "", true, 9, false, "a shell pane is the operator's own"},
		{"off", "", false, "claude", true, 9, false, `config fence = "off"`},
		{"on", "", false, "claude", false, 0, true, `config fence = "on"`},
		{"", "", false, "claude", true, 9, true, `fence = "auto" and the warden is on`},
		{"auto", "", false, "claude", false, 9, false, `fence = "auto" and the warden is off`},
		{"auto", "", false, "claude", true, 3, false, `fence = "auto", but this kernel has Landlock ABI 3 and the fence needs 9`},
		{"auto", "", false, "claude", true, 0, false, `fence = "auto", but this kernel has no Landlock and the fence needs ABI 9`},
		// O43 item 5: an "off" the operator did not set is not the
		// pane's own word. The config decides, and the rule says so.
		{"auto", "off", false, "claude", true, 9, true,
			`fence = "auto" and the warden is on (the record's "off" was not set by the operator)`},
	}
	for _, c := range cases {
		s.cfg.Fence = c.cfg
		if c.warden {
			armWarden(t, s)
		} else {
			disarmWarden(t, s)
		}
		kernelABI(t, c.abi)
		on, rule := s.fenceDecision(layout.Pane{Harness: c.harness, Fence: c.own, FenceByOperator: c.byOp})
		if on != c.want || rule != c.rule {
			t.Errorf("%+v: got %v %q", c, on, rule)
		}
		if s.fenceOn(layout.Pane{Harness: c.harness, Fence: c.own, FenceByOperator: c.byOp}) != c.want {
			t.Errorf("%+v: fenceOn disagrees with fenceDecision", c)
		}
	}
}

func TestTheSandboxDecisionNamesItsRule(t *testing.T) {
	fakeFenceBin(t)
	s := newTestServer(t)
	probeSays(t, false, "no bwrap (bubblewrap) on PATH")
	cases := []struct {
		fenced, steward bool
		mode            string
		want            bool
		rule            string
	}{
		{false, false, "auto", false, "only a fenced pane is sandboxed"},
		{true, true, "on", false, "the steward is never sandboxed"},
		{true, false, "off", false, `config sandbox = "off"`},
		{true, false, "auto", false, "probe failed: no bwrap (bubblewrap) on PATH"},
	}
	for _, c := range cases {
		s.cfg.Sandbox = c.mode
		on, rule, err := s.sandboxDecision(c.fenced, c.steward)
		if err != nil || on != c.want || rule != c.rule {
			t.Errorf("%+v: got %v %q %v", c, on, rule, err)
		}
	}
	s.cfg.Sandbox = "on"
	if _, _, err := s.sandboxDecision(true, false); err == nil || !strings.Contains(err.Error(), "no bwrap") {
		t.Errorf("on without a sandbox: %v", err)
	}
	s2 := newTestServer(t)
	probeSays(t, true, "")
	if on, rule, err := s2.sandboxDecision(true, false); !on || rule != "probe ok" || err != nil {
		t.Errorf("probe ok: %v %q %v", on, rule, err)
	}
}

// Item 1: each pane start logs one line with both decisions and their rules.
func TestAPaneStartLogsItsFenceAndSandbox(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newPaneServer(t)
	armWarden(t, s)
	probeSays(t, false, "no bwrap (bubblewrap) on PATH")
	id, _ := createByHarness(t, s, "")["pane"].(string)
	bare, _ := createByHarness(t, s, `,"fence":"off"`)["pane"].(string)
	if id == "" || bare == "" {
		t.Fatal("no panes")
	}
	t.Cleanup(func() { closePane(t, s, id); closePane(t, s, bare) })
	for _, want := range []string{
		"coppice: pane " + id + ` starts: fence on (fence = "auto" and the warden is on), sandbox off (probe failed: no bwrap (bubblewrap) on PATH)`,
		"coppice: pane " + bare + " starts: fence off (the operator set this pane's fence off), sandbox off (only a fenced pane is sandboxed)",
	} {
		if !strings.Contains(logged.String(), want+"\n") {
			t.Errorf("log lacks %q:\n%s", want, logged.String())
		}
	}
}

// Item 4: each pane.list row says how the pane runs and why.
func TestPaneListRowsShowTheFenceAndSandboxDecision(t *testing.T) {
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newPaneServer(t)
	armWarden(t, s)
	probeSays(t, true, "")
	id, _ := createByHarness(t, s, "")["pane"].(string)
	bare, _ := createByHarness(t, s, `,"fence":"off"`)["pane"].(string)
	t.Cleanup(func() { closePane(t, s, id); closePane(t, s, bare) })
	rows := listPanes(t, s)
	row := rowFor(t, rows, id)
	if row["fence"] != "on" || row["fence_rule"] != `fence = "auto" and the warden is on` ||
		row["sandbox"] != "on" || row["sandbox_rule"] != "probe ok" {
		t.Errorf("fenced row: %v", row)
	}
	row = rowFor(t, rows, bare)
	if row["fence"] != "off" || row["fence_rule"] != "the operator set this pane's fence off" ||
		row["sandbox"] != "off" || row["sandbox_rule"] != "only a fenced pane is sandboxed" {
		t.Errorf("bare row: %v", row)
	}
	// A live row shows the decision its start made, not today's config.
	s.cfg.Fence = "off"
	if row := rowFor(t, listPanes(t, s), id); row["fence"] != "on" {
		t.Errorf("a live row changed with the config: %v", row)
	}
}

// Item 2: the unfenced notice shows whether the warden is on or off.
func TestTheUnfencedNoticeShowsWithTheWardenOff(t *testing.T) {
	fakeFenceBin(t)
	s := newTestServer(t)
	s.cfg.Fence = "off"
	if got := s.UnconfinedNotice(); got != UnconfinedOffLine {
		t.Errorf("off, warden off: %q", got)
	}
	s.cfg.Fence = "auto"
	if got := s.UnconfinedNotice(); got != UnconfinedWardenOffLine {
		t.Errorf("auto, warden off: %q", got)
	}
	s.cfg.Fence = ""
	if got := s.UnconfinedNotice(); got != UnconfinedWardenOffLine {
		t.Errorf("unset, warden off: %q", got)
	}
	s.cfg.Fence = "on"
	if got := s.UnconfinedNotice(); got != "" {
		t.Errorf("on: %q", got)
	}
	armWarden(t, s)
	s.cfg.Fence = "off"
	if got := s.UnconfinedNotice(); got != UnconfinedLine {
		t.Errorf("off, warden on: %q", got)
	}
}

// Item 2: a live agent pane the operator set off is named, even when the
// config fences every other agent pane.
func TestTheNoticeNamesAnAgentPaneTheOperatorSetOff(t *testing.T) {
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newPaneServer(t)
	armWarden(t, s)
	bare, _ := createByHarness(t, s, `,"fence":"off"`)["pane"].(string)
	if bare == "" {
		t.Fatal("no pane")
	}
	t.Cleanup(func() { closePane(t, s, bare) })
	want := "Files are not confined in pane " + bare + ": the operator set this pane's fence off."
	if got := s.UnconfinedNotice(); got != want {
		t.Errorf("notice %q, want %q", got, want)
	}
	m := result(t, roundTrip(t, s, `{"id":"3","cmd":"pane.list"}`)[0])
	if m["unconfined"] != want {
		t.Errorf("pane.list unconfined = %v", m["unconfined"])
	}
}

// Item 3: under sandbox = "auto" a failed probe is a notice, warden or not,
// on the floor's pane.list as well as at server start.
func TestAFailedSandboxProbeIsANoticeWithTheWardenOff(t *testing.T) {
	fakeFenceBin(t)
	probeSays(t, false, "no bwrap (bubblewrap) on PATH")
	s := newPaneServer(t)
	want := "Panes are not sandboxed: no bwrap (bubblewrap) on PATH. A fenced pane runs under the fence only."
	if got := s.SandboxNotice(); got != want {
		t.Errorf("notice %q", got)
	}
	m := result(t, roundTrip(t, s, `{"id":"3","cmd":"pane.list"}`)[0])
	if m["unsandboxed"] != want {
		t.Errorf("pane.list unsandboxed = %v", m["unsandboxed"])
	}
	s.cfg.Sandbox = "off"
	if got := s.SandboxNotice(); got != "" {
		t.Errorf("off: %q", got)
	}
}

// Item 5: pane.create --fence off from the operator is the one way "off"
// is recorded as the operator's, and the record says so.
func TestOperatorOffIsMarkedOnTheRecord(t *testing.T) {
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newPaneServer(t)
	bare, _ := createByHarness(t, s, `,"fence":"off"`)["pane"].(string)
	plain, _ := createByHarness(t, s, "")["pane"].(string)
	t.Cleanup(func() { closePane(t, s, bare); closePane(t, s, plain) })
	if rec, _ := s.tree.Pane(bare); rec.Fence != "off" || !rec.FenceByOperator {
		t.Errorf("operator off record: %+v", rec)
	}
	if rec, _ := s.tree.Pane(plain); rec.FenceByOperator {
		t.Errorf("a plain pane carries the operator mark: %+v", rec)
	}
}

// endedHeadless starts a headless pane on a fake adapter and ends it, so
// pane.resume has a record to bring back.
func endedHeadless(t *testing.T, s *Server, name string) string {
	t.Helper()
	proc := newFakeProc()
	adapters.Register(&fakeAdapter{name: name, proc: proc})
	got := roundTrip(t, s,
		`{"id":"1","cmd":"pane.create","cwd":"`+t.TempDir()+`","kind":"headless","harness":"`+name+`","label":"h1"}`)
	id, _ := result(t, got[0])["pane"].(string)
	proc.send(pane.Event{Kind: pane.EvEnd, Detail: "done"})
	waitFor(t, 2*time.Second, func() bool {
		p, ok := s.tree.Pane(id)
		return ok && p.Closed
	})
	return id
}

// Item 5: a recorded "off" without the operator's mark (an old layout, or
// any other path) does not outlive a config that fences: the resumed pane
// is fenced. The operator's own off stays off.
func TestAResumedPaneKeepsOnlyTheOperatorsOff(t *testing.T) {
	fakeFenceBin(t)
	s := newEndedServer(t)
	armWarden(t, s)
	for _, tc := range []struct {
		name   string
		byOp   bool
		fenced bool
	}{{"fake-o43-old-off", false, true}, {"fake-o43-op-off", true, false}} {
		id := endedHeadless(t, s, tc.name)
		_ = s.tree.UpdatePane(id, func(p *layout.Pane) { p.Fence, p.FenceByOperator = "off", tc.byOp })
		got := roundTrip(t, s, `{"id":"2","cmd":"pane.resume","pane":"`+id+`"}`)
		newID, _ := result(t, got[0])["pane"].(string)
		if newID == "" {
			t.Fatalf("%s: no resumed pane", tc.name)
		}
		if s.paneFenced(newID) != tc.fenced {
			t.Errorf("%s: resumed pane fenced = %v, want %v", tc.name, s.paneFenced(newID), tc.fenced)
		}
		rec, _ := s.tree.Pane(newID)
		if tc.byOp && (rec.Fence != "off" || !rec.FenceByOperator) {
			t.Errorf("%s: the operator's off was lost: %+v", tc.name, rec)
		}
		if !tc.byOp && rec.Fence == "off" {
			t.Errorf("%s: an unmarked off was carried: %+v", tc.name, rec)
		}
		closePane(t, s, newID)
	}
}

// Item 5: a fork is a new pane. It never inherits the operator's off.
func TestAForkDoesNotInheritTheOperatorsOff(t *testing.T) {
	if got := forkFence(layout.Pane{Fence: "off", FenceByOperator: true}, false); got != "" {
		t.Errorf("fork of an operator-off pane: %q", got)
	}
	if got := forkFence(layout.Pane{Fence: "on"}, false); got != "on" {
		t.Errorf("fork of an on pane: %q", got)
	}
	if got := forkFence(layout.Pane{}, true); got != "on" {
		t.Errorf("fork by a fenced caller: %q", got)
	}
}
