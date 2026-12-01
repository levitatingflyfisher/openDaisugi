package sprig

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"daisugi-verify/pando"
)

// Routes are the valid values for --route.
var Routes = []string{"auto", "gemini", "agy", "claude", "opencode", "local"}

// DefaultLocalBaseURL is the loopback OpenAI-compatible endpoint used by
// --route local when neither --base-url nor SPRIG_LOCAL_BASE_URL/OLLAMA_BASE_URL
// is provided.
const DefaultLocalBaseURL = "http://127.0.0.1:11434/v1"

// DefaultRouteOrder is the deterministic backend priority order used by
// --route auto when SPRIG_ROUTE_ORDER is unset.
var DefaultRouteOrder = []string{"agy", "claude", "opencode", "local"}

// RouteProbe decouples --route auto availability checks from host binaries
// and environment variables so unit tests can mock all 4 backends cleanly.
type RouteProbe struct {
	LookPath func(file string) (string, error)
	Getenv   func(key string) string
}

func (p RouteProbe) lookPath(file string) (string, error) {
	if p.LookPath != nil {
		return p.LookPath(file)
	}
	return exec.LookPath(file)
}

func (p RouteProbe) getenv(key string) string {
	if p.Getenv != nil {
		return p.Getenv(key)
	}
	return os.Getenv(key)
}

// RouteDecision is the resolved backend wire and connection defaults produced
// by ResolveRoute.
type RouteDecision struct {
	Route   string // auto | agy | claude | opencode | local
	Backend string // agy | claude | opencode | local
	Wire    string // agy | claude-code | opencode | openai
	BaseURL string // non-empty for local
	Model   string // optional default model when caller did not pass --model
	Reason  string // human-readable explanation of why this backend was chosen
}

// ResolveRoute maps --route auto|agy|claude|opencode|local to a concrete sprig
// wire, base URL, and default model without making any live network calls.
func ResolveRoute(route, baseURL, model string, probe RouteProbe) (RouteDecision, error) {
	r := strings.ToLower(strings.TrimSpace(route))
	if !slices.Contains(Routes, r) {
		return RouteDecision{}, fmt.Errorf("unknown route %q; valid routes are %s", route, strings.Join(Routes, ", "))
	}
	if r != "auto" {
		return buildRouteDecision(r, r, baseURL, model, probe, "explicit --route "+r), nil
	}

	order := DefaultRouteOrder
	if raw := strings.TrimSpace(probe.getenv("SPRIG_ROUTE_ORDER")); raw != "" {
		var custom []string
		for _, part := range strings.Split(raw, ",") {
			name := strings.ToLower(strings.TrimSpace(part))
			if name == "" {
				continue
			}
			if name == "auto" || !slices.Contains(Routes, name) {
				return RouteDecision{}, fmt.Errorf("SPRIG_ROUTE_ORDER has unknown backend %q", name)
			}
			custom = append(custom, name)
		}
		if len(custom) > 0 {
			order = custom
		}
	}

	var tried []string
	for _, cand := range order {
		tried = append(tried, cand)
		if available, reason := probeBackend(cand, baseURL, probe); available {
			return buildRouteDecision("auto", cand, baseURL, model, probe, reason), nil
		}
	}
	return RouteDecision{}, fmt.Errorf("%s", FormatAutoRouteFailure(tried))
}

// BackendFixHint returns a concise 1-line install/setup hint for a backend.
func BackendFixHint(backend string) string {
	switch backend {
	case "gemini":
		return "gemini: set GEMINI_API_KEY (or pass --key-fd 3) for direct Gemini REST API"
	case "agy":
		if agyHeld {
			return pando.AgyHeldReason
		}
		return "agy: install Antigravity CLI and ensure 'agy' is on PATH"
	case "claude":
		return "claude: install Claude Code ('npm i -g @anthropic-ai/claude-code') and run 'claude login'"
	case "opencode":
		return "opencode: install OpenCode CLI and ensure 'opencode' is on PATH"
	case "local":
		return "local: start Ollama ('ollama serve') or set SPRIG_LOCAL_BASE_URL=http://127.0.0.1:11434/v1"
	default:
		return backend + ": configure backend or pass --route agy|claude|opencode|local"
	}
}

// FormatAutoRouteFailure formats an actionable multi-line error when --route auto
// finds zero usable backends.
func FormatAutoRouteFailure(tried []string) string {
	var b strings.Builder
	b.WriteString("no backend available for --route auto (checked: ")
	b.WriteString(strings.Join(tried, ", "))
	b.WriteString(")\n")
	for _, cand := range tried {
		b.WriteString("  - ")
		b.WriteString(BackendFixHint(cand))
		b.WriteByte('\n')
	}
	b.WriteString("Run 'sprig doctor' to inspect all backends and stores.")
	return b.String()
}

