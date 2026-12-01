package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSystemRAMReadsFreshHUDJSON(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	fixedNow := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)
	dir := t.TempDir()
	hudPath := filepath.Join(dir, "hud.json")
	hudBody := `{
  "ts": "2026-12-08T09:26:00Z",
  "level": "red",
  "label": "PRESSURE",
  "mem_avail_gib": 10.42,
  "mem_total_gib": 38.84,
  "zram0_ram_gib": 11.05,
  "psi_full_avg60": 1.42,
  "alerts": ["zram0 physical RAM 11.05 GiB > 11.0 GiB"]
}`
	if err := os.WriteFile(hudPath, []byte(hudBody), 0o600); err != nil {
		t.Fatal(err)
	}

	ts, _, tok := newTestServer(t, Options{
		Dial:       d,
		RAMHUDPath: hudPath,
		Now:        func() time.Time { return fixedNow },
	})

	req, _ := http.NewRequest("GET", ts.URL+"/api/system/ram", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/system/ram returned %d", resp.StatusCode)
	}
	var got SystemRAMSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Level != "red" || got.Label != "PRESSURE" {
		t.Fatalf("unexpected level/label: %+v", got)
	}
	if got.MemAvailGiB != 10.42 || got.MemTotalGiB != 38.84 || got.Zram0RAMGiB != 11.05 || got.PSIFullAvg60 != 1.42 {
		t.Fatalf("unexpected metrics: %+v", got)
	}
	if len(got.Alerts) != 1 || got.Source != "hud" {
		t.Fatalf("unexpected alerts/source: %+v", got)
	}
}

func TestSystemRAMFallsBackToProcWhenHUDStaleOrAbsent(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	fixedNow := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)
	dir := t.TempDir()
	staleHUD := filepath.Join(dir, "hud.json")
	if err := os.WriteFile(staleHUD, []byte(`{
  "ts": "2026-12-08T09:10:00Z",
  "level": "red",
  "label": "STALE",
  "mem_avail_gib": 1.0,
  "mem_total_gib": 32.0
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	procDir := filepath.Join(dir, "proc")
	if err := os.MkdirAll(filepath.Join(procDir, "pressure"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 32 GiB total, 16 GiB available -> green/HEALTHY
	meminfo := "MemTotal:       33554432 kB\nMemFree:         4194304 kB\nMemAvailable:   16777216 kB\n"
	if err := os.WriteFile(filepath.Join(procDir, "meminfo"), []byte(meminfo), 0o600); err != nil {
		t.Fatal(err)
	}
	psi := "some avg10=0.05 avg60=0.10 avg300=0.02 total=120\nfull avg10=0.01 avg60=0.04 avg300=0.01 total=40\n"
	if err := os.WriteFile(filepath.Join(procDir, "pressure", "memory"), []byte(psi), 0o600); err != nil {
		t.Fatal(err)
	}

	ts, _, tok := newTestServer(t, Options{
		Dial:       d,
		RAMHUDPath: staleHUD,
		ProcDir:    procDir,
		Now:        func() time.Time { return fixedNow },
	})

	req, _ := http.NewRequest("GET", ts.URL+"/api/system/ram", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/system/ram returned %d", resp.StatusCode)
	}
	var got SystemRAMSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Source != "proc" {
		t.Fatalf("expected fallback to proc when hud.json > 10m stale, got %+v", got)
	}
	if got.Level != "green" || got.Label != "HEALTHY" {
		t.Fatalf("expected green/HEALTHY from proc fallback, got %+v", got)
	}
	if got.MemTotalGiB != 32.0 || got.MemAvailGiB != 16.0 || got.PSIFullAvg60 != 0.04 {
		t.Fatalf("unexpected proc fallback metrics: %+v", got)
	}
}

func TestSystemRAMRequiresAuth(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	ts, _, _ := newTestServer(t, Options{Dial: d})
	resp, err := http.Get(ts.URL + "/api/system/ram")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/system/ram returned %d, want 401", resp.StatusCode)
	}
}
