package cockpit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/opendaisugi/coppice/internal/adapters/all"
)

func TestHostHealthFromProc(t *testing.T) {
	procDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(procDir, "loadavg"), []byte("1.25 0.90 0.72 3/412 9821\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mem := strings.Join([]string{
		"MemTotal:       16384000 kB",
		"MemFree:         2048000 kB",
		"MemAvailable:    8192000 kB",
	}, "\n")
	if err := os.WriteFile(filepath.Join(procDir, "meminfo"), []byte(mem), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(procDir, "uptime"), []byte("7245.12 19000.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	h := readHostHealthFrom(procDir, procDir)
	if h.CPUCores <= 0 {
		t.Fatalf("expected positive CPUCores, got %d", h.CPUCores)
	}
	if h.Load1 != 1.25 || h.Load5 != 0.90 || h.Load15 != 0.72 {
		t.Fatalf("unexpected loads: %+v", h)
	}
	if h.RunningProcs != 3 || h.TotalProcs != 412 {
		t.Fatalf("unexpected procs: %d/%d", h.RunningProcs, h.TotalProcs)
	}
	if h.MemTotalMB != 16000 || h.MemAvailMB != 8000 || h.MemUsedMB != 8000 || h.MemUsedPct != 50 {
		t.Fatalf("unexpected mem stats: %+v", h)
	}
	if h.UptimeSec != 7245 {
		t.Fatalf("unexpected uptime: %d", h.UptimeSec)
	}
	if h.DiskTotalGB <= 0 {
		t.Fatalf("expected DiskTotalGB > 0, got %v", h.DiskTotalGB)
	}
}

func TestCollectorAdaptersHermesPulseAndGit(t *testing.T) {
	tmp := t.TempDir()

	// Fixture pulse.json
	pulsePath := filepath.Join(tmp, "pulse.json")
	pulsePayload := `{
		"title": "Workshop Pulse Test",
		"generated_at": "2026-11-23 15:00",
		"as_of": "2026-11-23",
		"summary": {"entities": 2, "pillars": 1, "avg_progress": 85, "ready": 2},
		"pillars": [{"id": "daisugi_ux", "name": "openDaisugi & UX", "short_name": "Daisugi", "color": "#234972", "order": 1}],
		"entities": [{"id": 1, "slug": "worker-a", "name": "Worker A", "pillar": "daisugi_ux", "progress_pct": 88, "status": "ready"}],
		"repos": [{"name": "pulse-only-repo", "branch": "main", "sha": "11223344", "commit_date": "2026-11-23", "commit_ts": 1795400000, "subject": "Seed pulse repo"}]
	}`
	if err := os.WriteFile(pulsePath, []byte(pulsePayload), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fixture git repo (pure file-based, no shelling out)
	reposDir := filepath.Join(tmp, "repos")
	gitLogsDir := filepath.Join(reposDir, "demo-repo", ".git", "logs")
	gitRefsDir := filepath.Join(reposDir, "demo-repo", ".git", "refs", "heads")
	if err := os.MkdirAll(gitLogsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gitRefsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reposDir, "demo-repo", ".git", "HEAD"), []byte("ref: refs/heads/wt/live-cockpit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitRefsDir, "wt/live-cockpit"), []byte("abcdef1234567890\n"), 0o600); err != nil {
		// Create parent directory for nested branch ref.
		if err := os.MkdirAll(filepath.Join(gitRefsDir, "wt"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitRefsDir, "wt", "live-cockpit"), []byte("abcdef1234567890\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reflog := "0000000000000000000000000000000000000000 abcdef1234567890abcdef1234567890abcdef12 Dev <dev@example.com> 1795469900 +0000\tcommit: Add Factorio belt graph skin\n"
	if err := os.WriteFile(filepath.Join(gitLogsDir, "HEAD"), []byte(reflog), 0o600); err != nil {
		t.Fatal(err)
	}

	collector := NewCollector(CollectorConfig{
		PulsePath: pulsePath,
		ReposDir:  reposDir,
		UserHome:  filepath.Join(tmp, "empty-home"),
		Workspace: tmp,
		Env:       map[string]string{},
	})

	snap := collector.Collect(context.Background())
	if snap.Mode != "live" {
		t.Fatalf("expected live mode, got %q", snap.Mode)
	}
	if len(snap.Adapters) == 0 {
		t.Fatal("expected registered coppice adapters from adapters/all")
	}

	foundHermes := false
	for _, obs := range snap.Observers {
		if obs.Name == "hermes" {
			foundHermes = true
			if !obs.ReadOnly {
				t.Fatal("expected hermes observer to be strictly read-only")
			}
			if obs.Available {
				t.Fatal("expected empty home hermes observer to gracefully report unavailable")
			}
		}
	}
	if !foundHermes {
		t.Fatalf("expected hermes observer in %+v", snap.Observers)
	}

	if snap.Pulse == nil || snap.Pulse.Summary.Entities != 2 {
		t.Fatalf("expected parsed pulse snapshot, got %+v", snap.Pulse)
	}
	if len(snap.RecentCommits) < 2 {
		t.Fatalf("expected at least 2 recent commits, got %+v", snap.RecentCommits)
	}
	if snap.RecentCommits[0].Repo != "demo-repo" || snap.RecentCommits[0].SHA != "abcdef12" || snap.RecentCommits[0].Branch != "wt/live-cockpit" {
		t.Fatalf("unexpected top git commit: %+v", snap.RecentCommits[0])
	}
}

func TestActionsAllowlistAndAuditRing(t *testing.T) {
	store := NewActionStore()
	store.auditCap = 4

	entry, ctrl, err := store.Apply(ActionRequest{Action: "pin_task", Task: "Ship Factorio belt skin"}, "127.0.0.1")
	if err != nil || !entry.Accepted || len(ctrl.PinnedTasks) != 1 {
		t.Fatalf("pin_task failed: entry=%+v ctrl=%+v err=%v", entry, ctrl, err)
	}

	_, ctrl, err = store.Apply(ActionRequest{Action: "pause_lane", Lane: "websites_revenue"}, "127.0.0.1")
	if err != nil || len(ctrl.PausedLanes) != 1 || ctrl.PausedLanes[0] != "websites_revenue" {
		t.Fatalf("pause_lane failed: ctrl=%+v err=%v", ctrl, err)
	}

	_, ctrl, err = store.Apply(ActionRequest{Action: "resume_lane", Lane: "websites_revenue"}, "127.0.0.1")
	if err != nil || len(ctrl.PausedLanes) != 0 {
		t.Fatalf("resume_lane failed: ctrl=%+v err=%v", ctrl, err)
	}

	_, ctrl, err = store.Apply(ActionRequest{Action: "note_steward", Note: "Hold deploys until Friday"}, "127.0.0.1")
	if err != nil || len(ctrl.StewardNotes) != 1 {
		t.Fatalf("note_steward failed: ctrl=%+v err=%v", ctrl, err)
	}

	_, ctrl, err = store.Apply(ActionRequest{Action: "switch_skin", Skin: "starcraft"}, "127.0.0.1")
	if err != nil || ctrl.ActiveSkin != "starcraft" {
		t.Fatalf("switch_skin failed: ctrl=%+v err=%v", ctrl, err)
	}

	// Reject arbitrary shell execution or unknown action.
	badEntry, _, err := store.Apply(ActionRequest{Action: "exec_shell", Target: "rm -rf /"}, "127.0.0.1")
	if err == nil || badEntry.Accepted {
		t.Fatalf("expected unknown action to fail, got entry=%+v err=%v", badEntry, err)
	}

	// Verify ring buffer cap is enforced.
	audit := store.Audit()
	if len(audit) != 4 {
		t.Fatalf("expected audit ring capped at 4 entries, got %d", len(audit))
	}
	if audit[len(audit)-1].Action != "exec_shell" || audit[len(audit)-1].Accepted {
		t.Fatalf("expected latest audit entry to record rejected action, got %+v", audit[len(audit)-1])
	}
}

func TestHTTPStateAuthActionAndQR(t *testing.T) {
	srv := NewServer(ServerConfig{
		Collector:    NewCollector(CollectorConfig{UserHome: t.TempDir(), Env: map[string]string{}}),
		Token:        "secret-token-42",
		PollInterval: 50 * time.Millisecond,
		PairingURL:   "http://127.0.0.1:8787/?token=secret-token-42",
	})
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// GET /api/state
	resp, err := http.Get(ts.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/state, got %d", resp.StatusCode)
	}
	var snap Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	if snap.Mode != "live" || !snap.AuthRequired {
		t.Fatalf("unexpected state snapshot: mode=%q auth=%v", snap.Mode, snap.AuthRequired)
	}
	if strings.Contains(snap.Pairing.URL, "secret-token-42") {
		t.Fatalf("unauthenticated /api/state leaked secret token in pairing.url: %q", snap.Pairing.URL)
	}

	// GET /api/action -> 405 Method Not Allowed
	getActResp, err := http.Get(ts.URL + "/api/action")
	if err != nil {
		t.Fatal(err)
	}
	getActResp.Body.Close()
	if getActResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /api/action, got %d", getActResp.StatusCode)
	}

	// POST /api/action without bearer token -> 401
	unauthResp, err := http.Post(ts.URL+"/api/action", "application/json", strings.NewReader(`{"action":"pause_lane","lane":"daisugi_ux"}`))
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", unauthResp.StatusCode)
	}

	// POST /api/action with wrong Content-Type -> 415
	ctReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/action", strings.NewReader(`{"action":"pause_lane","lane":"daisugi_ux"}`))
	ctReq.Header.Set("Content-Type", "text/plain")
	ctReq.Header.Set("Authorization", "bearer secret-token-42")
	ctResp, err := http.DefaultClient.Do(ctReq)
	if err != nil {
		t.Fatal(err)
	}
	ctResp.Body.Close()
	if ctResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for text/plain Content-Type, got %d", ctResp.StatusCode)
	}

	// POST /api/action with cross-origin Origin header -> 403
	csrfReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/action", strings.NewReader(`{"action":"pause_lane","lane":"daisugi_ux"}`))
	csrfReq.Header.Set("Content-Type", "application/json")
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfReq.Header.Set("Authorization", "Bearer secret-token-42")
	csrfResp, err := http.DefaultClient.Do(csrfReq)
	if err != nil {
		t.Fatal(err)
	}
	csrfResp.Body.Close()
	if csrfResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST /api/action, got %d", csrfResp.StatusCode)
	}

	// POST /api/action with invalid UTF-8 -> 400
	utfReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/action", bytes.NewReader([]byte("{\"action\":\"pin_task\",\"task\":\"bad\xff\xfe\"}")))
	utfReq.Header.Set("Content-Type", "application/json")
	utfReq.Header.Set("Authorization", "Bearer secret-token-42")
	utfResp, err := http.DefaultClient.Do(utfReq)
	if err != nil {
		t.Fatal(err)
	}
	utfResp.Body.Close()
	if utfResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid UTF-8 body, got %d", utfResp.StatusCode)
	}

	// POST /api/action with valid case-insensitive bearer token -> 200
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/action", strings.NewReader(`{"action":"pause_lane","lane":"daisugi_ux"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "bearer secret-token-42")
	okResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", okResp.StatusCode)
	}
	var actRes ActionResponse
	if err := json.NewDecoder(okResp.Body).Decode(&actRes); err != nil {
		t.Fatal(err)
	}
	if !actRes.OK || len(actRes.Controls.PausedLanes) != 1 || actRes.Controls.PausedLanes[0] != "daisugi_ux" {
		t.Fatalf("unexpected action response: %+v", actRes)
	}

	// GET /api/qr.svg
	qrResp, err := http.Get(ts.URL + "/api/qr.svg")
	if err != nil {
		t.Fatal(err)
	}
	defer qrResp.Body.Close()
	if qrResp.StatusCode != http.StatusOK || !strings.Contains(qrResp.Header.Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("unexpected QR SVG response: status=%d ct=%q", qrResp.StatusCode, qrResp.Header.Get("Content-Type"))
	}
	var qrBuf bytes.Buffer
	_, _ = qrBuf.ReadFrom(qrResp.Body)
	if !strings.Contains(qrBuf.String(), "<svg") {
		t.Fatalf("expected SVG payload, got %q", qrBuf.String()[:min(80, qrBuf.Len())])
	}

	// Terminal QR helper
	var termBuf bytes.Buffer
	WriteTerminalQR(&termBuf, "http://127.0.0.1:8787/")
	if termBuf.Len() == 0 {
		t.Fatal("expected non-empty terminal QR output")
	}
}

