package server

import (
	"bufio"
	"bytes"
	"context"
	"daisugi-verify/pando"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/steward"
)

// toolCall dials the tool socket and sends one request.
func toolCall(t *testing.T, path string, req steward.ToolRequest) steward.ToolResponse {
	t.Helper()
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	b, _ := json.Marshal(req)
	conn.Write(append(b, '\n'))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		t.Fatalf("no response: %v", err)
	}
	var resp steward.ToolResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

// toolSock is a tool socket on a test server, whose root pid the test sets.
type toolSock struct {
	*toolSocket
	root atomic.Int64
}

// Started names the process the socket serves, and its children.
func (ts *toolSock) Started(pid int) { ts.root.Store(int64(pid)) }

func toolsFixture(t *testing.T) (*Server, *stewardTable, *toolSock) {
	t.Helper()
	s := newTestServer(t)
	fc := s.standingFC()
	dir, err := os.MkdirTemp("", "ts-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ts := &toolSock{}
	sock, err := s.listenTools(fc, filepath.Join(dir, "tools.sock"), func() int { return int(ts.root.Load()) })
	if err != nil {
		t.Fatal(err)
	}
	ts.toolSocket = sock
	t.Cleanup(ts.Close)
	return s, fc, ts
}

func TestTheToolSocketServesTheSevenVerbsToItsOwnProcess(t *testing.T) {
	_, _, ts := toolsFixture(t)
	ts.Started(os.Getpid()) // this test process is the pane steward
	if fi, err := os.Stat(ts.Path()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v %v", fi, err)
	}
	// With no store on disk yet, the memory tools say so in one line.
	for _, tool := range []string{"zoom", "date", "recall", "view"} {
		if r := toolCall(t, ts.Path(), steward.ToolRequest{Tool: tool, Args: map[string]any{"id": 0, "n": 1, "query": "x"}}); !r.OK || r.Result != standingNoStore {
			t.Fatalf("%s = %+v", tool, r)
		}
	}
	if r := toolCall(t, ts.Path(), steward.ToolRequest{Tool: "status"}); !r.OK {
		t.Fatalf("status = %+v", r)
	}
	if r := toolCall(t, ts.Path(), steward.ToolRequest{Tool: "spawn", Args: map[string]any{"project": "p"}}); r.OK || !strings.Contains(r.Error, "brief is missing") {
		t.Fatalf("spawn = %+v", r)
	}
	if r := toolCall(t, ts.Path(), steward.ToolRequest{Tool: "spawn", Args: map[string]any{"project": "p", "brief": "b", "background": true}}); r.OK || !strings.Contains(r.Error, "pools were cut") {
		t.Fatalf("a background spawn = %+v", r)
	}
}

func TestOtherVerbsAreRefused(t *testing.T) {
	_, _, ts := toolsFixture(t)
	ts.Started(os.Getpid())
	for _, tool := range []string{"bash", "read", "agent.allow", "floor.chat", "pane.create", ""} {
		r := toolCall(t, ts.Path(), steward.ToolRequest{Tool: tool})
		if r.OK || !strings.Contains(r.Error, "no tool named") {
			t.Fatalf("%q = %+v", tool, r)
		}
	}
}

func TestAPeerOutsideTheStewardsTreeIsRefused(t *testing.T) {
	_, _, ts := toolsFixture(t)
	// The steward's process is a child of this test; this test is not below it.
	sleeper := exec.Command("sleep", "30")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() })
	ts.Started(sleeper.Process.Pid)
	r := toolCall(t, ts.Path(), steward.ToolRequest{Tool: "status"})
	if r.OK || !strings.Contains(r.Error, "refused") {
		t.Fatalf("status = %+v", r)
	}
}

func TestAPeerWhileNoStewardRunsIsRefused(t *testing.T) {
	_, _, ts := toolsFixture(t)
	r := toolCall(t, ts.Path(), steward.ToolRequest{Tool: "status"})
	if r.OK || !strings.Contains(r.Error, "refused") {
		t.Fatalf("status = %+v", r)
	}
}

// A refused peer that never ends its line is read up to the line cap and no
// further: the server closes, and the peer's writes fail before it has sent
// three times the cap.
func TestARefusedPeerThatNeverEndsItsLineIsReadOnlyToTheCap(t *testing.T) {
	_, _, ts := toolsFixture(t)
	conn, err := net.Dial("unix", ts.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	chunk := bytes.Repeat([]byte("x"), 1<<20)
	sent := 0
	_ = conn.SetWriteDeadline(time.Now().Add(20 * time.Second))
	for sent < 3*steward.MaxToolLine {
		n, err := conn.Write(chunk)
		sent += n
		if err != nil {
			break
		}
	}
	if sent >= 3*steward.MaxToolLine {
		t.Fatalf("the server read %d bytes of a line with no end", sent)
	}
}

func TestAChildOfTheStewardsProcessIsServed(t *testing.T) {
	_, _, ts := toolsFixture(t)
	// The steward's process is this test's child; it dials the socket with
	// this test's own helper binary: the test binary.
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperDialsTheToolSocket")
	cmd.Env = append(os.Environ(), "COPPICE_HELPER_SOCK="+ts.Path())
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ts.Started(cmd.Process.Pid)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "RESULT=no workers") {
		t.Fatalf("helper output: %s", out.String())
	}
}

