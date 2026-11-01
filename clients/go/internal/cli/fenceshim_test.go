package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// Security Medium on fence-mise: `mise which` runs outside the fence on a
// pane's behalf, so it runs the resolved mise by its path, from /, with a
// clean environment. A mise.toml planted in the pane's folder and a
// MISE_CONFIG_FILE or other variable the pane set are never seen.
func TestTheShimLookupIgnoresAPlantedConfigAndTheCallersEnvironment(t *testing.T) {
	dir := t.TempDir()
	mise := filepath.Join(dir, "mise")
	script := `#!/bin/sh
if [ -n "$MISE_CONFIG_FILE" ] || [ -n "$PLANTED" ] || [ -f mise.toml ] || [ -f .mise.toml ]; then echo /planted; exit 0; fi
[ "$(pwd)" = / ] || { echo /wrong-folder; exit 0; }
[ "$PATH" = /usr/bin:/bin ] || { echo /wrong-path; exit 0; }
echo "$HOME/real-$1-$2-$USER"
`
	if err := os.WriteFile(mise, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	pane := filepath.Join(dir, "pane")
	if err := os.MkdirAll(pane, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"mise.toml", ".mise.toml"} {
		if err := os.WriteFile(filepath.Join(pane, f), []byte("[env]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(pane)
	t.Setenv("MISE_CONFIG_FILE", filepath.Join(pane, "mise.toml"))
	t.Setenv("PLANTED", "1")
	got, err := shimWhich(mise, "claude", "/home/u", "u")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/home/u/real-which-claude-u" {
		t.Fatalf("got %q", got)
	}
}
