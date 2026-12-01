package sprig

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeSprigTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 39, G: 94, B: 82, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAttachFlagAndAnthropicVisionWire(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	pngPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(pngPath, makeSprigTestPNG(t, 24, 16), 0o600); err != nil {
		t.Fatal(err)
	}

	var seenBody []byte
	cli := &CLI{
		Version: "test",
		NewModel: func(o ModelOptions) (Model, error) {
			m := &APIModel{
				APIKey:  "sk-test",
				Model:   "claude-sonnet-4-6",
				BaseURL: "http://mock-anthropic",
				NoTools: true,
				httpDo: func(r *http.Request) (*http.Response, error) {
					seenBody, _ = io.ReadAll(r.Body)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"model":"claude-sonnet-4-6","content":[{"type":"text","text":"looks green"}]}`)),
					}, nil
				},
			}
			return m, nil
		},
	}

	var out, errb bytes.Buffer
	code := cli.Run([]string{"--warden=off", "--tools", "none", "--wire", "anthropic", "--attach", pngPath, "Describe screenshot"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("cli.Run exit %d: %s", code, errb.String())
	}
	if strings.TrimSpace(out.String()) != "looks green" {
		t.Fatalf("unexpected answer: %q", out.String())
	}

	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source *struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(seenBody, &req); err != nil {
		t.Fatalf("unmarshal anthropic body: %v", err)
	}
	if len(req.Messages) != 1 || len(req.Messages[0].Content) != 2 {
		t.Fatalf("expected 1 user message with 2 blocks (text+image), got %+v", req.Messages)
	}
	imgBlk := req.Messages[0].Content[1]
	if imgBlk.Type != "image" || imgBlk.Source == nil || imgBlk.Source.Type != "base64" || imgBlk.Source.MediaType != "image/png" || imgBlk.Source.Data == "" {
		t.Fatalf("invalid anthropic image block: %+v", imgBlk)
	}
	decoded, err := base64.StdEncoding.DecodeString(imgBlk.Source.Data)
	if err != nil || !bytes.HasPrefix(decoded, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("anthropic image base64 did not decode to PNG")
	}
}

func TestAttachMediaHandleAndOpenAIVisionWire(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	part, err := StoreMediaBytes(mediaDir, makeSprigTestPNG(t, 20, 20), "image/png", "clip.png")
	if err != nil {
		t.Fatal(err)
	}

	var seenBody []byte
	cli := &CLI{
		Version: "test",
		NewModel: func(o ModelOptions) (Model, error) {
			m := &OpenAIModel{
				Model:   "gemma-4-e4b-it",
				BaseURL: "http://127.0.0.1:11434/v1",
				NoTools: true,
				httpDo: func(r *http.Request) (*http.Response, error) {
					seenBody, _ = io.ReadAll(r.Body)
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"model":"gemma-4-e4b-it","choices":[{"message":{"content":"teal square"}}]}`)),
					}, nil
				},
			}
			return m, nil
		},
	}

	var out, errb bytes.Buffer
	code := cli.Run([]string{"--warden=off", "--tools", "none", "--wire", "openai", "--base-url", "http://127.0.0.1:11434/v1", "--model", "gemma-4-e4b-it", "--attach", part.MediaHandle, "What is shown?"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("cli.Run exit %d: %s", code, errb.String())
	}

	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(seenBody, &req); err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) < 2 {
		t.Fatalf("expected system+user messages, got %d", len(req.Messages))
	}
	parts, ok := req.Messages[1].Content.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("expected multipart content array, got %#v", req.Messages[1].Content)
	}
	imgPart, _ := parts[1].(map[string]any)
	imgURLObj, _ := imgPart["image_url"].(map[string]any)
	urlStr, _ := imgURLObj["url"].(string)
	if imgPart["type"] != "image_url" || !strings.HasPrefix(urlStr, "data:image/png;base64,") {
		t.Fatalf("unexpected openai image_url part: %#v", imgPart)
	}
}

type fakeMCPConn struct {
	result json.RawMessage
}

