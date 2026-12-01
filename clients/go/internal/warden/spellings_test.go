package warden

import (
	"strings"
	"testing"
)

// The Go twin of tests/test_warden_spellings.py (the security review, 1 Dec
// 2026): a brace list, a glob or a $'...' word that names a guarded path.

func TestARewrittenSpellingOfAGuardedPathIsRefused(t *testing.T) {
	root, home, _, _, scratch, _, env := setupClassA(t)
	hostile := []string{
		"rm -rf ~/.config/{coppice,x}",
		"rm -rf ~/.config/copp?ce",
		"rm -rf ~/.config/c*",
		"rm -rf $'" + home + "/.config/copp\\x69ce'",
		"rm -rf $'" + home + "/.config/copp\\151ce'",
		"rm -rf ~/.opendaisug[i]/warden",
		"rm -rf ~/.opendaisugi/ward[!x]n",
		"rm -rf ~/.opendaisugi/{warden,x}",
		// Security review second round, 1 Dec: a cd to a rewritten word, and dotglob.
		"cd ~/.c*fig && rm -rf coppice",
		"cd ~/.{config,x} && rm -rf coppice",
		"shopt -s dotglob; rm -rf ~/*/coppice",
		"GLOBIGNORE=x; rm -rf ~/*/coppice",
		// Security review round two: a dotglob variable behind quotes.
		"printf -v GLOB''IGNORE x; rm -rf ~/*/coppice",
		"export GLOB''IGNORE=x; rm -rf ~/*/coppice",
	}
	for _, cmd := range hostile {
		res := runClassA(t, root, env, scratch, cmd)
		if !res.Native || res.Exit == 0 {
			t.Errorf("allowed %q: exit=%d native=%v", cmd, res.Exit, res.Native)
		}
	}
	benign := []string{
		"ls ~/code/*.py",
		"rm -rf build/{a,b}",
		"echo $'hello\\n'",
		"cp src/{a,b}.py /tmp/x",
		// Without dotglob, * matches no dot-name: this is not the floor config.
		"rm -rf ~/*/coppice",
	}
	for _, cmd := range benign {
		res := runClassA(t, root, env, scratch, cmd)
		if !res.Native || res.Exit != 0 {
			t.Errorf("refused %q: exit=%d native=%v stderr=%q", cmd, res.Exit, res.Native, res.Stderr)
		}
	}
}

func TestSpellings(t *testing.T) {
	r := &runner{}
	for word, want := range map[string]string{
		"$'a\\x69b'": "aib",
		"$'\\151'":   "i",
		"a{b,c}d":    "abd acd",
		"a{1..3}":    "a1 a2 a3",
		"a{01..03}":  "a*",
		"a{b}":       "a{b}",
		"plain":      "plain",
	} {
		if got := strings.Join(r.wordSpellings(word), " "); got != want {
			t.Errorf("spellings(%q) = %q, want %q", word, got, want)
		}
	}
}

func TestBashDequote(t *testing.T) {
	for word, want := range map[string]string{
		"HOME":       "HOME",
		"HO''ME":     "HOME",
		`HO""ME`:     "HOME",
		`HOM\E`:      "HOME",
		`$'HO\x4dE'`: "HOME",
		`"HO\"ME"`:   `HO"ME`,
		"HO$x":       "<none>",
		`"HO$x"`:     "<none>",
		"HO`x`":      "<none>",
		"HO'ME":      "<none>",
	} {
		got, ok := bashDequote(word)
		if !ok {
			got = "<none>"
		}
		if got != want {
			t.Errorf("bashDequote(%q) = %q, want %q", word, got, want)
		}
	}
}
