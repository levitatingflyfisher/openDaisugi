package warden

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"daisugi-verify/internal/lazyre"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/tsbash"
	"daisugi-verify/internal/verify"
)

// Environment variables that let an attacker smuggle arbitrary command
// execution, library preloading, or interpreter startup hooks through
// otherwise allowlisted binaries.
var dangerousEnvVars = []string{
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG_GLOBAL",
	"GIT_CONFIG_SYSTEM",
	// Where git finds its repository or config file; either can hold
	// core.fsmonitor or another key that runs a command.
	"GIT_DIR",
	"GIT_COMMON_DIR",
	"GIT_CONFIG",
	"GIT_SSH_COMMAND",
	"GIT_SSH",
	"GIT_EXEC_PATH",
	"GIT_ASKPASS",
	"GIT_TEMPLATE_DIR",
	"GIT_EXTERNAL_DIFF",
	"GIT_PAGER",
	"GIT_EDITOR",
	"LESSOPEN",
	"LESSCLOSE",
	"LESSKEY",
	"PAGER",
	"MANPAGER",
	"EDITOR",
	"VISUAL",
	"LD_PRELOAD",
	"LD_LIBRARY_PATH",
	"LD_AUDIT",
	"DYLD_INSERT_LIBRARIES",
	"PYTHONPATH",
	"PYTHONSTARTUP",
	"PYTHONUSERBASE",
	"NODE_OPTIONS",
	"PERL5OPT",
	"PERL5LIB",
	"RUBYOPT",
	"RUBYLIB",
	"BASH_ENV",
	"ENV",
	"ZDOTDIR",
	"CDPATH",
	"IFS",
	"PROMPT_COMMAND",
}

var dangerousEnvSet = func() map[string]bool {
	m := make(map[string]bool, len(dangerousEnvVars))
	for _, k := range dangerousEnvVars {
		m[k] = true
	}
	return m
}()

var dangerousEnvPrefixes = []string{
	"GIT_CONFIG_KEY_",
	"GIT_CONFIG_VALUE_",
	"BASH_FUNC_",
}

// Pager disable idioms (empty string or plain cat with no arguments) do not
// execute arbitrary commands.
var inertPagerVars = map[string]bool{
	"GIT_PAGER": true,
	"PAGER":     true,
	"MANPAGER":  true,
}

var inertPagerValues = map[string]bool{
	"":    true,
	"cat": true,
}

var envValueOpts = map[string]bool{
	"-u":      true,
	"--unset": true,
	"-C":      true,
	"--chdir": true,
	"-a":      true,
	"--argv0": true,
}

var envSplitOpts = map[string]bool{
	"-S":             true,
	"--split-string": true,
}

// Builtins that set a variable named by a plain word, with no `=` word:
// every operand of these may be the name. printf names it only after -v.
var namingBuiltins = map[string]bool{
	"read":      true,
	"mapfile":   true,
	"readarray": true,
	"getopts":   true,
}

// ${NAME:=value} and ${NAME=value} assign NAME as they expand.
var defaultAssignRe = lazyre.New(`\$\{([A-Za-z_][A-Za-z0-9_]*):?=`)

// namesBoundBy is shell_decompose._names_bound_by: the dangerous names a
// builtin sets without an `=` word.
func namesBoundBy(head string, args []string) []string {
	base := head
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	var out []string
	if namingBuiltins[base] {
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				out = append(out, a)
			}
		}
	} else if base == "printf" {
		for i, a := range args {
			if a == "-v" && i+1 < len(args) {
				out = append(out, args[i+1])
			} else if strings.HasPrefix(a, "-v") && len(a) > 2 {
				out = append(out, a[2:])
			}
		}
	}
	var names []string
	for _, a := range out {
		a = strings.Trim(a, "'\"")
		if isDangerousEnvVar(a) {
			names = append(names, a)
		}
	}
	return names
}

