package steward

import (
	"path/filepath"
	"strings"
	"testing"
)

// S12a: notes import checks the whole file before it writes anything;
// a note over 280 bytes (L11), a source that is not a memory file name,
// an unknown key or a line that is not JSON refuses the file, with every
// bad line named.
func TestImportNotesChecksTheWholeFileFirst(t *testing.T) {
	s, _ := newStore(t)
	ok := strings.Repeat("é", 140) // 280 bytes
	bad := `{"text": "fine", "source": "owner-voice"}
{"text": "` + ok + `x", "source": "owner-voice"}
{"text": "fine", "source": "../outside"}
{"text": "fine", "source": "owner-voice", "extra": 1}
not json
{"text": "", "source": "owner-voice"}
{"text": "fine"}
`
	_, problems := ParseNoteImport(strings.NewReader(bad))
	for _, want := range []string{"line 2", "280", "line 3", "line 4", "line 5", "line 6", "line 7"} {
		if !strings.Contains(strings.Join(problems, "\n"), want) {
			t.Fatalf("no %q in %v", want, problems)
		}
	}
	if len(problems) != 6 {
		t.Fatalf("%d problems: %v", len(problems), problems)
	}
	if notes, _ := s.Notes(); len(notes) != 0 {
		t.Fatalf("a refused file wrote %v", notes)
	}
	good := `{"text": "` + ok + `", "source": "owner-voice"}

{"text": "write plainly", "source": "owner-voice"}
{"text": "write plainly", "source": "owner-voice"}
{"text": "write plainly", "source": "plain-words"}
`
	ns, problems := ParseNoteImport(strings.NewReader(good))
	if len(problems) != 0 || len(ns) != 4 {
		t.Fatalf("%v %v", ns, problems)
	}
	added, dup, err := s.ImportNotes(ns)
	if err != nil || added != 3 || dup != 1 {
		t.Fatalf("first import: %d added, %d dup, %v", added, dup, err)
	}
	added, dup, err = s.ImportNotes(ns)
	if err != nil || added != 0 || dup != 4 {
		t.Fatalf("second import: %d added, %d dup, %v", added, dup, err)
	}
	notes, _ := s.Notes()
	if len(notes) != 3 {
		t.Fatalf("notes %+v", notes)
	}
	for _, n := range notes {
		if n.Source == "" || n.EventID != 0 {
			t.Fatalf("an imported note keeps its source and names no event: %+v", n)
		}
	}
	// The turn names the source, so the call knows which file to open.
	if line := noteLine(notes[0]); !strings.Contains(line, "(file: plain-words)") {
		t.Fatalf("note line %q", line)
	}
}

// The source column is added to a store made before it, and the notes
// already there keep their text with no source.
func TestAnOldStoreGetsTheSourceColumn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "steward.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE notes; CREATE TABLE notes (id INTEGER PRIMARY KEY AUTOINCREMENT,
		event_id INTEGER NOT NULL, text TEXT NOT NULL, created_at TEXT NOT NULL);
		INSERT INTO notes (event_id, text, created_at) VALUES (4, 'an old note', 'x')`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	notes, err := s.Notes()
	if err != nil || len(notes) != 1 || notes[0].Text != "an old note" || notes[0].Source != "" {
		t.Fatalf("%+v %v", notes, err)
	}
	if line := noteLine(notes[0]); strings.Contains(line, "file:") {
		t.Fatalf("a note with no source names none: %q", line)
	}
}
