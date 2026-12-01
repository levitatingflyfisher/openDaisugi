package tui

import (
	"strings"
	"testing"
)

// FN-R-13: a fenced run that changed a watched workspace file reports it via changedText.
func TestChangedTextReportsWatchedWorkspaceChanges(t *testing.T) {
	if got := changedText([]string{".git/hooks/pre-commit"}); !strings.Contains(got, "workspace config changed: .git/hooks/pre-commit") {
		t.Errorf("changedText = %q", got)
	}
	rows := endedRowsFrom([]map[string]any{{"id": "w1:p1", "closed": true,
		"workspace_changed": []any{".git/config"}}}, 0)
	if len(rows) != 1 || len(rows[0].Changed) != 1 || rows[0].Changed[0] != ".git/config" {
		t.Errorf("ended rows %+v", rows)
	}
	if got := changedText(nil); got != "" {
		t.Errorf("a clean row says changed: %q", got)
	}
}
