package sprig

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 180, G: 90, B: 45, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestWebP() []byte {
	// Minimal valid lossless WebP (RIFF + WEBP + VP8L chunk, 1x1).
	vp8l := []byte{0x2f, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	var body bytes.Buffer
	body.WriteString("WEBP")
	body.WriteString("VP8L")
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(len(vp8l)))
	body.Write(sz[:])
	body.Write(vp8l)
	out := make([]byte, 8+body.Len())
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(body.Len()))
	copy(out[8:], body.Bytes())
	return out
}

func makeTestOGG() []byte {
	// Valid OggS capture pattern + minimal header bytes.
	return append([]byte("OggS"), make([]byte, 24)...)
}

func makeTestMP3() []byte {
	// Valid ID3v2 header + MPEG frame sync bytes.
	return append([]byte("ID3\x03\x00\x00\x00\x00\x00\x00\xff\xfb\x90\x00"), make([]byte, 16)...)
}

func makeTestM4A() []byte {
	// Valid ISO BMFF ftyp box with M4A brand.
	b := []byte{
		0x00, 0x00, 0x00, 0x18,
		'f', 't', 'y', 'p',
		'M', '4', 'A', ' ',
		0x00, 0x00, 0x00, 0x00,
		'M', '4', 'A', ' ',
		'i', 's', 'o', 'm',
	}
	return b
}

func TestGeminiWireDefaultModelGemini4NeonAndThinkingLevels(t *testing.T) {
	if DefaultGeminiModel != "gemini-4-neon" {
		t.Fatalf("DefaultGeminiModel = %q, want gemini-4-neon", DefaultGeminiModel)
	}
	if DefaultGeminiThinkingLevel != "high" {
		t.Fatalf("DefaultGeminiThinkingLevel = %q, want high", DefaultGeminiThinkingLevel)
	}

	var mu sync.Mutex
	var seenPaths []string
	var seenThinking []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			GenerationConfig struct {
				ThinkingConfig struct {
					ThinkingLevel string `json:"thinkingLevel"`
				} `json:"thinkingConfig"`
			} `json:"generationConfig"`
		}
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		seenPaths = append(seenPaths, r.URL.Path)
		seenThinking = append(seenThinking, payload.GenerationConfig.ThinkingConfig.ThinkingLevel)
		mu.Unlock()

		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{
			"modelVersion": "gemini-4-neon",
			"candidates": [{
				"content": {
					"role": "model",
					"parts": [
						{"text": "INTERNAL CHAIN OF THOUGHT MUST NOT LEAK", "thought": true},
						{"text": "Verified Gemini-4-Neon answer."}
					]
				}
			}],
			"usageMetadata": {
				"promptTokenCount": 1200,
				"cachedContentTokenCount": 900,
				"candidatesTokenCount": 42,
				"thoughtsTokenCount": 310
			}
		}`))
	}))
	defer srv.Close()

	cli := &CLI{Version: "test", NewModel: DefaultNewModel}

	for _, lvl := range []string{"", "low", "medium", "high", "xhigh"} {
		args := []string{
			"--warden=off", "--tools", "none",
			"--wire", "gemini", "--base-url", srv.URL,
			"--json",
		}
		if lvl != "" {
			args = append(args, "--thinking-level", lvl)
		}
		args = append(args, "hello neon")

		var out, errb bytes.Buffer
		code := cli.Run(args, strings.NewReader(""), &out, &errb)
		if code != 0 {
			t.Fatalf("level=%q exit=%d stderr=%s", lvl, code, errb.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatalf("invalid json output: %v (%s)", err, out.String())
		}
		if doc["answer"] != "Verified Gemini-4-Neon answer." {
			t.Fatalf("unexpected answer (thought leaked?): %q", doc["answer"])
		}
		if doc["model"] != "gemini-4-neon" || doc["wire"] != "gemini" || doc["dry_run"] != false {
			t.Fatalf("unexpected metadata: %+v", doc)
		}
		wantLvl := lvl
		if wantLvl == "" {
			wantLvl = "high"
		}
		if doc["thinking_level"] != wantLvl {
			t.Fatalf("thinking_level=%v, want %q", doc["thinking_level"], wantLvl)
		}
		usage := doc["usage"].(map[string]any)
		if usage["input_tokens"] != float64(300) ||
			usage["cache_read_input_tokens"] != float64(900) ||
			usage["output_tokens"] != float64(42) ||
			usage["thought_tokens"] != float64(310) ||
			usage["context_ceiling"] != float64(DefaultGeminiContextCeiling) {
			t.Fatalf("unexpected usage accounting: %+v", usage)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	wantLevels := []string{"high", "low", "medium", "high", "xhigh"}
	for i, want := range wantLevels {
		if seenThinking[i] != want {
			t.Fatalf("call %d thinkingLevel=%q, want %q", i, seenThinking[i], want)
		}
		if !strings.HasSuffix(seenPaths[i], "/v1beta/models/gemini-4-neon:generateContent") {
			t.Fatalf("call %d path=%q", i, seenPaths[i])
		}
	}

	// Invalid thinking level must exit 2 cleanly.
	var out, errb bytes.Buffer
	code := cli.Run([]string{"--wire", "gemini", "--dry-run", "--thinking-level", "ultra", "hi"}, strings.NewReader(""), &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "--thinking-level") {
		t.Fatalf("expected exit 2 for invalid thinking level, got code=%d err=%q", code, errb.String())
	}

	// Negative thoughtsTokenCount must fail closed in the agent loop.
	negMsg, err := parseGeminiResponse([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":-3}}`), "gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	agent := &Agent{Model: &scriptModel{turns: []Message{negMsg}}, Exec: NewExecutor(DefaultTools(), AllowAll{}), MaxTurns: 2}
	if _, err := agent.Run("check"); err == nil || !strings.Contains(err.Error(), "negative token count") {
		t.Fatalf("expected negative thoughts token refusal, got %v", err)
	}
}

