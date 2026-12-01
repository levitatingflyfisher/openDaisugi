package tui

import (
	"strings"
	"testing"
	"time"
)

// readUntil polls a pane's screen until it holds want, read as one line.
func readUntil(t *testing.T, socket, pane, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		res := rawCall(t, socket, "pane.read", map[string]any{"pane": pane})
		text, _ := res["text"].(string)
		text = strings.ReplaceAll(text, "\n", "")
		if strings.Contains(text, want) {
			return text
		}
		if time.Now().After(deadline) {
			t.Fatalf("pane %s never showed %q: %q", pane, want, text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNotesDrawDimAboveTheComposer(t *testing.T) {
	s := newTestServer(t)
	for _, n := range []string{"floor › one", "floor › two", "floor › pane.create  docs  pi", "floor › four"} {
		rawCall(t, s.Socket(), "floor.note", map[string]any{"text": n})
	}
	out, err := runFloor(t, s, scripted("\x11"))
	if err != nil {
		t.Fatal(err)
	}
	first := splitFrames(out)[0]
	if !strings.Contains(first, sgrFaint+"  floor › pane.create  docs  pi") {
		t.Fatalf("the note is not dim in the frame: %q", first)
	}
	if strings.Contains(first, "floor › one") {
		t.Fatalf("more than three notes drawn: %q", first)
	}
}

func TestANoteEventRendersDimAboveComposerAndFooter(t *testing.T) {
	m := &Model{}
	m.AddNote("floor › pane.create  docs  pi")
	lines := Render(m, 80, 10)
	found := false
	for _, l := range lines {
		if strings.HasPrefix(l, sgrFaint) && strings.Contains(l, "  floor › pane.create  docs  pi") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no dim note line: %q", lines)
	}
	if !strings.HasPrefix(stripSGR(lines[len(lines)-2]), promptMark) {
		t.Fatalf("composer is not directly above footer: %q", lines[len(lines)-2])
	}
	if !strings.Contains(stripSGR(lines[len(lines)-1]), "^Q detach") {
		t.Fatalf("footer is not last line: %q", lines[len(lines)-1])
	}
}
