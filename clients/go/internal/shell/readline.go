package shell

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"daisugi-verify/internal/pystr"
)

// The line reader: shell_decompose.read_line. It gives each
// simple command of a line with its own words, for the warden's rules that
// ask which commands run with which words. A heredoc body, a redirect and a
// quoted word are data; the commands inside a substitution come back as
// commands; a for loop over literal words is read once per word; a
// NAME=value statement at the top of the line binds NAME for what follows.
// The walk keeps its own stack, as the oracle's does, so no frame is
// counted: a line as deep as the parser allows is read.

// Word is shell_decompose.Word.
type Word struct {
	Text    string
	Literal bool
}

// Assign is one NAME=value assignment; Value is nil when non-literal.
type Assign struct {
	Name  string
	Value *string
}

// EnvPair is one literal variable binding inherited by a child process.
type EnvPair struct {
	Name  string
	Value string
}

// SimpleCommand is shell_decompose.SimpleCommand. Head is nil when the
// head is not literal.
type SimpleCommand struct {
	Head     *string
	Words    []Word
	Text     string
	Assigns  []Assign
	ChildEnv []EnvPair
}

// Argv is SimpleCommand.argv: the head ("" when not literal) and the words.
func (c SimpleCommand) Argv() []string {
	out := []string{""}
	if c.Head != nil {
		out[0] = *c.Head
	}
	for _, w := range c.Words {
		out = append(out, w.Text)
	}
	return out
}

// Line is shell_decompose.Line.
type Line struct {
	OK       bool
	Commands []SimpleCommand
	Reason   string
	// AndChain is true when the line is one chain of plain commands joined
	// by && and nothing else runs: a failed cd ends the line (O28).
	AndChain    bool
	Redirects   []Word
	Assigns     []Assign
	HasHeredoc  bool
	FirstCdSure bool
}

var (
	notWords     = map[string]bool{"file_redirect": true, "heredoc_redirect": true, "herestring_redirect": true, "variable_assignment": true}
	declKeywords = map[string]bool{"export": true, "readonly": true, "declare": true, "typeset": true}
	scopedNodes  = map[string]bool{"subshell": true, "pipeline": true, "command_substitution": true, "process_substitution": true}
	localEnvHead = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
		"fish": true, "csh": true, "tcsh": true, "env": true, "timeout": true,
		"nice": true, "ionice": true, "stdbuf": true, "time": true,
		"command": true, "nohup": true, "setsid": true, "find": true,
	}
	envLongOpts = map[string]string{
		"--ignore-environment": "n", "--null": "n", "--unset": "v", "--chdir": "v",
		"--split-string": "v", "--argv0": "v", "--block-signal": "o",
		"--default-signal": "o", "--ignore-signal": "o", "--list-signal-handling": "n",
		"--debug": "n", "--help": "n", "--version": "n",
	}
	unescape = regexp.MustCompile(`(?s)\\(.)`)
)

// maxLoopValues is _MAX_LOOP_VALUES.
const maxLoopValues = 64

func strp(s string) *string { return &s }

// varName is _var_name: the name a plain $NAME or ${NAME} reads.
func varName(t tree, i int) (string, bool) {
	var kids []int
	for _, c := range t.Nodes[i].Children {
		switch t.typ(c) {
		case "$", "${", "}":
			continue
		}
		kids = append(kids, c)
	}
	if len(kids) == 1 && t.typ(kids[0]) == "variable_name" {
		return t.text(kids[0]), true
	}
	return "", false
}

// wordText is _word_text with default tilde settings.
func wordText(t tree, i int, env map[string]string) *string {
	return wordTextOpts(t, i, env, true, true)
}

