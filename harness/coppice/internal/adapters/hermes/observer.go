package hermes

import (
	"github.com/opendaisugi/coppice/internal/adapters"
)

// observerLimit caps how many recent rows Observe inspects when summarizing a
// Hermes session's status.
const observerLimit = 200

type observer struct{}

// NewObserver returns the read-only Hermes status observer. It inspects Hermes's
// state.db strictly in SQLite read-only mode without spawning or owning the
// Hermes daemon.
func NewObserver() adapters.Observer { return observer{} }

func init() { adapters.RegisterObserver(NewObserver()) }

func (observer) Name() string   { return "hermes" }
func (observer) ReadOnly() bool { return true }

// Observe reads Hermes's SQLite state.db in read-only mode for the profile and
// workspace implied by argv/env and returns a status snapshot without writing
// any file or owning Hermes's process lifecycle.
func (observer) Observe(argv []string, env map[string]string, userHome, workspace string) (adapters.StatusSnapshot, error) {
	home := Home(argv, env, userHome)
	snap := adapters.StatusSnapshot{
		Observer: "hermes",
		Home:     home,
	}
	if home == "" {
		return snap, nil
	}
	path := StatePath(home)
	snap.StatePath = path

	ws := WorkspaceKey(workspace)
	sessionID, err := Pick(path, SessionName(argv), ws)
	if err != nil {
		return snap, err
	}
	if sessionID == "" {
		return snap, nil
	}
	snap.SessionID = Tip(path, sessionID)
	snap.Available = true

	rows, _, err := Messages(path, snap.SessionID, observerLimit)
	if err != nil {
		return snap, err
	}
	snap.MessageCount = len(rows)
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		snap.LastRole = last.Role
		snap.LastAt = last.At
	}
	return snap, nil
}
