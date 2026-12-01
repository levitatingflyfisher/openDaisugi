package fence

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A harness installed by mise is on the PATH as a link to mise itself (a
// shim). Inside the fence mise cannot write its state or wrapper folders,
// and it must not: those folders are run later by unfenced processes
// (security review, the one-pane trial of 15 Nov). So the fence resolves the shim to
// the real binary before it applies itself, and runs that.

type miseBox struct {
	home, shims, real, miseDir string
}

func newMiseBox(t *testing.T) miseBox {
	t.Helper()
	// The box's mise is in a temp folder; the real trust check has its own
	// test below.
	real := trustedMise
	trustedMise = func(string) bool { return true }
	t.Cleanup(func() { trustedMise = real })
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	mise := filepath.Join(root, "usr", "bin", "mise")
	shims := filepath.Join(home, ".local", "share", "mise", "shims")
	installs := filepath.Join(home, ".local", "share", "mise", "installs", "claude", "2.1.325")
	for _, d := range []string{filepath.Dir(mise), shims, installs} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{mise, filepath.Join(installs, "claude")} {
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(mise, filepath.Join(shims, "claude")); err != nil {
		t.Fatal(err)
	}
	return miseBox{home: home, shims: shims, real: filepath.Join(installs, "claude"), miseDir: filepath.Dir(mise)}
}

func (b miseBox) options(which func(string, string) (string, error)) Options {
	return Options{
		Cmd:     []string{"claude"},
		Environ: []string{"HOME=" + b.home, "PATH=" + b.shims + ":" + b.miseDir},
		Cwd:     b.home,
		Which:   which,
	}
}

func TestAMiseShimIsResolvedToTheRealBinaryBeforeTheFence(t *testing.T) {
	b := newMiseBox(t)
	var asked []string
	in, exe, err := Gather(b.options(func(mise, name string) (string, error) {
		if !strings.HasSuffix(mise, "/usr/bin/mise") {
			t.Errorf("mise ran from %q, not its resolved path", mise)
		}
		asked = append(asked, name)
		return b.real, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if exe != b.real || strings.Join(asked, ",") != "claude" {
		t.Fatalf("exe %q, asked %v", exe, asked)
	}
	found := false
	for _, d := range in.ExeDirs {
		found = found || d == filepath.Dir(b.real)
	}
	if !found {
		t.Fatalf("the real binary's folder is not an exe dir: %v", in.ExeDirs)
	}
}

func TestAShimThatCannotBeResolvedDoesNotStart(t *testing.T) {
	b := newMiseBox(t)
	for name, which := range map[string]func(string, string) (string, error){
		"mise fails":        func(string, string) (string, error) { return "", errors.New("no such tool") },
		"a relative answer": func(string, string) (string, error) { return "claude", nil },
		"another shim":      func(string, string) (string, error) { return filepath.Join(b.shims, "claude"), nil },
		"a missing file":    func(string, string) (string, error) { return filepath.Join(b.home, "nope"), nil },
		"no resolver":       nil,
	} {
		_, exe, err := Gather(b.options(which))
		var se *ShimError
		if !errors.As(err, &se) || exe != "" || se.Name != "claude" {
			t.Errorf("%s: exe %q, err %v", name, exe, err)
		}
	}
}

func TestMiseItselfAndAPlainBinaryAreNotResolved(t *testing.T) {
	b := newMiseBox(t)
	never := func(string, string) (string, error) { t.Fatal("asked mise"); return "", nil }
	o := b.options(never)
	o.Cmd = []string{"mise"}
	if _, exe, err := Gather(o); err != nil || !strings.HasSuffix(exe, "/usr/bin/mise") {
		t.Fatalf("mise: %q %v", exe, err)
	}
	o = b.options(never)
	o.Cmd = []string{b.real}
	if _, exe, err := Gather(o); err != nil || exe != b.real {
		t.Fatalf("a plain binary: %q %v", exe, err)
	}
}

// Security review: a fenced pane must not write mise's shims, installs, state or
// config; they are run later by unfenced processes (the class of O39).
func TestAFencedPaneCannotWriteMisesFolders(t *testing.T) {
	b := newMiseBox(t)
	in, _, err := Gather(b.options(func(string, string) (string, error) { return b.real, nil }))
	if err != nil {
		t.Fatal(err)
	}
	in.Harness = "claude"
	plan := Plan(in)
	for _, target := range []string{
		filepath.Join(b.shims, "claude"),
		filepath.Join(b.home, ".local", "share", "mise", "installs", "claude", "2.1.325", "claude"),
		filepath.Join(b.home, ".local", "share", "mise", "command-wrappers", "x"),
		filepath.Join(b.home, ".local", "state", "mise", "tracked-configs", "x"),
		filepath.Join(b.home, ".config", "mise", "config.toml"),
	} {
		for _, r := range plan.Rules {
			if r.Mode == "rw" && (target == r.Path || strings.HasPrefix(target, strings.TrimRight(r.Path, "/")+"/")) {
				t.Errorf("%s is writable through %v", target, r)
			}
		}
	}
}

// The security review of e576093a: a fenced parent can put a program named mise
// first on a child pane's PATH. Only a root-owned system file, in folders
// only root can write, is run.
func TestAPlantedMiseIsNotRun(t *testing.T) {
	b := newMiseBox(t)
	trustedMise = rootOwnedSystemFile
	ran := false
	_, exe, err := Gather(b.options(func(string, string) (string, error) { ran = true; return b.real, nil }))
	var se *ShimError
	if !errors.As(err, &se) || exe != "" || ran || !strings.Contains(se.Why, "root-owned") {
		t.Fatalf("exe %q, ran %v, err %v", exe, ran, err)
	}
	if rootOwnedSystemFile("usr/bin/mise") || rootOwnedSystemFile("/nonexistent/mise") {
		t.Fatal("a relative or missing path is trusted")
	}
	if fi, err := os.Stat("/usr/bin/mise"); err == nil && fi.Mode().IsRegular() {
		if !rootOwnedSystemFile("/usr/bin/mise") {
			t.Fatal("this box's /usr/bin/mise is not trusted")
		}
	}
}

// The trial of 15 Nov (w1:p280): mise named .../installs/claude/latest/claude,
// and latest is a link to 2.1.325. Only the real folder is granted, so the
// fence runs the fully resolved path, never one through a link.
func TestTheShimIsRunByItsFullyResolvedPath(t *testing.T) {
	b := newMiseBox(t)
	latest := filepath.Join(filepath.Dir(filepath.Dir(b.real)), "latest")
	if err := os.Symlink("2.1.325", latest); err != nil {
		t.Fatal(err)
	}
	in, exe, err := Gather(b.options(func(string, string) (string, error) {
		return filepath.Join(latest, "claude"), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if exe != b.real {
		t.Fatalf("exe %q, want the resolved %q", exe, b.real)
	}
	found := false
	for _, d := range in.ExeDirs {
		found = found || d == filepath.Dir(b.real)
	}
	if !found {
		t.Fatalf("the real folder is not an exe dir: %v", in.ExeDirs)
	}
}
