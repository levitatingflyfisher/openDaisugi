package sprig

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultOpenAIBase is the OpenAI wire's base URL when --base-url is not
// given. The request goes to <base>/chat/completions.
const DefaultOpenAIBase = "https://api.openai.com/v1"

// OpenAIModel drives a model over the OpenAI chat-completions wire, with
// native function calling. Many servers speak it: OpenAI, Ollama,
// llama.cpp, vLLM, and routers in front of other providers. The warden is
// unchanged: every returned call still goes through the executor.
type OpenAIModel struct {
	APIKey    string // empty sends no Authorization header
	Model     string
	BaseURL   string
	Timeout   time.Duration
	MaxTokens int
	// Tools is the wall: the tools the request offers. Empty offers all four.
	Tools []string
	// NoTools sends no tool schema (--tools none).
	NoTools bool
	// System, when SystemSet, is the system prompt in place of sprig's.
	System    string
	SystemSet bool
	// Extra are more tools (from MCP servers) the request offers after the
	// wall's. With NoTools they are the only tools.
	Extra []MCPToolDef
	// MediaGuard enforces fail-closed EXIF, private-media egress, and per-turn
	// byte/image caps strictly before wire serialization.
	MediaGuard *MediaGuard
	// StrictPrefixAssert fails closed with ErrPrefixCacheDrift before sending
	// an HTTP request if the static (model, system, tools) prefix SHA-256
	// mutates between turns.
	StrictPrefixAssert bool
	// OnPrefixDrift, when non-nil, is called whenever a turn's static prefix
	// SHA-256 differs from turn 1.
	OnPrefixDrift func(turn uint64, baseline, current string)

	prefix prefixGuard
	httpDo func(*http.Request) (*http.Response, error) // overridable for tests
}

// PrefixTelemetry returns a snapshot of KV prefix-cache stability counters
// recorded across turns of this OpenAIModel instance.
func (m *OpenAIModel) PrefixTelemetry() PrefixCacheTelemetry { return m.prefix.snapshot() }

// openaiWireModel strips a single openDaisugi HTTP wire prefix (openai/,
// ollama/, ollama_chat/) from model so one profile model name works across
// both `daisugi pando tend` and `sprig --wire openai`. Provider namespaces such
// as google/... or meta-llama/... are preserved untouched; an explicit double
// prefix (openai/openai/...) strips only the outer wire prefix.
func openaiWireModel(model string) string {
	for _, prefix := range []string{"openai/", "ollama/", "ollama_chat/"} {
		if strings.HasPrefix(model, prefix) {
			return strings.TrimPrefix(model, prefix)
		}
	}
	return model
}

// ModelName is the model this backend asks for.
func (m *OpenAIModel) ModelName() string { return openaiWireModel(m.Model) }

// HeldKey is the key this backend sends, for redaction.
func (m *OpenAIModel) HeldKey() string { return m.APIKey }

// NewOpenAIModel makes the OpenAI-wire backend. With keySet, key is the
// key and no key is read from the environment; else OPENAI_API_KEY is
// read. base is --base-url ("" for the default). A key is required only
// for the default base; a local server gets no Authorization header.
func NewOpenAIModel(key string, keySet bool, base, model string) (*OpenAIModel, error) {
	return newOpenAIModelChecked(key, keySet, base, model, false)
}

func newOpenAIModelChecked(key string, keySet bool, base, model string, allowRestricted bool) (*OpenAIModel, error) {
	isDefaultBase := base == "" || strings.TrimRight(base, "/") == DefaultOpenAIBase
	if !keySet && isDefaultBase {
		key = os.Getenv("OPENAI_API_KEY")
	}
	if base == "" {
		base = DefaultOpenAIBase
		if key == "" {
			return nil, fmt.Errorf("the openai wire needs a key for %s: pass --key-fd, or set --base-url to a server that needs none", DefaultOpenAIBase)
		}
	}
	if model == "" {
		model = os.Getenv("SPRIG_MODEL")
	}
	if model == "" {
		return nil, fmt.Errorf("the openai wire needs a model: pass --model, or set SPRIG_MODEL")
	}
	if err := CheckModelOrigin(model, allowRestricted); err != nil {
		return nil, err
	}
	return &OpenAIModel{
		APIKey:    key,
		Model:     model,
		BaseURL:   strings.TrimRight(base, "/"),
		Timeout:   120 * time.Second,
		MaxTokens: 4096,
	}, nil
}

// openaiToolsFor is the wall's tools as OpenAI function definitions, in
// sprig's order.
func openaiToolsFor(wall []string) []map[string]any {
	var out []map[string]any
	for _, t := range apiToolsFor(wall) {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t["name"],
				"description": t["description"],
				"parameters":  t["input_schema"],
			},
		})
	}
	return out
}

