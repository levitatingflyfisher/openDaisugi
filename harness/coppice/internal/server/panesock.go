package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
)

// The per-pane socket: the coppice half of the resident MCP service (the
// interface of 15 Nov 2026, agreed with the security review and the allotment lead). A fenced pane
// cannot open the openDaisugi data folder, so its MCP server talks to a
// resident service outside the fence. Coppice brokers who is calling: each
// fenced pane gets a socket of its own, granted to that pane alone, and
// coppice knows the caller by which socket accepted. It forwards each
// connection to the resident service behind one header line that names
// the pane, its real fence plan and its workspace. The pane reaches no
// other socket, and nothing in its folder but its socket, so it can name
// neither another pane nor another plan.

const (
	paneSockName = "agent.sock"
	panePlanName = "plan.json"
	// paneSockMaxOpen and paneSockPerMinute are the caps per pane: open
	// connections at once, and new connections in any minute.
	paneSockMaxOpen   = 4
	paneSockPerMinute = 60
	// paneSockBuf is each direction's copy buffer. The forwards of one
	// pane hold at most paneSockMaxOpen*2 of them, in the server's own
	// memory: 128 KiB a pane.
	paneSockBuf = 16 << 10
	// sunPathMax is sizeof(sun_path): a socket path must be shorter.
	sunPathMax = 108
	// residentDialWait bounds the dial to the resident service.
	residentDialWait = 2 * time.Second
)

// paneSockRootFor is this server's own folder of pane folders,
// <rt>/coppice/p/<first 8 hex digits of sha256(server socket path)>, or ""
// when rt is not an absolute path. There is no fallback to the data home.
// Every coppice server of this user shares <rt>/coppice/p, and the start
// lock guards only one data dir: so a server makes, sweeps and removes
// only inside its own folder, and a trial or test server never touches
// the live floor's sockets.
func paneSockRootFor(rt, serverSock string) string {
	if !filepath.IsAbs(rt) {
		return ""
	}
	sum := sha256.Sum256([]byte(serverSock))
	return filepath.Join(rt, "coppice", "p", hex.EncodeToString(sum[:])[:8])
}

// paneSockDir is a pane's folder: the first 12 hex digits of sha256(id),
// so a long id cannot push the socket path past sun_path.
func paneSockDir(root, id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(root, hex.EncodeToString(sum[:])[:12])
}

func (s *Server) paneSockRoot() string {
	return paneSockRootFor(s.getenv("XDG_RUNTIME_DIR"), s.cfg.SocketPath)
}

// residentSock is the resident service's socket,
// <rt>/opendaisugi/mcp.sock, or "" with no absolute runtime dir.
func (s *Server) residentSock() string {
	rt := s.getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(rt) {
		return ""
	}
	return filepath.Join(rt, "opendaisugi", "mcp.sock")
}

// paneSock is one fenced pane's socket and the forwards it carries.
type paneSock struct {
	pane, dir, workspace string
	ln                   *net.UnixListener
	// made is the socket file as it was made: close removes the folder
	// only while that file is still there, never a later run's.
	made os.FileInfo

	mu     sync.Mutex
	closed bool
	// open are the pane-side connections being forwarded now, and resident
	// the service side of each, in the same slot. close closes both, so a
	// forward the service never answers ends with the pane.
	open     [paneSockMaxOpen]net.Conn
	resident [paneSockMaxOpen]net.Conn
	// taken are the times of the last paneSockPerMinute admissions, a
	// ring; next is the oldest.
	taken [paneSockPerMinute]time.Time
	next  int
	now   func() time.Time
	// forwards counts the forwarding goroutines started: one per admitted
	// connection, never one for a connection over the caps.
	forwards atomic.Int64
}

func (p *paneSock) sockPath() string { return filepath.Join(p.dir, paneSockName) }

// planPath is the pane's plan file. It must stay in the per-pane runtime
// folder, which no pane can write: its placement is its protection (the security review).
func (p *paneSock) planPath() string { return filepath.Join(p.dir, panePlanName) }

// privateDir makes d (and its parents) and checks d is a real directory of
// this user's, mode 0700.
func privateDir(d string) error {
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(d)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || st.Uid != uint32(os.Getuid()) {
		return fmt.Errorf("%s is not a directory of this user's", d)
	}
	return os.Chmod(d, 0o700)
}

