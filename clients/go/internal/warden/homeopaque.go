package warden

import (
	"strings"

	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/shell"
)

// A HOME the reader cannot follow (the security review, 1 Dec 2026). The rules
// read ~ and $HOME through a literal HOME binding, but bash can set HOME in
// ways the reader does not see. A line that may write HOME so, and uses ~
// or $HOME after it, names every guarded path as far as the rules can
// prove: it is a hit. This is floor_config.home_opaque; its patterns are
// the oracle's own (patterns_gen.go).

const homeDepth = 2

var (
	homeRunsText = set("eval", "trap")
	homeRunsFile = set("source", ".")
	homeNamesVar = set("read", "mapfile", "readarray", "getopts", "let")
)

func homeUse(s string) bool { return pySearch("floor_config._HOME_USE", s) }

// homeWriter is floor_config._home_writer: "own" when the command runs text
// of its own, "after" when it sets a variable the reader cannot name, ""
// when it cannot write HOME.
func homeWriter(cmd shell.SimpleCommand) string {
	words := cmd.Words
	head := cmd.Head
	for head != nil && (baseName(*head) == "builtin" || baseName(*head) == "command") && len(words) > 0 {
		if !words[0].Literal {
			return "own"
		}
		h := words[0].Text
		head, words = &h, words[1:]
	}
	if head == nil {
		return "own"
	}
	base := baseName(*head)
	for _, a := range cmd.Assigns {
		if a.Name == "HOME" && a.Value == nil {
			return "after"
		}
	}
	if homeRunsText[base] {
		return "own"
	}
	if homeRunsFile[base] {
		return "after"
	}
	if base == "printf" {
		for i, w := range words {
			var name shell.Word
			var text string
			switch {
			case w.Text == "-v" && i+1 < len(words):
				name, text = words[i+1], words[i+1].Text
			case strings.HasPrefix(w.Text, "-v") && len(pystr.Runes(w.Text)) > 2:
				name, text = w, w.Text[2:]
			default:
				continue
			}
			if !name.Literal || text == "HOME" {
				return "after"
			}
		}
		return ""
	}
	if homeNamesVar[base] {
		for _, w := range words {
			if !w.Literal || pySearch("floor_config._HOME_NAME", w.Text) {
				return "after"
			}
		}
		return ""
	}
	return ""
}

// bashDequote is floor_config._bash_dequote: ok=false when the word holds
// an expansion or an unclosed quote.
func bashDequote(word string) (string, bool) {
	w := pystr.Runes(word)
	n := len(w)
	var out []rune
	for i := 0; i < n; {
		c := w[i]
		switch {
		case c == '\\':
			if i+1 < n {
				out = append(out, w[i+1])
			}
			i += 2
		case c == '\'':
			j := -1
			for k := i + 1; k < n; k++ {
				if w[k] == '\'' {
					j = k
					break
				}
			}
			if j < 0 {
				return "", false
			}
			out = append(out, w[i+1:j]...)
			i = j + 1
		case c == '$' && i+1 < n && w[i+1] == '\'':
			end, _, ok := pyRe("floor_config._ANSI_C_WORD").MatchAt(w, i)
			if !ok || end-i < 3 || w[end-1] != '\'' {
				return "", false
			}
			out = append(out, pystr.Runes(ansiC(w[i+2:end-1]))...)
			i = end
		case c == '"':
			j := i + 1
			for j < n && w[j] != '"' {
				if w[j] == '$' || w[j] == '`' {
					return "", false
				}
				if w[j] == '\\' && j+1 < n && strings.ContainsRune("\"\\$`", w[j+1]) {
					out = append(out, w[j+1])
					j += 2
					continue
				}
				out = append(out, w[j])
				j++
			}
			if j >= n {
				return "", false
			}
			i = j + 1
		case c == '$' || c == '`':
			return "", false
		default:
			out = append(out, c)
			i++
		}
	}
	return pystr.FromRunes(out), true
}

// declaredName is one entry of floor_config._declared_names.
type declaredName struct {
	end        int
	name       string
	readable   bool
	raw, value string
}

// declaredNames is floor_config._declared_names; end is in runes.
func declaredNames(rs []rune) []declaredName {
	var out []declaredName
	re := pyRe("floor_config._DECLARE_STMT")
	pos := 0
	mustAdvance := false
	for pos <= len(rs) {
		start, end, marks, ok := re.SearchGroups(rs, pos, mustAdvance)
		if !ok {
			return out
		}
		g := groupTexts(rs, marks)
		for _, tok := range strings.Fields(g[1]) {
			if strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "+") {
				if strings.Contains(tok[1:], "n") {
					out = append(out, declaredName{end: end, raw: tok})
				}
				continue
			}
			raw, value, _ := strings.Cut(tok, "=")
			name, readable := bashDequote(raw)
			out = append(out, declaredName{end: end, name: name, readable: readable, raw: raw, value: value})
		}
		mustAdvance = end == start
		pos = end
	}
	return out
}

