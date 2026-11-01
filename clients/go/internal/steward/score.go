package steward

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Scored is the exact-id score of one reply (S34).
type Scored struct {
	TP, Predicted, Expected int
	Precision, Recall, F1   float64
}

// Score is the precision, recall and F1 of the exact ids in reply against
// the expected strings. The reply's ids are those of S21; a quoted ruling
// counts with its quotes. Only an exact string counts: a short commit id
// is not its long form.
func Score(reply string, expected []string) Scored {
	pred := map[string]bool{}
	for _, id := range ExtractIDs(reply) {
		s := id.Text
		if id.Kind == KindRuling {
			s = `"` + s + `"`
		}
		pred[s] = true
	}
	want := map[string]bool{}
	for _, e := range expected {
		want[e] = true
	}
	sc := Scored{Predicted: len(pred), Expected: len(want)}
	for e := range want {
		if pred[e] {
			sc.TP++
		}
	}
	sc.rates()
	return sc
}

// Kinds a turn is scored by, besides the ids of S21 (S34a).
const (
	KindName = "name" // a lead's name, from the roster
	KindText = "text" // any other expected string, counted by containment
)

// ScoredKinds are the kinds ScoreTurn reports, in order.
var ScoredKinds = []string{KindCommit, KindCmd, KindBoard, KindRuling, KindName, KindText}

// TurnScore is the score of the per-event part of a turn, overall and by
// kind (S34a).
type TurnScore struct {
	All    Scored
	ByKind map[string]Scored
}

func (s *Scored) rates() {
	s.Precision, s.Recall, s.F1 = 1, 1, 0
	if s.Predicted > 0 {
		s.Precision = float64(s.TP) / float64(s.Predicted)
	} else if s.Expected > 0 {
		s.Precision = 0
	}
	if s.Expected > 0 {
		s.Recall = float64(s.TP) / float64(s.Expected)
	}
	if s.Precision+s.Recall > 0 {
		s.F1 = 2 * s.Precision * s.Recall / (s.Precision + s.Recall)
	}
}

// Add pools b into s: the counts add, the rates are computed again.
func (s *TurnScore) Add(b TurnScore) {
	if s.ByKind == nil {
		s.ByKind = map[string]Scored{}
	}
	s.All = Scored{}
	for _, k := range ScoredKinds {
		a, x := s.ByKind[k], b.ByKind[k]
		a.TP, a.Predicted, a.Expected = a.TP+x.TP, a.Predicted+x.Predicted, a.Expected+x.Expected
		a.rates()
		s.ByKind[k] = a
		s.All.TP, s.All.Predicted, s.All.Expected = s.All.TP+a.TP, s.All.Predicted+a.Predicted, s.All.Expected+a.Expected
	}
	s.All.rates()
}

// wantKind is the kind of an expected string.
func wantKind(w string, roster map[string]bool) string {
	full := func(p interface{ FindString(string) string }) bool { return p.FindString(w) == w }
	switch {
	case len(w) >= 10 && strings.HasPrefix(w, `"`) && strings.HasSuffix(w, `"`):
		return KindRuling
	case full(cmdPat):
		return KindCmd
	case full(boardPat):
		return KindBoard
	case full(commitPat):
		return KindCommit
	case roster[w]:
		return KindName
	}
	return KindText
}

// hasName is whether lowered text holds name as a whole name: not inside
// a longer run of letters, digits and hyphens ("lead-b" is not in
// "lead-bx"), so a hyphenated lead name is found whole.
func hasName(text, name string) bool {
	part := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' }
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(name)
		before, after := ' ', ' '
		if i > 0 {
			before, _ = utf8.DecodeLastRuneInString(text[:i])
		}
		if end < len(text) {
			after, _ = utf8.DecodeRuneInString(text[end:])
		}
		if !part(before) && !part(after) {
			return true
		}
		from = i + 1
	}
}

// wordsOf is the lowered words of letters and digits in s.
func wordsOf(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		out[w] = true
	}
	return out
}

// ScoreTurn scores text, the per-event sections of a turn (the ledger and
// the notes), against the strings the event needs (S34a). Each expected
// string has a kind: a commit, cmd or board id, a quoted ruling, a name
// from roster, or else a text. Every id, quoted ruling and roster name in
// text that is not expected counts against precision; a text counts only
// when it is there. The sender's name is in the event already: it is
// never counted. Thread and note labels (th-N, n-N) are line labels, not
// scored.
func ScoreTurn(text string, want []string, roster []string, sender string) TurnScore {
	ros := map[string]bool{}
	for _, r := range roster {
		if r != sender {
			ros[r] = true
		}
	}
	pred := map[string]map[string]bool{}
	put := func(kind, s string) {
		if pred[kind] == nil {
			pred[kind] = map[string]bool{}
		}
		pred[kind][s] = true
	}
	for _, id := range ExtractIDs(text) {
		switch id.Kind {
		case KindRuling:
			put(KindRuling, `"`+id.Text+`"`)
		case KindCommit, KindCmd, KindBoard:
			put(id.Kind, id.Text)
		}
	}
	lower := strings.ToLower(text)
	for r := range ros {
		if hasName(lower, strings.ToLower(r)) {
			put(KindName, r)
		}
	}
	sc := TurnScore{ByKind: map[string]Scored{}}
	seen := map[string]bool{}
	for _, w := range want {
		if seen[w] || w == sender {
			continue
		}
		seen[w] = true
		k := wantKind(w, ros)
		s := sc.ByKind[k]
		s.Expected++
		if k == KindText {
			if strings.Contains(text, w) {
				s.TP++
				s.Predicted++
			}
		} else if pred[k][w] {
			s.TP++
		}
		sc.ByKind[k] = s
	}
	for k, set := range pred {
		s := sc.ByKind[k]
		s.Predicted += len(set)
		sc.ByKind[k] = s
	}
	var out TurnScore
	out.Add(sc)
	return out
}
