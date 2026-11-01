package steward

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ImportNote is one line of a notes import file (S12a): a fact and the
// memory file it came from.
type ImportNote struct {
	Text   string `json:"text"`
	Source string `json:"source"`
}

// ParseNoteImport reads a notes import file, one JSON object a line
// ({"text": ..., "source": ...}); a blank line is passed over. It checks
// every line and returns every problem, each naming its line: a line that
// is not such an object, an empty text, a text over MaxNoteBytes (L11),
// or a source that is not a memory file name (note-open's rule). A file
// with any problem is to be refused whole.
func ParseNoteImport(r io.Reader) ([]ImportNote, []string) {
	var out []ImportNote
	var problems []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var in ImportNote
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil || dec.More() {
			problems = append(problems, fmt.Sprintf("line %d: not one {\"text\", \"source\"} object", n))
			continue
		}
		switch {
		case strings.TrimSpace(in.Text) == "":
			problems = append(problems, fmt.Sprintf("line %d: the text is empty", n))
		case len(in.Text) > MaxNoteBytes:
			problems = append(problems, fmt.Sprintf("line %d: %d bytes; a note is at most %d bytes", n, len(in.Text), MaxNoteBytes))
		case !ValidNoteName(in.Source):
			problems = append(problems, fmt.Sprintf("line %d: the source %q is not a memory file name", n, in.Source))
		default:
			out = append(out, in)
		}
	}
	if err := sc.Err(); err != nil {
		problems = append(problems, "the file does not read: "+err.Error())
	}
	return out, problems
}

// ImportNotes adds each note with its source, in one transaction, and
// names no event (event 0). A note whose text and source are stored
// already is counted in dup and not added again.
func (s *Store) ImportNotes(ns []ImportNote) (added, dup int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	at := s.now()
	for _, n := range ns {
		var k int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM notes WHERE source = ? AND text = ?`, n.Source, n.Text).Scan(&k); err != nil {
			return 0, 0, err
		}
		if k > 0 {
			dup++
			continue
		}
		if _, err := tx.Exec(`INSERT INTO notes (event_id, text, created_at, source) VALUES (0, ?, ?, ?)`,
			n.Text, at, n.Source); err != nil {
			return 0, 0, err
		}
		added++
	}
	return added, dup, tx.Commit()
}
