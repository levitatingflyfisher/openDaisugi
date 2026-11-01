package fence

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// BwrapPath is the bwrap the sandbox runs: by absolute path, never through
// PATH, where a pane could put its own first (the security review, O39 class).
const BwrapPath = "/usr/bin/bwrap"

// TrustedBinary is nil when path resolves to a regular file owned by root,
// in a folder owned by root, neither writable by group or others. A
// symlink is judged by what it points to.
func TrustedBinary(path string) error {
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
		if sys.Uid != 0 {
			return fmt.Errorf("%s is not owned by root", p)
		}
		if st.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("%s can be written by group or others", p)
		}
	}
	return nil
}

// tiocstiSysctl is where the kernel says whether a process may type into
// its terminal. A test swaps it.
var tiocstiSysctl = "/proc/sys/dev/tty/legacy_tiocsti"

// TypingClosed is nil when the kernel refuses TIOCSTI to a process like a
// pane (dev.tty.legacy_tiocsti is 0). A kernel without the setting allows
// it, so it fails too.
func TypingClosed() error {
	b, err := os.ReadFile(tiocstiSysctl)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("this kernel has no dev.tty.legacy_tiocsti, so a process may type into its terminal")
		}
		return fmt.Errorf("cannot read dev.tty.legacy_tiocsti: %w", err)
	}
	if v := strings.TrimSpace(string(b)); v != "0" {
		return fmt.Errorf("dev.tty.legacy_tiocsti is %q: a process may type into its terminal", v)
	}
	return nil
}