func defaultAssigns(command string, found []string) []string {
	seen := map[string]bool{}
	for _, f := range found {
		seen[f] = true
	}
	for _, m := range defaultAssignRe().FindAllStringSubmatch(command, -1) {
		if isDangerousEnvVar(m[1]) && !seen[m[1]] {
			seen[m[1]] = true
			found = append(found, m[1])
		}
	}
	return found
}

var envNotWords = map[string]bool{
	"file_redirect":       true,
	"heredoc_redirect":    true,
	"herestring_redirect": true,
	"variable_assignment": true,
}

var envDeclKeywords = map[string]bool{
	"export":   true,
	"readonly": true,
	"declare":  true,
	"typeset":  true,
}

func isDangerousEnvVar(name string) bool {
	if dangerousEnvSet[name] {
		return true
	}
	for _, p := range dangerousEnvPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func isSmugglingBinding(name string, value *string) bool {
	if !isDangerousEnvVar(name) {
		return false
	}
	if inertPagerVars[name] && value != nil && inertPagerValues[*value] {
		return false
	}
	return true
}

func tsLiteralText(t *tsbash.Tree, idx int) *string {
	n := t.Nodes[idx]
	switch n.Type {
	case "word":
		s := pystr.DecodeReplace(t.Text(idx))
		return &s
	case "raw_string":
		s := pystr.DecodeReplace(t.Text(idx))
		if len(s) >= 2 {
			inner := s[1 : len(s)-1]
			return &inner
		}
		empty := ""
		return &empty
	case "string":
		var b strings.Builder
		for _, c := range n.Children {
			ct := t.Nodes[c].Type
			if ct == `"` {
				continue
			}
			if ct != "string_content" {
				return nil
			}
			b.WriteString(pystr.DecodeReplace(t.Text(c)))
		}
		s := b.String()
		return &s
	}
	return nil
}

func splitEnvPayload(payload string) []string {
	tokens, err := verify.ShlexSplit(payload)
	if err != nil {
		return pySplit(payload)
	}
	return tokens
}

func scanEnvTokens(tokens []string, record func(string)) {
	n := len(tokens)
	for i := 0; i < n; {
		tok := tokens[i]
		if tok == "--" {
			break
		}
		if envValueOpts[tok] {
			i += 2
			continue
		}
		if envSplitOpts[tok] {
			if i+1 < n {
				scanEnvTokens(splitEnvPayload(tokens[i+1]), record)
			}
			i += 2
			continue
		}
		if strings.HasPrefix(tok, "--split-string=") {
			_, payload, _ := strings.Cut(tok, "=")
			scanEnvTokens(splitEnvPayload(payload), record)
			i++
			continue
		}
		if strings.HasPrefix(tok, "-S") && len(tok) > 2 {
			scanEnvTokens(splitEnvPayload(tok[2:]), record)
			i++
			continue
		}
		if strings.HasPrefix(tok, "-") {
			i++
			continue
		}
		if k, v, ok := strings.Cut(tok, "="); ok {
			if isSmugglingBinding(k, &v) {
				record(k)
			}
			i++
			continue
		}
		break
	}
}

func fallbackDangerousEnv(command string) []string {
	tokens := splitEnvPayload(command)
	var found []string
	seen := map[string]bool{}
	record := func(name string) {
		if !seen[name] {
			seen[name] = true
			found = append(found, name)
		}
	}
	atHead := true
	inDecl := false
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch tok {
		case ";", "&&", "||", "|", "(", ")":
			atHead = true
			inDecl = false
			continue
		}
		if atHead && (tok == "export" || tok == "declare" || tok == "typeset" || tok == "local" || tok == "readonly") {
			inDecl = true
			atHead = false
			continue
		}
		if atHead && basename(tok) == "env" {
			scanEnvTokens(tokens[i+1:], record)
			atHead = false
			continue
		}
		if atHead {
			j := i + 1
			for j < len(tokens) {
				switch tokens[j] {
				case ";", "&&", "||", "|", "(", ")":
					goto bound
				}
				j++
			}
		bound:
			for _, k := range namesBoundBy(tok, tokens[i+1:j]) {
				record(k)
			}
		}
		if inDecl && !strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-") && isDangerousEnvVar(tok) {
			record(tok)
			continue
		}
		if (atHead || inDecl) && strings.HasPrefix(tok, "-") {
			continue
		}
		if (atHead || inDecl) && !strings.HasPrefix(tok, "-") {
			if k, v, ok := strings.Cut(tok, "="); ok {
				if isSmugglingBinding(k, &v) {
					record(k)
				}
				continue
			}
		}
		atHead = false
		inDecl = false
	}
	return found
}

