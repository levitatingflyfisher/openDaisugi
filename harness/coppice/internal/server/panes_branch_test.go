package server

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"daisugi-verify/pando"

	"github.com/opendaisugi/coppice/internal/config"
	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/steward"
)

func stewardReq(tool string, args map[string]any) steward.ToolRequest {
	return steward.ToolRequest{Tool: tool, Args: args}
}

// leadPane makes a claude pane the operator starts with a branch in its
// env, as spawnLead does, and returns its id.
func leadPane(t *testing.T, s *Server, prog, branch string) string {
	t.Helper()
	if _, err := pando.EnsureBranch(s.branchStoreDir(), branch, nil); err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf(`{"id":"1","cmd":"pane.create","cwd":%q,"kind":"pty","harness":"claude","cmd_argv":[%q,"--model","opus"],"env":{%q:%q}}`,
		t.TempDir(), prog, pando.BranchVar, branch)
	return result(t, roundTrip(t, s, req)[0])["pane"].(string)
}

// createFromPane sends pane.create as the pane id and returns the answer.
func createFromPane(t *testing.T, s *Server, as, prog, extra string) map[string]any {
	t.Helper()
	send, next, stop := stream(t, s)
	defer stop()
	send(`{"id":"0","cmd":"hello","role":"pane","pane":"` + as + `"}`)
	if r := next(); r["ok"] != true {
		t.Fatalf("hello: %v", r)
	}
	send(fmt.Sprintf(`{"id":"1","cmd":"pane.create","cwd":%q,"kind":"pty","harness":"claude","cmd_argv":[%q]%s}`, t.TempDir(), prog, extra))
	return next()
}

// A long-running agent's claude starts with no minted session id (its
// folder and its marker route it), and keeps no skip marker.
func TestALeadPaneStartsWithNoMintedSession(t *testing.T) {
	s := newEndedServer(t)
	prog, out := claudeStub(t)
	id := leadPane(t, s, prog, "trefoil")
	if f := strings.Fields(argLines(t, out, 1)[0]); slices.Contains(f, "--session-id") {
		t.Fatalf("args = %v", f)
	}
	rec, _ := s.tree.Pane(id)
	if _, ok := rec.Env[pando.SkipVar]; ok || rec.Env[pando.BranchVar] != "trefoil" {
		t.Fatalf("env = %v", rec.Env)
	}
	if len(listed(s)) != 0 {
		t.Fatalf("a lead's session is on the skip list: %v", listed(s))
	}
}

// A pane a lead asks for is a worker of the lead's branch, whatever branch
// the request names in its env. A long-running helper is
// TestALeadStartsALongRunningHelperOnItsOwnBranch.
func TestAPaneALeadAsksForStaysInsideItsBranch(t *testing.T) {
	s := newEndedServer(t)
	prog, _ := claudeStub(t)
	lead := leadPane(t, s, prog, "trefoil")
	r := createFromPane(t, s, lead, prog, fmt.Sprintf(`,"env":{%q:"other",%q:"0"}`, pando.BranchVar, pando.SkipVar))
	if r["ok"] != true {
		t.Fatalf("create: %v", r)
	}
	w, _ := s.tree.Pane(r["result"].(map[string]any)["pane"].(string))
	if w.Env[pando.BranchVar] != "trefoil" || w.Env[pando.SkipVar] != "1" {
		t.Fatalf("worker env = %v", w.Env)
	}
	// A worker that names a branch of its own is refused.
	if r = createFromPane(t, s, lead, prog, `,"pando_branch":"ui"`); r["ok"] == true {
		t.Fatalf("a worker took pando_branch: %v", r)
	}
	// A worker of the branch may not start a long-running agent.
	r = createFromPane(t, s, w.ID, prog, `,"long_running":true`)
	if r["ok"] == true {
		t.Fatalf("a worker started a lead: %v", r)
	}
	// A plain agent pane with no branch stays a closed worker, with no branch.
	r = createFromPane(t, s, "w1:p99", prog, fmt.Sprintf(`,"env":{%q:"trefoil"}`, pando.BranchVar))
	if r["ok"] != true {
		t.Fatalf("create: %v", r)
	}
	p, _ := s.tree.Pane(r["result"].(map[string]any)["pane"].(string))
	if _, ok := p.Env[pando.BranchVar]; ok || p.Env[pando.SkipVar] != "1" {
		t.Fatalf("root worker env = %v", p.Env)
	}
}

