package cli

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/tracejournal"
)

// auto-tend cuts a captured session at the owner's prompts: one trace per
// prompt, its task a pointer to the prompt, never the prompt (security round
// 3; tests/test_auto_tend_prompts.py).

func atSec(hms string) string {
	tm, _ := time.Parse(time.RFC3339, "2026-11-14T"+hms+"Z")
	return fmt.Sprintf("%d.0", tm.Unix())
}

func writePromptCap(t *testing.T, root, sid, transcript string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	tp := ""
	if transcript != "" {
		tp = fmt.Sprintf(`, "transcript_path": %q`, transcript)
	}
	rows := []string{
		`{"captured_at": ` + atSec("10:00:01") + `, "tool_name": "Bash", "step_type": "shell", "command": "ls x"`,
		`{"captured_at": ` + atSec("10:00:30") + `, "tool_name": "Read", "step_type": "file_read", "path": "/work/a.py"`,
		`{"captured_at": ` + atSec("10:10:05") + `, "tool_name": "Bash", "step_type": "shell", "command": "git status"`,
	}
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(r + `, "session_id": "` + sid + `"` + tp + "}\n")
	}
	if err := os.WriteFile(filepath.Join(root, sid+".jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

type cutTrace struct {
	Task  string
	Steps []string
}

func journalTraces(t *testing.T, dd string) []cutTrace {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(dd, "journal", "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT id, task FROM traces ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	var ids, tasks []string
	for rows.Next() {
		var id, task string
		if err := rows.Scan(&id, &task); err != nil {
			t.Fatal(err)
		}
		ids, tasks = append(ids, id), append(tasks, task)
	}
	rows.Close()
	j, err := tracejournal.OpenReadOnly(dd)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	var out []cutTrace
	for i, id := range ids {
		rec, err := j.LoadTrace(id)
		if err != nil {
			t.Fatal(err)
		}
		var steps []string
		for _, s := range rec.Plan.Value("steps").([]any) {
			so := s.(*pyjson.Object)
			main, _ := so.Value("command").(string)
			if main == "" {
				main, _ = so.Value("path").(string)
			}
			steps = append(steps, so.Value("type").(string)+" "+main)
		}
		out = append(out, cutTrace{tasks[i], steps})
	}
	return out
}

func autoTendCut(t *testing.T, home, dd string) string {
	t.Helper()
	code, out, errText := run(t, home, "", "hook", "auto-tend", "--data-dir", dd, "--captures-root",
		filepath.Join(dd, "captures"), "--skip-distill", "--force")
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errText)
	}
	return out
}

func writeTranscript(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("..", "capture", "testdata", "claude-transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func projectsDir(home string) string { return filepath.Join(home, ".claude", "projects", "-work-proj") }

// noPromptTextStored: no file under dir holds a prompt's words.
func noPromptTextStored(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatal(rerr)
		}
		for _, w := range []string{"fix the reader page count", "write the tend page"} {
			if strings.Contains(string(b), w) {
				t.Errorf("%s holds %q", p, w)
			}
		}
		return nil
	})
}

func TestAutoTendCutsASessionAtItsPrompts(t *testing.T) {
	home, dd := autoTendHome(t, "auto_tend: true\n")
	tr := filepath.Join(projectsDir(home), "s1.jsonl")
	writeTranscript(t, tr)
	writePromptCap(t, filepath.Join(dd, "captures"), "s1", tr)
	if out := autoTendCut(t, home, dd); !strings.Contains(out, "converted 1 sessions") {
		t.Fatalf("%q", out)
	}
	want := []cutTrace{{"captured session s1 prompt 0", []string{"shell ls x", "file_read /work/a.py"}},
		{"captured session s1 prompt 1", []string{"shell git status"}}}
	if got := journalTraces(t, dd); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	noPromptTextStored(t, filepath.Join(dd, "journal"))
	autoTendCut(t, home, dd)
	if got := journalTraces(t, dd); len(got) != 2 {
		t.Fatalf("second run: %+v", got)
	}
}

func TestASessionWithNoTranscriptKeepsOnePlaceholderTrace(t *testing.T) {
	home, dd := autoTendHome(t, "auto_tend: true\n")
	writePromptCap(t, filepath.Join(dd, "captures"), "s1", "")
	autoTendCut(t, home, dd)
	if got := journalTraces(t, dd); len(got) != 1 || got[0].Task != "captured session s1" || len(got[0].Steps) != 3 {
		t.Fatalf("%+v", got)
	}
}

