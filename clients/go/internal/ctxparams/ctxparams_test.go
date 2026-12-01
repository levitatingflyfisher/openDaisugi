package ctxparams

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"daisugi-verify/internal/pyjson"
)

// tests/test_context_params.py: only exact recorded values are lifted, as
// whole path segments or whole name parts; nothing is guessed from shape.

const home = "/home/u"

func ctxFor(ws, lead string) map[string]string {
	return map[string]string{
		"workspace": ws, "lead": lead, "venture": strings.Split(ws, "/")[4],
		"lead_memory_dir": home + "/.claude/projects/-home-u-code-" + lead, "home": home, "date": "2026-11-14",
	}
}

func TestWholeSegmentsLongestFirst(t *testing.T) {
	ctx := ctxFor(home+"/code/alpha", "planner")
	for in, want := range map[string]string{
		home + "/code/alpha/reports/x.md":                   "{workspace}/reports/x.md",
		home + "/notes/x.md":                                "{home}/notes/x.md",
		home + "/code/alpha":                                "{workspace}",
		home + "/code/alpha/**":                             "{workspace}/**",
		"cat " + home + "/code/alpha/a.md > " + home + "/b": "cat {workspace}/a.md > {home}/b",
	} {
		if got := LiftText(in, ctx); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestAValueThatIsNotAWholeSegmentIsNeverLifted(t *testing.T) {
	ctx := ctxFor(home+"/code/alpha", "planner")
	for _, c := range []struct{ text, name string }{
		{home + "/code/alphabet/x.md", "{workspace}"},
		{"/srv" + home + "/code/alpha/x", "{workspace}"},
		{home + "x/y", "{home}"},
		{home + "/code/alpha.bak/x", "{workspace}"},
		{"reports/plannerx-night.md", "{lead}"},
		{"reports/xplanner.md", "{lead}"},
		{"reports/night-2026-11-145.md", "{date}"},
		{"reports/night-2026-11-13.md", "{date}"},
		{"echo planner 2026-11-14", "{lead}"},
		{"echo planner 2026-11-14", "{date}"},
	} {
		if got := LiftText(c.text, ctx); strings.Contains(got, c.name) {
			t.Errorf("%q lifted %s: %q", c.text, c.name, got)
		}
	}
	for in, want := range map[string]string{
		home + "/code/alphabet/x.md":    "{home}/code/alphabet/x.md",
		home + "/code/alpha.bak/x":      "{home}/code/{venture}.bak/x",
		"/srv" + home + "/code/alpha/x": "/srv" + home + "/code/{venture}/x",
		home + "x/y":                    home + "x/y",
	} {
		if got := LiftText(in, ctx); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestANamePartIsLiftedAndTheRestLeftAlone(t *testing.T) {
	ctx := ctxFor(home+"/code/alpha", "planner")
	for in, want := range map[string]string{
		home + "/code/alpha/reports/planner-night-2026-11-14.md": "{workspace}/reports/{lead}-night-{date}.md",
		"scratch/reports/planner_2026-11-14.md":                  "scratch/reports/{lead}_{date}.md",
		"notes/alpha/planner/x.md":                               "notes/{venture}/{lead}/x.md",
	} {
		if got := LiftText(in, ctx); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
	if got := LiftText(home+"/code/alpha/x", nil); got != home+"/code/alpha/x" {
		t.Fatal(got)
	}
}

func TestTheSessionContext(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(ws, link); err != nil {
		t.Fatal(err)
	}
	got := SessionContext(link, home+"/.claude/projects/-home-u-code-payments/s1.jsonl", home, "planner")
	want := map[string]string{"home": home, "workspace": ws, "lead": "planner",
		"lead_memory_dir": home + "/.claude/projects/-home-u-code-payments"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	if v := SessionContext(home+"/code/Payments/lib/x", nil, home, "")["venture"]; v != "Payments" {
		t.Fatalf("venture %q", v)
	}
	odd := SessionContext("/", "/elsewhere/s1.jsonl", home, "two words/../x")
	if _, has := odd["lead"]; has {
		t.Fatal("an odd label")
	}
	if _, has := odd["lead_memory_dir"]; has {
		t.Fatal("a memory dir outside the projects")
	}
}

func TestTheContextIsRecordedOnceAndRead(t *testing.T) {
	dir := t.TempDir()
	RecordOnce(dir, "s1", map[string]string{"workspace": "/srv/a", "home": home})
	RecordOnce(dir, "s1", map[string]string{"workspace": "/srv/b"})
	raw, err := os.ReadFile(filepath.Join(dir, "s1"+Suffix))
	if err != nil {
		t.Fatal(err)
	}
	// json.dumps(ctx, sort_keys=True), as the oracle writes it.
	if string(raw) != `{"home": "/home/u", "workspace": "/srv/a"}`+"\n" {
		t.Fatalf("%q", raw)
	}
	if st, _ := os.Stat(filepath.Join(dir, "s1"+Suffix)); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	if got := Read(filepath.Join(dir, "s1.jsonl")); got["workspace"] != "/srv/a" {
		t.Fatalf("%v", got)
	}
	if Read(filepath.Join(dir, "s2.jsonl")) != nil {
		t.Fatal("a context for a session with none")
	}
}

func TestTheRunDateIsTheLocalDateOfTheFirstCall(t *testing.T) {
	at := time.Date(2026, 11, 14, 12, 0, 0, 0, time.Local)
	recs := []*pyjson.Object{pyjson.NewObject().Set("captured_at", true),
		pyjson.NewObject().Set("captured_at", float64(at.Unix())+0.5)}
	if d, ok := RunDate(recs); !ok || d != "2026-11-14" {
		t.Fatalf("%q %v", d, ok)
	}
}

func TestHasParameter(t *testing.T) {
	if !HasParameter(`{"path":"{workspace}/x"}`) || HasParameter(`{"path":"/w/{other}"}`) {
		t.Fatal("HasParameter")
	}
}
