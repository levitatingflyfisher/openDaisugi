package sprig

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSameProviderIsTheHostOverHTTPS(t *testing.T) {
	for base, want := range map[string]bool{
		"https://api.openai.com/v1":            true,
		"https://api.openai.com/v1/":           true,
		"https://API.OpenAI.com":               true,
		"https://api.openai.com:443/v1":        true,
		"http://api.openai.com/v1":             false,
		"https://api.openai.com:8443/v1":       false,
		"https://api.openai.com.evil.example":  false,
		"https://evil.example/api.openai.com":  false,
		"https://api.openai.com@evil.example/": false,
		"https://x@api.openai.com/v1":          false,
		"http://127.0.0.1:11434/v1":            false,
		"api.openai.com/v1":                    false,
		"":                                     false,
	} {
		if got := sameProvider(base, DefaultOpenAIBase); got != want {
			t.Errorf("%q: got %v", base, got)
		}
	}
}

// keyPipe hands a key to the CLI the way a caller does, on a descriptor.
func keyPipe(t *testing.T, key string) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(key); err != nil {
		t.Fatal(err)
	}
	w.Close()
	t.Cleanup(func() { r.Close() })
	return fmt.Sprint(r.Fd())
}

// A server that is not the provider's own gets no key from the environment,
// on any wire and on the local route. A key handed over still goes.
func TestEnvironmentKeysGoToTheirProviderOnly(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for name, vals := range r.Header {
			for _, v := range vals {
				if strings.Contains(v, "test-env-key") || strings.Contains(v, "test-given-key") {
					seen = append(seen, name+": "+v)
				}
			}
		}
		if strings.Contains(r.URL.String(), "key") {
			seen = append(seen, "url: "+r.URL.String())
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, n := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "GEMINI_API_KEY", "GOOGLE_API_KEY", "SPRIG_API_KEY"} {
		t.Setenv(n, "test-env-key-"+n)
	}
	run := func(args ...string) {
		t.Helper()
		seen = nil
		cli := &CLI{Version: "test", NewModel: DefaultNewModel}
		var out, errb bytes.Buffer
		if code := cli.Run(append(args, "--warden=off", "hi"), strings.NewReader(""), &out, &errb); code == 0 {
			t.Errorf("%v: the server's 401 was lost: %s", args, out.String())
		}
	}
	for _, args := range [][]string{
		{"--wire", "openai", "--base-url", srv.URL + "/v1", "--model", "m"},
		{"--wire", "anthropic", "--base-url", srv.URL, "--model", "m"},
		{"--wire", "gemini", "--base-url", srv.URL, "--model", "gemini-2.5-flash"},
		{"--route", "local", "--base-url", srv.URL + "/v1", "--model", "m"},
	} {
		run(args...)
		if len(seen) != 0 {
			t.Errorf("%v: the server got %v", args, seen)
		}
		run(append(args, "--key-fd", keyPipe(t, "test-given-key"))...)
		if len(seen) == 0 || !strings.Contains(seen[0], "test-given-key") || strings.Contains(strings.Join(seen, " "), "test-env-key") {
			t.Errorf("%v with --key-fd: the server got %v", args, seen)
		}
	}
	for _, n := range []string{"ANTHROPIC_BASE_URL", "GEMINI_BASE_URL"} {
		t.Setenv(n, srv.URL)
	}
	run("--wire", "anthropic", "--model", "m")
	if len(seen) != 0 {
		t.Errorf("ANTHROPIC_BASE_URL: the server got %v", seen)
	}
	run("--wire", "gemini", "--model", "gemini-2.5-flash")
	if len(seen) != 0 {
		t.Errorf("GEMINI_BASE_URL: the server got %v", seen)
	}
}