func TestGeminiWireStreamingSSEAndToolCalls(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/v1beta/models/gemini-4-neon:streamGenerateContent") || r.URL.Query().Get("alt") != "sse" {
			t.Errorf("expected :streamGenerateContent?alt=sse, got %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("content-type", "text/event-stream")
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			_, _ = w.Write([]byte(
				"data: {\"modelVersion\":\"gemini-4-neon\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"thinking...\",\"thought\":true}]}}]}\n\n" +
					"data: {\"modelVersion\":\"gemini-4-neon\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"id\":\"fc_stream_1\",\"name\":\"read\",\"args\":{\"path\":\"sample.txt\"}}}]}}],\"usageMetadata\":{\"promptTokenCount\":500,\"candidatesTokenCount\":12,\"thoughtsTokenCount\":80}}\n\n",
			))
			return
		}
		_, _ = w.Write([]byte(
			"data: {\"modelVersion\":\"gemini-4-neon\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Streamed \"}]}}]}\n\n" +
				"data: {\"modelVersion\":\"gemini-4-neon\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"answer ok.\"}]}}],\"usageMetadata\":{\"promptTokenCount\":600,\"cachedContentTokenCount\":500,\"candidatesTokenCount\":10,\"thoughtsTokenCount\":40}}\n\n",
		))
	}))
	defer srv.Close()

	gem, err := NewGeminiModel("test-key", true, srv.URL, "gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	gem.Stream = true
	gem.Tools = []string{"read"}
	var deltas []string
	gem.OnTextDelta = func(d string) { deltas = append(deltas, d) }

	exec := NewExecutor(map[string]Tool{"read": stubFuncTool{name: "read", out: "file-body"}}, AllowAll{})
	agent := &Agent{Model: gem, Exec: exec, MaxTurns: 4}
	ans, err := agent.Run("stream test")
	if err != nil {
		t.Fatalf("streaming run failed: %v", err)
	}
	if ans != "Streamed answer ok." {
		t.Fatalf("unexpected streamed answer: %q", ans)
	}
	if strings.Join(deltas, "") != "Streamed answer ok." || len(deltas) != 2 {
		t.Fatalf("unexpected OnTextDelta chunks: %#v", deltas)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("expected 2 streaming calls, got %d", calls)
	}
	lastUsage := agent.History[len(agent.History)-1].Usage
	if lastUsage.Fresh != 100 || lastUsage.CacheRead != 500 || lastUsage.Out != 10 || lastUsage.Thoughts != 40 {
		t.Fatalf("unexpected streamed usage: %+v", lastUsage)
	}
}

