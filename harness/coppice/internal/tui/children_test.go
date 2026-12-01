package tui

import (
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/tiles"
)

func listWithChild() []map[string]any {
	return []map[string]any{
		{"id": "w1:p1", "label": "floor", "harness": "claude", "state": "working", "ts": 10.0,
			"children": []any{map[string]any{"id": "a1", "label": "Explore", "state": "working", "ts": 11.0}}},
		{"id": "w1:p2", "label": "docs", "harness": "claude", "state": "working", "ts": 9.0},
	}
}

func TestAChildRowSitsUnderItsParent(t *testing.T) {
	m := &Model{}
	m.Apply(listWithChild(), 12)
	all := m.treeRows()
	if len(all) != 3 {
		t.Fatalf("rows = %+v, want 3", all)
	}
	if all[0].ID != "w1:p1" || all[1].Parent != "w1:p1" || all[1].Label != "Explore" || all[2].ID != "w1:p2" {
		t.Fatalf("order = %+v", all)
	}
	lines := Render(m, 120, 14)
	parentAt, childAt := -1, -1
	for i, l := range lines {
		plain := stripSGR(l)
		left, _, hasDiv := strings.Cut(plain, "│")
		if !hasDiv {
			continue
		}
		if strings.Contains(left, "floor") && parentAt < 0 {
			parentAt = i
		}
		if strings.Contains(left, "Explore") {
			childAt = i
		}
	}
	if parentAt < 0 || childAt != parentAt+1 {
		t.Fatalf("child line %d, parent line %d", childAt, parentAt)
	}
}

func TestAClickOnAChildDoesNotFocusChildAsActiveConversation(t *testing.T) {
	m := &Model{Tiles: tiles.New(tiles.One, 1), Screens: map[string]*attach.Screen{}}
	m.Apply(listWithChild(), 12)
	m.SelectConversation("w1:p1")
	f := testFloor(m, 120)
	Render(m, 120, 20)
	y := 0
	for i, r := range m.RowAt {
		if r == m.indexOf(childID("w1:p1", "a1"), 0) {
			y = i + 1
		}
	}
	if y == 0 {
		t.Fatal("no child line on screen")
	}
	if err := f.click(Click{Button: 0, X: 3, Y: y}); err != nil {
		t.Fatal(err)
	}
	if m.ActiveID != "w1:p1" {
		t.Fatalf("clicking a child changed active conversation to %q", m.ActiveID)
	}
}

func TestAChildEventUpdatesTheChildRow(t *testing.T) {
	m := &Model{}
	m.Apply(listWithChild(), 12)
	m.Child(map[string]any{"event": "child", "pane": "w1:p1", "child": "a1", "state": "done", "label": "Explore"})
	m.Child(map[string]any{"event": "child", "pane": "w1:p1", "child": "a2", "state": "working", "label": "Plan"})
	all := m.treeRows()
	if len(all) != 4 || all[1].State != "done" || all[2].Label != "Plan" || all[2].Parent != "w1:p1" {
		t.Fatalf("rows = %+v", all)
	}
}

func TestChildrenCountForNothingAndNextNeedSkipsThem(t *testing.T) {
	m := &Model{}
	list := listWithChild()
	list[0]["children"] = []any{map[string]any{"id": "a1", "label": "Explore", "state": "blocked"}}
	m.Apply(list, 12)
	if m.NeedYou != 0 {
		t.Fatalf("a blocked child counted as need you: %d", m.NeedYou)
	}
	m.Cursor = 0
	m.NextNeed()
	if r, _ := m.Selected(); r.Parent != "" {
		t.Fatalf("NextNeed landed on a child: %+v", r)
	}
	for _, id := range m.rosterOrder() {
		if strings.Contains(id, "/") {
			t.Fatalf("rosterOrder holds a child: %v", m.rosterOrder())
		}
	}
}
