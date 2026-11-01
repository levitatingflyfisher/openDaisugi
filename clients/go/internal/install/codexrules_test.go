package install

import (
	"os"
	"path/filepath"
	"testing"
)

// The warden layer writes Codex's rules file: install._patch_codex_warden
// and codex_rules.write. The asset is the oracle's render
// (tests/test_codex_rules.py holds the two equal).
func TestCodexWardenWritesTheRulesFile(t *testing.T) {
	want, err := os.ReadFile("assets/codex/opendaisugi.rules")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	rules := filepath.Join(home, ".codex/rules")
	os.MkdirAll(rules, 0o700)
	other := filepath.Join(rules, "default.rules")
	os.WriteFile(other, []byte("prefix_rule(pattern = [\"ls\"], decision = \"allow\")\n"), 0o600)
	ours := filepath.Join(rules, "opendaisugi.rules")
	os.WriteFile(ours, []byte("# an older, hand-edited copy\n"), 0o600)

	only := Opts{Only: map[string]bool{LayerWarden: true}}
	root := filepath.Join(home, ".local/share/opendaisugi/warden")
	run := func() *Change {
		ch, err := PlanInstall(Runtimes[1], home, "/opt/bin/daisugi", root, only)
		if err != nil || ch.Failed {
			t.Fatalf("%v %+v", err, ch)
		}
		if _, err := ApplyChange(ch); err != nil {
			t.Fatal(err)
		}
		return ch
	}
	ch := run()
	if !holds(ch, ours) {
		t.Fatal("the first install did not plan the rules file")
	}
	got, _ := os.ReadFile(ours)
	if string(got) != string(want) {
		t.Fatalf("rules file:\n%s", got)
	}
	// Again: nothing to write, and no backup of daisugi's own file.
	if holds(run(), ours) {
		t.Fatal("a second install rewrote a current rules file")
	}
	if m, _ := filepath.Glob(ours + ".bak*"); len(m) != 0 {
		t.Fatalf("backups: %v", m)
	}

	rv, err := PlanReverseAll(Runtimes[1], home, map[string]bool{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyChange(rv); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(ours); err == nil {
		t.Fatal("uninstall left the rules file")
	}
	if b, _ := os.ReadFile(other); string(b) != "prefix_rule(pattern = [\"ls\"], decision = \"allow\")\n" {
		t.Fatalf("uninstall changed another rules file: %q", b)
	}
}

func TestCodexWardenPlanNamesTheRulesFile(t *testing.T) {
	home := t.TempDir()
	steps := PlanSteps(Runtimes[1], home, false, false, false, "")
	var n int
	for _, s := range steps {
		if s.Layer == LayerWarden && s.Target == filepath.Join(home, ".codex/rules/opendaisugi.rules") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("steps: %+v", steps)
	}
}

func holds(ch *Change, p string) bool {
	for _, e := range ch.Edits {
		if e != nil && e.Path == p {
			return true
		}
	}
	return false
}