// findDangerousEnvAssignments is shell_decompose.find_dangerous_env_assignments.
func findDangerousEnvAssignments(command string) []string {
	if command == "" {
		return nil
	}
	src, encErr := pystr.EncodeUTF8(command)
	if encErr != nil {
		return defaultAssigns(command, fallbackDangerousEnv(command))
	}
	t, err := tsbash.Parse(src)
	if err != nil || t.HasError {
		return defaultAssigns(command, fallbackDangerousEnv(command))
	}
	var found []string
	seen := map[string]bool{}
	record := func(name string) {
		if !seen[name] {
			seen[name] = true
			found = append(found, name)
		}
	}

	for i := range t.Nodes {
		n := t.Nodes[i]
		switch n.Type {
		case "variable_assignment":
			kids := n.Children
			if len(kids) >= 2 && (t.Nodes[kids[1]].Type == "=" || t.Nodes[kids[1]].Type == "+=") {
				varName := pystr.DecodeReplace(t.Text(kids[0]))
				var val *string
				if len(kids) <= 2 {
					empty := ""
					val = &empty
				} else {
					val = tsLiteralText(t, kids[2])
				}
				if isSmugglingBinding(varName, val) {
					record(varName)
				}
			}
		case "declaration_command":
			for _, child := range n.Children {
				ct := t.Nodes[child].Type
				if ct == "variable_assignment" {
					continue
				}
				if lit := tsLiteralText(t, child); lit != nil {
					if !strings.HasPrefix(*lit, "-") {
						if k, v, ok := strings.Cut(*lit, "="); ok {
							if isSmugglingBinding(k, &v) {
								record(k)
							}
						}
					}
				} else if !envDeclKeywords[ct] {
					raw := pystr.DecodeReplace(t.Text(child))
					if !strings.HasPrefix(raw, "-") {
						if k, _, ok := strings.Cut(raw, "="); ok {
							k = strings.Trim(k, "'\"")
							if isDangerousEnvVar(k) {
								record(k)
							}
						}
					}
				}
				bare := ""
				if lit := tsLiteralText(t, child); lit != nil {
					bare = *lit
				} else if !envDeclKeywords[ct] {
					bare = strings.Trim(pystr.DecodeReplace(t.Text(child)), "'\"")
				}
				if bare != "" && !strings.Contains(bare, "=") && !strings.HasPrefix(bare, "-") && isDangerousEnvVar(bare) {
					record(bare)
				}
			}
		case "command":
			if n.Name >= 0 {
				headRaw := pystr.DecodeReplace(t.Text(n.Name))
				if basename(headRaw) == "env" {
					var envArgs []string
					for _, child := range n.Children {
						if child == n.Name || envNotWords[t.Nodes[child].Type] {
							continue
						}
						if lit := tsLiteralText(t, child); lit != nil {
							envArgs = append(envArgs, *lit)
						} else {
							raw := pystr.DecodeReplace(t.Text(child))
							if !strings.HasPrefix(raw, "-") {
								if k, _, ok := strings.Cut(raw, "="); ok {
									k = strings.Trim(k, "'\"")
									if isDangerousEnvVar(k) {
										record(k)
									}
								}
							}
							envArgs = append(envArgs, raw)
						}
					}
					scanEnvTokens(envArgs, record)
				} else {
					var args []string
					for _, child := range n.Children {
						if child == n.Name || envNotWords[t.Nodes[child].Type] {
							continue
						}
						if lit := tsLiteralText(t, child); lit != nil {
							args = append(args, *lit)
						} else {
							args = append(args, pystr.DecodeReplace(t.Text(child)))
						}
					}
					for _, k := range namesBoundBy(headRaw, args) {
						record(k)
					}
				}
			}
		}
	}
	return defaultAssigns(command, found)
}

