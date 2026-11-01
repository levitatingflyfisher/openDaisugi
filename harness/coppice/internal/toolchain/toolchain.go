// Package toolchain answers one question for the rest of coppice: are the
// build-time pieces of libghostty-vt present on this machine? cgo tests ask it
// so they skip with a reason instead of failing with a linker error.
package toolchain

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// GhosttyPrefix is where the tests look for libghostty-vt, by the rule
// scripts/toolchain.sh and scripts/preflight.sh follow too:
// COPPICE_GHOSTTY_PREFIX when set; else the native prefix
// (clients/go/scripts/native.sh --print-prefix) when it holds the library,
// the one build install.sh links; else
// $XDG_CACHE_HOME/opendaisugi/ghostty-vt (~/.cache when unset), where
// toolchain.sh builds one. Every place is under the cache dir, beside the
// native prefix and the toolchain: the warden guards the data dir, so a
// build line that names a prefix there is refused (board, 14 Nov).
func GhosttyPrefix() string {
	if p := os.Getenv("COPPICE_GHOSTTY_PREFIX"); p != "" {
		return p
	}
	if p := nativePrefix(); p != "" && hasPC(p) {
		return p
	}
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		home, _ := os.UserHomeDir()
		cache = filepath.Join(home, ".cache")
	}
	return filepath.Join(cache, "opendaisugi", "ghostty-vt")
}

// nativeScript is the native.sh to ask: COPPICE_NATIVE_SH when set (a test
// hook, the one toolchain.sh reads), else clients/go/scripts/native.sh of
// the checkout around the working directory, "" outside one. The walk up
// stops at the checkout's top level (the folder holding .git, a folder in a
// clone and a file in a worktree), so it never runs another tree's script.
func nativeScript() string {
	if p := os.Getenv("COPPICE_NATIVE_SH"); p != "" {
		return p
	}
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		sh := filepath.Join(dir, "clients", "go", "scripts", "native.sh")
		if st, err := os.Stat(sh); err == nil && !st.IsDir() {
			return sh
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return "" // the top level: a native.sh above it is another tree's
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// nativePrefix is what native.sh --print-prefix prints, "" when it fails.
// The script only prints the place; it builds nothing. It refuses without
// the pinned zig on PATH (the zig version is part of its stamp), so it is
// asked with the pinned toolchain (toolchain.sh --print-path) first on PATH.
func nativePrefix() string {
	sh := nativeScript()
	if sh == "" {
		return ""
	}
	cmd := exec.Command(sh, "--print-prefix")
	tc := filepath.Join(filepath.Dir(sh), "..", "..", "..", "harness", "coppice", "scripts", "toolchain.sh")
	if out, err := exec.Command(tc, "--print-path").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			cmd.Env = append(os.Environ(), "PATH="+p+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func hasPC(prefix string) bool {
	_, err := os.Stat(filepath.Join(prefix, "share", "pkgconfig", "libghostty-vt-static.pc"))
	return err == nil
}

// HaveGhosttyVT reports whether the static pkg-config file exists. That file is
// what the cgo directive in go-libghostty resolves, so its presence is the
// honest test of "can this package link".
func HaveGhosttyVT() bool {
	return hasPC(GhosttyPrefix())
}

// SkipReason is empty when the build deps are present. Otherwise it is the
// message a skipped test prints. It names the command that fixes the machine.
func SkipReason() string {
	if HaveGhosttyVT() {
		return ""
	}
	return "libghostty-vt is not built. Run harness/coppice/scripts/toolchain.sh to install it."
}

// skipFataler is the subset of testing.TB RequireOrSkip needs. A real
// *testing.T or *testing.B satisfies it already: Go's interfaces are
// structural, so any type with matching methods qualifies, without this
// package needing to import "testing" or name testing.TB at all.
// testing.TB itself could not stand in for this: it carries an unexported
// method precisely to refuse any type declared outside package testing,
// which would make toolchain_test.go unable to build its own fake for
// TestRequireOrSkipFailsWhenRequired - t.Run's own subtest failure would
// otherwise taint this whole test's result, with no way to observe Fatalf
// having fired without also failing the test proving it does.
type skipFataler interface {
	Helper()
	Skip(args ...any)
	Fatalf(format string, args ...any)
}

// RequireOrSkip is the one place every cgo-tainted test's own skip helper
// calls through to. When the toolchain is missing it skips t, the same as
// every caller already did by hand. When COPPICE_REQUIRE_TOOLCHAIN is also
// set, it fails t instead: CI sets that variable so a wrong
// COPPICE_GHOSTTY_PREFIX cannot turn a whole suite green by skipping every
// cgo test silently, the way SkipReason's own quiet skip otherwise would.
func RequireOrSkip(t skipFataler) {
	t.Helper()
	r := SkipReason()
	if r == "" {
		return
	}
	if os.Getenv("COPPICE_REQUIRE_TOOLCHAIN") != "" {
		t.Fatalf("COPPICE_REQUIRE_TOOLCHAIN is set: %s", r)
		return
	}
	t.Skip(r)
}
