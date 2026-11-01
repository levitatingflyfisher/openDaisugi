package warden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Security condition 3: the resident warden stamps a capture from a caller
// inside a live fence run (Caller.Workspace, from fenceruns.BoundWorkspace)
// with origin {"fenced": true, "workspace": ws}, last in the record; a
// capture from any other caller has no origin.

func residentCapture(t *testing.T, workspace string) string {
	t.Helper()
	root := t.TempDir()
	caps := filepath.Join(root, "captures")
	q := &Request{Argv: []string{"--mode", "audit", "--format", "pi", "--root", root, "--captures-root", caps},
		Stdin:  []byte(`{"tool_name":"bash","tool_input":{"command":"ls"},"session_id":"s1"}`),
		Caller: Caller{Workspace: workspace}}
	res := RunResident(q, []string{"HOME=/home/user"})
	if res.Exit != 0 {
		t.Fatalf("%+v", res)
	}
	b, err := os.ReadFile(filepath.Join(caps, "s1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestACaptureFromAFencedCallerIsStamped(t *testing.T) {
	line := residentCapture(t, "/work/proj")
	if !strings.HasSuffix(line, `, "origin": {"fenced": true, "workspace": "/work/proj"}}`) {
		t.Fatalf("%s", line)
	}
}

func TestACaptureFromAnUnfencedCallerIsNot(t *testing.T) {
	if line := residentCapture(t, ""); strings.Contains(line, "origin") {
		t.Fatalf("%s", line)
	}
}
