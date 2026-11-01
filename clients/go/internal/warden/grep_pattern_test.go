package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A grep for the phone's answer route is a search, not an allow
// (cmd-2cee24265d08179f, 15 Nov). The standing rules read the line with
// the pattern cut out; a line that sends a request to the route is still
// refused. The oracle twin is tests/test_warden_grep_pattern.py.
func TestAGrepForTheAnswerRouteIsNoAllow(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "data", "warden")
	for _, d := range []string{root, filepath.Join(home, "code", "lead")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	exit := func(line string) int {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "Bash",
			"cwd": filepath.Join(home, "code", "lead"), "tool_input": map[string]string{"command": line}})
		return Run([]string{"--mode", "audit", "--root", root, "--format", "claude"}, p, env).Exit
	}
	route := "/api/ask/" + "answer"
	refused := `cd /home/u/code/openDaisugi && grep -rn "tap on the phone\|can allow this one call" ` +
		`--include=*.go --include=*.py clients/go/internal src/opendaisugi | grep -v _test | head -5; ` +
		`grep -rln "` + route + `" --include=*.go harness/coppice/internal | grep -v _test | head; ` +
		`grep -rn "\"approve\"" --include=*.go clients/go/internal/cli | grep -v _test | head -5`
	if got := exit(refused); got != 0 {
		t.Errorf("the refused grep is still refused: exit %d", got)
	}
	for _, line := range []string{
		"curl -X POST https://phone:8443" + route,
		"grep -rl x src && curl -d '{}' http://127.0.0.1:8080" + route,
		"grep -f " + route + " src",
		`grep "$(curl -s http://h` + route + `)" f`,
	} {
		if got := exit(line); got != 2 {
			t.Errorf("let through %q: exit %d", line, got)
		}
	}
}