func TestAPlaceholderConversionIsRedoneOnceThePromptsAreThere(t *testing.T) {
	home, dd := autoTendHome(t, "auto_tend: true\n")
	tr := filepath.Join(projectsDir(home), "s1.jsonl")
	writePromptCap(t, filepath.Join(dd, "captures"), "s1", tr)
	autoTendCut(t, home, dd)
	tasks := func() []string {
		var ts []string
		for _, r := range journalTraces(t, dd) {
			ts = append(ts, r.Task)
		}
		return ts
	}
	if got := tasks(); !reflect.DeepEqual(got, []string{"captured session s1"}) {
		t.Fatalf("%v", got)
	}
	writeTranscript(t, tr)
	autoTendCut(t, home, dd)
	want := []string{"captured session s1", "captured session s1 prompt 0", "captured session s1 prompt 1"}
	if got := tasks(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	autoTendCut(t, home, dd)
	if got := tasks(); len(got) != 3 {
		t.Fatalf("third run: %v", got)
	}
}

// O42's rule: a transcript under ~/.claude/projects, named for its own
// session, under the size cap. Anything else is no cut, and the session
// stays one placeholder trace.
func TestATranscriptIsReadOnlyFromItsOwnPlace(t *testing.T) {
	for _, where := range []string{"outside", "link out", "another session", "too big"} {
		t.Run(where, func(t *testing.T) {
			home, dd := autoTendHome(t, "auto_tend: true\n")
			var tr string
			switch where {
			case "outside":
				tr = filepath.Join(home, "elsewhere", "s1.jsonl")
				writeTranscript(t, tr)
			case "link out":
				real := filepath.Join(home, "elsewhere", "s1.jsonl")
				writeTranscript(t, real)
				tr = filepath.Join(projectsDir(home), "s1.jsonl")
				if err := os.MkdirAll(projectsDir(home), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, tr); err != nil {
					t.Fatal(err)
				}
			case "another session":
				tr = filepath.Join(projectsDir(home), "s2.jsonl")
				writeTranscript(t, tr)
			case "too big":
				tr = filepath.Join(projectsDir(home), "s1.jsonl")
				writeTranscript(t, tr)
				if err := os.Truncate(tr, 256<<20+1); err != nil {
					t.Fatal(err)
				}
			}
			writePromptCap(t, filepath.Join(dd, "captures"), "s1", tr)
			autoTendCut(t, home, dd)
			if got := journalTraces(t, dd); len(got) != 1 || got[0].Task != "captured session s1" {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// The warden's home is the password database's, never $HOME (security
// distill-pointers Medium): with HOME planted on a folder that holds the
// session's transcript, the session is not cut at its prompts.
func TestAPlantedHomeGivesNoPrompt(t *testing.T) {
	home, dd := autoTendHome(t, "auto_tend: true\n")
	planted := filepath.Join(t.TempDir(), "planted")
	tr := filepath.Join(planted, ".claude", "projects", "x", "s1.jsonl")
	writeTranscript(t, tr)
	writePromptCap(t, filepath.Join(dd, "captures"), "s1", tr)
	code, out, errText := run(t, planted, "", "hook", "auto-tend", "--data-dir", dd, "--captures-root",
		filepath.Join(dd, "captures"), "--skip-distill", "--force")
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errText)
	}
	if got := journalTraces(t, dd); len(got) != 1 || got[0].Task != "captured session s1" {
		t.Fatalf("%+v", got)
	}
	_ = home
}

// A converted trace carries its session's recorded context, with the
// run's own date, in its local journal body; a session with none gives
// traces with none (context params, step 2).
func TestAConvertedTraceCarriesTheSessionContext(t *testing.T) {
	home, dd := autoTendHome(t, "auto_tend: true\n")
	tr := filepath.Join(projectsDir(home), "s1.jsonl")
	writeTranscript(t, tr)
	writePromptCap(t, filepath.Join(dd, "captures"), "s1", tr)
	writePromptCap(t, filepath.Join(dd, "captures"), "s2", tr)
	side := filepath.Join(dd, "captures", "s1.context.json")
	if err := os.WriteFile(side, []byte(`{"workspace": "/srv/a", "lead": "planner"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	autoTendCut(t, home, dd)
	j, err := tracejournal.OpenReadOnly(dd)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	ids, err := j.ListSuccessful(nil)
	if err != nil {
		t.Fatal(err)
	}
	with, without := 0, 0
	for _, d := range ids {
		rec, err := j.LoadTrace(d.TraceID)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Context == nil {
			without++
			continue
		}
		with++
		// The local date of the part's first call (10:00:01 or 10:10:05 UTC).
		date := time.Date(2026, 11, 14, 10, 5, 0, 0, time.UTC).Local().Format("2006-01-02")
		if rec.Context["workspace"] != "/srv/a" || rec.Context["lead"] != "planner" || rec.Context["date"] != date {
			t.Fatalf("%v", rec.Context)
		}
	}
	if with == 0 || without == 0 {
		t.Fatalf("with %d without %d", with, without)
	}
}
