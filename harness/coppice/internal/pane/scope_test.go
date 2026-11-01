package pane

import (
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestScopeWrapNamesTheUnitTheSliceAndEachCap(t *testing.T) {
	got := ScopeWrap("/usr/bin/systemd-run", "coppice-pane-ab12-w1-p3-7.scope", "app-coppice.slice",
		Caps{High: "4G", Max: "6G", SwapMax: "2G"})
	want := []string{"/usr/bin/systemd-run", "--user", "--scope", "-q", "--collect",
		"--unit=coppice-pane-ab12-w1-p3-7.scope", "--slice=app-coppice.slice",
		"-p", "MemoryHigh=4G", "-p", "MemoryMax=6G", "-p", "MemorySwapMax=2G", "--"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ScopeWrap:\n got %v\nwant %v", got, want)
	}
}

func TestScopeWrapLeavesOutACapThatIsNotSet(t *testing.T) {
	got := strings.Join(ScopeWrap("systemd-run", "u.scope", "", Caps{Max: "6G"}), " ")
	for _, bad := range []string{"MemoryHigh", "MemorySwapMax", "--slice"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q is in %q, and it was not set", bad, got)
		}
	}
	if !strings.HasSuffix(got, "-p MemoryMax=6G --") {
		t.Errorf("the prefix must end with the cap and --: %q", got)
	}
}

func TestScopeUnitIsASafeUnitName(t *testing.T) {
	got := ScopeUnit("ab/12", "w1:p68", 1731260000)
	if got != "coppice-pane-ab-12-w1-p68-1731260000.scope" {
		t.Fatalf("ScopeUnit = %q", got)
	}
}

func TestCapsCheckRefusesTextThatIsNotASize(t *testing.T) {
	for _, ok := range []Caps{{}, {High: "4G", Max: "6G", SwapMax: "0"}, {Max: "infinity"}, {Max: "512M"}} {
		if err := ok.Check(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	// A cap goes into a command line, so nothing but a size may pass.
	for _, bad := range []Caps{{Max: "6 G"}, {High: "lots"}, {SwapMax: "2G -p Foo=1"}, {Max: "-1"}, {Max: "50%"}} {
		if err := bad.Check(); err == nil {
			t.Errorf("%+v passed the check", bad)
		}
	}
}

func TestPTYSaysWhichSignalEndedTheChild(t *testing.T) {
	skipWithoutLib(t)
	g, err := NewGrid(40, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	p, err := StartPTY(SpawnOpts{Argv: []string{"/bin/sh", "-c", "kill -KILL $$"},
		Sock: "/x/s.sock", PaneID: "w1:p1"}, g)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the child did not end")
	}
	sig, ok := p.Signal()
	if !ok || sig != syscall.SIGKILL {
		t.Fatalf("Signal() = %v, %v; want SIGKILL, true", sig, ok)
	}
}

func TestPTYSaysNoSignalWhenTheChildExitsByItself(t *testing.T) {
	skipWithoutLib(t)
	g, err := NewGrid(40, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	p, err := StartPTY(SpawnOpts{Argv: []string{"/bin/sh", "-c", "exit 3"},
		Sock: "/x/s.sock", PaneID: "w1:p1"}, g)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	<-p.Done()
	if sig, ok := p.Signal(); ok {
		t.Fatalf("Signal() = %v, true; the child exited by itself", sig)
	}
}

// A child that ignores the hangup is ended by Close's own signal 9. The
// server must be able to tell that from a kill by the machine.
func TestCloseAskedIsSetBeforeClosesOwnKill(t *testing.T) {
	skipWithoutLib(t)
	g, err := NewGrid(40, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	p, err := StartPTY(SpawnOpts{Argv: []string{"/bin/sh", "-c", "trap '' HUP; sleep 600"},
		Sock: "/x/s.sock", PaneID: "w1:p1"}, g)
	if err != nil {
		t.Fatal(err)
	}
	if p.CloseAsked() {
		t.Fatal("CloseAsked is true before Close")
	}
	time.Sleep(100 * time.Millisecond)
	_ = p.Close()
	<-p.Done()
	if !p.CloseAsked() {
		t.Fatal("CloseAsked is false after Close")
	}
}

// Nothing crashes for CPU, so a weight and no queue; and oomd
// is told how willing it should be to take the scope.
func TestScopeWrapCarriesTheCPUWeightAndTheOomdPreference(t *testing.T) {
	got := strings.Join(ScopeWrap("systemd-run", "u.scope", "", Caps{Max: "6G", CPUWeight: 100, OOMPref: "avoid"}), " ")
	if !strings.HasSuffix(got, "-p MemoryMax=6G -p CPUWeight=100 -p ManagedOOMPreference=avoid --") {
		t.Fatalf("the prefix is %q", got)
	}
	for _, bad := range []Caps{{CPUWeight: -1}, {CPUWeight: 10001}, {OOMPref: "never"}} {
		if err := bad.Check(); err == nil {
			t.Errorf("%+v passed the check", bad)
		}
	}
}

func TestScopePaneReadsThePaneBackFromTheScopesName(t *testing.T) {
	unit := ScopeUnit("ab12cd", "w1:p68", 1794342830193681245)
	got, ok := ScopePane("ab12cd", unit)
	if !ok || got != CleanID("w1:p68") || got != "w1-p68" {
		t.Fatalf("ScopePane(%q) = %q, %v", unit, got, ok)
	}
	for _, other := range []string{
		ScopeUnit("ffffff", "w1:p68", 1), // another server's pane
		"run-p123-i456.scope",
		"coppice-pane-ab12cd-.scope",
		"coppice-server.service",
	} {
		if p, ok := ScopePane("ab12cd", other); ok {
			t.Errorf("ScopePane(%q) = %q", other, p)
		}
	}
}
