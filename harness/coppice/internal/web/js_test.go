package web

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// nodeVersion is what `node --version` prints: v26.12.0.
var nodeVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+`)

// findNode is the absolute path of the first node on path that starts and
// prints its version, or "" and why none did. A version manager's shim
// (mise, asdf) is a node on PATH that may not start: under go test HOME can
// point somewhere its trust or config record is not, and the shim then
// exits with its own error. That is the machine's tool setup, not the
// client's code, so such a candidate is passed over, and the next node on
// PATH is tried.
func findNode(path string) (string, string) {
	var tried []string
	seen := map[string]bool{}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cand := filepath.Join(dir, "node")
		if seen[cand] {
			continue
		}
		seen[cand] = true
		if st, err := os.Stat(cand); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		out, err := exec.CommandContext(ctx, cand, "--version").CombinedOutput()
		cancel()
		first := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
		if err == nil && nodeVersion.MatchString(first) {
			return cand, ""
		}
		if first == "" && err != nil {
			first = err.Error()
		}
		tried = append(tried, cand+": "+first)
	}
	if len(tried) == 0 {
		return "", "node is not on PATH"
	}
	return "", "no node on PATH starts (" + strings.Join(tried, "; ") + ")"
}

// passCount matches Node's own "# pass N" summary line.
var passCount = regexp.MustCompile(`# pass (\d+)`)

// testCallLine matches a test( call at the start of a line, the shape
// every test in this suite uses to register one. A test( that shows up
// inside a string or a comment never starts a line this way, so neither is
// counted.
var testCallLine = regexp.MustCompile(`(?m)^test\(`)

// declaredTestCount counts how many test( calls path declares.
func declaredTestCount(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return len(testCallLine.FindAllIndex(raw, -1))
}

// The client's pure logic is JavaScript, so its unit tests are Node's. This
// runs them inside go test when node is here and skips with the reason when
// it is not, which is the rule for every live test in this module. When
// COPPICE_REQUIRE_TOOLCHAIN is set, a missing node fails the test instead of
// skipping it, so a broken CI machine cannot go green by skipping silently.
//
// Each file runs in its own node process, and its own pass count is held
// against its own declared test( count. A single combined run whose total
// pass count only has to clear a floor tied to the number of files, not
// the number of tests, would let one file's tests silently stop
// registering or running as long as the rest of the suite still carries
// the total past that floor. Checking one file at a time against what it
// itself declares closes that gap.
func TestJSUnitTestsPass(t *testing.T) {
	node, why := findNode(os.Getenv("PATH"))
	if node == "" {
		reason := why + ", so the client's JS unit tests did not run"
		if os.Getenv("COPPICE_REQUIRE_TOOLCHAIN") != "" {
			t.Fatalf("COPPICE_REQUIRE_TOOLCHAIN is set: %s", reason)
		}
		t.Skip(reason)
	}

	files, err := filepath.Glob("static/_tests/*.test.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no *.test.mjs files found under static/_tests, so the loop below would run nothing")
	}

	for _, f := range files {
		want := declaredTestCount(t, f)
		if want == 0 {
			t.Fatalf("%s declares no test( calls at the start of a line", f)
		}

		out, err := exec.Command(node, "--test", "--test-reporter=tap", f).CombinedOutput()
		if err != nil {
			t.Fatalf("node --test %s failed:\n%s", f, out)
		}

		// TAP is asked for by name: newer node versions print the "spec"
		// summary by default, which has no "# fail 0" line (node 26 does).
		//
		// A file whose tests were accidentally commented out, or whose
		// import throws, still exits 0 as long as nothing ran red, so the
		// exit code alone is not proof the suite ran. Require an explicit
		// "# fail 0" and a pass count at least as large as the number of
		// test( calls this one file declares, so a file whose tests
		// silently stopped registering, or stopped running, fails this
		// warden even while every other file stays green.
		if !strings.Contains(string(out), "# fail 0") {
			t.Fatalf("node --test %s did not report # fail 0:\n%s", f, out)
		}
		m := passCount.FindStringSubmatch(string(out))
		if m == nil {
			t.Fatalf("node --test %s printed no \"# pass N\" line:\n%s", f, out)
		}
		pass, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("could not read the pass count %q for %s: %v", m[1], f, err)
		}
		if pass < want {
			t.Fatalf("%s passed %d tests, fewer than the %d test( calls it declares:\n%s", f, pass, want, out)
		}
	}
}

// A node that does not start (a shim whose tool manager refuses) is passed
// over for the next one on PATH; when none starts, the reason names each.
func TestFindNodeSkipsANodeThatDoesNotStart(t *testing.T) {
	broken, good, empty := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(dir, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "node"), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(broken, "echo 'mise ERROR Config files in x are not trusted.' >&2; exit 1")
	write(good, "echo v26.12.0")
	path := strings.Join([]string{"relative", empty, broken, good}, string(os.PathListSeparator))
	if got, why := findNode(path); got != filepath.Join(good, "node") {
		t.Fatalf("got %q (%s), want the node that starts", got, why)
	}
	got, why := findNode(strings.Join([]string{empty, broken}, string(os.PathListSeparator)))
	if got != "" || !strings.Contains(why, "not trusted") || !strings.Contains(why, broken) {
		t.Fatalf("got %q, why %q", got, why)
	}
	if got, why := findNode(empty); got != "" || why != "node is not on PATH" {
		t.Fatalf("got %q, why %q", got, why)
	}
}