// openaiMessages maps sprig's history to chat messages: the system
// prompt first, each call with a synthetic id call_N, and the Nth tool
// result paired with the Nth call (the loop appends results in call
// order). A call's arguments are a JSON string, as the wire wants.
func openaiMessages(history []Message, system string) []map[string]any {
	msgs := []map[string]any{{"role": "system", "content": system}}
	nUse, nRes := 0, 0
	for i := 0; i < len(history); {
		m := history[i]
		switch m.Role {
		case "user":
			msgs = append(msgs, map[string]any{"role": "user", "content": buildOpenAIUserContent(m)})
			i++
		case "assistant":
			msg := map[string]any{"role": "assistant", "content": m.Text}
			if len(m.Calls) > 0 {
				if m.Text == "" {
					msg["content"] = nil
				}
				var calls []map[string]any
				for _, c := range m.Calls {
					args, _ := json.Marshal(nonNilInput(c.Input))
					calls = append(calls, map[string]any{
						"id":   fmt.Sprintf("call_%d", nUse),
						"type": "function",
						"function": map[string]any{
							"name":      c.Name,
							"arguments": string(args),
						},
					})
					nUse++
				}
				msg["tool_calls"] = calls
			}
			msgs = append(msgs, msg)
			i++
		case "tool":
			var toolImgParts []map[string]any
			for i < len(history) && history[i].Role == "tool" {
				tm := history[i]
				msgs = append(msgs, map[string]any{
					"role":         "tool",
					"tool_call_id": fmt.Sprintf("call_%d", nRes),
					"content":      tm.Text,
				})
				toolImgParts = append(toolImgParts, buildOpenAIImageParts(tm.Parts)...)
				nRes++
				i++
			}
			if len(toolImgParts) > 0 {
				content := make([]map[string]any, 0, len(toolImgParts)+1)
				content = append(content, map[string]any{"type": "text", "text": "Attached image(s) returned by tool:"})
				content = append(content, toolImgParts...)
				msgs = append(msgs, map[string]any{"role": "user", "content": content})
			}
		default:
			i++
		}
	}
	return msgs
}

func buildOpenAIImageParts(parts []ContentPart) []map[string]any {
	if len(parts) == 0 {
		return nil
	}
	mediaDir := DefaultMediaDir()
	var out []map[string]any
	for _, p := range parts {
		switch p.Type {
		case "text":
			if p.Text != "" {
				out = append(out, map[string]any{"type": "text", "text": p.Text})
			}
		case "image":
			mt, b64, err := LoadPartImageBase64(p, mediaDir)
			if err != nil {
				continue
			}
			out = append(out, map[string]any{
				"type": "image_url",
				"image_url": map[string]any{
					"url": "data:" + mt + ";base64," + b64,
				},
			})
		case "audio":
			mt, raw, _, err := LoadPartBytes(p, mediaDir)
			if err != nil {
				continue
			}
			audioFmt, audioBytes, cerr := ConvertAudioToWAVBytes(mt, raw, "")
			if cerr != nil {
				continue
			}
			out = append(out, map[string]any{
				"type": "input_audio",
				"input_audio": map[string]any{
					"data":   base64.StdEncoding.EncodeToString(audioBytes),
					"format": audioFmt,
				},
			})
		}
	}
	return out
}

func buildOpenAIUserContent(m Message) any {
	imgParts := buildOpenAIImageParts(m.Parts)
	if len(imgParts) == 0 {
		return m.Text
	}
	content := make([]map[string]any, 0, len(imgParts)+1)
	if m.Text != "" {
		content = append(content, map[string]any{"type": "text", "text": m.Text})
	}
	content = append(content, imgParts...)
	return content
}

func (m *OpenAIModel) prefixParts() (wireModel, system string, tools []map[string]any) {
	wall := m.Tools
	if len(wall) == 0 {
		wall = AllToolNames
	}
	wireModel = openaiWireModel(m.Model)
	system = systemFor(wall, m.NoTools, m.System, m.SystemSet)
	if !m.NoTools {
		tools = openaiToolsFor(wall)
	}
	for _, e := range m.Extra {
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name": e.Name, "description": e.Description, "parameters": e.Schema,
			},
		})
	}
	return wireModel, system, tools
}

func (m *OpenAIModel) requestBody(history []Message) []byte {
	wireModel, system, tools := m.prefixParts()
	maxTokens := m.MaxTokens
	if maxTokens == 0 {
		maxTokens = 4096
	}
	req := map[string]any{
		"model":      wireModel,
		"max_tokens": maxTokens,
		"messages":   openaiMessages(history, system),
	}
	if len(tools) > 0 {
		req["tools"] = tools
	}
	body, _ := json.Marshal(req)
	return body
}

func (m *OpenAIModel) effectiveGuard() MediaGuard {
	if m.MediaGuard != nil {
		return *m.MediaGuard
	}
	return MediaGuard{}
}

