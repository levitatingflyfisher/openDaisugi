package server

import (
	"fmt"
	"sort"
	"strings"

	"github.com/opendaisugi/coppice/internal/layout"
)

// confinement is how one pane starts: under the fence or not, in the
// sandbox or not, and the rule that decided each. It is made once per
// start (confinementOf); the start itself, the start's log line and the
// pane's pane.list row all read the same value, so they cannot disagree
// (O43).
type confinement struct {
	Fence       bool
	FenceRule   string
	Sandbox     bool
	SandboxRule string
}

// onOff is the word for a yes or no.
func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// logLine is the one line a pane start logs.
func (c confinement) logLine(id string) string {
	return fmt.Sprintf("coppice: pane %s starts: fence %s (%s), sandbox %s (%s)",
		id, onOff(c.Fence), c.FenceRule, onOff(c.Sandbox), c.SandboxRule)
}

// row puts the decision on a pane.list row.
func (c confinement) row(row map[string]any) {
	row["fence"], row["fence_rule"] = onOff(c.Fence), c.FenceRule
	row["sandbox"], row["sandbox_rule"] = onOff(c.Sandbox), c.SandboxRule
}

// kernelCannotFence names this kernel's Landlock for a rule or a notice.
func kernelCannotFence(abi int) string {
	if abi <= 0 {
		return "this kernel has no Landlock and the fence needs ABI 9"
	}
	return fmt.Sprintf("this kernel has Landlock ABI %d and the fence needs %d", abi, fenceMinABI)
}

// fenceDecision says whether rec's harness starts under `daisugi fence`,
// and the rule that decided it: the pane's own word first ("on", or an
// "off" the operator set by name), then a shell pane stays bare, then the
// config's "on" or "off", then under "auto" the warden and the kernel.
// An "off" without the operator's mark is not the pane's word: a record
// can make a pane stricter than the config, never looser (O43).
func (s *Server) fenceDecision(rec layout.Pane) (bool, string) {
	switch {
	case rec.Fence == "on":
		return true, "the pane's own fence = on"
	case rec.Fence == "off" && rec.FenceByOperator:
		return false, "the operator set this pane's fence off"
	}
	if rec.Harness == "" || rec.Harness == "shell" {
		return false, "a shell pane is the operator's own"
	}
	on, rule := s.configFence()
	if rec.Fence == "off" {
		rule += ` (the record's "off" was not set by the operator)`
	}
	return on, rule
}

// configFence is what the config gives an agent pane with no word of its
// own, and why.
func (s *Server) configFence() (bool, string) {
	switch s.cfg.Fence {
	case "off":
		return false, `config fence = "off"`
	case "on":
		return true, `config fence = "on"`
	}
	if !s.wardenOn() {
		return false, `fence = "auto" and the warden is off`
	}
	if abi := landlockABI(); abi < fenceMinABI {
		return false, `fence = "auto", but ` + kernelCannotFence(abi)
	}
	return true, `fence = "auto" and the warden is on`
}

// sandboxDecision says whether a command starts in the sandbox, and why.
// Only a fenced command can have one, and the steward never does. Under
// "on" a sandbox that cannot start is an error, so the pane does not
// start; under "auto" the command runs fenced only.
func (s *Server) sandboxDecision(fenced, steward bool) (bool, string, error) {
	switch {
	case !fenced:
		return false, "only a fenced pane is sandboxed", nil
	case steward:
		return false, "the steward is never sandboxed", nil
	case s.sandboxMode() == "off":
		return false, `config sandbox = "off"`, nil
	}
	ok, why := s.sandboxReady()
	if ok {
		return true, "probe ok", nil
	}
	if s.sandboxMode() == "on" {
		return false, "probe failed: " + why, fmt.Errorf("this pane starts in a sandbox (sandbox = \"on\"), and none can start here: %s. "+
			"Install bubblewrap, or set sandbox = \"auto\" in coppice.toml.", why)
	}
	return false, "probe failed: " + why, nil
}

// confinementOf is the whole decision for one start of rec.
func (s *Server) confinementOf(rec layout.Pane) (confinement, error) {
	var c confinement
	c.Fence, c.FenceRule = s.fenceDecision(rec)
	var err error
	c.Sandbox, c.SandboxRule, err = s.sandboxDecision(c.Fence, isStewardLabel(rec.Label))
	return c, err
}

// resumeFence is the fence word and mark a resumed pane keeps: "on" when
// the caller may be fenced or the record says on, the operator's own
// "off" with its mark, and nothing otherwise, so the config decides.
func resumeFence(rec layout.Pane, callerFenced bool) (string, bool) {
	switch {
	case callerFenced, rec.Fence == "on":
		return "on", false
	case rec.Fence == "off" && rec.FenceByOperator:
		return "off", true
	}
	return "", false
}

// forkFence is the fence word of a pane a fork starts. A fork is a new
// pane: it keeps an "on", and never the operator's "off".
func forkFence(rec layout.Pane, callerFenced bool) string {
	if callerFenced || rec.Fence == "on" {
		return "on"
	}
	return ""
}

// unfencedPanesLine names each live agent pane that runs with no fence,
// with the rule its start gave: the operator turned its fence off, or it
// started while the config would not fence. "" when there are none.
func (s *Server) unfencedPanesLine() string {
	s.liveMu.RLock()
	rules := map[string]string{}
	for id, lp := range s.live {
		h := lp.Info.Harness
		if h != "" && h != "shell" && !lp.fenced {
			rules[id] = lp.confine.FenceRule
		}
	}
	s.liveMu.RUnlock()
	ids := make([]string, 0, len(rules))
	for id := range rules {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	switch len(ids) {
	case 0:
		return ""
	case 1:
		return "Files are not confined in pane " + ids[0] + ": " + rules[ids[0]] + "."
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = id + " (" + rules[id] + ")"
	}
	return "Files are not confined in panes " + strings.Join(parts, ", ") + "."
}