// A resume starts the pane from its record: the branch stays.
func TestAResumedLeadKeepsItsBranch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := newEndedServer(t)
	prog, out := claudeStub(t)
	id := leadPane(t, s, prog, "trefoil")
	waitDone(t, s, id)
	got := roundTrip(t, s, `{"id":"2","cmd":"pane.resume","pane":"`+id+`"}`)
	if !got[0].OK {
		t.Fatalf("pane.resume: %+v", got[0].Error)
	}
	newID := result(t, got[0])["pane"].(string)
	rec, _ := s.tree.Pane(newID)
	if rec.Env[pando.BranchVar] != "trefoil" {
		t.Fatalf("resumed env = %v", rec.Env)
	}
	if f := strings.Fields(argLines(t, out, 2)[1]); slices.Contains(f, "--session-id") {
		t.Fatalf("the restarted lead got a minted id: %v", f)
	}
}

// A fenced pane of a branch may read that branch, read only.
func TestAFencedLeadReadsItsBranchOnly(t *testing.T) {
	fakeFenceBin(t)
	s := newTestServer(t)
	armWarden(t, s)
	d, err := pando.EnsureBranch(s.branchStoreDir(), "trefoil", nil)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work", Env: map[string]string{pando.BranchVar: "trefoil"}}, s.fenceTmp("w1:p1"))
	if err != nil || !hasPair(w, "--allow", d) {
		t.Fatalf("wrap = %v, err %v", w, err)
	}
	for _, a := range w {
		if strings.HasSuffix(a, ":rw") && strings.Contains(a, "pando") {
			t.Fatalf("the branch is writable: %v", w)
		}
	}
	w, _ = s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work"}, s.fenceTmp("w1:p2"))
	if strings.Contains(strings.Join(w, " "), "pando") {
		t.Fatalf("a pane with no branch reads the memory: %v", w)
	}
	// A marker that does not resolve gives no grant at all.
	w, _ = s.fenceWrap(layout.Pane{Harness: "claude", Cwd: "/work", Env: map[string]string{pando.BranchVar: "../work"}}, s.fenceTmp("w1:p3"))
	if strings.Contains(strings.Join(w, " "), "pando") {
		t.Fatalf("a bad marker got a grant: %v", w)
	}
}

// spawn with long_running starts a lead pane in the project, with no
// minted session id.
func TestSpawnLongRunningStartsALeadPane(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prog, out := claudeStub(t)
	if err := config.Save(config.Config{Harness: map[string]config.Harness{"claude": {Command: prog}}}); err != nil {
		t.Fatal(err)
	}
	s := newEndedServer(t)
	proj := t.TempDir()
	msg, err := s.spawnLead(proj, "trefoil", "build the reader", "", "")
	if err != nil || !strings.Contains(msg, "branch trefoil") {
		t.Fatalf("%q %v", msg, err)
	}
	f := strings.Fields(argLines(t, out, 1)[0])
	if !slices.Equal(f, []string{"build", "the", "reader"}) {
		t.Fatalf("args = %v", f)
	}
	var lead layout.Pane
	for _, p := range s.tree.Panes() {
		if p.Env[pando.BranchVar] == "trefoil" {
			lead = p
		}
	}
	if lead.Cwd != proj || lead.Label != "trefoil-lead" || lead.Env[pando.SkipVar] != "" {
		t.Fatalf("lead = %+v", lead)
	}
}

// leadServer is a work server whose claude harness is a stub that writes
// its arguments to out.
func leadServer(t *testing.T) (w *workServer, out string) {
	t.Helper()
	w = newWorkServer(t)
	prog, out := claudeStub(t)
	cfg := config.Config{Projects: []string{w.project}, Harness: map[string]config.Harness{"claude": {Command: prog}}}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	return w, out
}

// A long-running spawn that names a model starts its lead on that model.
// The model is in the pane's own args too, so a resumed lead keeps it.
func TestALongRunningSpawnStartsItsLeadOnTheModel(t *testing.T) {
	w, out := leadServer(t)
	msg, err := w.toolSpawnFull(w.fc, "trefoil", "build the reader", "", "opus", branchSpec{}, pandoSpawn{Long: true})
	if err != nil || !strings.Contains(msg, "branch trefoil") {
		t.Fatalf("%q %v", msg, err)
	}
	f := strings.Fields(argLines(t, out, 1)[0])
	if !slices.Equal(f, []string{"--model", "opus", "build", "the", "reader"}) {
		t.Fatalf("args = %v, want --model opus build the reader", f)
	}
	var lead layout.Pane
	for _, p := range w.tree.Panes() {
		if p.Env[pando.BranchVar] == "trefoil" {
			lead = p
		}
	}
	if !slices.Equal(lead.ExtraArgs, []string{"--model", "opus", "build the reader"}) {
		t.Fatalf("the lead's own args = %q: a resume loses the model", lead.ExtraArgs)
	}
}

