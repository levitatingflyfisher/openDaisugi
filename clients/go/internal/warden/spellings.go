package warden

import (
	"strconv"
	"strings"

	"daisugi-verify/internal/pystr"
)

// Spellings the shell rewrites before the program sees them (security review
// review, 1 Dec 2026): $'...' escapes, a brace list, a glob. These are
// floor_config._spellings, _ansi_c and _glob_hit, rune for rune. The brace expander and the glob part
// matcher are the search rule's own (braceExpand, matchPart).

var ansiSimple = map[rune]string{
	'a': "\a", 'b': "\b", 'e': "\x1b", 'E': "\x1b", 'f': "\f", 'n': "\n",
	'r': "\r", 't': "\t", 'v': "\v", '\\': "\\", '\'': "'", '"': "\"", '?': "?",
}

func isOctal(c rune) bool { return c >= '0' && c <= '7' }

func isHex(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// ansiC is floor_config._ansi_c.
func ansiC(body []rune) string {
	var b strings.Builder
	n := len(body)
	for i := 0; i < n; {
		c := body[i]
		if c != '\\' || i+1 == n {
			b.WriteRune(c)
			i++
			continue
		}
		e := body[i+1]
		if s, ok := ansiSimple[e]; ok {
			b.WriteString(s)
			i += 2
			continue
		}
		if isOctal(e) {
			j := i + 1
			for j < n && j < i+4 && isOctal(body[j]) {
				j++
			}
			v, _ := strconv.ParseInt(string(body[i+1:j]), 8, 32)
			b.WriteRune(rune(v & 0xFF))
			i = j
			continue
		}
		width := map[rune]int{'x': 2, 'u': 4, 'U': 8}[e]
		if width > 0 {
			j := i + 2
			for j < n && j < i+2+width && isHex(body[j]) {
				j++
			}
			if j > i+2 {
				v, _ := strconv.ParseInt(string(body[i+2:j]), 16, 64)
				if v <= 0x10FFFF && !(v >= 0xD800 && v <= 0xDFFF) {
					b.WriteRune(rune(v))
				} else {
					b.WriteString("?")
				}
				i = j
				continue
			}
		}
		b.WriteRune(c)
		b.WriteRune(e)
		i += 2
	}
	return b.String()
}

// ansiWords is floor_config._ansi_words; its lambda and _ansi_c are
// frames too.
func (r *runner) ansiWords(word string) string {
	defer r.enter()()
	return pySub("floor_config._ANSI_C_WORD", word, func(g []string) string {
		defer r.enter()()
		defer r.enter()()
		body := pystr.Runes(g[0])[2:]
		if n := len(body); n > 0 && body[n-1] == '\'' {
			body = body[:n-1]
		}
		return ansiC(body)
	})
}

// wordSpellings is floor_config._spellings.
func (r *runner) wordSpellings(word string) []string {
	defer r.enter()()
	var out []string
	if !r.braceExpand(word, &out) {
		out = []string{r.braceGlob(word)}
	}
	for i, w := range out {
		out[i] = r.ansiWords(w)
	}
	return out
}

func hasGlob(word string) bool { return strings.ContainsAny(word, "*?[") }

// hasGlobPy is floor_config._has_glob, with its frame and its generator's.
func (r *runner) hasGlobPy(word string) bool {
	defer r.enter()()
	return r.genexpr(func() bool { return hasGlob(word) })
}

// braceGlob is floor_config._brace_glob.
func (r *runner) braceGlob(word string) string {
	defer r.enter()()
	return pySub("floor_config._BRACE_LIST", word, func([]string) string { return "*" })
}

// globPartHits is floor_config._glob_part_hits: bash's match with
// dotglob off.
func (r *runner) globPartHits(name, pat string) bool {
	defer r.enter()()
	if strings.HasPrefix(name, ".") && !strings.HasPrefix(pat, ".") && !r.dotsMatch {
		return false
	}
	return r.matchPart(pat, name)
}

// globHit is floor_config._glob_hit.
func (r *runner) globHit(pat string, heres []*string, g guard) bool {
	defer r.enter()()
	word := r.expanduser(r.expandHome(pat))
	places := heres
	if isabs(word) {
		places = []*string{strp("/")}
	}
	for _, here := range places {
		if here == nil || *here == "" {
			continue
		}
		parts := strings.Split(normpath(join(*here, word)), "/")[1:]
		for _, root := range g.roots(r) {
			rparts := strings.Split(normpath(root), "/")[1:]
			if len(parts) < len(rparts) {
				continue
			}
			// all(_glob_part_hits(a, b) for ...): a generator frame.
			all := r.genexpr(func() bool {
				for i := range rparts {
					if !r.globPartHits(rparts[i], parts[i]) {
						return false
					}
				}
				return true
			})
			if all {
				return true
			}
		}
	}
	return false
}
