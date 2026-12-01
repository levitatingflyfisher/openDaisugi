package llm

import (
	"strings"
	"testing"
)

// TestEnvKeyHosts is the table of tests/test_llm_env_keys.py (ruling LLM-4):
// the base from the call, the base from the environment, the host held back.
func TestEnvKeyHosts(t *testing.T) {
	wires := []struct{ name, prefix, host, header, value string }{
		{"openai", "OPENAI", "api.openai.com", "authorization", "Bearer o-key"},
		{"anthropic", "ANTHROPIC", "api.anthropic.com", "x-api-key", "a-key"},
		{"gemini", "GEMINI", "generativelanguage.googleapis.com", "x-goog-api-key", "g-key"},
	}
	header := func(w *Wire, name string) string {
		for _, kv := range w.Headers {
			if kv[0] == name {
				return kv[1]
			}
		}
		return ""
	}
	for _, wr := range wires {
		swap := strings.NewReplacer("api.openai.com", wr.host, "API.OpenAI.com", strings.ToUpper(wr.host)).Replace
		for _, row := range envKeyRows {
			call, base, held := swap(row[0]), swap(row[1]), swap(row[2])
			for _, name := range []string{"_API_BASE", "_BASE_URL"} {
				get := env(map[string]string{"OPENAI_API_KEY": "o-key", "ANTHROPIC_API_KEY": "a-key",
					"GEMINI_API_KEY": "g-key", wr.prefix + name: base})
				said, want := "", wr.value
				if held != "" {
					said, want = wr.prefix+"_API_KEY is not sent to "+held+": set key_env or api_key for that host", ""
				}
				w, e := ResolveWire(wr.name+"/m", call, "", get)
				if wr.name == "anthropic" && held != "" {
					if e == nil || e.Msg != said {
						t.Errorf("%s %q %q: error %v, want %q", wr.name, call, base, e, said)
					}
				} else if e != nil || header(w, wr.header) != want || w.Held != said {
					t.Errorf("%s %q %q: %+v %v, want %q %q", wr.name, call, base, w, e, want, said)
				}
				if w, e := ResolveWire(wr.name+"/m", call, "named", get); e != nil ||
					!strings.Contains(header(w, wr.header), "named") || w.Held != "" {
					t.Errorf("%s %q with a named key: %+v %v", wr.name, call, w, e)
				}
			}
		}
	}
	token := map[string]string{"ANTHROPIC_AUTH_TOKEN": "t"}
	if _, e := ResolveWire("claude-x", "https://gw.example", "", env(token)); e == nil ||
		!strings.HasPrefix(e.Msg, "ANTHROPIC_AUTH_TOKEN is not sent to gw.example: ") {
		t.Errorf("the auth token with another host: %v", e)
	}
	token["ANTHROPIC_BASE_URL"] = "https://gw.example"
	if w, e := ResolveWire("claude-x", "", "", env(token)); e != nil || header(w, "authorization") != "Bearer t" {
		t.Errorf("the auth token with its own environment: %+v %v", w, e)
	}
}

// TestConfigBaseInTheEnvironment: an address auto-tend pinned from the config
// gets no key from the environment, and the wire says so.
func TestConfigBaseInTheEnvironment(t *testing.T) {
	vars := map[string]string{"OPENAI_API_KEY": "o", "OPENAI_API_BASE": "https://box.example/v1", ConfigBaseEnv: "1"}
	for _, want := range []string{"OPENAI_API_KEY is not sent to box.example: set key_env or api_key for that host", ""} {
		w, e := ResolveWire("openai/m", "", "", env(vars))
		if e != nil || w.Held != want || w.URL != "https://box.example/v1/chat/completions" {
			t.Errorf("%+v %v, want held %q", w, e, want)
		}
		for _, kv := range w.Headers {
			if kv[0] == "authorization" {
				t.Errorf("a key went out: %v", w.Headers)
			}
		}
		delete(vars, "OPENAI_API_KEY")
	}
}

func TestHeldKeyIsNamedOnARefusal(t *testing.T) {
	w, _ := ResolveWire("openai/m", "https://gw.example/v1", "", env(map[string]string{"OPENAI_API_KEY": "o"}))
	for status, want := range map[int]string{
		401: "the model server answered HTTP 401 (OPENAI_API_KEY is not sent to gw.example: set key_env or api_key for that host): no",
		403: "the model server answered HTTP 403 (OPENAI_API_KEY is not sent to gw.example: set key_env or api_key for that host): no",
		500: "the model server answered HTTP 500: no",
	} {
		if _, e := ReadReply(w, status, "no"); e == nil || e.Msg != want {
			t.Errorf("HTTP %d: %v, want %q", status, e, want)
		}
	}
}

var envKeyRows = [][3]string{
	{"", "", ""},
	{"https://api.openai.com/v1", "", ""},
	{"HTTPS://API.OpenAI.com:443", "", ""},
	{"https://gw.example/v1", "", "gw.example"},
	{"https://gw.example:8443/v1", "", "gw.example:8443"},
	{"https://gw.example/v1", "https://gw.example/v1", "gw.example"},
	{"http://127.0.0.1:8080/v1", "", "127.0.0.1:8080"},
	{"http://api.openai.com/v1", "", "api.openai.com"},
	{"https://api.openai.com:8443/v1", "", "api.openai.com:8443"},
	{"https://api.openai.com.evil.example/v1", "", "api.openai.com.evil.example"},
	{"https://evil-api.openai.com/v1", "", "evil-api.openai.com"},
	{"https://api.openai.com./v1", "", "api.openai.com."},
	{"https://api.openai.com@evil.example/v1", "", "that address"},
	{"https://api.openai.com\\@evil.example/v1", "", "that address"},
	{" https://api.openai.com/v1", "", "that address"},
	{"https://api.openai.com\n", "", "that address"},
	{"", "https://gw.example/v1", ""},
	{"", "http://localhost:8080/v1", ""},
	{"", "http://127.0.0.1:8080", ""},
	{"", "http://[::1]:8080/v1", ""},
	{"", "http://gw.example/v1", "gw.example"},
	{"", "http://localhost.evil.example/v1", "localhost.evil.example"},
	{"", "http://127.0.0.1.evil.example/v1", "127.0.0.1.evil.example"},
	{"", "https://me@gw.example/v1", "that address"},
	{"", "gw.example/v1", "that address"},
}
