package steward

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"daisugi-verify/pando"
)

// PandoMemory is the Pando R2 store at Dir as the steward's memory: its
// view and recall read the store and every branch below it; Add logs the
// summary line (pando.Add). When Branch is set, Dir is the root store dir
// and every read and write targets the branch <Dir>/branches/<Branch>
// without touching the root store.
type PandoMemory struct {
	Dir string
	// Branch, when set, scopes reads and writes to the named Pando branch
	// inside Dir.
	Branch string
	// Before, when set, bounds the view and recall to what was logged
	// before it (pando.Scope.AsOf). The live runner leaves it zero.
	Before time.Time
}

// OpenPandoMemory resolves the Pando R2 store (and optional branch) under
// dataHome. When branch is non-empty it validates the branch name and checks
// the branch path via pando.BranchDir.
func OpenPandoMemory(dataHome, store, branch string) (PandoMemory, error) {
	dir, err := pando.StoreDir(dataHome, store)
	if err != nil {
		return PandoMemory{}, err
	}
	if branch != "" {
		if !ValidPandoBranch(branch) {
			return PandoMemory{}, fmt.Errorf("pando_branch %q is not a valid branch name", branch)
		}
		if _, err := pando.BranchDir(dir, branch); err != nil {
			return PandoMemory{}, err
		}
	}
	return PandoMemory{Dir: dir, Branch: branch}, nil
}

func (m PandoMemory) scope() (pando.Scope, error) {
	if m.Branch == "" {
		return pando.Scope{Store: m.Dir, Dir: m.Dir, AsOf: m.Before}, nil
	}
	dir, err := pando.BranchDir(m.Dir, m.Branch)
	if err != nil {
		return pando.Scope{}, err
	}
	return pando.Scope{Store: m.Dir, Dir: dir, Branch: m.Branch, AsOf: m.Before}, nil
}

// View is the store's view, as the view tool gives it.
func (m PandoMemory) View() (string, error) {
	sc, err := m.scope()
	if err != nil {
		return "", err
	}
	return pando.ToolViewScope(sc, nil)
}

// Recall is the recall tool's answer for query, k hits.
func (m PandoMemory) Recall(query string, k int) (string, error) {
	sc, err := m.scope()
	if err != nil {
		return "", err
	}
	return pando.ToolRecallScope(sc, map[string]any{"query": query, "k": float64(k)})
}

// Has is whether id is written anywhere in the record, found through
// Pando's own recall and zoom (the read-only tools): each hit's line is
// checked, then the node is opened, so an id past a line's clip is found.
func (m PandoMemory) Has(id string) bool {
	sc, err := m.scope()
	if err != nil {
		return false
	}
	out, err := m.Recall(id, pando.RecallMax)
	if err != nil {
		return false
	}
	for _, l := range strings.Split(out, "\n") {
		f := strings.SplitN(l, "\t", 4)
		if len(f) < 4 {
			continue
		}
		if strings.Contains(f[3], id) {
			return true
		}
		name, branch := f[0], ""
		if i := strings.LastIndex(name, ":"); i >= 0 {
			branch, name = name[:i], name[i+1:]
		}
		first, count, ok := strings.Cut(name, "+")
		a, err1 := strconv.ParseInt(first, 10, 64)
		n, err2 := strconv.ParseInt(count, 10, 64)
		if !ok || err1 != nil || err2 != nil {
			continue
		}
		// A long node comes in pages of pando.ZoomPageBytes; four cover any
		// message the record holds.
		for page := int64(0); page < 4; page++ {
			args := map[string]any{"id": float64(a), "n": float64(n),
				"offset": float64(page * pando.ZoomPageBytes), "size": float64(pando.ZoomPageBytes)}
			if branch != "" {
				args["branch"] = branch
			}
			text, err := pando.ToolZoomScope(sc, args)
			if err != nil || text == "" {
				break
			}
			if strings.Contains(text, id) {
				return true
			}
			if len(text) < pando.ZoomPageBytes {
				break
			}
		}
	}
	return false
}

// AsOf is the memory as it could be read at t: the view and recall of
// what was logged before t.
func (m PandoMemory) AsOf(t time.Time) Memory {
	m.Before = t
	return m
}

// Add logs the summary line once per act.
func (m PandoMemory) Add(act, line string) error {
	dir := m.Dir
	if m.Branch != "" {
		var err error
		dir, err = pando.EnsureBranch(m.Dir, m.Branch, nil)
		if err != nil {
			return err
		}
	}
	return pando.Add(context.Background(), dir, act, line)
}

// Bounded is a memory that can be cut off at a time. The shadow run needs
// one: each draft reads the memory as it was at its message's time, never
// the old steward's answer logged after it.
type Bounded interface {
	Memory
	AsOf(t time.Time) Memory
}

// readOnly is a memory that reads and never writes: shadow runs (L13).
type readOnly struct{ Memory }

func (readOnly) Add(string, string) error { return nil }
