package server

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/opendaisugi/coppice/internal/config"
	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/proto"
	"github.com/opendaisugi/coppice/internal/worktree"

	"daisugi-verify/pando"
)

// Round 8b: Pando branches, flat since 14 Nov 2026: one branch per
// lead, one level. A long-running agent the steward starts runs in a pane
// of its own, inside its branch's folder, with DAISUGI_PANDO_BRANCH in its
// env (and no skip marker). Its chat goes into its branch of the steward's
// store, never into the store above, and it sees its branch only. A chat
// belongs to the marker's branch, else to the branch whose folder holds its
// cwd, else to the store: there is no session map. The variable rides on
// the layout record, so a resume, a restore and a fork keep it.

// paneBranch is the branch a pane carries and whether it is a short worker
// of that branch (it carries the skip marker too).
func paneBranch(rec layout.Pane) (branch string, worker bool) {
	get := func(k string) string { return rec.Env[k] }
	return strings.TrimSpace(get(pando.BranchVar)), pando.SkipOn(get)
}

// callerBranch is the branch of the pane that sent a request, "" for none.
func (s *Server) callerBranch(ro role) (branch string, worker bool) {
	if !ro.pane || ro.paneID == "" {
		return "", false
	}
	rec, ok := s.tree.Pane(ro.paneID)
	if !ok {
		return "", false
	}
	return paneBranch(rec)
}

// branchStoreDir is the store the branches of this server live in: the
// steward's store.
func (s *Server) branchStoreDir() string { return s.stewardStoreDir() }

// leadEnv is the env of a long-running agent's pane: the env asked for
// with the branch set and no skip marker, whatever the caller passed.
func leadEnv(env map[string]string, branch string, objects []string) map[string]string {
	out := maps.Clone(env)
	if out == nil {
		out = map[string]string{}
	}
	delete(out, pando.SkipVar)
	delete(out, pando.SkipListVar)
	delete(out, LeadObjectsVar)
	out[pando.BranchVar] = branch
	if len(objects) > 0 {
		out[LeadObjectsVar] = strings.Join(objects, string(os.PathListSeparator))
	}
	return out
}

// LeadObjectsVar names, on a lead pane's record, the object store its
// clone borrows: its repo's, named by git on the owner's side, so a linked
// worktree project resolves to its common dir (review fix 4, J1). The
// fence grants it read only. coppice writes it; a caller's own value is
// always dropped, and the clone's own alternates file, which the lead can
// write, is never read.
const LeadObjectsVar = "COPPICE_LEAD_OBJECTS"

// leadObjectsDirs are the object stores a fenced lead pane reads. A store
// that is not an absolute real dir, or goes through a link, refuses the
// pane: it is never dropped in silence (K1).
func leadObjectsDirs(rec layout.Pane) ([]string, error) {
	var out []string
	for _, d := range filepath.SplitList(rec.Env[LeadObjectsVar]) {
		if d == "" {
			continue
		}
		if !filepath.IsAbs(d) {
			return nil, fmt.Errorf("the lead's object store %q is not an absolute path; the pane does not start", d)
		}
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("the lead's object store %s is not there; the pane does not start", d)
		}
		if r, err := filepath.EvalSymlinks(d); err != nil || r != filepath.Clean(d) {
			return nil, fmt.Errorf("the lead's object store %s goes through a symbolic link; the pane does not start", d)
		}
		out = append(out, filepath.Clean(d))
	}
	return out, nil
}

// paneBranchDir is the dir a fenced pane of a branch may read: its branch,
// read only. "" when the pane has no branch or
// the branch is not there.
func (s *Server) paneBranchDir(rec layout.Pane) string {
	branch, _ := paneBranch(rec)
	if branch == "" {
		return ""
	}
	d, err := pando.ExistingBranch(s.branchStoreDir(), branch)
	if err != nil {
		return ""
	}
	return d
}

// LongRunRootRefusal is what pane.create with long_running gets from an
// agent pane with no branch, or from a worker: only the steward's spawn
// starts a lead, and only a lead or its helpers start long-running helpers.
const LongRunRootRefusal = "only the steward starts a long-running agent, with spawn and long_running: true: " +
	"a lead has a branch of its own, one level, one per lead."

