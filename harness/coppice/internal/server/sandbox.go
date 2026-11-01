package server

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// sandboxProbeTimeout bounds the probe: a probe that hangs is a sandbox
// that cannot start, never a pane start that waits.
const sandboxProbeTimeout = 10 * time.Second

// The pane sandbox (the plan of 14 Nov 2026): a fenced pane also runs in a
// bubblewrap sandbox, asked for with `daisugi fence --sandbox`. Only the
// paths the fence grants exist inside, with the pane's own /proc, /dev,
// /tmp and process ids. The sandbox is part of the fence command, so only a
// fenced pane can have one. The steward session is never sandboxed (board
// ruling); its workers are its helpers and follow the setting.

// sandboxProbe asks `daisugi fence --sandbox-probe` whether a sandbox can
// start here: ok, or why not. A test swaps it.
var sandboxProbe = func(bin string) (bool, string) { return sandboxProbeWithin(bin, sandboxProbeTimeout) }

// sandboxProbeWithin is the probe with a time limit.
func sandboxProbeWithin(bin string, limit time.Duration) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "fence", "--sandbox-probe").Output()
	if ctx.Err() != nil {
		return false, "the probe did not answer in " + limit.String()
	}
	text := strings.TrimSpace(string(out))
	if err == nil && text == "sandbox: ok" {
		return true, ""
	}
	if why := strings.TrimPrefix(text, "sandbox: unavailable: "); why != "" && why != text {
		return false, why
	}
	if err != nil {
		return false, "the probe failed (" + err.Error() + ")"
	}
	return false, "the probe gave no answer"
}

// sandboxMode is the setting, with empty read as "auto".
func (s *Server) sandboxMode() string {
	switch s.cfg.Sandbox {
	case "on", "off":
		return s.cfg.Sandbox
	}
	return "auto"
}

// sandboxReady runs the probe once per server and keeps its answer.
func (s *Server) sandboxReady() (bool, string) {
	s.sandboxOnce.Do(func() {
		bin, err := daisugiPath()
		if err != nil {
			s.sandboxWhy = "daisugi cannot run: " + err.Error()
			return
		}
		s.sandboxOK, s.sandboxWhy = sandboxProbe(bin)
	})
	return s.sandboxOK, s.sandboxWhy
}

// sandboxFlag is what goes after `daisugi fence` for a fenced command:
// --sandbox, or nothing, by sandboxDecision. Under "on" a sandbox that
// cannot start is an error, so the command does not start.
func (s *Server) sandboxFlag(steward bool) ([]string, error) {
	on, _, err := s.sandboxDecision(true, steward)
	if err != nil || !on {
		return nil, err
	}
	return []string{"--sandbox"}, nil
}

// SandboxNotice is the one line the floor shows while the sandbox the
// config asks for cannot start, warden on or off (O43), and "" otherwise.
func (s *Server) SandboxNotice() string {
	if s.sandboxMode() == "off" {
		return ""
	}
	ok, why := s.sandboxReady()
	if ok {
		return ""
	}
	if s.sandboxMode() == "on" {
		return "No sandbox can start here (" + why + "), so fenced panes will not start. Install bubblewrap, or set sandbox = \"auto\"."
	}
	return "Panes are not sandboxed: " + why + ". A fenced pane runs under the fence only."
}