func TestGeminiWireCachedContentAndPrefixStability(t *testing.T) {
	var mu sync.Mutex
	var seenCached []string
	var turn int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		mu.Lock()
		cc, _ := decoded["cachedContent"].(string)
		seenCached = append(seenCached, cc)
		mu.Unlock()

		n := atomic.AddInt32(&turn, 1)
		w.Header().Set("content-type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{
				"modelVersion": "gemini-4-neon",
				"candidates": [{"content": {"role": "model", "parts": [{"functionCall": {"name": "read", "args": {"path": "x"}}}]}}],
				"usageMetadata": {"promptTokenCount": 1000, "cachedContentTokenCount": 880, "candidatesTokenCount": 15, "thoughtsTokenCount": 50}
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"modelVersion": "gemini-4-neon",
			"candidates": [{"content": {"role": "model", "parts": [{"text": "cache stable"}]}}],
			"usageMetadata": {"promptTokenCount": 1100, "cachedContentTokenCount": 965, "candidatesTokenCount": 12, "thoughtsTokenCount": 30}
		}`))
	}))
	defer srv.Close()

	gem, err := NewGeminiModel("k", true, srv.URL, "gemini-4-neon")
	if err != nil {
		t.Fatal(err)
	}
	gem.Tools = []string{"read"}
	gem.CachedContent = "cachedContents/neon-prefix-42"
	gem.StrictPrefixAssert = true

	agent := &Agent{
		Model:    gem,
		Exec:     NewExecutor(map[string]Tool{"read": stubFuncTool{name: "read", out: "ok"}}, AllowAll{}),
		MaxTurns: 4,
	}
	ans, err := agent.Run("check prefix cache")
	if err != nil || ans != "cache stable" {
		t.Fatalf("ans=%q err=%v", ans, err)
	}
	tel := gem.PrefixTelemetry()
	if tel.PrefixCacheDrifts != 0 || tel.PrefixCacheHits != 1 || tel.HitRatePct() != 100.0 {
		t.Fatalf("unexpected prefix telemetry: %+v", tel)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenCached) != 2 || seenCached[0] != "cachedContents/neon-prefix-42" || seenCached[1] != "cachedContents/neon-prefix-42" {
		t.Fatalf("expected cachedContent handle on all turns, got %+v", seenCached)
	}
}

func TestGeminiWireMultimodalAllFormatsAttachAndAttachB64(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)
	work := t.TempDir()

	// File attachments: PNG, JPEG, WAV, M4A.
	pngPath := filepath.Join(work, "shot.png")
	if err := os.WriteFile(pngPath, makeSprigTestPNG(t, 16, 12), 0o600); err != nil {
		t.Fatal(err)
	}
	jpgPath := filepath.Join(work, "photo.jpg")
	if err := os.WriteFile(jpgPath, makeTestJPEG(t, 16, 12), 0o600); err != nil {
		t.Fatal(err)
	}
	wavPath := generateTestWAV(t, work, "memo.wav", 1)
	m4aPath := filepath.Join(work, "voice.m4a")
	if err := os.WriteFile(m4aPath, makeTestM4A(), 0o600); err != nil {
		t.Fatal(err)
	}

	// Base64 inline attachments: WebP, OGG, MP3 (plus Data URI form for MP3).
	webpSpec := "image/webp:" + base64.StdEncoding.EncodeToString(makeTestWebP())
	oggSpec := "audio/ogg:" + base64.StdEncoding.EncodeToString(makeTestOGG())
	mp3DataURI := "data:audio/mp3;base64," + base64.StdEncoding.EncodeToString(makeTestMP3())

	var seenMIMEs []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Contents []struct {
				Parts []struct {
					InlineData *struct {
						MIMEType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("bad request JSON: %v", err)
		}
		mu.Lock()
		for _, p := range payload.Contents[0].Parts {
			if p.InlineData != nil {
				if raw, decErr := base64.StdEncoding.DecodeString(p.InlineData.Data); decErr != nil || len(raw) == 0 {
					t.Errorf("invalid base64 for %s", p.InlineData.MIMEType)
				}
				seenMIMEs = append(seenMIMEs, p.InlineData.MIMEType)
			}
		}
		mu.Unlock()
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"modelVersion":"gemini-4-neon","candidates":[{"content":{"role":"model","parts":[{"text":"all 7 multimodal parts received"}]}}]}`))
	}))
	defer srv.Close()

	cli := &CLI{Version: "test", NewModel: DefaultNewModel}
	var out, errb bytes.Buffer
	code := cli.Run([]string{
		"--warden=off", "--tools", "none",
		"--wire", "gemini", "--base-url", srv.URL,
		"--attach", pngPath,
		"--attach", jpgPath,
		"--attach", wavPath,
		"--attach", m4aPath,
		"--attach-b64", webpSpec,
		"--attach-b64", oggSpec,
		"--attach-b64", mp3DataURI,
		"inspect all media",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errb.String())
	}
	if strings.TrimSpace(out.String()) != "all 7 multimodal parts received" {
		t.Fatalf("unexpected stdout: %q", out.String())
	}

	mu.Lock()
	defer mu.Unlock()
	wantMIMEs := []string{
		"image/png", "image/jpeg", "audio/wav", "audio/m4a",
		"image/webp", "audio/ogg", "audio/mp3",
	}
	if len(seenMIMEs) != len(wantMIMEs) {
		t.Fatalf("got %d inlineData parts (%v), want %d (%v)", len(seenMIMEs), seenMIMEs, len(wantMIMEs), wantMIMEs)
	}
	for i, want := range wantMIMEs {
		if seenMIMEs[i] != want {
			t.Fatalf("part %d mime=%q, want %q (all=%v)", i, seenMIMEs[i], want, seenMIMEs)
		}
	}
}

