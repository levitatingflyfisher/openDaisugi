package tui

import (
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/textwidth"
)

func TestResponsiveSidebarAt110ColsAndFullViewportBelow(t *testing.T) {
	m := tiledModel()
	// Below 110 cols: sidebar hidden, single conversation gets full viewport width.
	for _, cols := range []int{80, 95, 109} {
		lines := Render(m, cols, 20)
		for _, l := range lines {
			if w := textwidth.Width(stripSGR(l)); w != cols {
				t.Fatalf("at %d cols a line is %d cells: %q", cols, w, l)
			}
		}
		if m.RailW != 0 {
			t.Fatalf("at %d cols sidebar should hide, got RailW=%d", cols, m.RailW)
		}
		if len(m.TileW) != 1 || m.TileW[0] != cols {
			t.Fatalf("at %d cols viewport width = %v, want [%d]", cols, m.TileW, cols)
		}
	}
	// At >= 110 cols: 24-col Conversation List sidebar shows beside full conversation viewport.
	for _, cols := range []int{110, 120, 160} {
		lines := Render(m, cols, 20)
		for _, l := range lines {
			if w := textwidth.Width(stripSGR(l)); w != cols {
				t.Fatalf("at %d cols a line is %d cells: %q", cols, w, l)
			}
		}
		if m.RailW != sidebarCols {
			t.Fatalf("at %d cols sidebar RailW=%d, want %d", cols, m.RailW, sidebarCols)
		}
	}
}

func TestSubtasksNestUnderTheirTask(t *testing.T) {
	m := &Model{
		Tasks: []TaskRow{
			{ID: "t1", Label: "ship"},
			{ID: "t2", Label: "docs", Parent: "t1"},
			{ID: "t3", Label: "deep", Parent: "t2"},
			{ID: "t4", Label: "other"},
		},
		Rows: []Row{
			{ID: "w1:p1", Label: "a", Task: "t1", State: "idle"},
			{ID: "w1:p2", Label: "b", Task: "t4", State: "idle"},
			{ID: "w1:p3", Label: "c", Task: "t2", State: "blocked"},
			{ID: "w1:p4", Label: "d", Task: "t3", State: "idle"},
		},
		NeedYou: 1,
	}
	gs := m.groups()
	var keys []string
	for _, g := range gs {
		keys = append(keys, g.Key)
	}
	if got, want := strings.Join(keys, " "), "task:t1 task:t2 task:t3 task:t4"; got != want {
		t.Fatalf("groups = %s, want %s", got, want)
	}
	if gs[1].Depth != 1 || gs[1].Parent != "task:t1" || gs[2].Depth != 2 || gs[2].Parent != "task:t2" || gs[3].Depth != 0 {
		t.Fatalf("depths/parents wrong: %+v", gs)
	}
}
