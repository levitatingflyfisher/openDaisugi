package steward

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"unicode/utf8"
)

// note-open (S35, L20): the live call opens one memory file's body on
// demand, since a file's why and how-to-apply lines are where the owner's
// sense lives and the turn has no room for them all. It only reads: it
// opens the file read only and writes, makes and locks nothing.

// NoteOpenMax is the most of a memory file note-open prints.
const NoteOpenMax = 8 << 10

var noteNamePat = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ErrNoteName is a name note-open refuses.
var ErrNoteName = errors.New("a memory file name is 1 to 128 of A-Z, a-z, 0-9, '.', '_' and '-', not '.' or '..', and names the file without .md")

// ErrNoNote is a name with no memory file.
var ErrNoNote = errors.New("no such memory file")

// ValidNoteName says whether name may be opened: a plain name, never a
// path, '.' or '..'.
func ValidNoteName(name string) bool {
	return noteNamePat.MatchString(name) && name != "." && name != ".." && name[0] != '-'
}

// NoteOpen is the text of <dir>/<name>.md, at most NoteOpenMax bytes. A
// longer file is cut at a whole character and ends with the line
// "cut at 8 KiB of N bytes". Only a regular file is opened; a link, a
// folder or a missing file is ErrNoNote.
func NoteOpen(dir, name string) (string, error) {
	if !ValidNoteName(name) {
		return "", ErrNoteName
	}
	path := filepath.Join(dir, name+".md")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s", ErrNoNote, path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fst, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(st, fst) {
		return "", fmt.Errorf("%w: %s changed while it was opened", ErrNoNote, path)
	}
	buf, err := io.ReadAll(io.LimitReader(f, NoteOpenMax+1))
	if err != nil {
		return "", err
	}
	if len(buf) <= NoteOpenMax {
		return string(buf), nil
	}
	n := NoteOpenMax
	for n > 0 && !utf8.RuneStart(buf[n]) {
		n--
	}
	size := max(fst.Size(), int64(len(buf)))
	return fmt.Sprintf("%s\ncut at 8 KiB of %d bytes\n", buf[:n], size), nil
}
