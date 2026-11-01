package verify

import "strings"

// hasShellMetachar ports verify._SHELL_METACHAR_RE =
// re.compile(r"[;|&`<>\n\r]|\$\(") — a hand-written scan instead of Go's
// regexp package since this runs on every shell command in the corpus and a
// byte scan is both simpler to get exactly right and faster than compiling
// (even a cached) regexp for a fixed 9-symbol alternation.
func hasShellMetachar(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ';', '|', '&', '`', '<', '>', '\n', '\r':
			return true
		case '$':
			if i+1 < len(s) && s[i+1] == '(' {
				return true
			}
		}
	}
	return false
}

// isEnvAssignToken ports verify._ENV_ASSIGN_RE =
// re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=").
func isEnvAssignToken(tok string) bool {
	if tok == "" {
		return false
	}
	c := tok[0]
	if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
		return false
	}
	i := 1
	for i < len(tok) {
		c = tok[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			i++
			continue
		}
		break
	}
	return i < len(tok) && tok[i] == '='
}

// leadingAssignments ports interpreter_parse.leading_assignments: how many
// of tokens are leading NAME=value assignments. The parser, the allowlist
// key and the write-path walk all use it, so they agree on the head (O13).
func leadingAssignments(tokens []string) int {
	i := 0
	for i < len(tokens) && isEnvAssignToken(tokens[i]) {
		i++
	}
	return i
}

// extractShellHead ports verify._extract_shell_head. Returns ("", false) for
// lines that execute nothing (blank, comment-only, env-assignments only).
func extractShellHead(stripped string) (string, bool) {
	if stripped == "" {
		return "", false
	}
	if strings.HasPrefix(stripped, "#") {
		return "", false
	}
	// Split by shell rules, as ParseInterpreter does; unbalanced quotes fall
	// back to whitespace words.
	tokens, err := posixSplit(stripped)
	if err != nil {
		tokens = strings.Fields(stripped)
	}
	if i := leadingAssignments(tokens); i < len(tokens) {
		return tokens[i], true
	}
	return "", false
}