// agentPaneEnv is the env of a pane an agent asks for. Every pane an agent
// asks for is a worker: it carries the skip marker, and the caller's
// branch, so a worker of a lead searches that lead's branch and nothing
// above it. A long_running pane is a lead's helper: it shares the caller's
// flat branch, with no skip marker and no object store (owner, 14 Nov: leads
// spawning helpers is the point). A worker, or a caller with no branch,
// is refused.
func (s *Server) agentPaneEnv(ro role, r *proto.Request, env map[string]string, cwd string) (map[string]string, string, error) {
	parent, parentWorker := s.callerBranch(ro)
	if sub, _ := r.Str("pando_branch"); sub != "" {
		return nil, "", errors.New("pando_branch is gone: a worker always works in its caller's branch, and only the steward starts a lead")
	}
	if long, _ := r.Bool("long_running"); long {
		if parent == "" || parentWorker {
			return nil, "", errors.New(LongRunRootRefusal)
		}
		return leadEnv(env, parent, nil), cwd, nil
	}
	out := s.pandoAgentEnv(env)
	delete(out, LeadObjectsVar)
	if parent != "" {
		out[pando.BranchVar] = parent
	} else {
		delete(out, pando.BranchVar)
	}
	return out, cwd, nil
}

// leadExtraArgs builds the model and initial prompt arguments for a
// long-running lead pane according to the target harness CLI contract.
func leadExtraArgs(harness, command string, baseArgs []string, model, brief string) []string {
	kind := harnessKind(harness, command)
	var extra []string
	switch kind {
	case "hermes":
		if len(baseArgs) == 0 || baseArgs[0] != "chat" {
			extra = append(extra, "chat")
		}
		if model != "" {
			extra = append(extra, "--model", model)
		}
		return append(extra, "-q", brief)
	case "opencode":
		if model != "" {
			extra = append(extra, "--model", model)
		}
		return append(extra, "--prompt", brief)
	case "agy":
		if model != "" {
			extra = append(extra, "--model", model)
		}
		return append(extra, "--prompt-interactive", brief)
	case "gemini":
		if model != "" {
			extra = append(extra, "--model", model)
		}
		return append(extra, "-i", brief)
	default:
		if model != "" {
			extra = append(extra, "--model", model)
		}
		return append(extra, brief)
	}
}

// resolveLeadHarness chooses the configured harness for a long-running lead in
// priority order: explicit override, [steward] lead_harness, server
// StewardConfig.LeadHarness, [steward] harness, server StewardConfig.Harness,
// top-level default, then the first configured harness in [harness.*].
func (s *Server) resolveLeadHarness(override string) (string, config.Harness, error) {
	cfg, found, err := config.Load()
	if err != nil {
		return "", config.Harness{}, fmt.Errorf("cannot read %s to start a long-running agent: %w", config.Path(), err)
	}
	if !found {
		return "", config.Harness{}, fmt.Errorf("no harness configured in %s for a long-running agent. Run coppice open HARNESS once to set one.", config.Path())
	}
	chosen := strings.TrimSpace(override)
	if chosen == "" {
		chosen = strings.TrimSpace(cfg.Steward.LeadHarness)
	}
	if chosen == "" {
		chosen = strings.TrimSpace(s.cfg.Steward.LeadHarness)
	}
	if chosen == "" {
		chosen = strings.TrimSpace(cfg.Steward.Harness)
	}
	if chosen == "" {
		chosen = strings.TrimSpace(s.cfg.Steward.Harness)
	}
	if chosen == "" {
		chosen = strings.TrimSpace(cfg.Default)
	}
	if chosen == "" {
		if first, ok := cfg.FirstConfiguredHarness(); ok {
			chosen = first
		}
	}
	if chosen == "" {
		return "", config.Harness{}, fmt.Errorf("no harness configured in %s for a long-running agent. Run coppice open HARNESS once, or set [steward] lead_harness.", config.Path())
	}
	h, ok := cfg.Harness[chosen]
	if !ok || h.Command == "" {
		return "", config.Harness{}, fmt.Errorf("long-running agent harness %q is not configured in %s. Add [harness.%s] with command = %q, or pick another harness.", chosen, config.Path(), chosen, chosen)
	}
	return chosen, h, nil
}