// The model of a long-running spawn is checked as a worker's is: it goes on
// claude's command line, so a value that reads as a flag starts no lead.
func TestALongRunningSpawnChecksItsModel(t *testing.T) {
	w, _ := leadServer(t)
	for _, bad := range []string{"-x", "--dangerously-skip-permissions", "m;rm", "a b"} {
		if _, err := w.toolSpawnFull(w.fc, "trefoil", "build the reader", "", bad, branchSpec{}, pandoSpawn{Long: true}); err == nil {
			t.Fatalf("the model %q was taken", bad)
		}
	}
	for _, p := range w.tree.Panes() {
		if p.Env[pando.BranchVar] != "" {
			t.Fatalf("a refused spawn made a lead: %+v", p)
		}
	}
}

// F1/F3: in a git repo a lead runs in a clone of its own, and the clone is
// its branch's folder, so every session in it belongs to the branch. A
// closed branch is opened again only by a new lead.
func TestALeadRunsInItsOwnCloneWhichIsItsBranchFolder(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prog, out := claudeStub(t)
	if err := config.Save(config.Config{Harness: map[string]config.Harness{"claude": {Command: prog}}}); err != nil {
		t.Fatal(err)
	}
	s := newEndedServer(t)
	repo := filepath.Join(t.TempDir(), "trefoil")
	for _, c := range [][]string{{"init", "-q", "-b", "main", repo}, {"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if b, err := exec.Command("git", c...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", c, err, b)
		}
	}
	if _, err := pando.EnsureBranch(s.branchStoreDir(), "trefoil", nil); err != nil {
		t.Fatal(err)
	}
	pando.CloseBranch(s.branchStoreDir(), "trefoil", nil)
	msg, err := s.spawnLead(repo, "trefoil", "build the reader", "", "")
	wt := filepath.Join(repo+"-worktrees", leadWorktreeName("trefoil"))
	if err != nil || !strings.Contains(msg, "in its own clone "+wt) {
		t.Fatalf("%q %v", msg, err)
	}
	argLines(t, out, 1)
	if pando.BranchForCwd(s.branchStoreDir(), filepath.Join(wt, "src")) != "trefoil" {
		t.Fatal("the lead's clone is not its branch's folder")
	}
	d, _ := pando.ExistingBranch(s.branchStoreDir(), "trefoil")
	if bi, _ := pando.ReadBranch(d); bi.State != pando.BranchOpen {
		t.Fatalf("a new lead did not open the branch again: %+v", bi)
	}
	for _, p := range s.tree.Panes() {
		if p.Env[pando.BranchVar] == "trefoil" && p.Cwd != wt {
			t.Fatalf("the lead runs in %s", p.Cwd)
		}
	}
}

func leadRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "trefoil")
	for _, c := range [][]string{{"init", "-q", "-b", "main", repo}, {"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if b, err := exec.Command("git", c...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", c, err, b)
		}
	}
	return repo
}

