package shell

import (
	"sort"
	"strings"

	"daisugi-verify/internal/pystr"
)

// Dataless is shell_decompose.dataless: the line with the
// data it writes cut out, so the warden's standing rules judge what the
// line touches, not the words it writes. A heredoc body fed to cat or tee
// and the arguments of echo and printf are cut, only where the command's
// output goes to fd 1 or 2 or a plain file, through no pipe, substitution
// or other redirect, and the cut part holds no substitution. A line the
// parser cannot read, or one that holds a function, a process
// substitution, exec, eval, source, ., coproc, alias, a backslash-newline
// or a fused newline, comes back whole.
func Dataless(command string) string {
	if strings.Contains(command, "\\\n") {
		return command
	}
	src, err := pystr.EncodeUTF8(command)
	if err != nil {
		// A lone surrogate: the rules that read the line refuse it whole.
		return command
	}
	t := parse(src)
	if t.HasError || len(fusedOffsets(t, src)) > 0 {
		return command
	}
	nodes := preorder(t, 0)
	for _, n := range nodes {
		typ := t.typ(n)
		if t.Nodes[n].Missing || typ == "function_definition" || typ == "process_substitution" {
			return command
		}
		if typ == "command" && t.Nodes[n].Name >= 0 && noDataHeads[t.text(t.Nodes[n].Name)] {
			return command
		}
	}
	type cut struct {
		start, end int
		put        string
	}
	var cuts []cut
	for _, n := range nodes {
		if t.typ(n) != "command" {
			continue
		}
		name := t.Nodes[n].Name
		if name < 0 || len(t.Nodes[name].Children) != 1 || t.typ(t.Nodes[name].Children[0]) != "word" {
			continue
		}
		head := t.text(name)
		if head == "sed" {
			// A script of plain s commands writes data; it never runs.
			if !dataPlace(t, n) {
				continue
			}
			var args []int
			file := false
			for _, c := range t.Nodes[n].Children {
				if c != name && argTypes[t.typ(c)] {
					args = append(args, c)
					file = file || (t.typ(c) == "word" && sedReadsAScriptFile(t.text(c)))
				}
			}
			if file {
				continue
			}
			for _, a := range sedScripts(t, args) {
				if raw := t.text(a); t.typ(a) == "raw_string" && len(raw) >= 2 && sedData(raw[1:len(raw)-1]) {
					cuts = append(cuts, cut{t.Nodes[a].Start, t.Nodes[a].End, "''"})
				}
			}
			continue
		}
		if grepHeads[head] {
			// A pattern is matched, never run and never stored: grep keeps
			// it in its argv alone (cmd-2cee24265d08179f). grep prints lines
			// that hold its text, so only output that reaches the terminal
			// through plain filters lets it be cut.
			if strings.Contains(command, "POSIXLY_CORRECT") || !printPlace(t, n) {
				continue
			}
			var args []int
			for _, c := range t.Nodes[n].Children {
				if c != name && argTypes[t.typ(c)] {
					args = append(args, c)
				}
			}
			for _, a := range grepPatterns(t, args) {
				if !hasCode(t, a) {
					cuts = append(cuts, cut{t.Nodes[a].Start, t.Nodes[a].End, "''"})
				}
			}
			continue
		}
		if !bodySinks[head] && !argSinks[head] {
			continue
		}
		if !dataPlace(t, n) {
			continue
		}
		if argSinks[head] {
			var args []int
			for _, c := range t.Nodes[n].Children {
				if c != name && argTypes[t.typ(c)] {
					args = append(args, c)
				}
			}
			skip := false
			if head == "printf" {
				for _, a := range args {
					skip = skip || strings.HasPrefix(t.text(a), "-v")
				}
			}
			if skip {
				continue
			}
			for _, a := range args {
				if !hasCode(t, a) {
					cuts = append(cuts, cut{t.Nodes[a].Start, t.Nodes[a].End, "''"})
				}
			}
			continue
		}
		stmt := redirectOwner(t, n)
		if stmt < 0 {
			continue
		}
		for _, r := range t.Nodes[stmt].Children {
			if t.typ(r) != "heredoc_redirect" || !plainRedirect(t, r) {
				continue
			}
			for _, b := range t.Nodes[r].Children {
				if t.typ(b) == "heredoc_body" && !hasCode(t, b) {
					cuts = append(cuts, cut{t.Nodes[b].Start, t.Nodes[b].End, ""})
				}
			}
		}
	}
	if len(cuts) == 0 {
		return command
	}
	// sorted(cuts, reverse=True): by start, then end, then the text put.
	sort.Slice(cuts, func(i, j int) bool {
		a, b := cuts[i], cuts[j]
		if a.start != b.start {
			return a.start > b.start
		}
		if a.end != b.end {
			return a.end > b.end
		}
		return a.put > b.put
	})
	out := append([]byte{}, src...)
	for _, c := range cuts {
		out = append(append(append([]byte{}, out[:c.start]...), c.put...), out[c.end:]...)
	}
	return pystr.DecodeReplace(out)
}

