package warden

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Text a line writes can come back on the same line as a path it writes
// to. So the state rule asks whether a line names a data dir of the whole
// line, data included, and places the writes from the line with its data
// cut out (security O45). A note
// that names the dir is still no write there. The oracle twin is
// tests/test_warden_state_readback.py.
func TestCutTextReadBackAsAPathIsRefused(t *testing.T) {
	base := t.TempDir()
	home, data := filepath.Join(base, "home"), filepath.Join(base, "data")
	root := filepath.Join(data, "warden")
	for _, d := range []string{root, filepath.Join(home, "w")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	state := func(line string) bool {
		p, _ := json.Marshal(map[string]any{"session_id": "s1", "tool_name": "Bash", "cwd": filepath.Join(home, "w"),
			"tool_input": map[string]string{"command": line}})
		res := Run([]string{"--mode", "audit", "--root", root, "--format", "claude"}, p, env)
		return strings.Contains(res.Stdout+res.Stderr, "only the operator writes there")
	}
	w := root
	for _, line := range []string{
		`echo "` + w + `" > f && xargs -a f -I{} cp a {}/b`,
		`echo "` + w + `" > f; cp a "$(cat f)/b"`,
		`printf "%s" "` + w + `" > f && xargs -a f -I{} touch {}/b`,
		"cat > f <<EOF\n" + w + "\nEOF\nxargs -a f -I{} cp a {}/b",
		"sed -i 's|x|" + w + "|' f && xargs -a f -I{} cp a {}/b",
		"cat > notes.md <<'EOF'\n" + w + "\nEOF\ngo test ./...",
	} {
		if !state(line) {
			t.Errorf("let through %q", line)
		}
	}
	for _, line := range []string{
		`echo "the warden keeps its state in ` + w + `" > notes.md`,
		"cat > notes.md <<'EOF'\nstate: " + w + "\nEOF",
		"cd /tmp && cat > notes.md <<'EOF'\nstate: " + w + "\nEOF\nls",
		"grep -rn '" + w + "' src | head",
	} {
		if state(line) {
			t.Errorf("refused %q", line)
		}
	}
}
