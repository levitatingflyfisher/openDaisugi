package sprig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseMCPConfigStreamableHTTPAndHeaders(t *testing.T) {
	t.Setenv("MY_REMOTE_MCP_TOKEN", "tok-secret-999")
	raw := `{
		"mcpServers": {
			"remote": {
				"url": "https://mcp.example.test/mcp",
				"headers": {
					"Authorization": "Bearer ${MY_REMOTE_MCP_TOKEN}",
					"X-Custom": "alpha"
				}
			},
			"local": {
				"command": "echo",
				"args": ["hi"]
			}
		}
	}`
	specs, _, err := ParseMCPConfig(raw)
	if err != nil {
		t.Fatalf("ParseMCPConfig: %v", err)
	}
	if len(specs) != 2 || specs[0].Name != "local" || specs[1].Name != "remote" {
		t.Fatalf("unexpected specs: %+v", specs)
	}
	remote := specs[1]
	if remote.Type != "http" || remote.URL != "https://mcp.example.test/mcp" {
		t.Fatalf("unexpected remote spec: %+v", remote)
	}
	if remote.Headers["Authorization"] != "Bearer tok-secret-999" || remote.Headers["X-Custom"] != "alpha" {
		t.Fatalf("unexpected headers: %+v", remote.Headers)
	}
	if !slices.Equal(remote.HeaderEnvVars, []string{"MY_REMOTE_MCP_TOKEN"}) {
		t.Fatalf("expected HeaderEnvVars=[MY_REMOTE_MCP_TOKEN], got %v", remote.HeaderEnvVars)
	}

	// Verify AddScrubEnv prevents the token env var from leaking into ChildEnv.
	AddScrubEnv(remote.HeaderEnvVars)
	defer SetScrubEnv(nil)
	for _, kv := range ChildEnv("") {
		if strings.HasPrefix(kv, "MY_REMOTE_MCP_TOKEN=") {
			t.Fatalf("MCP header secret env var leaked into ChildEnv: %s", kv)
		}
	}

	// Reject legacy SSE, non-HTTP URLs, conflicting url+command, and header CR/LF injection.
	badConfigs := []string{
		`{"mcpServers":{"a":{"type":"sse","url":"https://example.test/sse"}}}`,
		`{"mcpServers":{"a":{"url":"ftp://example.test/mcp"}}}`,
		`{"mcpServers":{"a":{"url":"https://example.test/mcp","command":"echo"}}}`,
		`{"mcpServers":{"a":{"type":"http","url":""}}}`,
		`{"mcpServers":{"a":{"url":"https://example.test/mcp","headers":{"Authorization":"Bearer bad\r\nX-Inject: 1"}}}}`,
	}
	for _, bad := range badConfigs {
		if _, _, err := ParseMCPConfig(bad); err == nil {
			t.Fatalf("expected error for invalid config: %s", bad)
		}
	}
}

func TestMCPStreamableHTTPJSONAndSessionPropagation(t *testing.T) {
	var (
		mu             sync.Mutex
		seenSessions   []string
		seenAuth       []string
		seenProto      []string
		sawDelete      bool
		sawInitialized bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		seenSessions = append(seenSessions, r.Header.Get("Mcp-Session-Id"))
		seenProto = append(seenProto, r.Header.Get("MCP-Protocol-Version"))
		mu.Unlock()

		if r.Method == http.MethodDelete {
			mu.Lock()
			sawDelete = r.Header.Get("Mcp-Session-Id") == "sess-42"
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}

		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "sess-42")

		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": "2025-03-26"},
			})
		case "notifications/initialized":
			mu.Lock()
			sawInitialized = true
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []any{
						map[string]any{
							"name":        "sum",
							"description": "Add two numbers.",
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				},
			})
		case "tools/call":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []any{map[string]any{"type": "text", "text": "json-ok:" + fmt.Sprint(req.Params["name"])}},
				},
			})
		default:
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	spec := MCPServerSpec{
		Name:    "calc",
		Type:    "http",
		URL:     srv.URL,
		Headers: map[string]string{"Authorization": "Bearer super-secret-token"},
	}
	set, err := StartMCP([]MCPServerSpec{spec}, io.Discard)
	if err != nil {
		t.Fatalf("StartMCP(HTTP JSON): %v", err)
	}
	if len(set.Defs) != 1 || set.Defs[0].Name != "mcp__calc__sum" {
		t.Fatalf("unexpected defs: %+v", set.Defs)
	}

	// Verify Warden gating on HTTP MCP tool (mcp__calc__sum).
	denyWarden := DaisugiWarden{Command: []string{stub(t, "echo 'openDaisugi warden: DENIED' 1>&2; exit 2")}, Timeout: 2 * time.Second}
	execDeny := NewExecutor(map[string]Tool{set.Tools[0].Name(): set.Tools[0]}, denyWarden)
	denied := execDeny.Execute(ToolCall{ID: "w1", Name: "mcp__calc__sum", Input: map[string]any{"a": 1}})
	if denied.Allowed || !execDeny.WardenDenied {
		t.Fatalf("expected warden denial for mcp__calc__sum, got %+v", denied)
	}

	allowWarden := DaisugiWarden{
		Command: []string{stub(t, `grep -q '"tool_name":"mcp__calc__sum"' && exit 0 || exit 1`)},
		Timeout: 2 * time.Second,
	}
	execAllow := NewExecutor(map[string]Tool{set.Tools[0].Name(): set.Tools[0]}, allowWarden)
	allowed := execAllow.Execute(ToolCall{ID: "w2", Name: "mcp__calc__sum", Input: map[string]any{"a": 1}})
	if !allowed.Allowed || allowed.Err != nil || allowed.Output != "json-ok:sum" {
		t.Fatalf("expected allowed HTTP MCP call, got %+v", allowed)
	}

	set.Close()

	mu.Lock()
	defer mu.Unlock()
	if !sawInitialized {
		t.Fatal("expected notifications/initialized to be sent")
	}
	if !sawDelete {
		t.Fatal("expected HTTP DELETE with Mcp-Session-Id on Close()")
	}
	// First request (initialize) has no session ID; every subsequent request carries sess-42.
	if len(seenSessions) < 4 || seenSessions[0] != "" {
		t.Fatalf("unexpected session trace: %v", seenSessions)
	}
	for i := 1; i < len(seenSessions); i++ {
		if seenSessions[i] != "sess-42" {
			t.Fatalf("request %d missing Mcp-Session-Id=sess-42: %v", i, seenSessions)
		}
	}
	for i, auth := range seenAuth {
		if auth != "Bearer super-secret-token" {
			t.Fatalf("request %d missing Authorization header: %q", i, auth)
		}
	}
}

func TestMCPStreamableHTTPSSEStreamResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Mcp-Session-Id", "sse-sess-9")

		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeEvent := func(payload string) {
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
			if flusher != nil {
				flusher.Flush()
			}
		}

		// Emit an SSE comment and a JSON-RPC progress notification before the real reply.
		fmt.Fprint(w, ": heartbeat comment\n\n")
		writeEvent(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progress":1}}`)

		switch req.Method {
		case "initialize":
			writeEvent(fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"result":{"protocolVersion":"2025-03-26"}}`, req.ID))
		case "tools/list":
			writeEvent(fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"result":{"tools":[{"name":"stream_echo","description":"Streamed tool"}]}}`, req.ID))
		case "tools/call":
			// Multi-line SSE data field for the final JSON-RPC response.
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%v,\n", req.ID)
			fmt.Fprint(w, "data: \"result\":{\"content\":[{\"type\":\"text\",\"text\":\"sse-streamed-ok\"}]}}\n\n")
		}
	}))
	defer srv.Close()

	set, err := StartMCP([]MCPServerSpec{{Name: "stream", Type: "http", URL: srv.URL}}, io.Discard)
	if err != nil {
		t.Fatalf("StartMCP(HTTP SSE): %v", err)
	}
	defer set.Close()

	if len(set.Tools) != 1 || set.Tools[0].Name() != "mcp__stream__stream_echo" {
		t.Fatalf("unexpected tools: %+v", set.Defs)
	}
	out, err := set.Tools[0].Run(map[string]any{"msg": "hello"})
	if err != nil || out != "sse-streamed-ok" {
		t.Fatalf("SSE tool call got out=%q err=%v", out, err)
	}
}

func TestMCPStreamableHTTPErrorsTimeoutAndSizeCap(t *testing.T) {
	t.Run("HTTP 401 redacts bearer secret", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "unauthorized token=top-secret-xyz", http.StatusUnauthorized)
		}))
		defer srv.Close()
		_, err := StartMCP([]MCPServerSpec{{
			Name:    "authfail",
			Type:    "http",
			URL:     srv.URL,
			Headers: map[string]string{"Authorization": "Bearer top-secret-xyz"},
		}}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
			t.Fatalf("expected HTTP 401 error, got %v", err)
		}
		if strings.Contains(err.Error(), "top-secret-xyz") {
			t.Fatalf("bearer secret leaked in error message: %v", err)
		}
	})

	t.Run("timeout returns 30s error", func(t *testing.T) {
		old := mcpCallTimeout
		mcpCallTimeout = 200 * time.Millisecond
		defer func() { mcpCallTimeout = old }()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(800 * time.Millisecond)
		}))
		defer srv.Close()

		_, err := StartMCP([]MCPServerSpec{{Name: "slow", Type: "http", URL: srv.URL}}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "no answer") {
			t.Fatalf("expected timeout error, got %v", err)
		}
	})

	t.Run("JSON-RPC error propagates cleanly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			switch req.Method {
			case "initialize":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
					"tools": []any{map[string]any{"name": "boom"}},
				}})
			case "tools/call":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32000, "message": "upstream quota exceeded"},
				})
			}
		}))
		defer srv.Close()

		set, err := StartMCP([]MCPServerSpec{{Name: "rpcerr", Type: "http", URL: srv.URL}}, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		defer set.Close()
		_, err = set.Tools[0].Run(map[string]any{})
		if err == nil || !strings.Contains(err.Error(), "upstream quota exceeded") {
			t.Fatalf("expected JSON-RPC error message, got %v", err)
		}
	})

	t.Run("32 MiB cap enforced on HTTP body and SSE stream", func(t *testing.T) {
		oversize := bytes.NewReader(bytes.Repeat([]byte("a"), mcpMaxMessage+64))
		if _, err := readBoundedHTTPBody(oversize); err == nil || !strings.Contains(err.Error(), "32 MiB") {
			t.Fatalf("expected 32 MiB cap error on JSON body, got %v", err)
		}
		sseOversize := io.MultiReader(
			strings.NewReader("data: "),
			bytes.NewReader(bytes.Repeat([]byte("b"), mcpMaxMessage+64)),
			strings.NewReader("\n\n"),
		)
		if _, err := readMCPSSEStream(sseOversize, 1); err == nil || !strings.Contains(err.Error(), "32 MiB") {
			t.Fatalf("expected 32 MiB cap error on SSE stream, got %v", err)
		}
	})
}