// TestHelperDialsTheToolSocket runs inside the child process of the test
// above: it waits for the parent to name it, then asks for the status.
func TestHelperDialsTheToolSocket(t *testing.T) {
	sock := os.Getenv("COPPICE_HELPER_SOCK")
	if sock == "" {
		t.Skip("a helper of another test")
	}
	// The server learns this process's pid after Start returns; retry.
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(steward.ToolRequest{Tool: "status"})
		conn.Write(append(b, '\n'))
		line, _ := bufio.NewReader(conn).ReadBytes('\n')
		conn.Close()
		var r steward.ToolResponse
		_ = json.Unmarshal(line, &r)
		if r.OK {
			os.Stdout.WriteString("RESULT=" + r.Result + "\n")
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("never served: %+v", r)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestNothingIsServedAfterTheSocketCloses(t *testing.T) {
	_, _, ts := toolsFixture(t)
	ts.Started(os.Getpid())
	path := ts.Path()
	ts.Close()
	if _, err := net.DialTimeout("unix", path, time.Second); err == nil {
		t.Fatal("the socket still takes connections")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the socket file is still there: %v", err)
	}
}

func TestAStaleSocketIsRemoved(t *testing.T) {
	s := newTestServer(t)
	fc := s.standingFC()
	dir, err := os.MkdirTemp("", "ts-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	stale := filepath.Join(dir, "tools.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	l.Close() // the file stays, as after a crash
	if _, err := os.Lstat(stale); err != nil {
		t.Fatal("no stale socket to test with")
	}
	root := func() int { return 0 }
	ts, err := s.listenTools(fc, stale, root)
	if err != nil {
		t.Fatalf("listenTools: %v", err)
	}
	ts.Close()
	// Anything else at the name is not removed.
	if err := os.WriteFile(stale, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.listenTools(fc, stale, root); err == nil || read(stale) != "mine" {
		t.Fatalf("a file was taken for a stale socket: %v", err)
	}
}

// A standing socket path of 100 bytes or more is refused before anything
// is made, with words that say why (FR-R-9).
func TestAStandingSocketPathOf100BytesOrMoreIsRefused(t *testing.T) {
	e := newFakeEnv(t)
	long := filepath.Join(e.dir, strings.Repeat("x", 110))
	s, err := New(Config{SocketPath: filepath.Join(e.dir, "s.sock"), DataDir: filepath.Join(e.dir, "data"),
		StewardDir: filepath.Join(e.dir, "state", "coppice", "steward"), HookHome: e.dir, Steward: StewardConfig{LogDir: long}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	_, err = s.ensureStanding()
	if err == nil || !strings.Contains(err.Error(), "is too long for a socket. Use a shorter data dir") {
		t.Fatalf("ensureStanding = %v", err)
	}
	if _, serr := os.Lstat(long); serr == nil {
		t.Fatal("the log dir was made for a socket that cannot open")
	}
}

// The steward's check before the chat-mode cut: the steward's recall, view, zoom
// and date keep reading the steward's store, read-only, in pane mode, as
// the pando MCP server does.
func TestThePaneStewardsMemoryToolsReadTheStore(t *testing.T) {
	s, _, ts := toolsFixture(t)
	ts.Started(os.Getpid())
	store := s.stewardStoreDir()
	c, err := pando.Open(context.Background(), pando.Config{Dir: store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Append(context.Background(), pando.KindUser, "the harbour lamp is blue"); err != nil {
		t.Fatal(err)
	}
	c.Close()
	call := func(tool string, args map[string]any) string {
		r := toolCall(t, ts.Path(), steward.ToolRequest{Tool: tool, Args: args})
		if !r.OK {
			t.Fatalf("%s = %+v", tool, r)
		}
		return r.Result
	}
	if got := call("recall", map[string]any{"query": "harbour"}); !strings.Contains(got, "0+1") {
		t.Fatalf("recall: %q", got)
	}
	if got := call("zoom", map[string]any{"id": 0, "n": 1}); !strings.Contains(got, "the harbour lamp is blue") {
		t.Fatalf("zoom: %q", got)
	}
	if got := call("view", nil); !strings.Contains(got, "harbour") {
		t.Fatalf("view: %q", got)
	}
	if got := call("date", map[string]any{"id": 0}); !strings.Contains(got, time.Now().UTC().Format("2006-01-02")) {
		t.Fatalf("date: %q", got)
	}
	// Read-only: the store is not locked by the tools.
	w, err := pando.Open(context.Background(), pando.Config{Dir: store})
	if err != nil {
		t.Fatalf("the store is held: %v", err)
	}
	w.Close()
}