var (
	bodySinks    = map[string]bool{"cat": true, "tee": true}
	argSinks     = map[string]bool{"echo": true, "printf": true}
	plainOutOps  = map[string]bool{">": true, ">>": true, ">|": true, "&>": true, "&>>": true}
	heredocParts = map[string]bool{"<<": true, "<<-": true, "heredoc_start": true, "heredoc_body": true, "heredoc_end": true}
	codeNodes    = map[string]bool{"command_substitution": true, "process_substitution": true}
	noDataHeads  = map[string]bool{"exec": true, "eval": true, "source": true, ".": true, "coproc": true, "alias": true}
	argTypes     = map[string]bool{"word": true, "string": true, "raw_string": true, "concatenation": true,
		"ansi_c_string": true, "number": true, "simple_expansion": true, "expansion": true, "translated_string": true}
)

// hasCode is _has_code: a command or process substitution, or any
// arithmetic, which expands a variable's value and so can reach a $(...)
// in it. Only a plain $name or ${name} stays data (the security
// review).
func hasCode(t tree, i int) bool {
	for _, n := range preorder(t, i) {
		typ := t.typ(n)
		if codeNodes[typ] || typ == "arithmetic_expansion" {
			return true
		}
		if typ == "expansion" && !plainBraceExpansion(t, n) {
			return true
		}
	}
	return false
}

// plainBraceExpansion is a ${name} with nothing else in the braces.
func plainBraceExpansion(t tree, n int) bool {
	kids := t.Nodes[n].Children
	return len(kids) == 3 && t.typ(kids[0]) == "${" && t.typ(kids[1]) == "variable_name" && t.typ(kids[2]) == "}"
}

// plainRedirect is _plain_redirect.
func plainRedirect(t tree, i int) bool {
	switch t.typ(i) {
	case "heredoc_redirect":
		for _, c := range t.Nodes[i].Children {
			if !heredocParts[t.typ(c)] && !plainRedirect(t, c) {
				return false
			}
		}
		return true
	case "file_redirect":
	default:
		return false
	}
	var kids []int
	for _, c := range t.Nodes[i].Children {
		if t.typ(c) != "file_descriptor" {
			kids = append(kids, c)
		}
	}
	if len(kids) != 2 {
		return false
	}
	op, dest := t.typ(kids[0]), kids[1]
	text := t.text(dest)
	if op == ">&" {
		dt := t.typ(dest)
		return (dt == "number" || dt == "word") && (text == "1" || text == "2")
	}
	if !plainOutOps[op] || t.typ(dest) != "word" {
		return false
	}
	return text == "/dev/null" || !(strings.HasPrefix(text, "/dev/") || strings.HasPrefix(text, "/proc/"))
}

