package tui

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/attach"
	"github.com/opendaisugi/coppice/internal/proto"
	"github.com/opendaisugi/coppice/internal/textwidth"
	"github.com/opendaisugi/coppice/internal/tiles"
)

// tiledModel is a model with two conversations and pane a focused.
func tiledModel() *Model {
	m := &Model{Rows: []Row{
		{ID: "a", Label: "gear-refactor", Harness: "claude", State: "blocked", Line: "wants git push --force"},
		{ID: "b", Label: "docs", Harness: "pi", State: "working", Line: "editing README"},
	}, NeedYou: 1, Tiles: tiles.New(tiles.One, 1), Screens: map[string]*attach.Screen{}}
	m.SelectConversation("a")
	return m
}

// rightOfDivider returns every segment drawn right of a divider.
func rightOfDivider(lines []string) []string {
	var out []string
	for _, l := range lines {
		parts := strings.Split(strings.ReplaceAll(stripSGR(l), accentDivider, divider), divider)
		if len(parts) > 1 {
			out = append(out, parts[1:]...)
		}
	}
	return out
}

func (w *signalWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return cond()
}

func lastFrame(out string) string {
	frames := splitFrames(out)
	if len(frames) == 0 {
		return out
	}
	return frames[len(frames)-1]
}

func startWideFloor(t *testing.T, socket string) (*io.PipeWriter, *signalWriter, chan error) {
	return startFloor(t, socket, 140)
}

type recordingProxy struct {
	sock string
	mu   sync.Mutex
	sent []string
}

func (p *recordingProxy) log(line string) {
	p.mu.Lock()
	p.sent = append(p.sent, line)
	p.mu.Unlock()
}

func (p *recordingProxy) Lines() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.sent...)
}

func (p *recordingProxy) Sent() string {
	return strings.Join(p.Lines(), "\n")
}

type lineTee struct {
	p   *recordingProxy
	buf bytes.Buffer
}

func (w *lineTee) Write(b []byte) (int, error) {
	w.buf.Write(b)
	for {
		line, err := w.buf.ReadString('\n')
		if err != nil {
			w.buf.WriteString(line)
			break
		}
		w.p.log(strings.TrimRight(line, "\r\n"))
	}
	return len(b), nil
}

func newRecordingProxy(t *testing.T, target string) *recordingProxy {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "proxy.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	p := &recordingProxy{sock: sock}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(client net.Conn) {
				defer client.Close()
				srv, err := net.Dial("unix", target)
				if err != nil {
					return
				}
				defer srv.Close()
				go func() { _, _ = io.Copy(client, srv) }()
				_, _ = io.Copy(io.MultiWriter(srv, &lineTee{p: p}), client)
			}(c)
		}
	}()
	return p
}

func sentReqs(p *recordingProxy, cmd string) []map[string]any {
	var out []map[string]any
	for _, line := range p.Lines() {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["cmd"] == cmd {
			out = append(out, m)
		}
	}
	return out
}

func TestOneConversationFullViewportDefaultAndOptInSplit(t *testing.T) {
	m := tiledModel()
	// Default tiles.One shows 1 viewport at any width >= 20.
	if got := viewportCount(m, 200); got != 1 {
		t.Fatalf("default tiles.One viewportCount(200) = %d, want 1", got)
	}
	// Opt-in split (tiles.Focus) shows 2 viewports when wide enough.
	m.Tiles = tiles.New(tiles.Focus, 2)
	m.Tiles.Fill("a")
	m.Tiles.Fill("b")
	if got := viewportCount(m, 140); got != 2 {
		t.Fatalf("opt-in split viewportCount(140) = %d, want 2", got)
	}
	lines := Render(m, 140, 20)
	joined := strings.Join(rightOfDivider(lines), "\n")
	if !strings.Contains(joined, "gear-refactor") || !strings.Contains(joined, "docs") {
		t.Fatalf("two split headers missing: %q", joined)
	}
	for _, l := range lines {
		if w := textwidth.Width(stripSGR(l)); w != 140 {
			t.Fatalf("split line width = %d, want 140: %q", w, l)
		}
	}
}

func TestViewportCutsColoredScreenRowsToWidth(t *testing.T) {
	m := tiledModel()
	long := strings.Repeat("x", 120)
	sc := attach.NewScreen(120, 2)
	cells := make([]proto.Cell, 120)
	for i := range cells {
		cells[i] = proto.Cell{Text: "x", FG: "#ff0000"}
	}
	sc.Apply(proto.Frame{Cols: 120, Rows: 2, RowsChanged: map[int][]proto.Cell{0: cells}})
	m.Screens["a"] = sc
	lines := Render(m, 120, 20)
	right := rightOfDivider(lines)
	found := false
	for _, r := range right {
		if strings.HasPrefix(r, "xxxx") {
			found = true
			if strings.Contains(r, long) {
				t.Fatalf("row not cut: %q", r)
			}
			if !strings.Contains(r, textwidth.Ellipsis) {
				t.Fatalf("cut row has no ellipsis: %q", r)
			}
		}
	}
	if !found {
		t.Fatalf("screen row missing from viewport: %q", right)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "\x1b[38;2;255;0;0m") {
		t.Fatal("viewport lost the row's foreground color")
	}
}

var _ = bufio.NewScanner
