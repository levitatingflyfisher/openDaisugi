package cli

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"daisugi-verify/internal/config"
	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pystr"
)

// Whether a model's requests stay local (opendaisugi/model_locality.py):
// an allow-list, not an address test (security distill-pointers review). The
// floor's own router serves OpenAI chat on a loopback port and forwards it
// upstream, so loopback says nothing. A model is local only when its
// backend is the HTTP one, its wire is the chat wire, and the request URL
// is under exactly an endpoint `daisugi tiers setup` recorded: the Tier-1
// endpoint (local_tier1.json) or the recorded model host (config.yaml
// llm_base_url with llm_host_kind ollama or openai). Scheme, host, port
// and path prefix must match; an endpoint on the router's port never
// counts; an Ollama cloud model (tag cloud or *-cloud) runs on ollama.com
// and is remote. Anything else is remote.

// routerPort is the router's default port (daisugi router start --port).
const routerPort = 8787

var cloudRe = regexp.MustCompile(`(?i)(?:^|[:\-])cloud$`)

// isCloudModel is model_locality.is_cloud_model.
func isCloudModel(name string) bool { return cloudRe.MatchString(pystr.Strip(name)) }

type urlParts struct {
	scheme, host string
	port         int
	path         string
}

// partsOf is model_locality._parts: an http(s) URL with no user info.
func partsOf(raw string) (urlParts, bool) {
	u, err := url.Parse(pystr.Strip(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return urlParts{}, false
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if ps := u.Port(); ps != "" {
		n, err := strconv.Atoi(ps)
		if err != nil || n > 65535 {
			return urlParts{}, false
		}
		port = n
	}
	return urlParts{u.Scheme, strings.ToLower(u.Hostname()), port, strings.TrimRight(u.Path, "/")}, true
}

func localKind(k string) bool { return k == "ollama" || k == "openai" }

// recordOwner is the uid a recorded file must belong to; a test swaps it.
var recordOwner = os.Getuid

// ownedRecord is model_locality._owned: this user owns path and no group
// or other user can write it, so nobody else could have recorded it (security
// Low on the distill-pointers follow-up).
func ownedRecord(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == recordOwner() && fi.Mode().Perm()&0o022 == 0
}

// recordedEndpoints is model_locality.recorded_endpoints: the endpoints
// `daisugi tiers setup` recorded in dataDir, those on the router's port
// left out.
func recordedEndpoints(dataDir string) []string {
	var out []string
	tier1 := filepath.Join(dataDir, "local_tier1.json")
	if b, err := os.ReadFile(tier1); err == nil && ownedRecord(tier1) {
		var raw map[string]any
		if json.Unmarshal(b, &raw) == nil {
			base, isStr := raw["base_url"].(string)
			kind, _ := raw["host_kind"].(string)
			if isStr && localKind(kind) {
				out = append(out, base)
			}
		}
	}
	cfgPath := filepath.Join(dataDir, "config.yaml")
	if cfg, err := config.Load(cfgPath); err == nil && ownedRecord(cfgPath) {
		if b := deref(cfg.LLMBaseURL); b != "" && localKind(deref(cfg.LLMHostKind)) {
			out = append(out, b)
		}
	}
	var kept []string
	for _, e := range out {
		if p, ok := partsOf(e); ok && p.port != routerPort {
			kept = append(kept, e)
		}
	}
	return kept
}

// under is model_locality._under: raw on the endpoint's scheme, host and
// port, and its path the endpoint's or below it.
func under(raw, endpoint string) bool {
	a, okA := partsOf(raw)
	b, okB := partsOf(endpoint)
	if !okA || !okB || a.scheme != b.scheme || a.host != b.host || a.port != b.port {
		return false
	}
	return a.path == b.path || strings.HasPrefix(a.path, b.path+"/")
}

// modelLocalAt is the wire half: model's requests, at base (or the URL
// getenv names), go over the chat wire to an endpoint recorded in dataDir.
func modelLocalAt(model, base string, getenv func(string) (string, bool), dataDir string) bool {
	w, err := llm.ResolveWire(model, base, "", getenv)
	if err != nil || w == nil || w.Kind != "chat" || isCloudModel(w.Model) {
		return false
	}
	for _, e := range recordedEndpoints(dataDir) {
		if under(w.URL, e) {
			return true
		}
	}
	return false
}

// isLocalModel is auto_tend._is_local: on the HTTP backend the tend pins.
func isLocalModel(model, baseURL, dataDir string) bool {
	return modelLocalAt(model, baseURL, os.LookupEnv, dataDir)
}

// modelIsLocal is distiller._model_is_local: the backend first, then the
// wire, with this run's environment, against the endpoints recorded in
// dataDir. Every check before captured text is sent asks this one.
func (e *Env) modelIsLocal(model, dataDir string) bool {
	backend := e.env["OPENDAISUGI_LLM_BACKEND"]
	if backend == "" {
		backend = e.llmClient().BackendFor(model)
	}
	if pystr.Strip(backend) != "api" {
		return false
	}
	return modelLocalAt(model, "", func(k string) (string, bool) { v, ok := e.env[k]; return v, ok }, dataDir)
}

// loopbackLocal says whether model's requests at base go over the chat
// wire to a model server on this machine's loopback (127.0.0.0/8, ::1 or
// localhost), with no need to be recorded. It decides only whether a
// summary call is free (Pando's no-max_tokens rule), never whether
// captured text may leave the machine: that stays the allow-list above.
// The router's port forwards upstream and an Ollama cloud model runs on
// ollama.com, so neither counts.
func loopbackLocal(model, base string) bool {
	if pystr.Strip(base) == "" {
		return false
	}
	w, err := llm.ResolveWire(model, base, "", func(string) (string, bool) { return "", false })
	if err != nil || w == nil || w.Kind != "chat" || isCloudModel(w.Model) {
		return false
	}
	p, ok := partsOf(w.URL)
	if !ok || p.port == routerPort {
		return false
	}
	if p.host == "localhost" {
		return true
	}
	ip := net.ParseIP(p.host)
	return ip != nil && ip.IsLoopback()
}
