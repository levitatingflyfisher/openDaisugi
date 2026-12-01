package sprig

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// DefaultGeminiBase is the official Google Gemini REST API base URL.
	DefaultGeminiBase = "https://generativelanguage.googleapis.com"
	// DefaultGeminiModel is the default model for --wire gemini.
	DefaultGeminiModel = "gemini-2.5-flash"
	// GeminiInlineMaxBytes is the threshold above which media uploads use the
	// official Gemini Files API instead of inlineData base64 blocks.
	GeminiInlineMaxBytes = 10 << 20 // 10 MiB
)

// GeminiModel drives Google Gemini models directly over the official
// generateContent REST API using GEMINI_API_KEY or GOOGLE_API_KEY (never OAuth
// piggybacking). Supports native multimodal inlineData (images, audio, PDFs,
// video), Files API uploads for media > 10 MiB, native function declarations,
// OriginGuard, and fail-closed MediaGuard checks before serialization.
type GeminiModel struct {
	APIKey           string
	Model            string
	BaseURL          string
	Timeout          time.Duration
	MaxTokens        int
	InlineLimitBytes int // defaults to GeminiInlineMaxBytes (10 MiB)
	Tools            []string
	NoTools          bool
	System           string
	SystemSet        bool
	Extra            []MCPToolDef
	MediaGuard       *MediaGuard

	StrictPrefixAssert bool
	OnPrefixDrift      func(turn uint64, baseline, current string)

	prefix prefixGuard
	httpDo func(*http.Request) (*http.Response, error)
}

// PrefixTelemetry returns KV prefix-cache stability counters for this GeminiModel.
func (m *GeminiModel) PrefixTelemetry() PrefixCacheTelemetry { return m.prefix.snapshot() }

func geminiWireModel(model string) string {
	s := strings.TrimSpace(model)
	for _, p := range []string{"gemini/", "google/", "models/"} {
		if strings.HasPrefix(s, p) {
			s = strings.TrimPrefix(s, p)
		}
	}
	if s == "" {
		return DefaultGeminiModel
	}
	return s
}

// ModelName returns the normalized Gemini wire model identifier.
func (m *GeminiModel) ModelName() string { return geminiWireModel(m.Model) }

// HeldKey returns the API key for centralized error redaction.
func (m *GeminiModel) HeldKey() string { return m.APIKey }

// NewGeminiModel constructs a GeminiModel reading GEMINI_API_KEY or GOOGLE_API_KEY
// when keySet is false.
func NewGeminiModel(key string, keySet bool, base, model string) (*GeminiModel, error) {
	return newGeminiModelChecked(key, keySet, base, model, false)
}

func newGeminiModelChecked(key string, keySet bool, base, model string, allowRestricted bool) (*GeminiModel, error) {
	if base == "" {
		base = strings.TrimSpace(os.Getenv("GEMINI_BASE_URL"))
	}
	base = strings.TrimRight(base, "/")
	isDefaultBase := base == "" || base == DefaultGeminiBase
	if base == "" {
		base = DefaultGeminiBase
	}
	if !keySet && isDefaultBase {
		key = strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
		if key == "" {
			key = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
		}
	}
	if key == "" && isDefaultBase {
		return nil, fmt.Errorf("the gemini wire needs GEMINI_API_KEY or GOOGLE_API_KEY (or --key-fd); set a key or pass --base-url for a local mock")
	}
	if model == "" {
		model = strings.TrimSpace(os.Getenv("SPRIG_MODEL"))
	}
	if model == "" {
		model = DefaultGeminiModel
	}
	if err := CheckModelOrigin(model, allowRestricted); err != nil {
		return nil, err
	}
	return &GeminiModel{
		APIKey:           key,
		Model:            model,
		BaseURL:          base,
		Timeout:          120 * time.Second,
		MaxTokens:        4096,
		InlineLimitBytes: GeminiInlineMaxBytes,
	}, nil
}

func (m *GeminiModel) inlineLimit() int {
	if m.InlineLimitBytes > 0 {
		return m.InlineLimitBytes
	}
	return GeminiInlineMaxBytes
}

func (m *GeminiModel) timeout() time.Duration {
	if m.Timeout == 0 {
		return 120 * time.Second
	}
	return m.Timeout
}

func (m *GeminiModel) maxTokens() int {
	if m.MaxTokens == 0 {
		return 4096
	}
	return m.MaxTokens
}

