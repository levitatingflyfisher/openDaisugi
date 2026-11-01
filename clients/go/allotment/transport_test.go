package allotment

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeArbiter is a coppice socket: it logs each request line and answers
// from a function. No test here dials a real server.
type fakeArbiter struct {
	path string
	ln   net.Listener
	mu   sync.Mutex
	got  []map[string]any
}

func newFakeArbiter(t *testing.T, answer func(map[string]any) string) *fakeArbiter {
	t.Helper()
	dir, err := os.MkdirTemp("", "al")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeArbiter{path: filepath.Join(dir, "s.sock")}
	if f.ln, err = net.Listen("unix", f.path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.ln.Close() })
	go func() {
		for {
			c, err := f.ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadBytes('\n')
					if err != nil {
						return
					}
					var m map[string]any
					json.Unmarshal(line, &m)
					f.mu.Lock()
					f.got = append(f.got, m)
					f.mu.Unlock()
					io.WriteString(c, answer(m)+"\n")
				}
			}()
		}
	}()
	return f
}

func (f *fakeArbiter) requests() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.got...)
}

func okLine(m map[string]any, result string) string {
	id, _ := json.Marshal(m["id"])
	return `{"id":` + string(id) + `,"ok":true,"result":` + result + `}`
}

func transportFor(c Config, env Env) Transport { return newTransport(c, env) }

func TestModeOffIsNoArbiter(t *testing.T) {
	f := newFakeArbiter(t, func(m map[string]any) string { return okLine(m, `{}`) })
	c := DefaultConfig()
	c.Mode = ModeOff
	err := transportFor(c, Env{SocketPath: f.path}).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{})
	if !errors.Is(err, ErrNoArbiter) {
		t.Fatalf("err = %v", err)
	}
}

func TestAutoWithNoSocketIsNoArbiterAndOnIsAnOutage(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone.sock")
	c := DefaultConfig()
	err := transportFor(c, Env{SocketPath: missing}).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{})
	if !errors.Is(err, ErrNoArbiter) {
		t.Fatalf("auto: err = %v", err)
	}
	c.Mode = ModeOn
	err = transportFor(c, Env{SocketPath: missing}).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{})
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("on: err = %v", err)
	}
}

func TestASocketFileThatDoesNotAnswerIsUnreachable(t *testing.T) {
	f := newFakeArbiter(t, func(m map[string]any) string { return okLine(m, `{}`) })
	f.ln.(*net.UnixListener).SetUnlinkOnClose(false)
	f.ln.Close() // the file stays and nothing listens
	err := transportFor(DefaultConfig(), Env{SocketPath: f.path}).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{})
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
}

func TestParamsSitBesideIdAndCmdAndTheResultIsRead(t *testing.T) {
	f := newFakeArbiter(t, func(m map[string]any) string {
		return okLine(m, `{"granted":true,"future_field":1,"now":"2026-11-08T12:00:00Z"}`)
	})
	var reply ClaimReply
	err := transportFor(DefaultConfig(), Env{SocketPath: f.path}).Call(context.Background(), "allotment.claim",
		ClaimRequest{Holder: "h", Band: "lead"}, &reply)
	if err != nil || !reply.Granted {
		t.Fatalf("reply %+v, err %v", reply, err)
	}
	got := f.requests()
	last := got[len(got)-1]
	if last["cmd"] != "allotment.claim" || last["holder"] != "h" || last["band"] != "lead" || last["id"] == nil {
		t.Fatalf("request = %v", last)
	}
}

