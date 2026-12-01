package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"daisugi-verify/pando"

	"github.com/opendaisugi/coppice/internal/steward"
)

// The pane steward's seven tools are served on a standing socket
// (steward_standing.go). The harness starts an MCP server (coppice steward
// tools --sock S) that relays each call to S, and nothing else. The
// listener lives in the steward's log dir (0700), takes only the seven
// verbs, and checks SO_PEERCRED: the peer must descend from the pane
// steward's process, so a worker of the same user cannot call them. The
// public socket and its role rule are not involved.

// toolSocket is the pane steward's tool socket.
type toolSocket struct {
	s    *Server
	fc   *stewardTable
	ln   *net.UnixListener
	path string
	// rootFn names the root pid at each call: the pane steward, which can
	// change.
	rootFn func() int
	wg     sync.WaitGroup
}

// listenTools listens at path, 0600, and serves the seven verbs. A stale
// socket file of an earlier run is removed; anything else at that name is
// an error.
func (s *Server) listenTools(fc *stewardTable, path string, rootFn func() int) (*toolSocket, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is not a socket. Move it away", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	addr, err := net.ResolveUnixAddr("unix", path)
	if err != nil {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", addr)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	ts := &toolSocket{s: s, fc: fc, ln: ln, path: path, rootFn: rootFn}
	ts.wg.Add(1)
	go ts.serve()
	return ts, nil
}

// Path is the socket the tool relay dials.
func (ts *toolSocket) Path() string { return ts.path }

// Close stops serving and removes the socket. A call in flight finishes.
func (ts *toolSocket) Close() {
	_ = ts.ln.Close()
	ts.wg.Wait()
	_ = os.Remove(ts.path)
}

func (ts *toolSocket) serve() {
	defer ts.wg.Done()
	for {
		conn, err := ts.ln.AcceptUnix()
		if err != nil {
			return
		}
		ts.wg.Add(1)
		go func() {
			defer ts.wg.Done()
			defer conn.Close()
			ts.handle(conn)
		}()
	}
}

// descends reports whether pid is root or lies below it in the process
// tree.
func (s *Server) descends(pid, root int) bool {
	for i := 0; i < 64 && pid > 1; i++ {
		if pid == root {
			return true
		}
		ppid, _, err := s.procStat(pid)
		if err != nil {
			return false
		}
		pid = ppid
	}
	return pid == root && root > 1
}

func (ts *toolSocket) allowed(conn *net.UnixConn) bool {
	if !peerPIDSupported {
		return false
	}
	// The root is the pane steward, which is running or is not.
	root := ts.rootFn()
	if root <= 1 {
		return false
	}
	uid, err := ts.s.peerUID(conn)
	if err != nil || uid != uint32(os.Getuid()) {
		return false
	}
	pid, err := ts.s.peerPID(conn)
	return err == nil && ts.s.descends(pid, root)
}

// writeToolResponse writes one reply. The error says whether the model's side
// got it: a message added to a reply that was not written was not delivered.
func writeToolResponse(conn net.Conn, r steward.ToolResponse) error {
	b, _ := json.Marshal(r)
	_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	_, err := conn.Write(append(b, '\n'))
	return err
}

func (ts *toolSocket) handle(conn *net.UnixConn) {
	if !ts.allowed(conn) {
		writeToolResponse(conn, steward.ToolResponse{Error: "refused: this socket serves the tools of the pane steward, to that steward's own process only."})
		// The client has sent or is sending its request line. A close with
		// that line unread resets the connection, and the client can lose the
		// refusal or fail its write. Reading the line first lets the refusal
		// arrive every time.
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _ = bufio.NewReaderSize(io.LimitReader(conn, steward.MaxToolLine+1), 64*1024).ReadBytes('\n')
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	line, err := bufio.NewReaderSize(conn, 64*1024).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req steward.ToolRequest
	if err := json.Unmarshal(bytes.TrimSpace(line), &req); err != nil {
		writeToolResponse(conn, steward.ToolResponse{Error: "the request is not JSON"})
		return
	}
	text, callErr := ts.call(req)
	if callErr != nil {
		writeToolResponse(conn, steward.ToolResponse{Error: callErr.Error()})
		return
	}
	writeToolResponse(conn, steward.ToolResponse{OK: true, Result: text})
}

// intArg reads a whole-number argument.
func intArg(args map[string]any, name string) (int64, error) {
	v, ok := args[name]
	if !ok {
		return 0, fmt.Errorf("%s is missing", name)
	}
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
		return 0, fmt.Errorf("%s must be a whole number", name)
	}
	return int64(f), nil
}

func strArg(args map[string]any, name string, need bool) (string, error) {
	v, ok := args[name]
	if !ok || v == nil {
		if need {
			return "", fmt.Errorf("%s is missing", name)
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be text", name)
	}
	return s, nil
}

// call runs one of the seven verbs. Any other tool is refused. The pane
// steward keeps its own memory, so zoom, date, recall and view answer one
// plain line.
func (ts *toolSocket) call(req steward.ToolRequest) (string, error) {
	switch req.Tool {
	case "zoom", "date", "recall", "view":
		return ts.s.storeTool(req.Tool, req.Args)
	case "spawn":
		project, err := strArg(req.Args, "project", true)
		if err != nil {
			return "", err
		}
		brief, err := strArg(req.Args, "brief", true)
		if err != nil {
			return "", err
		}
		profile, err := strArg(req.Args, "profile", false)
		if err != nil {
			return "", err
		}
		model, err := strArg(req.Args, "model", false)
		if err != nil {
			return "", err
		}
		if v, ok := req.Args["background"]; ok {
			b, isBool := v.(bool)
			if !isBool {
				return "", errors.New("background must be true or false")
			}
			if b {
				return "", errors.New("a background job ran on a worker pool, and the pools were cut with the steward's chat mode. Spawn it without background")
			}
		}
		var br branchSpec
		if _, ok := req.Args["attempts"]; ok {
			n, err := intArg(req.Args, "attempts")
			if err != nil {
				return "", err
			}
			br.Attempts = int(max(min(n, 1<<20), -1<<20))
		}
		if br.Why, err = strArg(req.Args, "why", false); err != nil {
			return "", err
		}
		if br.Attempts == 0 && br.Why != "" {
			return "", errors.New("why goes with attempts")
		}
		var ps pandoSpawn
		if ps.Branch, err = strArg(req.Args, "branch", false); err != nil {
			return "", err
		}
		if ps.Harness, err = strArg(req.Args, "harness", false); err != nil {
			return "", err
		}
		if v, ok := req.Args["long_running"]; ok {
			b, isBool := v.(bool)
			if !isBool {
				return "", errors.New("long_running must be true or false")
			}
			ps.Long = b
		}
		return ts.s.toolSpawnFull(ts.fc, project, brief, profile, model, br, ps)
	case "reply":
		label, err := strArg(req.Args, "label", true)
		if err != nil {
			return "", err
		}
		text, err := strArg(req.Args, "text", true)
		if err != nil {
			return "", err
		}
		return ts.s.toolReply(ts.fc, label, text)
	case "status":
		ts.s.loadWorkers(ts.fc)
		return ts.s.toolStatusWithCards(ts.s.workDir(ts.fc)), nil
	}
	names := append([]string{}, steward.ToolNames...)
	sort.Strings(names)
	return "", fmt.Errorf("no tool named %q. The tools are %s", req.Tool, strings.Join(names, ", "))
}

// standingNoStore is what the memory tools answer before the steward's
// store has a message.
const standingNoStore = "The steward's store holds no messages yet, so there is nothing here to open."

// storeTool answers zoom, date, recall and view over the steward's store,
// read-only, the way the pando MCP server does: no lock is taken, and the
// pane steward's hook keeps logging. The steward is above every branch,
// so recall searches them all and each hit names its branch.
func (s *Server) storeTool(tool string, args map[string]any) (string, error) {
	dir := s.stewardStoreDir()
	if c, err := pando.OpenReadOnly(dir); err != nil || c.Count() == 0 {
		return standingNoStore, nil
	}
	if args == nil {
		args = map[string]any{}
	}
	sc := pando.Scope{Store: dir, Dir: dir}
	switch tool {
	case "zoom":
		return pando.ToolZoomScope(sc, args)
	case "date":
		return pando.ToolDateScope(sc, args)
	case "recall":
		return pando.ToolRecallScope(sc, args)
	}
	return pando.ToolViewScope(sc, args)
}
