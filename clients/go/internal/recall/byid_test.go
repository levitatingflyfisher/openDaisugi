package recall

import (
	"os"
	"path/filepath"
	"testing"
)

// Security review Low 1 on recall-by-id: no password-database home means no workspace.
func TestWithNoHomeThereIsNoWorkspace(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := Workspace(""); got != "" {
		t.Fatalf("no home gave workspace %q", got)
	}
	if got := Workspace("/home/u"); got != real {
		t.Fatalf("Workspace = %q, want %q", got, real)
	}
}

// Security review nit: Clip replaces an invalid byte as Python's text does (U+FFFD),
// and never cuts inside a character.
func TestClipReplacesInvalidBytesAndCutsOnACharacter(t *testing.T) {
	if got, cut := Clip("a\xffb"); got != "a�b" || cut {
		t.Fatalf("Clip = %q, %v", got, cut)
	}
	long := ""
	for len(long) < OutputClipBytes+10 {
		long += "é"
	}
	got, cut := Clip("x" + long)
	if !cut || len(got) > OutputClipBytes || got[len(got)-2:] != "é" {
		t.Fatalf("len %d, cut %v, tail %q", len(got), cut, got[len(got)-2:])
	}
}

// Security review Low 2: a working folder inside, or above, a data
// folder the warden guards is no workspace.
func TestAWorkingFolderByAGuardedDataFolderIsNoWorkspace(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("OPENDAISUGI_HOME", filepath.Join(root, "data"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "xdg"))
	for _, where := range []string{"data", "data/journal", "xdg/opendaisugi/x", "xdg", "home/.opendaisugi", "home/.opendaisugi/pathways"} {
		dir := filepath.Join(root, where)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		if got := Workspace(home); got != "" {
			t.Errorf("%s: workspace %q", where, got)
		}
	}
	plain := filepath.Join(root, "project")
	if err := os.MkdirAll(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(plain)
	real, _ := filepath.EvalSymlinks(plain)
	if got := Workspace(home); got != real {
		t.Errorf("project: %q, want %q", got, real)
	}
}