func (m *OpenAIModel) Next(history []Message) (Message, error) {
	// Fail-closed MediaGuard check strictly before outbound wire serialization.
	guard := m.effectiveGuard()
	checkedHistory, err := guard.CheckHistory("openai", m.BaseURL, history)
	if err != nil {
		return Message{}, err
	}

	wireModel, system, tools := m.prefixParts()
	prefixHash := ComputePrefixHash(wireModel, system, tools)
	if err := m.prefix.observe(prefixHash, m.StrictPrefixAssert, m.OnPrefixDrift); err != nil {
		return Message{}, err
	}
	req, err := http.NewRequest(http.MethodPost, m.BaseURL+"/chat/completions", bytes.NewReader(m.requestBody(checkedHistory)))
	if err != nil {
		return Message{}, err
	}
	req.Header.Set("content-type", "application/json")
	if m.APIKey != "" {
		req.Header.Set("authorization", "Bearer "+m.APIKey)
	}
	do := m.httpDo
	if do == nil {
		timeout := m.Timeout
		if timeout == 0 {
			timeout = 120 * time.Second
		}
		do = wireClient(timeout).Do
	}
	resp, err := do(req)
	if err != nil {
		return Message{}, err
	}
	defer resp.Body.Close()
	data, err := readBody(resp.Body, "openai")
	if err != nil {
		return Message{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Message{}, fmt.Errorf("openai api %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return parseOpenAIResponse(data)
}

// jsonField is the last value a JSON object holds under key, or nil.
func jsonField(v any, key string) any {
	if o, ok := v.(map[string]any); ok {
		return o[key]
	}
	return nil
}

// jsonInt reads a JSON integer as Python reads one: a number written
// with no fraction or exponent that fits 64 bits. ok is false for
// anything else.
func jsonInt(v any) (int, bool) {
	n, isNum := v.(json.Number)
	if !isNum {
		return 0, false
	}
	i, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil {
		return 0, false
	}
	return int(i), true
}

// openaiUsage maps the wire's usage onto sprig's four counts, as the
// router does: prompt_tokens holds the cached tokens, so fresh input is
// the difference; cache writes are not reported, so they are zero.
func openaiUsage(u any) Usage {
	var out Usage
	prompt, hasPrompt := jsonInt(jsonField(u, "prompt_tokens"))
	cached, _ := jsonInt(jsonField(jsonField(u, "prompt_tokens_details"), "cached_tokens"))
	if hasPrompt {
		out.CacheRead = cached
		if prompt < 0 {
			// Kept negative, so the loop refuses the turn.
			out.Fresh = prompt
		} else if cached >= 0 {
			out.Fresh = max(0, prompt-cached)
		}
	}
	if c, ok := jsonInt(jsonField(u, "completion_tokens")); ok {
		out.Out = c
	}
	return out
}

// parseOpenAIResponse turns a chat completion into a sprig Message: the
// first choice's tool_calls become Calls (their ids kept), else its
// content is the text. A reply with no choice is an empty answer, which
// the loop nudges once.
func parseOpenAIResponse(data []byte) (Message, error) {
	var probe any
	if err := json.Unmarshal(data, &probe); err != nil {
		return Message{}, fmt.Errorf("bad openai response: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	_ = dec.Decode(&v)
	model, _ := jsonField(v, "model").(string)
	usage := openaiUsage(jsonField(v, "usage"))
	var msg any
	if choices, ok := jsonField(v, "choices").([]any); ok && len(choices) > 0 {
		msg = jsonField(choices[0], "message")
	}
	var calls []ToolCall
	if tcs, ok := jsonField(msg, "tool_calls").([]any); ok {
		for _, tc := range tcs {
			id, _ := jsonField(tc, "id").(string)
			fn := jsonField(tc, "function")
			name, _ := jsonField(fn, "name").(string)
			input, ok := openaiArguments(jsonField(fn, "arguments"))
			if !ok {
				return Message{}, fmt.Errorf("openai api: the arguments of tool call %q are not a JSON object", name)
			}
			calls = append(calls, ToolCall{ID: id, Name: name, Input: input})
		}
	}
	if len(calls) > 0 {
		return Message{Role: "assistant", Calls: calls, Model: model, Usage: usage}, nil
	}
	text, _ := jsonField(msg, "content").(string)
	return Message{Role: "assistant", Text: strings.TrimSpace(text), Model: model, Usage: usage}, nil
}

// openaiArguments reads a call's arguments: a JSON string that holds an
// object (or null, or nothing), or an object as some servers send it.
func openaiArguments(a any) (map[string]any, bool) {
	switch x := a.(type) {
	case nil:
		return map[string]any{}, true
	case map[string]any:
		return plainNumbers(x).(map[string]any), true
	case string:
		if strings.TrimSpace(x) == "" {
			return map[string]any{}, true
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(x), &m); err != nil {
			return nil, false
		}
		return nonNilInput(m), true
	}
	return nil, false
}

// plainNumbers turns the json.Number values of a UseNumber decode into
// float64, as a plain decode gives them, so a tool input reads the same
// whichever way it came.
func plainNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		f, _ := x.Float64()
		return f
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = plainNumbers(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = plainNumbers(e)
		}
		return out
	}
	return v
}
