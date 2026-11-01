package server

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/pane"
)

// MemoryConfig is the [memory] table as the server uses it. The zero
// value starts every pane bare, in the server's own cgroup, as before.
type MemoryConfig struct {
	// Scopes says each pane starts in a systemd scope of its own.
	Scopes bool
	// RunBin is the systemd-run to use. Empty means /usr/bin/systemd-run.
	RunBin string
	// Slice is the slice the scopes go in. Empty means systemd's default.
	Slice string
	// Pane is the caps of a pane with no entry of its own.
	Pane pane.Caps
	// Label is the caps of a pane by its label. A cap an entry leaves
	// empty keeps the default.
	Label map[string]pane.Caps
	// WarnPressure and ShedPressure are per cent of memory pressure. Zero
	// turns the early warning, or the shedding, off.
	WarnPressure, ShedPressure int
	// ShedOrder is the labels of the panes in the order they are shed.
	ShedOrder []string
	// ShedBelowMB is the MemAvailable under which the floor may shed. Over
	// it, pressure is a few tasks waiting on swap, not a shortage, and
	// nothing is shed. Zero means memory always counts as short.
	ShedBelowMB int
}

// capsFor is the caps of one pane: the default, with each cap its label's
// entry names laid over it.
func (m MemoryConfig) capsFor(label string) pane.Caps {
	c := m.Pane
	l, ok := m.Label[label]
	if !ok {
		return c
	}
	if l.High != "" {
		c.High = l.High
	}
	if l.Max != "" {
		c.Max = l.Max
	}
	if l.SwapMax != "" {
		c.SwapMax = l.SwapMax
	}
	return c
}

// scopeTag keeps the scopes of two servers on one machine apart: a trial
// server on a scratch socket must never collide with the live floor's.
func (s *Server) scopeTag() string {
	sum := sha256.Sum256([]byte(s.cfg.SocketPath))
	return hex.EncodeToString(sum[:3])
}

// scopeWrap is the prefix that starts rec in a scope of its own, and the
// scope's name. Both are empty when scopes are off. On 10 November 2026
// oomd killed the server's unit and all 919 processes in it, because every
// pane shared that one cgroup; with a scope each, a kill takes one pane.
func (s *Server) scopeWrap(rec layout.Pane) ([]string, string) {
	m := s.cfg.Memory
	if !m.Scopes {
		return nil, ""
	}
	bin := m.RunBin
	if bin == "" {
		bin = systemdRunPath // by path, never through PATH (O39 class)
	}
	unit := pane.ScopeUnit(s.scopeTag(), rec.ID, time.Now().UnixNano())
	return pane.ScopeWrap(bin, unit, m.Slice, m.capsFor(cleanLabel(rec.Label))), unit
}

// joinWrap puts the scope prefix outside the fence prefix: systemd-run
// must reach the user manager, and the fence closes that road.
func joinWrap(scope, fence []string) []string {
	if len(scope) == 0 {
		return fence
	}
	return append(append([]string(nil), scope...), fence...)
}

// memoryStatus is the memory guard's part of server.status: what is
// turned on, and what it holds now. A floor whose panes start bare says
// so here, so nobody takes the guard for granted.
func (s *Server) memoryStatus() map[string]any {
	m := s.cfg.Memory
	held := []string{}
	for _, p := range s.tree.Panes() {
		if p.Closed && p.Held {
			held = append(held, cleanLabel(s.labelOf(p.ID)))
		}
	}
	s.promptMu.Lock()
	kept := 0
	for _, q := range s.prompts {
		kept += len(q.items)
	}
	for _, items := range s.parked {
		kept += len(items)
	}
	s.promptMu.Unlock()
	s.timerMu.Lock()
	timers := len(s.timers)
	s.timerMu.Unlock()
	return map[string]any{
		"pane_scopes":   m.Scopes,
		"slice":         m.Slice,
		"pane_high":     m.Pane.High,
		"pane_max":      m.Pane.Max,
		"pane_swap_max": m.Pane.SwapMax,
		"recover_auto":  s.cfg.Recover.Auto,
		"recovery":      s.recoveryStatus(),
		"warn_pressure": m.WarnPressure,
		"shed_pressure": m.ShedPressure,
		"pressure_held": s.MemoryHeld(),
		"held_panes":    held,
		"kept_prompts":  kept,
		"timers":        timers,
	}
}

// scopePrefix is how the unit name of every pane scope of this server
// starts. Another server on the machine has another tag.
func (s *Server) scopePrefix() string { return "coppice-pane-" + s.scopeTag() + "-" }

// sweepScopes ends every pane scope of this server that is not the scope
// of a live pane, and returns how many it ended.
//
// A pane in its own scope is no longer in the server's cgroup, so systemd
// does not end it with the server. In the first proof run (10 November
// 2026) a server was killed and three panes ran on in their scopes with
// nobody holding them; a restart would then have started each session a
// second time beside them. So the server ends what it finds: at start,
// when none of its panes can be live yet, and again when it closes.
func (s *Server) sweepScopes() int {
	if !s.cfg.Memory.Scopes {
		return 0
	}
	keep := map[string]bool{}
	s.liveMu.RLock()
	for _, lp := range s.live {
		if lp.scope != "" && lp.PTY != nil && !lp.ptyGone() {
			keep[lp.scope] = true
		}
	}
	s.liveMu.RUnlock()
	w := s.memWorldOr()
	n := 0
	for unit, cg := range w.PaneScopes(s.scopePrefix()) {
		if keep[unit] {
			continue
		}
		if err := w.Kill(cg); err == nil {
			n++
		}
	}
	return n
}

// endScope ends whatever is left in one pane's scope. The pane's own
// process group is ended by its pty; this takes the rest, such as a child
// that left the group.
func (s *Server) endScope(unit string) {
	if unit == "" || !s.cfg.Memory.Scopes {
		return
	}
	w := s.memWorldOr()
	if cg, ok := w.PaneScopes(unit)[unit]; ok {
		_ = w.Kill(cg)
	}
}