// openPaneSock makes a fenced pane's folder and socket and starts taking
// connections on it. nil means the pane gets no MCP service, and one log
// line says why: no absolute XDG_RUNTIME_DIR, a path past sun_path, or a
// folder or socket that could not be made.
func (s *Server) openPaneSock(rec layout.Pane) *paneSock {
	root := s.paneSockRoot()
	if root == "" {
		log.Printf("pane %s: XDG_RUNTIME_DIR is unset or not absolute, so this fenced pane has no MCP socket", rec.ID)
		return nil
	}
	p := &paneSock{pane: rec.ID, dir: paneSockDir(root, rec.ID), workspace: rec.Cwd, now: time.Now}
	if n := len(p.sockPath()); n >= sunPathMax {
		log.Printf("pane %s: the MCP socket path %s is %d bytes, past the %d-byte limit, so this fenced pane has no MCP socket",
			rec.ID, p.sockPath(), n, sunPathMax)
		return nil
	}
	fail := func(err error) *paneSock {
		log.Printf("pane %s: cannot make its MCP socket in %s (%v), so this fenced pane has no MCP socket", rec.ID, p.dir, err)
		_ = os.RemoveAll(p.dir)
		return nil
	}
	if err := privateDir(root); err != nil {
		return fail(err)
	}
	// A folder of an earlier run of this id goes: its pane is not live.
	_ = os.RemoveAll(p.dir)
	if err := os.Mkdir(p.dir, 0o700); err != nil {
		return fail(err)
	}
	if err := os.Chmod(p.dir, 0o700); err != nil {
		return fail(err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: p.sockPath(), Net: "unix"})
	if err != nil {
		return fail(err)
	}
	// close removes the folder itself, and only its own (see made).
	ln.SetUnlinkOnClose(false)
	if err := os.Chmod(p.sockPath(), 0o600); err != nil {
		_ = ln.Close()
		return fail(err)
	}
	made, err := os.Lstat(p.sockPath())
	if err != nil {
		_ = ln.Close()
		return fail(err)
	}
	p.ln, p.made = ln, made
	go s.acceptPaneSock(p)
	return p
}

// acceptPaneSock checks each connection against the caps in the accept
// loop itself, a cheap check under the mutex, and closes a refused one
// there. Only an admitted connection gets a goroutine, so a pane runs at
// most paneSockMaxOpen forwards however fast it connects.
func (s *Server) acceptPaneSock(p *paneSock) {
	for {
		c, err := p.ln.AcceptUnix()
		if err != nil {
			return
		}
		slot, ok := s.admitPaneConn(p, c)
		if !ok {
			continue
		}
		p.forwards.Add(1)
		go s.forwardPaneConn(p, c, slot)
	}
}

// admitPaneConn lets c in, or closes it with nothing sent: a peer of
// another user, no live record whose socket this still is, or over the
// caps.
func (s *Server) admitPaneConn(p *paneSock, c net.Conn) (int, bool) {
	if uc, ok := c.(*net.UnixConn); ok {
		if uid, err := s.peerUID(uc); err != nil || uid != uint32(os.Getuid()) {
			_ = c.Close()
			return 0, false
		}
	}
	if lp, ok := s.Live(p.pane); !ok || lp.sock != p {
		_ = c.Close()
		return 0, false
	}
	slot, ok := p.admit(c)
	if !ok {
		_ = c.Close()
	}
	return slot, ok
}

// admit lets c in under the caps, or says no: the socket closed, four
// open, or 60 taken in the last minute. It returns c's slot.
func (p *paneSock) admit(c net.Conn) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, false
	}
	slot := -1
	for i, o := range p.open {
		if o == nil {
			slot = i
			break
		}
	}
	if slot < 0 {
		return 0, false
	}
	now := p.now()
	if oldest := p.taken[p.next]; !oldest.IsZero() && now.Sub(oldest) < time.Minute {
		return 0, false
	}
	p.taken[p.next] = now
	p.next = (p.next + 1) % paneSockPerMinute
	p.open[slot] = c
	return slot, true
}