func wordTextOpts(t tree, i int, env map[string]string, tilde, allowBareTilde bool) *string {
	switch t.typ(i) {
	case "word":
		raw := t.text(i)
		s := strings.ReplaceAll(raw, "\\\n", "")
		text := unescape.ReplaceAllString(s, "$1")
		if tilde {
			if home, ok := env["HOME"]; ok {
				if allowBareTilde && raw == "~" {
					return strp(home)
				}
				if strings.HasPrefix(raw, "~/") {
					return strp(home + text[1:])
				}
			}
		}
		return strp(text)
	case "number":
		return strp(t.text(i))
	case "raw_string":
		return strp(pystr.Slice(t.text(i), 1, -1))
	case "simple_expansion", "expansion":
		name, ok := varName(t, i)
		if !ok {
			return nil
		}
		v, bound := env[name]
		if !bound {
			return nil
		}
		return strp(v)
	case "string":
		var b strings.Builder
		for _, c := range t.Nodes[i].Children {
			switch t.typ(c) {
			case `"`:
				continue
			case "string_content":
				b.WriteString(t.text(c))
				continue
			case "simple_expansion", "expansion":
				v := wordTextOpts(t, c, env, false, false)
				if v == nil {
					return nil
				}
				b.WriteString(*v)
				continue
			}
			return nil
		}
		return strp(b.String())
	case "concatenation":
		var b strings.Builder
		ok := true
		kids := t.Nodes[i].Children
		for idx, c := range kids {
			v := wordTextOpts(t, c, env, tilde && idx == 0, allowBareTilde && idx == 0 && len(kids) == 1)
			if v == nil {
				ok = false
				continue
			}
			b.WriteString(*v)
		}
		if !ok {
			return nil
		}
		return strp(b.String())
	}
	return nil
}

// topLevel is _top_level.
func topLevel(t tree, i int) bool {
	p := t.Nodes[i].Parent
	for p >= 0 && t.typ(p) == "list" {
		p = t.Nodes[p].Parent
	}
	return p >= 0 && t.typ(p) == "program"
}

// plainDeclaration is _plain_declaration.
func plainDeclaration(t tree, i int) bool {
	if t.typ(i) != "declaration_command" || !topLevel(t, i) {
		return false
	}
	kids := t.Nodes[i].Children
	if len(kids) == 0 || !declKeywords[t.typ(kids[0])] {
		return false
	}
	for _, c := range kids[1:] {
		if t.typ(c) == "word" {
			s := t.text(c)
			if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
				return false
			}
		}
	}
	return true
}

// binds is _binds.
func binds(t tree, i int) bool {
	if topLevel(t, i) {
		return true
	}
	p := t.Nodes[i].Parent
	return p >= 0 && plainDeclaration(t, p)
}

// preorder is _preorder.
func preorder(t tree, root int) []int {
	var out []int
	stack := []int{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		out = append(out, n)
		kids := t.Nodes[n].Children
		for k := len(kids) - 1; k >= 0; k-- {
			stack = append(stack, kids[k])
		}
	}
	return out
}

// fusedOffsets is _fused_offsets.
func fusedOffsets(t tree, src []byte) []int {
	set := map[int]bool{}
	for _, node := range preorder(t, 0) {
		if t.typ(node) != "command" {
			continue
		}
		type span struct{ a, b int }
		var protected []span
		stack := []int{node}
		for len(stack) > 0 {
			m := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if multilineLegal[t.typ(m)] {
				protected = append(protected, span{t.Nodes[m].Start, t.Nodes[m].End})
				continue
			}
			kids := t.Nodes[m].Children
			for k := len(kids) - 1; k >= 0; k-- {
				stack = append(stack, kids[k])
			}
		}
		n := t.Nodes[node]
		for k := n.Start; k < n.End; k++ {
			if src[k] != '\n' && src[k] != '\r' {
				continue
			}
			inside := false
			for _, p := range protected {
				if p.a <= k && k < p.b {
					inside = true
					break
				}
			}
			if inside || (k > 0 && src[k-1] == '\\') {
				continue
			}
			set[k] = true
		}
	}
	out := make([]int, 0, len(set))
	for o := range set {
		out = append(out, o)
	}
	sort.Ints(out)
	return out
}

// loopParts is _loop_parts. values is nil when the loop has no "in".
func loopParts(t tree, i int) (variable, body int, values []int, hasIn bool) {
	variable, body = -1, -1
	kids := t.Nodes[i].Children
	for _, c := range kids {
		if variable < 0 && t.typ(c) == "variable_name" {
			variable = c
		}
		if body < 0 && t.typ(c) == "do_group" {
			body = c
		}
	}
	in := -1
	for k, c := range kids {
		if t.typ(c) == "in" {
			in = k
			break
		}
	}
	if in < 0 || body < 0 {
		return variable, body, nil, false
	}
	end := slices.Index(kids, body)
	for _, c := range kids[in+1 : end] {
		switch t.typ(c) {
		case ";", "\n", "&":
			continue
		}
		values = append(values, c)
	}
	return variable, body, values, true
}

