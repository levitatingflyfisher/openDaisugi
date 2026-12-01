package tui

import (
	"testing"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/config"
	"github.com/opendaisugi/coppice/internal/proto"
	"github.com/opendaisugi/coppice/internal/tiles"
)

func fakeHarness(t *testing.T, projects ...string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.Save(config.Config{Default: "fakeh", Projects: projects, Harness: map[string]config.Harness{
		"fakeh": {Command: "sh", Args: []string{"-c", "echo hi; sleep 30"}},
	}}); err != nil {
		t.Fatal(err)
	}
}

func livePanes(t *testing.T, socket string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, r := range rawCall(t, socket, "pane.list", nil)["panes"].([]any) {
		out = append(out, r.(map[string]any))
	}
	return out
}

func startModel() *Model {
	return &Model{Rows: []Row{
		{ID: "w", Label: "work", State: "working", Age: 1},
		{ID: "b", Label: "blocked", State: "blocked", Age: 2},
		{ID: "i", Label: "idle", State: "idle", Age: 3},
	}, Tiles: tiles.New(tiles.One, 1), Screens: map[string]*attach.Screen{}}
}

func recentModel() *Model {
	return &Model{
		Rows: []Row{{ID: "a", Label: "live", State: "working"}},
		Ended: []Row{
			{ID: "e1", Label: "old-1", Harness: "claude", State: "ended"},
			{ID: "e2", Label: "old-2", Harness: "sprig", State: "ended"},
		},
		Tiles:   tiles.New(tiles.One, 1),
		Screens: map[string]*attach.Screen{},
	}
}

func TestSelectInitialFocusesNeedsYouFirstWithoutRawTerminalLock(t *testing.T) {
	m := startModel()
	f := testFloor(m, 140)
	f.selectInitial()
	if m.ActiveID != "b" {
		t.Fatalf("active = %q, want b (needs you)", m.ActiveID)
	}
	if m.RawPTY {
		t.Fatal("initial launch must stay in Conversation Focus, never locked into Raw Terminal")
	}
	if got := m.Tiles.Shown(1); len(got) != 1 || got[0] != "b" {
		t.Fatalf("tiles shown = %v, want [b]", got)
	}
}

func TestSelectInitialFallsBackToFirstActiveConversation(t *testing.T) {
	m := startModel()
	m.Rows[1].State = "idle"
	f := testFloor(m, 120)
	f.selectInitial()
	want := m.treeRows()[0].ID
	if m.ActiveID != want {
		t.Fatalf("active = %q, want %q", m.ActiveID, want)
	}
	if m.RawPTY {
		t.Fatal("must not start in RawPTY")
	}
}

func TestCursorSitsInComposerByDefaultAndInScreenDuringRawPTY(t *testing.T) {
	m := tiledModel()
	m.SelectConversation("a")
	Render(m, 140, 30)
	if m.CursorY != 28 {
		t.Fatalf("default composer cursor row = %d, want 28 (directly above 1-line footer)", m.CursorY)
	}

	m.RawPTY = true
	m.Typing = "a"
	sc := attach.NewScreen(10, 5)
	sc.Apply(proto.Frame{Cols: 10, Rows: 5, Cursor: [2]int{3, 2}})
	m.Screens["a"] = sc
	Render(m, 140, 30)
	if m.CursorX != m.TileX[0]+3 || m.CursorY != m.HeaderY+1+2 {
		t.Fatalf("RawPTY cursor %d,%d, want %d,%d", m.CursorX, m.CursorY, m.TileX[0]+3, m.HeaderY+3)
	}
}