func (m *GeminiModel) doHTTP(req *http.Request) (*http.Response, error) {
	if m.httpDo != nil {
		return m.httpDo(req)
	}
	return wireClient(m.timeout()).Do(req)
}

func (m *GeminiModel) effectiveGuard() MediaGuard {
	if m.MediaGuard != nil {
		return *m.MediaGuard
	}
	return MediaGuard{}
}

func (m *GeminiModel) geminiToolDeclarations(wall []string) []map[string]any {
	var decls []map[string]any
	if !m.NoTools {
		for _, t := range apiToolsFor(wall) {
			decls = append(decls, map[string]any{
				"name":        t["name"],
				"description": t["description"],
				"parameters":  t["input_schema"],
			})
		}
	}
	for _, e := range m.Extra {
		decls = append(decls, map[string]any{
			"name":        e.Name,
			"description": e.Description,
			"parameters":  e.Schema,
		})
	}
	return decls
}

func (m *GeminiModel) prefixParts() (wireModel, system string, decls []map[string]any) {
	wall := m.Tools
	if len(wall) == 0 {
		wall = AllToolNames
	}
	wireModel = geminiWireModel(m.Model)
	system = systemFor(wall, m.NoTools, m.System, m.SystemSet)
	decls = m.geminiToolDeclarations(wall)
	return wireModel, system, decls
}

// uploadGeminiFile uploads a large media payload (> InlineLimitBytes) via the
// official Gemini Files API resumable upload protocol and returns its fileUri.
func (m *GeminiModel) uploadGeminiFile(mimeType string, data []byte, displayName string) (string, error) {
	startURL := strings.TrimRight(m.BaseURL, "/") + "/upload/v1beta/files"
	metaBody, _ := json.Marshal(map[string]any{
		"file": map[string]any{
			"display_name": displayName,
		},
	})
	startReq, err := http.NewRequest(http.MethodPost, startURL, bytes.NewReader(metaBody))
	if err != nil {
		return "", fmt.Errorf("gemini files upload init: %s", Redact(err.Error(), m.APIKey))
	}
	startReq.Header.Set("content-type", "application/json")
	startReq.Header.Set("x-goog-upload-protocol", "resumable")
	startReq.Header.Set("x-goog-upload-command", "start")
	startReq.Header.Set("x-goog-upload-header-content-length", fmt.Sprintf("%d", len(data)))
	startReq.Header.Set("x-goog-upload-header-content-type", mimeType)
	if m.APIKey != "" {
		startReq.Header.Set("x-goog-api-key", m.APIKey)
	}
	startResp, err := m.doHTTP(startReq)
	if err != nil {
		return "", fmt.Errorf("gemini files upload init: %s", Redact(err.Error(), m.APIKey))
	}
	defer startResp.Body.Close()
	startData, rerr := readBody(startResp.Body, "gemini")
	if rerr != nil {
		return "", fmt.Errorf("gemini files upload init: %s", Redact(rerr.Error(), m.APIKey))
	}
	if startResp.StatusCode < 200 || startResp.StatusCode >= 300 {
		return "", fmt.Errorf("gemini files upload init %d: %s", startResp.StatusCode, Redact(strings.TrimSpace(string(startData)), m.APIKey))
	}
	uploadURL := strings.TrimSpace(startResp.Header.Get("x-goog-upload-url"))
	if uploadURL == "" {
		// Some servers/mocks return the file metadata directly on the first response.
		if uri := extractGeminiFileURI(startData); uri != "" {
			return uri, nil
		}
		return "", fmt.Errorf("gemini files upload init missing x-goog-upload-url header")
	}

	putReq, err := http.NewRequest(http.MethodPost, uploadURL, bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("gemini files upload bytes: %s", Redact(err.Error(), m.APIKey))
	}
	putReq.Header.Set("content-type", mimeType)
	putReq.Header.Set("x-goog-upload-offset", "0")
	putReq.Header.Set("x-goog-upload-command", "upload, finalize")
	if m.APIKey != "" {
		putReq.Header.Set("x-goog-api-key", m.APIKey)
	}
	putResp, err := m.doHTTP(putReq)
	if err != nil {
		return "", fmt.Errorf("gemini files upload bytes: %s", Redact(err.Error(), m.APIKey))
	}
	defer putResp.Body.Close()
	putData, rerr := readBody(putResp.Body, "gemini")
	if rerr != nil {
		return "", fmt.Errorf("gemini files upload bytes: %s", Redact(rerr.Error(), m.APIKey))
	}
	if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
		return "", fmt.Errorf("gemini files upload %d: %s", putResp.StatusCode, Redact(strings.TrimSpace(string(putData)), m.APIKey))
	}
	uri := extractGeminiFileURI(putData)
	if uri == "" {
		return "", fmt.Errorf("gemini files upload response missing file.uri")
	}
	return uri, nil
}

