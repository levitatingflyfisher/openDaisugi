package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGeminiResolveWireAndURLs(t *testing.T) {
	for _, tc := range []struct {
		model, base, wantModel, wantURL string
	}{
		{"gemini/gemini-2.5-flash", "", "gemini-2.5-flash", "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent"},
		{"gemini/models/gemini-2.5-flash", "", "gemini-2.5-flash", "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent"},
		{"gemini/gemini-2.5-pro", "http://127.0.0.1:9000", "gemini-2.5-pro", "http://127.0.0.1:9000/v1beta/models/gemini-2.5-pro:generateContent"},
		{"gemini/gemini-2.5-pro", "http://127.0.0.1:9000/v1beta", "gemini-2.5-pro", "http://127.0.0.1:9000/v1beta/models/gemini-2.5-pro:generateContent"},
		{"gemini/gemini-2.5-pro", "http://127.0.0.1:9000/v1beta/models", "gemini-2.5-pro", "http://127.0.0.1:9000/v1beta/models/gemini-2.5-pro:generateContent"},
		{"gemini/gemini-2.5-pro", "http://127.0.0.1:9000/v1beta/models/custom:generateContent", "gemini-2.5-pro", "http://127.0.0.1:9000/v1beta/models/custom:generateContent"},
	} {
		w, e := ResolveWire(tc.model, tc.base, "", env(map[string]string{"GEMINI_API_KEY": "gkey-1"}))
		if e != nil {
			t.Fatalf("%v: unexpected error %v", tc, e)
		}
		if w.Kind != "gemini" || w.Model != tc.wantModel || w.URL != tc.wantURL {
			t.Errorf("%v: got (%s, %s, %s)", tc, w.Kind, w.Model, w.URL)
		}
		gotKey := ""
		for _, kv := range w.Headers {
			if kv[0] == "x-goog-api-key" {
				gotKey = kv[1]
			}
		}
		if gotKey != "gkey-1" {
			t.Errorf("%v: x-goog-api-key = %q, want gkey-1", tc, gotKey)
		}
	}

	w, e := ResolveForWire("gemini", "gemini-2.5-flash", "", "", env(map[string]string{"GOOGLE_API_KEY": "gkey-2"}))
	if e != nil || w.Kind != "gemini" || w.Model != "gemini-2.5-flash" {
		t.Fatalf("ResolveForWire: %+v %v", w, e)
	}
	foundKey := false
	for _, kv := range w.Headers {
		if kv[0] == "x-goog-api-key" && kv[1] == "gkey-2" {
			foundKey = true
		}
	}
	if !foundKey {
		t.Fatalf("GOOGLE_API_KEY fallback missing: %v", w.Headers)
	}

	claude := func(string) (string, error) { return "/usr/bin/claude", nil }
	c := New(Env{Getenv: env(map[string]string{}), Home: t.TempDir(), LookPath: claude})
	if b := c.BackendFor("gemini/gemini-2.5-flash"); b != "api" {
		t.Fatalf("BackendFor(gemini/...) = %q, want api", b)
	}
}

func TestGeminiBodyAndReadReply(t *testing.T) {
	w, e := ResolveWire("gemini/gemini-2.5-flash", "http://127.0.0.1:1", "", env(nil))
	if e != nil {
		t.Fatal(e)
	}
	zero := 0
	msgs := []Message{
		{Role: "system", Content: "Be brief."},
		{Role: "user", Content: "Hi"},
		{Role: "assistant", Content: "Hello"},
		{Role: "user", Content: "2+2?"},
	}
	got := string(Body(w, msgs, BodyOpts{MaxTokens: 128, Temperature: &zero, JSONObject: true, ThinkingBudget: 256}))
	want := `{"systemInstruction":{"parts":[{"text":"Be brief."}]},"contents":[{"role":"user","parts":[{"text":"Hi"}]},{"role":"model","parts":[{"text":"Hello"}]},{"role":"user","parts":[{"text":"2+2?"}]}],"generationConfig":{"maxOutputTokens":128,"temperature":0,"responseMimeType":"application/json","thinkingConfig":{"thinkingBudget":256}}}`
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}

	raw := `{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"internal"},{"text":"4"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":3,"thoughtsTokenCount":7,"totalTokenCount":21}}`
	r, err := ReadReply(w, 200, raw)
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "4" || r.Cut || r.Stop != "STOP" {
		t.Fatalf("reply = %+v", r)
	}
	if r.InputTokens == nil || *r.InputTokens != 11 || r.OutputTokens == nil || *r.OutputTokens != 10 || r.Tokens == nil || *r.Tokens != 21 {
		t.Fatalf("tokens = in:%v out:%v total:%v", r.InputTokens, r.OutputTokens, r.Tokens)
	}

	cutRaw := `{"candidates":[{"finishReason":"MAX_TOKENS"}]}`
	r, err = ReadReply(w, 200, cutRaw)
	if err != nil || !r.Cut || r.Text != "" || r.Stop != "MAX_TOKENS" {
		t.Fatalf("cut reply = %+v %v", r, err)
	}

	if _, err := ReadReply(w, 200, `{"candidates":[]}`); err == nil {
		t.Fatal("empty candidates must fail")
	}
}

func TestGeminiLoopbackComplete(t *testing.T) {
	var gotPath, gotKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-goog-api-key")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("content-type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"loopback ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":4,"totalTokenCount":13}}`)
	}))
	defer srv.Close()

	c := New(Env{
		Getenv: env(map[string]string{"GEMINI_BASE_URL": srv.URL, "GEMINI_API_KEY": "secret-gemini-key"}),
		Home:   t.TempDir(),
	})
	rep, err := c.Complete("gemini/gemini-2.5-flash", []Message{{Role: "user", Content: "ping"}}, BodyOpts{MaxTokens: 32})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1beta/models/gemini-2.5-flash:generateContent" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotKey != "secret-gemini-key" {
		t.Fatalf("x-goog-api-key = %q", gotKey)
	}
	if rep.Text != "loopback ok" || rep.Tokens == nil || *rep.Tokens != 13 {
		t.Fatalf("reply = %+v", rep)
	}
	if _, ok := gotBody["contents"]; !ok {
		t.Fatalf("body missing contents: %v", gotBody)
	}
}
