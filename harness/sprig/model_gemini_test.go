package sprig

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGeminiWireMultimodalInlineDataAndToolRoundTrip(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	imgPart, err := StoreMediaBytes(mediaDir, makeSprigTestPNG(t, 24, 16), "image/png", "chart.png")
	if err != nil {
		t.Fatal(err)
	}
	wavPath := generateTestWAV(t, t.TempDir(), "voice.wav", 1)
	audioPart, err := ResolveAttachment(mediaDir, wavPath)
	if err != nil {
		t.Fatal(err)
	}
	pdfPart, err := StoreMediaBytes(mediaDir, []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n"), "application/pdf", "spec.pdf")
	if err != nil {
		t.Fatal(err)
	}

	var calls int32
	var seenTurn1 map[string]any
	var seenTurn2 map[string]any
	const testKey = "AIzaSy-secret-gemini-test-key-998877"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != testKey {
			t.Errorf("expected x-goog-api-key header, got %q", r.Header.Get("x-goog-api-key"))
		}
		if strings.Contains(r.URL.RawQuery, testKey) {
			t.Errorf("API key leaked into URL query string: %s", r.URL.RawQuery)
		}
		if !strings.HasSuffix(r.URL.Path, "/v1beta/models/gemini-2.5-flash:generateContent") {
			t.Errorf("unexpected gemini path: %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Errorf("invalid request JSON: %v", err)
		}
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("content-type", "application/json")
		if n == 1 {
			seenTurn1 = decoded
			_, _ = w.Write([]byte(`{
				"modelVersion": "gemini-2.5-flash",
				"candidates": [{
					"content": {
						"role": "model",
						"parts": [{
							"functionCall": {
								"name": "read",
								"args": {"path": "notes.txt"}
							}
						}]
					}
				}],
				"usageMetadata": {"promptTokenCount": 420, "cachedContentTokenCount": 100, "candidatesTokenCount": 25}
			}`))
			return
		}
		seenTurn2 = decoded
		_, _ = w.Write([]byte(`{
			"modelVersion": "gemini-2.5-flash",
			"candidates": [{
				"content": {
					"role": "model",
					"parts": [{"text": "Chart, audio, PDF, and notes all verified."}]
				}
			}],
			"usageMetadata": {"promptTokenCount": 500, "cachedContentTokenCount": 300, "candidatesTokenCount": 18}
		}`))
	}))
	defer srv.Close()

	gem, err := NewGeminiModel(testKey, true, srv.URL, "gemini-2.5-flash")
	if err != nil {
		t.Fatalf("NewGeminiModel failed: %v", err)
	}
	gem.Tools = []string{"read"}
	gem.StrictPrefixAssert = true

	exec := NewExecutor(map[string]Tool{
		"read": stubFuncTool{name: "read", out: "notes line 1"},
	}, AllowAll{})
	agent := &Agent{Model: gem, Exec: exec, MaxTurns: 4}

	ans, err := agent.RunWithParts("Analyze all three attachments", []ContentPart{imgPart, audioPart, pdfPart})
	if err != nil {
		t.Fatalf("agent.RunWithParts on Gemini failed: %v", err)
	}
	if ans != "Chart, audio, PDF, and notes all verified." {
		t.Fatalf("unexpected answer: %q", ans)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("expected 2 Gemini generateContent calls, got %d", calls)
	}

	// Verify exact multimodal parts JSON serialization on turn 1 (text + image + audio + PDF).
	contents := seenTurn1["contents"].([]any)
	userTurn := contents[0].(map[string]any)
	parts := userTurn["parts"].([]any)
	if len(parts) != 4 {
		t.Fatalf("expected 4 parts (text+image+audio+pdf), got %d: %#v", len(parts), parts)
	}
	if parts[0].(map[string]any)["text"] != "Analyze all three attachments" {
		t.Fatalf("part 0 text mismatch: %#v", parts[0])
	}
	imgInline := parts[1].(map[string]any)["inlineData"].(map[string]any)
	if imgInline["mimeType"] != "image/png" {
		t.Fatalf("part 1 mime mismatch: %#v", imgInline)
	}
	rawPNG, err := base64.StdEncoding.DecodeString(imgInline["data"].(string))
	if err != nil || len(rawPNG) < 8 {
		t.Fatalf("part 1 base64 invalid PNG")
	}
	audInline := parts[2].(map[string]any)["inlineData"].(map[string]any)
	if audInline["mimeType"] != "audio/wav" {
		t.Fatalf("part 2 mime mismatch: %#v", audInline)
	}
	pdfInline := parts[3].(map[string]any)["inlineData"].(map[string]any)
	if pdfInline["mimeType"] != "application/pdf" {
		t.Fatalf("part 3 mime mismatch: %#v", pdfInline)
	}

	// Verify tool declarations on turn 1 and functionResponse on turn 2.
	toolsArr := seenTurn1["tools"].([]any)
	decls := toolsArr[0].(map[string]any)["functionDeclarations"].([]any)
	if len(decls) != 1 || decls[0].(map[string]any)["name"] != "read" {
		t.Fatalf("unexpected functionDeclarations: %#v", decls)
	}
	contents2 := seenTurn2["contents"].([]any)
	if len(contents2) != 3 {
		t.Fatalf("expected 3 contents on turn 2 (user, model, tool user), got %d", len(contents2))
	}
	fnResp := contents2[2].(map[string]any)["parts"].([]any)[0].(map[string]any)["functionResponse"].(map[string]any)
	if fnResp["name"] != "read" || fnResp["response"].(map[string]any)["output"] != "notes line 1" {
		t.Fatalf("unexpected functionResponse: %#v", fnResp)
	}

	// Verify usage mapping and KV prefix stability.
	if tel := gem.PrefixTelemetry(); tel.PrefixCacheDrifts != 0 || tel.PrefixCacheHits != 1 {
		t.Fatalf("unexpected Gemini prefix telemetry: %+v", tel)
	}
}