func TestTheHelloNamesThePaneOrTheProcess(t *testing.T) {
	answer := func(m map[string]any) string { return okLine(m, `{}`) }
	for _, c := range []struct {
		env  Env
		want map[string]any
	}{
		{Env{Pane: "w1:p7", Name: "pando"}, map[string]any{"cmd": "hello", "role": "pane", "pane": "w1:p7"}},
		{Env{Name: "pando"}, map[string]any{"cmd": "hello", "name": "pando"}},
	} {
		f := newFakeArbiter(t, answer)
		c.env.SocketPath = f.path
		if err := transportFor(DefaultConfig(), c.env).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{}); err != nil {
			t.Fatal(err)
		}
		first := f.requests()[0]
		for k, v := range c.want {
			if first[k] != v {
				t.Errorf("hello = %v, want %s = %v", first, k, v)
			}
		}
	}
	// No name, or one coppice would refuse, sends no hello at all.
	for _, name := range []string{"", "two words", strings.Repeat("x", 33)} {
		f := newFakeArbiter(t, answer)
		transportFor(DefaultConfig(), Env{SocketPath: f.path, Name: name}).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{})
		if got := f.requests(); len(got) != 1 || got[0]["cmd"] != "allotment.status" {
			t.Errorf("name %q: requests = %v", name, got)
		}
	}
}

func TestARefusalKeepsItsCodeAndMessage(t *testing.T) {
	f := newFakeArbiter(t, func(m map[string]any) string {
		id, _ := json.Marshal(m["id"])
		return `{"id":` + string(id) + `,"ok":false,"error":{"code":"bad_request","message":"no such card"}}`
	})
	err := transportFor(DefaultConfig(), Env{SocketPath: f.path}).Call(context.Background(), "allotment.claim", ClaimRequest{}, &ClaimReply{})
	var ce *CallError
	if !errors.As(err, &ce) || ce.Code != "bad_request" || ce.Message != "no such card" {
		t.Fatalf("err = %#v", err)
	}
	if errors.Is(err, ErrUnreachable) {
		t.Fatal("a refusal reads as an outage")
	}
}

func TestCallHonoursTheContext(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	f := newFakeArbiter(t, func(m map[string]any) string { <-block; return "" })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := transportFor(DefaultConfig(), Env{SocketPath: f.path}).Call(ctx, "allotment.status", struct{}{}, &StatusReply{})
	if !errors.Is(err, ErrUnreachable) || time.Since(start) > 3*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

func TestTheArbiterURLIsCalledWithTheToken(t *testing.T) {
	var gotAuth, gotPath, gotMethod, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotAuth, gotPath, gotMethod, gotBody = r.Header.Get("Authorization"), r.URL.Path, r.Method, string(b)
		io.WriteString(w, `{"granted":true}`)
	}))
	defer srv.Close()
	c := DefaultConfig()
	c.Arbiter, c.ArbiterTokenEnv = srv.URL+"/", "BOX"
	env := Env{Getenv: func(k string) string {
		if k == "BOX" {
			return "tok-1"
		}
		return ""
	}}
	var reply ClaimReply
	if err := transportFor(c, env).Call(context.Background(), "allotment.claim", ClaimRequest{Holder: "h"}, &reply); err != nil || !reply.Granted {
		t.Fatalf("reply %+v, err %v", reply, err)
	}
	if gotAuth != "Bearer tok-1" || gotPath != "/api/allotment/claim" || gotMethod != "POST" || gotBody != `{"holder":"h"}` {
		t.Fatalf("auth %q, path %q, method %q, body %q", gotAuth, gotPath, gotMethod, gotBody)
	}
	if err := transportFor(c, env).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{}); err != nil {
		t.Fatal(err)
	}
	if gotMethod != "GET" || gotPath != "/api/allotment/status" {
		t.Fatalf("status: %s %s", gotMethod, gotPath)
	}
}

func TestAnHTTPFailureIsUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	c := DefaultConfig()
	c.Arbiter = srv.URL
	if err := transportFor(c, Env{}).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{}); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("401: err = %v", err)
	}
	srv.Close()
	if err := transportFor(c, Env{}).Call(context.Background(), "allotment.status", struct{}{}, &StatusReply{}); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("closed: err = %v", err)
	}
}
