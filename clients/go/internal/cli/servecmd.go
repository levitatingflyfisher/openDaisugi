package cli

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"daisugi-verify/internal/fenceruns"
	"daisugi-verify/internal/statefile"
	"daisugi-verify/internal/warden"
	"daisugi-verify/internal/wardenroot"
)

// maxResidentChildren bounds the calls decided at once. Each is a child
// process of this binary; a call past the bound waits for a free one.
const maxResidentChildren = 32

// wardenServe is `daisugi warden serve`: the resident warden (warden_server.py).
// One JSON request line per connection on <root>/warden.sock, one reply
// line, then the connection is closed. Each warden call is decided in a
// child process of this binary, so no crash of one call ends the server
// or reads as an allow.
// capturesServeOpt fixes the captures root when the server starts: a
// request never names one (FN-R-21).
var capturesServeOpt = opt{names: []string{"--captures-root"}, value: true, metavar: "PATH",
	help: "Mirror allowed calls into this captures root. Fixed at start: a request never names one."}

func (e *Env) wardenServe(args []string) error {
	opts := []opt{rootOpt, capturesServeOpt}
	p, err := parseArgs(args, opts, 0)
	if err != nil {
		return e.usage("warden serve", err)
	}
	if p.help {
		return e.cmdHelp("warden serve", "", "Run the resident warden in the foreground (Ctrl-C to stop).", opts)
	}
	root := e.root(p)
	srv := serveRoots{root: root}
	if p.has("--captures-root") {
		srv.captures = wardenroot.PathStr(p.str("--captures-root", ""))
	}
	sock := wardenroot.Join(root, "warden.sock")
	// A live warden keeps its socket; a second server never takes it over.
	if probeWarden(sock) == wardenLive {
		e.errf("warden: a resident warden already answers on %s; stop it first\n", sock)
		return exit(1)
	}
	e.errf("warden: serving on %s (Ctrl-C to stop)\n", sock)
	// The hook trusts only the process this record names. It is
	// written before the socket listens, so no client finds the socket
	// live and the record missing.
	if err := mkdirPy(root); err != nil {
		e.errf("daisugi warden serve: %s\n", err)
		return exit(1)
	}
	if err := warden.WriteResidentRecord(root); err != nil {
		e.errf("daisugi warden serve: %s\n", err)
		return exit(1)
	}
	defer warden.RemoveResidentRecord(root)
	ln, err := listenWarden(root, sock)
	if err != nil {
		e.errf("daisugi warden serve: %s\n", err)
		return exit(1)
	}
	var inode uint64
	if st, err := os.Lstat(sock); err == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			inode = sys.Ino
		}
	}
	// This process serves every session, so it is no one pane: the calls
	// it decides and the reports it sends never read these.
	childEnv := warden.PaneFreeEnviron(e.Environ)
	stopped := make(chan struct{})
	// Ctrl-C prints a newline and ends the server, as the typer command's
	// KeyboardInterrupt does; SIGTERM ends it with no newline. Either way
	// the socket goes with it: one left behind reads as a running warden to
	// the next `start`. A SIGINT this process was started with ignored
	// stays ignored, as in Python. A SIGTERM ignored at start does not:
	// the Go runtime does not keep it ignored, so no server does.
	watch := []os.Signal{syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGINT) {
		watch = append(watch, syscall.SIGINT)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, watch...)
	go func() {
		if <-sig == syscall.SIGINT {
			e.errf("\n")
		}
		close(stopped)
		ln.Close()
	}()
	defer unlinkIfOurs(sock, inode)
	slots := make(chan struct{}, maxResidentChildren)
	for {
		c, err := ln.AcceptUnix()
		if err != nil {
			select {
			case <-stopped:
				return nil
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		go e.serveConn(c, childEnv, slots, srv)
	}
}

// What probeWarden finds at the socket path.
const (
	wardenNone  = "none"
	wardenLive  = "live"
	wardenStale = "stale"
)

// probeWarden is warden_server.probe: nothing at the path, a server that
// accepts a connection (or whose queue is full), or something nobody
// listens on (the socket of a dead server, a regular file). It sends an
// empty request and reads the reply, so a Python server never writes to
// a client that already left.
func probeWarden(sock string) string {
	if !exists(sock) {
		return wardenNone
	}
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		var ne net.Error
		if errors.Is(err, syscall.EAGAIN) || (errors.As(err, &ne) && ne.Timeout()) {
			return wardenLive
		}
		return wardenStale
	}
	defer c.Close()
	if uc, ok := c.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	_, _ = io.Copy(io.Discard, c)
	return wardenLive
}

