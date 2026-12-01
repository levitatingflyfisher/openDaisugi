package callimprove

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"daisugi-verify/allotment"
)

// A variant is a stored call with its data changed the way the template
// hash masks it (ADR-0036, point 3: the renumbered variants of CPU-ARC).
// In the user text, each number has its digits turned, each hex id and
// UUID its hex characters turned (a digit stays a digit and a letter a
// letter), and each double-quoted run its letters and digits turned. The
// template hash of the variant is the stored call's.
//
// A variant's expected answer is what the group's own model answers to it
// (LabelVariant), as CPU-ARC labels its variants. The stored answer with
// the same tokens swapped is no label: it is wrong for a step that
// computes ("12 parts in boxes of 5" is 3 boxes, and swapping the digits
// leaves the 3), and it passes a script that copies a number by chance.
//
// A token that every call of the group carries is not data: it is part
// of the prompt ("in 3 lines"), and it is left as it is. The system text
// is never changed, for the same reason.

var (
	quotedRe = regexp.MustCompile(`"[^"\n]{0,400}"|“[^”\n]{0,400}”`)
	uuidRe   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	hexRe    = regexp.MustCompile(`(?i)\b(?:0x)?[0-9a-f]{6,}\b`)
	numRe    = regexp.MustCompile(`\d+(?:[.,]\d+)*`)
)

// span is one token of a text: [a, b) and whether it is a quoted run.
type span struct {
	a, b   int
	quoted bool
}

// hexID reports whether a hex run is one the template masks: a digit and
// a letter, after any 0x.
func hexID(h string) bool {
	h = strings.ToLower(h)
	h = strings.TrimPrefix(h, "0x")
	return strings.ContainsAny(h, "0123456789") && strings.ContainsAny(h, "abcdef")
}

// tokens is the tokens of s in the template mask's order: quoted runs,
// UUIDs, hex ids, numbers. A later kind never overlaps an earlier one.
func tokens(s string) []span { return tokensOf(s, true) }

// tokensOf is tokens, with or without the quoted runs. An answer is read
// without them: its JSON strings would hide the ids inside.
func tokensOf(s string, withQuoted bool) []span {
	var out []span
	free := func(a, b int) bool {
		for _, t := range out {
			if a < t.b && t.a < b {
				return false
			}
		}
		return true
	}
	if withQuoted {
		for _, ix := range quotedRe.FindAllStringIndex(s, -1) {
			out = append(out, span{ix[0], ix[1], true})
		}
	}
	for _, ix := range uuidRe.FindAllStringIndex(s, -1) {
		if free(ix[0], ix[1]) {
			out = append(out, span{ix[0], ix[1], false})
		}
	}
	for _, ix := range hexRe.FindAllStringIndex(s, -1) {
		if hexID(s[ix[0]:ix[1]]) && free(ix[0], ix[1]) {
			out = append(out, span{ix[0], ix[1], false})
		}
	}
	for _, ix := range numRe.FindAllStringIndex(s, -1) {
		if free(ix[0], ix[1]) {
			out = append(out, span{ix[0], ix[1], false})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].a < out[j].a })
	return out
}

// turn changes one token: digits by seven, hex letters by three within
// a to f, other letters by thirteen, case kept. A 0x stays.
func turn(tok string, hexLetters bool) string {
	var b strings.Builder
	rest := tok
	if hexLetters && (strings.HasPrefix(tok, "0x") || strings.HasPrefix(tok, "0X")) {
		b.WriteString(tok[:2])
		rest = tok[2:]
	}
	for _, c := range rest {
		switch {
		case c >= '0' && c <= '9':
			c = '0' + (c-'0'+7)%10
		case hexLetters && c >= 'a' && c <= 'f':
			c = 'a' + (c-'a'+3)%6
		case hexLetters && c >= 'A' && c <= 'F':
			c = 'A' + (c-'A'+3)%6
		case !hexLetters && c >= 'a' && c <= 'z':
			c = 'a' + (c-'a'+13)%26
		case !hexLetters && c >= 'A' && c <= 'Z':
			c = 'A' + (c-'A'+13)%26
		}
		b.WriteRune(c)
	}
	return b.String()
}

// tokenTexts is the set of token texts of s, quoted runs without their
// quotes.
func tokenTexts(s string) map[string]bool {
	out := map[string]bool{}
	for _, t := range tokens(s) {
		out[inner(s[t.a:t.b], t.quoted)] = true
	}
	return out
}

func inner(tok string, quoted bool) string {
	if !quoted {
		return tok
	}
	r := []rune(tok)
	return string(r[1 : len(r)-1])
}

// changer builds a variant's token map from the user text.
type changer struct {
	keep map[string]bool
	// to maps a token (a quoted run's inner text) to its variant.
	to map[string]string
}

func (c *changer) change(s string) string {
	var b strings.Builder
	last := 0
	for _, t := range tokens(s) {
		tok := s[t.a:t.b]
		key := inner(tok, t.quoted)
		b.WriteString(s[last:t.a])
		last = t.b
		if c.keep[key] {
			b.WriteString(tok)
			continue
		}
		nv, ok := c.to[key]
		if !ok {
			nv = turn(key, !t.quoted)
			c.to[key] = nv
		}
		if t.quoted {
			r := []rune(tok)
			b.WriteString(string(r[0]) + nv + string(r[len(r)-1]))
		} else {
			b.WriteString(nv)
		}
	}
	b.WriteString(s[last:])
	return b.String()
}