// Awk shell and network escape auditing (verify._audit_awk_program,
// verify._check_awk_command).
var (
	awkHeads = map[string]bool{
		"awk":  true,
		"gawk": true,
		"mawk": true,
		"nawk": true,
	}
	awkInetRe  = lazyre.New(`(?i)/(?:inet|inet4|inet6|dev/tcp|dev/udp)/`)
	awkKwRegex = map[string]bool{
		"return": true,
		"print":  true,
		"printf": true,
		"if":     true,
		"while":  true,
		"else":   true,
		"do":     true,
		"in":     true,
	}
)

const awkMaxScriptBytes = 256 * 1024

func isAwkAlnum(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func skipAwkWSAndComments(runes []rune, i int) int {
	n := len(runes)
	for i < n {
		c := runes[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
		} else if c == '#' {
			for i < n && runes[i] != '\n' {
				i++
			}
		} else {
			break
		}
	}
	return i
}

// auditAwkProgram is verify._audit_awk_program. Returns "" when safe, or the
// refusal reason naming the disallowed primitive.
func auditAwkProgram(prog string) string {
	runes := []rune(prog)
	n := len(runes)
	i := 0
	prev := "start"
	for i < n {
		c := runes[i]
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '\n' {
			prev = "op"
			i++
			continue
		}
		if c == '#' {
			for i < n && runes[i] != '\n' {
				i++
			}
			continue
		}
		if c == '"' {
			i++
			var buf []rune
			for i < n && runes[i] != '"' {
				if runes[i] == '\\' && i+1 < n {
					buf = append(buf, runes[i+1])
					i += 2
				} else {
					buf = append(buf, runes[i])
					i++
				}
			}
			if i < n {
				i++
			}
			if awkInetRe().MatchString(string(buf)) {
				return "/inet/ network socket primitive"
			}
			prev = "str"
			continue
		}
		if c == '/' && (prev == "start" || prev == "op" || prev == "kw_regex") {
			i++
			inClass := false
			for i < n {
				ch := runes[i]
				if ch == '\\' && i+1 < n {
					i += 2
					continue
				}
				if ch == '[' && !inClass {
					inClass = true
					i++
					continue
				}
				if ch == ']' && inClass {
					inClass = false
					i++
					continue
				}
				if ch == '/' && !inClass {
					i++
					break
				}
				i++
			}
			prev = "str"
			continue
		}
		if c == '@' {
			j := i + 1
			for j < n && (isAwkAlnum(runes[j]) || runes[j] == '_') {
				j++
			}
			directive := string(runes[i+1 : j])
			if directive == "load" {
				return "@load extension directive"
			}
			if directive != "" {
				// @include pulls in a file the warden does not read, and
				// @name(...) is gawk's indirect call, which reaches system().
				return "@" + directive + " directive or indirect call"
			}
			prev = "op"
			i = j
			continue
		}
		if c == '|' {
			if i+1 < n && runes[i+1] == '&' {
				return "|& coprocess pipe"
			}
			if i+1 < n && runes[i+1] == '|' {
				prev = "op"
				i += 2
				continue
			}
			nxt := skipAwkWSAndComments(runes, i+1)
			end := nxt
			for end < n && (isAwkAlnum(runes[end]) || runes[end] == '_') {
				end++
			}
			if string(runes[nxt:end]) == "getline" {
				return "piped getline command execution"
			}
			return "output pipe command execution"
		}
		if unicode.IsLetter(c) || c == '_' {
			j := i + 1
			for j < n && (isAwkAlnum(runes[j]) || runes[j] == '_') {
				j++
			}
			ident := string(runes[i:j])
			if ident == "system" {
				nxt := skipAwkWSAndComments(runes, j)
				if nxt < n && runes[nxt] == '(' {
					return "system() shell execution"
				}
			}
			if awkKwRegex[ident] {
				prev = "kw_regex"
			} else {
				prev = "word"
			}
			i = j
			continue
		}
		if unicode.IsDigit(c) {
			j := i + 1
			for j < n && (unicode.IsDigit(runes[j]) || runes[j] == '.' || runes[j] == 'e' || runes[j] == 'E') {
				j++
			}
			prev = "num"
			i = j
			continue
		}
		if c == ')' || c == ']' {
			prev = "close"
			i++
			continue
		}
		if c == '$' {
			prev = "dollar"
			i++
			continue
		}
		prev = "op"
		i++
	}
	return ""
}

func (r *runner) pathMatchesAnyChecked(path string, globs []string) bool {
	defer func() {
		if p := recover(); p != nil {
			if g, ok := p.(verify.GlobTooComplex); ok {
				panic(pystr.NewException("GlobTooComplex", fmt.Sprintf(
					"file glob %s is too complex to match: more than %d steps", pystr.Repr(g.Glob), g.Limit)))
			}
			panic(p)
		}
	}()
	return verify.PathMatchesAny(path, globs)
}

// checkAwkCommand is verify._check_awk_command.
func (r *runner) checkAwkCommand(command, step string, env *envelope) []violation {
	tokens, err := verify.ShlexSplit(command)
	if err != nil {
		fields := pySplit(pyStrip(command))
		headGuess := ""
		if len(fields) > 0 {
			headGuess = fields[0]
		}
		if awkHeads[basename(headGuess)] {
			return []violation{{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' awk command could not be tokenized safely", step),
				Detail:  kv("step", step, "awk_primitive", "unparseable", "command", command),
			}}
		}
		return nil
	}
	start := 0
	for start < len(tokens) && isEnvAssign(tokens[start]) {
		start++
	}
	tokens = tokens[start:]
	if len(tokens) == 0 {
		return nil
	}
	headBase := basename(tokens[0])
	if !awkHeads[headBase] {
		return nil
	}

	var violations []violation
	var programs []string
	var scriptFiles []string
	args := tokens[1:]
	n := len(args)
	endOpts := false
	for i := 0; i < n; {
		tok := args[i]
		i++
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") && tok != "-" {
			if tok == "-l" || tok == "--load" || strings.HasPrefix(tok, "-l") || strings.HasPrefix(tok, "--load=") {
				violations = append(violations, violation{
					Stage:   "permissions",
					Message: fmt.Sprintf("Step '%s' %s dynamic extension loading (-l/--load) is not allowed", step, headBase),
					Detail:  kv("step", step, "awk_primitive", "load_extension"),
				})
				if (tok == "-l" || tok == "--load") && i < n {
					i++
				}
				continue
			}
			if tok == "-e" || tok == "--source" {
				if i < n {
					programs = append(programs, args[i])
					i++
				}
				continue
			}
			if strings.HasPrefix(tok, "--source=") {
				_, val, _ := strings.Cut(tok, "=")
				programs = append(programs, val)
				continue
			}
			if strings.HasPrefix(tok, "-e") && len(tok) > 2 {
				programs = append(programs, tok[2:])
				continue
			}
			if tok == "-f" || tok == "--file" || tok == "-i" || tok == "--include" || tok == "-E" || tok == "--exec" {
				if i < n {
					scriptFiles = append(scriptFiles, args[i])
					i++
				}
				continue
			}
			if strings.HasPrefix(tok, "--file=") || strings.HasPrefix(tok, "--include=") || strings.HasPrefix(tok, "--exec=") {
				_, val, _ := strings.Cut(tok, "=")
				scriptFiles = append(scriptFiles, val)
				continue
			}
			if len(tok) > 2 && (tok[:2] == "-f" || tok[:2] == "-i" || tok[:2] == "-E") {
				scriptFiles = append(scriptFiles, tok[2:])
				continue
			}
			if tok == "-F" || tok == "--field-separator" || tok == "-v" || tok == "--assign" || tok == "-W" {
				if i < n {
					i++
				}
				continue
			}
			continue
		}
		if len(programs) == 0 && len(scriptFiles) == 0 {
			programs = append(programs, tok)
			endOpts = true
		}
	}

	for _, prog := range programs {
		if bad := auditAwkProgram(prog); bad != "" {
			violations = append(violations, violation{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' %s uses disallowed %s", step, headBase, bad),
				Detail:  kv("step", step, "awk_primitive", bad, "command", command),
			})
		}
	}

	for _, sf := range scriptFiles {
		if sf == "-" {
			violations = append(violations, violation{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' %s -f - reads an unverified script from stdin", step, headBase),
				Detail:  kv("step", step, "awk_primitive", "stdin_script"),
			})
			continue
		}
		if strings.ContainsAny(sf, "$`") || strings.HasPrefix(sf, "~") {
			violations = append(violations, violation{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' %s script file '%s' cannot be statically placed inside file_read scope", step, headBase, sf),
				Detail:  kv("step", step, "awk_primitive", "unresolvable_script_file"),
			})
			continue
		}
		var resolved string
		hasResolved := false
		if isabs(sf) {
			resolved = normpath(sf)
			hasResolved = true
		} else if r.dialectBase != "" && isabs(r.dialectBase) {
			resolved = normpath(join(r.dialectBase, sf))
			hasResolved = true
		}
		if !verify.CoversEverything(env.FileRead) {
			if !hasResolved || !r.pathMatchesAnyChecked(resolved, env.FileRead) {
				violations = append(violations, violation{
					Stage:   "permissions",
					Message: fmt.Sprintf("Step '%s' %s script file '%s' is outside file_read scope %s", step, headBase, sf, pyjson.ReprList(env.FileRead)),
					Detail:  kv("step", step, "awk_primitive", "script_outside_scope"),
				})
				continue
			}
			real, isLoop := resolveSymlinksClean(resolved, r.dialectBase)
			if isLoop || (real != "" && !r.pathMatchesAnyChecked(real, resolvedScopeGlobs(env.FileRead))) {
				violations = append(violations, violation{
					Stage:   "permissions",
					Message: fmt.Sprintf("Step '%s' %s script file '%s' resolves outside file_read scope %s", step, headBase, sf, pyjson.ReprList(env.FileRead)),
					Detail:  kv("step", step, "awk_primitive", "script_outside_scope"),
				})
				continue
			}
		}
		if st, err := os.Stat(resolved); !hasResolved || err != nil || !st.Mode().IsRegular() {
			// Fail closed: a script that is missing now (written later on
			// the same line), or is not a regular file, cannot be audited.
			violations = append(violations, violation{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' %s script file '%s' is missing or is not a regular file", step, headBase, sf),
				Detail:  kv("step", step, "awk_primitive", "script_not_regular_file"),
			})
			continue
		}
		fh, openErr := os.Open(resolved)
		if openErr != nil {
			violations = append(violations, violation{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' %s script file '%s' could not be read", step, headBase, sf),
				Detail:  kv("step", step, "awk_primitive", "unreadable_script_file"),
			})
			continue
		}
		rawBytes, readErr := io.ReadAll(io.LimitReader(fh, awkMaxScriptBytes+1))
		_ = fh.Close()
		if readErr != nil {
			violations = append(violations, violation{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' %s script file '%s' could not be read", step, headBase, sf),
				Detail:  kv("step", step, "awk_primitive", "unreadable_script_file"),
			})
			continue
		}
		if len(rawBytes) > awkMaxScriptBytes {
			violations = append(violations, violation{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' %s script file '%s' exceeds max audited size", step, headBase, sf),
				Detail:  kv("step", step, "awk_primitive", "script_too_large"),
			})
			continue
		}
		if bad := auditAwkProgram(pystr.DecodeReplace(rawBytes)); bad != "" {
			violations = append(violations, violation{
				Stage:   "permissions",
				Message: fmt.Sprintf("Step '%s' %s script file '%s' uses disallowed %s", step, headBase, sf, bad),
				Detail:  kv("step", step, "awk_primitive", bad, "script_file", sf),
			})
		}
	}
	return violations
}
