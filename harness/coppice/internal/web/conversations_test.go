package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"testing"
)

type errDialer struct{ err error }

func (d errDialer) Dial(context.Context) (io.ReadWriteCloser, error) { return nil, d.err }

func TestConversationsFreshInstallAutoShellAndErrors(t *testing.T) {
	// Simulate a completely clean fresh install: empty HOME and XDG_CONFIG_HOME
	// (no coppice.toml, no recent dirs, no installed agent CLIs on PATH).
	freshHome := t.TempDir()
	t.Setenv("HOME", freshHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(freshHome, ".config"))
	t.Setenv("SHELL", "/bin/sh")

	var gotRequests []map[string]any
	_, d := newFakeServer(t, func(req map[string]any) []map[string]any {
		gotRequests = append(gotRequests, req)
		id := req["id"]
		switch req["cmd"] {
		case "pane.create":
			return []map[string]any{{
				"id": id,
				"ok": true,
				"result": map[string]any{
					"pane":      "w1:p1",
					"workspace": "w1",
					"tab":       "w1:t1",
					"cwd":       req["cwd"],
					"label":     req["label"],
				},
			}}
		case "pane.send_text":
			return []map[string]any{{
				"id":     id,
				"ok":     true,
				"result": map[string]any{"sent": 5},
			}}
		case "agent.prompt":
			return []map[string]any{{
				"id":     id,
				"ok":     true,
				"result": map[string]any{"ok": true},
			}}
		default:
			return echoOK(req)
		}
	})

	// No agent CLIs installed on PATH -> auto falls back cleanly to shell.
	noAgentsLookPath := func(name string) (string, error) {
		if name == "sh" || name == "bash" {
			return "/bin/sh", nil
		}
		return "", errors.New("not found")
	}

	ts, _, tok := newTestServer(t, Options{
		Dial:            d,
		Warden:          AskChannel{Root: t.TempDir()},
		WillowRoomsRoot: t.TempDir(),
		LookPath:        noAgentsLookPath,
	})

	postJSON := func(path string, body any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var doc map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		return resp.StatusCode, doc
	}

	// 1. Fresh install with blank workspace and agent="auto" succeeds via shell fallback.
	st, doc := postJSON("/api/conversations", map[string]any{
		"title": "fresh-box",
		"agent": "auto",
	})
	if st != http.StatusOK || doc["ok"] != true || doc["id"] != "w1:p1" || doc["agent"] != "shell" {
		t.Fatalf("POST /api/conversations fresh auto = %d %v", st, doc)
	}
	if len(gotRequests) == 0 || gotRequests[0]["cmd"] != "pane.create" {
		t.Fatalf("expected pane.create RPC, got %+v", gotRequests)
	}
	argv, _ := gotRequests[0]["cmd_argv"].([]any)
	if len(argv) == 0 || argv[0] != "/bin/sh" {
		t.Fatalf("expected cmd_argv=[/bin/sh] on bare fresh install, got %v", gotRequests[0]["cmd_argv"])
	}

	// 2. Sending a message uses pane.send_text (not the nonexistent pane.send).
	st, msgDoc := postJSON("/api/conversations/w1:p1/message", map[string]any{
		"text": "hello world",
		"kind": "pty",
	})
	if st != http.StatusOK || msgDoc["ok"] != true {
		t.Fatalf("POST /api/conversations/w1:p1/message = %d %v", st, msgDoc)
	}
	lastReq := gotRequests[len(gotRequests)-1]
	if lastReq["cmd"] != "pane.send_text" || lastReq["pane"] != "w1:p1" || lastReq["text"] != "hello world" {
		t.Fatalf("expected pane.send_text RPC, got %+v", lastReq)
	}

	// 3. Explicit missing agent returns 400 agent_not_found with actionable message.
	st, errDoc := postJSON("/api/conversations", map[string]any{
		"title": "missing-cli",
		"agent": "claude",
	})
	if st != http.StatusBadRequest || errDoc["code"] != "agent_not_found" {
		t.Fatalf("missing agent = %d %v, want 400 agent_not_found", st, errDoc)
	}

	// 4. Non-existent workspace returns 400 invalid_workspace.
	st, wsErr := postJSON("/api/conversations", map[string]any{
		"title":     "bad-ws",
		"agent":     "auto",
		"workspace": filepath.Join(freshHome, "does-not-exist"),
	})
	if st != http.StatusBadRequest || wsErr["code"] != "invalid_workspace" {
		t.Fatalf("bad workspace = %d %v, want 400 invalid_workspace", st, wsErr)
	}
}

