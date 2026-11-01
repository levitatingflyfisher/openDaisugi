package server

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
)

// Helper binaries (the security review, O39 class): the server never finds one
// through PATH at the moment it runs it, where a pane could have put its
// own first. The system helpers are their /usr/bin paths and must be
// root's. daisugi is found once, the first time it is needed, and must be
// root's or the server user's, never writable by group or others.

var (
	busctlPath     = "/usr/bin/busctl"
	systemctlPath  = "/usr/bin/systemctl"
	systemdRunPath = SystemdRunPath
)

// ownedSafely checks a file and its folder: owned by one of owners, and
// not writable by group or others. A symlink is judged by its target.
func ownedSafely(path string, owners ...uint32) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, p := range []string{real, filepath.Dir(real)} {
		st, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		sys, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("%s: cannot read its owner", p)
		}
		owned := false
		for _, o := range owners {
			owned = owned || sys.Uid == o
		}
		if !owned {
			if len(owners) == 1 && owners[0] == 0 {
				return fmt.Errorf("%s is not owned by root", p)
			}
			return fmt.Errorf("%s is owned by neither root nor this user", p)
		}
		if st.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s can be written by group or others", p)
		}
	}
	return nil
}

// systemBin is nil for a root-owned system helper.
func systemBin(path string) error { return ownedSafely(path, 0) }

// SystemBin is systemBin for the CLI, which checks systemd-run once at
// start (security round 3).
func SystemBin(path string) error { return systemBin(path) }

// SystemdRunPath is the systemd-run the floor uses.
const SystemdRunPath = "/usr/bin/systemd-run"

// daisugiTrusted is nil for a daisugi the server may run.
func daisugiTrusted(path string) error { return ownedSafely(path, 0, uint32(os.Getuid())) }

var (
	daisugiMu       sync.Mutex
	daisugiResolved string
	daisugiErr      error
	daisugiDone     bool
)

// daisugiPath is the daisugi the server runs: COPPICE_DAISUGI_BIN when set,
// else the one PATH named the first time it was asked for, as an absolute
// path, checked by daisugiTrusted.
func daisugiPath() (string, error) {
	if b := os.Getenv("COPPICE_DAISUGI_BIN"); b != "" {
		if err := daisugiTrusted(b); err != nil {
			return "", err
		}
		return b, nil
	}
	daisugiMu.Lock()
	defer daisugiMu.Unlock()
	if !daisugiDone {
		daisugiDone = true
		p, err := exec.LookPath("daisugi")
		if err == nil {
			p, err = filepath.Abs(p)
		}
		if err == nil {
			err = daisugiTrusted(p)
		}
		daisugiResolved, daisugiErr = p, err
		if err != nil {
			daisugiResolved = ""
		}
	}
	return daisugiResolved, daisugiErr
}