func extractGeminiFileURI(raw []byte) string {
	var parsed struct {
		URI  string `json:"uri"`
		File struct {
			URI string `json:"uri"`
		} `json:"file"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	if parsed.File.URI != "" {
		return parsed.File.URI
	}
	return parsed.URI
}

func (m *GeminiModel) buildGeminiParts(text string, parts []ContentPart, mediaDir string) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(parts)+1)
	if text != "" {
		out = append(out, map[string]any{"text": text})
	}
	limit := m.inlineLimit()
	for _, p := range parts {
		switch p.Type {
		case "text":
			if p.Text != "" {
				out = append(out, map[string]any{"text": p.Text})
			}
		case "image", "audio", "video", "file":
			mt, raw, _, err := LoadPartBytes(p, mediaDir)
			if err != nil {
				return nil, fmt.Errorf("gemini load %s part: %w", p.Type, err)
			}
			if len(raw) > limit {
				name := p.Alt
				if name == "" {
					name = p.SHA256
				}
				uri, uerr := m.uploadGeminiFile(mt, raw, name)
				if uerr != nil {
					return nil, uerr
				}
				out = append(out, map[string]any{
					"fileData": map[string]any{
						"mimeType": mt,
						"fileUri":  uri,
					},
				})
			} else {
				out = append(out, map[string]any{
					"inlineData": map[string]any{
						"mimeType": mt,
						"data":     base64.StdEncoding.EncodeToString(raw),
					},
				})
			}
		}
	}
	if len(out) == 0 {
		out = append(out, map[string]any{"text": ""})
	}
	return out, nil
}

func (m *GeminiModel) buildContents(history []Message, mediaDir string) ([]map[string]any, error) {
	var contents []map[string]any
	var callNames []string
	nRes := 0

	for i := 0; i < len(history); {
		msg := history[i]
		switch msg.Role {
		case "user":
			parts, err := m.buildGeminiParts(msg.Text, msg.Parts, mediaDir)
			if err != nil {
				return nil, err
			}
			if n := len(contents); n > 0 && contents[n-1]["role"] == "user" {
				existing := contents[n-1]["parts"].([]map[string]any)
				contents[n-1]["parts"] = append(existing, parts...)
			} else {
				contents = append(contents, map[string]any{"role": "user", "parts": parts})
			}
			i++
		case "assistant":
			var parts []map[string]any
			if msg.Text != "" {
				parts = append(parts, map[string]any{"text": msg.Text})
			}
			for _, c := range msg.Calls {
				callNames = append(callNames, c.Name)
				parts = append(parts, map[string]any{
					"functionCall": map[string]any{
						"name": c.Name,
						"args": nonNilInput(c.Input),
					},
				})
			}
			if len(parts) == 0 {
				parts = append(parts, map[string]any{"text": ""})
			}
			contents = append(contents, map[string]any{"role": "model", "parts": parts})
			i++
		case "tool":
			var parts []map[string]any
			for i < len(history) && history[i].Role == "tool" {
				tm := history[i]
				toolName := "tool"
				if nRes < len(callNames) && callNames[nRes] != "" {
					toolName = callNames[nRes]
				}
				parts = append(parts, map[string]any{
					"functionResponse": map[string]any{
						"name": toolName,
						"response": map[string]any{
							"output": tm.Text,
						},
					},
				})
				if len(tm.Parts) > 0 {
					extraParts, err := m.buildGeminiParts("", tm.Parts, mediaDir)
					if err != nil {
						return nil, err
					}
					parts = append(parts, extraParts...)
				}
				nRes++
				i++
			}
			contents = append(contents, map[string]any{"role": "user", "parts": parts})
		default:
			i++
		}
	}
	return contents, nil
}

// Next sends history to the Gemini generateContent REST API after enforcing
// OriginGuard and MediaGuard strictly before outbound wire serialization.
func (m *GeminiModel) Next(history []Message) (Message, error) {
	wireModel, system, decls := m.prefixParts()
	if err := CheckModelOrigin(wireModel, m.effectiveGuard().AllowRestrictedOrigin); err != nil {
		return Message{}, err
	}

	// Enforce fail-closed MediaGuard strictly before wire serialization.
	guard := m.effectiveGuard()
	checkedHistory, err := guard.CheckHistory("gemini", m.BaseURL, history)
	if err != nil {
		return Message{}, err
	}

	prefixHash := ComputePrefixHash(wireModel, system, decls)
	if err := m.prefix.observe(prefixHash, m.StrictPrefixAssert, m.OnPrefixDrift); err != nil {
		return Message{}, err
	}

	contents, err := m.buildContents(checkedHistory, guard.mediaDir())
	if err != nil {
		return Message{}, err
	}

	reqPayload := map[string]any{
		"contents": contents,
		"generationConfig": map[string]any{
			"maxOutputTokens": m.maxTokens(),
		},
	}
	if strings.TrimSpace(system) != "" {
		reqPayload["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": system}},
		}
	}
	if len(decls) > 0 {
		reqPayload["tools"] = []map[string]any{
			{"functionDeclarations": decls},
		}
	}

	body, err := json.Marshal(reqPayload)
	if err != nil {
		return Message{}, err
	}

	endpoint := strings.TrimRight(m.BaseURL, "/") + "/v1beta/models/" + url.PathEscape(wireModel) + ":generateContent"
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Message{}, fmt.Errorf("%s", Redact(err.Error(), m.APIKey))
	}
	req.Header.Set("content-type", "application/json")
	if m.APIKey != "" {
		req.Header.Set("x-goog-api-key", m.APIKey)
	}

	resp, err := m.doHTTP(req)
	if err != nil {
		return Message{}, fmt.Errorf("%s", Redact(err.Error(), m.APIKey))
	}
	defer resp.Body.Close()
	data, err := readBody(resp.Body, "gemini")
	if err != nil {
		return Message{}, fmt.Errorf("%s", Redact(err.Error(), m.APIKey))
	}
	if resp.StatusCode != http.StatusOK {
		return Message{}, fmt.Errorf("gemini api %d: %s", resp.StatusCode, Redact(strings.TrimSpace(string(data)), m.APIKey))
	}
	return parseGeminiResponse(data, wireModel)
}

func parseGeminiResponse(data []byte, fallbackModel string) (Message, error) {
	var parsed struct {
		ModelVersion string `json:"modelVersion"`
		Candidates   []struct {
			Content struct {
				Role  string `json:"role"`
				Parts []struct {
					Text         string `json:"text"`
					FunctionCall *struct {
						ID   string         `json:"id"`
						Name string         `json:"name"`
						Args map[string]any `json:"args"`
					} `json:"functionCall"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount        int `json:"promptTokenCount"`
			CachedContentTokenCount int `json:"cachedContentTokenCount"`
			CandidatesTokenCount    int `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return Message{}, fmt.Errorf("bad gemini response: %w", err)
	}
	modelName := strings.TrimSpace(parsed.ModelVersion)
	if modelName == "" {
		modelName = fallbackModel
	}
	fresh := parsed.UsageMetadata.PromptTokenCount
	cached := parsed.UsageMetadata.CachedContentTokenCount
	if fresh > 0 && cached > 0 {
		fresh = max(0, fresh-cached)
	}
	usage := Usage{
		Fresh:     fresh,
		CacheRead: cached,
		Out:       parsed.UsageMetadata.CandidatesTokenCount,
	}

	var calls []ToolCall
	var text strings.Builder
	if len(parsed.Candidates) > 0 {
		for idx, part := range parsed.Candidates[0].Content.Parts {
			if part.FunctionCall != nil && part.FunctionCall.Name != "" {
				id := part.FunctionCall.ID
				if id == "" {
					id = fmt.Sprintf("gemini_call_%d", idx)
				}
				calls = append(calls, ToolCall{
					ID:    id,
					Name:  part.FunctionCall.Name,
					Input: nonNilInput(part.FunctionCall.Args),
				})
			}
			if part.Text != "" {
				text.WriteString(part.Text)
			}
		}
	}
	if len(calls) > 0 {
		return Message{Role: "assistant", Calls: calls, Model: modelName, Usage: usage}, nil
	}
	return Message{Role: "assistant", Text: strings.TrimSpace(text.String()), Model: modelName, Usage: usage}, nil
}
