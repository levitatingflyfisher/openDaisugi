package toolchain

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGhosttyPrefixHonoursOverride(t *testing.T) {
	t.Setenv("COPPICE_GHOSTTY_PREFIX", "/opt/gvt")
	if got := GhosttyPrefix(); got != "/opt/gvt" {
		t.Fatalf("GhosttyPrefix() = %q, want /opt/gvt", got)
	}
}

func writePC(t *testing.T, prefix string) {
	t.Helper()
	pc := filepath.Join(prefix, "share", "pkgconfig")
	if err := os.MkdirAll(pc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pc, "libghostty-vt-static.pc"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeNative writes a native.sh that prints prefix for --print-prefix and
// names it in COPPICE_NATIVE_SH, the hook toolchain.sh reads too.
func fakeNative(t *testing.T, prefix string) {
	t.Helper()
	sh := filepath.Join(t.TempDir(), "native.sh")
	body := "#!/bin/sh\n[ \"$1\" = --print-prefix ] && echo '" + prefix + "'\n"
	if err := os.WriteFile(sh, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPPICE_NATIVE_SH", sh)
}

// With no override, the prefix is the native prefix (native.sh
// --print-prefix) when it holds libghostty-vt: one box holds one build,
// the one install.sh links.
func TestGhosttyPrefixIsTheNativePrefixWhenItHoldsTheLibrary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("COPPICE_GHOSTTY_PREFIX", "")
	native := filepath.Join(t.TempDir(), "native", "stamp")
	writePC(t, native)
	fakeNative(t, native)
	if got := GhosttyPrefix(); got != native {
		t.Fatalf("GhosttyPrefix() = %q, want the native prefix %q", got, native)
	}
}

// When the native prefix has no libghostty-vt, the prefix is
// $XDG_CACHE_HOME/opendaisugi/ghostty-vt (~/.cache when unset), beside the
// native prefix and the toolchain. The warden guards the data dir, so a
// build line that names a prefix there is refused: a build in the data dir,
// or at the old ~/.local/ghostty-vt, is never chosen (board, 14 Nov).
func TestGhosttyPrefixFallsBackUnderTheCacheDirNeverTheDataDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("COPPICE_GHOSTTY_PREFIX", "")
	t.Setenv("XDG_CACHE_HOME", "")
	data := filepath.Join(home, "data")
	t.Setenv("XDG_DATA_HOME", data)
	writePC(t, filepath.Join(data, "opendaisugi", "ghostty-vt"))
	writePC(t, filepath.Join(home, ".local", "ghostty-vt"))
	fakeNative(t, filepath.Join(t.TempDir(), "empty"))
	if got, want := GhosttyPrefix(), filepath.Join(home, ".cache", "opendaisugi", "ghostty-vt"); got != want {
		t.Fatalf("XDG_CACHE_HOME unset: GhosttyPrefix() = %q, want %q", got, want)
	}
	xdg := filepath.Join(home, "xdg-cache")
	t.Setenv("XDG_CACHE_HOME", xdg)
	if got, want := GhosttyPrefix(), filepath.Join(xdg, "opendaisugi", "ghostty-vt"); got != want {
		t.Fatalf("XDG_CACHE_HOME set: GhosttyPrefix() = %q, want %q", got, want)
	}
}

// A native.sh that is missing or fails gives no prefix.
func TestGhosttyPrefixFallsBackWhenNativeShFails(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("COPPICE_GHOSTTY_PREFIX", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("COPPICE_NATIVE_SH", filepath.Join(home, "no-such-native.sh"))
	if got, want := GhosttyPrefix(), filepath.Join(home, ".cache", "opendaisugi", "ghostty-vt"); got != want {
		t.Fatalf("GhosttyPrefix() = %q, want %q", got, want)
	}
}

// native.sh refuses to print its prefix without the pinned zig on PATH,
// and a shell that runs go test seldom has it. The question goes with the
// pinned toolchain (toolchain.sh --print-path) on PATH, or every cgo test
// would look in an empty fallback.
func TestNativePrefixIsFoundWithoutZigOnPath(t *testing.T) {
	t.Setenv("COPPICE_NATIVE_SH", "")
	t.Setenv("PATH", "/usr/bin:/bin")
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	out, err := exec.Command("../../scripts/toolchain.sh", "--print-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	zigDir := strings.SplitN(strings.TrimSpace(string(out)), ":", 2)[0]
	if err := os.MkdirAll(zigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(zigDir, "zig"), []byte("#!/bin/sh\necho 0.16.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := nativePrefix()
	if want := filepath.Join(cache, "opendaisugi", "native") + "/"; !strings.HasPrefix(got, want) {
		t.Fatalf("nativePrefix() = %q with the pinned zig installed and none on PATH, want one under %s", got, want)
	}
}

// With no hook, the tests ask the native.sh of the checkout they run in.
func TestNativeScriptIsTheCheckoutsOwn(t *testing.T) {
	t.Setenv("COPPICE_NATIVE_SH", "")
	want, err := filepath.Abs("../../../../clients/go/scripts/native.sh")
	if err != nil {
		t.Fatal(err)
	}
	if got := nativeScript(); got != want {
		t.Fatalf("nativeScript() = %q, want %q", got, want)
	}
}

// The walk up from the working directory stops at the checkout's top
// level: a native.sh above it belongs to some other tree, and running it
// would run code this checkout never chose (the security review of 0df86bab).
func TestNativeScriptStopsAtTheGitTopLevel(t *testing.T) {
	t.Setenv("COPPICE_NATIVE_SH", "")
	outer := t.TempDir()
	sh := filepath.Join(outer, "clients", "go", "scripts", "native.sh")
	if err := os.MkdirAll(filepath.Dir(sh), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sh, []byte("#!/bin/sh\necho /planted\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, git := range []string{"dir", "file"} {
		t.Run(git, func(t *testing.T) {
			top := filepath.Join(outer, "repo-"+git)
			sub := filepath.Join(top, "a", "b")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			if git == "dir" {
				err := os.Mkdir(filepath.Join(top, ".git"), 0o755)
				if err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(filepath.Join(top, ".git"), []byte("gitdir: elsewhere\n"), 0o644); err != nil {
				t.Fatal(err) // a worktree's .git is a file
			}
			t.Chdir(sub)
			if got := nativeScript(); got != "" {
				t.Fatalf("nativeScript() = %q, want \"\": it left the checkout", got)
			}
		})
	}
}

// toolchain.sh changes no global Go setting and writes nothing onto PATH:
// zig and cmake go under the cache directory, pinned by version and
// sha256, and are used even when another zig or cmake is on PATH.
func TestToolchainScriptHasNoGlobalSideEffects(t *testing.T) {
	raw, err := os.ReadFile("../../scripts/toolchain.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, bad := range []string{"go env -w", "coppice-pkg-config", "uv tool install", "ln -s", ".local/bin", "XDG_BIN_HOME", "command -v zig", "command -v cmake", "$HOME/.local/zig-", "XDG_DATA_HOME", ".local/ghostty-vt"} {
		if strings.Contains(s, bad) {
			t.Errorf("toolchain.sh holds %q", bad)
		}
	}
	for _, good := range []string{
		`${XDG_CACHE_HOME:-$HOME/.cache}/opendaisugi/ghostty-vt`,
		`-Doptimize=ReleaseFast`,
		`CMAKE_VERSION="4.4.3"`,
		"bae3c4954623ec4d62e62c70443f0da7988b733111c2871fcc6a31ead5137e20",
		"520ff2ba3afb7a1e34a0ab222c0f4e89ad334dc7462814886e099bdf6ba8cbb3",
		"6c95b37116bb5c714656e4f76931ebdcb739209a1aee91cf51408ccfe137694e",
		`export PATH="$zig_dir:$cmake_bin:$PATH"`,
		`echo "  export PATH=`,
	} {
		if !strings.Contains(s, good) {
			t.Errorf("toolchain.sh lacks %q", good)
		}
	}
}

func TestHaveGhosttyVTIsFalseWithoutThePkgconfigFile(t *testing.T) {
	t.Setenv("COPPICE_GHOSTTY_PREFIX", t.TempDir())
	if HaveGhosttyVT() {
		t.Fatal("HaveGhosttyVT() = true for an empty prefix, want false")
	}
}

func TestHaveGhosttyVTIsTrueWhenThePkgconfigFileExists(t *testing.T) {
	dir := t.TempDir()
	pc := filepath.Join(dir, "share", "pkgconfig")
	if err := os.MkdirAll(pc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pc, "libghostty-vt-static.pc"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPPICE_GHOSTTY_PREFIX", dir)
	if !HaveGhosttyVT() {
		t.Fatal("HaveGhosttyVT() = false with the pkgconfig file present, want true")
	}
}

// The skip reason is a user-facing string. It must teach the next command,
// per the global copy rule.
func TestSkipReasonNamesTheInstallerCommand(t *testing.T) {
	t.Setenv("COPPICE_GHOSTTY_PREFIX", t.TempDir())
	got := SkipReason()
	if !strings.Contains(got, "scripts/toolchain.sh") {
		t.Fatalf("SkipReason() = %q, want it to name scripts/toolchain.sh", got)
	}
	if strings.Contains(got, "—") {
		t.Fatalf("SkipReason() = %q, want no em-dash", got)
	}
}

func TestSkipReasonIsEmptyWhenTheLibraryIsPresent(t *testing.T) {
	dir := t.TempDir()
	pc := filepath.Join(dir, "share", "pkgconfig")
	if err := os.MkdirAll(pc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pc, "libghostty-vt-static.pc"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPPICE_GHOSTTY_PREFIX", dir)
	if got := SkipReason(); got != "" {
		t.Fatalf("SkipReason() = %q, want empty", got)
	}
}

// RequireOrSkip is the one helper CI's silent-green guard depends on: when
// COPPICE_REQUIRE_TOOLCHAIN is unset, a missing toolchain skips a test
// exactly as SkipReason always has. When it is set, the same missing
// toolchain fails the test instead - CI sets it so a wrong
// COPPICE_GHOSTTY_PREFIX cannot turn a whole suite green by skipping every
// cgo test silently (a wrong prefix has been measured to skip 202 of 484
// tests while the suite still reports ok).
//
// The skip case runs inside a real subtest: t.Run reports true for a
// subtest that skipped cleanly, and a skip does not taint the parent's own
// result, so this is safe to observe directly. The fail case cannot use the
// same trick - a failing subtest taints its parent regardless of what the
// parent does afterward, so t.Run's own return value cannot be checked
// without this test itself failing. skipFatalTracker, below, is what
// stands in for t there instead: it records that Fatalf was called rather
// than actually stopping the goroutine the way a real *testing.T's Fatal
// would.
func TestRequireOrSkipSkipsWhenNotRequired(t *testing.T) {
	t.Setenv("COPPICE_GHOSTTY_PREFIX", t.TempDir())
	t.Setenv("COPPICE_REQUIRE_TOOLCHAIN", "")
	ranPast := false
	ok := t.Run("inner", func(t *testing.T) {
		RequireOrSkip(t)
		ranPast = true
	})
	if !ok {
		t.Fatal("the inner subtest failed, want a clean skip")
	}
	if ranPast {
		t.Fatal("RequireOrSkip did not actually skip when the toolchain is missing")
	}
}

func TestRequireOrSkipFailsWhenRequired(t *testing.T) {
	t.Setenv("COPPICE_GHOSTTY_PREFIX", t.TempDir())
	t.Setenv("COPPICE_REQUIRE_TOOLCHAIN", "1")
	ft := &skipFatalTracker{}
	RequireOrSkip(ft)
	if !ft.failed {
		t.Fatal("RequireOrSkip did not fail: COPPICE_REQUIRE_TOOLCHAIN was set " +
			"and the toolchain is missing")
	}
	if ft.skipped {
		t.Fatal("RequireOrSkip skipped instead of failing when COPPICE_REQUIRE_TOOLCHAIN was set")
	}
}

// skipFatalTracker is a minimal skipFataler that records what RequireOrSkip
// called instead of acting on it, so a test can assert on the outcome
// without a real t.Fatal's runtime.Goexit ending the goroutine.
type skipFatalTracker struct {
	failed  bool
	skipped bool
}

func (f *skipFatalTracker) Helper()                           {}
func (f *skipFatalTracker) Skip(args ...any)                  { f.skipped = true }
func (f *skipFatalTracker) Fatalf(format string, args ...any) { f.failed = true }

func TestRequireOrSkipDoesNothingWhenTheLibraryIsPresent(t *testing.T) {
	dir := t.TempDir()
	pc := filepath.Join(dir, "share", "pkgconfig")
	if err := os.MkdirAll(pc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pc, "libghostty-vt-static.pc"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPPICE_GHOSTTY_PREFIX", dir)
	t.Setenv("COPPICE_REQUIRE_TOOLCHAIN", "1") // must not matter: nothing to require here
	ranPast := false
	ok := t.Run("inner", func(t *testing.T) {
		RequireOrSkip(t)
		ranPast = true
	})
	if !ok || !ranPast {
		t.Fatal("RequireOrSkip stopped a test the library is actually present for")
	}
}
