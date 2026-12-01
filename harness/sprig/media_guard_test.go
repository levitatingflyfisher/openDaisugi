package sprig

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMediaGuardClassifyEgressZone(t *testing.T) {
	localCases := []string{
		"http://127.0.0.1:8080/v1",
		"http://localhost:11434/v1",
		"http://[::1]:8080/v1",
		"http://192.168.1.50:8080/v1",
		"http://10.0.0.5:8080/v1",
		"http://100.88.12.4:8080/v1",
		"https://workstation.tail1234.ts.net/v1",
	}
	for _, u := range localCases {
		if got := ClassifyEgressZone(u); got != "local" {
			t.Errorf("ClassifyEgressZone(%q) = %q, want local", u, got)
		}
	}

	cloudCases := []string{
		"",
		DefaultAnthropicBase,
		DefaultOpenAIBase,
		DefaultGeminiBase,
		"https://openrouter.ai/api/v1",
		"https://8.8.8.8/v1",
	}
	for _, u := range cloudCases {
		if got := ClassifyEgressZone(u); got != "cloud" {
			t.Errorf("ClassifyEgressZone(%q) = %q, want cloud", u, got)
		}
	}
}

func TestMediaGuardRefusesUnstrippedExifOnCloudAndAutoStripsWhenEnabled(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	// Write a raw PNG directly to disk with sidecar exif_stripped=false.
	rawPNG := makeSprigTestPNG(t, 24, 24)
	sum := sha256.Sum256(rawPNG)
	hexSum := hex.EncodeToString(sum[:])
	shardDir := filepath.Join(mediaDir, hexSum[:2])
	if err := os.MkdirAll(shardDir, 0o700); err != nil {
		t.Fatal(err)
	}
	blobPath := filepath.Join(shardDir, hexSum+".png")
	if err := os.WriteFile(blobPath, rawPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteMediaMeta(mediaDir, MediaMeta{
		Handle:       MediaHandlePrefix + hexSum,
		MediaURI:     MediaHandlePrefix + hexSum,
		SHA256:       hexSum,
		MIME:         "image/png",
		Ext:          ".png",
		Bytes:        int64(len(rawPNG)),
		ExifStripped: false,
		Sensitivity:  "normal",
	}); err != nil {
		t.Fatal(err)
	}

	part := ContentPart{
		Type:        "image",
		MediaHandle: MediaHandlePrefix + hexSum,
		Path:        blobPath,
		MIME:        "image/png",
		SHA256:      hexSum,
	}

	// Default fail-closed MediaGuard refuses cloud upload BEFORE any HTTP call!
	var httpCalled int32
	api := &APIModel{
		APIKey:  "sk-test",
		Model:   "claude-sonnet-4-6",
		BaseURL: DefaultAnthropicBase,
		NoTools: true,
		MediaGuard: &MediaGuard{
			MediaDir: mediaDir,
		},
		httpDo: func(r *http.Request) (*http.Response, error) {
			atomic.AddInt32(&httpCalled, 1)
			return nil, errors.New("should never reach network")
		},
	}
	_, err := api.Next([]Message{{Role: "user", Text: "check photo", Parts: []ContentPart{part}}})
	if err == nil {
		t.Fatalf("expected MediaGuard to block unstripped image on cloud endpoint")
	}
	var mgErr *MediaGuardError
	if !errors.As(err, &mgErr) || mgErr.Code != MediaGuardCodeExifUnstripped {
		t.Fatalf("expected MediaGuardCodeExifUnstripped, got: %v", err)
	}
	if atomic.LoadInt32(&httpCalled) != 0 {
		t.Fatalf("outbound HTTP was called despite MediaGuard refusal!")
	}

	// With AutoStripExif=true, MediaGuard strips on the fly and lets the request proceed!
	api.MediaGuard.AutoStripExif = true
	api.httpDo = func(r *http.Request) (*http.Response, error) {
		atomic.AddInt32(&httpCalled, 1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"model":"claude-sonnet-4-6","content":[{"type":"text","text":"stripped ok"}]}`)),
		}, nil
	}
	msg, err := api.Next([]Message{{Role: "user", Text: "check photo", Parts: []ContentPart{part}}})
	if err != nil {
		t.Fatalf("expected AutoStripExif to succeed, got: %v", err)
	}
	if msg.Text != "stripped ok" || atomic.LoadInt32(&httpCalled) != 1 {
		t.Fatalf("unexpected response after auto-strip: text=%q calls=%d", msg.Text, httpCalled)
	}
}

func TestMediaGuardHardBlocksPrivateMediaAcrossAllCloudWiresAndFallsBackToLocalVLM(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	part, err := StoreMediaBytes(mediaDir, makeSprigTestPNG(t, 32, 32), "image/png", "family-tax.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetMediaSensitivity(mediaDir, part.SHA256, "private"); err != nil {
		t.Fatal(err)
	}
	// Reload from handle so sensitivity comes from .meta.json (matching Coppice ?private=1).
	reloaded, err := ResolveAttachment(mediaDir, part.MediaHandle)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Sensitivity != "private" {
		t.Fatalf("expected reloaded sensitivity=private, got %q", reloaded.Sensitivity)
	}

	history := []Message{{Role: "user", Text: "Summarize this receipt", Parts: []ContentPart{reloaded}}}
	guard := &MediaGuard{MediaDir: mediaDir}

	// 1. Anthropic cloud wire: HARD BLOCKED with 0 HTTP calls!
	var cloudCalls int32
	neverHTTP := func(r *http.Request) (*http.Response, error) {
		atomic.AddInt32(&cloudCalls, 1)
		return nil, errors.New("cloud leak")
	}
	anth := &APIModel{APIKey: "k", Model: "claude-sonnet-4-6", BaseURL: DefaultAnthropicBase, NoTools: true, MediaGuard: guard, httpDo: neverHTTP}
	if _, err := anth.Next(history); err == nil || !strings.Contains(err.Error(), MediaGuardCodePrivateBlocked) {
		t.Fatalf("Anthropic wire did not block private media: %v", err)
	}

	// 2. OpenAI cloud wire: HARD BLOCKED with 0 HTTP calls!
	oai := &OpenAIModel{APIKey: "k", Model: "gpt-4o", BaseURL: DefaultOpenAIBase, NoTools: true, MediaGuard: guard, httpDo: neverHTTP}
	if _, err := oai.Next(history); err == nil || !strings.Contains(err.Error(), MediaGuardCodePrivateBlocked) {
		t.Fatalf("OpenAI wire did not block private media: %v", err)
	}

	// 3. Gemini cloud wire: HARD BLOCKED with 0 HTTP calls!
	gem := &GeminiModel{APIKey: "k", Model: "gemini-2.5-flash", BaseURL: DefaultGeminiBase, NoTools: true, MediaGuard: guard, httpDo: neverHTTP}
	if _, err := gem.Next(history); err == nil || !strings.Contains(err.Error(), MediaGuardCodePrivateBlocked) {
		t.Fatalf("Gemini wire did not block private media: %v", err)
	}
	if atomic.LoadInt32(&cloudCalls) != 0 {
		t.Fatalf("cloud network was hit %d times despite private sensitivity!", cloudCalls)
	}

	// 4. Local non-Chinese VLM fallback (DAISUGI_LOCAL_VLM_URL -> gemma-4-e4b-it): SUCCEEDS locally!
	var localModelSeen string
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"model":"gemma-4-e4b-it"`) {
			localModelSeen = "gemma-4-e4b-it"
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"model":"gemma-4-e4b-it","choices":[{"message":{"content":"Processed privately on local Gemma 4 E4B."}}]}`))
	}))
	defer localSrv.Close()

	fbGuard := MediaGuard{
		MediaDir:    mediaDir,
		LocalVLMURL: localSrv.URL,
	}
	wrapped := &PrivateFallbackModel{
		Primary: gem,
		Guard:   fbGuard,
	}
	msg, err := wrapped.Next(history)
	if err != nil {
		t.Fatalf("expected private fallback to local gemma-4-e4b-it to succeed, got: %v", err)
	}
	if wrapped.LastRoute != "local_fallback" || localModelSeen != DefaultLocalVLMModel {
		t.Fatalf("expected local_fallback with %s, got route=%q model=%q", DefaultLocalVLMModel, wrapped.LastRoute, localModelSeen)
	}
	if !strings.Contains(msg.Text, "Processed privately") {
		t.Fatalf("unexpected local fallback answer: %q", msg.Text)
	}
	if atomic.LoadInt32(&cloudCalls) != 0 {
		t.Fatalf("cloud endpoint was called during local fallback!")
	}

	// 5. Local fallback MUST still enforce OriginGuard against Chinese-origin models!
	badOriginGuard := MediaGuard{
		MediaDir:      mediaDir,
		LocalVLMURL:   localSrv.URL,
		LocalVLMModel: "qwen2.5-vl-7b",
		Getenv:        func(string) string { return "" },
	}
	badWrapped := &PrivateFallbackModel{Primary: gem, Guard: badOriginGuard}
	if _, err := badWrapped.Next(history); err == nil || !strings.Contains(err.Error(), "OriginGuard") {
		t.Fatalf("expected OriginGuard to block Chinese-origin local fallback model, got: %v", err)
	}

	// 6. Local fallback MUST refuse a non-local DAISUGI_LOCAL_VLM_URL!
	unsafeGuard := MediaGuard{
		MediaDir:    mediaDir,
		LocalVLMURL: "https://evil.example.com/v1",
	}
	unsafeWrapped := &PrivateFallbackModel{Primary: gem, Guard: unsafeGuard}
	if _, err := unsafeWrapped.Next(history); err == nil || !strings.Contains(err.Error(), MediaGuardCodeUnsafeFallback) {
		t.Fatalf("expected non-local fallback URL to be rejected, got: %v", err)
	}
}

func TestMediaGuardPerTurnImageAndByteCaps(t *testing.T) {
	mediaDir := t.TempDir()
	imgPart, err := StoreMediaBytes(mediaDir, makeSprigTestPNG(t, 16, 16), "image/png", "tile.png")
	if err != nil {
		t.Fatal(err)
	}

	guard := MediaGuard{
		MediaDir:             mediaDir,
		MaxImagesPerTurn:     DefaultMaxImagesPerTurn,
		MaxMediaBytesPerTurn: DefaultMaxMediaBytesPerTurn,
	}

	// 8 images pass.
	eight := make([]ContentPart, DefaultMaxImagesPerTurn)
	for i := range eight {
		eight[i] = imgPart
	}
	if _, err := guard.CheckHistory("anthropic", DefaultAnthropicBase, []Message{{Role: "user", Parts: eight}}); err != nil {
		t.Fatalf("expected 8 images to pass cap, got: %v", err)
	}

	// 9 images fail closed!
	nine := append(append([]ContentPart(nil), eight...), imgPart)
	if _, err := guard.CheckHistory("anthropic", DefaultAnthropicBase, []Message{{Role: "user", Parts: nine}}); err == nil || !strings.Contains(err.Error(), MediaGuardCodeCapExceeded) {
		t.Fatalf("expected 9 images to fail max_images_per_turn cap, got: %v", err)
	}

	// Exceeding 25 MiB byte cap fails closed!
	hugePart := imgPart
	hugePart.Bytes = DefaultMaxMediaBytesPerTurn + 1
	if _, err := guard.CheckHistory("gemini", DefaultGeminiBase, []Message{{Role: "user", Parts: []ContentPart{hugePart}}}); err == nil || !strings.Contains(err.Error(), MediaGuardCodeCapExceeded) {
		t.Fatalf("expected >25 MiB turn to fail max_media_bytes cap, got: %v", err)
	}
}
