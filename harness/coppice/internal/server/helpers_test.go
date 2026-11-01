package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/layout"
)

// The security review (O39 class): the server never finds a helper through PATH,
// where a pane could put its own first. The system helpers (busctl,
// systemctl, systemd-run) are their /usr/bin paths and must be root's;
// daisugi is found once and must be root's or the server user's, never
// writable by group or others.

func userFile(t *testing.T, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestASystemHelperMustBeRoots(t *testing.T) {
	if err := systemBin(userFile(t, 0o755)); err == nil || !strings.Contains(err.Error(), "not owned by root") {
		t.Fatalf("a user's file: %v", err)
	}
	for _, p := range []string{busctlPath, systemctlPath, systemdRunPath} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := systemBin(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// A busctl that is not root's is never run: scope.join refuses.
func TestScopeStartRefusesABusctlThatIsNotRoots(t *testing.T) {
	old := busctlPath
	busctlPath = userFile(t, 0o755)
	t.Cleanup(func() { busctlPath = old })
	err := realScopeStart("allot-1-1.scope", os.Getpid(), 64)
	if err == nil || !strings.Contains(err.Error(), "not owned by root") {
		t.Fatalf("err %v", err)
	}
}

func TestDaisugiMustNotBeWritableByOthers(t *testing.T) {
	if err := daisugiTrusted(userFile(t, 0o755)); err != nil {
		t.Errorf("the user's own daisugi: %v", err)
	}
	if err := daisugiTrusted(userFile(t, 0o775)); err == nil || !strings.Contains(err.Error(), "group or others") {
		t.Errorf("a group-writable daisugi: %v", err)
	}
}

// daisugi is found once: a daisugi put first on PATH later is not used.
func TestDaisugiIsFoundOnceNotOnEachStart(t *testing.T) {
	t.Setenv("COPPICE_DAISUGI_BIN", "")
	first := filepath.Dir(userFile(t, 0o755))
	if err := os.Rename(filepath.Join(first, "bin"), filepath.Join(first, "daisugi")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", first+":/usr/bin:/bin")
	resetDaisugiForTest(t)
	got, err := daisugiPath()
	if err != nil || got != filepath.Join(first, "daisugi") {
		t.Fatalf("first: %q %v", got, err)
	}
	later := filepath.Dir(userFile(t, 0o755))
	if err := os.Rename(filepath.Join(later, "bin"), filepath.Join(later, "daisugi")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", later+":"+first+":/usr/bin:/bin")
	if again, _ := daisugiPath(); again != got {
		t.Fatalf("found again: %q, want %q", again, got)
	}
}

// The fence prefix names daisugi by its absolute path.
func TestTheFencePrefixNamesDaisugiByItsPath(t *testing.T) {
	log := fakeFenceBin(t)
	_ = log
	s := newTestServer(t)
	armWarden(t, s)
	w, err := s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work"}, s.fenceTmp("w1:p1"))
	if err != nil || len(w) == 0 || !filepath.IsAbs(w[0]) {
		t.Fatalf("wrap %v, err %v", w, err)
	}
}

// resetDaisugiForTest forgets the daisugi found, for a test.
func resetDaisugiForTest(t testing.TB) {
	daisugiMu.Lock()
	daisugiDone, daisugiResolved, daisugiErr = false, "", nil
	daisugiMu.Unlock()
	t.Cleanup(func() {
		daisugiMu.Lock()
		daisugiDone, daisugiResolved, daisugiErr = false, "", nil
		daisugiMu.Unlock()
	})
}

// Security round 3 (Low): systemd-run is checked like busctl and systemctl.
// The CLI asks SystemBin once at start; a systemd-run that is not root's
// is never used, and the floor starts without memory scopes.
func TestSystemBinIsTheCheckEveryHelperUses(t *testing.T) {
	if err := SystemBin(userFile(t, 0o755)); err == nil || !strings.Contains(err.Error(), "not owned by root") {
		t.Fatalf("a user's systemd-run: %v", err)
	}
	if _, err := os.Stat(SystemdRunPath); err == nil {
		if err := SystemBin(SystemdRunPath); err != nil {
			t.Fatalf("the system's systemd-run: %v", err)
		}
	}
}
