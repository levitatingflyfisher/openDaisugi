package sprig

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// NewDryRunGeminiModel builds a real GeminiModel wired to a deterministic,
// in-process fake Gemini REST transport (zero API key, zero network sockets).
// It exercises real Gemini JSON serialization, thinkingConfig.thinkingLevel,
// multimodal inlineData validation, lazy skill loading, multi-turn tool calls
// behind Warden and Hooks, KV prefix stability, SSE streaming, and usageMetadata.
func NewDryRunGeminiModel(model, thinkingLevel, cachedContent string, stream, allowRestricted bool) (*GeminiModel, error) {
	if strings.TrimSpace(model) == "" {
		model = DefaultGeminiModel
	}
	if err := CheckModelOrigin(model, allowRestricted); err != nil {
		return nil, err
	}
	tl, err := NormalizeThinkingLevel(thinkingLevel)
	if err != nil {
		return nil, err
	}
	tr := &dryRunGeminiTransport{}
	return &GeminiModel{
		APIKey:             "",
		Model:              model,
		BaseURL:            "http://127.0.0.1/dryrun-gemini",
		MaxTokens:          8192,
		ThinkingLevel:      tl,
		CachedContent:      strings.TrimSpace(cachedContent),
		Stream:             stream,
		DryRun:             true,
		InlineLimitBytes:   GeminiInlineMaxBytes,
		StrictPrefixAssert: true,
		httpDo:             tr.do,
	}, nil
}

type dryRunGeminiTransport struct {
	mu    sync.Mutex
	turns int
}

type dryRunGeminiReq struct {
	CachedContent     string `json:"cachedContent"`
	SystemInstruction *struct {
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
	} `json:"systemInstruction"`
	GenerationConfig struct {
		MaxOutputTokens int `json:"maxOutputTokens"`
		ThinkingConfig  *struct {
			ThinkingLevel string `json:"thinkingLevel"`
		} `json:"thinkingConfig"`
	} `json:"generationConfig"`
	Tools []struct {
		FunctionDeclarations []struct {
			Name string `json:"name"`
		} `json:"functionDeclarations"`
	} `json:"tools"`
	Contents []struct {
		Role  string `json:"role"`
		Parts []struct {
			Text       string `json:"text"`
			InlineData *struct {
				MIMEType string `json:"mimeType"`
				Data     string `json:"data"`
			} `json:"inlineData"`
			FileData *struct {
				MIMEType string `json:"mimeType"`
				FileURI  string `json:"fileUri"`
			} `json:"fileData"`
			FunctionCall *struct {
				ID   string         `json:"id"`
				Name string         `json:"name"`
				Args map[string]any `json:"args"`
			} `json:"functionCall"`
			FunctionResponse *struct {
				ID       string         `json:"id"`
				Name     string         `json:"name"`
				Response map[string]any `json:"response"`
			} `json:"functionResponse"`
		} `json:"parts"`
	} `json:"contents"`
}

var dryRunSkillLineRe = regexp.MustCompile(`(?m)^-\s+([A-Za-z0-9][A-Za-z0-9._-]{0,63}):\s+`)