func (f fakeMCPConn) request(method string, params any) (json.RawMessage, error) {
	return f.result, nil
}

func (f fakeMCPConn) notify(method string, params any) error { return nil }

func (f fakeMCPConn) close() {}

func TestMCPImageToolResultPersistsToMediaStoreAndReachesWires(t *testing.T) {
	mediaDir := t.TempDir()
	t.Setenv("OPENDAISUGI_MEDIA_DIR", mediaDir)

	pngB64 := base64.StdEncoding.EncodeToString(makeSprigTestPNG(t, 12, 12))
	rawRes, _ := json.Marshal(map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": "Captured screenshot"},
			{"type": "image", "mimeType": "image/png", "data": pngB64},
		},
	})
	tool := &mcpTool{
		def:    MCPToolDef{Name: "mcp__browser__shot"},
		server: fakeMCPConn{result: rawRes},
		remote: "shot",
	}

	text, parts, err := tool.RunParts(map[string]any{})
	if err != nil {
		t.Fatalf("RunParts failed: %v", err)
	}
	if strings.Contains(text, "content left out") {
		t.Fatalf("MCP tool still stripped image content: %q", text)
	}
	if len(parts) != 1 || parts[0].Type != "image" || !strings.HasPrefix(parts[0].MediaHandle, MediaHandlePrefix) {
		t.Fatalf("expected 1 stored image ContentPart, got %+v", parts)
	}
	if _, err := os.Stat(parts[0].Path); err != nil {
		t.Fatalf("expected stored media file at %s: %v", parts[0].Path, err)
	}

	// Verify Anthropic tool_result encodes native image block.
	hist := []Message{
		{Role: "user", Text: "take shot"},
		{Role: "assistant", Calls: []ToolCall{{ID: "c0", Name: "mcp__browser__shot"}}},
		{Role: "tool", Text: text, Parts: parts},
	}
	anthMsgs := buildMessages(hist, false)
	if len(anthMsgs) != 3 || len(anthMsgs[2].Content) != 1 {
		t.Fatalf("unexpected anthropic tool_result messages: %+v", anthMsgs)
	}
	trBlocks, ok := anthMsgs[2].Content[0].Content.([]apiBlock)
	if !ok || len(trBlocks) != 2 || trBlocks[1].Type != "image" || trBlocks[1].Source == nil {
		t.Fatalf("expected anthropic tool_result with image block, got %#v", anthMsgs[2].Content[0].Content)
	}

	// Verify OpenAI wire forwards MCP image in follow-up image_url user message.
	oaiMsgs := openaiMessages(hist, "sys")
	if len(oaiMsgs) != 5 {
		t.Fatalf("expected 5 openai messages (sys,user,asst,tool,user-img), got %d", len(oaiMsgs))
	}
	lastContent, ok := oaiMsgs[4]["content"].([]map[string]any)
	if !ok || len(lastContent) != 2 || lastContent[1]["type"] != "image_url" {
		t.Fatalf("expected openai image_url message for MCP image, got %#v", oaiMsgs[4])
	}
}

func TestCLIOriginGuardBlocksAndUnlocks(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	cli := &CLI{
		Version: "test",
		NewModel: func(o ModelOptions) (Model, error) {
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "ok"}}}, nil
		},
	}

	var out, errb bytes.Buffer
	code := cli.Run([]string{"--warden=off", "--wire", "openai", "--base-url", "http://127.0.0.1:11434/v1", "--model", "qwen3-vl-8b", "hi"}, strings.NewReader(""), &out, &errb)
	if code == 0 || !strings.Contains(errb.String(), "OriginGuard") {
		t.Fatalf("expected CLI to block qwen3-vl-8b by default, code=%d err=%q", code, errb.String())
	}

	out.Reset()
	errb.Reset()
	code = cli.Run([]string{"--warden=off", "--wire", "openai", "--base-url", "http://127.0.0.1:11434/v1", "--model", "qwen3-vl-8b", "--allow-restricted-origin-weights", "hi"}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("expected --allow-restricted-origin-weights to unlock, code=%d err=%q", code, errb.String())
	}
}