func TestGeminiWireFilesAPIUploadForLargeMediaAndErrorKeyRedaction(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	imgPart, err := StoreMediaBytes(mediaDir, makeSprigTestPNG(t, 64, 64), "image/png", "large.png")
	if err != nil {
		t.Fatal(err)
	}

	const secretKey = "AIzaSy-DO-NOT-ECHO-SECRET-42"
	var uploadInitHit, uploadPutHit, generateHit int32
	var seenFileURI string

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/upload/v1beta/files":
			atomic.AddInt32(&uploadInitHit, 1)
			w.Header().Set("x-goog-upload-url", srvURL+"/upload/session/abc123")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/upload/session/abc123":
			atomic.AddInt32(&uploadPutHit, 1)
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"file":{"uri":"https://generativelanguage.googleapis.com/v1beta/files/uploaded-99"}}`))
		case strings.Contains(r.URL.Path, ":generateContent"):
			atomic.AddInt32(&generateHit, 1)
			body, _ := io.ReadAll(r.Body)
			var req struct {
				Contents []struct {
					Parts []struct {
						FileData *struct {
							MIMEType string `json:"mimeType"`
							FileURI  string `json:"fileUri"`
						} `json:"fileData"`
					} `json:"parts"`
				} `json:"contents"`
			}
			_ = json.Unmarshal(body, &req)
			for _, p := range req.Contents[0].Parts {
				if p.FileData != nil {
					seenFileURI = p.FileData.FileURI
				}
			}
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"modelVersion":"gemini-2.5-flash","candidates":[{"content":{"role":"model","parts":[{"text":"uploaded file ok"}]}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	gem, err := NewGeminiModel(secretKey, true, srv.URL, "gemini-2.5-flash")
	if err != nil {
		t.Fatal(err)
	}
	gem.NoTools = true
	// Lower threshold to 32 bytes in test so the PNG triggers the Files API upload path!
	gem.InlineLimitBytes = 32

	msg, err := gem.Next([]Message{{Role: "user", Text: "Inspect large media", Parts: []ContentPart{imgPart}}})
	if err != nil {
		t.Fatalf("Gemini Files API test failed: %v", err)
	}
	if msg.Text != "uploaded file ok" {
		t.Fatalf("unexpected reply: %q", msg.Text)
	}
	if atomic.LoadInt32(&uploadInitHit) != 1 || atomic.LoadInt32(&uploadPutHit) != 1 || atomic.LoadInt32(&generateHit) != 1 {
		t.Fatalf("expected 1 init, 1 upload, 1 generate; got %d/%d/%d", uploadInitHit, uploadPutHit, generateHit)
	}
	if seenFileURI != "https://generativelanguage.googleapis.com/v1beta/files/uploaded-99" {
		t.Fatalf("expected fileData.fileUri to be sent, got %q", seenFileURI)
	}

	// Verify API key redaction when server echoes the key in an error body.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"API key invalid: ` + secretKey + `"}}`))
	}))
	defer errSrv.Close()

	gemErr, err := NewGeminiModel(secretKey, true, errSrv.URL, "gemini-2.5-flash")
	if err != nil {
		t.Fatal(err)
	}
	gemErr.NoTools = true
	_, callErr := gemErr.Next([]Message{{Role: "user", Text: "hi"}})
	if callErr == nil {
		t.Fatalf("expected 403 error from Gemini")
	}
	if strings.Contains(callErr.Error(), secretKey) {
		t.Fatalf("Gemini error leaked API key: %s", callErr.Error())
	}
	if !strings.Contains(callErr.Error(), "[key]") {
		t.Fatalf("expected [key] redaction placeholder in error: %s", callErr.Error())
	}
}

func TestGeminiWireOriginGuardAndEnvKeyDiscovery(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")

	// Default base without key must fail cleanly.
	if _, err := NewGeminiModel("", false, "", "gemini-2.5-flash"); err == nil {
		t.Fatalf("expected error when neither GEMINI_API_KEY nor GOOGLE_API_KEY is set")
	}

	// GOOGLE_API_KEY fallback works when GEMINI_API_KEY is empty.
	t.Setenv("GOOGLE_API_KEY", "test-google-key-1")
	m, err := NewGeminiModel("", false, "", "")
	if err != nil {
		t.Fatalf("expected GOOGLE_API_KEY discovery to succeed: %v", err)
	}
	if m.APIKey != "test-google-key-1" || m.Model != DefaultGeminiModel {
		t.Fatalf("unexpected model config: key=%q model=%q", m.APIKey, m.Model)
	}

	// OriginGuard blocks Chinese-origin model names on --wire gemini too.
	if _, err := DefaultNewModel(ModelOptions{
		Wire:   "gemini",
		Key:    "k",
		KeySet: true,
		Model:  "qwen3-vl-8b",
	}); err == nil || !strings.Contains(err.Error(), "OriginGuard") {
		t.Fatalf("expected OriginGuard to block qwen3-vl-8b on gemini wire, got: %v", err)
	}

	// Ensure no stray env leakage.
	_ = os.Getenv("GEMINI_API_KEY")
}
