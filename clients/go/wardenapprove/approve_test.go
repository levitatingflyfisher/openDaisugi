package wardenapprove

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The coppice server's route: a live proposal is approved once, by the
// phone; a missing one says why.
func TestApproveWritesOneApprovalFromThePhone(t *testing.T) {
	root := filepath.Join(t.TempDir(), "w")
	id := "cmd-0123456789abcdef"
	if why, _ := Approve(root, id); !strings.Contains(why, "no proposal") {
		t.Fatalf("missing proposal: %q", why)
	}
	if err := os.MkdirAll(filepath.Join(root, "proposals"), 0o700); err != nil {
		t.Fatal(err)
	}
	prop, _ := json.Marshal(map[string]any{"id": id, "kind": "command", "toolName": "Bash", "cwd": "/w",
		"sessionId": "s1", "detail": "x", "rule": "r", "expiresAt": float64(time.Now().Add(time.Hour).Unix())})
	if err := os.WriteFile(filepath.Join(root, "proposals", id+".json"), prop, 0o600); err != nil {
		t.Fatal(err)
	}
	if why, err := Approve(root, id); why != "" || err != nil {
		t.Fatalf("approve: %q %v", why, err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "approvals", id+".json"))
	var got map[string]any
	if err != nil || json.Unmarshal(raw, &got) != nil || got["approvedBy"] != "phone" {
		t.Fatalf("approval: %v %s", err, raw)
	}
}
