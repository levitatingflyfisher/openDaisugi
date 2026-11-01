package server

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/toolchain"
)

// The per-pane socket: the coppice half of the resident MCP service (the
// interface of 15 Nov 2026, "Paths" and "Coppice server").

// shortRuntime gives the server a runtime dir of its own, short enough
// for a socket path, and returns it.
func shortRuntime(t *testing.T, s *Server) string {
	t.Helper()
	rt, err := os.MkdirTemp("", "cr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	s.getenv = func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return rt
		}
		return os.Getenv(k)
	}
	return rt
}

// fakeResident listens on <rt>/opendaisugi/mcp.sock. Each connection's
// first line is sent on lines; the rest is echoed back with "echo:".
type fakeResident struct {
	lines chan string
	mu    sync.Mutex
	conns []net.Conn
}

func startFakeResident(t *testing.T, rt string) *fakeResident {
	t.Helper()
	dir := filepath.Join(rt, "opendaisugi")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(dir, "mcp.sock"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeResident{lines: make(chan string, 200)}
	t.Cleanup(func() {
		_ = ln.Close()
		f.mu.Lock()
		for _, c := range f.conns {
			_ = c.Close()
		}
		f.mu.Unlock()
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns = append(f.conns, c)
			f.mu.Unlock()
			go func() {
				// A service ends its side once the caller has ended its.
				defer c.Close()
				r := bufio.NewReader(c)
				head, err := r.ReadString('\n')
				if err != nil {
					return
				}
				f.lines <- head
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					_, _ = io.WriteString(c, "echo:"+l)
				}
			}()
		}
	}()
	return f
}

func (f *fakeResident) next(t *testing.T) string {
	t.Helper()
	select {
	case l := <-f.lines:
		return l
	case <-time.After(5 * time.Second):
		t.Fatal("the resident service got no header")
	}
	return ""
}

func (f *fakeResident) none(t *testing.T, wait time.Duration) {
	t.Helper()
	select {
	case l := <-f.lines:
		t.Fatalf("the resident service got %q", l)
	case <-time.After(wait):
	}
}

func fencedPane(t *testing.T, s *Server, extra string) (string, *LivePane) {
	t.Helper()
	res := createByHarness(t, s, extra)
	id, _ := res["pane"].(string)
	if id == "" {
		t.Fatalf("no pane: %v", res)
	}
	t.Cleanup(func() { closePane(t, s, id) })
	lp, ok := s.Live(id)
	if !ok {
		t.Fatalf("no live record for %s", id)
	}
	return id, lp
}

func paneHash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:12]
}

// serverPanes is a server's own folder of pane folders under rt.
func serverPanes(s *Server, rt string) string {
	sum := sha256.Sum256([]byte(s.cfg.SocketPath))
	return filepath.Join(rt, "coppice", "p", hex.EncodeToString(sum[:])[:8])
}

// The folder is <rt>/coppice/p/<first 12 hex of sha256(id)>, whatever
// the id's length, so the socket path stays under the 108-byte limit.
func TestThePaneSocketPathIsShortForALongID(t *testing.T) {
	long := strings.Repeat("w9:p", 200)
	// The longest server socket path a floor uses is no part of it: the
	// server's folder is a hash too.
	server := "/run/user/1000/coppice/" + strings.Repeat("s", 200) + ".sock"
	sum := sha256.Sum256([]byte(server))
	root := paneSockRootFor("/run/user/1000", server)
	dir := paneSockDir(root, long)
	if dir != "/run/user/1000/coppice/p/"+hex.EncodeToString(sum[:])[:8]+"/"+paneHash(long) {
		t.Fatalf("dir %s", dir)
	}
	if n := len(filepath.Join(dir, paneSockName)); n >= sunPathMax {
		t.Fatalf("the socket path is %d bytes", n)
	}
	if paneSockRootFor("", server) != "" || paneSockRootFor("run/user/1000", server) != "" {
		t.Fatal("a root without an absolute runtime dir")
	}
}