func (t *dryRunGeminiTransport) do(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if strings.Contains(req.URL.Path, "/upload/v1beta/files") {
		respBody := `{"file":{"uri":"https://dryrun.local/v1beta/files/dry-upload-1"}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	}

	rawBody, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	var parsed dryRunGeminiReq
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"invalid dry-run request JSON"}}`)),
		}, nil
	}

	t.turns++
	turnNum := t.turns

	wireModel := DefaultGeminiModel
	if idx := strings.Index(req.URL.Path, "/models/"); idx >= 0 {
		rest := req.URL.Path[idx+len("/models/"):]
		if colon := strings.Index(rest, ":"); colon > 0 {
			wireModel = rest[:colon]
		}
	}

	thinkingLevel := DefaultGeminiThinkingLevel
	if parsed.GenerationConfig.ThinkingConfig != nil && parsed.GenerationConfig.ThinkingConfig.ThinkingLevel != "" {
		thinkingLevel = parsed.GenerationConfig.ThinkingConfig.ThinkingLevel
	}

	var toolNames []string
	for _, tg := range parsed.Tools {
		for _, d := range tg.FunctionDeclarations {
			if d.Name != "" {
				toolNames = append(toolNames, d.Name)
			}
		}
	}

	var sysText strings.Builder
	if parsed.SystemInstruction != nil {
		for _, p := range parsed.SystemInstruction.Parts {
			sysText.WriteString(p.Text)
		}
	}
	var catalogSkills []string
	for _, m := range dryRunSkillLineRe.FindAllStringSubmatch(sysText.String(), -1) {
		if len(m) > 1 {
			catalogSkills = append(catalogSkills, m[1])
		}
	}

	// Inspect user prompt, attachments, and prior tool round-trips.
	var userPrompt string
	var mediaSummaries []string
	calledTools := map[string]int{}
	var toolOutcomes []string

	for _, c := range parsed.Contents {
		for _, p := range c.Parts {
			if c.Role == "user" && p.Text != "" && userPrompt == "" {
				userPrompt = strings.TrimSpace(p.Text)
			}
			if p.InlineData != nil {
				decoded, decErr := base64.StdEncoding.DecodeString(p.InlineData.Data)
				if decErr != nil {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"dry-run: invalid base64 in inlineData"}}`)),
					}, nil
				}
				mediaSummaries = append(mediaSummaries, fmt.Sprintf("%s(%dB)", p.InlineData.MIMEType, len(decoded)))
			}
			if p.FileData != nil {
				mediaSummaries = append(mediaSummaries, fmt.Sprintf("%s(fileUri)", p.FileData.MIMEType))
			}
			if p.FunctionCall != nil && p.FunctionCall.Name != "" {
				calledTools[p.FunctionCall.Name]++
			}
			if p.FunctionResponse != nil && p.FunctionResponse.Name != "" {
				outStr, _ := p.FunctionResponse.Response["output"].(string)
				toolOutcomes = append(toolOutcomes, fmt.Sprintf("%s=%s", p.FunctionResponse.Name, oneLineClip(outStr, 90)))
			}
		}
	}

	promptTokens := max(640, len(rawBody)/4+turnNum*120)
	cachedTokens := 0
	if turnNum > 1 || parsed.CachedContent != "" {
		cachedTokens = int(float64(promptTokens) * 0.8755)
	}
	thoughtTokens := dryRunThoughtTokens(thinkingLevel)

	var candidateParts []map[string]any
	isFinal := false
	finalText := ""

	// Turn 1: If read_skill is available and a catalog skill exists, load it lazily.
	if slices.Contains(toolNames, ReadSkillToolName) && len(catalogSkills) > 0 && calledTools[ReadSkillToolName] == 0 {
		chosen := pickDryRunSkill(userPrompt, catalogSkills)
		candidateParts = []map[string]any{
			{"text": "Loading relevant lazy skill before answering.", "thought": true},
			{
				"functionCall": map[string]any{
					"id":   fmt.Sprintf("dry_skill_%d", turnNum),
					"name": ReadSkillToolName,
					"args": map[string]any{"name": chosen},
				},
			},
		}
	} else if !hasRunPrimaryTool(calledTools) && (slices.Contains(toolNames, "read") || slices.Contains(toolNames, "bash")) {
		// Next turn: exercise a deterministic real tool call strictly behind Warden + Hooks.
		if path := findReadablePathInPrompt(userPrompt); path != "" && slices.Contains(toolNames, "read") {
			candidateParts = []map[string]any{
				{"text": "Reading referenced file through Warden.", "thought": true},
				{
					"functionCall": map[string]any{
						"id":   fmt.Sprintf("dry_read_%d", turnNum),
						"name": "read",
						"args": map[string]any{"path": path},
					},
				},
			}
		} else if slices.Contains(toolNames, "bash") {
			candidateParts = []map[string]any{
				{"text": "Running deterministic sandbox probe via bash.", "thought": true},
				{
					"functionCall": map[string]any{
						"id":   fmt.Sprintf("dry_bash_%d", turnNum),
						"name": "bash",
						"args": map[string]any{"cmd": "echo sprig-dry-run-ok"},
					},
				},
			}
		} else if slices.Contains(toolNames, "read") {
			if _, serr := os.Stat("go.mod"); serr == nil {
				candidateParts = []map[string]any{
					{"text": "Reading go.mod via read tool.", "thought": true},
					{
						"functionCall": map[string]any{
							"id":   fmt.Sprintf("dry_read_%d", turnNum),
							"name": "read",
							"args": map[string]any{"path": "go.mod"},
						},
					},
				}
			}
		}
	}

	if len(candidateParts) == 0 {
		isFinal = true
		var summary []string
		summary = append(summary, fmt.Sprintf("[dry-run] model=%s thinking_level=%s", wireModel, thinkingLevel))
		if len(mediaSummaries) > 0 {
			summary = append(summary, "attachments="+strings.Join(mediaSummaries, ","))
		}
		if len(toolOutcomes) > 0 {
			summary = append(summary, "tools=["+strings.Join(toolOutcomes, "; ")+"]")
		}
		if userPrompt != "" {
			summary = append(summary, "prompt="+oneLineClip(userPrompt, 120))
		}
		finalText = strings.Join(summary, " | ")
		candidateParts = []map[string]any{
			{"text": "Synthesizing verified dry-run summary.", "thought": true},
			{"text": finalText},
		}
	}

	outTokens := max(24, len(finalText)/4+16)
	usageMeta := map[string]any{
		"promptTokenCount":        promptTokens,
		"cachedContentTokenCount": cachedTokens,
		"candidatesTokenCount":    outTokens,
		"thoughtsTokenCount":      thoughtTokens,
	}

	if strings.Contains(req.URL.Path, ":streamGenerateContent") {
		var sse bytes.Buffer
		if isFinal && len(finalText) > 20 {
			mid := len(finalText) / 2
			chunk1, _ := json.Marshal(map[string]any{
				"modelVersion": wireModel,
				"candidates": []map[string]any{{
					"content": map[string]any{
						"role": "model",
						"parts": []map[string]any{
							{"text": "Synthesizing verified dry-run summary.", "thought": true},
							{"text": finalText[:mid]},
						},
					},
				}},
			})
			chunk2, _ := json.Marshal(map[string]any{
				"modelVersion": wireModel,
				"candidates": []map[string]any{{
					"content": map[string]any{
						"role":  "model",
						"parts": []map[string]any{{"text": finalText[mid:]}},
					},
				}},
				"usageMetadata": usageMeta,
			})
			sse.WriteString("data: ")
			sse.Write(chunk1)
			sse.WriteString("\n\ndata: ")
			sse.Write(chunk2)
			sse.WriteString("\n\n")
		} else {
			chunk, _ := json.Marshal(map[string]any{
				"modelVersion": wireModel,
				"candidates": []map[string]any{{
					"content": map[string]any{
						"role":  "model",
						"parts": candidateParts,
					},
				}},
				"usageMetadata": usageMeta,
			})
			sse.WriteString("data: ")
			sse.Write(chunk)
			sse.WriteString("\n\n")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(bytes.NewReader(sse.Bytes())),
		}, nil
	}

	respJSON, _ := json.Marshal(map[string]any{
		"modelVersion": wireModel,
		"candidates": []map[string]any{{
			"content": map[string]any{
				"role":  "model",
				"parts": candidateParts,
			},
		}},
		"usageMetadata": usageMeta,
	})
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(respJSON)),
	}, nil
}

func dryRunThoughtTokens(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "low":
		return 64
	case "medium":
		return 192
	case "xhigh":
		return 1024
	default:
		return 512
	}
}

func pickDryRunSkill(prompt string, skills []string) string {
	low := strings.ToLower(prompt)
	for _, s := range skills {
		if strings.Contains(low, strings.ToLower(s)) {
			return s
		}
	}
	return skills[0]
}

func hasRunPrimaryTool(called map[string]int) bool {
	return called["read"] > 0 || called["bash"] > 0 || called["write"] > 0 || called["edit"] > 0
}

func findReadablePathInPrompt(prompt string) string {
	for _, field := range strings.Fields(prompt) {
		cand := strings.Trim(field, `"'(),.;:!?[]{}<>`)
		if cand == "" || (!strings.Contains(cand, "/") && !strings.Contains(cand, ".")) {
			continue
		}
		clean := filepath.Clean(cand)
		if fi, err := os.Stat(clean); err == nil && !fi.IsDir() {
			return clean
		}
	}
	return ""
}
