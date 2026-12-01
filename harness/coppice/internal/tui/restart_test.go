package tui

import (
	"testing"
)

func TestRestartLine(t *testing.T) {
	if got := RestartLine(1); got != "1 agent stopped when coppice restarted." {
		t.Fatalf("RestartLine(1) = %q", got)
	}
	if got := RestartLine(4); got != "4 agents stopped when coppice restarted." {
		t.Fatalf("RestartLine(4) = %q", got)
	}
}

func TestStartedLineSaysWhereAndWhy(t *testing.T) {
	for _, c := range []struct {
		res   map[string]any
		where string
		want  string
	}{
		{map[string]any{"label": "claude-billing", "cwd": "/src/billing", "why": "recent"}, "", "Started claude-billing in /src/billing (your last project)."},
		{map[string]any{"label": "claude-billing-2", "cwd": "/src/billing", "why": "near"}, "", "Started claude-billing-2 in /src/billing."},
		{map[string]any{"label": "claude-x", "cwd": "/src/x", "why": "pinned"}, "", "Started claude-x in /src/x (a pinned project)."},
		{map[string]any{"label": "claude-y", "cwd": "/src/y", "why": "start"}, "", "Started claude-y in /src/y (the start directory)."},
		{map[string]any{}, "billing", "Started a new agent in billing."},
	} {
		if got := StartedLine(c.res, c.where); got != c.want {
			t.Fatalf("StartedLine(%v) = %q, want %q", c.res, got, c.want)
		}
	}
}

func TestProjectCounts(t *testing.T) {
	m := &Model{Rows: []Row{
		{ID: "a", State: "working", Worktree: "/p/a"},
		{ID: "b", State: "blocked", Worktree: "/p/a/"},
		{ID: "c", State: "working", Worktree: "/p/a"},
		{ID: "d", State: "idle", Worktree: "/p/b"},
		{ID: "e", State: "working", Worktree: "/p/a", Parent: "a"},
	}}
	if got := m.ProjectCounts("/p/a"); got != "1 needs · 2 working" {
		t.Fatalf("counts for a = %q", got)
	}
	if got := m.ProjectCounts("/p/b"); got != "1 idle" {
		t.Fatalf("counts for b = %q", got)
	}
	if got := m.ProjectCounts("/p/none"); got != "" {
		t.Fatalf("counts for none = %q", got)
	}
	m.Rows = append(m.Rows, Row{ID: "f", State: "idle", Worktree: "/p//x/../a/."})
	if got := m.ProjectCounts("/p/a/"); got != "1 needs · 2 working · 1 idle" {
		t.Fatalf("counts for a, cleaned = %q", got)
	}
	if got := StartedLine(map[string]any{"label": "k", "cwd": "/p//a/./"}, ""); got != "Started k in /p/a." {
		t.Fatalf("StartedLine = %q", got)
	}
}

func TestDirBase(t *testing.T) {
	for in, want := range map[string]string{"/src/billing": "billing", "/src/billing/": "billing", "/": "/", "billing": "billing", "": ""} {
		if got := dirBase(in); got != want {
			t.Fatalf("dirBase(%q) = %q, want %q", in, got, want)
		}
	}
}