// G3/H1: names are injective; a lead gets a shared clone of the repo, the
// same clone again on the next spawn, its branch starts from a branch left
// by an earlier lead; a stray dir refuses the spawn, never the owner's dir.
func TestLeadClonesAreDistinctReusedAndNeverFallBack(t *testing.T) {
	names := map[string]string{}
	for _, b := range []string{"trefoil.ui", "trefoil-ui", "Trefoil-ui", "trefoil_ui"} {
		n := leadWorktreeName(b)
		if o, ok := names[n]; ok {
			t.Fatalf("%s and %s share %s", o, b, n)
		}
		names[n] = b
	}
	s := newEndedServer(t)
	repo := leadRepo(t)
	wt, objects, where, err := s.leadWorktree(repo, "trefoil")
	if err != nil || len(objects) != 1 || objects[0] != filepath.Join(repo, ".git", "objects") {
		t.Fatalf("%q %q %v", wt, objects, err)
	}
	if !strings.Contains(where, "in "+repo+", with: git fetch "+wt+" lead-trefoil:lead-trefoil") {
		t.Fatalf("fetch line: %s", where)
	}
	if b, _ := exec.Command("git", "-C", wt, "rev-parse", "--abbrev-ref", "HEAD").Output(); strings.TrimSpace(string(b)) != leadWorktreeName("trefoil") {
		t.Fatalf("the clone is on %q", b)
	}
	if alt, err := os.ReadFile(filepath.Join(wt, ".git", "objects", "info", "alternates")); err != nil || !strings.Contains(string(alt), filepath.Join(repo, ".git", "objects")) {
		t.Fatalf("not a shared clone: %q %v", alt, err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "worktrees")); err == nil {
		t.Fatal("the owner's repo got a linked worktree")
	}
	// J4: the fetch line makes the branch in the owner's repo, and the next
	// clone of this lead starts from it.
	exec.Command("git", "-C", wt, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "lead work").Run()
	if b, err := exec.Command("git", "-C", repo, "fetch", "-q", wt, "lead-trefoil:lead-trefoil").CombinedOutput(); err != nil {
		t.Fatalf("fetch: %v %s", err, b)
	}
	head, _ := exec.Command("git", "-C", repo, "rev-parse", "lead-trefoil").Output()
	wt2, _, _, err := s.leadWorktree(repo, "trefoil")
	if err != nil || wt2 != wt {
		t.Fatalf("again: %q %v", wt2, err)
	}
	// The owner fetched an earlier lead's branch; a new clone starts there.
	os.RemoveAll(wt)
	if _, _, _, err := s.leadWorktree(repo, "trefoil"); err != nil {
		t.Fatal(err)
	}
	if got, _ := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output(); string(got) != string(head) {
		t.Fatalf("the new clone starts at %s, want %s", got, head)
	}
	os.RemoveAll(wt)
	os.MkdirAll(wt, 0o700)
	if _, _, _, err := s.leadWorktree(repo, "trefoil"); err == nil || !strings.Contains(err.Error(), "does not start") {
		t.Fatalf("a stray dir was taken: %v", err)
	}
	rec := layout.Pane{Env: leadEnv(nil, "trefoil", objects)}
	if got, err := leadObjectsDirs(rec); err != nil || len(got) != 1 || got[0] != objects[0] {
		t.Fatalf("objects dirs: %q %v", got, err)
	}
	// K1: a store that is relative or goes through a link refuses the pane.
	if _, err := leadObjectsDirs(layout.Pane{Env: map[string]string{LeadObjectsVar: "rel/path"}}); err == nil {
		t.Fatal("a relative dir was taken")
	}
	link := filepath.Join(t.TempDir(), "objects")
	os.Symlink(objects[0], link)
	if _, err := leadObjectsDirs(layout.Pane{Env: map[string]string{LeadObjectsVar: link}}); err == nil {
		t.Fatal("a store through a link was taken")
	}
}

// J1: a project that is a linked worktree: the objects dir is its main
// repo's, named by git, and a fenced clone of it can be read.
func TestALeadOfALinkedWorktreeProjectReadsTheMainObjects(t *testing.T) {
	s := newEndedServer(t)
	repo := leadRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	if b, err := exec.Command("git", "-C", repo, "worktree", "add", "-q", "-b", "side", linked).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	_, objects, _, err := s.leadWorktree(linked, "side")
	if err != nil || len(objects) != 1 || objects[0] != filepath.Join(repo, ".git", "objects") {
		t.Fatalf("%q %v", objects, err)
	}
}