// RouteForWire maps a sprig wire name back to its canonical route backend name
// when one exists, or "" for direct API wires like anthropic.
func RouteForWire(wire string) string {
	switch strings.ToLower(strings.TrimSpace(wire)) {
	case "gemini":
		return "gemini"
	case "agy":
		return "agy"
	case "claude-code", "claude":
		return "claude"
	case "opencode":
		return "opencode"
	case "openai", "local":
		return "local"
	default:
		return ""
	}
}

// ResolvePinnedRoute keeps a resumed session pinned to its original backend
// unless the caller explicitly passed --route (or --wire). When neither
// explicitRoute nor pinnedBackend is set, it falls back to auto detection.
func ResolvePinnedRoute(explicitRoute, pinnedBackend, baseURL, model string, probe RouteProbe) (RouteDecision, error) {
	if r := strings.TrimSpace(explicitRoute); r != "" {
		return ResolveRoute(r, baseURL, model, probe)
	}
	if p := strings.ToLower(strings.TrimSpace(pinnedBackend)); p != "" && p != "auto" && slices.Contains(Routes, p) {
		return buildRouteDecision(p, p, baseURL, model, probe, "pinned to session backend "+p), nil
	}
	return ResolveRoute("auto", baseURL, model, probe)
}

func probeBackend(backend, baseURL string, probe RouteProbe) (bool, string) {
	switch backend {
	case "gemini":
		if strings.TrimSpace(probe.getenv("GEMINI_API_KEY")) != "" || strings.TrimSpace(probe.getenv("GOOGLE_API_KEY")) != "" {
			return true, "auto selected gemini (GEMINI_API_KEY set)"
		}
	case "agy":
		if agyHeld {
			return false, ""
		}
		if _, err := probe.lookPath("agy"); err == nil {
			return true, "auto selected agy (binary on PATH)"
		}
	case "claude":
		if _, err := probe.lookPath("claude"); err == nil {
			return true, "auto selected claude (binary on PATH)"
		}
	case "opencode":
		if _, err := probe.lookPath("opencode"); err == nil {
			return true, "auto selected opencode (binary on PATH)"
		}
	case "local":
		if localURL := resolveLocalBaseURL(baseURL, probe); localURL != "" {
			return true, "auto selected local (" + localURL + ")"
		}
	}
	return false, ""
}

func resolveLocalBaseURL(explicit string, probe RouteProbe) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if s := strings.TrimSpace(probe.getenv("SPRIG_LOCAL_BASE_URL")); s != "" {
		return s
	}
	if s := strings.TrimSpace(probe.getenv("OLLAMA_BASE_URL")); s != "" {
		return s
	}
	if s := strings.TrimSpace(probe.getenv("OLLAMA_HOST")); s != "" {
		if !strings.Contains(s, "://") {
			s = "http://" + s
		}
		s = strings.TrimRight(s, "/")
		if !strings.HasSuffix(s, "/v1") {
			s += "/v1"
		}
		return s
	}
	return ""
}

func buildRouteDecision(route, backend, baseURL, model string, probe RouteProbe, reason string) RouteDecision {
	d := RouteDecision{
		Route:   route,
		Backend: backend,
		BaseURL: baseURL,
		Model:   model,
		Reason:  reason,
	}
	switch backend {
	case "gemini":
		d.Wire = "gemini"
		if d.Model == "" {
			d.Model = DefaultGeminiModel
		}
	case "agy":
		d.Wire = "agy"
		if route == "auto" {
			d.BaseURL = ""
		}
	case "claude":
		d.Wire = "claude-code"
		if route == "auto" {
			d.BaseURL = ""
		}
	case "opencode":
		d.Wire = "opencode"
		if route == "auto" {
			d.BaseURL = ""
		}
	case "local":
		d.Wire = "openai"
		if u := resolveLocalBaseURL(baseURL, probe); u != "" {
			d.BaseURL = u
		} else {
			d.BaseURL = DefaultLocalBaseURL
		}
		if d.Model == "" {
			if m := strings.TrimSpace(probe.getenv("SPRIG_LOCAL_MODEL")); m != "" {
				d.Model = m
			} else if m := strings.TrimSpace(probe.getenv("SPRIG_MODEL")); m != "" {
				d.Model = m
			} else {
				d.Model = "local"
			}
		}
	}
	return d
}