// redirectDest is _redirect_dest.
func redirectDest(t tree, i int) int {
	op := ""
	dest := -1
	for _, c := range t.Nodes[i].Children {
		if t.typ(c) == "file_descriptor" {
			continue
		}
		if op == "" {
			op = t.typ(c)
			continue
		}
		if dest >= 0 {
			return -1
		}
		dest = c
	}
	if dest < 0 || t.typ(dest) == "number" {
		return -1
	}
	return dest
}

func pureAssignNode(t tree, i int) bool {
	if t.typ(i) != "variable_assignment" && !plainDeclaration(t, i) {
		return false
	}
	for _, n := range preorder(t, i) {
		switch t.typ(n) {
		case "command", "command_substitution", "process_substitution":
			return false
		}
	}
	return true
}

// firstCdSure is _first_cd_sure.
func firstCdSure(t tree, src []byte) bool {
	var stmts []int
	rootKids := t.Nodes[0].Children
	stack := make([]int, 0, len(rootKids))
	for k := len(rootKids) - 1; k >= 0; k-- {
		stack = append(stack, rootKids[k])
	}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch t.typ(n) {
		case ";", "\n", "comment":
			continue
		case "list":
			kids := t.Nodes[n].Children
			if len(kids) != 3 {
				return false
			}
			op := t.typ(kids[1])
			if op != ";" && op != "\n" && op != "&&" {
				return false
			}
			stack = append(stack, kids[2], kids[0])
			continue
		}
		stmts = append(stmts, n)
	}
	for _, st := range stmts {
		if pureAssignNode(t, st) {
			continue
		}
		if t.typ(st) != "command" {
			return false
		}
		for _, c := range t.Nodes[st].Children {
			if t.typ(c) == "variable_assignment" {
				return false
			}
		}
		name := t.Nodes[st].Name
		if name < 0 || t.text(name) != "cd" {
			return false
		}
		tail := strings.TrimLeft(pystr.DecodeReplace(src[t.Nodes[st].End:]), " \t")
		if tail == "" || strings.HasPrefix(tail, "\n") || strings.HasPrefix(tail, "&&") {
			return true
		}
		return strings.HasPrefix(tail, ";") && !strings.HasPrefix(tail, ";;")
	}
	return false
}

func resolveEnvLong(arg string) (name string, value *string, kind string, ok bool) {
	n, v, eq := strings.Cut(arg, "=")
	full := n
	if _, exact := envLongOpts[n]; !exact {
		found := ""
		count := 0
		for k := range envLongOpts {
			if strings.HasPrefix(k, n) {
				found = k
				count++
			}
		}
		if len(n) <= 2 || count != 1 {
			return "", nil, "", false
		}
		full = found
	}
	kind = envLongOpts[full]
	if eq && kind == "n" {
		return "", nil, "", false
	}
	if eq {
		return full, &v, kind, true
	}
	return full, nil, kind, true
}

// EnvChildEnv is shell_decompose.env_child_env.
func EnvChildEnv(cmd SimpleCommand) map[string]string {
	head := ""
	if cmd.Head != nil {
		head = *cmd.Head
	}
	base := head[strings.LastIndex(head, "/")+1:]
	if !localEnvHead[base] {
		return map[string]string{}
	}
	out := make(map[string]string, len(cmd.ChildEnv))
	for _, kv := range cmd.ChildEnv {
		out[kv.Name] = kv.Value
	}
	if base != "env" {
		return out
	}
	words := cmd.Words
	n := len(words)
	for i := 0; i < n; {
		w := words[i]
		t := w.Text
		if !w.Literal && (strings.HasPrefix(t, "-") || !strings.Contains(t, "=")) {
			return map[string]string{}
		}
		if t == "--" {
			break
		}
		if t == "-" {
			clear(out)
			i++
			continue
		}
		if strings.HasPrefix(t, "--") {
			name, val, kind, ok := resolveEnvLong(t)
			if !ok || name == "--split-string" {
				return map[string]string{}
			}
			if name == "--ignore-environment" {
				clear(out)
				i++
				continue
			}
			if name == "--unset" {
				if val != nil {
					delete(out, *val)
					i++
				} else if i+1 < n {
					if words[i+1].Literal {
						delete(out, words[i+1].Text)
					} else {
						clear(out)
					}
					i += 2
				} else {
					i++
				}
				continue
			}
			if kind == "v" && val == nil {
				i += 2
			} else {
				i++
			}
			continue
		}
		if strings.HasPrefix(t, "-") {
			skip := 1
			for j := 1; j < len(t); j++ {
				c := t[j]
				if c == 'i' {
					clear(out)
					continue
				}
				if !strings.ContainsRune("uCSa", rune(c)) {
					continue
				}
				rest := t[j+1:]
				if c == 'S' {
					return map[string]string{}
				}
				if c == 'u' {
					if rest != "" {
						delete(out, rest)
						skip = 1
					} else if i+1 < n {
						if words[i+1].Literal {
							delete(out, words[i+1].Text)
						} else {
							clear(out)
						}
						skip = 2
					} else {
						skip = 1
					}
				} else if rest != "" {
					skip = 1
				} else {
					skip = 2
				}
				break
			}
			i += skip
			continue
		}
		if strings.Contains(t, "=") && !strings.HasPrefix(t, "=") {
			k, v, _ := strings.Cut(t, "=")
			if w.Literal {
				out[k] = v
			} else {
				delete(out, k)
			}
			i++
			continue
		}
		break
	}
	return out
}

