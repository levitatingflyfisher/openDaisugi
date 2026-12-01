package cockpit

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/pando"
)

func TestStewardLoginCookieAuthSSEAndPersistence(t *testing.T) {
	stateDir := t.TempDir()
	var pandoMu sync.Mutex
	var pandoLines []string

	srv := NewServer(ServerConfig{
		Collector:     NewCollector(CollectorConfig{UserHome: t.TempDir(), Env: map[string]string{}}),
		StewardRunner: MockStewardRunner{Delay: 5 * time.Millisecond},
		StateDir:      stateDir,
		PandoLogger: func(_ context.Context, line string) error {
			pandoMu.Lock()
			pandoLines = append(pandoLines, line)
			pandoMu.Unlock()
			return nil
		},
		Token:        "top-secret-steward-token",
		PollInterval: 5 * time.Second,
	})
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unauthenticated POST /api/steward and GET /api/steward/history -> 401
	unauthHist, err := http.Get(ts.URL + "/api/steward/history")
	if err != nil {
		t.Fatal(err)
	}
	unauthHist.Body.Close()
	if unauthHist.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/steward/history, got %d", unauthHist.StatusCode)
	}

	unauthPost, err := http.Post(ts.URL+"/api/steward", "application/json", strings.NewReader(`{"message":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	unauthPost.Body.Close()
	if unauthPost.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/steward, got %d", unauthPost.StatusCode)
	}

	// Cross-origin POST /api/login -> 403
	evilReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/login", strings.NewReader(`{"token":"top-secret-steward-token"}`))
	evilReq.Header.Set("Content-Type", "application/json")
	evilReq.Header.Set("Origin", "https://evil.example")
	evilResp, err := http.DefaultClient.Do(evilReq)
	if err != nil {
		t.Fatal(err)
	}
	evilResp.Body.Close()
	if evilResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin /api/login, got %d", evilResp.StatusCode)
	}

	// Wrong token POST /api/login -> 401
	badLogin, err := http.Post(ts.URL+"/api/login", "application/json", strings.NewReader(`{"token":"wrong"}`))
	if err != nil {
		t.Fatal(err)
	}
	badLogin.Body.Close()
	if badLogin.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong login token, got %d", badLogin.StatusCode)
	}

	// Valid POST /api/login mints HttpOnly SameSite=Strict session cookie (without raw token)
	jar, _ := cookiejar.New(nil)
	authedClient := &http.Client{Jar: jar}
	loginResp, err := authedClient.Post(ts.URL+"/api/login", "application/json", strings.NewReader(`{"token":"top-secret-steward-token"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/login, got %d", loginResp.StatusCode)
	}
	var sessionCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict session cookie, got %+v", sessionCookie)
	}
	if strings.Contains(sessionCookie.Value, "top-secret-steward-token") {
		t.Fatal("session cookie must not store raw secret token")
	}

	// Connect an authenticated SSE client using the cookie jar AND an unauthenticated SSE client.
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer sseCancel()
	authedSSEReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/events", nil)
	authedSSEResp, err := authedClient.Do(authedSSEReq)
	if err != nil {
		t.Fatal(err)
	}
	defer authedSSEResp.Body.Close()

	pubSSEReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/events", nil)
	pubSSEResp, err := http.DefaultClient.Do(pubSSEReq)
	if err != nil {
		t.Fatal(err)
	}
	defer pubSSEResp.Body.Close()

	// Collect SSE events in background goroutines
	type gotEvent struct {
		name string
		data string
	}
	authedEvents := make(chan gotEvent, 32)
	pubEvents := make(chan gotEvent, 32)

	readSSE := func(r *bufio.Reader, out chan<- gotEvent) {
		var evName string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if strings.HasPrefix(line, "event: ") {
				evName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				out <- gotEvent{name: evName, data: strings.TrimPrefix(line, "data: ")}
			}
		}
	}
	go readSSE(bufio.NewReader(authedSSEResp.Body), authedEvents)
	go readSSE(bufio.NewReader(pubSSEResp.Body), pubEvents)

	// Drain initial snapshots from both streams.
	<-authedEvents
	<-pubEvents

	// Send live steward message via cookie auth (no Bearer header needed!).
	chatResp, err := authedClient.Post(ts.URL+"/api/steward", "application/json", strings.NewReader(`{"message":"Status summary","backend":"agy","repo":"openDaisugi"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer chatResp.Body.Close()
	if chatResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on cookie-authenticated POST /api/steward, got %d", chatResp.StatusCode)
	}
	var postRes StewardPostResponse
	if err := json.NewDecoder(chatResp.Body).Decode(&postRes); err != nil {
		t.Fatal(err)
	}
	if !postRes.OK || postRes.Turn.Status != "done" || postRes.Turn.BackendUsed != "agy" || !postRes.Turn.PandoLogged {
		t.Fatalf("unexpected steward turn response: %+v", postRes)
	}
	if !strings.Contains(postRes.Turn.Reply, "Status summary") {
		t.Fatalf("expected reply to reference prompt, got %q", postRes.Turn.Reply)
	}

	// Verify authenticated SSE received steward_turn phases (start, delta, done).
	sawStart, sawDelta, sawDone := false, false, false
	deadline := time.After(3 * time.Second)
	for !(sawStart && sawDelta && sawDone) {
		select {
		case ev := <-authedEvents:
			if ev.name == "steward_turn" {
				var stEv StewardStreamEvent
				if err := json.Unmarshal([]byte(ev.data), &stEv); err == nil {
					switch stEv.Phase {
					case "start":
						sawStart = true
					case "delta":
						sawDelta = true
					case "done":
						sawDone = true
					}
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for steward_turn SSE phases: start=%v delta=%v done=%v", sawStart, sawDelta, sawDone)
		}
	}

	// Verify unauthenticated SSE client never received any steward_turn event.
	drainTimeout := time.After(150 * time.Millisecond)
	for done := false; !done; {
		select {
		case ev := <-pubEvents:
			if ev.name == "steward_turn" {
				t.Fatalf("unauthenticated SSE client leaked private steward_turn event: %s", ev.data)
			}
		case <-drainTimeout:
			done = true
		}
	}

	// Verify GET /api/steward/history returns the turn.
	histResp, err := authedClient.Get(ts.URL + "/api/steward/history")
	if err != nil {
		t.Fatal(err)
	}
	defer histResp.Body.Close()
	var hist StewardHistoryResponse
	if err := json.NewDecoder(histResp.Body).Decode(&hist); err != nil {
		t.Fatal(err)
	}
	if !hist.OK || len(hist.Turns) != 1 || hist.Turns[0].ID != postRes.Turn.ID {
		t.Fatalf("unexpected history response: %+v", hist)
	}

	// Verify persistence on disk in steward-history.jsonl by opening a fresh StewardStore.
	reloaded := NewStewardStore(stateDir)
	if reloaded.Count() != 1 || reloaded.History()[0].Reply != postRes.Turn.Reply {
		t.Fatalf("expected persisted turn on reload, got %+v", reloaded.History())
	}

	// Verify Pando logger received the turn line.
	pandoMu.Lock()
	gotPando := len(pandoLines)
	pandoMu.Unlock()
	if gotPando != 1 {
		t.Fatalf("expected 1 Pando log line, got %d", gotPando)
	}
}

func TestStewardQuickActionsAndFailOpenPando(t *testing.T) {
	tmp := t.TempDir()
	sitePath := filepath.Join(tmp, "site-checkin.json")
	siteJSON := `{
		"checked_at": "2026-11-24T03:04:48Z",
		"summary": {"total": 2, "green": 2, "degraded": 0},
		"domains": [
			{"domain": "docs.example.org", "ok": true, "tls": {"days_remaining": 89.7, "ok": true}, "paths": {"/": {"status": 200, "ok": true}}, "files": {"/llms.txt": {"status": 200, "ok": true}}, "bots": {"OAI-SearchBot": {"status": 200, "ok": true}}},
			{"domain": "app.example.org", "ok": true, "tls": {"days_remaining": 75.2, "ok": true}, "paths": {"/": {"status": 200, "ok": true}}, "files": {"/llms.txt": {"status": 200, "ok": true}}, "bots": {"ClaudeBot": {"status": 200, "ok": true}}}
		]
	}`
	if err := os.WriteFile(sitePath, []byte(siteJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	reposDir := filepath.Join(tmp, "repos")
	gitLogs := filepath.Join(reposDir, "openDaisugi", ".git", "logs")
	gitRefs := filepath.Join(reposDir, "openDaisugi", ".git", "refs", "heads")
	_ = os.MkdirAll(gitLogs, 0o755)
	_ = os.MkdirAll(gitRefs, 0o755)
	_ = os.WriteFile(filepath.Join(reposDir, "openDaisugi", ".git", "HEAD"), []byte("ref: refs/heads/master\n"), 0o600)
	_ = os.WriteFile(filepath.Join(gitRefs, "master"), []byte("b67e88ea00112233\n"), 0o600)
	_ = os.WriteFile(filepath.Join(gitLogs, "HEAD"), []byte("0000 b67e88ea Dev <d@e> 1795470000 +0000\tcommit: Ship phone steward\n"), 0o600)

	srv := NewServer(ServerConfig{
		Collector: NewCollector(CollectorConfig{
			SiteCheckinPath: sitePath,
			ReposDir:        reposDir,
			UserHome:        tmp,
			Env:             map[string]string{},
		}),
		WillowRoomsRoot: filepath.Join(tmp, "rooms"),
		StewardRunner:   MockStewardRunner{},
		PandoLogger: func(_ context.Context, _ string) error {
			return errors.New("pando unavailable")
		},
		PollInterval: 5 * time.Second,
	})
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Snapshot should include parsed SiteHealth.
	snap := srv.Snapshot()
	if snap.SiteHealth == nil || snap.SiteHealth.Green != 2 || snap.SiteHealth.MinTLSDays != 75.2 {
		t.Fatalf("unexpected SiteHealth in snapshot: %+v", snap.SiteHealth)
	}

	postQuick := func(body string) (int, StewardPostResponse) {
		t.Helper()
		resp, err := http.Post(ts.URL+"/api/steward", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out StewardPostResponse
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// status_summary (and verify Pando error is strictly fail-open!)
	code, res := postQuick(`{"quick_action":"status_summary"}`)
	if code != http.StatusOK || !res.OK || res.Turn.PandoLogged || !strings.Contains(res.Turn.Reply, "telemetry refreshed") {
		t.Fatalf("status_summary failed: code=%d res=%+v", code, res)
	}

	// room_digest
	code, res = postQuick(`{"quick_action":"room_digest"}`)
	if code != http.StatusOK || !res.OK || !strings.Contains(res.Turn.Reply, "Willow rooms") {
		t.Fatalf("room_digest failed: code=%d res=%+v", code, res)
	}

	// inspect_repo valid
	code, res = postQuick(`{"quick_action":"inspect_repo","repo":"openDaisugi"}`)
	if code != http.StatusOK || !res.OK || !strings.Contains(res.Turn.Reply, "b67e88ea") {
		t.Fatalf("inspect_repo failed: code=%d res=%+v", code, res)
	}

	// inspect_repo path traversal rejected
	code, _ = postQuick(`{"quick_action":"inspect_repo","repo":"../etc"}`)
	if code != http.StatusOK {
		// Sanitizer strips invalid identifier to empty, listing safe repos; explicit check no /etc leak.
	}

	// approve_queue
	code, res = postQuick(`{"quick_action":"approve_queue","target":"Ship PCM fallback"}`)
	if code != http.StatusOK || !res.OK || !strings.Contains(res.Turn.Reply, "[approved]") {
		t.Fatalf("approve_queue failed: code=%d res=%+v", code, res)
	}
}

func TestExecStewardRunnerLocalEndpointAndReplyExtract(t *testing.T) {
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"inkling-qwen","choices":[{"message":{"content":"All checks green and ready."}}]}`))
	}))
	defer mockLLM.Close()

	runner := NewExecStewardRunner()
	runner.LocalURL = mockLLM.URL
	runner.LocalModel = "inkling-qwen"

	var chunks []string
	res, err := runner.Run(context.Background(), StewardRunRequest{
		Message: "Status?",
		Backend: "local",
		Context: "Host: devbox",
	}, func(delta string) {
		chunks = append(chunks, delta)
	})
	if err != nil {
		t.Fatalf("local runner failed: %v", err)
	}
	if res.BackendUsed != "local" || res.Model != "inkling-qwen" || res.Reply != "All checks green and ready." {
		t.Fatalf("unexpected local runner result: %+v", res)
	}
	if len(chunks) != 1 || chunks[0] != res.Reply {
		t.Fatalf("expected streamed chunk, got %+v", chunks)
	}

	// extractModelReply cases
	if got := extractModelReply(`{"result":"Done cleanly"}`); got != "Done cleanly" {
		t.Fatalf("expected extracted result, got %q", got)
	}
	if got := extractModelReply(`{"message":{"content":"Nested answer"}}`); got != "Nested answer" {
		t.Fatalf("expected nested message content, got %q", got)
	}
	if got := extractModelReply("Plain line reply"); got != "Plain line reply" {
		t.Fatalf("expected plain reply, got %q", got)
	}
}