func TestConversationsOfflineServerReturns503(t *testing.T) {
	freshHome := t.TempDir()
	t.Setenv("HOME", freshHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(freshHome, ".config"))
	t.Setenv("SHELL", "/bin/sh")

	ts, _, tok := newTestServer(t, Options{
		Dial:            errDialer{err: errors.New("connection refused")},
		Warden:          AskChannel{Root: t.TempDir()},
		WillowRoomsRoot: t.TempDir(),
		LookPath:        func(name string) (string, error) { return "/bin/sh", nil },
	})

	raw, _ := json.Marshal(map[string]any{"title": "offline-test", "agent": "shell"})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/conversations", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&doc)
	if resp.StatusCode != http.StatusServiceUnavailable || doc["code"] != "server_offline" {
		t.Fatalf("offline server = %d %v, want 503 server_offline", resp.StatusCode, doc)
	}
}

// A pane that reaches the API with a token must not open a new pane: a shell
// conversation has no warden, so a child could start one with less than its
// parent. Only the operator opens conversations (the 7 Dec security review, medium 4).
func TestConversationsRefuseAPane(t *testing.T) {
	old := peerOf
	peerOf = func(*http.Request) map[string]any { return map[string]any{"peer_pids": []int{4242}} }
	t.Cleanup(func() { peerOf = old })
	var cmds []any
	_, d := newFakeServer(t, func(req map[string]any) []map[string]any {
		cmds = append(cmds, req["cmd"])
		if req["cmd"] == "pane.create" || req["cmd"] == "pane.send_text" || req["cmd"] == "agent.prompt" {
			t.Errorf("a pane's request reached %v", req["cmd"])
		}
		return []map[string]any{{"id": req["id"], "ok": true, "result": map[string]any{"allow": false}}}
	})
	ts, _, tok := newTestServer(t, Options{Dial: d})
	for _, path := range []string{"/api/conversations", "/api/conversations/w1:p1/message"} {
		resp, body := post(t, ts.URL+path, tok, `{"agent":"shell","message":"hi"}`)
		if resp.StatusCode != http.StatusForbidden || !bytes.Contains([]byte(body), []byte(PaneRefusal)) {
			t.Errorf("%s: status %d: %s", path, resp.StatusCode, body)
		}
	}
}

func TestConversationsRefuseALockScreenDenyToken(t *testing.T) {
	url, _, deny, _, _ := denyFixture(t)
	for _, path := range []string{"/api/conversations", "/api/conversations/w1:p1/message"} {
		resp, body := post(t, url+path, deny, `{"agent":"shell","message":"hi"}`)
		// guard already refuses it (401); operatorOnly would refuse it too (403).
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: a deny token got %d: %s", path, resp.StatusCode, body)
		}
	}
}

// auto opens a shell when agy is the only agent on the box; the name
// still opens agy.
func TestAgyRunsOnlyWhenNamed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	s := &Server{opts: Options{LookPath: func(name string) (string, error) {
		if name == "agy" {
			return "/opt/bin/agy", nil
		}
		return "", errors.New("not found")
	}}}
	for _, agent := range []string{"auto", ""} {
		if got, err := s.resolveConversationLaunch(agent); err != nil || got.Agent != "shell" {
			t.Errorf("agent %q: %+v %v", agent, got, err)
		}
	}
	got, err := s.resolveConversationLaunch("agy")
	if err != nil || got.Agent != "agy" || len(got.CmdArgv) != 1 || got.CmdArgv[0] != "/opt/bin/agy" {
		t.Errorf("by name: %+v %v", got, err)
	}
}
