package ctxparams

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// tests/test_context_bind.py: a lifted pathway binds from the caller's own
// context, never from the request.

func TestTheClaudeProjectFolderName(t *testing.T) {
	if got := ClaudeProjectDir(home, "/home/u/code/openDaisugi-worktrees/a.b"); got != home+"/.claude/projects/-home-u-code-openDaisugi-worktrees-a-b" {
		t.Fatal(got)
	}
}

func TestAnUnfencedCallerBindsFromItsOwnProcess(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(ws)
	lookup := func(k string) (string, bool) {
		if k == LeadEnv {
			return "planner", true
		}
		return "", false
	}
	now := time.Date(2026, 11, 15, 9, 0, 0, 0, time.Local)
	ctx := CallerContext(nil, lookup, ws, home, now)
	if ctx["workspace"] != real || ctx["lead"] != "planner" || ctx["home"] != home || ctx["date"] != "2026-11-15" {
		t.Fatalf("%v", ctx)
	}
	none := func(string) (string, bool) { return "", false }
	ctx = CallerContext(nil, none, home+"/code/Payments/lib", home, now)
	if ctx["venture"] != "Payments" || ctx["lead_memory_dir"] != home+"/.claude/projects/-home-u-code-Payments-lib" {
		t.Fatalf("%v", ctx)
	}
	if _, has := ctx["lead"]; has {
		t.Fatal("a lead with no label")
	}
}

func TestAFencedCallerBindsFromItsPaneRecordAndPlan(t *testing.T) {
	ws := home + "/code/alpha"
	pane := &Pane{Workspace: ws, PlanWorkspace: ws, Environ: []string{"HOME=/home/u", LeadEnv + "=planner"}}
	// The process's own cwd and label are not the pane's.
	lookup := func(string) (string, bool) { return "corelead", true }
	ctx := CallerContext(pane, lookup, "/srv/other", home, time.Now())
	if ctx["workspace"] != ws || ctx["lead"] != "planner" || ctx["venture"] != "alpha" ||
		ctx["lead_memory_dir"] != home+"/.claude/projects/-home-u-code-alpha" {
		t.Fatalf("%v", ctx)
	}
	odd := &Pane{Workspace: ws, PlanWorkspace: home + "/code/beta", Environ: []string{LeadEnv + "=planner"}}
	if _, has := CallerContext(odd, lookup, "", home, time.Now())["workspace"]; has {
		t.Fatal("a plan file naming another workspace bound one")
	}
}

func TestBindingNeedsEveryValue(t *testing.T) {
	ctx := map[string]string{"workspace": "/w", "date": "2026-11-15"}
	if v, ok := BindValue("{workspace}/r/{date}.md", ctx); !ok || v != "/w/r/2026-11-15.md" {
		t.Fatalf("%v %v", v, ok)
	}
	if _, ok := BindValue("{workspace}/r/{lead}.md", ctx); ok {
		t.Fatal("bound with no lead")
	}
	if _, ok := BindValue("{workspace}", map[string]string{"workspace": "rel/path"}); ok {
		t.Fatal("bound a relative workspace")
	}
	if v, ok := BindValue([]any{"{workspace}", 3.0}, ctx); !ok || v.([]any)[0] != "/w" {
		t.Fatalf("%v %v", v, ok)
	}
}
