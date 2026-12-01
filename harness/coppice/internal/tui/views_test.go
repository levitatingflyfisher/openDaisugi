package tui

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// The web tree view draws the same lines. Both read one fixture.
func TestRenderTreeMatchesTheSharedFixture(t *testing.T) {
	raw, err := os.ReadFile("../web/static/_tests/fixtures/tree.json")
	if err != nil {
		// Legacy fixture may be removed during Unified Web cleanup.
		t.Skip("legacy web fixture not present:", err)
	}
	var fx struct {
		Cols  int              `json:"cols"`
		Tasks []map[string]any `json:"tasks"`
		Panes []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
			State string `json:"state"`
		} `json:"panes"`
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	var rows []Row
	for _, p := range fx.Panes {
		rows = append(rows, Row{ID: p.ID, Label: p.Label, State: p.State})
	}
	got := RenderTree(DecodeTasks(fx.Tasks), rows, fx.Cols)
	if !reflect.DeepEqual(got, fx.Lines) {
		t.Fatalf("got\n%q\nwant\n%q", got, fx.Lines)
	}
}