func TestSpawnLeadSupportsNonClaudeHarnessesAndOverrides(t *testing.T) {
	t.Run("default non-claude without claude in config", func(t *testing.T) {
		for _, tc := range []struct {
			harness  string
			model    string
			wantArgs []string
		}{
			{"codex", "o3", []string{"--model", "o3", "ship", "feature"}},
			{"opencode", "anthropic/sonnet", []string{"--model", "anthropic/sonnet", "--prompt", "ship", "feature"}},
			{"sprig", "fast", []string{"--model", "fast", "ship", "feature"}},
			{"agy", "gemini-2.5-pro", []string{"--model", "gemini-2.5-pro", "--prompt-interactive", "ship", "feature"}},
			{"gemini", "gemini-2.5-pro", []string{"--model", "gemini-2.5-pro", "-i", "ship", "feature"}},
			{"hermes", "gpt-5", []string{"chat", "--model", "gpt-5", "-q", "ship", "feature"}},
			{"pi", "sonnet", []string{"--model", "sonnet", "ship", "feature"}},
		} {
			t.Run(tc.harness, func(t *testing.T) {
				t.Setenv("XDG_CONFIG_HOME", t.TempDir())
				prog, out := claudeStub(t)
				if err := config.Save(config.Config{
					Default: tc.harness,
					Harness: map[string]config.Harness{
						tc.harness: {Command: prog},
					},
				}); err != nil {
					t.Fatal(err)
				}
				s := newEndedServer(t)
				proj := t.TempDir()
				msg, err := s.spawnLead(proj, "trefoil", "ship feature", tc.model, "")
				if err != nil {
					t.Fatalf("spawnLead(%s) failed: %v", tc.harness, err)
				}
				if !strings.Contains(msg, "branch trefoil") || !strings.Contains(msg, "("+tc.harness+")") {
					t.Fatalf("msg = %q", msg)
				}
				gotArgs := strings.Fields(argLines(t, out, 1)[0])
				if !slices.Equal(gotArgs, tc.wantArgs) {
					t.Fatalf("%s args = %v, want %v", tc.harness, gotArgs, tc.wantArgs)
				}
				var lead layout.Pane
				for _, p := range s.tree.Panes() {
					if p.Env[pando.BranchVar] == "trefoil" {
						lead = p
					}
				}
				if lead.Harness != tc.harness {
					t.Fatalf("pane Harness = %q, want %q", lead.Harness, tc.harness)
				}
			})
		}
	})

	t.Run("lead_harness config and explicit spawn harness override", func(t *testing.T) {
		w := newWorkServer(t)
		proj2 := filepath.Join(filepath.Dir(w.project), "clover")
		if err := os.MkdirAll(proj2, 0o700); err != nil {
			t.Fatal(err)
		}
		progLead, outLead := claudeStub(t)
		progOver, outOver := claudeStub(t)
		if err := config.Save(config.Config{
			Default:  "opencode",
			Projects: []string{w.project, proj2},
			Steward:  config.Steward{Harness: "opencode", LeadHarness: "codex"},
			Harness: map[string]config.Harness{
				"opencode": {Command: progLead},
				"codex":    {Command: progLead},
				"sprig":    {Command: progOver},
			},
		}); err != nil {
			t.Fatal(err)
		}

		// No explicit harness -> uses [steward] lead_harness (codex).
		msg, err := w.toolSpawnFull(w.fc, "trefoil", "task one", "", "", branchSpec{}, pandoSpawn{Long: true, Branch: "alpha"})
		if err != nil || !strings.Contains(msg, "(codex)") {
			t.Fatalf("lead_harness spawn = %q, %v", msg, err)
		}
		if f := strings.Fields(argLines(t, outLead, 1)[0]); !slices.Equal(f, []string{"task", "one"}) {
			t.Fatalf("lead_harness args = %v", f)
		}

		// Explicit harness override -> uses sprig on a distinct project folder.
		msg, err = w.toolSpawnFull(w.fc, "clover", "task two", "", "m1", branchSpec{}, pandoSpawn{Long: true, Branch: "beta", Harness: "sprig"})
		if err != nil || !strings.Contains(msg, "(sprig)") {
			t.Fatalf("override spawn = %q, %v", msg, err)
		}
		if f := strings.Fields(argLines(t, outOver, 1)[0]); !slices.Equal(f, []string{"--model", "m1", "task", "two"}) {
			t.Fatalf("override args = %v", f)
		}

		// harness without long_running is refused cleanly.
		if _, err := w.toolSpawnFull(w.fc, "trefoil", "short task", "", "", branchSpec{}, pandoSpawn{Harness: "sprig"}); err == nil || !strings.Contains(err.Error(), "long_running") {
			t.Fatalf("short worker with harness = %v", err)
		}
	})

	t.Run("git worktree isolation works on non-claude lead", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		prog, out := claudeStub(t)
		if err := config.Save(config.Config{
			Default: "codex",
			Harness: map[string]config.Harness{"codex": {Command: prog}},
		}); err != nil {
			t.Fatal(err)
		}
		s := newEndedServer(t)
		repo := leadRepo(t)
		msg, err := s.spawnLead(repo, "trefoil", "build reader", "", "")
		wt := filepath.Join(repo+"-worktrees", leadWorktreeName("trefoil"))
		if err != nil || !strings.Contains(msg, "in its own clone "+wt) {
			t.Fatalf("%q %v", msg, err)
		}
		argLines(t, out, 1)
		if got := pando.BranchForCwd(s.branchStoreDir(), filepath.Join(wt, "src")); got != "trefoil" {
			t.Fatalf("branch folder = %q, want trefoil", got)
		}
		var lead layout.Pane
		for _, p := range s.tree.Panes() {
			if p.Env[pando.BranchVar] == "trefoil" {
				lead = p
			}
		}
		if lead.Harness != "codex" || lead.Cwd != wt {
			t.Fatalf("lead = %+v", lead)
		}
	})
}
