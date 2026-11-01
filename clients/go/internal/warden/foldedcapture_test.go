package warden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/pyjson"
)

// The same call, through `hook record` and through the warden with
// --captures-root (the one PreToolUse hook install writes, cut card row 7),
// leaves the same capture line: the same keys in the same order and the
// same values, apart from the time it was written.
func TestTheFoldedHookWritesTheRecordHookRecordWrites(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	root := filepath.Join(home, ".opendaisugi", "warden")
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	for _, payload := range []string{
		`{"session_id": "s1", "tool_name": "Read", "tool_input": {"file_path": "/work/a.txt"}, "cwd": "/work"}`,
		`{"session_id": "s2", "tool_name": "Bash", "tool_input": {"command": "ls -la src"}, "cwd": "/work"}`,
		`{"session_id": "s3", "tool_name": "WebFetch", "tool_input": {"url": "https://example.org/x"}, "cwd": "/work"}`,
	} {
		alone := filepath.Join(t.TempDir(), "alone")
		HookRecord([]byte(payload), alone, "claude", "pre_tool_use", map[string]string{"HOME": home})
		folded := filepath.Join(t.TempDir(), "folded")
		res := Run([]string{"--mode", "audit", "--root", root, "--format", "claude", "--captures-root", folded},
			[]byte(payload), env)
		if res.Exit != 0 {
			t.Fatalf("exit %d: %s", res.Exit, res.Stderr)
		}
		a, b := captureLine(t, alone), captureLine(t, folded)
		if a != b {
			t.Fatalf("record hook:\n%s\nfolded warden hook:\n%s", a, b)
		}
	}
}

// captureLine is the one capture line under root, with its time set to 0.
func captureLine(t *testing.T, root string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(root, "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("%d capture files under %s", len(files), root)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 1 {
		t.Fatalf("%d capture lines in %s", len(lines), files[0])
	}
	v, err := pyjson.Loads(lines[0])
	if err != nil {
		t.Fatal(err)
	}
	o := v.(*pyjson.Object)
	if _, ok := o.Get("captured_at"); !ok {
		t.Fatalf("no captured_at: %s", lines[0])
	}
	o.Set("captured_at", 0)
	return pyjson.Dumps(o, true)
}