// EnvCommandIndex is shell_decompose.env_command_index.
func EnvCommandIndex(words []Word) int {
	n := len(words)
	for i := 0; i < n; {
		t := words[i].Text
		if t == "--" {
			return i + 1
		}
		if t == "-" {
			i++
			continue
		}
		if strings.HasPrefix(t, "--") {
			name, val, kind, ok := resolveEnvLong(t)
			if !ok || name == "--split-string" {
				return n
			}
			if kind == "v" && val == nil {
				i += 2
			} else {
				i++
			}
			continue
		}
		if strings.HasPrefix(t, "-") {
			skip := 1
			for j := 1; j < len(t); j++ {
				c := t[j]
				if !strings.ContainsRune("uCSa", rune(c)) {
					continue
				}
				if c == 'S' {
					return n
				}
				if t[j+1:] != "" {
					skip = 1
				} else {
					skip = 2
				}
				break
			}
			i += skip
			continue
		}
		if strings.Contains(t, "=") && !strings.HasPrefix(t, "=") {
			i++
			continue
		}
		return i
	}
	return n
}

// ReadLine is shell_decompose.read_line.
func ReadLine(command string) Line {
	return ReadLineEnv(command, nil)
}

// ReadLineEnv is shell_decompose.read_line(command, initial_env).
func ReadLineEnv(command string, initialEnv map[string]string) Line {
	first := readLine(command, initialEnv)
	if !strings.Contains(command, "\\\n") {
		return first
	}
	joined := readLine(strings.ReplaceAll(command, "\\\n", ""), initialEnv)
	if !joined.OK || !first.OK {
		return joined
	}
	seen := map[string]bool{}
	for _, c := range first.Commands {
		seen[c.Text] = true
	}
	out := append([]SimpleCommand{}, first.Commands...)
	for _, c := range joined.Commands {
		if !seen[c.Text] {
			out = append(out, c)
		}
	}
	rseen := map[string]bool{}
	for _, r := range first.Redirects {
		rseen[r.Text] = true
	}
	reds := append([]Word{}, first.Redirects...)
	for _, r := range joined.Redirects {
		if !rseen[r.Text] {
			reds = append(reds, r)
		}
	}
	assigns := first.Assigns
	if len(assigns) == 0 {
		assigns = joined.Assigns
	}
	return Line{
		OK:          true,
		Commands:    out,
		AndChain:    first.AndChain && joined.AndChain,
		Redirects:   reds,
		Assigns:     assigns,
		HasHeredoc:  first.HasHeredoc || joined.HasHeredoc,
		FirstCdSure: first.FirstCdSure && joined.FirstCdSure,
	}
}

type readItem struct {
	kind     byte // 0=node, 1=bind, 2=mark_export
	node     int
	env      map[string]string
	exported map[string]bool
	name     string
	value    *string
	isExport bool
}

func copyEnv(env map[string]string) map[string]string {
	out := make(map[string]string, len(env))
	for k, v := range env {
		out[k] = v
	}
	return out
}

