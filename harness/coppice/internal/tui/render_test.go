package tui

import (
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/textwidth"
	"github.com/opendaisugi/coppice/internal/tiles"
)

func TestRenderFitsTheScreenAndEndsWithOneLineFooter(t *testing.T) {
	m := &Model{
		Tiles:   tiles.New(tiles.One, 1),
		Rows:    []Row{{ID: "a", Label: "gear-refactor", Harness: "claude", State: "blocked", Line: "bash: git push --force"}},
		NeedYou: 1,
	}
	m.SelectConversation("a")
	lines := Render(m, 80, 12)
	if len(lines) != 12 {
		t.Fatalf("%d lines", len(lines))
	}
	if !strings.Contains(lines[0], "1 needs you") {
		t.Fatalf("bar: %q", lines[0])
	}
	if !strings.Contains(stripSGR(lines[11]), "^Q detach") {
		t.Fatalf("1-line footer not last: %q", lines[11])
	}
	for _, l := range lines {
		if w := textwidth.Width(stripSGR(l)); w != 80 {
			t.Fatalf("line is %d cells, want 80: %q", w, l)
		}
	}
}

func TestEveryLineIsExactlyColsWide(t *testing.T) {
	m := &Model{
		Tiles: tiles.New(tiles.One, 1),
		Rows: []Row{
			{ID: "a", Label: "gear-refactor", Harness: "claude", State: "blocked", Line: "wants git push --force"},
			{ID: "b", Label: "docs", Harness: "pi", State: "working", Line: "editing README"},
			{ID: "c", Label: "tests", Harness: "codex", State: "done"},
			{ID: "d", State: "idle"},
		},
		NeedYou: 1, Message: "hello",
	}
	m.SelectConversation("a")
	m.SetDraft("a", "check status", 12)
	for _, cols := range []int{60, 100, 120, 160} {
		for _, l := range Render(m, cols, 16) {
			if w := textwidth.Width(stripSGR(l)); w != cols {
				t.Fatalf("at %d cols line is %d cells: %q", cols, w, l)
			}
		}
	}
}

func TestTheBarSaysAllClearWhenNobodyNeedsYou(t *testing.T) {
	m := &Model{Rows: []Row{{ID: "a", Label: "work", Harness: "claude", State: "working"}}}
	m.SelectConversation("a")
	lines := Render(m, 80, 8)
	if !strings.Contains(lines[0], " · all clear") {
		t.Fatalf("bar: %q", lines[0])
	}
}

func TestTheFooterIsAlwaysOneHonestLine(t *testing.T) {
	m := &Model{Rows: []Row{{ID: "a", State: "working"}}}
	m.SelectConversation("a")
	for _, cols := range []int{60, 80, 120, 200} {
		fl := footerLines(m, cols)
		if len(fl) != 1 {
			t.Fatalf("at %d cols footer took %d lines, want 1", cols, len(fl))
		}
		if w := textwidth.Width(stripSGR(fl[0])); w != cols {
			t.Fatalf("at %d cols footer width is %d", cols, w)
		}
	}
}

func TestAWideGlyphLabelDoesNotOverflow(t *testing.T) {
	m := &Model{Rows: []Row{{ID: "a", Label: strings.Repeat("日本語", 20), Harness: "claude", State: "working", Line: strings.Repeat("字", 40)}}}
	m.SelectConversation("a")
	for _, l := range Render(m, 40, 8) {
		if w := textwidth.Width(stripSGR(l)); w != 40 {
			t.Fatalf("line is %d cells, want 40: %q", w, l)
		}
	}
}

func TestATinyScreenNeverReturnsMoreThanRows(t *testing.T) {
	var rows []Row
	for i := 0; i < 30; i++ {
		rows = append(rows, Row{ID: string(rune('a' + i)), State: "working"})
	}
	lines := Render(&Model{Rows: rows}, 80, 6)
	if len(lines) != 6 {
		t.Fatalf("%d lines, want 6", len(lines))
	}
	lines = Render(&Model{Rows: rows}, 80, 1)
	if len(lines) != 1 {
		t.Fatalf("%d lines, want 1", len(lines))
	}
	if len(Render(&Model{Rows: rows}, 80, 0)) != 0 {
		t.Fatal("zero rows must render zero lines")
	}
}

func TestStatesAreColoredAndReset(t *testing.T) {
	m := &Model{Rows: []Row{
		{ID: "a", State: "blocked"}, {ID: "b", State: "working"},
		{ID: "c", State: "done"}, {ID: "d", State: "idle"},
	}}
	m.SelectConversation("a")
	lines := Render(m, 120, 14)
	out := strings.Join(lines, "\n")
	for _, code := range []string{sgrAmber, sgrBlue, sgrGreen, sgrFaint} {
		if !strings.Contains(out, code) {
			t.Fatalf("color %q missing", code)
		}
	}
	for _, l := range lines {
		if idx := strings.LastIndex(l, "\x1b["); idx >= 0 && !strings.HasPrefix(l[idx:], sgrReset) {
			t.Fatalf("a colored line left SGR unclosed: %q", l)
		}
	}
}

func TestStripSGRRemovesOnlyTheCodes(t *testing.T) {
	if got := stripSGR("\x1b[33mab\x1b[0m"); got != "ab" {
		t.Fatalf("got %q", got)
	}
	if got := stripSGR("plain"); got != "plain" {
		t.Fatalf("got %q", got)
	}
}

func TestAPaneLabelDrawsWithNoControlRunes(t *testing.T) {
	m := &Model{Rows: []Row{{ID: "w1:p1", Label: "evil\x1b]52;c;aGk=\x07", State: "working"}}}
	m.SelectConversation("w1:p1")
	for _, l := range Render(m, 120, 10) {
		if strings.Contains(stripSGR(l), "\x1b") || strings.Contains(l, "\x07") {
			t.Fatalf("a control rune reached the screen: %q", l)
		}
	}
}

func TestFloorNoteJoinsTheFenceAndSandboxNotices(t *testing.T) {
	for _, tc := range []struct {
		res  map[string]any
		want string
	}{
		{map[string]any{}, ""},
		{map[string]any{"unconfined": "A."}, "A."},
		{map[string]any{"unsandboxed": "B."}, "B."},
		{map[string]any{"unconfined": "A.", "unsandboxed": "B."}, "A. B."},
	} {
		if got := floorNote(tc.res); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.res, got, tc.want)
		}
	}
}

func TestRenderShowsTheUnconfinedLine(t *testing.T) {
	m := &Model{Unconfined: "Files are not confined: the warden checks commands."}
	found := false
	for _, l := range Render(m, 80, 12) {
		if strings.Contains(stripSGR(l), "Files are not confined") {
			found = true
		}
	}
	if !found {
		t.Fatal("no unconfined line")
	}
}
