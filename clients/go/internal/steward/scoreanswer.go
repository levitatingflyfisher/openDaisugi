package steward

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// The shape exam's answer score (S37). ScoreTurn scores a turn's sections;
// a plain answer is scored on what it asserts:
//   - an id the question already gave is no prediction;
//   - a quote is evidence, not an id;
//   - a sentence marked as context (contextPat) asserts nothing, so a key
//     word only mentioned there is not credited and an id named there is
//     no claim;
//   - the key's also list holds ids that are right but not asked for;
//   - an id that holds an expected text (board-0168 for "0168") is that hit;
//   - the write-back line (<pando-line>) is not the plain answer.

var (
	pandoLinePat = regexp.MustCompile(`(?s)<pando-line>.*?</pando-line>`)
	sentencePat  = regexp.MustCompile(`[.!?]\s+|\n+`)
	contextPat   = regexp.MustCompile(`(?i)\b(mention|mentions|mentioned|later|older|other|earlier|nearest|closest)\b`)
)

// asserted is answer's sentences that are not marked as context, joined by
// newlines, with the write-back line left out.
func asserted(answer string) string {
	var keep []string
	for _, s := range sentencePat.Split(pandoLinePat.ReplaceAllString(answer, " "), -1) {
		if strings.TrimSpace(s) != "" && !contextPat.MatchString(s) {
			keep = append(keep, s)
		}
	}
	return strings.Join(keep, "\n")
}

// ScoreAnswer scores a shape answer to question against want, with also the
// ids that are right but not asked for, and roster the lead names (S37).
// Every extra id counts against precision.
func ScoreAnswer(question, answer string, want, also, roster []string) TurnScore {
	return ScoreAnswerIn(question, answer, want, also, roster, nil)
}

// ScoreAnswerIn is ScoreAnswer with a record check (S37a): an extra id
// counts against precision only when it is wrong, that is not in the
// record, or the same kind as a key item the answer missed (it filled the
// asked slot wrongly). A true extra beside a right answer is context and
// costs nothing. A nil inRecord counts every extra.
func ScoreAnswerIn(question, answer string, want, also, roster []string, inRecord func(string) bool) TurnScore {
	text := asserted(answer)
	ros := map[string]bool{}
	for _, r := range roster {
		ros[r] = true
	}
	skip := map[string]bool{}
	for _, id := range ExtractIDs(question) {
		skip[id.Text] = true
	}
	for _, a := range also {
		skip[a] = true
	}
	// Each predicted id once, by kind; quotes are not ids.
	pred := map[string]map[string]bool{}
	put := func(kind, s string) {
		if skip[s] {
			return
		}
		if pred[kind] == nil {
			pred[kind] = map[string]bool{}
		}
		pred[kind][s] = true
	}
	for _, id := range ExtractIDs(text) {
		switch id.Kind {
		case KindCommit, KindCmd, KindBoard:
			put(id.Kind, id.Text)
		}
	}
	lower := strings.ToLower(text)
	for r := range ros {
		if hasName(lower, strings.ToLower(r)) && !strings.Contains(strings.ToLower(question), strings.ToLower(r)) {
			put(KindName, r)
		}
	}
	sc := TurnScore{ByKind: map[string]Scored{}}
	seen := map[string]bool{}
	for _, w := range want {
		if seen[w] {
			continue
		}
		seen[w] = true
		k := wantKind(w, ros)
		s := sc.ByKind[k]
		s.Expected++
		switch {
		case k == KindRuling:
			// An expected quote is found by its words, like a text.
			if strings.Contains(strings.ToLower(text), strings.ToLower(strings.Trim(w, `"`))) {
				s.TP++
				s.Predicted++
			}
		case k == KindText:
			if strings.Contains(text, w) {
				s.TP++
				s.Predicted++
				// The id that holds it is this hit, not a second claim.
				for kind, set := range pred {
					for x := range set {
						if strings.Contains(x, w) {
							delete(pred[kind], x)
						}
					}
				}
			}
		case pred[k][w]:
			s.TP++
		}
		sc.ByKind[k] = s
	}
	// A key item's kind the answer missed: an extra of that kind filled
	// the asked slot.
	missed := map[string]bool{}
	hit := map[string]bool{}
	for _, w := range want {
		k := wantKind(w, ros)
		if k == KindText || k == KindRuling {
			if strings.Contains(strings.ToLower(text), strings.ToLower(strings.Trim(w, `"`))) {
				continue
			}
		} else if pred[k][w] {
			hit[w] = true
			continue
		}
		missed[k] = true
	}
	for k, set := range pred {
		s := sc.ByKind[k]
		for x := range set {
			if hit[x] || inRecord == nil || missed[k] || !inRecord(x) {
				s.Predicted++
			}
		}
		sc.ByKind[k] = s
	}
	var out TurnScore
	out.Add(sc)
	return out
}

// Rescore scores a saved report's answers again against qs, matched by
// question text, with no call: the same results, scores and pools, the
// costs and zooms kept.
func Rescore(rep ShapeReport, qs []ShapeQuestion, roster []string, inRecord func(string) bool) (ShapeReport, error) {
	byQ := map[string]ShapeQuestion{}
	for _, q := range qs {
		byQ[q.Q] = q
	}
	out := ShapeReport{Prices: rep.Prices, ByKind: map[string]ShapePool{}, Stopped: rep.Stopped}
	var all ShapePool
	for _, r := range rep.Results {
		q, ok := byQ[r.Q]
		if !ok {
			return out, fmt.Errorf("the set has no question %q", r.Q)
		}
		r.Expect = q.Expect
		r.Score = ScoreAnswerIn(r.Q, r.Answer, q.Expect, q.Also, roster, inRecord)
		out.Results = append(out.Results, r)
		pool := out.ByKind[r.Kind]
		pool.add(r, rep.Prices)
		out.ByKind[r.Kind] = pool
		all.add(r, rep.Prices)
	}
	out.All = all
	return out, nil
}

// Print writes the report's pooled lines: each kind, then all.
func (r ShapeReport) Print(w io.Writer) {
	kinds := make([]string, 0, len(r.ByKind))
	for k := range r.ByKind {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		fmt.Fprint(w, r.ByKind[k].line(k))
	}
	fmt.Fprint(w, r.All.line("all"))
}
