package supervise

import (
	"os"
	"regexp"
	"strings"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/pandoskip"
	"daisugi-verify/pando"
)

// A tree of agents is a tree of conversations. A sprig child that tree
// run starts keeps its chat in the memory of whoever started it: in the
// parent's store, under a branch of its own when the parent is at the
// store's root, or in the parent's branch when the parent has one
// (branches are one level deep). It sees its branch's view and its
// parent's. A child on a profile that names a pando store (a coworker's)
// keeps its chat at the root of that store and never in the parent's.
// Every other child is a worker, as before: no view, nothing logged.

// PandoChild is what the memory of one child is.
type PandoChild struct {
	Store string // the store it logs into; "" for a worker
	// Made is the branch tree run made for it, closed when it ends; ""
	// when it logs into a branch that was there or at a store's root.
	Made string
}

var labelBad = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// ChildBranch is the branch label of a child of a run at the root:
// "sprig." and its session, with every character a label cannot hold as
// a dash, at most 64 characters.
func ChildBranch(session string) string {
	l := "sprig." + labelBad.ReplaceAllString(session, "-")
	if len(l) > 64 {
		l = l[:64]
	}
	return l
}

// PandoChildEnv is the environment of a sprig child for the memory. memory
// is false for a child that is daisugi's own work (an agentic step) and for
// a child under the fence, which shuts the memory's dir: those are workers.
func PandoChildEnv(environ []string, profile *agentprof.Profile, session string, memory bool) ([]string, PandoChild) {
	if environ == nil {
		environ = os.Environ()
	}
	worker := func() ([]string, PandoChild) {
		env := pandoskip.WithBranch(environ, "")
		env = withoutVar(withoutVar(env, pando.StoreVar), pando.ParentVar)
		return pandoskip.Environ(env), PandoChild{}
	}
	if !memory || pandoskip.On(pandoskip.Lookup(environ, pandoskip.Var)) {
		return worker()
	}
	if profile != nil && profile.PandoStore != nil && agentprof.ValidPandoStore(*profile.PandoStore) {
		// A coworker's run: its own store, at the root, never a branch of
		// the store above it.
		env := pandoskip.WithBranch(environ, "")
		env = withoutVar(env, pando.ParentVar)
		return withVar(env, pando.StoreVar, *profile.PandoStore), PandoChild{Store: *profile.PandoStore}
	}
	store := strings.TrimSpace(pandoskip.Lookup(environ, pando.StoreVar))
	if store == "" || !pando.ValidStore(store) || store == "all" {
		return worker()
	}
	parent := strings.TrimSpace(pandoskip.Lookup(environ, pando.ParentVar))
	if parent == "" {
		parent = strings.TrimSpace(pandoskip.Lookup(environ, pando.BranchVar))
	}
	if parent == "" {
		parent = pando.ParentStore
	}
	branch, made := parent, ""
	if parent == pando.ParentStore {
		branch = ChildBranch(session)
		made = branch
	} else if _, err := pando.ParseBranch(parent); err != nil {
		return worker()
	}
	env := pandoskip.WithBranch(environ, branch)
	env = withVar(env, pando.ParentVar, parent)
	return withVar(env, pando.StoreVar, store), PandoChild{Store: store, Made: made}
}

// closeChildBranch closes the branch tree run made for a child once the
// child has ended: its chat stays and recall still finds it, and the
// view above no longer lists it. A branch the child never wrote is left.
func closeChildBranch(environ []string, c PandoChild) {
	if c.Made == "" {
		return
	}
	if environ == nil {
		environ = os.Environ()
	}
	get := func(k string) string { return pandoskip.Lookup(environ, k) }
	dir, err := pando.StoreDir(pando.DataHome(get, get("HOME")), c.Store)
	if err != nil {
		return
	}
	if _, err := pando.ExistingBranch(dir, c.Made); err != nil {
		return
	}
	_ = pando.CloseBranch(dir, c.Made, nil)
}

// withoutVar is environ without name.
func withoutVar(environ []string, name string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}