func TestSSELiveStreamAndBroadcast(t *testing.T) {
	srv := NewServer(ServerConfig{
		Collector:    NewCollector(CollectorConfig{UserHome: t.TempDir(), Env: map[string]string{}}),
		PollInterval: 5 * time.Second,
	})
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", resp.Header.Get("Content-Type"))
	}

	reader := bufio.NewReader(resp.Body)
	readSnapshot := func() Snapshot {
		t.Helper()
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read SSE stream: %v", err)
			}
			if strings.HasPrefix(line, "data: ") {
				raw := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
				var snap Snapshot
				if err := json.Unmarshal([]byte(raw), &snap); err != nil {
					t.Fatalf("unmarshal SSE snapshot: %v", err)
				}
				return snap
			}
		}
	}

	first := readSnapshot()
	if first.Mode != "live" || len(first.Controls.PinnedTasks) != 0 {
		t.Fatalf("unexpected first SSE snapshot: mode=%q pinned=%v", first.Mode, first.Controls.PinnedTasks)
	}

	// Trigger live mutation via POST /api/action and confirm SSE receives update.
	postResp, err := http.Post(ts.URL+"/api/action", "application/json", strings.NewReader(`{"action":"pin_task","task":"Verify live SSE"}`))
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on POST /api/action, got %d", postResp.StatusCode)
	}

	second := readSnapshot()
	if len(second.Controls.PinnedTasks) != 1 || second.Controls.PinnedTasks[0] != "Verify live SSE" {
		t.Fatalf("expected SSE update with pinned task, got %+v", second.Controls)
	}
}
