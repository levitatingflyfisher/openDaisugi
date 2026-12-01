package tui

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/tiles"
)

func feed(s string) <-chan byte {
	ch := make(chan byte, len(s))
	for i := 1; i < len(s); i++ {
		ch <- s[i]
	}
	return ch
}

func testFloor(m *Model, cols int) *floor {
	return &floor{
		m:  m,
		fw: &frameWriter{out: &bytes.Buffer{}},
		o:  Options{Size: func() (int, int) { return cols, 24 }},
	}
}

func startFloor(t *testing.T, socket string, cols int) (*io.PipeWriter, *signalWriter, chan error) {
	t.Helper()
	pr, pw := io.Pipe()
	out := newSignalWriter()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{
			Socket: socket, In: pr, Out: out,
			Size: func() (int, int) { return cols, 24 }, Cwd: t.TempDir(), Default: "claude",
		})
	}()
	t.Cleanup(func() {
		_ = pw.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	})
	return pw, out, done
}

func quit(t *testing.T, pw *io.PipeWriter, done chan error) {
	t.Helper()
	_, _ = io.WriteString(pw, "\x11") // ctrl-q detaches immediately
	_ = pw.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("floor ended with error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("floor did not exit on ctrl-q")
	}
}

func TestParseSGRMouseReports(t *testing.T) {
	c, ok := ParseSGR([]byte("\x1b[<0;12;5M"))
	if !ok || c.Button != 0 || c.X != 12 || c.Y != 5 || c.Release {
		t.Fatalf("press = %+v ok=%v", c, ok)
	}
	c, ok = ParseSGR([]byte("\x1b[<0;12;5m"))
	if !ok || !c.Release {
		t.Fatalf("release = %+v ok=%v", c, ok)
	}
}

func TestALeftClickOnSidebarSelectsConversation(t *testing.T) {
	m := &Model{
		Rows:    []Row{{ID: "a", Label: "alpha", State: "working"}, {ID: "b", Label: "beta", State: "idle"}},
		Tiles:   tiles.New(tiles.One, 1),
		Screens: map[string]*attach.Screen{},
	}
	m.SelectConversation("a")
	f := testFloor(m, 120)
	Render(m, 120, 20)
	targetY := -1
	for y, idx := range m.RowAt {
		if idx == m.indexOf("b", -1) {
			targetY = y + 1
			break
		}
	}
	if targetY < 0 {
		t.Fatal("conversation b not drawn in 24-col sidebar at 120 cols")
	}
	if err := f.click(Click{Button: 0, X: 3, Y: targetY}); err != nil {
		t.Fatal(err)
	}
	if m.ActiveID != "b" {
		t.Fatalf("click selected %q, want b", m.ActiveID)
	}
}

func TestTypingGoesDirectlyToActiveConversationDraft(t *testing.T) {
	m := &Model{
		Rows:    []Row{{ID: "a", State: "working"}, {ID: "b", State: "working"}},
		Tiles:   tiles.New(tiles.One, 1),
		Screens: map[string]*attach.Screen{},
	}
	m.SelectConversation("a")
	f := testFloor(m, 140)
	for _, b := range []byte("hello world") {
		if _, err := f.handle(key{kind: keyByte, b: b}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := m.Draft("a"); got != "hello world" {
		t.Fatalf("draft = %q, want 'hello world'", got)
	}
}

func TestReadKeyDropsAnOverlongMouseSequence(t *testing.T) {
	ks, closed := readKey(feed("\x1b[<"+strings.Repeat("1", 40)+"M"), 0x1b)
	if closed || ks != nil {
		t.Fatalf("keys = %+v closed %v, want nothing", ks, closed)
	}
}

func TestKeysAndClicksWithNoTilesDoNotPanic(t *testing.T) {
	m := &Model{Rows: []Row{{ID: "a", State: "working"}, {ID: "b", State: "working"}}}
	f := testFloor(m, 140)
	Render(m, 140, 20)
	if _, err := f.handle(key{kind: keyByte, b: 't'}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(key{kind: keyMouse, click: Click{Button: 1, X: 3, Y: 3}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(key{kind: keyMouse, click: Click{Button: 0, X: 100, Y: 3}}); err != nil {
		t.Fatal(err)
	}
}
