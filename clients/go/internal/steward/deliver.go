package steward

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Outbox delivers a reply: first into outbox/<to>/<event>-<n>.md, then
// through coppice, to a lead's pane or to the owner's floor (S26).
type Outbox struct {
	// Dir is the outbox folder.
	Dir string
	// Coppice is the coppice binary; "" keeps every reply in the outbox.
	Coppice string
	// Panes maps a lead to its pane label or id; a lead not named is its
	// own label.
	Panes map[string]string
	// Environ is coppice's environment; nil is this process's.
	Environ []string
	// Run runs a command; nil runs it with a 30 s limit.
	Run func(name string, args ...string) error
}

// Owner is the reply name of the owner.
const Owner = "owner"

func (o *Outbox) runCommand(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = o.Environ
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, clipBytes(flat(string(out)), 300))
	}
	return nil
}

// OutboxPath is where reply n of an event to `to` is kept.
func (o *Outbox) OutboxPath(eventID int64, n int, to string) string {
	return filepath.Join(o.Dir, to, fmt.Sprintf("%d-%d.md", eventID, n))
}

// plainName is the only form an addressee may take: it becomes a folder
// name in the outbox, so no separator, no space and never "." or "..".
var plainName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Deliver writes the reply to the outbox, then asks coppice to deliver
// it. It never fails; how says what happened. An addressee that is not a
// plain name is refused and nothing is written.
func (o *Outbox) Deliver(eventID int64, n int, to, text string) string {
	if !plainName.MatchString(to) || to == "." || to == ".." {
		return fmt.Sprintf("refused: %q is not a plain name ([A-Za-z0-9._-], not . or ..); nothing was written", to)
	}
	path := o.OutboxPath(eventID, n, to)
	kept := ""
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		kept = "; the outbox write failed: " + err.Error()
	} else if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
		kept = "; the outbox write failed: " + err.Error()
	}
	if o.Coppice == "" {
		return "outbox only" + kept
	}
	run := o.Run
	if run == nil {
		run = o.runCommand
	}
	var how string
	var err error
	if to == Owner {
		line := clipBytes(flat(firstLine(text)), 140)
		how = "floor note"
		err = run(o.Coppice, "floor", "note", fmt.Sprintf("steward: %s (outbox %s)", line, filepath.Join(to, filepath.Base(path))))
	} else {
		pane := o.Panes[to]
		if pane == "" {
			pane = to
		}
		how = "pane " + pane
		err = run(o.Coppice, "pane", "send-text", pane, fmt.Sprintf("From the steward (event %d): %s", eventID, text))
	}
	if err != nil {
		return "outbox only: " + clipBytes(err.Error(), 400) + kept
	}
	return how + kept
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
