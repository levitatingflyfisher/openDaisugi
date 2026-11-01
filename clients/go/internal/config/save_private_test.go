package config

import (
	"os"
	"path/filepath"
	"testing"
)

// The data folder holds the commands as captured: a folder Save makes is
// 0700, as make_private_dirs makes it. One already there keeps its mode.
func TestSaveMakesTheDataFolderPrivate(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".opendaisugi", "sub")
	if err := Save(filepath.Join(dir, "config.yaml"), home, map[string]any{"auto_tend": true}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(home, ".opendaisugi"), dir} {
		st, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o700 {
			t.Fatalf("%s is %o, want 700", d, st.Mode().Perm())
		}
	}
}

func TestSaveKeepsTheModeOfAFolderAlreadyThere(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".opendaisugi")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Save(filepath.Join(dir, "config.yaml"), home, map[string]any{"auto_tend": true}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o755 {
		t.Fatalf("mode %o, want 755 kept", st.Mode().Perm())
	}
}
