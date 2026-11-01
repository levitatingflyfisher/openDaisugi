package cli

import (
	"io"

	"daisugi-verify/internal/warden"
	"daisugi-verify/internal/wardenroot"
)

// hookEvents are the --event values `hook record` takes.
var hookEvents = map[string]bool{
	"pre_tool_use": true, "stop": true, "notification": true, "subagent_start": true, "subagent_stop": true,
}

// hookRecord is `daisugi hook record`: read a hook payload from stdin,
// record it, and print the host's continue contract. It never blocks the
// host: past the options, nothing it reads or cannot write changes the
// contract or the exit code.
func (e *Env) hookRecord(args []string) error {
	const cmd = "hook record"
	opts := []opt{
		{names: []string{"--captures-root"}, value: true, metavar: "PATH"},
		{names: []string{"--format"}, value: true, metavar: "TEXT",
			help: "Host runtime stdout contract: claude | codex | hermes | openclaw."},
		{names: []string{"--event"}, value: true, metavar: "TEXT",
			help: "Which host hook this is wired to: pre_tool_use (default, records the tool call) | stop " +
				"(session went idle) | notification (a permission prompt or an idle-prompt notification) | " +
				"subagent_start | subagent_stop, which report a subagent row under the pane in coppice."},
	}
	p, err := parseArgs(args, opts, 0)
	if err != nil {
		return e.usage(cmd, err)
	}
	if p.help {
		return e.cmdHelp(cmd, "", "Read a hook payload from stdin, record it, return the host's continue contract.", opts)
	}
	root := p.str("--captures-root", wardenroot.Join(e.dataHome(), "captures"))
	format := p.str("--format", "claude")
	event := p.str("--event", "pre_tool_use")
	if !hookEvents[event] {
		e.errf("Error: --event must be one of pre_tool_use, stop, notification, subagent_start, subagent_stop.\n")
		return exit(1)
	}
	raw, err := io.ReadAll(e.in)
	if err != nil {
		raw = nil
	}
	// The nightly timer tends; recording starts no process.
	e.out("%s\n", warden.HookRecord(raw, root, format, event, e.env))
	return nil
}