// userTexts calls f on every user text of a request, in place: the user
// messages (a string or the text of each part), "prompt", and "input" (a
// string, or the user items' text). The fields are those the template
// hash reads as user text.
func userTexts(m map[string]any, f func(string) string) {
	text := func(v any) any {
		switch x := v.(type) {
		case string:
			return f(x)
		case []any:
			for i, p := range x {
				switch y := p.(type) {
				case string:
					x[i] = f(y)
				case map[string]any:
					if t, ok := y["text"].(string); ok {
						y["text"] = f(t)
					}
				}
			}
		}
		return v
	}
	if _, ok := m["prompt"]; ok {
		m["prompt"] = text(m["prompt"])
	}
	if msgs, ok := m["messages"].([]any); ok {
		for _, x := range msgs {
			if msg, ok := x.(map[string]any); ok && msg["role"] == "user" {
				msg["content"] = text(msg["content"])
			}
		}
	}
	switch in := m["input"].(type) {
	case string:
		m["input"] = f(in)
	case []any:
		for i, x := range in {
			switch item := x.(type) {
			case string:
				in[i] = f(item)
			case map[string]any:
				role, _ := item["role"].(string)
				if role == "" || role == "user" {
					if c, ok := item["content"]; ok {
						item["content"] = text(c)
					} else if t, ok := item["text"].(string); ok {
						item["text"] = f(t)
					}
				}
			}
		}
	}
}

// decode reads a request as JSON with its numbers kept as written.
func decode(body []byte) (map[string]any, bool) {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var m map[string]any
	if d.Decode(&m) != nil || m == nil {
		return nil, false
	}
	return m, true
}

func encode(m map[string]any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(m) != nil {
		return nil
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

// userTokenTexts is the token texts of a request's user text.
func userTokenTexts(body []byte) map[string]bool {
	out := map[string]bool{}
	m, ok := decode(body)
	if !ok {
		return out
	}
	userTexts(m, func(s string) string {
		for k := range tokenTexts(s) {
			out[k] = true
		}
		return s
	})
	return out
}

// sharedTokens is the token texts every request carries.
func sharedTokens(bodies [][]byte) map[string]bool {
	var shared map[string]bool
	for _, b := range bodies {
		t := userTokenTexts(b)
		if shared == nil {
			shared = t
			continue
		}
		for k := range shared {
			if !t[k] {
				delete(shared, k)
			}
		}
	}
	if shared == nil {
		shared = map[string]bool{}
	}
	return shared
}

// variantOf is the variant of a stored request. ok is false when the
// user text has no token to change, or when the variant's template hash
// is not the stored call's (a change the mask does not hide): such a call
// gives no variant.
func variantOf(body []byte, keep map[string]bool) ([]byte, bool) {
	m, ok := decode(body)
	if !ok {
		return nil, false
	}
	c := &changer{keep: keep, to: map[string]string{}}
	userTexts(m, c.change)
	if len(c.to) == 0 {
		return nil, false
	}
	out := encode(m)
	if out == nil || allotment.TemplateHash(out) != allotment.TemplateHash(body) {
		return nil, false
	}
	return out, true
}

// ErrNoLabel is the error LabelVariant wraps when the group's own model
// gave no answer to a variant.
var ErrNoLabel = errors.New("the group's own model gave no answer")

// LabelVariant builds the variant of a stored request and asks the
// group's own model, through oracle, for its answer: the variant's
// expected answer. The request goes as the variant stands, its model
// unchanged. ok is false when no variant can be made. An error wraps
// ErrNoLabel when the model gave no usable answer, and is the context's
// error when that ended.
func LabelVariant(ctx context.Context, oracle Replayer, route string, body []byte, keep map[string]bool) (vb []byte, want allotment.Answer, ok bool, err error) {
	vb, ok = variantOf(body, keep)
	if !ok {
		return nil, allotment.Answer{}, false, nil
	}
	got, status, rerr := oracle.Replay(ctx, route, vb)
	if ctx.Err() != nil {
		return nil, allotment.Answer{}, true, ctx.Err()
	}
	switch {
	case rerr != nil:
		return nil, allotment.Answer{}, true, fmt.Errorf("%w: %v", ErrNoLabel, rerr)
	case status < 200 || status >= 300:
		return nil, allotment.Answer{}, true, fmt.Errorf("%w: status %d", ErrNoLabel, status)
	case strings.TrimSpace(got.Output) == "" && len(got.ToolCalls) == 0:
		return nil, allotment.Answer{}, true, fmt.Errorf("%w: an empty answer", ErrNoLabel)
	}
	return vb, got, true, nil
}

// OracleFor is the replayer of a group's own model: oracle's, when the
// caller gave one, else the ladder rung that names the model.
func OracleFor(oracle func(string) (Replayer, error), ladder []Rung, replayer func(Rung) (Replayer, error), model string) (Replayer, error) {
	if oracle != nil {
		return oracle(model)
	}
	for _, r := range ladder {
		if r.Model == model && r.Skip == "" && replayer != nil {
			return replayer(r)
		}
	}
	return nil, fmt.Errorf("no profile reaches the model %q", model)
}
