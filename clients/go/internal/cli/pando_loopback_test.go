package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A model server on this machine's loopback is local for the
// no-max_tokens rule, recorded or not: an Inkling-like profile on
// 127.0.0.1 sends no max_tokens. The router's port and a cloud model
// still count as paid.
func TestLoopbackLocal(t *testing.T) {
	for _, tc := range []struct {
		model, base string
		want        bool
	}{
		{"openai/inkling", "http://127.0.0.1:8091/v1", true},
		{"openai/inkling", "http://127.9.9.9:8091/v1", true},
		{"openai/inkling", "http://[::1]:8091/v1", true},
		{"openai/inkling", "http://localhost:8091/v1", true},
		{"openai/inkling", "http://LOCALHOST:8091/v1", true},
		{"openai/inkling", "http://10.0.0.5:8091/v1", false},
		{"openai/inkling", "http://localhost.example.com:8091/v1", false},
		{"openai/inkling", "http://127.0.0.1.example.com/v1", false},
		{"openai/inkling", "http://127.0.0.1:8787/v1", false}, // the router forwards upstream
		{"openai/gpt-oss:120b-cloud", "http://127.0.0.1:11434/v1", false},
		{"openai/inkling", "http://user:pw@127.0.0.1:8091/v1", false},
		{"openai/inkling", "", false},
	} {
		if got := loopbackLocal(tc.model, tc.base); got != tc.want {
			t.Errorf("%s at %q: got %v, want %v", tc.model, tc.base, got, tc.want)
		}
	}
}

func TestPandoLoopbackProfileSendsNoMaxTokensUnrecorded(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"a short summary line"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	data := localData(t, srv.URL, "{wire: openai, base_url: '"+srv.URL+"/v1', model: openai/inkling, thinking: 'off'}", false)
	code, out, errs := pandoRun(t, data, "", nil, "pando", "tend", "--profile", "p")
	if code != 0 || !strings.Contains(out, "built: 1, fell back to clipped: 0") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 || strings.Contains(bodies[0], `"max_tokens"`) {
		t.Fatalf("a loopback profile sends no max_tokens: %v", bodies)
	}
}

func TestPandoNonLoopbackUnrecordedProfileIsPaid(t *testing.T) {
	data := localData(t, "http://10.0.0.5:8091", "{wire: openai, base_url: 'http://10.0.0.5:8091/v1', model: openai/inkling}", false)
	code, out, errs := pandoRun(t, data, "", nil, "pando", "tend", "--profile", "p", "--show-profile")
	if code != 0 || !strings.Contains(out, ", paid, max_tokens 1024,") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
}
