package router

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestGeminiBufferedAndStreamMetering(t *testing.T) {
	var mu sync.Mutex
	var upstreamPaths []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		upstreamPaths = append(upstreamPaths, r.URL.RequestURI())
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"thought\":true,\"text\":\"plan\"},{\"text\":\"part1 \"}]}}]}\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"part2\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":100,\"cachedContentTokenCount\":30,\"candidatesTokenCount\":12,\"thoughtsTokenCount\":8},\"modelVersion\":\"gemini-2.5-flash\"}\n\n")
			return
		}
		if strings.Contains(r.URL.Path, "gemini-2.5-flash-rejected") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"bad model"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "no-usage") {
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"bare"}]},"finishReason":"STOP"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":50,"cachedContentTokenCount":10,"candidatesTokenCount":7,"thoughtsTokenCount":3},"modelVersion":"gemini-2.5-flash"}`)
	}))
	defer up.Close()

	dir := t.TempDir()
	journal := filepath.Join(dir, "turns.jsonl")
	gw, err := NewRouter(Router{
		CheapModel:  "gemini-2.5-flash",
		RoutingMode: ModeRules,
		Prices: Prices{
			"gemini-2.5-pro":   {1.25, 10.0},
			"gemini-2.5-flash": {0.15, 0.60},
		},
		JournalPath: journal,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&Server{
		Gemini:     gw,
		GeminiBase: up.URL,
		Client:     NewClient(nil),
	})
	defer srv.Close()

	post := func(path, body string) (int, string) {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1. Easy buffered turn: downgrades gemini-2.5-pro -> gemini-2.5-flash in URL path and meters usageMetadata.
	code, _ := post("/v1beta/models/gemini-2.5-pro:generateContent",
		`{"contents":[{"role":"user","parts":[{"text":"say hi"}]}]}`)
	if code != 200 {
		t.Fatalf("buffered status = %d", code)
	}

	// 2. Hard streaming turn: keeps gemini-2.5-pro and meters SSE usageMetadata.
	code, body := post("/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
		`{"contents":[{"role":"user","parts":[{"text":"design a distributed consensus algorithm and prove deadlock freedom"}]}]}`)
	if code != 200 || !strings.Contains(body, "part2") {
		t.Fatalf("stream status=%d body=%q", code, body)
	}

	// 3. Buffered turn with no usageMetadata: records usage_unknown: true.
	code, _ = post("/v1beta/models/no-usage:generateContent",
		`{"contents":[{"role":"user","parts":[{"text":"design a distributed consensus schema"}]}]}`)
	if code != 200 {
		t.Fatalf("no-usage status = %d", code)
	}

	mu.Lock()
	paths := append([]string(nil), upstreamPaths...)
	mu.Unlock()
	if len(paths) != 3 || paths[0] != "/v1beta/models/gemini-2.5-flash:generateContent" ||
		paths[1] != "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse" {
		t.Fatalf("upstream paths = %v", paths)
	}

	raw, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d journal lines, want 3:\n%s", len(lines), raw)
	}
	var rec0, rec1, rec2 map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec0); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &rec1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[2]), &rec2); err != nil {
		t.Fatal(err)
	}

	// Turn 0: 50 prompt - 10 cached = 40 input_tokens, 10 cache_read_tokens, 7+3 = 10 output_tokens, downgraded.
	if rec0["model"] != "gemini-2.5-flash" || rec0["requested_model"] != "gemini-2.5-pro" || rec0["downgraded"] != true {
		t.Fatalf("rec0 routing = %v", rec0)
	}
	if rec0["input_tokens"] != float64(40) || rec0["cache_read_tokens"] != float64(10) || rec0["output_tokens"] != float64(10) {
		t.Fatalf("rec0 tokens = %v", rec0)
	}
	if _, has := rec0["usage_unknown"]; has {
		t.Fatalf("rec0 unexpectedly marked usage_unknown: %v", rec0)
	}

	// Turn 1: 100 prompt - 30 cached = 70 input_tokens, 30 cache_read_tokens, 12+8 = 20 output_tokens.
	if rec1["model"] != "gemini-2.5-pro" || rec1["input_tokens"] != float64(70) || rec1["cache_read_tokens"] != float64(30) || rec1["output_tokens"] != float64(20) {
		t.Fatalf("rec1 = %v", rec1)
	}

	// Turn 2: missing usageMetadata -> usage_unknown: true.
	if rec2["usage_unknown"] != true {
		t.Fatalf("rec2 must mark usage_unknown: %v", rec2)
	}
}