func TestGeminiWireToolRoundTripBehindWardenAndSecretScrub(t *testing.T) {
	const secretKey = "AIzaSy-SUPER-SECRET-NEON-KEY-987654"
	t.Setenv("GEMINI_API_KEY", secretKey)
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	work := t.TempDir()
	envDumpFile := filepath.Join(work, "child_env.txt")
	forbiddenMarker := filepath.Join(work, "must_not_exist.txt")

	var turn int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != secretKey {
			t.Errorf("expected x-goog-api-key header, got %q", r.Header.Get("x-goog-api-key"))
		}
		if strings.Contains(r.URL.RawQuery, secretKey) {
			t.Errorf("API key leaked in query string")
		}
		n := atomic.AddInt32(&turn, 1)
		w.Header().Set("content-type", "application/json")
		switch n {
		case 1:
			// Allowed bash call that inspects child env to prove GEMINI_API_KEY is scrubbed.
			cmd := "env > " + envDumpFile + " && echo env-checked"
			resp, _ := json.Marshal(map[string]any{
				"modelVersion": "gemini-4-neon",
				"candidates": []map[string]any{{
					"content": map[string]any{
						"role": "model",
						"parts": []map[string]any{{
							"functionCall": map[string]any{
								"id":   "fc_env_1",
								"name": "bash",
								"args": map[string]any{"cmd": cmd},
							},
						}},
					},
				}},
				"usageMetadata": map[string]any{"promptTokenCount": 400, "candidatesTokenCount": 20, "thoughtsTokenCount": 60},
			})
			_, _ = w.Write(resp)
		case 2:
			// Denied bash call (warden blocks "FORBIDDEN").
			cmd := "echo FORBIDDEN > " + forbiddenMarker
			resp, _ := json.Marshal(map[string]any{
				"modelVersion": "gemini-4-neon",
				"candidates": []map[string]any{{
					"content": map[string]any{
						"role": "model",
						"parts": []map[string]any{{
							"functionCall": map[string]any{
								"id":   "fc_deny_2",
								"name": "bash",
								"args": map[string]any{"cmd": cmd},
							},
						}},
					},
				}},
				"usageMetadata": map[string]any{"promptTokenCount": 520, "cachedContentTokenCount": 380, "candidatesTokenCount": 18, "thoughtsTokenCount": 40},
			})
			_, _ = w.Write(resp)
		default:
			_, _ = w.Write([]byte(`{
				"modelVersion": "gemini-4-neon",
				"candidates": [{"content": {"role": "model", "parts": [{"text": "Env verified clean; forbidden command was blocked by warden."}]}}],
				"usageMetadata": {"promptTokenCount": 600, "cachedContentTokenCount": 480, "candidatesTokenCount": 20, "thoughtsTokenCount": 30}
			}`))
		}
	}))
	defer srv.Close()

	// Warden allows normal commands and fails closed on "FORBIDDEN", also asserts GEMINI_API_KEY is absent from warden env!
	wardenBin := stub(t, `
if [ -n "$GEMINI_API_KEY" ]; then
  echo "openDaisugi warden: DENIED - GEMINI_API_KEY leaked into warden" 1>&2
  exit 2
fi
body=$(cat)
case "$body" in
  *FORBIDDEN*)
    echo "openDaisugi warden: DENIED - forbidden command" 1>&2
    exit 2
    ;;
esac
exit 0
`)

	// Pass key via --key-fd? Here we test explicit key env discovery by setting GEMINI_BASE_URL?
	// With custom --base-url, DefaultNewModel only reads GEMINI_API_KEY for default base,
	// so pass key via a real pipe fd (--key-fd) or verify GeminiModel directly; let's use a real pipe for --key-fd!
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw.WriteString(secretKey + "\n")
	_ = pw.Close()
	defer pr.Close()

	cli := &CLI{Version: "test", NewModel: DefaultNewModel}
	var out, errb bytes.Buffer
	code := cli.Run([]string{
		"--wire", "gemini",
		"--base-url", srv.URL,
		"--key-fd", itoa(int(pr.Fd())),
		"--warden-cmd", wardenBin,
		"--tools", "bash",
		"--json",
		"run env check and forbidden test",
	}, strings.NewReader(""), &out, &errb)

	// Exit code 3 because warden denied turn 2!
	if code != 3 {
		t.Fatalf("expected exit 3 on warden denial, got %d stdout=%s stderr=%s", code, out.String(), errb.String())
	}

	// Verify child bash process did NOT inherit GEMINI_API_KEY!
	childEnvBytes, err := os.ReadFile(envDumpFile)
	if err != nil {
		t.Fatalf("allowed bash tool did not run: %v", err)
	}
	if strings.Contains(string(childEnvBytes), secretKey) || strings.Contains(string(childEnvBytes), "GEMINI_API_KEY=") {
		t.Fatalf("GEMINI_API_KEY leaked into child bash env:\n%s", string(childEnvBytes))
	}

	// Verify denied bash tool NEVER executed!
	if _, err := os.Stat(forbiddenMarker); err == nil {
		t.Fatalf("warden-denied command executed and created %s", forbiddenMarker)
	}

	// Verify JSON output includes warden summary (checks=2, denies=1, verdict=deny).
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("bad JSON output: %v (%s)", err, out.String())
	}
	wardenObj := doc["warden"].(map[string]any)
	if wardenObj["verdict"] != "deny" || wardenObj["checks"] != float64(2) || wardenObj["denies"] != float64(1) {
		t.Fatalf("unexpected warden JSON summary: %+v", wardenObj)
	}
}

