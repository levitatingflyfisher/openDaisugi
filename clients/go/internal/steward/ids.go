package steward

import (
	"regexp"
	"strings"
)

// Kinds of id (S21).
const (
	KindCommit = "commit"
	KindCmd    = "cmd"
	KindBoard  = "board"
	KindThread = "thread"
	KindRuling = "ruling"
)

// ID is one id found in a text.
type ID struct {
	Kind string
	Text string
}

var (
	cmdPat    = regexp.MustCompile(`\bcmd-[0-9a-f]{16}\b`)
	boardPat  = regexp.MustCompile(`\bboard-[0-9]{4}\b`)
	threadPat = regexp.MustCompile(`\bth-[1-9][0-9]{0,8}\b`)
	commitPat = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	quotePat  = regexp.MustCompile(`"([^"\n]{8,300})"|“([^”\n]{8,300})”`)
)

// blankCmd hides cmd ids, so their hex is not read as a commit id.
func blankCmd(s string) string {
	return cmdPat.ReplaceAllStringFunc(s, func(m string) string { return strings.Repeat(" ", len(m)) })
}

// quotes are the quoted texts in s, inner text only.
func quotes(s string) []string {
	var out []string
	for _, m := range quotePat.FindAllStringSubmatch(s, -1) {
		q := m[1]
		if q == "" {
			q = m[2]
		}
		out = append(out, q)
	}
	return out
}

// ExtractIDs is every id in text (S21), each once, in the order of kinds
// then of first appearance.
func ExtractIDs(text string) []ID {
	var out []ID
	seen := map[ID]bool{}
	add := func(kind string, list []string) {
		for _, s := range list {
			id := ID{kind, s}
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	add(KindCommit, commitPat.FindAllString(blankCmd(text), -1))
	add(KindCmd, cmdPat.FindAllString(text, -1))
	add(KindBoard, boardPat.FindAllString(text, -1))
	add(KindThread, threadPat.FindAllString(text, -1))
	add(KindRuling, quotes(text))
	return out
}

// normQuote is a quote compared without case and runs of spaces.
func normQuote(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// heldIn is the form in which text holds id (S22), or "".
func heldIn(text string, id ID) string {
	switch id.Kind {
	case KindCommit:
		for _, w := range commitPat.FindAllString(blankCmd(text), -1) {
			if strings.HasPrefix(w, id.Text) || strings.HasPrefix(id.Text, w) {
				return w
			}
		}
	case KindRuling:
		want := normQuote(id.Text)
		for _, m := range quotePat.FindAllStringSubmatch(text, -1) {
			q := m[1] + m[2]
			if n := normQuote(q); want != "" && n != "" && (strings.Contains(n, want) || strings.Contains(want, n)) {
				return m[0]
			}
		}
	default:
		pat := cmdPat
		switch id.Kind {
		case KindBoard:
			pat = boardPat
		case KindThread:
			pat = threadPat
		}
		for _, w := range pat.FindAllString(text, -1) {
			if w == id.Text {
				return w
			}
		}
	}
	return ""
}

// Held is one id of the event that a thread or a note holds.
type Held struct {
	ID     ID
	Form   string // the id as the holder has it
	Holder string // th-N or n-N
}

// threadHolds is the form in which a thread holds id, or "".
func threadHolds(t Thread, id ID) string {
	if id.Kind == KindThread && id.Text == t.Name() {
		return id.Text
	}
	for _, r := range t.Refs {
		if f := heldIn(r, id); f != "" {
			return f
		}
	}
	return ""
}
