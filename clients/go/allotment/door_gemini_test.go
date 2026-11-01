package allotment

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDoorAllowsAndRecordsGeminiGenerateContent(t *testing.T) {
	var mu sync.Mutex
	var seenPaths []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenPaths = append(seenPaths, r.URL.RequestURI())
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, ":countTokens"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"totalTokens":12}`)
		case strings.HasSuffix(r.URL.Path, ":streamGenerateContent"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"thought\":true,\"text\":\"hmm\"},{\"text\":\"hello \"}]}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"world\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":20,\"candidatesTokenCount\":5,\"cachedContentTokenCount\":8}}\n\n")
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"answer"},{"functionCall":{"name":"lookup","args":{"id":7}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":15,"candidatesTokenCount":6,"thoughtsTokenCount":4,"cachedContentTokenCount":3}}`)
		}
	}))
	defer up.Close()

	dir := t.TempDir()
	rec := NewRecorder(dir, nil)
	d, err := NewRecordDoor("google", up.URL)
	if err != nil {
		t.Fatal(err)
	}
	d.Recorder = rec
	srv := httptest.NewServer(d)
	defer srv.Close()

	post := func(path, body string, hdrs ...string) (int, string) {
		req, err := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdrs); i += 2 {
			req.Header.Set(hdrs[i], hdrs[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	reqBody := `{"systemInstruction":{"parts":[{"text":"System rule 42"}]},"contents":[{"role":"user","parts":[{"text":"Check item 99"}]}]}`
	code, _ := post("/v1beta/models/gemini-2.5-flash:generateContent", reqBody,
		"x-goog-api-key", "AIzaSySecretKey12345", DoorHolderHeader, "sprig")
	if code != 200 {
		t.Fatalf("generateContent status = %d", code)
	}
	code, _ = post("/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse", reqBody,
		"x-goog-api-key", "AIzaSySecretKey12345")
	if code != 200 {
		t.Fatalf("streamGenerateContent status = %d", code)
	}
	code, _ = post("/v1beta/models/gemini-2.5-flash:countTokens", reqBody)
	if code != 200 {
		t.Fatalf("countTokens status = %d", code)
	}
	code, _ = post("/v1beta/models/gemini-2.5-flash:generateContent", "not json")
	if code != 400 {
		t.Fatalf("bad body status = %d, want 400", code)
	}
	code, _ = post("/v1beta/models/gemini-2.5-flash:unknownAction", reqBody)
	if code != 403 {
		t.Fatalf("unknown action status = %d, want 403", code)
	}

	srv.Close()
	rec.Close()

	f, err := os.Open(CallsFile(dir, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var records []CallRecord
	var rawLines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		rawLines = append(rawLines, sc.Text())
		var cr CallRecord
		if err := json.Unmarshal(sc.Bytes(), &cr); err != nil {
			t.Fatal(err)
		}
		records = append(records, cr)
	}
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2 (countTokens must be unrecorded)", len(records))
	}
	for _, line := range rawLines {
		if strings.Contains(line, "AIzaSySecretKey12345") {
			t.Fatalf("secret leaked into call record: %s", line)
		}
	}

	byRoute := make(map[string]CallRecord, len(records))
	for _, cr := range records {
		byRoute[cr.Route] = cr
	}
	r0, ok := byRoute["/v1beta/models/gemini-2.5-flash:generateContent"]
	if !ok || r0.Model != "gemini-2.5-flash" {
		t.Fatalf("missing generateContent record in %+v", records)
	}
	if r0.Output != "answer" || r0.Stop != "STOP" || len(r0.ToolCalls) != 1 || r0.ToolCalls[0].Name != "lookup" {
		t.Fatalf("r0 output/tools = %+v", r0)
	}
	if r0.TokensIn == nil || *r0.TokensIn != 15 || r0.TokensOut == nil || *r0.TokensOut != 10 || r0.CacheReadTokens == nil || *r0.CacheReadTokens != 3 {
		t.Fatalf("r0 tokens = in:%v out:%v cache:%v", r0.TokensIn, r0.TokensOut, r0.CacheReadTokens)
	}
	if r0.Template != TemplateHash([]byte(`{"systemInstruction":{"parts":[{"text":"System rule 7"}]},"contents":[{"role":"user","parts":[{"text":"Check item 1234"}]}]}`)) {
		t.Fatalf("gemini template hash did not mask numbers consistently: %s", r0.Template)
	}

	r1, ok := byRoute["/v1beta/models/gemini-2.5-flash:streamGenerateContent"]
	if !ok || r1.Model != "gemini-2.5-flash" {
		t.Fatalf("missing streamGenerateContent record in %+v", records)
	}
	if r1.Output != "hello world" || r1.Stop != "STOP" {
		t.Fatalf("r1 streamed output = %+v", r1)
	}
	if r1.TokensIn == nil || *r1.TokensIn != 20 || r1.TokensOut == nil || *r1.TokensOut != 5 || r1.CacheReadTokens == nil || *r1.CacheReadTokens != 8 {
		t.Fatalf("r1 tokens = in:%v out:%v cache:%v", r1.TokensIn, r1.TokensOut, r1.CacheReadTokens)
	}
}