func TestGeminiWireLazySkillsViaSkillDirAndHooksConfig(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("GEMINI_API_KEY", "AIzaSy-HOOK-SCRUB-CHECK-111")

	skillsDir := t.TempDir()
	const lazyBodyMarker = "SECRET_LAZY_PROCEDURE_STEP_999"
	writeSkillFile(t, skillsDir, "neon-audit", "---\nname: neon-audit\ndescription: Run neon audit checklist.\n---\n# Neon Audit\n"+lazyBodyMarker+"\n")

	work := t.TempDir()
	postLog := filepath.Join(work, "post_receipts.log")
	blockedFile := filepath.Join(work, "blocked.txt")
	allowedFile := filepath.Join(work, "allowed.txt")

	// Pre-tool hook denies writes to "blocked.txt" (exit 2) and checks GEMINI_API_KEY is scrubbed.
	preHookBin := stub(t, `
if [ -n "$GEMINI_API_KEY" ]; then
  echo '{"verdict":"deny","reason":"GEMINI_API_KEY leaked to pre_tool hook"}'
  exit 2
fi
body=$(cat)
case "$body" in
  *blocked.txt*)
    echo '{"verdict":"deny","reason":"ownership fence blocked write to blocked.txt"}'
    exit 2
    ;;
esac
echo '{"verdict":"allow"}'
exit 0
`)
	postHookBin := stub(t, `
body=$(cat)
echo "$body" >> `+postLog+`
exit 0
`)
	// Nested hooks.json format matching skills/daisugi-swarm/hooks.json!
	hooksPath := filepath.Join(work, "hooks.json")
	hooksCfg := map[string]any{
		"version":     1,
		"name":        "test-neon-hooks",
		"fail_closed": true,
		"hooks": map[string]any{
			"pre_tool": []map[string]any{{
				"id":             "ownership_fence",
				"match_tools":    []string{"write", "Write"},
				"command":        []string{preHookBin},
				"timeout_ms":     3000,
				"deny_exit_code": 2,
			}},
			"post_tool": []map[string]any{{
				"id":          "receipt_log",
				"match_tools": []string{"*"},
				"command":     []string{postHookBin},
				"timeout_ms":  3000,
			}},
		},
	}
	rawHooks, _ := json.Marshal(hooksCfg)
	if err := os.WriteFile(hooksPath, rawHooks, 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var seenSystem string
	var seenSkillBody bool
	var turn int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded struct {
			SystemInstruction struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"systemInstruction"`
		}
		_ = json.Unmarshal(body, &decoded)
		mu.Lock()
		if len(decoded.SystemInstruction.Parts) > 0 {
			seenSystem = decoded.SystemInstruction.Parts[0].Text
		}
		if strings.Contains(string(body), lazyBodyMarker) {
			seenSkillBody = true
		}
		mu.Unlock()

		n := atomic.AddInt32(&turn, 1)
		w.Header().Set("content-type", "application/json")
		switch n {
		case 1:
			// Pull skill lazily via read_skill.
			_, _ = w.Write([]byte(`{"modelVersion":"gemini-4-neon","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"s1","name":"read_skill","args":{"name":"neon-audit"}}}]}}],"usageMetadata":{"promptTokenCount":500,"candidatesTokenCount":12,"thoughtsTokenCount":50}}`))
		case 2:
			// Write allowed file.
			resp, _ := json.Marshal(map[string]any{
				"modelVersion": "gemini-4-neon",
				"candidates": []map[string]any{{
					"content": map[string]any{
						"role": "model",
						"parts": []map[string]any{{
							"functionCall": map[string]any{
								"id":   "w1",
								"name": "write",
								"args": map[string]any{"path": allowedFile, "content": "allowed-ok"},
							},
						}},
					},
				}},
			})
			_, _ = w.Write(resp)
		case 3:
			// Attempt blocked file (must be denied by pre_tool hook!).
			resp, _ := json.Marshal(map[string]any{
				"modelVersion": "gemini-4-neon",
				"candidates": []map[string]any{{
					"content": map[string]any{
						"role": "model",
						"parts": []map[string]any{{
							"functionCall": map[string]any{
								"id":   "w2",
								"name": "write",
								"args": map[string]any{"path": blockedFile, "content": "nope"},
							},
						}},
					},
				}},
			})
			_, _ = w.Write(resp)
		default:
			_, _ = w.Write([]byte(`{"modelVersion":"gemini-4-neon","candidates":[{"content":{"role":"model","parts":[{"text":"Skill loaded, allowed write succeeded, blocked write denied by hook."}]}}]}`))
		}
	}))
	defer srv.Close()

	allowWarden := stub(t, `exit 0`)
	cli := &CLI{Version: "test", NewModel: DefaultNewModel}
	var out, errb bytes.Buffer
	code := cli.Run([]string{
		"--wire", "gemini",
		"--base-url", srv.URL,
		"--warden-cmd", allowWarden,
		"--tools", "read,write",
		"--skill-dir", skillsDir,
		"--hooks-config", hooksPath,
		"--json",
		"run neon-audit skill and writes",
	}, strings.NewReader(""), &out, &errb)
	if code != 3 {
		t.Fatalf("expected exit 3 after pre_tool hook denial, got %d stdout=%s stderr=%s", code, out.String(), errb.String())
	}

	mu.Lock()
	sys := seenSystem
	gotBody := seenSkillBody
	mu.Unlock()

	if !strings.Contains(sys, "neon-audit: Run neon audit checklist.") {
		t.Fatalf("systemInstruction missing lazy skill index entry: %q", sys)
	}
	if strings.Contains(sys, lazyBodyMarker) {
		t.Fatalf("systemInstruction must NOT inline full SKILL.md body!")
	}
	if !gotBody {
		t.Fatalf("full SKILL.md body was never pulled on demand into functionResponse")
	}

	// Allowed file exists; blocked file does NOT exist.
	gotAllowed, err := os.ReadFile(allowedFile)
	if err != nil || string(gotAllowed) != "allowed-ok" {
		t.Fatalf("allowed write failed: %q err=%v", string(gotAllowed), err)
	}
	if _, err := os.Stat(blockedFile); err == nil {
		t.Fatalf("pre_tool hook failed to block write to %s", blockedFile)
	}

	// Post-tool hook logged receipts for read_skill and allowed write.
	postRaw, err := os.ReadFile(postLog)
	if err != nil || !strings.Contains(string(postRaw), `"tool_name":"read_skill"`) || !strings.Contains(string(postRaw), `"tool_name":"write"`) {
		t.Fatalf("post_tool receipts missing: %q err=%v", string(postRaw), err)
	}

	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	receipts, _ := doc["hook_receipts"].([]any)
	if len(receipts) < 3 {
		t.Fatalf("expected >= 3 hook receipts in JSON output, got %+v", receipts)
	}
}

