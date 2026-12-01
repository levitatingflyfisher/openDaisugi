package shell

import (
	"strings"
	"unicode"

	"daisugi-verify/internal/pystr"
)

// ShellHeads is shell_decompose.SHELL_HEADS: each runs the line after -c,
// a script file, or its input.
var ShellHeads = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true,
	"ksh": true, "fish": true, "csh": true, "tcsh": true}

var (
	// runsInput is _RUNS_INPUT: programs that run what they read as a
	// shell line, whatever their words say.
	runsInput = map[string]bool{"ssh": true, "su": true, "at": true, "batch": true,
		"crontab": true, "eval": true, "xargs": true}
	readsAFile        = map[string]bool{"source": true, ".": true}
	shellValueOptions = map[string]bool{"-o": true, "+o": true, "-O": true, "+O": true,
		"--rcfile": true, "--init-file": true}
)

func lastPart(s string) string { return s[strings.LastIndex(s, "/")+1:] }

// ShellCAt is shell_decompose.shell_c_at: the lines a shell at argv[i] may
// run with -c, and the index of the last word that holds one. A shell reads
// every option before it takes the line; letters after the c are options to
// bash and a line to fish, so both readings are given.
func ShellCAt(argv []string, i int) (lines []string, at int, ok bool) {
	owes := func(s string) int { return strings.Count(s, "o") + strings.Count(s, "O") }
	for j := i + 1; j < len(argv); j++ {
		tok := argv[j]
		if len(tok) < 2 || tok[0] != '-' || tok[1] == '-' {
			continue
		}
		c := strings.Index(tok, "c")
		if c < 0 {
			continue
		}
		if before := tok[1:c]; before != "" && !allLetters(before) {
			continue
		}
		rest := tok[c+1:]
		if rest != "" && !allLetters(rest) {
			return []string{rest}, j, true
		}
		if rest != "" {
			lines = append(lines, rest)
		}
		// The words -o and -O take come before the line.
		owed := owes(tok)
		for k := j + 1; k < len(argv); k++ {
			w := argv[k]
			switch {
			case owed > 0:
				owed--
			case w == "--" || w == "-":
				if k+1 < len(argv) {
					return append(lines, argv[k+1]), k + 1, true
				}
				return lines, j, true
			case len([]rune(w)) > 1 && (w[0] == '-' || w[0] == '+'):
				if w == "--rcfile" || w == "--init-file" {
					owed = 1
				} else if w[1] != '-' {
					owed = owes(w)
				}
			default:
				return append(lines, w), k, true
			}
		}
		return lines, j, len(lines) > 0
	}
	return nil, 0, false
}

// allLetters is str.isalpha for a word with at least one character.
func allLetters(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !unicode.IsLetter(r) }) < 0
}

func fromDevice(w string) bool {
	return strings.HasPrefix(w, "/dev/") || strings.HasPrefix(w, "/proc/")
}

// shellReadsInput is _shell_reads_input: the shell at words[i] has no line
// of its own after -c, and no script file. A word known only at run time
// (nil) is a script file there.
func shellReadsInput(words []*string, i int) bool {
	argv := make([]string, len(words))
	for j, w := range words {
		argv[j] = "$"
		if w != nil {
			argv[j] = *w
		}
	}
	if lines, at, ok := ShellCAt(argv, i); ok {
		if words[at] == nil {
			return true // its line is built when it runs, from the input or not
		}
		for _, line := range lines {
			for _, w := range pystr.Split(line) {
				b := lastPart(w)
				if ShellHeads[b] || runsInput[b] || readsAFile[b] {
					return true
				}
			}
		}
		return false
	}
	skip := false
	for _, p := range words[i+1:] {
		if skip {
			skip = false
			continue
		}
		if p == nil {
			return false
		}
		w := *p
		switch {
		case shellValueOptions[w]:
			skip = true
		case w == "-" || (strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w, "s")):
			return true
		case !strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "+"):
			return fromDevice(w)
		}
	}
	return true
}

// commandRunsInput is _runs_input: the command may run text the line gives
// it.
func commandRunsInput(t tree, n int) bool {
	name := t.Nodes[n].Name
	if name < 0 || len(t.Nodes[name].Children) == 0 {
		return false
	}
	words := []*string{wordText(t, t.Nodes[name].Children[0], nil)}
	sub := false
	for _, c := range t.Nodes[n].Children {
		typ := t.typ(c)
		if c == name || notWords[typ] {
			continue
		}
		sub = sub || typ == "process_substitution"
		if argTypes[typ] {
			words = append(words, wordText(t, c, nil))
		} else {
			words = append(words, nil)
		}
	}
	if words[0] != nil && readsAFile[*words[0]] {
		for _, w := range words {
			if w != nil && fromDevice(*w) {
				return true
			}
		}
		return sub
	}
	seenShell := false
	for i, w := range words {
		if w == nil {
			continue
		}
		base := lastPart(*w)
		if runsInput[base] {
			return true
		}
		if ShellHeads[base] && !seenShell {
			// The words after the first shell are its own.
			seenShell = true
			if sub || shellReadsInput(words, i) {
				return true
			}
		}
	}
	return false
}

// Feeds is shell_decompose.shell_feeds: the texts this line may give a
// shell to run (every heredoc body and here-string, and what echo and
// printf print), or none when no command here runs its input.
func Feeds(command string) []string {
	if !strings.Contains(command, "<<") && !strings.Contains(command, "echo") && !strings.Contains(command, "printf") {
		return nil
	}
	src, err := pystr.EncodeUTF8(command)
	if err != nil {
		return nil
	}
	t := parse(src)
	if t.HasError {
		return nil
	}
	nodes := preorder(t, 0)
	runs := false
	for _, n := range nodes {
		if t.typ(n) == "command" && commandRunsInput(t, n) {
			runs = true
			break
		}
	}
	if !runs {
		return nil
	}
	said := func(i int) string {
		if w := wordText(t, i, nil); w != nil {
			return *w
		}
		return t.text(i)
	}
	var texts []string
	for _, n := range nodes {
		switch t.typ(n) {
		case "heredoc_body":
			texts = append(texts, t.text(n))
		case "herestring_redirect":
			for _, c := range t.Nodes[n].Children {
				if argTypes[t.typ(c)] {
					texts = append(texts, said(c))
				}
			}
		case "command":
			name := t.Nodes[n].Name
			if name < 0 || !argSinks[t.text(name)] {
				continue
			}
			var ws []string
			for _, c := range t.Nodes[n].Children {
				if c != name && argTypes[t.typ(c)] {
					ws = append(ws, said(c))
				}
			}
			if len(ws) > 1 {
				for _, w := range ws {
					if strings.Contains(w, " ") {
						texts = append(texts, w)
					}
				}
			}
			texts = append(texts, strings.Join(ws, " "))
		}
	}
	var out []string
	for _, x := range texts {
		if pystr.Strip(x) == "" {
			continue
		}
		if ReadLine(x).OK {
			out = append(out, x)
			continue
		}
		for _, ln := range strings.Split(x, "\n") {
			if pystr.Strip(ln) != "" {
				out = append(out, ln)
			}
		}
	}
	return out
}