// sedReadsAScriptFile is _sed_reads_a_script_file: -f or --file.
func sedReadsAScriptFile(word string) bool {
	if strings.HasPrefix(word, "--") {
		return word == "--file" || strings.HasPrefix(word, "--file=")
	}
	return strings.HasPrefix(word, "-") && strings.Contains(word[1:], "f")
}

// sedScripts is _sed_scripts: each operand of -e or --expression, or,
// with none, the first operand that is not an option. A file operand is
// never a script (the security review).
func sedScripts(t tree, args []int) []int {
	var out []int
	first, opts := -1, true
	for i := 0; i < len(args); i++ {
		a := args[i]
		word, isWord := "", t.typ(a) == "word"
		if isWord {
			word = t.text(a)
		}
		switch {
		case opts && isWord && word == "--":
			opts = false
		case opts && isWord && (word == "-e" || word == "--expression"):
			if i+1 < len(args) {
				out = append(out, args[i+1])
			}
			i++
		case opts && isWord && (word == "-l" || word == "--line-length"):
			i++
		case opts && isWord && strings.HasPrefix(word, "-") && word != "-":
		case first < 0:
			first = a
		}
	}
	if len(out) > 0 {
		return out
	}
	if first >= 0 {
		return []int{first}
	}
	return nil
}

// sedData is _sed_data: a script of only s commands with plain flags (g,
// p, i, I, m, M, a number), apart by ; or blanks.
func sedData(script string) bool {
	i, n, seen := 0, len(script), false
	for {
		for i < n && strings.IndexByte(" \t;", script[i]) >= 0 {
			i++
		}
		if i >= n {
			return seen
		}
		if script[i] != 's' || i+1 >= n {
			return false
		}
		d := script[i+1]
		if d >= 0x80 || isAlnumByte(d) || strings.IndexByte("\\\n \t", d) >= 0 {
			return false
		}
		i += 2
		for part := 0; part < 2; part++ {
			for i < n && script[i] != d {
				if script[i] == '\n' {
					return false
				}
				if script[i] == '\\' {
					i += 2
				} else {
					i++
				}
			}
			if i >= n {
				return false
			}
			i++
		}
		for i < n && strings.IndexByte("gpiImM0123456789", script[i]) >= 0 {
			i++
		}
		if i < n && strings.IndexByte(" \t;", script[i]) < 0 {
			return false
		}
		seen = true
	}
}

func isAlnumByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// redirectOwner is _redirect_owner: the redirected_statement whose
// redirects bash binds to cmd, or -1. The grammar puts the redirect of
// `a && b <<EOF` on the whole list, while bash binds it to b, the last
// command. So a command that ends an && list is taken up
// through the list; any other place in a list has no redirect of its own.
func redirectOwner(t tree, cmd int) int {
	node, stmt := cmd, t.Nodes[cmd].Parent
	for stmt >= 0 && t.typ(stmt) == "list" {
		kids := t.Nodes[stmt].Children
		if len(kids) != 3 || t.typ(kids[1]) != "&&" || t.Nodes[kids[2]].Start != t.Nodes[node].Start || t.Nodes[kids[2]].End != t.Nodes[node].End {
			return -1
		}
		node, stmt = stmt, t.Nodes[stmt].Parent
	}
	if stmt < 0 || t.typ(stmt) != "redirected_statement" {
		return -1
	}
	return stmt
}

// dataPlace is _data_place.
func dataPlace(t tree, cmd int) bool {
	for n := cmd; n >= 0; n = t.Nodes[n].Parent {
		switch t.typ(n) {
		case "pipeline", "command_substitution", "process_substitution":
			return false
		case "redirected_statement":
			for _, c := range t.Nodes[n].Children {
				switch t.typ(c) {
				case "file_redirect", "heredoc_redirect", "herestring_redirect":
					if !plainRedirect(t, c) {
						return false
					}
				}
			}
		}
	}
	return true
}
