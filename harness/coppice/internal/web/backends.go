package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const defaultBackendProbeTimeout = 40 * time.Millisecond

// DiscoveredRuntime describes one local loopback LLM runtime probed by Coppice.
type DiscoveredRuntime struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Endpoint   string   `json:"endpoint"`
	ProbeURL   string   `json:"probe_url"`
	Online     bool     `json:"online"`
	LatencyMS  int64    `json:"latency_ms"`
	Models     []string `json:"models,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// DiscoveredCLI describes one installed local agent CLI on PATH.
type DiscoveredCLI struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Binary    string `json:"binary"`
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
}

// BackendDiscoverSpec defines one loopback probe target (overridable in tests).
type BackendDiscoverSpec struct {
	ID       string
	Name     string
	Endpoint string
	ProbeURL string
}

var defaultLocalRuntimeSpecs = []BackendDiscoverSpec{
	{ID: "ollama", Name: "Ollama", Endpoint: "http://127.0.0.1:11434", ProbeURL: "http://127.0.0.1:11434/api/tags"},
	{ID: "lmstudio", Name: "LM Studio", Endpoint: "http://127.0.0.1:1234", ProbeURL: "http://127.0.0.1:1234/v1/models"},
	{ID: "llama-server", Name: "llama-server", Endpoint: "http://127.0.0.1:8080", ProbeURL: "http://127.0.0.1:8080/v1/models"},
}

var defaultAgentCLIs = []struct {
	ID     string
	Name   string
	Binary string
}{
	{ID: "claude", Name: "Claude Code", Binary: "claude"},
	{ID: "codex", Name: "Codex CLI", Binary: "codex"},
	{ID: "gemini", Name: "Gemini CLI", Binary: "gemini"},
	{ID: "agy", Name: "Antigravity (agy)", Binary: "agy"},
}

func (s *Server) handleBackendsDiscover(w http.ResponseWriter, r *http.Request) {
	timeout := s.opts.BackendProbeTimeout
	if timeout <= 0 {
		timeout = defaultBackendProbeTimeout
	}
	specs := s.opts.BackendProbeSpecs
	if len(specs) == 0 {
		specs = defaultLocalRuntimeSpecs
	}
	lookPath := s.opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	runtimes := make([]DiscoveredRuntime, len(specs))
	clis := make([]DiscoveredCLI, len(defaultAgentCLIs))

	var wg sync.WaitGroup

	// Parallel 40ms loopback probes for local runtimes.
	for i, spec := range specs {
		wg.Add(1)
		go func(idx int, sp BackendDiscoverSpec) {
			defer wg.Done()
			runtimes[idx] = probeLocalRuntime(r.Context(), sp, timeout)
		}(i, spec)
	}

	// Parallel PATH detection for installed agent CLIs.
	for i, cliSpec := range defaultAgentCLIs {
		wg.Add(1)
		go func(idx int, binID, label, bin string) {
			defer wg.Done()
			p, err := lookPath(bin)
			clis[idx] = DiscoveredCLI{
				ID:        binID,
				Name:      label,
				Binary:    bin,
				Installed: err == nil && strings.TrimSpace(p) != "",
				Path:      strings.TrimSpace(p),
			}
		}(i, cliSpec.ID, cliSpec.Name, cliSpec.Binary)
	}

	wg.Wait()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"probe_timeout_ms": timeout.Milliseconds(),
		"local_runtimes":   runtimes,
		"installed_clis":   clis,
		"cloud_notes": map[string]any{
			"openrouter_pkce": map[string]any{
				"title":   "OpenRouter OAuth PKCE (Zero-Copy Key Onboarding)",
				"auth_url": "https://openrouter.ai/auth",
				"summary": "Authenticate once in the browser with PKCE (code_challenge S256) to mint a scoped user key locally without pasting raw secrets into chat or shell history. Store the exchanged key via coppice/sprig --key-fd or ~/.opendaisugi/config.yaml.",
			},
			"gemini_live_voice": map[string]any{
				"title":   "Gemini 4 Live Voice Mode (Optional Cloud + Local Fallback)",
				"model":   "gemini-4-live",
				"summary": "Pair Coppice Canopy Android/Quest client with bidirectional low-latency audio streaming over WebSocket/WebRTC, falling back automatically to local Whisper STT + Kokoro-82M TTS over Tailscale when offline.",
				"doc":     "docs/canopy-voice-apk-plan.md",
			},
		},
	})
}

func probeLocalRuntime(parent context.Context, spec BackendDiscoverSpec, timeout time.Duration) DiscoveredRuntime {
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	out := DiscoveredRuntime{
		ID:       spec.ID,
		Name:     spec.Name,
		Endpoint: spec.Endpoint,
		ProbeURL: spec.ProbeURL,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.ProbeURL, nil)
	if err != nil {
		out.LatencyMS = time.Since(start).Milliseconds()
		out.Error = err.Error()
		return out
	}

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	out.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		out.Error = "offline"
		return out
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		out.Error = resp.Status
		return out
	}

	out.Online = true
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err == nil && len(raw) > 0 {
		out.Models = parseDiscoveredModels(raw)
	}
	return out
}

func parseDiscoveredModels(raw []byte) []string {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var models []string
	add := func(name string) {
		n := strings.TrimSpace(name)
		if n == "" {
			return
		}
		if _, dup := seen[n]; dup {
			return
		}
		seen[n] = struct{}{}
		models = append(models, n)
	}

	// Ollama: {"models": [{"name": "..."}]}
	if arr, ok := doc["models"].([]any); ok {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if name, ok := m["name"].(string); ok {
					add(name)
				} else if id, ok := m["id"].(string); ok {
					add(id)
				}
			}
		}
	}
	// OpenAI-compatible (LM Studio, llama-server): {"data": [{"id": "..."}]}
	if arr, ok := doc["data"].([]any); ok {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if id, ok := m["id"].(string); ok {
					add(id)
				}
			}
		}
	}
	if len(models) > 12 {
		models = models[:12]
	}
	return models
}
