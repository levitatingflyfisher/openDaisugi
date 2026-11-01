package cli

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The plan file is made new, mode 0600 whatever the umask, never through
// a link, and read back only when it is still this user's, mode 0600.
func TestThePlanFileIsNewPrivateAndReadBackOnlyThen(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "plan.json")
	old := syscall.Umask(0o277)
	err := writePlanFile(p, fencePlanFile{V: 1, Workspace: "/w", Argv: []string{"sh"}})
	syscall.Umask(old)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	pf, err := readPlanFile(p)
	if err != nil || pf.Workspace != "/w" {
		t.Fatalf("%v %+v", err, pf)
	}
	if err := writePlanFile(p, fencePlanFile{V: 1}); err == nil {
		t.Fatal("wrote over an existing plan file")
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(filepath.Join(dir, "target.json"), link); err != nil {
		t.Fatal(err)
	}
	if err := writePlanFile(link, fencePlanFile{V: 1}); err == nil {
		t.Fatal("wrote through a link")
	}
	if _, err := os.Lstat(filepath.Join(dir, "target.json")); err == nil {
		t.Fatal("the link's target was made")
	}
	if _, err := readPlanFile(link); err == nil {
		t.Fatal("read through a link")
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := readPlanFile(p); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("read a loose file: %v", err)
	}
	v2 := filepath.Join(dir, "v2.json")
	if err := os.WriteFile(v2, []byte(`{"v":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPlanFile(v2); err == nil {
		t.Fatal("read a plan file of another version")
	}
}
