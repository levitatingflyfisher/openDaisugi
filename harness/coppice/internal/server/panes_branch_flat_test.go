package server

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/pando"

	"github.com/opendaisugi/coppice/internal/config"
)

// Branches are flat. A lead is routed by its folder, a
// lead may start a long-running helper on its own branch, and a branch
// name is one label.

// leadSpawnServer is a server whose claude harness is a stub.
func leadSpawnServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prog, _ := claudeStub(t)
	if err := config.Save(config.Config{Harness: map[string]config.Harness{"claude": {Command: prog}}}); err != nil {
		t.Fatal(err)
	}
	return newEndedServer(t)
}

// A lead's spawn records its folder on the branch: a chat in the folder,
// or below it, belongs to the branch with no session map.
func TestALeadSpawnRecordsItsFolder(t *testing.T) {
	s := leadSpawnServer(t)
	proj := t.TempDir()
	if _, err := s.spawnLead(proj, "trefoil", "build the reader", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := pando.BranchFolder(s.branchStoreDir(), "trefoil"); got != proj {
		t.Fatalf("the branch's folder is %q, want %q", got, proj)
	}
	if got := pando.BranchForCwd(s.branchStoreDir(), filepath.Join(proj, "src")); got != "trefoil" {
		t.Fatalf("a chat in the lead's folder belongs to %q", got)
	}
	for _, p := range s.tree.Panes() {
		if p.Env[pando.BranchVar] == "trefoil" && p.Cwd != proj {
			t.Fatalf("the lead runs in %s, not its folder", p.Cwd)
		}
	}
}

// A lead whose folder nests with another branch's folder does not start,
// and the caller is told why in plain words.
func TestALeadSpawnRefusesAFolderThatNests(t *testing.T) {
	s := leadSpawnServer(t)
	proj := t.TempDir()
	if err := pando.SetBranchFolder(s.branchStoreDir(), "other", proj); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{proj, filepath.Join(proj, "sub")} {
		_, err := s.spawnLead(dir, "trefoil", "build the reader", "", "")
		if err == nil {
			t.Fatalf("a lead in %s started inside the folder of branch other", dir)
		}
		for _, want := range []string{"does not start", "nests with", "branch other"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("refusal %q does not say %q", err, want)
			}
		}
	}
	for _, p := range s.tree.Panes() {
		if p.Env[pando.BranchVar] == "trefoil" {
			t.Fatalf("a refused lead has a pane: %+v", p)
		}
	}
	if got := pando.BranchFolder(s.branchStoreDir(), "trefoil"); got != "" {
		t.Fatalf("a refused lead recorded the folder %q", got)
	}
}

// A lead may start a long-running helper (the owner, 14 Nov: leads
// spawning helpers is the point). Branches stay flat: the helper keeps its
// chat in the lead's own branch, with no skip marker, and names no branch
// of its own. A worker, and an agent with no branch, still cannot: a worker
// is short work, and only the steward starts a lead.
func TestALeadStartsALongRunningHelperOnItsOwnBranch(t *testing.T) {
	s := newEndedServer(t)
	prog, _ := claudeStub(t)
	lead := leadPane(t, s, prog, "trefoil")
	r := createFromPane(t, s, lead, prog, fmt.Sprintf(`,"long_running":true,"env":{%q:"other",%q:"1"}`, pando.BranchVar, pando.SkipVar))
	if r["ok"] != true {
		t.Fatalf("a lead could not start a long-running helper: %v", r)
	}
	h, _ := s.tree.Pane(r["result"].(map[string]any)["pane"].(string))
	if h.Env[pando.BranchVar] != "trefoil" {
		t.Fatalf("the helper is not on its lead's branch: %v", h.Env)
	}
	if _, ok := h.Env[pando.SkipVar]; ok {
		t.Fatalf("the helper's chat is skipped: %v", h.Env)
	}
	if _, ok := h.Env[LeadObjectsVar]; ok {
		t.Fatalf("the helper took an object store from the request: %v", h.Env)
	}
	if _, err := pando.ExistingBranch(s.branchStoreDir(), "other"); err == nil {
		t.Fatal("a helper made a branch of its own")
	}
	// A helper on the branch may start one too: it is the same flat branch.
	if r = createFromPane(t, s, h.ID, prog, `,"long_running":true`); r["ok"] != true {
		t.Fatalf("a helper could not start a helper: %v", r)
	}
	// A helper names no branch of its own.
	if r = createFromPane(t, s, lead, prog, `,"long_running":true,"pando_branch":"ui"`); r["ok"] == true {
		t.Fatalf("a helper took pando_branch: %v", r)
	}
	// An agent with no branch cannot start a long-running agent.
	r = createFromPane(t, s, "w1:p99", prog, `,"long_running":true`)
	if r["ok"] == true {
		t.Fatalf("an agent with no branch started a lead: %v", r)
	}
	if msg := fmt.Sprint(r["error"]); !strings.Contains(msg, "only the steward") {
		t.Fatalf("the refusal does not say only the steward starts a lead: %s", msg)
	}
	if _, err := pando.ExistingBranch(s.branchStoreDir(), "ui"); err == nil {
		t.Fatal("a refused pane made a branch")
	}
}

// A branch name is one label: a "/" is refused with pando's own words,
// for a lead and for a worker.
func TestABranchNameWithASlashIsRefused(t *testing.T) {
	w, _ := leadServer(t)
	_, want := pando.ParseBranch("trefoil/ui")
	if want == nil {
		t.Fatal("pando takes trefoil/ui")
	}
	for _, long := range []bool{true, false} {
		_, err := w.toolSpawnFull(w.fc, "trefoil", "build the reader", "", "", branchSpec{}, pandoSpawn{Branch: "trefoil/ui", Long: long})
		if err == nil || err.Error() != want.Error() {
			t.Fatalf("long=%v: got %v, want %v", long, err, want)
		}
	}
	for _, p := range w.tree.Panes() {
		if p.Env[pando.BranchVar] != "" {
			t.Fatalf("a refused spawn made a lead: %+v", p)
		}
	}
}
