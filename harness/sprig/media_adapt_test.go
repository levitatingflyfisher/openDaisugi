package sprig

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"testing"
)

func TestAdaptPartsAudioNativeVsLocalSTTFallback(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)
	workDir := t.TempDir()
	wavPath := generateTestWAV(t, workDir, "note.wav", 2)

	audioPart, err := ResolveAttachment(mediaDir, wavPath)
	if err != nil {
		t.Fatalf("ResolveAttachment wav failed: %v", err)
	}
	if audioPart.Type != "audio" || audioPart.MIME != "audio/wav" {
		t.Fatalf("unexpected audio part: %+v", audioPart)
	}

	stubSTT := AudioTranscriberFunc(func(ctx context.Context, path string) (string, string, error) {
		return "moonshine-cli", "remember to pick up milk after work", nil
	})
	opts := MediaAdaptOptions{
		MediaDir:    mediaDir,
		Transcriber: stubSTT,
	}

	// 1. Gemini wire: native audio pass-through!
	gemParts, err := AdaptPartsForWire("gemini", "gemini-2.5-flash", []ContentPart{audioPart}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(gemParts) != 1 || gemParts[0].Type != "audio" {
		t.Fatalf("expected native audio pass-through on gemini, got %+v", gemParts)
	}

	// 2. OpenAI wire with Gemma 4 E4B: native input_audio pass-through!
	gemmaParts, err := AdaptPartsForWire("openai", "gemma-4-e4b-it", []ContentPart{audioPart}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(gemmaParts) != 1 || gemmaParts[0].Type != "audio" {
		t.Fatalf("expected native audio pass-through on gemma-4-e4b-it, got %+v", gemmaParts)
	}

	// Verify OpenAI wire serializes input_audio cleanly.
	var seenBody []byte
	oai := &OpenAIModel{
		Model:   "gemma-4-e4b-it",
		BaseURL: "http://127.0.0.1:8080/v1",
		NoTools: true,
		httpDo: func(r *http.Request) (*http.Response, error) {
			seenBody, _ = io.ReadAll(r.Body)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"model":"gemma-4-e4b-it","choices":[{"message":{"content":"heard tone"}}]}`)),
			}, nil
		},
	}
	if _, err := oai.Next([]Message{{Role: "user", Text: "Listen", Parts: gemmaParts}}); err != nil {
		t.Fatalf("OpenAIModel.Next with audio failed: %v", err)
	}
	var payload struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(seenBody, &payload); err != nil {
		t.Fatal(err)
	}
	userParts, ok := payload.Messages[1].Content.([]any)
	if !ok || len(userParts) != 2 {
		t.Fatalf("expected text + input_audio parts, got %#v", payload.Messages[1].Content)
	}
	audioObj, _ := userParts[1].(map[string]any)
	ia, _ := audioObj["input_audio"].(map[string]any)
	if audioObj["type"] != "input_audio" || ia["format"] != "wav" {
		t.Fatalf("unexpected OpenAI input_audio payload: %#v", audioObj)
	}
	decoded, err := base64.StdEncoding.DecodeString(ia["data"].(string))
	if err != nil || len(decoded) < 44 || string(decoded[:4]) != "RIFF" {
		t.Fatalf("input_audio base64 did not decode to RIFF WAV")
	}

	// 3. Anthropic wire (text/image-only): automatic local STT transcription fallback!
	anthParts, err := AdaptPartsForWire("anthropic", "claude-sonnet-4-6", []ContentPart{audioPart}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(anthParts) != 1 || anthParts[0].Type != "text" {
		t.Fatalf("expected STT text part on anthropic, got %+v", anthParts)
	}
	if !strings.Contains(anthParts[0].Text, "[Audio transcript (00:02): remember to pick up milk after work]") {
		t.Fatalf("unexpected anthropic transcript part: %q", anthParts[0].Text)
	}

	// 4. Vision-only local VLM (llama-3.2-11b-vision): automatic local STT fallback!
	llamaParts, err := AdaptPartsForWire("openai", "llama-3.2-11b-vision", []ContentPart{audioPart}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(llamaParts) != 1 || llamaParts[0].Type != "text" || !strings.Contains(llamaParts[0].Text, "remember to pick up milk") {
		t.Fatalf("expected STT fallback on llama-3.2-11b-vision, got %+v", llamaParts)
	}

	// 5. Missing STT binary: clean graceful fallback note without error!
	absentOpts := MediaAdaptOptions{
		MediaDir: mediaDir,
		Transcriber: LocalCLITranscriber{
			LookPath: func(string) (string, error) { return "", exec.ErrNotFound },
			CacheDir: t.TempDir(),
		},
	}
	fallbackParts, err := AdaptPartsForWire("anthropic", "claude-sonnet-4-6", []ContentPart{audioPart}, absentOpts)
	if err != nil {
		t.Fatalf("expected graceful fallback, got error: %v", err)
	}
	if len(fallbackParts) != 1 || !strings.Contains(fallbackParts[0].Text, "local STT unavailable") {
		t.Fatalf("unexpected fallback note: %+v", fallbackParts)
	}
}

func TestAdaptPartsVideoStoryboardDefaultAndRawVideoOnGemini(t *testing.T) {
	mediaDir := t.TempDir()
	workDir := t.TempDir()
	mp4Path := generateTestMP4(t, workDir, "clip.mp4", 2, true)
	vidPart, err := ResolveAttachment(mediaDir, mp4Path)
	if err != nil {
		t.Fatal(err)
	}

	stubSTT := AudioTranscriberFunc(func(ctx context.Context, path string) (string, string, error) {
		return "parakeet-cli", "video narration test", nil
	})

	// Default mode on Anthropic/Gemini extracts 3x3 storyboard PNGs + transcript!
	adapted, err := AdaptPartsForWire("anthropic", "claude-sonnet-4-6", []ContentPart{vidPart}, MediaAdaptOptions{
		MediaDir:    mediaDir,
		Transcriber: stubSTT,
	})
	if err != nil {
		t.Fatalf("video adapt failed: %v", err)
	}
	if len(adapted) < 2 || adapted[0].Type != "text" || adapted[1].Type != "image" {
		t.Fatalf("expected [text header+transcript, image storyboard...], got %+v", adapted)
	}
	if !strings.Contains(adapted[0].Text, "video narration test") {
		t.Fatalf("expected transcript in adapted header: %q", adapted[0].Text)
	}

	// RawVideo on Gemini passes the video part directly.
	rawGem, err := AdaptPartsForWire("gemini", "gemini-2.5-flash", []ContentPart{vidPart}, MediaAdaptOptions{
		MediaDir: mediaDir,
		RawVideo: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rawGem) != 1 || rawGem[0].Type != "video" {
		t.Fatalf("expected raw video pass-through on gemini with RawVideo=true, got %+v", rawGem)
	}
}