// A pane with a long id gets its socket, and a runtime dir so long the
// socket path would pass the limit gets none.
func TestALongPaneIDStillGetsItsSocketAndATooLongPathNone(t *testing.T) {
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	long := strings.Repeat("w9:p", 200)
	ps := s.openPaneSock(layout.Pane{ID: long, Cwd: "/"})
	if ps == nil {
		t.Fatal("no socket for a long id")
	}
	defer ps.close()
	if !strings.HasPrefix(ps.sockPath(), serverPanes(s, rt)+"/") || len(ps.sockPath()) >= sunPathMax {
		t.Fatalf("socket %s", ps.sockPath())
	}
	deep := filepath.Join(rt, strings.Repeat("d", 90))
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	s.getenv = func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return deep
		}
		return os.Getenv(k)
	}
	if ps := s.openPaneSock(layout.Pane{ID: "w1:p1", Cwd: "/"}); ps != nil {
		ps.close()
		t.Fatalf("a socket past the limit: %s", ps.sockPath())
	}
}

// A fenced pane gets its folder (0700) and socket (0600); the fence argv
// names the plan file and the socket file, and the env names the socket.
// The live record keeps what the pane started with; the saved layout
// keeps none of it. Only the socket file in the folder is granted: the
// folder reaches the fence only as --plan-out's file.
func TestAFencedPaneGetsItsOwnSocketAndPlanFile(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	armWarden(t, s)
	id, lp := fencedPane(t, s, "")
	dir := filepath.Join(serverPanes(s, rt), paneHash(id))
	sock := filepath.Join(dir, "agent.sock")
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Fatalf("the folder: %v %v", err, st)
	}
	if st, err := os.Lstat(sock); err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Fatalf("the socket: %v %v", err, st)
	}
	if lp.sock == nil || lp.sock.dir != dir || lp.sock.ln == nil {
		t.Fatalf("the live record has no socket: %+v", lp.sock)
	}
	w := lp.startArgv
	if !hasPair(w, "--plan-out", filepath.Join(dir, "plan.json")) || !hasPair(w, "--coppice-socket", sock) {
		t.Fatalf("the fence argv: %v", w)
	}
	for i, a := range w {
		if strings.HasPrefix(a, dir) && !(i > 0 && (w[i-1] == "--plan-out" && a == dir+"/plan.json" ||
			w[i-1] == "--coppice-socket" && a == sock)) {
			t.Errorf("the argv names the folder otherwise: %v", w)
		}
	}
	if lp.startEnv["COPPICE_PANE_SOCKET"] != sock {
		t.Fatalf("the env: %v", lp.startEnv)
	}
	if lp.startCwd != "/" {
		t.Fatalf("the cwd: %q", lp.startCwd)
	}
	s.saveLayoutNow()
	body, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "layout.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "agent.sock") || strings.Contains(string(body), "plan.json") ||
		strings.Contains(string(body), "COPPICE_PANE_SOCKET") {
		t.Fatalf("the saved layout keeps the socket: %s", body)
	}
}

// A request cannot name a socket for a fenced pane: the variable is the
// server's alone.
func TestARequestCannotSetThePaneSocketVariable(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	s.getenv = func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return ""
		}
		return os.Getenv(k)
	}
	armWarden(t, s)
	_, lp := fencedPane(t, s, `,"env":{"COPPICE_PANE_SOCKET":"/tmp/elsewhere.sock"}`)
	if v, ok := lp.startEnv["COPPICE_PANE_SOCKET"]; ok {
		t.Fatalf("the request's socket stood: %q", v)
	}
}

// With no absolute XDG_RUNTIME_DIR there is no socket and no fallback:
// the pane starts fenced, without --plan-out, and nothing is made.
func TestNoRuntimeDirMeansNoPaneSocket(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	for _, rt := range []string{"", "relative/run"} {
		s := newTestServer(t)
		s.getenv = func(k string) string {
			if k == "XDG_RUNTIME_DIR" {
				return rt
			}
			return os.Getenv(k)
		}
		armWarden(t, s)
		_, lp := fencedPane(t, s, "")
		if lp.sock != nil || lp.startEnv["COPPICE_PANE_SOCKET"] != "" {
			t.Fatalf("rt %q: a socket: %+v %v", rt, lp.sock, lp.startEnv)
		}
		for _, a := range lp.startArgv {
			if a == "--plan-out" {
				t.Fatalf("rt %q: --plan-out with no socket: %v", rt, lp.startArgv)
			}
		}
		if len(lp.startArgv) == 0 || !lp.fenced {
			t.Fatalf("rt %q: the pane is not fenced: %v", rt, lp.startArgv)
		}
	}
}

