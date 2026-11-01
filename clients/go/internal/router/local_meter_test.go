package router

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The meter on real local traffic (the live run of 13 Nov 2026), as
// tests/test_router_local_meter.py pins it for the oracle.

const usageSSE = "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"index\":0}]}\n\n" +
	"data: {\"choices\":[{\"delta\":{},\"index\":0,\"finish_reason\":\"stop\"}]}\n\n" +
	"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1122,\"completion_tokens\":339}}\n\n" +
	"data: [DONE]\n\n"

// cutSSE is what the live 0-token turn got: a delta, then the end, with no
// finish_reason and no usage chunk.
const cutSSE = "data: {\"choices\":[{\"delta\":{\"reasoning\":\"It seems the function call fails.\"},\"index\":0}]}\n\n"

// toServer sends every request to the test server, whatever host it names.
type toServer struct{ target *url.URL }

func (t toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = t.target.Scheme, t.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

func localTurn(t *testing.T, base, sse string, prices Prices) map[string]any {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		io.WriteString(w, sse)
	}))
	defer up.Close()
	target, _ := url.Parse(up.URL)
	journal := filepath.Join(t.TempDir(), "turns.jsonl")
	gw, err := NewRouter(Router{CheapModel: "gpt-oss:20b", Prices: prices, JournalPath: journal})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&Server{OpenAI: gw, OpenAIBase: base, UpstreamKind: "anthropic",
		Client: &http.Client{Transport: toServer{target}}})
	defer srv.Close()
	body := `{"model": "gpt-oss:20b", "stream": true, "messages": [{"role": "user", "content": "write fizz.py and run it"}]}`
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	raw, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("want one journal line, got %q", raw)
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatal(err)
	}
	return line
}

func TestLoopbackURLs(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:11435", "http://127.8.9.10:80/v1", "http://localhost:11434",
		"http://LocalHost", "http://[::1]:8080", "https://[::ffff:127.0.0.1]:1"} {
		if !IsLoopbackURL(u) {
			t.Errorf("%q is loopback", u)
		}
	}
	for _, u := range []string{"https://api.openai.com", "http://10.0.0.1:11434", "http://127.1:11434",
		"http://localhost.example.com", "http://[::2]:1", "not a url", ""} {
		if IsLoopbackURL(u) {
			t.Errorf("%q is not loopback", u)
		}
	}
}

func TestAnUnpricedModelBehindALoopbackUpstreamCostsNothing(t *testing.T) {
	line := localTurn(t, "http://127.0.0.1:11435", usageSSE, nil)
	if line["input_tokens"] != 1122.0 || line["actual_dollars"] != 0.0 || line["counterfactual_dollars"] != 0.0 {
		t.Fatalf("%v", line)
	}
}

func TestAnUnpricedModelBehindARemoteUpstreamKeepsTheFallback(t *testing.T) {
	line := localTurn(t, "https://openai-up.example", usageSSE, nil)
	want := (1122*3.0 + 339*15.0) / 1e6
	if got, _ := line["actual_dollars"].(float64); math.Abs(got-want) > 1e-12 {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAPricedModelBehindALoopbackUpstreamKeepsItsPrice(t *testing.T) {
	line := localTurn(t, "http://localhost:11435", usageSSE, Prices{"gpt-oss:20b": {1.0, 2.0}})
	want := (1122*1.0 + 339*2.0) / 1e6
	if got, _ := line["actual_dollars"].(float64); math.Abs(got-want) > 1e-12 {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAStreamWithNoUsageIsJournaledAsUnknown(t *testing.T) {
	line := localTurn(t, "http://127.0.0.1:11435", cutSSE, nil)
	if line["usage_unknown"] != true || line["input_tokens"] != 0.0 || line["output_tokens"] != 0.0 {
		t.Fatalf("%v", line)
	}
}

func TestAStreamWithUsageHasNoUnknownKey(t *testing.T) {
	line := localTurn(t, "http://127.0.0.1:11435", usageSSE, nil)
	if _, has := line["usage_unknown"]; has {
		t.Fatalf("%v", line)
	}
}
