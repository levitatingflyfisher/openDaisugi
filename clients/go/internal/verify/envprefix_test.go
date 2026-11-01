package verify

import (
	"math/rand"
	"strings"
	"testing"
)

// Security O13, as tests/test_interpreter_env_prefix.py: leading NAME=value
// words must not hide a wrapped command. Each case has twins with
// assignments in front, and each twin gets the verdict of its original.

type envPrefixCase struct {
	command string
	allow   []string
	denied  bool
}

var envPrefixCases = []envPrefixCase{
	{`sh -c "rm -rf /home"`, []string{"sh", "echo"}, true},
	{`sh -c "echo hello"`, []string{"sh", "echo"}, false},
	{`bash -c "sh -c 'rm file'" `, []string{"bash", "sh", "echo"}, true},
	{"xargs -n1 rm", []string{"xargs", "echo"}, true},
	{"xargs -n1 echo", []string{"xargs", "echo"}, false},
	{"find . -name x -exec rm {} ;", []string{"find", "echo"}, true},
	{"timeout 5 rm -rf /home", []string{"timeout", "echo"}, true},
	{"timeout 5 echo hi", []string{"timeout", "echo"}, false},
	{"env FOO=1 rm -rf /home", []string{"env", "echo"}, true},
}

var envPrefixes = []string{"A=1 ", "A=1 B=two ", `MSG="two words" `, "env NAME=value "}

func envPrefixDenied(command string, allow []string) bool {
	perms := Permission{Shell: true, ShellAllowlist: allow, FileRead: []string{"**"}, FileWrite: []string{"**"}}
	return len(checkShellCommand(command, "s1", perms, "surface", 0)) > 0
}

func TestEnvPrefixOriginalsHaveTheirVerdicts(t *testing.T) {
	for _, c := range envPrefixCases {
		if got := envPrefixDenied(c.command, c.allow); got != c.denied {
			t.Errorf("%s: denied %v, want %v", c.command, got, c.denied)
		}
	}
}

func TestEnvPrefixTwinsGetTheVerdictOfTheirOriginal(t *testing.T) {
	for _, c := range envPrefixCases {
		for _, p := range envPrefixes {
			allow := c.allow
			if strings.HasPrefix(p, "env ") {
				allow = append(append([]string{}, allow...), "env")
			}
			if got := envPrefixDenied(p+c.command, allow); got != c.denied {
				t.Errorf("%s: denied %v, want %v", p+c.command, got, c.denied)
			}
		}
	}
}

func TestParseInterpreterFindsTheHeadBehindAssignments(t *testing.T) {
	p, ok := ParseInterpreter(`A=1 B="x y" sh -c "rm -rf /home"`)
	if !ok || p.Head != "sh" || len(p.InnerCommands) != 1 || p.InnerCommands[0] != "rm -rf /home" {
		t.Fatalf("got %+v %v", p, ok)
	}
	if _, ok := ParseInterpreter("A=1 B=2"); ok {
		t.Fatal("assignments alone read as an interpreter")
	}
}

func TestLeadingAssignmentsCountsOnlyTheLeadingOnes(t *testing.T) {
	for _, c := range []struct {
		toks []string
		want int
	}{
		{[]string{"A=1", "B=2", "sh", "C=3"}, 2},
		{[]string{"sh", "A=1"}, 0},
		{[]string{"=x", "sh"}, 0},
		{[]string{"1A=x", "sh"}, 0},
	} {
		if got := leadingAssignments(c.toks); got != c.want {
			t.Errorf("%v: %d, want %d", c.toks, got, c.want)
		}
	}
}

func TestEnvPrefixPropertyForAnyAssignments(t *testing.T) {
	rng := rand.New(rand.NewSource(13))
	names := []string{"A", "B_2", "_x", "LANG", "PATH"}
	values := []string{"1", "", "x/y", `"a b"`, "'c d'", "a=b"}
	for i := 0; i < 200; i++ {
		c := envPrefixCases[rng.Intn(len(envPrefixCases))]
		var b strings.Builder
		for k := 0; k < 1+rng.Intn(3); k++ {
			b.WriteString(names[rng.Intn(len(names))] + "=" + values[rng.Intn(len(values))] + " ")
		}
		cmd := b.String() + c.command
		if envPrefixDenied(cmd, c.allow) != envPrefixDenied(c.command, c.allow) {
			t.Errorf("%s: verdict differs from its original", cmd)
		}
	}
}
