package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAPIStateReturnsUnifiedSnapshotAndDigestValidation(t *testing.T) {
	_, d := newFakeServer(t, func(req map[string]any) []map[string]any {
		switch req["cmd"] {
		case "pane.list":
			return []map[string]any{{"id": req["id"], "ok": true, "result": map[string]any{
				"panes": []any{
					map[string]any{"id": "w1:p1", "label": "auth-fix", "cwd": "/work/coppice", "state": "blocked", "context_pct": 62},
					map[string]any{"id": "w1:p2", "label": "parser", "cwd": "/work/sprig", "state": "working", "context_pct": 28},
				},
			}}}
		case "agent.list":
			return []map[string]any{{"id": req["id"], "ok": true, "result": map[string]any{
				"agents": []any{
					map[string]any{
						"pane": "w1:p1", "label": "auth-fix", "agent": "claude", "state": "blocked",
						"ask": map[string]any{"id": "toolu_digest", "tool": "Bash", "summary": "go test ./...", "tier": "undoable"},
					},
					map[string]any{"pane": "w1:p2", "label": "parser", "agent": "agy", "state": "working"},
				},
			}}}
		default:
			return echoOK(req)
		}
	})

	warden := t.TempDir()
	writeTieredAsk(t, warden, "toolu_digest", "undoable")
	ts, _, tok := newTestServer(t, Options{
		Dial:            d,
		Warden:          AskChannel{Root: warden},
		WillowRoomsRoot: t.TempDir(),
		PairingURL:      "https://box.example.ts.net:9443/#token=never-leak-me",
	})

	req, _ := http.NewRequest("GET", ts.URL+"/api/state", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var st UnifiedState
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if st.Revision == 0 || !st.ServerOnline {
		t.Fatalf("unexpected state header: rev=%d online=%v", st.Revision, st.ServerOnline)
	}
	if len(st.Conversations) != 2 || len(st.Approvals) != 1 || len(st.Workspaces) != 2 {
		t.Fatalf("unexpected counts: convs=%d approvals=%d workspaces=%d", len(st.Conversations), len(st.Approvals), len(st.Workspaces))
	}
	if st.HostHealth.CPUCores <= 0 {
		t.Fatalf("expected positive host CPU cores, got %+v", st.HostHealth)
	}
	if strings.Contains(st.Pairing.URL, "never-leak-me") {
		t.Fatalf("pairing URL leaked token: %q", st.Pairing.URL)
	}

	// Wrong action_digest is rejected with 409 Conflict.
	code, _ := postAnswer(t, ts.URL, tok, `{"tool_use_id":"toolu_digest","decision":"allow","action_digest":"dead0000dead0000"}`)
	if code != http.StatusConflict {
		t.Fatalf("stale action_digest returned %d, want 409", code)
	}

	// Matching action_digest succeeds.
	body, _ := json.Marshal(map[string]any{
		"tool_use_id":   "toolu_digest",
		"decision":      "allow",
		"action_digest": st.Approvals[0].ActionDigest,
	})
	okReq, _ := http.NewRequest("POST", ts.URL+"/api/ask/answer", bytes.NewReader(body))
	okReq.Header.Set("Authorization", "Bearer "+tok)
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatal(err)
	}
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("matching action_digest returned %d, want 200", okResp.StatusCode)
	}
}

func TestTailscaleCGNATAndQRSVGEndpoint(t *testing.T) {
	for _, ip := range []string{"100.64.0.1", "100.127.255.254", "fd7a:115c:a1e0::1"} {
		if !IsTailscaleOnlyIP(ip) {
			t.Errorf("expected Tailscale IP %q to be allowed", ip)
		}
	}
	for _, ip := range []string{"", "0.0.0.0", "127.0.0.1", "::1", "192.168.1.5", "10.0.0.1", "8.8.8.8", "100.63.255.255", "100.128.0.1", "example.com"} {
		if IsTailscaleOnlyIP(ip) {
			t.Errorf("expected non-Tailscale address %q to be rejected", ip)
		}
	}
	if got := SanitizePublicPairingURL("https://box.ts.net:9443/?token=secret#t=secret2"); strings.Contains(got, "secret") {
		t.Fatalf("SanitizePublicPairingURL leaked secret: %q", got)
	}

	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{
		Dial:       d,
		PairingURL: "https://box.ts.net:9443/#token=secret",
	})
	req, _ := http.NewRequest("GET", ts.URL+"/api/qr.svg", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("GET /api/qr.svg returned %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}
