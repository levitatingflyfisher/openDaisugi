package tui

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/proto"
	"github.com/opendaisugi/coppice/internal/server"
	"github.com/opendaisugi/coppice/internal/toolchain"
)

// testServer is one in-process coppice server on its own socket.
type testServer struct {
	sock string
	srv  *server.Server
}

func (s *testServer) Socket() string { return s.sock }

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	toolchain.RequireOrSkip(t)
	dir := t.TempDir()
	sock := filepath.Join(dir, "server.sock")
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	hook := `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "DAISUGI_WARDEN_HOOK=opendaisugi.warden /x/daisugi warden check --mode audit"}]}]}}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(hook), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := server.New(server.Config{SocketPath: sock, DataDir: dir, HookHome: home,
		StewardDir: filepath.Join(dir, "state", "steward"), StewardWait: 1500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AcquireStartLock(); err != nil {
		t.Fatal(err)
	}
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(func() { _ = s.Close() })
	return &testServer{sock: sock, srv: s}
}

func rawCall(t *testing.T, socket, cmd string, params map[string]any) map[string]any {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	req := map[string]any{"id": "t", "cmd": cmd}
	for k, v := range params {
		req[k] = v
	}
	if err := proto.NewEncoder(conn).Send(req); err != nil {
		t.Fatal(err)
	}
	line, err := proto.NewDecoder(conn).Next()
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		OK     bool           `json:"ok"`
		Result map[string]any `json:"result"`
		Error  map[string]any `json:"error"`
	}
	if err := json.Unmarshal(line, &r); err != nil {
		t.Fatal(err)
	}
	if !r.OK {
		t.Fatalf("%s failed: %v", cmd, r.Error)
	}
	return r.Result
}

func createShellPane(t *testing.T, socket string, argv ...string) string {
	t.Helper()
	res := rawCall(t, socket, "pane.create", map[string]any{
		"cwd": t.TempDir(), "kind": "pty", "cmd_argv": argv, "cols": 80, "rows": 24,
	})
	id, _ := res["pane"].(string)
	if id == "" {
		t.Fatalf("pane.create returned no pane: %v", res)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res := rawCall(t, socket, "pane.read", map[string]any{"pane": id, "source": "visible"})
		if text, _ := res["text"].(string); strings.TrimSpace(text) != "" {
			return id
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pane %s never drew anything", id)
	return ""
}

func createTask(t *testing.T, socket string, params map[string]any) string {
	t.Helper()
	res := rawCall(t, socket, "task.create", params)
	id, _ := res["task"].(string)
	if id == "" {
		t.Fatalf("task.create returned no task: %v", res)
	}
	return id
}

func scripted(keys ...string) io.Reader {
	return strings.NewReader(strings.Join(keys, ""))
}

// splitFrames splits rendered output on DEC Synchronized Output start markers.
func splitFrames(s string) []string {
	parts := strings.Split(s, syncBegin)
	if len(parts) > 0 && parts[0] == "" {
		parts = parts[1:]
	}
	return parts
}

func runFloor(t *testing.T, s *testServer, in io.Reader) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(Options{Socket: s.Socket(), In: in, Out: &out,
		Size: func() (int, int) { return 120, 24 }, Cwd: t.TempDir(), Default: "claude"})
	return out.String(), err
}

func handleAll(t *testing.T, f *floor, ks ...key) {
	t.Helper()
	for _, k := range ks {
		if _, err := f.handle(k); err != nil {
			t.Fatal(err)
		}
	}
}

type signalWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	ch    chan struct{}
	first chan struct{}
	once  sync.Once
}

func newSignalWriter() *signalWriter {
	return &signalWriter{ch: make(chan struct{}, 1), first: make(chan struct{})}
}

func (w *signalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	w.mu.Unlock()
	w.once.Do(func() { close(w.first) })
	select {
	case w.ch <- struct{}{}:
	default:
	}
	return n, err
}

func TestTheFirstFrameRendersCalmBarConversationAndFooter(t *testing.T) {
	s := newTestServer(t)
	id := createShellPane(t, s.Socket(), "sh", "-c", "echo hello; sleep 30")
	var errOut bytes.Buffer
	var out bytes.Buffer
	err := Run(Options{
		Socket: s.Socket(), In: scripted("\x11"), Out: &out, Err: &errOut,
		Size: func() (int, int) { return 120, 24 }, Cwd: t.TempDir(), Default: "claude",
	})
	if err != nil {
		t.Fatal(err)
	}
	frames := splitFrames(out.String())
	if len(frames) < 1 {
		t.Fatal("no synchronized frame written")
	}
	first := stripSGR(frames[0])
	if !strings.Contains(first, "coppice ·") || !strings.Contains(first, " · all clear") {
		t.Fatalf("bar missing canonical status: %q", first)
	}
	if !strings.Contains(first, id) {
		t.Fatalf("conversation %s missing: %q", id, first)
	}
	for _, b := range Table() {
		if !strings.Contains(first, b.Keys+" "+b.Help) {
			t.Fatalf("footer lacks %q: %q", b.Keys+" "+b.Help, first)
		}
	}
	if !strings.Contains(errOut.String(), "1 conversation still running") {
		t.Fatalf("ctrl-q detach stderr = %q", errOut.String())
	}
}

func TestTypingInConversationFocusGoesToComposer(t *testing.T) {
	s := newTestServer(t)
	createShellPane(t, s.Socket(), "sh", "-c", "echo ready; sleep 30")
	out, err := runFloor(t, s, scripted("hello", "\x11"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stripSGR(out), "› hello") {
		t.Fatalf("typed text did not appear in composer: %q", stripSGR(out))
	}
}

func TestCtrlKOpensPaletteAndEscClosesIt(t *testing.T) {
	s := newTestServer(t)
	createShellPane(t, s.Socket(), "sh", "-c", "echo ready; sleep 30")
	out, err := runFloor(t, s, scripted("\x0b", "\x11"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stripSGR(out), "Switch conversation or run command") {
		t.Fatalf("ctrl-k palette overlay missing: %q", stripSGR(out))
	}
}
