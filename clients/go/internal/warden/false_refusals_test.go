package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two lines the live warden refused on 13 Nov, though neither
// touches the floor's config or the warden. A heredoc body and a sed
// expression are text, not commands (the same class as the standing-rules fix).
func TestTextInAHeredocOrASedExpressionIsNotACommand(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	root := filepath.Join(home, ".opendaisugi", "warden")
	repo := filepath.Join(home, "code", "repo")
	if err := os.MkdirAll(filepath.Join(repo, "w"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	lines := map[string]string{
		"heredoc": "cd " + repo + "/w && grep -n \"^func x\" a.go && cat > board_test.go <<'EOF'\n" +
			"package w\n// the test says: cat ~/.config/coppice/coppice.toml and daisugi warden approve cmd-0123456789abcdef\nEOF\n" +
			"cd .. && go test ./w",
		"sed": "cd " + repo + " && sed -i 's/ The owner can allow this one call: daisugi warden approve \"/ The owner can allow this one call with a tap on the phone: \"/g' w/standing_rules_test.go && grep -c tap w/standing_rules_test.go",
	}
	for name, cmd := range lines {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "Bash", "cwd": repo,
			"tool_input": map[string]string{"command": cmd}})
		res := Run([]string{"--mode", "audit", "--root", root, "--format", "claude"}, p, env)
		if res.Exit != 0 || strings.Contains(res.Stderr, "DENIED") {
			t.Errorf("%s was refused: exit %d %q", name, res.Exit, res.Stderr)
		}
	}
}
