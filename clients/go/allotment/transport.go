package allotment

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// A caller must tell "there is no ledger here" from "the ledger did not
// answer". With no ledger every hook does nothing. With a silent ledger
// the two upper bands go on and the two lower ones stop.
var (
	ErrNoArbiter   = errors.New("no allotment arbiter on this machine")
	ErrUnreachable = errors.New("the allotment arbiter did not answer")
)

// CallError is a request the arbiter answered with a protocol error.
type CallError struct{ Code, Message string }

func (e *CallError) Error() string { return e.Code + ": " + e.Message }

// Transport carries one verb to an arbiter and reads its result.
type Transport interface {
	Call(ctx context.Context, verb string, req, reply any) error
}

// Env is what the client reads from outside.
type Env struct {
	// SocketPath is this machine's coppice socket.
	SocketPath string
	// Pane is COPPICE_PANE, or empty.
	Pane string
	// Name names the account of a process outside every pane: the owner
	// is then local:<name>.
	Name   string
	Getenv func(string) string
	// Log gets one line per outage.
	Log func(string)
}

// callLimit bounds one call to an arbiter.
const callLimit = 5 * time.Second

func newTransport(c Config, env Env) Transport {
	switch {
	case c.Mode == ModeOff:
		return noArbiter{}
	case c.Arbiter != "":
		token := ""
		if c.ArbiterTokenEnv != "" && env.Getenv != nil {
			token = env.Getenv(c.ArbiterTokenEnv)
		}
		return httpTransport{base: strings.TrimRight(c.Arbiter, "/"), token: token}
	}
	return socketTransport{path: env.SocketPath, mode: c.Mode, pane: env.Pane, name: env.Name}
}

type noArbiter struct{}

func (noArbiter) Call(context.Context, string, any, any) error { return ErrNoArbiter }

func unreachable(err error) error { return fmt.Errorf("%w: %v", ErrUnreachable, err) }

// socketTransport speaks the coppice protocol, one connection per call.
type socketTransport struct {
	path, mode, pane, name string
}

// nameRule is coppice's rule for a name in a hello.
var nameRule = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

var callSeq atomic.Uint64

func (t socketTransport) Call(ctx context.Context, verb string, req, reply any) error {
	if t.path == "" {
		if t.mode == ModeOn {
			return unreachable(errors.New("no socket path"))
		}
		return ErrNoArbiter
	}
	if _, err := os.Stat(t.path); err != nil {
		if t.mode == ModeOn {
			return unreachable(err)
		}
		return ErrNoArbiter
	}
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", t.path)
	if err != nil {
		return unreachable(err)
	}
	defer conn.Close()
	// A context that ends closes the connection, which ends a read.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	r := bufio.NewReader(conn)
	switch {
	case t.pane != "":
		err = socketCall(conn, r, "hello", map[string]any{"role": "pane", "pane": t.pane}, nil)
	case nameRule.MatchString(t.name):
		err = socketCall(conn, r, "hello", map[string]any{"name": t.name}, nil)
	}
	if err != nil {
		return err
	}
	params, err := asParams(req)
	if err != nil {
		return err
	}
	return socketCall(conn, r, verb, params, reply)
}

func asParams(req any) (map[string]any, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	params := map[string]any{}
	if err := json.Unmarshal(b, &params); err != nil {
		return nil, err
	}
	return params, nil
}

func socketCall(w io.Writer, r *bufio.Reader, verb string, params map[string]any, reply any) error {
	id := "al-" + strconv.FormatUint(callSeq.Add(1), 10)
	params["id"], params["cmd"] = id, verb
	line, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return unreachable(err)
	}
	for {
		raw, err := r.ReadBytes('\n')
		if err != nil {
			return unreachable(err)
		}
		var msg struct {
			ID     string          `json:"id"`
			OK     bool            `json:"ok"`
			Result json.RawMessage `json:"result"`
			Error  *CallError      `json:"error"`
		}
		if json.Unmarshal(raw, &msg) != nil {
			return unreachable(errors.New("a reply that is not JSON"))
		}
		if msg.ID != id {
			continue // an event, or another reply
		}
		if !msg.OK {
			if msg.Error == nil {
				return &CallError{Code: "internal", Message: "the server refused and said nothing"}
			}
			return msg.Error
		}
		if reply == nil {
			return nil
		}
		if err := json.Unmarshal(msg.Result, reply); err != nil {
			return unreachable(fmt.Errorf("a result this client cannot read: %v", err))
		}
		return nil
	}
}

// httpTransport reaches an arbiter on another machine.
type httpTransport struct{ base, token string }

// arbiterClient uses no proxy: an arbiter is on this tailnet.
var arbiterClient = &http.Client{Transport: &http.Transport{Proxy: nil}}

func (t httpTransport) Call(ctx context.Context, verb string, req, reply any) error {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	name := strings.TrimPrefix(verb, "allotment.")
	method, body := http.MethodGet, io.Reader(nil)
	if name == "claim" || name == "renew" || name == "release" {
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		method, body = http.MethodPost, bytes.NewReader(b)
	}
	hreq, err := http.NewRequestWithContext(ctx, method, t.base+"/api/allotment/"+name, body)
	if err != nil {
		return unreachable(err)
	}
	if t.token != "" {
		hreq.Header.Set("Authorization", "Bearer "+t.token)
	}
	resp, err := arbiterClient.Do(hreq)
	if err != nil {
		return unreachable(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return unreachable(err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Code == "bad_request" {
			return &CallError{Code: e.Code, Message: e.Error}
		}
		return unreachable(fmt.Errorf("the arbiter answered %d", resp.StatusCode))
	}
	if err := json.Unmarshal(raw, reply); err != nil {
		return unreachable(fmt.Errorf("a result this client cannot read: %v", err))
	}
	return nil
}