func TestGeminiWireContextCeilingWireModelAwareAndSoftCompact(t *testing.T) {
	t.Setenv(ContextCeilingEnv, "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	// 1. Verify wire/model-aware defaults per #325/#328.
	if got := DefaultContextCeilingFor("gemini", "gemini-4-neon"); got != 1_000_000 {
		t.Fatalf("gemini-4-neon default ceiling = %d, want 1000000", got)
	}
	if got := DefaultContextCeilingFor("anthropic", "claude-sonnet-4-6"); got != 180_000 {
		t.Fatalf("anthropic default ceiling = %d, want 180000", got)
	}

	// 2. Verify gemini-4-neon runs past 250k tokens with NO 150k cap, while
	//    --soft-compact-tokens 200000 emits a non-blocking advisory event!
	var turn int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&turn, 1)
		w.Header().Set("content-type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{
				"modelVersion": "gemini-4-neon",
				"candidates": [{"content": {"role": "model", "parts": [{"functionCall": {"name": "read", "args": {"path": "go.mod"}}}]}}],
				"usageMetadata": {"promptTokenCount": 250000, "cachedContentTokenCount": 210000, "candidatesTokenCount": 40, "thoughtsTokenCount": 120}
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"modelVersion": "gemini-4-neon",
			"candidates": [{"content": {"role": "model", "parts": [{"text": "Completed at 260k tokens smoothly under 1M ceiling."}]}}],
			"usageMetadata": {"promptTokenCount": 260000, "cachedContentTokenCount": 240000, "candidatesTokenCount": 30, "thoughtsTokenCount": 80}
		}`))
	}))
	defer srv.Close()

	cli := &CLI{Version: "test", NewModel: DefaultNewModel}
	var out, errb bytes.Buffer
	code := cli.Run([]string{
		"--warden=off", "--tools", "read",
		"--wire", "gemini", "--base-url", srv.URL,
		"--soft-compact-tokens", "200000",
		"--json",
		"read go.mod",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("gemini 1M run should NOT be capped at 250k; exit=%d err=%s", code, errb.String())
	}
	if !strings.Contains(errb.String(), `"event":"soft_compact_advisory"`) {
		t.Fatalf("expected soft_compact_advisory event on stderr, got %q", errb.String())
	}

	// 3. Explicit --max-context-tokens 2000 warns at 80% (1600) and halts at 100% (2000).
	atomic.StoreInt32(&turn, 0)
	capSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&turn, 1)
		w.Header().Set("content-type", "application/json")
		switch n {
		case 1:
			_, _ = w.Write([]byte(`{
				"modelVersion": "gemini-4-neon",
				"candidates": [{"content": {"role": "model", "parts": [{"functionCall": {"name": "read", "args": {"path": "go.mod"}}}]}}],
				"usageMetadata": {"promptTokenCount": 1650, "cachedContentTokenCount": 1200, "candidatesTokenCount": 20}
			}`))
		case 2:
			_, _ = w.Write([]byte(`{
				"modelVersion": "gemini-4-neon",
				"candidates": [{"content": {"role": "model", "parts": [{"functionCall": {"name": "read", "args": {"path": "go.mod"}}}]}}],
				"usageMetadata": {"promptTokenCount": 2050, "cachedContentTokenCount": 1800, "candidatesTokenCount": 20}
			}`))
		default:
			t.Errorf("turn 3 must never be called after hitting --max-context-tokens 2000")
			_, _ = w.Write([]byte(`{"modelVersion":"gemini-4-neon","candidates":[{"content":{"role":"model","parts":[{"text":"should not happen"}]}}]}`))
		}
	}))
	defer capSrv.Close()

	out.Reset()
	errb.Reset()
	code = cli.Run([]string{
		"--warden=off", "--tools", "read",
		"--wire", "gemini", "--base-url", capSrv.URL,
		"--max-context-tokens", "2000",
		"loop until ceiling",
	}, strings.NewReader(""), &out, &errb)
	if code != 1 {
		t.Fatalf("expected exit 1 at --max-context-tokens 2000, got %d stderr=%q", code, errb.String())
	}
	if !strings.Contains(errb.String(), `"event":"context_warning"`) || !strings.Contains(errb.String(), `"event":"context_ceiling"`) {
		t.Fatalf("expected context_warning and context_ceiling events, got %q", errb.String())
	}
}

func TestGeminiWireOfflineDryRunEndToEnd(t *testing.T) {
	// Zero API key, zero network!
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("OPENDAISUGI_MEDIA_DIR", t.TempDir())

	skillsDir := t.TempDir()
	writeSkillFile(t, skillsDir, "dryrun-skill", "---\nname: dryrun-skill\ndescription: Offline sandbox verification checklist.\n---\n# Dryrun Skill\nVerify all checks pass.\n")

	pngB64 := "image/png:" + base64.StdEncoding.EncodeToString(makeSprigTestPNG(t, 12, 12))
	oggB64 := "audio/ogg:" + base64.StdEncoding.EncodeToString(makeTestOGG())
	allowWarden := stub(t, `exit 0`)

	cli := &CLI{Version: "test", NewModel: DefaultNewModel}

	// 1. Standard offline --dry-run (non-streaming) with lazy skill + bash + multimodal + Warden allow.
	var out, errb bytes.Buffer
	code := cli.Run([]string{
		"--wire", "gemini",
		"--dry-run",
		"--thinking-level", "xhigh",
		"--skill-dir", skillsDir,
		"--attach-b64", pngB64,
		"--attach-b64", oggB64,
		"--warden-cmd", allowWarden,
		"--json",
		"verify dryrun-skill and attachments",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("dry-run exit=%d stdout=%s stderr=%s", code, out.String(), errb.String())
	}

	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("dry-run bad JSON: %v (%s)", err, out.String())
	}
	if doc["wire"] != "gemini" || doc["model"] != "gemini-4-neon" || doc["thinking_level"] != "xhigh" || doc["dry_run"] != true {
		t.Fatalf("unexpected dry-run envelope: %+v", doc)
	}
	ans, _ := doc["answer"].(string)
	for _, want := range []string{"gemini-4-neon", "thinking_level=xhigh", "image/png", "audio/ogg", "read_skill=", "bash=sprig-dry-run-ok"} {
		if !strings.Contains(ans, want) {
			t.Fatalf("dry-run answer missing %q: %q", want, ans)
		}
	}
	usage := doc["usage"].(map[string]any)
	if usage["context_ceiling"] != float64(1_000_000) ||
		usage["thought_tokens"].(float64) <= 0 ||
		usage["cache_read_input_tokens"].(float64) <= 0 {
		t.Fatalf("unexpected dry-run usage: %+v", usage)
	}
	wardenObj := doc["warden"].(map[string]any)
	if wardenObj["verdict"] != "allow" || wardenObj["checks"].(float64) < 2 || wardenObj["denies"] != float64(0) {
		t.Fatalf("unexpected dry-run warden summary: %+v", wardenObj)
	}
	trace, _ := doc["trace"].([]any)
	if len(trace) < 4 {
		t.Fatalf("expected multi-turn trace (>=4 entries), got %d", len(trace))
	}

	// 2. Streaming offline --dry-run --stream works identically with SSE chunk parsing!
	out.Reset()
	errb.Reset()
	code = cli.Run([]string{
		"--dry-run", "--stream",
		"--warden-cmd", allowWarden,
		"--json",
		"stream dry-run check",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("dry-run --stream exit=%d stderr=%s", code, errb.String())
	}
	var streamDoc map[string]any
	if err := json.Unmarshal(out.Bytes(), &streamDoc); err != nil || streamDoc["dry_run"] != true || streamDoc["wire"] != "gemini" {
		t.Fatalf("unexpected stream dry-run json: %s", out.String())
	}

	// 3. Offline --dry-run with a DENY warden enforces fail-closed denial (exit 3)!
	denyWarden := stub(t, `echo 'openDaisugi warden: DENIED - sandbox policy' 1>&2; exit 2`)
	out.Reset()
	errb.Reset()
	code = cli.Run([]string{
		"--wire", "gemini",
		"--dry-run",
		"--warden-cmd", denyWarden,
		"--json",
		"attempt tool under deny warden",
	}, strings.NewReader(""), &out, &errb)
	if code != 3 {
		t.Fatalf("expected exit 3 when warden denies in --dry-run, got %d stdout=%s stderr=%s", code, out.String(), errb.String())
	}
	var denyDoc map[string]any
	if err := json.Unmarshal(out.Bytes(), &denyDoc); err != nil {
		t.Fatalf("bad deny JSON: %v", err)
	}
	denyWardenObj := denyDoc["warden"].(map[string]any)
	if denyWardenObj["verdict"] != "deny" || denyWardenObj["denies"].(float64) < 1 {
		t.Fatalf("expected warden deny in JSON, got %+v", denyWardenObj)
	}
}
