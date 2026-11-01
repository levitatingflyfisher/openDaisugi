package shell

import (
	"strings"
	"testing"
)

// the 13 Nov false refusals: a heredoc at the end of an &&
// chain kept its body, because the grammar puts the redirect on the whole
// list while bash binds it to the last command. The oracle twin is
// tests/test_dataless_chain.py.
func hd(head, tail string) string { return head + " <<'EOF'\nMARKER\nEOF" + tail }

func TestDatalessCutsAHeredocAtTheEndOfAnAndChain(t *testing.T) {
	cut := map[string]string{
		"alone":                            hd("cat > t.txt", ""),
		"end of a chain":                   hd("cd /w && cat > t.txt", ""),
		"end of a longer chain":            hd("cd /w && grep -n x a.go && cat > t.txt", ""),
		"end of a chain, more lines after": hd("cd /w && cat > t.txt", "\ncd .. && go test ./w"),
		"tee at the end of a chain":        hd("cd /w && tee t.txt > /dev/null", ""),
	}
	kept := map[string]string{
		"a shell reads it":                       hd("cd /w && bash", ""),
		"a shell reads it, alone":                hd("sh", ""),
		"piped to a shell":                       hd("cd /w && cat", " | sh"),
		"the heredoc is not on the last command": "cd /w && cat > t.txt <<EOF && ls\nMARKER\nEOF",
		"an || chain":                            hd("cd /w || cat > t.txt", ""),
		"code in an open heredoc":                "cd /w && cat > t.txt <<EOF\n$(MARKER)\nEOF",
	}
	for name, line := range cut {
		if strings.Contains(Dataless(line), "MARKER") {
			t.Errorf("%s: the body was kept: %q", name, Dataless(line))
		}
	}
	for name, line := range kept {
		if !strings.Contains(Dataless(line), "MARKER") {
			t.Errorf("%s: the body was cut: %q", name, Dataless(line))
		}
	}
}

// A sed script of plain s commands writes data; any other script keeps the
// line whole. Same cases as the oracle.
func TestDatalessCutsAPlainSedScriptOnly(t *testing.T) {
	cut := map[string]string{
		"in place":                              "sed -i 's/a/MARKER/g' f",
		"with -e and another delimiter":         "sed -i -e 's|a|MARKER|' f",
		"two s commands, at the end of a chain": "cd /w && sed -i 's/x/MARKER/; s/y/z/2' f",
		"an escaped delimiter":                  "sed -i 's/a\\/b/MARKER/I' f",
	}
	kept := map[string]string{
		"the e flag runs the result": "sed -i 's/a/MARKER/e' f",
		"the w flag writes a file":   "sed -i 's/a/MARKER/w out' f",
		"an e command":               "sed 'e MARKER' f",
		"piped to a shell":           "sed 's/a/MARKER/' f | sh",
		"a double-quoted script":     `sed -i "s/a/MARKER/" f`,
		"a script file":              "sed -f MARKER.sed f",
		"not an s command":           "sed -i '1i MARKER' f",
	}
	for name, line := range cut {
		if strings.Contains(Dataless(line), "MARKER") {
			t.Errorf("%s: the script was kept: %q", name, Dataless(line))
		}
	}
	for name, line := range kept {
		if !strings.Contains(Dataless(line), "MARKER") {
			t.Errorf("%s: the script was cut: %q", name, Dataless(line))
		}
	}
}

func TestDatalessKeepsASedScriptWithANonASCIIDelimiter(t *testing.T) {
	if line := "sed -i 's§a§MARKER§' f"; !strings.Contains(Dataless(line), "MARKER") {
		t.Fatalf("cut: %q", Dataless(line))
	}
}

// The security review of 7994ceec: with x='a[$(cmd)]' each form runs cmd, so in an
// unquoted heredoc body or a double-quoted echo word only a plain $x or
// ${x} stays data. And only sed's script is cut, never a file operand.
func TestDatalessKeepsDataThatExpandsArithmetic(t *testing.T) {
	set := "x='a[$(MARKER)]' && "
	for name, form := range map[string]string{
		"arithmetic": "$((x))", "old arithmetic": "$[x]", "a subscript": "${a[x]}",
		"a substring offset": "${s:x}", "a substring length": "${s:0:x}",
		"an array slice": "${a[@]:x}", "indirection": "${!x}",
	} {
		if got := Dataless(set + "cat > t.txt <<EOF\n" + form + " MARKER\nEOF"); strings.Count(got, "MARKER") != 2 {
			t.Errorf("heredoc, %s: %q", name, got)
		}
		if got := Dataless(set + "echo \"" + form + " MARKER\" > t.txt"); strings.Count(got, "MARKER") != 2 {
			t.Errorf("echo, %s: %q", name, got)
		}
	}
	for _, form := range []string{"$x", "${x}"} {
		if got := Dataless("cat > t.txt <<EOF\n" + form + " MARKER\nEOF"); strings.Contains(got, "MARKER") {
			t.Errorf("heredoc, plain %s was kept: %q", form, got)
		}
		if got := Dataless("echo \"" + form + " MARKER\" > t.txt"); strings.Contains(got, "MARKER") {
			t.Errorf("echo, plain %s was kept: %q", form, got)
		}
	}
}

func TestDatalessCutsOnlyTheSedScript(t *testing.T) {
	for name, c := range map[string]struct {
		line string
		left int
	}{
		"a file operand like a script":              {"sed -i 's/a/b/' 's.x.MARKER.'", 1},
		"the script after -e, a file after it":      {"sed -i -e 's/a/MARKER/' 's.x.y.MARKER.'", 1},
		"two -e scripts":                            {"sed -e 's/a/MARKER/' -e 's/c/MARKER/' f", 0},
		"-l takes a number before the script":       {"sed -n -l 5 's/a/MARKER/' f", 0},
		"after --, the first operand is the script": {"sed -- 's/a/MARKER/' 's.x.MARKER.'", 1},
	} {
		if got := Dataless(c.line); strings.Count(got, "MARKER") != c.left {
			t.Errorf("%s: %q", name, got)
		}
	}
}