// spawnLead starts a long-running agent for the steward on the resolved
// harness in the project with the brief as its first prompt and the branch in
// its env. A model, when the spawn names one, is formatted into the harness's
// own ExtraArgs so a resumed lead keeps it. The caller has checked model and
// harness values.
func (s *Server) spawnLead(dir, branch, brief, model, harness string) (string, error) {
	if s.isClosed() {
		return "", errors.New("the server is closing")
	}
	chosen, h, err := s.resolveLeadHarness(harness)
	if err != nil {
		return "", err
	}
	extra := leadExtraArgs(chosen, h.Command, h.Args, model, brief)
	argv := append(append([]string{h.Command}, h.Args...), extra...)
	// A lead runs in a worktree of its own, so its project session dir is
	// separate from the owner's (F1). A project that is not a git repo runs
	// the lead in the project itself, and the answer says so.
	cwd, objects, where, err := s.leadWorktree(dir, branch)
	if err != nil {
		return "", err
	}
	// The lead's folder is its branch's: every chat in it, including any
	// sub-runs started by the lead, belongs to the branch (F3). It makes the
	// branch, or opens a closed one again (H6), and it refuses a folder that
	// nests with another branch's: a chat has one branch.
	if err := pando.SetBranchFolder(s.branchStoreDir(), branch, cwd); err != nil {
		return "", fmt.Errorf("the lead for branch %s does not start: %w", branch, err)
	}
	label := cleanLabel(branch + "-lead")
	s.labelMu.Lock()
	for k := 2; s.liveLabelTaken(label); k++ {
		label = cleanLabel(fmt.Sprintf("%s-lead-%d", branch, k))
	}
	wsID, tabID, err := s.placeFor(&proto.Request{}, cwd)
	if err != nil {
		s.labelMu.Unlock()
		return "", err
	}
	rec, err := s.tree.CreatePane(wsID, tabID, layout.Pane{
		Label: label, Cwd: cwd, Argv: argv, Env: leadEnv(nil, branch, objects), Kind: layout.KindPTY,
		Harness: chosen, Cols: 120, Rows: 40, ExtraArgs: extra, StartedAt: s.clock().Unix(),
	})
	s.labelMu.Unlock()
	if err != nil {
		return "", err
	}
	if err := s.startPane(rec); err != nil {
		_ = s.tree.RemovePane(rec.ID)
		s.removeLive(rec.ID)
		s.states.Forget(rec.ID)
		s.markLayoutDirty()
		return "", err
	}
	s.markLayoutDirty()
	return fmt.Sprintf("started a long-running agent (%s) in pane %s (%s), %s. Its chat is the branch %s: recall finds it, and zoom with branch=%q reads it.",
		chosen, rec.ID, label, where, branch, branch), nil
}

// leadWorktreeName is the worktree (and git branch) name of a lead: lead-
// and the branch label, a-z and 0-9 kept, every other character written as
// a dash and its two hex digits. So webapp.ui, webapp-ui and Webapp-ui
// get three names (G3).
func leadWorktreeName(branch string) string {
	var b strings.Builder
	b.WriteString("lead-")
	for i := 0; i < len(branch); i++ {
		c := branch[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "-%02x", c)
		}
	}
	return b.String()
}

// leadWorktree is the dir a lead starts in and a phrase that says where.
// In a git repo it is the clone lead-<branch> beside the repo, made once
// and used again; a clone that cannot be made refuses the spawn, never the
// owner's dir in its place (G3). A project that is not a git repo runs the
// lead in the project, and the phrase says so.
func (s *Server) leadWorktree(dir, branch string) (cwd string, objects []string, where string, err error) {
	top, terr := worktree.Toplevel(dir)
	if terr != nil {
		return dir, nil, "in " + dir + " (not a git repo: no clone of its own, so the owner's chats in this project share its project dir)", nil
	}
	return s.leadClone(top, branch)
}

// leadClone makes (or uses again) the lead's clone of the owner's repo,
// and names the repo's object store owner-side.
func (s *Server) leadClone(repo, branch string) (cwd string, objects []string, where string, err error) {
	if !filepath.IsAbs(repo) {
		return "", nil, "", fmt.Errorf("the lead's repo %q is not an absolute path", repo)
	}
	// The repo's object store, named by git in the owner's repo: the clone
	// borrows it, and the fenced lead must read it (J1). A link refuses.
	obj, err := worktree.ObjectsDir(repo)
	if err != nil {
		return "", nil, "", fmt.Errorf("the object store of %s cannot be named, so the lead does not start: %w", repo, err)
	}
	name := leadWorktreeName(branch)
	path, err := worktree.EnsureClone(repo, name)
	if err != nil {
		return "", nil, "", fmt.Errorf("the lead's clone for branch %s cannot be made, so it does not start: %w", branch, err)
	}
	// J4: name:name makes the branch in the owner's repo; a later clone of
	// this lead starts from it. K3: the owner runs it, in the repo.
	return path, []string{obj}, "in its own clone " + path + " (the owner brings its work over, in " + repo + ", with: git fetch " + path + " " + name + ":" + name + ")", nil
}
