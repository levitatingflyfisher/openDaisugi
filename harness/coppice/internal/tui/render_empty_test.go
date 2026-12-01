package tui

import (
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/tiles"
)

func TestAnEmptyViewportTeachesHowToStart(t *testing.T) {
	for _, name := range []string{"claude", "codex", "opencode", "pi"} {
		m := &Model{Default: name, Tiles: tiles.New(tiles.One, 1)}
		joined := stripSGR(strings.Join(Render(m, 120, 12), "\n"))
		want := "Press ^N to start " + name
		if !strings.Contains(joined, want) {
			t.Fatalf("%s: empty viewport missing %q:\n%s", name, want, joined)
		}
		if strings.Contains(joined, "Select a row") {
			t.Fatalf("%s: empty viewport must not say 'Select a row'", name)
		}
	}
}
