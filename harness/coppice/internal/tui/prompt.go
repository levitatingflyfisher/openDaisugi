package tui

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/opendaisugi/coppice/internal/tiles"
	"github.com/opendaisugi/coppice/skills"
)

// Harnesses are the harness names a slash command or palette action may open.
var Harnesses = []string{"claude", "codex", "pi", "sprig", "opencode"}

// StewardLabel is the label of the pane started as an agent helper.
const StewardLabel = "steward"

// PromotionLine is the line that promotes an agent pane with its skill page.
const PromotionLine = skills.FloorLine

// TaskPromotionLine returns the promotion line for a task-scoped helper pane.
func TaskPromotionLine(task string) string {
	return "Run: coppice skill steward. Follow it. You are the steward of task " + task +
		". Its panes' asks come to you first. Say ready."
}

// Messages for opt-in layout commands.
const (
	lockedMessage      = "Layout is locked. Run /unlock first."
	swapNeedsMessage   = "swap needs two slot numbers, as in /swap 1 2"
	layoutNeedsMessage = "layout is one, focus, or all"
)

// floorFile is the file under the data dir that keeps the layout and the lock.
const floorFile = "floor.json"

type floorState struct {
	Layout string `json:"layout"`
	Locked bool   `json:"locked"`
}

// parseLayout reads a layout name. Any other word is refused.
func parseLayout(name string) (tiles.Layout, bool) {
	switch tiles.Layout(name) {
	case tiles.All, tiles.Focus, tiles.One:
		return tiles.Layout(name), true
	}
	return "", false
}

// readFloorState reads the layout and lock from floor.json under dataDir.
// The default layout is tiles.One (1 conversation = 1 full viewport).
// Splits are strictly opt-in via the ctrl-k palette or /split.
func readFloorState(dataDir string) (tiles.Layout, bool) {
	if dataDir == "" {
		return tiles.One, false
	}
	b, err := os.ReadFile(filepath.Join(dataDir, floorFile))
	if err != nil {
		return tiles.One, false
	}
	var st floorState
	if err := json.Unmarshal(b, &st); err != nil {
		return tiles.One, false
	}
	layout, ok := parseLayout(st.Layout)
	if !ok {
		layout = tiles.One
	}
	return layout, st.Locked
}

// writeFloorState atomically persists layout and lock to floor.json.
func writeFloorState(dataDir string, layout tiles.Layout, locked bool) error {
	if dataDir == "" {
		return nil
	}
	b, err := json.Marshal(floorState{Layout: string(layout), Locked: locked})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, floorFile+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, filepath.Join(dataDir, floorFile)); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// tilesMessage turns a refusal from the tiles model into a status line.
func tilesMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, tiles.ErrLocked) {
		return lockedMessage
	}
	return err.Error()
}

// ParseSlashCommand parses an explicit /command line from the composer.
// Bare words (without a leading '/') are ALWAYS conversation text, never
// ambiguously parsed as plumbing commands.
func ParseSlashCommand(line string) (cmd string, args []string, ok bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "/") {
		return "", nil, false
	}
	fields := strings.Fields(s[1:])
	if len(fields) == 0 {
		return "", nil, false
	}
	return strings.ToLower(fields[0]), fields[1:], true
}
