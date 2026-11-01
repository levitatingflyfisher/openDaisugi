package shell

import (
	"strings"
	"testing"
)

// A grep pattern is data when grep's output reaches only the terminal
// (cmd-2cee24265d08179f). The oracle twin is GREP_CUT, GREP_KEPT and
// GREP_PRINTS in tests/test_dataless_chain.py; the rows are the same.
func TestDatalessCutsAGrepPatternOnly(t *testing.T) {
	for _, c := range []struct {
		name, line string
		left       int
	}{
		{"the first operand", "grep -rn MARKER src", 0},
		{"a quoted pattern, piped on", "grep -rln 'MARKER' --include=*.go src | head", 0},
		{"after options with values", "grep -m 5 -A 2 --include '*.go' MARKER src", 0},
		{"options after the pattern", "grep MARKER src -rn", 0},
		{"-e and --regexp", "grep -e MARKER --regexp MARKER src", 0},
		{"an -e in a cluster", "grep -rne MARKER src", 0},
		{"egrep", "egrep 'a|MARKER' f", 0},
		{"a context count", "grep -5 MARKER f", 0},
		{"after --", "grep -- MARKER f", 0},
		{"a file operand after -e", "grep -e x MARKER", 1},
		{"a pattern file", "grep -f MARKER f", 1},
		{"a pattern file in a cluster", "grep -rf MARKER f", 1},
		{"--file", "grep --file MARKER f", 1},
		{"a file operand after the pattern", "grep x MARKER", 1},
		{"a pattern attached to -e", "grep -eMARKER f", 1},
		{"--regexp= attached", "grep --regexp=MARKER f", 1},
		{"code in the pattern", "grep \"$(MARKER)\" f", 1},
		{"an unknown short option", "grep -J MARKER f", 1},
		{"an unknown long option", "grep --frobnicate MARKER f", 1},
		{"a quoted option", "grep '-f' MARKER f", 1},
		{"POSIXLY_CORRECT stops option permutation", "POSIXLY_CORRECT=1 grep x -e MARKER f", 1},
		{"rg is not grep", "rg MARKER src", 1},
		{"an unquoted expansion may be an option", "grep $o -e x MARKER", 1},
		{"an unquoted expansion as the pattern", "grep -e $p MARKER", 1},
		{"a brace", "grep {-f,MARKER} f", 1},
		{"a backslash before an option", "grep \\-f MARKER f", 1},
		{"a pattern a glob may split", "grep -e MARKER* f", 1},
		{"piped into xargs", "grep -rho MARKER src | head -1 | xargs rm", 1},
		{"piped into sort", "grep -rn MARKER src | sort", 1},
		{"into a file", "grep -rn MARKER src > out.txt", 1},
		{"into a file through a filter", "grep -rn MARKER src | head > out.txt", 1},
		{"in a substitution", "rm \"$(grep -o MARKER f)\"", 1},
		{"stderr into a file", "grep -rn MARKER src 2> err.txt", 1},
		{"stderr dropped, filtered", "grep -rn MARKER src 2>/dev/null | grep -v _test | head -5", 0},
		{"stderr joined", "grep -rn MARKER src 2>&1 | tail -3", 0},
		{"a count", "grep -c MARKER f | wc -l", 0},
	} {
		if got := strings.Count(Dataless(c.line), "MARKER"); got != c.left {
			t.Errorf("%s: %d MARKER left, want %d: %q", c.name, got, c.left, Dataless(c.line))
		}
	}
}
