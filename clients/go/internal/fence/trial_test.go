package fence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The sandbox trial of 15 Nov 2026 (pane w1:p281): the gaps it found.

// Claude writes its MCP server logs under ~/.cache/claude-cli-nodejs/<project>.
// The fence grants only this project's dir, so the fence makes it (and the
// cache dir above it) before the harness starts: under the fence Claude
// could not make either.
func TestEnsureHarnessDirsMakesThisProjectsMCPLogDir(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "code", "proj")
	if err := os.MkdirAll(filepath.Join(home, ".cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	EnsureHarnessDirs("claude", home, ws)
	name, _ := ClaudeProjectName(ws)
	own := filepath.Join(home, ClaudeMCPLogs, name)
	if st, err := os.Stat(own); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Fatalf("no private MCP log dir %s: %v", own, err)
	}
	// session-env is private: the fence never makes the shared one.
	if _, err := os.Lstat(filepath.Join(home, ".claude", "session-env")); err == nil {
		t.Fatal("the fence made the shared session-env")
	}
	// No ~/.cache: nothing is made.
	bare := t.TempDir()
	EnsureHarnessDirs("claude", bare, ws)
	if _, err := os.Lstat(filepath.Join(bare, ClaudeMCPLogs)); err == nil {
		t.Fatal("made the cache dir under a home with no ~/.cache")
	}
}

// The coppice secret dirs the sandbox hides must exist: bwrap cannot make a
// mount point inside the read-only bind of the coppice dir, and would not
// start. EnsureHidden makes each one that is missing, private to the owner.
func TestEnsureHiddenMakesTheMissingCoppiceSecretDirs(t *testing.T) {
	home := t.TempDir()
	coppice := filepath.Join(home, ".opendaisugi", "coppice")
	if err := os.MkdirAll(filepath.Join(coppice, "chat"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A connect-only rule over the coppice dir: a socket grant names the
	// socket file alone, so it is written here as a rule.
	in := Input{Home: home, Workspace: filepath.Join(home, "w"), Env: map[string]string{}}
	hidden := CoppiceHidden([]Rule{{coppice, "unix"}}, in)
	if len(hidden) != 4 {
		t.Fatalf("hidden %v", hidden)
	}
	if err := EnsureHidden(hidden); err != nil {
		t.Fatal(err)
	}
	for _, d := range hidden {
		if st, err := os.Stat(d); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v", d, err)
		}
	}
}

// Security Low 4: no claude harness path an unfenced process later runs is
// writable, and a fenced claude never stages an update.
func TestLow4ClaudeInstallerDirsAreReadOnly(t *testing.T) {
	home := "/home/user"
	p := Plan(Input{Harness: "claude", Home: home, Workspace: home + "/proj", Env: map[string]string{}})
	mode := map[string]string{}
	for _, r := range p.Rules {
		mode[r.Path] = r.Mode
	}
	for path, want := range map[string]string{".cache/claude": "ro", ".claude/statsig": "ro", ".local/state/claude": "rw"} {
		if got := mode[home+"/"+path]; got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
	for _, top := range []string{".cache/claude", ".claude/statsig", ".local/share/claude"} {
		for _, r := range p.Rules {
			if covers(home+"/"+top, r.Path) && writable(r.Mode) {
				t.Errorf("rw rule under %s: %v", top, r)
			}
		}
	}
}

func TestLow4AFencedClaudeHasTheUpdaterOff(t *testing.T) {
	in := []string{"HOME=/h", "DISABLE_AUTOUPDATER=0", "PATH=/usr/bin"}
	got := HarnessEnviron("claude", in)
	n := 0
	for _, kv := range got {
		if strings.HasPrefix(kv, "DISABLE_AUTOUPDATER=") {
			n++
			if kv != "DISABLE_AUTOUPDATER=1" {
				t.Errorf("got %s", kv)
			}
		}
	}
	if n != 1 || len(got) != 3 {
		t.Errorf("got %v", got)
	}
	if got := HarnessEnviron("codex", in); len(got) != 3 || got[1] != "DISABLE_AUTOUPDATER=0" {
		t.Errorf("codex: %v", got)
	}
}
