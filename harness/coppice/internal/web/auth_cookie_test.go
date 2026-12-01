package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestLoginMintsHttpOnlyCookieAndAuthorizesAPIAndWS(t *testing.T) {
	_, d := newFakeServer(t, func(req map[string]any) []map[string]any {
		switch req["cmd"] {
		case "pane.list":
			return []map[string]any{{"id": req["id"], "ok": true, "result": map[string]any{
				"panes": []any{map[string]any{"id": "w1:p1", "label": "auth-fix", "cwd": "/repo/coppice", "state": "working"}},
			}}}
		case "agent.list":
			return []map[string]any{{"id": req["id"], "ok": true, "result": map[string]any{
				"agents": []any{map[string]any{"pane": "w1:p1", "label": "auth-fix", "agent": "claude", "state": "working"}},
			}}}
		default:
			return echoOK(req)
		}
	})
	ts, srv, tok := newTestServer(t, Options{Dial: d, Warden: AskChannel{Root: t.TempDir()}})

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}

	// Cross-origin POST /api/login is rejected.
	badOriginReq, _ := http.NewRequest("POST", ts.URL+"/api/login", bytes.NewReader([]byte(`{"token":"`+tok+`"}`)))
	badOriginReq.Header.Set("Origin", "https://evil.example")
	badOriginResp, err := client.Do(badOriginReq)
	if err != nil {
		t.Fatal(err)
	}
	badOriginResp.Body.Close()
	if badOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin login returned %d, want 403", badOriginResp.StatusCode)
	}

	// Same-origin POST /api/login mints HttpOnly SameSite=Strict cookie.
	loginReq, _ := http.NewRequest("POST", ts.URL+"/api/login", bytes.NewReader([]byte(`{"token":"`+tok+`"}`)))
	loginReq.Header.Set("Origin", ts.URL)
	loginResp, err := client.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	defer loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/login returned %d", loginResp.StatusCode)
	}
	var sessionCookie *http.Cookie
	for _, ck := range loginResp.Cookies() {
		if ck.Name == SessionCookieName {
			sessionCookie = ck
		}
	}
	if sessionCookie == nil {
		t.Fatal("POST /api/login did not set coppice_session cookie")
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie flags invalid: HttpOnly=%v SameSite=%v", sessionCookie.HttpOnly, sessionCookie.SameSite)
	}

	// Cookie authenticates GET /api/state without Authorization header.
	stateResp, err := client.Get(ts.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var state UnifiedState
	if err := json.NewDecoder(stateResp.Body).Decode(&state); err != nil {
		t.Fatal(err)
	}
	stateResp.Body.Close()
	if stateResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state with cookie returned %d", stateResp.StatusCode)
	}
	if len(state.Conversations) != 1 || state.Conversations[0].Title != "auth-fix" {
		t.Fatalf("unexpected conversations: %+v", state.Conversations)
	}

	// Cross-origin mutating request with cookie is rejected by CSRF guard.
	csrfReq, _ := http.NewRequest("POST", ts.URL+"/api/willow/rooms", bytes.NewReader([]byte(`{"name":"x"}`)))
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfResp, err := client.Do(csrfReq)
	if err != nil {
		t.Fatal(err)
	}
	csrfResp.Body.Close()
	if csrfResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin cookie POST returned %d, want 403", csrfResp.StatusCode)
	}

	// Cookie authenticates /ws handshake without bearer subprotocol.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	u, _ := url.Parse(ts.URL)
	hdr := http.Header{}
	hdr.Set("Cookie", sessionCookie.Name+"="+sessionCookie.Value)
	hdr.Set("Origin", u.String())
	c, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		Subprotocols: []string{WSSubprotocol},
		HTTPHeader:   hdr,
	})
	if err != nil {
		t.Fatalf("WS dial with cookie failed: %v", err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "done")

	// Rotating the token invalidates the previously minted cookie immediately.
	if _, err := srv.opts.Tokens.Mint(); err != nil {
		t.Fatal(err)
	}
	afterRotate, err := client.Get(ts.URL + "/api/token/check")
	if err != nil {
		t.Fatal(err)
	}
	afterRotate.Body.Close()
	if afterRotate.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale cookie after token rotation returned %d, want 401", afterRotate.StatusCode)
	}

	// POST /api/logout clears cookie.
	logoutReq, _ := http.NewRequest("POST", ts.URL+"/api/logout", nil)
	logoutReq.Header.Set("Origin", ts.URL)
	logoutResp, err := client.Do(logoutReq)
	if err != nil {
		t.Fatal(err)
	}
	logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/logout returned %d", logoutResp.StatusCode)
	}
}
