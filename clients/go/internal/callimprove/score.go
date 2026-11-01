package callimprove

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"

	"daisugi-verify/allotment"
	"daisugi-verify/pando"
)

// The step's own check (ADR-0036, point 3).
//
// Structured: the answer is a tool call, or its text is JSON (an object
// or an array, in a code fence or not). The replay must give the same
// value: the same tool names and arguments, the same fields. Each leaf is
// an item, "path=value", so that precision and recall say how near a miss
// was.
//
// Prose: the items are the ids, dates and numbers the stored answer
// names, read as the Pando trial reads them. A replay passes when it
// keeps at least ProseRecall of them, at least ProsePrecision of its own
// are the stored answer's, and its length is between half and twice the
// stored answer's. Prose is weaker than structured output: a summary
// that keeps every id can still say something else. This is the honest
// limit the ADR names.

// The prose bars for one call.
const (
	ProseRecall    = 0.9
	ProsePrecision = 0.8
	ProseMinLength = 0.5
	ProseMaxLength = 2.0
)

// Kinds of step.
const (
	Structured = "structured"
	Prose      = "prose"
)

// stripFence takes a code fence off a text, when the whole text is one.
func stripFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") || !strings.HasSuffix(s, "```") || len(s) < 6 {
		return s
	}
	s = strings.TrimSuffix(s, "```")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return ""
}

// jsonValue reads a text as a JSON object or array.
func jsonValue(s string) (any, bool) {
	s = stripFence(s)
	if s == "" || (s[0] != '{' && s[0] != '[') {
		return nil, false
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil || d.More() {
		return nil, false
	}
	return v, true
}

// kindOf is the kind of a stored answer.
func kindOf(a allotment.Answer) string {
	if len(a.ToolCalls) > 0 {
		return Structured
	}
	if _, ok := jsonValue(a.Output); ok {
		return Structured
	}
	return Prose
}

// structured is an answer as one value: its tool calls (arguments read
// as JSON where they are), and its text.
func structured(a allotment.Answer) any {
	var tools []any
	for _, t := range a.ToolCalls {
		var args any = t.Arguments
		if v, ok := jsonValue(t.Arguments); ok {
			args = v
		}
		tools = append(tools, map[string]any{"name": t.Name, "arguments": args})
	}
	var text any
	if v, ok := jsonValue(a.Output); ok {
		text = v
	} else if s := strings.TrimSpace(a.Output); s != "" {
		text = s
	}
	return map[string]any{"tools": tools, "text": text}
}

// leaves is the "path=value" items of a value.
func leaves(v any, path string, out map[string]int) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			leaves(x[k], path+"."+k, out)
		}
	case []any:
		for i, y := range x {
			leaves(y, fmt.Sprintf("%s[%d]", path, i), out)
		}
	case nil:
	default:
		b, _ := json.Marshal(x)
		out[path+"="+string(b)]++
	}
}

// match is how one replay compares with what was expected.
type match struct {
	Pass bool
	// Want and Got are the items of each; Kept is those in both.
	Want, Got, Kept int
}

func overlap(want, got map[string]int) int {
	n := 0
	for k, c := range want {
		n += min(c, got[k])
	}
	return n
}

func total(m map[string]int) int {
	n := 0
	for _, c := range m {
		n += c
	}
	return n
}

// compare holds a replay against what was expected, by the step's kind.
func compare(kind string, want, got allotment.Answer) match {
	if kind == Structured {
		w, g := structured(want), structured(got)
		wi, gi := map[string]int{}, map[string]int{}
		leaves(w, "", wi)
		leaves(g, "", gi)
		return match{Pass: jsonEqual(w, g), Want: total(wi), Got: total(gi), Kept: overlap(wi, gi)}
	}
	wf, gf := map[string]int{}, map[string]int{}
	for k := range pando.KeptFacts(want.Output) {
		wf[k] = 1
	}
	for k := range pando.KeptFacts(got.Output) {
		gf[k] = 1
	}
	m := match{Want: total(wf), Got: total(gf), Kept: overlap(wf, gf)}
	recall, precision := 1.0, 1.0
	if m.Want > 0 {
		recall = float64(m.Kept) / float64(m.Want)
	}
	if m.Got > 0 {
		precision = float64(m.Kept) / float64(m.Got)
	}
	wl, gl := utf8.RuneCountInString(strings.TrimSpace(want.Output)), utf8.RuneCountInString(strings.TrimSpace(got.Output))
	ratio := 1.0
	if wl > 0 {
		ratio = float64(gl) / float64(wl)
	} else if gl > 0 {
		ratio = ProseMaxLength + 1
	}
	m.Pass = gl > 0 && recall >= ProseRecall && precision >= ProsePrecision && ratio >= ProseMinLength && ratio <= ProseMaxLength
	return m
}

// jsonEqual compares two values as JSON: numbers by their text.
func jsonEqual(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	if err1 != nil || err2 != nil {
		return false
	}
	var u, v any
	if json.Unmarshal(x, &u) != nil || json.Unmarshal(y, &v) != nil {
		return bytes.Equal(x, y)
	}
	return reflect.DeepEqual(u, v)
}
