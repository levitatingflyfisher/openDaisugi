package fence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The security review (O39 class): the sandbox runs bwrap by absolute path, never
// through PATH, and only a root-owned binary in a root-owned folder that
// no group or other user can write.

func TestABinaryThatIsNotRootsIsRefused(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bwrap")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := TrustedBinary(bin); err == nil || !strings.Contains(err.Error(), "not owned by root") {
		t.Fatalf("a user's bwrap: %v", err)
	}
	if err := TrustedBinary(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("a missing binary passed")
	}
	// A link from a root-owned name to the user's file is the user's file.
	link := filepath.Join(dir, "link")
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	if err := TrustedBinary(link); err == nil {
		t.Fatal("a link to a user's file passed")
	}
}

func TestTheSystemsBwrapIsTrusted(t *testing.T) {
	if _, err := os.Stat(BwrapPath); err != nil {
		t.Skip("no " + BwrapPath)
	}
	if err := TrustedBinary(BwrapPath); err != nil {
		t.Fatal(err)
	}
}

// The probe and the sandbox refuse a kernel that lets a process type into
// its terminal (TIOCSTI): dev.tty.legacy_tiocsti must read 0.
func TestTheTypingSysctlMustBeOff(t *testing.T) {
	old := tiocstiSysctl
	t.Cleanup(func() { tiocstiSysctl = old })
	dir := t.TempDir()
	for _, c := range []struct {
		body string
		ok   bool
	}{{"0\n", true}, {"1\n", false}, {"", false}} {
		p := filepath.Join(dir, "legacy_tiocsti")
		if err := os.WriteFile(p, []byte(c.body), 0o644); err != nil {
			t.Fatal(err)
		}
		tiocstiSysctl = p
		if err := TypingClosed(); (err == nil) != c.ok {
			t.Errorf("%q: %v", c.body, err)
		}
	}
	tiocstiSysctl = filepath.Join(dir, "absent")
	if err := TypingClosed(); err == nil || !strings.Contains(err.Error(), "legacy_tiocsti") {
		t.Errorf("no sysctl: %v", err)
	}
}