// A connection to a pane's socket reaches the resident service with the
// header line first, exactly, then the bytes, both ways. A second pane's
// connection names its own pane.
func TestAPaneConnectionCarriesTheHeaderThenTheBytes(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	armWarden(t, s)
	res := startFakeResident(t, rt)
	ids := []string{}
	for range 2 {
		id, _ := fencedPane(t, s, "")
		ids = append(ids, id)
	}
	if ids[0] == ids[1] {
		t.Fatal("one id for two panes")
	}
	for _, id := range ids {
		dir := filepath.Join(serverPanes(s, rt), paneHash(id))
		c, err := net.Dial("unix", filepath.Join(dir, "agent.sock"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(c, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`+"\n"); err != nil {
			t.Fatal(err)
		}
		want := `{"v":1,"pane":"` + id + `","plan":"` + dir + `/plan.json","workspace":"/"}` + "\n"
		if got := res.next(t); got != want {
			t.Fatalf("the header:\n got %q\nwant %q", got, want)
		}
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		back, err := bufio.NewReader(c).ReadString('\n')
		if err != nil || back != `echo:{"jsonrpc":"2.0","id":1,"method":"initialize"}`+"\n" {
			t.Fatalf("the bytes back: %q %v", back, err)
		}
		_ = c.Close()
	}
}

// Once the pane ends, its socket is gone and its folder removed; a
// connection the listener took for a pane with no live record gets
// nothing, and the service sees nothing.
func TestAConnectionAfterThePaneEndsGetsNothing(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	armWarden(t, s)
	res := startFakeResident(t, rt)
	id, lp := fencedPane(t, s, "")
	ps := lp.sock
	dir := ps.dir
	closePane(t, s, id)
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("the folder is still there: %v", err)
	}
	if c, err := net.Dial("unix", filepath.Join(dir, "agent.sock")); err == nil {
		_ = c.Close()
		t.Fatal("the socket still answers")
	}
	// A connection the listener took just as the record went.
	a, b := net.Pipe()
	if _, ok := s.admitPaneConn(ps, a); ok {
		t.Fatal("admitted a connection for an ended pane")
	}
	_ = b.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := b.Read(make([]byte, 1)); err == nil || n != 0 {
		t.Fatalf("read %d bytes, %v", n, err)
	}
	res.none(t, 200*time.Millisecond)
}

// Caps per pane: at most four open connections, and 60 new ones a minute.
// One over either cap is closed with no header.
func TestConnectionsOverTheCapsAreClosed(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	armWarden(t, s)
	res := startFakeResident(t, rt)
	id, lp := fencedPane(t, s, "")
	sock := lp.sock.sockPath()
	dial := func() net.Conn {
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	closed := func(c net.Conn) bool {
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err := c.Read(make([]byte, 1))
		return err == io.EOF
	}
	var open []net.Conn
	for range paneSockMaxOpen {
		c := dial()
		open = append(open, c)
		if !strings.Contains(res.next(t), `"pane":"`+id+`"`) {
			t.Fatal("a header for another pane")
		}
	}
	over := dial()
	if !closed(over) {
		t.Fatal("a fifth open connection was not closed")
	}
	res.none(t, 200*time.Millisecond)
	for _, c := range open {
		_ = c.Close()
	}
	// The open count drops as each forward ends.
	deadline := time.Now().Add(5 * time.Second)
	for lp.sock.openCount() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// Four taken; 56 more fill the minute.
	for range paneSockPerMinute - paneSockMaxOpen {
		c := dial()
		res.next(t)
		_ = c.Close()
		deadline := time.Now().Add(5 * time.Second)
		for lp.sock.openCount() >= paneSockMaxOpen && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}
	if !closed(dial()) {
		t.Fatal("a 61st connection in the minute was not closed")
	}
	res.none(t, 200*time.Millisecond)
	// A minute on, a new one is let in.
	lp.sock.mu.Lock()
	lp.sock.now = func() time.Time { return time.Now().Add(61 * time.Second) }
	lp.sock.mu.Unlock()
	c := dial()
	defer c.Close()
	res.next(t)
}

// A late close of an earlier run leaves a later run's folder alone: both
// runs of one pane id share the folder.
func TestALateCloseLeavesALaterRunsFolder(t *testing.T) {
	s := newTestServer(t)
	shortRuntime(t, s)
	rec := layout.Pane{ID: "w1:p1", Cwd: "/"}
	first := s.openPaneSock(rec)
	second := s.openPaneSock(rec)
	if first == nil || second == nil {
		t.Fatal("no socket")
	}
	defer second.close()
	first.close()
	if _, err := os.Lstat(second.sockPath()); err != nil {
		t.Fatalf("the later run's socket went: %v", err)
	}
	second.close()
	if _, err := os.Lstat(second.dir); !os.IsNotExist(err) {
		t.Fatalf("the folder stayed: %v", err)
	}
}

// At start the server removes every leftover pane folder: no pane outlives
// the server.
func TestLeftoverPaneFoldersAreRemovedAtStart(t *testing.T) {
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	old := filepath.Join(serverPanes(s, rt), "0123456789ab")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "plan.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(serverPanes(s, rt))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Fatalf("leftovers: %v", ents)
	}
}

// Server shutdown closes every pane socket and removes its folder.
func TestServerCloseRemovesThePaneFolders(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	armWarden(t, s)
	res := createByHarness(t, s, "")
	id, _ := res["pane"].(string)
	if id == "" {
		t.Fatalf("no pane: %v", res)
	}
	dir := filepath.Join(serverPanes(s, rt), paneHash(id))
	if _, err := os.Lstat(dir); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("the folder outlived the server: %v", err)
	}
}

// Every coppice server of this user shares the runtime dir. Each keeps its
// pane folders in a folder of its own, keyed by its socket path, and its
// sweep and its starts touch nothing outside it: a trial or test server
// never removes the live floor's sockets (the allotment lead's review of 452221b4).
func TestTwoServersKeepTheirOwnPaneFolders(t *testing.T) {
	a, b := newTestServer(t), newTestServer(t)
	rt := shortRuntime(t, a)
	b.getenv = a.getenv
	if serverPanes(a, rt) == serverPanes(b, rt) {
		t.Fatal("two servers share a folder")
	}
	rec := layout.Pane{ID: "w1:p1", Cwd: "/"}
	pa := a.openPaneSock(rec)
	if pa == nil {
		t.Fatal("no socket for a")
	}
	defer pa.close()
	pb := b.openPaneSock(rec)
	if pb == nil {
		t.Fatal("no socket for b")
	}
	defer pb.close()
	if pa.dir == pb.dir {
		t.Fatalf("one folder for one pane id on two servers: %s", pa.dir)
	}
	if _, err := os.Lstat(pa.sockPath()); err != nil {
		t.Fatalf("b's start took a's socket: %v", err)
	}
	// A leftover of b's own goes; a's live folder stays.
	stale := filepath.Join(serverPanes(b, rt), "0123456789ab")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := b.Listen(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(pa.sockPath()); err != nil {
		t.Fatalf("b's sweep took a's socket: %v", err)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatalf("b's own leftover stayed: %v", err)
	}
	if _, err := os.Lstat(pb.sockPath()); !os.IsNotExist(err) {
		t.Fatalf("b's sweep left its own folder: %v", err)
	}
}

// The suite never makes or removes anything in the real runtime dir: the
// test server's runtime dir is a scratch one.
func TestTheTestServerHasAScratchRuntimeDir(t *testing.T) {
	s := newTestServer(t)
	rt := s.getenv("XDG_RUNTIME_DIR")
	real := fmt.Sprintf("/run/user/%d", os.Getuid())
	if rt == "" || strings.HasPrefix(rt, real) || strings.HasPrefix(os.Getenv("XDG_RUNTIME_DIR"), real) {
		t.Fatalf("the runtime dir is %q (env %q)", rt, os.Getenv("XDG_RUNTIME_DIR"))
	}
	if s.paneSockRoot() == "" || !strings.HasPrefix(s.paneSockRoot(), rt+"/") {
		t.Fatalf("the pane root %q is not under %q", s.paneSockRoot(), rt)
	}
}

// A client that writes one request, then shuts its write side, still gets
// its answer: an EOF one way half-closes the other side and the forward
// ends only when both ways are done.
func TestAHalfClosedRequestStillGetsItsAnswer(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	armWarden(t, s)
	// This service answers only once the request has ended.
	if err := os.MkdirAll(filepath.Join(rt, "opendaisugi"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(rt, "opendaisugi", "mcp.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		rest, _ := io.ReadAll(r)
		_, _ = io.WriteString(c, "answer:"+string(rest))
	}()
	_, lp := fencedPane(t, s, "")
	c, err := net.Dial("unix", lp.sock.sockPath())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "request\n"); err != nil {
		t.Fatal(err)
	}
	if err := c.(*net.UnixConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := io.ReadAll(c)
	if string(got) != "answer:request\n" {
		t.Fatalf("the answer: %q %v", got, err)
	}
}

// The caps are checked in the accept loop: a connection over them is
// closed there, and no forwarding goroutine starts for it. So a pane that
// loops connect and close runs at most four forwards.
func TestNoForwardStartsForAConnectionOverTheCaps(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	armWarden(t, s)
	res := startFakeResident(t, rt)
	_, lp := fencedPane(t, s, "")
	var open []net.Conn
	defer func() {
		for _, c := range open {
			_ = c.Close()
		}
	}()
	for range paneSockMaxOpen {
		c, err := net.Dial("unix", lp.sock.sockPath())
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, c)
		res.next(t)
	}
	for range 30 {
		c, err := net.Dial("unix", lp.sock.sockPath())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Read(make([]byte, 1)); err != io.EOF {
			t.Fatalf("an over-cap connection was not closed: %v", err)
		}
		_ = c.Close()
	}
	if n := lp.sock.forwards.Load(); n != paneSockMaxOpen {
		t.Fatalf("%d forwards started, want %d", n, paneSockMaxOpen)
	}
}

// A forward whose resident side never answers ends with the pane: closing
// the pane's socket closes both sides of every forward, so none holds its
// goroutine and buffers after the pane is gone (the allotment lead, after 49cd2f0e).
func TestAForwardTheServiceNeverAnswersEndsWithThePane(t *testing.T) {
	toolchain.RequireOrSkip(t)
	fakeFenceBin(t)
	saveFakeHarness(t)
	s := newTestServer(t)
	rt := shortRuntime(t, s)
	armWarden(t, s)
	if err := os.MkdirAll(filepath.Join(rt, "opendaisugi"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(rt, "opendaisugi", "mcp.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	held := make(chan net.Conn, 1)
	go func() {
		// Takes the connection and never answers or closes it.
		c, err := ln.Accept()
		if err == nil {
			held <- c
		}
	}()
	id, lp := fencedPane(t, s, "")
	ps := lp.sock
	c, err := net.Dial("unix", ps.sockPath())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "request\n"); err != nil {
		t.Fatal(err)
	}
	_ = c.(*net.UnixConn).CloseWrite()
	var r net.Conn
	select {
	case r = <-held:
		defer r.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("the service was never dialled")
	}
	if ps.openCount() != 1 {
		t.Fatalf("%d forwards open, want 1", ps.openCount())
	}
	closePane(t, s, id)
	deadline := time.Now().Add(5 * time.Second)
	for ps.openCount() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := ps.openCount(); n != 0 {
		t.Fatalf("%d forwards outlived the pane", n)
	}
}
