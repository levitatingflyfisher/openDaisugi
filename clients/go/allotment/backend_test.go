package allotment

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// ollamaStub is a fake Ollama: it records each request and answers from
// a table. No test talks to a real model server.
type ollamaStub struct {
	*httptest.Server
	mu    sync.Mutex
	calls []stubCall
	// status and body by path. A path not listed answers 404.
	status map[string]int
	body   map[string]string
	block  chan struct{}
}

type stubCall struct{ Method, Path, ContentType, Body string }

func newOllamaStub(t *testing.T) *ollamaStub {
	t.Helper()
	s := &ollamaStub{status: map[string]int{}, body: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.calls = append(s.calls, stubCall{r.Method, r.URL.Path, r.Header.Get("Content-Type"), string(b)})
		status, ok := s.status[r.URL.Path]
		body := s.body[r.URL.Path]
		block := s.block
		s.mu.Unlock()
		if block != nil {
			select {
			case <-block:
			case <-r.Context().Done():
				return
			}
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *ollamaStub) seen() []stubCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]stubCall(nil), s.calls...)
}

func TestBackendForKnowsOllama(t *testing.T) {
	b, err := BackendFor("ollama")
	if err != nil || b.Name() != "ollama" {
		t.Fatalf("BackendFor(ollama) = %v, %v", b, err)
	}
}

func TestBackendForRefusesAnUnknownName(t *testing.T) {
	// The next implementations are named in ADR-0031. None is built.
	for _, name := range []string{"", "llama.cpp", "llama-swap", "vllm", "mlx", "Ollama"} {
		b, err := BackendFor(name)
		if err == nil {
			t.Errorf("BackendFor(%q) = %v, want an error", name, b)
			continue
		}
		if name != "" && !strings.Contains(err.Error(), name) {
			t.Errorf("the error for %q does not name it: %v", name, err)
		}
	}
}

// The release is Ollama's own unload: a native generate call with no
// prompt and keep_alive 0. This is the request `ollama stop` sends.
func TestOllamaReleasePostsToNativeGenerateWithKeepAliveZero(t *testing.T) {
	stub := newOllamaStub(t)
	stub.status["/api/generate"] = 200
	stub.body["/api/generate"] = `{"model":"gemma4-12b:q4_0","done":true,"done_reason":"unload"}`
	if err := (Ollama{}).Release(context.Background(), stub.URL, "gemma4-12b:q4_0"); err != nil {
		t.Fatal(err)
	}
	calls := stub.seen()
	if len(calls) != 1 {
		t.Fatalf("%d requests, want 1: %+v", len(calls), calls)
	}
	want := stubCall{"POST", "/api/generate", "application/json", `{"model":"gemma4-12b:q4_0","keep_alive":0}`}
	if calls[0] != want {
		t.Fatalf("request = %+v\n   want = %+v", calls[0], want)
	}
}

// An agent profile often names Ollama by its OpenAI-style URL, which
// ends in /v1. The release must still go to the native path.
func TestOllamaReleaseNeverUsesTheV1Path(t *testing.T) {
	for _, suffix := range []string{"", "/", "/v1", "/v1/"} {
		stub := newOllamaStub(t)
		stub.status["/api/generate"] = 200
		if err := (Ollama{}).Release(context.Background(), stub.URL+suffix, "m"); err != nil {
			t.Errorf("endpoint with %q: %v", suffix, err)
		}
		for _, c := range stub.seen() {
			if c.Path != "/api/generate" {
				t.Errorf("endpoint with %q: the release went to %s", suffix, c.Path)
			}
		}
	}
}

func TestOllamaReleaseReportsANon200(t *testing.T) {
	stub := newOllamaStub(t)
	stub.status["/api/generate"] = 500
	stub.body["/api/generate"] = `{"error":"boom"}`
	err := (Ollama{}).Release(context.Background(), stub.URL, "m")
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v", err)
	}
	if err := (Ollama{}).Release(context.Background(), stub.URL, ""); err == nil {
		t.Fatal("a release with no model was sent")
	}
}

func TestOllamaResidentReadsApiPs(t *testing.T) {
	stub := newOllamaStub(t)
	stub.status["/api/ps"] = 200
	// The shape of GET /api/ps. size_vram is in bytes.
	stub.body["/api/ps"] = `{"models":[
	  {"name":"granite4.2:8b","model":"granite4.2:8b","size":7432306688,"size_vram":7432306688,"expires_at":"2026-11-08T21:09:11Z","details":{"family":"granite"}},
	  {"name":"gemma4-12b:q4_0","model":"gemma4-12b:q4_0","size":9000000000,"size_vram":7203717120,"expires_at":"2026-11-08T21:05:11Z"}]}`
	got, err := (Ollama{}).Resident(context.Background(), stub.URL+"/v1")
	if err != nil {
		t.Fatal(err)
	}
	want := []Loaded{{Model: "gemma4-12b:q4_0", VRAMMB: 6870}, {Model: "granite4.2:8b", VRAMMB: 7088}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resident = %+v, want %+v", got, want)
	}
	calls := stub.seen()
	if len(calls) != 1 || calls[0].Method != "GET" || calls[0].Path != "/api/ps" {
		t.Fatalf("requests = %+v", calls)
	}
}

func TestOllamaResidentOfAnEmptyServerIsEmptyNotAnError(t *testing.T) {
	stub := newOllamaStub(t)
	stub.status["/api/ps"] = 200
	stub.body["/api/ps"] = `{"models":[]}`
	got, err := (Ollama{}).Resident(context.Background(), stub.URL)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("resident = %#v, %v; want an empty list and no error", got, err)
	}
}

// A reply that is not Ollama's is an error, never an empty card: an
// empty card would tell the ledger that nothing is loaded.
func TestOllamaResidentRefusesAReplyItCannotRead(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"html":       {200, "<html>router</html>"},
		"no models":  {200, `{"object":"list"}`},
		"error":      {503, `{"error":"busy"}`},
		"empty body": {200, ""},
	} {
		stub := newOllamaStub(t)
		stub.status["/api/ps"] = c.status
		stub.body["/api/ps"] = c.body
		if got, err := (Ollama{}).Resident(context.Background(), stub.URL); err == nil {
			t.Errorf("%s: resident = %+v, want an error", name, got)
		}
	}
}

func TestBothCallsHonourTheContext(t *testing.T) {
	stub := newOllamaStub(t)
	stub.block = make(chan struct{})
	t.Cleanup(func() { close(stub.block) })
	for name, call := range map[string]func(context.Context) error{
		"release":  func(ctx context.Context) error { return (Ollama{}).Release(ctx, stub.URL, "m") },
		"resident": func(ctx context.Context) error { _, err := (Ollama{}).Resident(ctx, stub.URL); return err },
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		start := time.Now()
		err := call(ctx)
		cancel()
		if err == nil || time.Since(start) > 5*time.Second {
			t.Errorf("%s: err %v after %v; want an error at the deadline", name, err, time.Since(start))
		}
	}
}

func TestABadEndpointIsAnErrorNotAPanic(t *testing.T) {
	for _, endpoint := range []string{"", "not a url", "ftp://box:11435", "http://"} {
		if err := (Ollama{}).Release(context.Background(), endpoint, "m"); err == nil {
			t.Errorf("Release to %q gave no error", endpoint)
		}
		if _, err := (Ollama{}).Resident(context.Background(), endpoint); err == nil {
			t.Errorf("Resident of %q gave no error", endpoint)
		}
	}
}