// declaresHomeAfter is floor_config._declares_home_after: the end, in
// runes, of the first declaration the reader cannot follow, or -1.
func declaresHomeAfter(rs []rune) int {
	for _, d := range declaredNames(rs) {
		if !d.readable {
			return d.end
		}
		if d.name == "HOME" && (d.raw != "HOME" || (d.value != "" && strings.ContainsRune("$\"`'", rune(d.value[0])))) {
			return d.end
		}
	}
	return -1
}

var dotNames = set("GLOBIGNORE", "BASHOPTS", "SHELLOPTS", "BASH_ENV", "ENV")

// dotsMayMatch is floor_config._dots_may_match.
func (r *runner) dotsMayMatch(command string) bool {
	if pySearch("floor_config._DOT_OPTS", command) {
		return true
	}
	for _, d := range declaredNames(pystr.Runes(command)) {
		if !d.readable || dotNames[d.name] {
			return true
		}
	}
	line := r.readLine(command)
	if !line.OK {
		return false
	}
	for _, cmd := range line.Commands {
		if cmd.Head == nil {
			return true
		}
		base := baseName(*cmd.Head)
		if homeRunsText[base] {
			return true
		}
		if base == "printf" || homeNamesVar[base] {
			for _, w := range cmd.Words {
				if !w.Literal || dotNames[strings.TrimPrefix(w.Text, "-v")] {
					return true
				}
			}
		}
	}
	return false
}

// homeOpaqueHit is floor_config.home_opaque_hit: an invariant, and any
// error is a hit.
func (r *runner) homeOpaqueHit(rec *record) (hit bool) {
	if rec == nil || rec.StepType != "shell" {
		return false
	}
	defer func() {
		if recover() != nil {
			hit = true
		}
	}()
	return r.homeOpaque(rec.Command, 0)
}

func identByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// untrustedHomeText is floor_config._untrusted_home_text.
func untrustedHomeText(command string, line shell.Line) bool {
	trusted := 0
	for _, a := range line.Assigns {
		if a.Name == "HOME" && a.Value != nil {
			trusted++
		}
	}
	for _, cmd := range line.Commands {
		for _, a := range cmd.Assigns {
			if a.Name == "HOME" && a.Value != nil {
				trusted++
			}
		}
		if cmd.Head != nil && baseName(*cmd.Head) == "env" {
			for _, w := range cmd.Words {
				if w.Literal && strings.HasPrefix(w.Text, "HOME=") {
					trusted++
				}
			}
		}
	}
	seen := 0
	for i := strings.Index(command, "HOME"); i >= 0; {
		hasBefore, hasAfter := i > 0, i+4 < len(command)
		var before, after byte
		if hasBefore {
			before = command[i-1]
		}
		if hasAfter {
			after = command[i+4]
		}
		switch {
		case (hasBefore && identByte(before)) || (hasAfter && identByte(after)):
		case before == '$' || (i >= 2 && command[i-2:i] == "${"):
		case hasAfter && after == '=':
			if i+5 < len(command) && command[i+5] == '~' {
				return true
			}
			seen++
		default:
			return true
		}
		next := strings.Index(command[i+1:], "HOME")
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return seen > trusted
}

// homeOpaque is floor_config.home_opaque.
func (r *runner) homeOpaque(command string, depth int) bool {
	if !homeUse(command) {
		return false
	}
	if pySearch("floor_config._HOME_WRITE_TEXT", command) || pySearch("floor_config._HOME_SETUP", command) {
		return true
	}
	rs := pystr.Runes(command)
	if end := declaresHomeAfter(rs); end >= 0 && homeUse(pystr.FromRunes(rs[end:])) {
		return true
	}
	line := r.readLine(command)
	if !line.OK {
		return false
	}
	for _, a := range line.Assigns {
		if a.Name == "HOME" && a.Value == nil {
			return true
		}
	}
	if untrustedHomeText(command, line) {
		return true
	}
	for _, cmd := range line.Commands {
		if how := homeWriter(cmd); how != "" {
			rest := command
			if at := strings.Index(command, cmd.Text); at >= 0 {
				if how == "own" {
					rest = command[at:]
				} else {
					rest = command[at+len(cmd.Text):]
				}
			}
			if homeUse(rest) {
				return true
			}
		}
		if depth < homeDepth && cmd.Head != nil && runsItsWords(*cmd.Head) && allLiteral(cmd) {
			if subs, ok := payloads(cmd.Argv()); ok {
				for _, sub := range subs {
					if r.homeOpaque(sub, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}