func copySet(s map[string]bool) map[string]bool {
	out := make(map[string]bool, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}

// readLine is _read_line.
func readLine(command string, initialEnv map[string]string) Line {
	src, encErr := pystr.EncodeUTF8(command)
	if encErr != nil {
		// command.encode("utf-8") raises on a lone surrogate; the rules'
		// catch turns that into a hit, as the oracle's except does.
		panic(encErr)
	}
	var t tree
	settled := false
	for k := 0; k < maxFusionSplitDepth; k++ {
		t = parse(src)
		if t.HasError {
			return Line{Reason: "malformed shell (parse error)"}
		}
		fused := fusedOffsets(t, src)
		if len(fused) == 0 {
			settled = true
			break
		}
		ends := map[int]bool{}
		for _, n := range preorder(t, 0) {
			if t.typ(n) == "comment" {
				ends[t.Nodes[n].End] = true
			}
		}
		rewritten := (&walker{}).rewriteFusedNewlines(src, fused, ends, 1)
		if string(rewritten) == string(src) || parse(rewritten).HasError {
			return Line{Reason: "ambiguous shell (bare newline inside command — parser statement fusion)"}
		}
		src = rewritten
	}
	if !settled {
		return Line{Reason: "ambiguous shell (fusion repair did not settle)"}
	}

	var out []SimpleCommand
	var redirects []Word
	var lineAssigns []Assign
	hasHeredoc := false

	command1 := func(i int, env map[string]string, exported map[string]bool) {
		n := t.Nodes[i]
		var head *string
		if n.Name >= 0 && len(t.Nodes[n.Name].Children) == 1 {
			head = wordText(t, t.Nodes[n.Name].Children[0], env)
		}
		var words []Word
		var assigns []Assign
		seenName := false
		for _, c := range n.Children {
			if n.Name >= 0 && c == n.Name {
				seenName = true
				continue
			}
			if !seenName {
				if t.typ(c) == "variable_assignment" {
					kids := t.Nodes[c].Children
					if len(kids) > 0 && t.typ(kids[0]) == "variable_name" {
						var v *string
						if len(kids) > 2 {
							v = wordText(t, kids[2], env)
						} else {
							v = strp("")
						}
						assigns = append(assigns, Assign{Name: t.text(kids[0]), Value: v})
					}
				}
				continue
			}
			if notWords[t.typ(c)] {
				continue
			}
			if v := wordText(t, c, env); v != nil {
				words = append(words, Word{*v, true})
			} else {
				words = append(words, Word{t.text(c), false})
			}
		}
		cenv := map[string]string{}
		for k := range exported {
			if v, ok := env[k]; ok {
				cenv[k] = v
			}
		}
		for _, a := range assigns {
			if a.Value == nil {
				delete(cenv, a.Name)
			} else {
				cenv[a.Name] = *a.Value
			}
		}
		var childEnv []EnvPair
		if len(cenv) > 0 {
			keys := make([]string, 0, len(cenv))
			for k := range cenv {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			childEnv = make([]EnvPair, 0, len(keys))
			for _, k := range keys {
				childEnv = append(childEnv, EnvPair{Name: k, Value: cenv[k]})
			}
		}
		out = append(out, SimpleCommand{Head: head, Words: words, Text: t.text(i), Assigns: assigns, ChildEnv: childEnv})
	}

	startEnv := map[string]string{}
	startExp := map[string]bool{}
	for k, v := range initialEnv {
		startEnv[k] = v
		startExp[k] = true
	}
	stack := []readItem{{node: 0, env: startEnv, exported: startExp}}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if it.kind == 1 {
			if it.value == nil {
				delete(it.env, it.name)
				delete(it.exported, it.name)
			} else {
				it.env[it.name] = *it.value
				if it.isExport || it.name == "HOME" {
					it.exported[it.name] = true
				}
			}
			continue
		}
		if it.kind == 2 {
			if _, ok := it.env[it.name]; ok {
				it.exported[it.name] = true
			}
			continue
		}
		node, env, exported := it.node, it.env, it.exported
		if t.Nodes[node].Missing {
			return Line{Reason: "malformed shell (missing token)"}
		}
		var todo []readItem
		kids := t.Nodes[node].Children
		switch {
		case t.typ(node) == "for_statement":
			variable, body, values, _ := loopParts(t, node)
			texts := make([]*string, len(values))
			unroll := variable >= 0 && body >= 0 && len(values) > 0 && len(values) <= maxLoopValues
			for k, v := range values {
				texts[k] = wordText(t, v, env)
				if texts[k] == nil || strings.ContainsAny(*texts[k], "*?[") {
					unroll = false
				}
			}
			if unroll {
				for _, v := range values {
					todo = append(todo, readItem{node: v, env: env, exported: exported})
				}
				for _, x := range texts {
					e := copyEnv(env)
					e[t.text(variable)] = *x
					todo = append(todo, readItem{node: body, env: e, exported: copySet(exported)})
				}
			} else {
				inner := copyEnv(env)
				innerExp := copySet(exported)
				if variable >= 0 {
					delete(inner, t.text(variable))
					delete(innerExp, t.text(variable))
				}
				for _, c := range kids {
					todo = append(todo, readItem{node: c, env: inner, exported: innerExp})
				}
			}
		case t.typ(node) == "declaration_command":
			if plainDeclaration(t, node) {
				isExp := len(kids) > 0 && t.typ(kids[0]) == "export"
				for _, c := range kids {
					todo = append(todo, readItem{node: c, env: env, exported: exported})
					if isExp && t.typ(c) == "variable_name" {
						todo = append(todo, readItem{kind: 2, env: env, exported: exported, name: t.text(c)})
					}
				}
			} else {
				for _, c := range kids {
					todo = append(todo, readItem{node: c, env: env, exported: exported})
				}
				for _, c := range kids {
					if t.typ(c) == "variable_name" {
						todo = append(todo, readItem{kind: 1, env: env, exported: exported, name: t.text(c)})
					} else if t.typ(c) == "variable_assignment" && len(t.Nodes[c].Children) > 0 && t.typ(t.Nodes[c].Children[0]) == "variable_name" {
						todo = append(todo, readItem{kind: 1, env: env, exported: exported, name: t.text(t.Nodes[c].Children[0])})
					}
				}
			}
		case t.typ(node) == "unset_command":
			for _, c := range kids {
				todo = append(todo, readItem{node: c, env: env, exported: exported})
			}
			for _, c := range kids {
				if t.typ(c) == "variable_name" {
					todo = append(todo, readItem{kind: 1, env: env, exported: exported, name: t.text(c)})
				}
			}
		case scopedNodes[t.typ(node)]:
			inner := copyEnv(env)
			innerExp := copySet(exported)
			for _, c := range kids {
				todo = append(todo, readItem{node: c, env: inner, exported: innerExp})
			}
		case t.typ(node) == "variable_assignment":
			for _, c := range kids {
				todo = append(todo, readItem{node: c, env: env, exported: exported})
			}
			if len(kids) > 0 && t.typ(kids[0]) == "variable_name" {
				vname := t.text(kids[0])
				if binds(t, node) {
					var v *string
					if len(kids) > 2 {
						v = wordText(t, kids[2], env)
					} else {
						v = strp("")
					}
					lineAssigns = append(lineAssigns, Assign{Name: vname, Value: v})
					p := t.Nodes[node].Parent
					isExp := p >= 0 && t.typ(p) == "declaration_command" && len(t.Nodes[p].Children) > 0 && t.typ(t.Nodes[p].Children[0]) == "export"
					todo = append(todo, readItem{kind: 1, env: env, exported: exported, name: vname, value: v, isExport: isExp})
				} else if t.Nodes[node].Parent < 0 || t.typ(t.Nodes[node].Parent) != "command" {
					todo = append(todo, readItem{kind: 1, env: env, exported: exported, name: vname})
				}
			}
		default:
			if t.typ(node) == "command" {
				command1(node, env, exported)
			} else if t.typ(node) == "file_redirect" {
				if dest := redirectDest(t, node); dest >= 0 {
					if v := wordText(t, dest, env); v != nil {
						redirects = append(redirects, Word{*v, true})
					} else {
						redirects = append(redirects, Word{t.text(dest), false})
					}
				}
			} else if t.typ(node) == "heredoc_body" {
				hasHeredoc = true
			}
			for _, c := range kids {
				todo = append(todo, readItem{node: c, env: env, exported: exported})
			}
		}
		for k := len(todo) - 1; k >= 0; k-- {
			stack = append(stack, todo[k])
		}
	}
	return Line{
		OK:          true,
		Commands:    out,
		AndChain:    andChain(t, len(out)),
		Redirects:   redirects,
		Assigns:     lineAssigns,
		HasHeredoc:  hasHeredoc,
		FirstCdSure: firstCdSure(t, src),
	}
}

// andChain is shell_decompose._and_chain: the program is one statement, a
// list of plain commands joined only by &&, and those are all the commands
// the line runs.
func andChain(t tree, nCommands int) bool {
	root := t.Nodes[0].Children
	if len(root) != 1 {
		return false
	}
	leaves := 0
	stack := []int{root[0]}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if t.typ(n) == "command" {
			leaves++
			continue
		}
		kids := t.Nodes[n].Children
		if t.typ(n) != "list" || len(kids) != 3 || t.typ(kids[1]) != "&&" {
			return false
		}
		stack = append(stack, kids[0], kids[2])
	}
	return leaves == nCommands
}
