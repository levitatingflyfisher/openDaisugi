package capture

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"daisugi-verify/internal/pyjson"
)

// A cut trace's task is a pointer to the prompt, never the prompt (security
// round 3, tests/test_auto_tend_prompts.py). A transcript is read only
// from under ~/.claude/projects, named for its own session, and under the
// size cap (O42's check, pando.ClaudeTranscript).

func copyTranscript(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("testdata", "claude-transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func projects(home string) string { return filepath.Join(home, ".claude", "projects", "-work-proj") }

func capRecords(t *testing.T, transcript string) []*pyjson.Object {
	t.Helper()
	var out []*pyjson.Object
	for _, at := range []float64{at("10:00:01"), at("10:00:30"), at("10:10:05")} {
		o := pyjson.NewObject().Set("captured_at", pyjson.Float(at)).Set("tool_name", "Bash").Set("step_type", "shell").
			Set("command", "ls").Set("session_id", "s1").Set("transcript_path", transcript)
		out = append(out, o)
	}
	return out
}

func TestThePointerTask(t *testing.T) {
	if PointerTask("s1", 0) != "captured session s1 prompt 0" || IsPlaceholderTask(PointerTask("s1", 0)) {
		t.Fatal("pointer")
	}
	for task, want := range map[string]bool{
		"captured session s1 prompt 0":       true,
		"captured session a.b_c-9 prompt 12": true,
		"captured session ../x prompt 0":     false,
		"captured session * prompt 0":        false,
		"captured session . prompt 0":        false,
		"captured session .. prompt 0":       false,
		"captured session s1 prompt 1234567": false,
		"captured session s1 prompt -1":      false,
		"captured session s1 prompt 0\n":     false,
		"fix the reader":                     false,
		"captured session s1":                false,
	} {
		if _, _, ok := ParsePointer(task); ok != want {
			t.Errorf("%q: %v", task, ok)
		}
	}
	// Python's \d is any decimal digit, and int() reads it.
	if sid, n, ok := ParsePointer("captured session s1 prompt ١٢"); !ok || sid != "s1" || n != 12 {
		t.Fatalf("a digit of another script: %q %d %v", sid, n, ok)
	}
	if sid, n, ok := ParsePointer("captured session s1 prompt 007"); !ok || sid != "s1" || n != 7 {
		t.Fatalf("%q %d %v", sid, n, ok)
	}
}

func TestAPointerResolvesInMemoryFromItsTranscript(t *testing.T) {
	home := t.TempDir()
	copyTranscript(t, filepath.Join(projects(home), "s1.jsonl"))
	for task, want := range map[string]string{
		"captured session s1 prompt 0": "fix the reader page count",
		"captured session s1 prompt 1": "write the tend page",
	} {
		if got, ok := ResolvePointer(home, task); !ok || got != want {
			t.Errorf("%q: %q %v", task, got, ok)
		}
	}
	for _, task := range []string{"captured session s1 prompt 2", "captured session s2 prompt 0",
		"captured session ../x prompt 0", "captured session * prompt 0", "fix the reader"} {
		if got, ok := ResolvePointer(home, task); ok {
			t.Errorf("%q resolved to %q", task, got)
		}
	}
	if _, ok := ResolvePointer("relative/home", "captured session s1 prompt 0"); ok {
		t.Error("a home that is not absolute")
	}
}

func TestSessionTasksGivesEachPromptsPlace(t *testing.T) {
	home := t.TempDir()
	tr := copyTranscript(t, filepath.Join(projects(home), "s1.jsonl"))
	parts := SessionTasks(capRecords(t, tr), home, "s1")
	var got [][2]int
	for _, p := range parts {
		got = append(got, [2]int{p.N, len(p.Records)})
	}
	if want := [][2]int{{0, 2}, {1, 1}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}

func TestATranscriptIsReadOnlyFromItsOwnPlace(t *testing.T) {
	for _, where := range []string{"outside", "link out", "another session", "too big", "a folder"} {
		t.Run(where, func(t *testing.T) {
			home := t.TempDir()
			var tr string
			switch where {
			case "outside":
				tr = copyTranscript(t, filepath.Join(home, "elsewhere", "s1.jsonl"))
			case "link out":
				real := copyTranscript(t, filepath.Join(home, "elsewhere", "s1.jsonl"))
				tr = filepath.Join(projects(home), "s1.jsonl")
				if err := os.MkdirAll(projects(home), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, tr); err != nil {
					t.Fatal(err)
				}
			case "another session":
				tr = copyTranscript(t, filepath.Join(projects(home), "s2.jsonl"))
			case "too big":
				// A sparse file one byte over the cap: nothing is read.
				tr = copyTranscript(t, filepath.Join(projects(home), "s1.jsonl"))
				if err := os.Truncate(tr, 256<<20+1); err != nil {
					t.Fatal(err)
				}
			case "a folder":
				tr = filepath.Join(projects(home), "s1.jsonl")
				if err := os.MkdirAll(tr, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if parts := SessionTasks(capRecords(t, tr), home, "s1"); parts != nil {
				t.Fatalf("cut: %+v", parts)
			}
			if got, ok := ResolvePointer(home, "captured session s1 prompt 0"); ok {
				t.Fatalf("resolved: %q", got)
			}
		})
	}
}

func TestTranscriptOKNamesOnlyAPlainSession(t *testing.T) {
	home := t.TempDir()
	for _, sid := range []string{".", "..", "", "a/b", string(make([]byte, 129))} {
		if _, ok := TranscriptOK(home, filepath.Join(projects(home), sid+".jsonl"), sid); ok {
			t.Errorf("%q", sid)
		}
	}
	tr := copyTranscript(t, filepath.Join(projects(home), "s1.jsonl"))
	if real, ok := TranscriptOK(home, tr, "s1"); !ok || real != tr {
		t.Fatalf("%q %v", real, ok)
	}
}

// Transcripts are taken in pathlib's order, by parts: "-w/s1" before
// "-w-x/s1", which a plain string sort reverses.
func TestTheFirstTranscriptInPathOrderDecides(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".claude", "projects")
	for dir, prompt := range map[string]string{"-w": "the first", "-w-x": "the second"} {
		p := filepath.Join(root, dir, "s1.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		row := `{"type":"user","timestamp":"2026-11-14T10:00:00Z","message":{"content":"` + prompt + `"}}` + "\n"
		if err := os.WriteFile(p, []byte(row), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := ResolvePointer(home, "captured session s1 prompt 0"); !ok || got != "the first" {
		t.Fatalf("%q %v", got, ok)
	}
	if got := PromptIndex(home); got["the first"] != "captured session s1 prompt 0" || len(got) != 2 {
		t.Fatalf("%v", got)
	}
}
