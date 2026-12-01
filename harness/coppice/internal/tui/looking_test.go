package tui

import (
	"strings"
	"testing"
)

// A row another person has open records Looking and formats via lookingText.
func TestARowSaysWhoIsLooking(t *testing.T) {
	rows := RowsFrom([]map[string]any{
		{"id": "a", "label": "auth", "state": "working", "looking": []any{"alice", "bob"}},
		{"id": "b", "label": "docs", "state": "working"},
	}, 0)
	if got := strings.Join(rows[0].Looking, ","); got != "alice,bob" {
		t.Fatalf("Looking = %q", got)
	}
	if rows[1].Looking != nil {
		t.Fatalf("a row nobody looks at has %v", rows[1].Looking)
	}
	if one := lookingText([]string{"alice"}); one != "· alice looking" {
		t.Fatalf("lookingText = %q", one)
	}
	if two := lookingText(rows[0].Looking); two != "· alice, bob looking" {
		t.Fatalf("lookingText = %q", two)
	}
	if none := lookingText(rows[1].Looking); none != "" {
		t.Fatalf("lookingText = %q", none)
	}
}
