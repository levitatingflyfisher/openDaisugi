package server

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/pane"
)

// fakeScopeRun is a stand-in for systemd-run: it writes its arguments to
// log, then runs what follows "--". A test must never make a real scope
// on the machine's own user manager.
func fakeScopeRun(t *testing.T, log string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fake-systemd-run")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return string(b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
	return ""
}

func TestAPaneStartsBehindItsOwnScopeWithTheDefaultCaps(t *testing.T) {
	s := newPaneServer(t)
	dir := t.TempDir()
	log, ran := filepath.Join(dir, "log"), filepath.Join(dir, "ran")
	s.cfg.Memory = MemoryConfig{Scopes: true, RunBin: fakeScopeRun(t, log), Slice: "app-coppice.slice",
		Pane: pane.Caps{High: "4G", Max: "6G", SwapMax: "2G"}}
	got := roundTrip(t, s,
		`{"id":"1","cmd":"pane.create","cwd":"`+dir+`","cmd_argv":["sh","-c","echo yes > `+ran+`; exec sleep 600"],"kind":"pty","label":"first"}`)
	id := result(t, got[0])["pane"].(string)
	// The pane's own command ran: the prefix did not swallow it.
	waitForFile(t, ran)
	args := waitForFile(t, log)
	for _, want := range []string{"--user --scope", "--slice=app-coppice.slice", "--unit=coppice-pane-",
		"-w1-p1-", "MemoryHigh=4G", "MemoryMax=6G", "MemorySwapMax=2G"} {
		if !strings.Contains(args, want) {
			t.Errorf("the scope command has no %q: %s", want, args)
		}
	}
	lp, ok := s.Live(id)
	if !ok || !strings.HasPrefix(lp.scope, "coppice-pane-") || !strings.Contains(args, lp.scope) {
		t.Fatalf("the live pane does not know its scope: %q in %s", lp.scope, args)
	}
}

func TestALabelsOwnCapsWinOverTheDefault(t *testing.T) {
	s := newPaneServer(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	s.cfg.Memory = MemoryConfig{Scopes: true, RunBin: fakeScopeRun(t, log),
		Pane:  pane.Caps{High: "4G", Max: "6G", SwapMax: "2G"},
		Label: map[string]pane.Caps{"Rowan": {Max: "12G"}}}
	result(t, roundTrip(t, s,
		`{"id":"1","cmd":"pane.create","cwd":"`+dir+`","cmd_argv":["sh","-c","exec sleep 600"],"kind":"pty","label":"Rowan"}`)[0])
	args := waitForFile(t, log)
	// Only the cap the label names changes; the others keep the default.
	for _, want := range []string{"MemoryHigh=4G", "MemoryMax=12G", "MemorySwapMax=2G"} {
		if !strings.Contains(args, want) {
			t.Errorf("no %q in %s", want, args)
		}
	}
}

func TestWithScopesOffAPaneStartsBare(t *testing.T) {
	s := newPaneServer(t)
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	got := roundTrip(t, s,
		`{"id":"1","cmd":"pane.create","cwd":"`+dir+`","cmd_argv":["sh","-c","echo yes > `+ran+`; exec sleep 600"],"kind":"pty"}`)
	id := result(t, got[0])["pane"].(string)
	waitForFile(t, ran)
	if lp, _ := s.Live(id); lp.scope != "" {
		t.Fatalf("scope = %q with scopes off", lp.scope)
	}
}

// The new state must be readable: a pane's scope, why a pane ended, and
// in server.status whether the guard is on at all.
func TestPaneListAndStatusShowTheMemoryGuardsState(t *testing.T) {
	s := newPaneServer(t)
	quickRecovery(s)
	dir := t.TempDir()
	s.cfg.Memory = MemoryConfig{Scopes: true, RunBin: fakeScopeRun(t, filepath.Join(dir, "log")),
		Slice: "app-coppice.slice", Pane: pane.Caps{High: "4G", Max: "6G", SwapMax: "2G"}, WarnPressure: 15, ShedPressure: 25}
	id, pid := startKillable(t, s, "Larch")
	rows := result(t, roundTrip(t, s, `{"id":"1","cmd":"pane.list"}`)[0])["panes"].([]any)
	if scope, _ := rows[0].(map[string]any)["scope"].(string); !strings.HasPrefix(scope, "coppice-pane-") {
		t.Fatalf("a live pane's row has no scope: %v", rows[0])
	}
	result(t, roundTrip(t, s, `{"id":"2","cmd":"timer.add","label":"Larch","at":"04:30","text":"x"}`)[0])
	if _, err := s.submitPrompt(id, "a kept line", "", nil); err != nil {
		t.Fatal(err)
	}
	st := result(t, roundTrip(t, s, `{"id":"3","cmd":"server.status"}`)[0])["memory"].(map[string]any)
	if st["pane_scopes"] != true || st["pane_max"] != "6G" || st["recover_auto"] != false ||
		st["timers"] != float64(1) || st["kept_prompts"] != float64(1) || st["pressure_held"] != false {
		t.Fatalf("server.status memory = %v", st)
	}
	// Recovery is off here, so the killed pane stays ended and its row says why.
	_ = syscall.Kill(pid, syscall.SIGKILL)
	eventually(t, "the ended row says it was ended by memory", func() bool {
		rows := result(t, roundTrip(t, s, `{"id":"4","cmd":"pane.list","ended":true}`)[0])["panes"].([]any)
		if len(rows) != 1 {
			return false
		}
		m := rows[0].(map[string]any)
		return m["ended_by"] == "memory" && m["mem_kills"] == float64(1)
	})
}
