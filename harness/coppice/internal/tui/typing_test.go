package tui

import (
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/textwidth"
	"github.com/opendaisugi/coppice/internal/tiles"
)

func TestRawTerminalFooterBadgeAndReturnOnCtrlCloseBracket(t *testing.T) {
	m := tiledModel()
	m.SelectConversation("b")
	f := testFloor(m, 140)

	// Default footer is Conversation Focus.
	lines := Render(m, 140, 24)
	if !strings.Contains(stripSGR(lines[len(lines)-1]), "^T raw terminal") {
		t.Fatalf("default footer missing ^T raw terminal: %q", stripSGR(lines[len(lines)-1]))
	}

	// ctrl-t enters opt-in Raw Terminal mode with inverted amber footer badge.
	if _, err := f.handle(key{kind: keyByte, b: 0x14}); err != nil {
		t.Fatal(err)
	}
	if !m.RawPTY || m.Typing != "b" {
		t.Fatalf("RawPTY=%v Typing=%q, want true/b", m.RawPTY, m.Typing)
	}
	rawLines := Render(m, 140, 24)
	foot := rawLines[len(rawLines)-1]
	if !strings.Contains(foot, sgrAmberBadge) || !strings.Contains(stripSGR(foot), "RAW TERMINAL   ctrl-] return to coppice") {
		t.Fatalf("raw terminal footer badge = %q", foot)
	}
	for _, l := range rawLines {
		if w := textwidth.Width(stripSGR(l)); w != 140 {
			t.Fatalf("line width = %d, want 140", w)
		}
	}

	// ctrl-] (0x1d) returns to Conversation Focus.
	if err := f.typedAction(attach.ActDetach, nil); err != nil {
		t.Fatal(err)
	}
	if m.RawPTY || m.Typing != "" {
		t.Fatalf("expected return to Conversation Focus, got RawPTY=%v Typing=%q", m.RawPTY, m.Typing)
	}
}

func TestRenderRecordsInnerViewportSizeAtAllWidths(t *testing.T) {
	m := tiledModel()
	m.Tiles = tiles.New(tiles.One, 1)
	m.SelectConversation("a")
	Render(m, 140, 30)
	if sz, ok := m.TileSizes["a"]; !ok || sz.Cols <= 0 || sz.Rows <= 0 {
		t.Fatalf("TileSizes at 140 cols = %+v", m.TileSizes)
	}
	// At 80 cols (sidebar hidden), 1 conversation = 1 full viewport of 80 cols.
	Render(m, 80, 30)
	if sz, ok := m.TileSizes["a"]; !ok || sz.Cols != 80 || sz.Rows <= 0 {
		t.Fatalf("TileSizes at 80 cols = %+v, want Cols=80", m.TileSizes)
	}
}