// unlinkIfOurs removes the socket this server bound, and never one
// another server bound at the same path since.
func unlinkIfOurs(sock string, inode uint64) {
	st, err := os.Lstat(sock)
	if err != nil || inode == 0 {
		return
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && sys.Ino == inode {
		_ = syscall.Unlink(sock)
	}
}

// listenWarden is serve()'s start: the root made (0700), a stale socket
// removed, a new one bound (0600).
func listenWarden(root, sock string) (*net.UnixListener, error) {
	if err := mkdirPy(root); err != nil {
		return nil, err
	}
	// mkdir's mode is a no-op on a directory that already exists.
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, err
	}
	// sock.exists() follows a symlink; whatever is there is unlinked.
	if _, err := os.Stat(sock); err == nil {
		if err := syscall.Unlink(sock); err != nil {
			return nil, &os.PathError{Op: "unlink", Path: sock, Err: err}
		}
	}
	// The root is 0700 from here on, so nobody else can reach the socket
	// before the chmod below. The umask is not changed: it is shared by
	// every thread of the process, and a directory another goroutine makes
	// meanwhile would lose its search bit.
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// The server removes the socket itself, and only while it is still
	// the one it bound (unlinkIfOurs).
	ln.SetUnlinkOnClose(false)
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// mkdirPy is Path.mkdir(parents=True, exist_ok=True, mode=0o700): the
// parents with the default mode, the directory itself 0700, and an error
// when the path is there but is no directory.
func mkdirPy(d string) error {
	err := os.Mkdir(d, 0o700)
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		parent := filepath.Dir(d)
		if perr := os.MkdirAll(parent, 0o777); perr != nil {
			return perr
		}
		err = os.Mkdir(d, 0o700)
		if err == nil {
			return nil
		}
	}
	if st, serr := os.Stat(d); serr == nil && st.IsDir() {
		return nil
	}
	return err
}

// serveRoots are the paths a server fixes when it starts.
type serveRoots struct{ root, captures string }

// serveConn answers one connection: _Handler.handle.
func (e *Env) serveConn(c *net.UnixConn, childEnv []string, slots chan struct{}, srv serveRoots) {
	defer c.Close()
	// A failure here ends this connection with no reply, which every
	// client reads as a deny; it never ends the server.
	defer func() { _ = recover() }()
	peer := warden.PeerPid(c)
	line := readRequestLine(c)
	if body := warden.HerdrReportRequest(line); body != nil {
		// A fenced hook's herdr report: only to the pane its fence run
		// started in.
		out, errText, code := warden.ResidentHerdrReport(body, fenceruns.BoundHerdrPane(srv.root, peer), childEnv)
		_, _ = c.Write(warden.ReplyLine(out, errText, code))
		return
	}
	q, ok := warden.ParseRequest(line)
	if !ok {
		_, _ = c.Write(warden.BadRequest)
		return
	}
	q.Caller.PeerPid = peer
	// A fenced caller's herdr pane is the one its fence run recorded,
	// never the one its request claims.
	q.Caller.HerdrPane = fenceruns.CallerHerdrPane(srv.root, peer, q.Caller.HerdrPane)
	report := q.IsHookReport()
	words := q.Argv
	if report {
		words = q.Argv[2:]
	}
	var reply []byte
	if fenceruns.NamesAPath(words) {
		// The server takes no path from a request (FN-R-21): its root and
		// captures root were fixed when it started.
		if report {
			reply = warden.ReplyLine("", "daisugi hook report: "+fenceruns.PathRefusal, 1)
		} else {
			res := warden.DenyResult(warden.FormatFromArgv(words), fenceruns.PathRefusal)
			reply = warden.ReplyLine(res.OutStdout, res.OutStderr, res.Exit)
		}
	} else if report {
		out, errText, code := warden.HookReport(append([]string{"--root", srv.root}, words...), q.Stdin, q.Caller, childEnv)
		reply = warden.ReplyLine(out, errText, code)
	} else {
		fixed := []string{"--root", srv.root}
		if srv.captures != "" {
			fixed = append(fixed, "--captures-root", srv.captures)
		}
		q.Argv = append(fixed, words...)
		q.Caller.Workspace = fenceruns.BoundWorkspace(srv.root, peer)
		slots <- struct{}{}
		var res warden.Result
		if e.WardenExe != "" {
			res = warden.RunResidentGuarded(e.WardenExe, []string{"warden", "check"}, q, childEnv)
		} else {
			res = warden.RunResident(q, childEnv)
		}
		<-slots
		statefile.GiveNotes([]byte(res.Notes))
		if res.Help {
			// argparse's --help is SystemExit(0) in the oracle's handler:
			// the connection ends with no reply.
			return
		}
		reply = warden.ReplyLine(res.OutStdout, res.OutStderr, res.Exit)
	}
	_, _ = c.Write(reply)
}

// readRequestLine is rfile.readline(_MAX_REQUEST): up to and with the
// first newline, or MaxRequestBytes, or what came before the client
// stopped sending.
func readRequestLine(c *net.UnixConn) []byte {
	var buf []byte
	chunk := make([]byte, 65536)
	for len(buf) < warden.MaxRequestBytes {
		want := min(len(chunk), warden.MaxRequestBytes-len(buf))
		n, err := c.Read(chunk[:want])
		if n > 0 {
			if i := bytes.IndexByte(chunk[:n], '\n'); i >= 0 {
				return append(buf, chunk[:i+1]...)
			}
			buf = append(buf, chunk[:n]...)
		}
		if err != nil {
			return buf
		}
	}
	return buf
}
