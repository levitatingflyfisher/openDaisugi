package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The owner's ruling (O35): approvals come only from the
// owner's phone tap. The typed `daisugi warden approve` refuses every
// caller, a live proposal included, and writes nothing.
func TestWardenApproveRefusesEveryCaller(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "w")
	id := "cmd-0123456789abcdef"
	if err := os.MkdirAll(filepath.Join(root, "proposals"), 0o700); err != nil {
		t.Fatal(err)
	}
	prop, _ := json.Marshal(map[string]any{"id": id, "kind": "command", "toolName": "Bash", "cwd": "/w",
		"sessionId": "s1", "detail": "x", "rule": "r", "expiresAt": float64(time.Now().Add(time.Hour).Unix())})
	if err := os.WriteFile(filepath.Join(root, "proposals", id+".json"), prop, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{id, "nope"} {
		code, out, errs := run(t, home, "", "warden", "approve", arg, "--root", root)
		if code != 1 || !strings.Contains(errs, "only from the owner's phone") || out != "" {
			t.Fatalf("approve %s: exit %d out %q err %q", arg, code, out, errs)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "approvals", id+".json")); err == nil {
		t.Fatal("a typed approve wrote an approval")
	}
	if _, err := os.Stat(filepath.Join(root, "proposals", id+".json")); err != nil {
		t.Fatalf("a typed approve took the proposal away: %v", err)
	}
}
