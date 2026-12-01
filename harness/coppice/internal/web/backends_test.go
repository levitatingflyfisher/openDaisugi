package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBackendsDiscoverParallelProbesAndCLIs(t *testing.T) {
	ollamaStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"qwen2.5-coder:7b"},{"name":"gemma3:4b"}]}`))
	}))
	defer ollamaStub.Close()

	lmStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"local-llama-3.2"}]}`))
	}))
	defer lmStub.Close()

	// Closed server for offline probe check.
	deadStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadStub.URL
	deadStub.Close()

	_, d := newFakeServer(t, echoOK)
	ts, _, tok := newTestServer(t, Options{
		Dial:                d,
		Warden:              AskChannel{Root: t.TempDir()},
		WillowRoomsRoot:     t.TempDir(),
		BackendProbeTimeout: 250 * time.Millisecond,
		BackendProbeSpecs: []BackendDiscoverSpec{
			{ID: "ollama", Name: "Ollama", Endpoint: ollamaStub.URL, ProbeURL: ollamaStub.URL + "/api/tags"},
			{ID: "lmstudio", Name: "LM Studio", Endpoint: lmStub.URL, ProbeURL: lmStub.URL + "/v1/models"},
			{ID: "llama-server", Name: "llama-server", Endpoint: deadURL, ProbeURL: deadURL + "/v1/models"},
		},
		LookPath: func(bin string) (string, error) {
			if bin == "claude" || bin == "agy" {
				return "/usr/local/bin/" + bin, nil
			}
			return "", errors.New("not found")
		},
	})

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/backends/discover", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/backends/discover: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}

	var doc struct {
		OK            bool                `json:"ok"`
		LocalRuntimes []DiscoveredRuntime `json:"local_runtimes"`
		InstalledCLIs []DiscoveredCLI     `json:"installed_clis"`
		CloudNotes    map[string]any      `json:"cloud_notes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decode discover: %v", err)
	}
	if !doc.OK {
		t.Fatalf("expected ok=true")
	}
	if len(doc.LocalRuntimes) != 3 {
		t.Fatalf("expected 3 local runtimes, got %d", len(doc.LocalRuntimes))
	}
	if !doc.LocalRuntimes[0].Online || len(doc.LocalRuntimes[0].Models) != 2 {
		t.Fatalf("expected ollama online with 2 models, got %+v", doc.LocalRuntimes[0])
	}
	if !doc.LocalRuntimes[1].Online || len(doc.LocalRuntimes[1].Models) != 1 {
		t.Fatalf("expected lmstudio online with 1 model, got %+v", doc.LocalRuntimes[1])
	}
	if doc.LocalRuntimes[2].Online {
		t.Fatalf("expected llama-server offline, got %+v", doc.LocalRuntimes[2])
	}

	installed := map[string]bool{}
	for _, c := range doc.InstalledCLIs {
		installed[c.ID] = c.Installed
	}
	if !installed["claude"] || !installed["agy"] || installed["codex"] || installed["gemini"] {
		t.Fatalf("unexpected CLI detection map: %+v", installed)
	}
	if _, ok := doc.CloudNotes["openrouter_pkce"]; !ok {
		t.Fatalf("expected openrouter_pkce note in cloud_notes")
	}
	if _, ok := doc.CloudNotes["gemini_live_voice"]; !ok {
		t.Fatalf("expected gemini_live_voice note in cloud_notes")
	}
}
