package server

import (
	"testing"
)

// The live pane.list marks the floor's steward with steward true, so a
// plugin learns the steward's label from the floor and keeps no name of
// its own. The mark follows the tracked pane, not the label.
func TestPaneListMarksTheTrackedSteward(t *testing.T) {
	s := newPaneServer(t)
	dir := t.TempDir()
	mk := func(label string) string {
		got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","cwd":"`+dir+`","cmd_argv":["sh","-c","exec sleep 600"],"kind":"pty","label":"`+label+`"}`)
		id, _ := result(t, got[0])["pane"].(string)
		t.Cleanup(func() { closePane(t, s, id) })
		return id
	}
	lead := mk("lead-a")
	chief := mk("chief")
	// No tracked steward: no row is marked.
	for _, r := range listPanes(t, s) {
		if _, ok := r["steward"]; ok {
			t.Fatalf("a row is marked steward with none tracked: %v", r)
		}
	}
	s.talkMu.Lock()
	s.setSteward(chief)
	s.talkMu.Unlock()
	rows := listPanes(t, s)
	if got := rowFor(t, rows, chief)["steward"]; got != true {
		t.Fatalf("the tracked steward's row has steward = %v, want true", got)
	}
	if _, ok := rowFor(t, rows, lead)["steward"]; ok {
		t.Fatalf("a lead's row is marked steward: %v", rowFor(t, rows, lead))
	}
	// An ended steward is not the floor's steward now: no row is marked.
	closePane(t, s, chief)
	for _, r := range listPanes(t, s) {
		if _, ok := r["steward"]; ok {
			t.Fatalf("a row is marked steward after the steward ended: %v", r)
		}
	}
	for _, r := range listEndedPanes(t, s) {
		if _, ok := r["steward"]; ok {
			t.Fatalf("an ended row is marked steward: %v", r)
		}
	}
}

// A plugin that holds pane.list sees the mark too: that is how the
// Mattermost door finds the steward's label.
func TestAPluginSeesTheStewardMark(t *testing.T) {
	s := newPaneServer(t)
	dir := t.TempDir()
	got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","cwd":"`+dir+`","cmd_argv":["sh","-c","exec sleep 600"],"kind":"pty","label":"chief"}`)
	chief, _ := result(t, got[0])["pane"].(string)
	t.Cleanup(func() { closePane(t, s, chief) })
	s.talkMu.Lock()
	s.setSteward(chief)
	s.talkMu.Unlock()
	s.SetPlugins(map[string]PluginSpec{"door": {Needs: []string{"pane.list"}}})
	res := servePlugin(t, s, "door", `{"id":"1","cmd":"pane.list"}`)
	rows, _ := result(t, res[0])["panes"].([]any)
	marked := 0
	for _, r := range rows {
		m, _ := r.(map[string]any)
		if m["steward"] == true {
			marked++
			if m["label"] != "chief" {
				t.Fatalf("the marked row is %v, want the label chief", m)
			}
		}
	}
	if marked != 1 {
		t.Fatalf("%d rows marked steward for a plugin, want 1: %v", marked, rows)
	}
}
