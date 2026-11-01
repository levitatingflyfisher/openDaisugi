package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// Whether a model is local is an allow-list (security distill-pointers
// review; tests/test_model_locality.py holds the same cases): the HTTP
// backend, the chat wire, and a request URL under exactly an endpoint
// `daisugi tiers setup` recorded, never the router's port, and no Ollama
// cloud model.

func api(kv ...string) map[string]string {
	m := map[string]string{"OPENDAISUGI_LLM_BACKEND": "api"}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func recordTier1(t *testing.T, dd, base, kind, model string) {
	t.Helper()
	if err := os.MkdirAll(dd, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"model": "` + model + `", "base_url": "` + base + `", "host_kind": "` + kind + `"}`
	if err := os.WriteFile(filepath.Join(dd, "local_tier1.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func localIn(dd, model string, env map[string]string) bool {
	e := &Env{env: env}
	return e.modelIsLocal(model, dd)
}

func TestWithNoRecordedEndpointNothingIsLocal(t *testing.T) {
	dd := t.TempDir()
	if got := recordedEndpoints(dd); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	for _, c := range []struct {
		model string
		env   map[string]string
	}{
		{"ollama/gemma", api()},
		{"ollama/gemma", api("OLLAMA_API_BASE", "http://127.0.0.1:11434")},
		{"openai/qwen", api("OPENAI_API_BASE", "http://localhost:8080/v1")},
	} {
		if localIn(dd, c.model, c.env) {
			t.Errorf("%s %v is local", c.model, c.env)
		}
	}
}

func TestTheRecordedEndpointIsLocal(t *testing.T) {
	dd := t.TempDir()
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/gemma")
	if !localIn(dd, "ollama/gemma", api()) || !localIn(dd, "ollama/gemma", api("OLLAMA_API_BASE", "http://localhost:11434/")) {
		t.Fatal("the recorded Ollama endpoint")
	}
	recordTier1(t, dd, "http://localhost:8080/v1", "openai", "openai/qwen")
	if !modelLocalAt("openai/qwen", "http://localhost:8080/v1", func(string) (string, bool) { return "", false }, dd) {
		t.Fatal("the recorded OpenAI endpoint, by an explicit base URL")
	}
}

func TestTheRecordedModelHostIsLocal(t *testing.T) {
	dd := t.TempDir()
	cfg := "llm_base_url: http://lan-box:11434\nllm_host_kind: ollama\nllm_host_model: gemma\n"
	if err := os.WriteFile(filepath.Join(dd, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := recordedEndpoints(dd); !reflect.DeepEqual(got, []string{"http://lan-box:11434"}) {
		t.Fatalf("%v", got)
	}
	if !localIn(dd, "ollama/gemma", api("OLLAMA_API_BASE", "http://lan-box:11434")) {
		t.Fatal("the recorded model host")
	}
	cfg = "llm_base_url: http://lan-box:8090\nllm_host_kind: anthropic\n"
	if err := os.WriteFile(filepath.Join(dd, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := recordedEndpoints(dd); len(got) != 0 {
		t.Fatalf("a Messages host is recorded as local: %v", got)
	}
}

// Coppice points a pane's OPENAI_BASE_URL at the router, which serves
// OpenAI chat on loopback and forwards it upstream.
func TestTheGatewaysChatURLIsRemote(t *testing.T) {
	dd := t.TempDir()
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/gemma")
	gateway := api("OPENAI_BASE_URL", "http://127.0.0.1:8787/v1")
	if localIn(dd, "openai/gpt-x", gateway) {
		t.Fatal("the gateway counts as local")
	}
	recordTier1(t, dd, "http://127.0.0.1:8787/v1", "openai", "openai/gpt-x")
	if got := recordedEndpoints(dd); len(got) != 0 || localIn(dd, "openai/gpt-x", gateway) {
		t.Fatalf("the router's port, recorded, counts: %v", got)
	}
}

func TestAnUnrecordedLoopbackPortIsRemote(t *testing.T) {
	dd := t.TempDir()
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/gemma")
	if localIn(dd, "openai/qwen", api("OPENAI_API_BASE", "http://localhost:8080/v1")) ||
		localIn(dd, "ollama/gemma", api("OLLAMA_API_BASE", "http://127.0.0.1:11434")) {
		t.Fatal("an unrecorded loopback URL counts as local")
	}
}

func TestTheRecordedHostElsewhereIsRemote(t *testing.T) {
	dd := t.TempDir()
	recordTier1(t, dd, "http://localhost:11434/v1", "ollama", "ollama/gemma")
	for _, where := range []string{"http://localhost:11435", "https://localhost:11434", "http://localhost:11434/other",
		"http://localhost.evil.com:11434", "http://user@localhost:11434"} {
		if localIn(dd, "ollama/gemma", api("OLLAMA_API_BASE", where)) {
			t.Errorf("%s counts as local", where)
		}
	}
	recordTier1(t, dd, "http://localhost:8080/v1", "openai", "openai/q")
	if localIn(dd, "openai/q", api("OPENAI_API_BASE", "http://localhost:8080/v1x")) {
		t.Error("a path prefix matched inside a segment")
	}
}

// Ollama serves cloud models through the local daemon and runs them on
// ollama.com (ollama.com/blog/cloud-models: gpt-oss:120b-cloud).
func TestAnOllamaCloudModelIsRemote(t *testing.T) {
	dd := t.TempDir()
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/gemma")
	for _, name := range []string{"gpt-oss:120b-cloud", "qwen3-coder:480b-cloud", "glm-4.6:cloud", "x:CLOUD"} {
		if !isCloudModel(name) || localIn(dd, "ollama/"+name, api()) {
			t.Errorf("%s counts as local", name)
		}
	}
	if isCloudModel("gemma3:4b") || isCloudModel("cloudy:7b") {
		t.Error("a plain model reads as a cloud model")
	}
}

func TestTheBackendAndWireStillDecideFirst(t *testing.T) {
	dd := t.TempDir()
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/gemma")
	if localIn(dd, "ollama/gemma", map[string]string{"OPENDAISUGI_LLM_BACKEND": "claude-code"}) ||
		localIn(dd, "mystery-model", api()) ||
		localIn(dd, "anthropic/claude-x", api("ANTHROPIC_API_KEY", "k", "ANTHROPIC_API_BASE", "http://localhost:11434")) {
		t.Fatal("the backend or the wire was skipped")
	}
}

// Security Low on the distill-pointers follow-up: a recorded file counts only
// when this user owns it and no group or other user can write it.
func TestARecordedFileOthersCanWriteRecordsNothing(t *testing.T) {
	want := map[string]string{"local_tier1.json": "http://localhost:11434", "config.yaml": "http://lan-box:11434"}
	for name, url := range want {
		dd := t.TempDir()
		recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/gemma")
		cfg := "llm_base_url: http://lan-box:11434\nllm_host_kind: ollama\n"
		if err := os.WriteFile(filepath.Join(dd, "config.yaml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		has := func() bool {
			for _, e := range recordedEndpoints(dd) {
				if e == url {
					return true
				}
			}
			return false
		}
		path := filepath.Join(dd, name)
		for _, mode := range []os.FileMode{0o620, 0o602} {
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			if has() {
				t.Errorf("%s at %o is recorded", name, mode)
			}
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if !has() {
			t.Errorf("%s at 644 is not recorded", name)
		}
		real := recordOwner
		recordOwner = func() int { return real() + 1 }
		if got := recordedEndpoints(dd); len(got) != 0 {
			t.Errorf("another user's files are recorded: %v", got)
		}
		recordOwner = real
	}
}

// The live box on 16 Nov: nothing names a backend and `claude` is on PATH.
// The tend model ollama/phi4:14b at the recorded endpoint goes over HTTP,
// so it is local; named claude-code, it is not (llm.BackendFor).
func TestARecordedOllamaModelIsLocalWithNothingConfigured(t *testing.T) {
	dd := t.TempDir()
	recordTier1(t, dd, "http://localhost:11434/v1", "ollama", "phi4:14b")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if p, err := exec.LookPath("claude"); err != nil || p == "" {
		t.Fatalf("the fake claude is not on PATH: %v", err)
	}
	box := map[string]string{"HOME": t.TempDir(), "PATH": bin}
	if !localIn(dd, "ollama/phi4:14b", box) {
		t.Fatal("the recorded Ollama model with no backend named")
	}
	box["OPENDAISUGI_LLM_BACKEND"] = "claude-code"
	if localIn(dd, "ollama/phi4:14b", box) {
		t.Fatal("named claude-code counts as local")
	}
}