func (p *paneSock) release(slot int) {
	p.mu.Lock()
	p.open[slot] = nil
	p.resident[slot] = nil
	p.mu.Unlock()
}

// setResident keeps r in slot beside its pane side. False means the socket
// closed meanwhile: the caller drops r and ends the forward.
func (p *paneSock) setResident(slot int, r net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.resident[slot] = r
	return true
}

// openCount is how many connections are being forwarded now.
func (p *paneSock) openCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, o := range p.open {
		if o != nil {
			n++
		}
	}
	return n
}

// close ends the socket: no new connection, the open ones closed, and the
// folder removed. A second close does nothing.
func (p *paneSock) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	open, resident := p.open, p.resident
	p.mu.Unlock()
	if p.ln != nil {
		_ = p.ln.Close()
	}
	for _, c := range append(open[:], resident[:]...) {
		if c != nil {
			_ = c.Close()
		}
	}
	// A later run of the same pane id has the same folder: leave its.
	if now, err := os.Lstat(p.sockPath()); err == nil && p.made != nil && !os.SameFile(now, p.made) {
		return
	}
	_ = os.RemoveAll(p.dir)
}

// paneHeader is the one line the resident service reads first. The field
// order is the interface's.
type paneHeader struct {
	V         int    `json:"v"`
	Pane      string `json:"pane"`
	Plan      string `json:"plan"`
	Workspace string `json:"workspace"`
}

// forwardPaneConn carries one admitted connection: the header line to
// the resident service, then the bytes both ways. An EOF one way
// half-closes the other side, so a client that sends its request and
// shuts its write side still gets the answer. Both sides close when both
// ways are done, or at the first error.
func (s *Server) forwardPaneConn(p *paneSock, c net.Conn, slot int) {
	defer p.release(slot)
	defer c.Close()
	sock := s.residentSock()
	if sock == "" {
		return
	}
	r, err := net.DialTimeout("unix", sock, residentDialWait)
	if err != nil {
		return
	}
	defer r.Close()
	if !p.setResident(slot, r) {
		return
	}
	var head bytes.Buffer
	enc := json.NewEncoder(&head)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(paneHeader{V: 1, Pane: p.pane, Plan: p.planPath(), Workspace: p.workspace}); err != nil {
		return
	}
	if _, err := r.Write(head.Bytes()); err != nil {
		return
	}
	done := make(chan bool, 2)
	go func() { done <- copyFixed(r, c) }()
	go func() { done <- copyFixed(c, r) }()
	for range 2 {
		if !<-done {
			// An error, not an EOF: both sides go now.
			_ = c.Close()
			_ = r.Close()
		}
	}
}

// copyFixed copies src to dst through one fixed buffer. At src's EOF it
// half-closes dst and says true; on any error it says false. It never
// uses ReadFrom or WriteTo, which may grow buffers of their own.
func copyFixed(dst, src net.Conn) bool {
	var buf [paneSockBuf]byte
	for {
		n, err := src.Read(buf[:])
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return false
			}
		}
		if errors.Is(err, io.EOF) {
			if hc, ok := dst.(interface{ CloseWrite() error }); ok {
				return hc.CloseWrite() == nil
			}
			return false
		}
		if err != nil {
			return false
		}
	}
}

// sweepPaneSocks removes every leftover pane folder in this server's own
// folder, and nothing outside it. The server calls it at start, under the
// start lock, before it binds its socket path: no pane outlives the
// server, so any folder keyed by that path is stale.
func (s *Server) sweepPaneSocks() {
	root := s.paneSockRoot()
	if root == "" {
		return
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("cannot read the pane socket folder %s: %v", root, err)
		}
		return
	}
	for _, e := range ents {
		_ = os.RemoveAll(filepath.Join(root, e.Name()))
	}
}

// insertBeforeDashDash puts extra in front of the wrap's closing "--".
func insertBeforeDashDash(wrap []string, extra ...string) []string {
	if n := len(wrap); n > 0 && wrap[n-1] == "--" {
		out := append(append([]string(nil), wrap[:n-1]...), extra...)
		return append(out, "--")
	}
	return append(append([]string(nil), wrap...), extra...)
}
