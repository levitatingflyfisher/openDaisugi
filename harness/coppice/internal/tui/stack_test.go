package tui

import (
	"reflect"
	"strings"
	"testing"
)

func stackFixture() *Model {
	return &Model{
		Tasks: []TaskRow{
			{ID: "t1", Label: "review-team"},
			{ID: "t2", Label: "docs", Parent: "t1", Panes: []string{"w1:p1", "w1:p2"}},
			{ID: "t3", Label: "other", Panes: []string{"w1:p3"}},
		},
		Rows: []Row{
			{ID: "w1:p1", Label: "writer", Task: "t2", State: "blocked"},
			{ID: "w1:p2", Label: "checker", Task: "t2", State: "working"},
			{ID: "w1:p3", Label: "loner", Task: "t3", State: "blocked"},
			{ID: "w1:p4", Label: "loose", State: "working"},
		},
	}
}

func TestPushScopesTheRosterAndPopRestoresIt(t *testing.T) {
	m := stackFixture()
	m.recount()
	if got := bar(m); !strings.Contains(got, "2 need you") {
		t.Fatalf("top bar = %q", got)
	}
	m.Push("t1")
	if !reflect.DeepEqual(m.Path, []string{"t1"}) {
		t.Fatalf("path = %v", m.Path)
	}
	ids := m.rosterOrder()
	if len(ids) != 2 || !contains(ids, "w1:p1") || !contains(ids, "w1:p2") {
		t.Fatalf("pushed roster = %v, want the team's two panes", ids)
	}
	if got := bar(m); !strings.Contains(got, "coppice › review-team") || !strings.Contains(got, "1 needs you") {
		t.Fatalf("pushed bar = %q", got)
	}
	m.Push("t2")
	if !reflect.DeepEqual(m.Path, []string{"t1", "t2"}) {
		t.Fatalf("path after a second push = %v", m.Path)
	}
	if got := bar(m); !strings.HasPrefix(got, "coppice › review-team › docs") {
		t.Fatalf("deep bar = %q", got)
	}
	m.Pop()
	m.Pop()
	if len(m.Path) != 0 || len(m.rosterOrder()) != 4 {
		t.Fatalf("after two pops: path=%v roster=%v", m.Path, m.rosterOrder())
	}
	m.Pop()
	if len(m.Path) != 0 {
		t.Fatal("a pop on the top floor did something")
	}
}

func TestPushNamesTheWholeChain(t *testing.T) {
	m := stackFixture()
	m.Push("t2")
	if !reflect.DeepEqual(m.Path, []string{"t1", "t2"}) {
		t.Fatalf("path = %v", m.Path)
	}
	m.Push("t9")
	if !reflect.DeepEqual(m.Path, []string{"t1", "t2"}) {
		t.Fatalf("an unknown task changed the path: %v", m.Path)
	}
}

func TestApplyDropsAPathTaskThatIsGone(t *testing.T) {
	m := stackFixture()
	m.Push("t2")
	m.Tasks = m.Tasks[:1]
	m.Apply(nil, 0)
	if !reflect.DeepEqual(m.Path, []string{"t1"}) {
		t.Fatalf("path = %v", m.Path)
	}
	if !strings.Contains(m.Message, "gone") {
		t.Fatalf("message = %q", m.Message)
	}
}