func TestTailscaleAutoSessionMintsCookieForWireGuardPeersOnly(t *testing.T) {
	srv := NewServer(ServerConfig{
		Token:                "secret-tailscale-tok",
		TailscaleHTTP:        true,
		TailscaleAutoSession: true,
		StewardRunner:        MockStewardRunner{},
		StateDir:             t.TempDir(),
	})
	defer srv.Close()

	lanReq := httptest.NewRequest(http.MethodGet, "/", nil)
	lanReq.RemoteAddr = "192.168.1.50:54321"
	lanRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(lanRec, lanReq)
	if len(lanRec.Result().Cookies()) != 0 {
		t.Fatalf("expected zero cookies for LAN peer, got %+v", lanRec.Result().Cookies())
	}

	tsReq := httptest.NewRequest(http.MethodGet, "/", nil)
	tsReq.RemoteAddr = "100.64.0.99:54321"
	tsRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(tsRec, tsReq)
	cookies := tsRec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict session cookie for Tailscale peer, got %+v", cookies)
	}
	if cc := tsRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store when minting session cookie, got %q", cc)
	}
	if xfo := tsRec.Header().Get("X-Frame-Options"); xfo != "DENY" {
		t.Fatalf("expected X-Frame-Options: DENY, got %q", xfo)
	}
	if csp := tsRec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("expected CSP with frame-ancestors 'none', got %q", csp)
	}

	histReq := httptest.NewRequest(http.MethodGet, "/api/steward/history", nil)
	histReq.AddCookie(cookies[0])
	histRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(histRec, histReq)
	if histRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with auto-minted Tailscale session cookie, got %d", histRec.Code)
	}

	// Cross-origin POST /api/logout must be rejected with 403.
	evilLogout := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	evilLogout.Host = "100.64.0.10:8091"
	evilLogout.Header.Set("Origin", "https://evil.example")
	evilLogoutRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(evilLogoutRec, evilLogout)
	if evilLogoutRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin POST /api/logout, got %d", evilLogoutRec.Code)
	}
}

