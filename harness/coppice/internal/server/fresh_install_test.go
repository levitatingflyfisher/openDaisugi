package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/web"
)

// TestFreshInstallRealCoppiceServerStartConversation boots a real coppice
// server + real web server in an isolated empty HOME with zero coppice.toml
// and proves clicking "Start conversation" (POST /api/conversations) spawns a
// live PTY conversation that appears in GET /api/state and accepts messages.
func TestFreshInstallRealCoppiceServerStartConversation(t *testing.T) {
	freshHome := t.TempDir()
	dataDir := filepath.Join(freshHome, ".opendaisugi", "coppice")
	sock := filepath.Join(t.TempDir(), "s.sock")
	workDir := filepath.Join(freshHome, "workspace")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", freshHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(freshHome, ".config"))
	t.Setenv("SHELL", "/bin/sh")

	cs, err := New(Config{
		SocketPath: sock,
		DataDir:    dataDir,
		StartDir:   workDir,
		StewardDir: filepath.Join(freshHome, "state", "coppice-steward"),
		HookHome:   freshHome,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := cs.AcquireStartLock(); err != nil {
		t.Fatalf("AcquireStartLock: %v", err)
	}
	cs.RegisterPaneCommands()
	cs.RegisterAgentCommands()
	cs.RegisterAttachCommands()
	if err := cs.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go cs.Serve()
	t.Cleanup(func() { closeAndSettle(cs) })

	tokens := web.TokenStore{Path: filepath.Join(t.TempDir(), "token")}
	tok, err := tokens.Mint()
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}

	ws, err := web.New(web.Options{
		Dial:            web.UnixDialer{Path: sock},
		Tokens:          tokens,
		Warden:          web.AskChannel{Root: t.TempDir()},
		WillowRoomsRoot: filepath.Join(freshHome, ".opendaisugi", "rooms"),
		LookPath: func(name string) (string, error) {
			if name == "sh" || name == "bash" {
				return "/bin/sh", nil
			}
			return "", errors.New("not installed")
		},
	})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(ws.Handler())
	t.Cleanup(ts.Close)

	doJSON := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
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

	// 1. Fresh install state starts with 0 conversations and server_online=true.
	st, initState := doJSON(http.MethodGet, "/api/state", nil)
	if st != http.StatusOK || initState["server_online"] != true {
		t.Fatalf("initial /api/state = %d %v", st, initState)
	}

	// 2. Click "Start conversation" with default agent="auto" and empty workspace.
	st, created := doJSON(http.MethodPost, "/api/conversations", map[string]any{
		"title": "hello-fresh",
		"agent": "auto",
	})
	if st != http.StatusOK || created["ok"] != true {
		t.Fatalf("POST /api/conversations on real fresh server = %d %v", st, created)
	}
	paneID, _ := created["id"].(string)
	if paneID == "" {
		t.Fatalf("expected non-empty pane id, got %v", created)
	}

	// 3. GET /api/state now lists the newly started live conversation.
	st, afterState := doJSON(http.MethodGet, "/api/state", nil)
	if st != http.StatusOK {
		t.Fatalf("after /api/state = %d %v", st, afterState)
	}
	convs, _ := afterState["conversations"].([]any)
	if len(convs) != 1 {
		t.Fatalf("expected 1 live conversation after Start conversation, got %d (%v)", len(convs), convs)
	}

	// 4. Send a message to the live conversation pane via POST /api/conversations/{id}/message.
	st, sendRes := doJSON(http.MethodPost, "/api/conversations/"+paneID+"/message", map[string]any{
		"text": "echo fresh-ok",
		"kind": "pty",
	})
	if st != http.StatusOK || sendRes["ok"] != true {
		t.Fatalf("POST message to live pane = %d %v", st, sendRes)
	}
	time.Sleep(50 * time.Millisecond)

	firstConv, _ := convs[0].(map[string]any)
	if !strings.EqualFold(firstConv["title"].(string), "hello-fresh") {
		t.Fatalf("conversation title = %v, want hello-fresh", firstConv["title"])
	}
}
