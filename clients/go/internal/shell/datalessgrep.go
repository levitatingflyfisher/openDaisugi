package shell

import "strings"

// grep's patterns as data (cmd-2cee24265d08179f): the Go twin of
// _grep_patterns and _print_place in shell_decompose.py.

var (
	grepHeads      = map[string]bool{"grep": true, "egrep": true, "fgrep": true}
	grepShortFlags = "EFGPiyvwxcLloqsbHhnTZzaIrRUV0123456789"
	grepShortValue = "efmABCdD"
	grepLongValue  = map[string]bool{"--regexp": true, "--file": true, "--max-count": true,
		"--after-context": true, "--before-context": true, "--context": true, "--directories": true,
		"--devices": true, "--include": true, "--exclude": true, "--exclude-dir": true,
		"--exclude-from": true, "--label": true, "--binary-files": true, "--group-separator": true}
	grepLongFlags = map[string]bool{"--recursive": true, "--dereference-recursive": true,
		"--line-number": true, "--ignore-case": true, "--no-ignore-case": true, "--invert-match": true,
		"--word-regexp": true, "--line-regexp": true, "--count": true, "--files-with-matches": true,
		"--files-without-match": true, "--only-matching": true, "--quiet": true, "--silent": true,
		"--no-messages": true, "--byte-offset": true, "--with-filename": true, "--no-filename": true,
		"--initial-tab": true, "--null": true, "--null-data": true, "--text": true,
		"--extended-regexp": true, "--fixed-strings": true, "--basic-regexp": true,
		"--perl-regexp": true, "--color": true, "--colour": true, "--no-group-separator": true,
		"--line-buffered": true, "--binary": true}
	oneWord            = map[string]bool{"word": true, "number": true, "raw_string": true, "string": true, "ansi_c_string": true}
	unquotedExpansions = map[string]bool{"simple_expansion": true, "expansion": true, "command_substitution": true}
	printFilters       = map[string]bool{"grep": true, "egrep": true, "fgrep": true, "head": true,
		"tail": true, "wc": true, "cut": true, "tr": true}
	redirectTypes = map[string]bool{"file_redirect": true, "heredoc_redirect": true, "herestring_redirect": true}
)

// grepPatterns is _grep_patterns: each operand of -e or --regexp, or,
// with neither and no -f, the first operand that is not an option. Any
// word bash may change before grep sees it gives no pattern.
func grepPatterns(t tree, args []int) []int {
	var pats, operands []int
	hasE, hasF, opts := false, false, true
	for i := 0; i < len(args); i++ {
		a := args[i]
		typ, word := t.typ(a), t.text(a)
		if unquotedExpansions[typ] {
			return nil
		}
		if typ == "concatenation" {
			for _, c := range t.Nodes[a].Children {
				if unquotedExpansions[t.typ(c)] {
					return nil
				}
			}
		}
		if typ != "word" && typ != "number" {
			if opts && strings.HasPrefix(strings.TrimLeft(word, "'\"$"), "-") {
				return nil
			}
			operands = append(operands, a)
			continue
		}
		if strings.HasPrefix(word, "\\") || strings.Contains(word, "{") {
			return nil
		}
		switch {
		case opts && word == "--":
			opts = false
		case opts && strings.HasPrefix(word, "--"):
			opt, _, eq := strings.Cut(word, "=")
			switch {
			case opt == "--regexp" || opt == "--file":
				hasE = hasE || opt == "--regexp"
				hasF = hasF || opt == "--file"
				if !eq {
					if i+1 >= len(args) {
						return nil
					}
					if opt == "--regexp" {
						pats = append(pats, args[i+1])
					}
					i++
				}
			case grepLongValue[opt]:
				if !eq {
					i++
				}
			case grepLongFlags[opt]:
				if eq && opt != "--color" && opt != "--colour" {
					return nil
				}
			default:
				return nil
			}
		case opts && strings.HasPrefix(word, "-") && word != "-":
			for j := 1; j < len(word); j++ {
				ch := word[j]
				if strings.IndexByte(grepShortFlags, ch) >= 0 {
					continue
				}
				if strings.IndexByte(grepShortValue, ch) < 0 {
					return nil
				}
				hasE = hasE || ch == 'e'
				hasF = hasF || ch == 'f'
				if j+1 == len(word) {
					if i+1 >= len(args) {
						return nil
					}
					if ch == 'e' {
						pats = append(pats, args[i+1])
					}
					i++
				}
				break
			}
		default:
			operands = append(operands, a)
		}
	}
	if !hasE && !hasF && len(operands) > 0 {
		pats = append(pats, operands[0])
	}
	var out []int
	for _, p := range pats {
		if !oneWord[t.typ(p)] || (t.typ(p) == "word" && strings.ContainsAny(t.text(p), "*?[")) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// terminalRedirect is _terminal_redirect: a read, fd 2 joined to 1 (or 1
// to 2), or output to /dev/null.
func terminalRedirect(t tree, r int) bool {
	if t.typ(r) != "file_redirect" {
		return false
	}
	var kids []int
	for _, c := range t.Nodes[r].Children {
		if t.typ(c) != "file_descriptor" {
			kids = append(kids, c)
		}
	}
	if len(kids) != 2 {
		return false
	}
	op, text := t.typ(kids[0]), t.text(kids[1])
	switch op {
	case "<":
		return true
	case ">&":
		return text == "1" || text == "2"
	}
	return text == "/dev/null"
}

// printPlace is _print_place: a command's output reaches only the
// terminal, through a pipe of plain filters at most.
func printPlace(t tree, cmd int) bool {
	for n := cmd; n >= 0; n = t.Nodes[n].Parent {
		switch t.typ(n) {
		case "command_substitution", "process_substitution":
			return false
		case "redirected_statement":
			for _, c := range t.Nodes[n].Children {
				if redirectTypes[t.typ(c)] && !terminalRedirect(t, c) {
					return false
				}
			}
		case "pipeline":
			for _, c := range t.Nodes[n].Children {
				typ := t.typ(c)
				if typ == "|" || typ == "|&" {
					continue
				}
				inner := c
				if typ == "redirected_statement" {
					inner = -1
					for _, r := range t.Nodes[c].Children {
						if redirectTypes[t.typ(r)] {
							if !terminalRedirect(t, r) {
								return false
							}
						} else if inner < 0 {
							inner = r
						}
					}
				}
				if inner < 0 || t.typ(inner) != "command" {
					return false
				}
				name := t.Nodes[inner].Name
				if name < 0 || len(t.Nodes[name].Children) != 1 || t.typ(t.Nodes[name].Children[0]) != "word" {
					return false
				}
				if !printFilters[t.text(name)] {
					return false
				}
			}
		}
	}
	return true
}