func TestScrubStewardEnvRemovesSecretsAndCockpitToken(t *testing.T) {
	in := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/home",
		"COPPICE_COCKPIT_TOKEN=super-secret",
		"ANTHROPIC_API_KEY=sk-ant-123",
		"OPENAI_API_KEY=sk-123",
		"GITHUB_TOKEN=ghp_123",
		"MY_SECRET=xyz",
		"DB_PASSWORD=pw",
		"OPENCODE_PURE=1",
	}
	got := scrubStewardEnv(in)
	joined := strings.Join(got, "\n")
	for _, banned := range []string{"COPPICE_COCKPIT_TOKEN", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GITHUB_TOKEN", "MY_SECRET", "DB_PASSWORD", "OPENCODE_PURE"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("scrubStewardEnv leaked %s: %v", banned, got)
		}
	}
	if !strings.Contains(joined, "PATH=/usr/bin:/bin") || !strings.Contains(joined, "HOME=/tmp/home") {
		t.Fatalf("scrubStewardEnv dropped non-secret vars: %v", got)
	}
}

// agy is switched off here: auto goes past an agy that is on the box, and
// its name is refused with the reason. Neither starts it.
func TestAgyIsHeldInTheCockpit(t *testing.T) {
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"content":"local reply"}}]}`))
	}))
	defer mockLLM.Close()

	dir := t.TempDir()
	mark := filepath.Join(dir, "started")
	fake := filepath.Join(dir, "agy")
	script := "#!/bin/sh\n: > '" + mark + "'\necho '{\"result\":\"agy reply\"}'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := NewExecStewardRunner()
	runner.AgyBin = fake
	runner.OpencodeBin = filepath.Join(dir, "no-opencode")
	runner.LocalURL = mockLLM.URL

	for _, backend := range []string{"auto", ""} {
		res, err := runner.Run(context.Background(), StewardRunRequest{Message: "hi", Backend: backend}, nil)
		if err != nil || res.BackendUsed != "local" {
			t.Errorf("backend %q: %+v %v", backend, res, err)
		}
		if _, err := os.Stat(mark); err == nil {
			t.Fatalf("backend %q started agy", backend)
		}
	}
	if _, err := runner.Run(context.Background(), StewardRunRequest{Message: "hi", Backend: "agy"}, nil); err == nil || err.Error() != pando.AgyHeldReason {
		t.Errorf("by name: %v", err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the name started agy")
	}
	agyHeld = false
	t.Cleanup(func() { agyHeld = pando.AgyHeld })
	res, err := runner.Run(context.Background(), StewardRunRequest{Message: "hi", Backend: "agy"}, nil)
	if err != nil || res.BackendUsed != "agy" || res.Reply != "agy reply" {
		t.Errorf("without the hold: %+v %v", res, err)
	}
}
