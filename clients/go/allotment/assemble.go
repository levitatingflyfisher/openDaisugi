package allotment

import (
	"bytes"
	"encoding/json"
	"strings"
)

// assembler joins an answer as the caller got it into one output: the
// text, the tool calls, the stop reason and the token counts. It reads
// the bytes as they pass, line by line: SSE `data:` lines on the OpenAI
// and Anthropic Messages wires, NDJSON on Ollama's, and a whole JSON body
// when the answer is not streamed. It never holds more than rawCap bytes.
type assembler struct {
	sse     bool
	errBody bool
	// line is the part of a line not yet ended; raw is a body that is
	// not a stream, read whole at the end.
	line, raw []byte
	over      bool
	text      strings.Builder
	textOver  bool
	deltas    bool
	tools     []*ToolCall
	toolIdx   map[int]*ToolCall
	stop      string
	in, out   *int
	// cacheRead and cacheWrite are the prompt cache's tokens on the
	// Messages wire.
	cacheRead, cacheWrite *int
	// streamErr is an error event inside a stream that began with 200.
	streamErr string
}

// rawCap is the most bytes of an answer the assembler holds at once.
const rawCap = 8 << 20

func newAssembler(contentType string, status int) *assembler {
	return &assembler{sse: strings.HasPrefix(contentType, "text/event-stream"), errBody: status >= 400,
		toolIdx: map[int]*ToolCall{}}
}

func (a *assembler) Write(p []byte) (int, error) {
	if a.errBody || !a.sse {
		if len(a.raw)+len(p) > rawCap {
			a.over = true
			p = p[:max(0, rawCap-len(a.raw))]
		}
		a.raw = append(a.raw, p...)
		return len(p), nil
	}
	a.line = append(a.line, p...)
	for {
		i := bytes.IndexByte(a.line, '\n')
		if i < 0 {
			break
		}
		a.sseLine(a.line[:i])
		a.line = a.line[i+1:]
	}
	if len(a.line) > rawCap {
		a.over, a.line = true, nil
	}
	return len(p), nil
}

func (a *assembler) sseLine(l []byte) {
	l = bytes.TrimSpace(l)
	data, ok := bytes.CutPrefix(l, []byte("data:"))
	if !ok {
		return
	}
	data = bytes.TrimSpace(data)
	if string(data) == "[DONE]" {
		return
	}
	a.object(data)
}

// finish reads what is left. It answers the error body of a failed call.
func (a *assembler) finish() string {
	if a.errBody {
		s, _ := capText(strings.ToValidUTF8(string(a.raw), "?"), errorCap)
		return s
	}
	if a.sse {
		a.sseLine(a.line)
		return a.streamErr
	}
	body := bytes.TrimSpace(a.raw)
	if json.Valid(body) {
		if bytes.HasPrefix(body, []byte("[")) {
			var list []json.RawMessage
			if json.Unmarshal(body, &list) == nil {
				for _, el := range list {
					a.object(el)
				}
				return ""
			}
		}
		a.object(body)
		return ""
	}
	for _, l := range bytes.Split(body, []byte("\n")) {
		if l = bytes.TrimSpace(l); len(l) > 0 {
			a.object(l)
		}
	}
	return ""
}

func (a *assembler) addText(s string) {
	if s == "" || a.textOver {
		return
	}
	if a.text.Len()+len(s) > RecordBodyCap {
		a.textOver = true
	}
	a.text.WriteString(s)
}

func (a *assembler) output() (string, bool) {
	s, cut := capText(a.text.String(), RecordBodyCap)
	return s, cut || a.over
}

func argString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (a *assembler) usage(u map[string]any) {
	for _, k := range []string{"prompt_tokens", "input_tokens"} {
		if n, ok := u[k].(float64); ok {
			v := int(n)
			a.in = &v
		}
	}
	for _, k := range []string{"completion_tokens", "output_tokens"} {
		if n, ok := u[k].(float64); ok {
			v := int(n)
			a.out = &v
		}
	}
	if n, ok := u["cache_read_input_tokens"].(float64); ok {
		v := int(n)
		a.cacheRead = &v
	}
	if n, ok := u["cache_creation_input_tokens"].(float64); ok {
		v := int(n)
		a.cacheWrite = &v
	}
}

func (a *assembler) geminiUsage(u map[string]any) {
	if n, ok := u["promptTokenCount"].(float64); ok {
		v := int(n)
		a.in = &v
	}
	cand, hasCand := u["candidatesTokenCount"].(float64)
	thoughts, hasThoughts := u["thoughtsTokenCount"].(float64)
	if hasCand || hasThoughts {
		v := int(cand) + int(thoughts)
		a.out = &v
	}
	if n, ok := u["cachedContentTokenCount"].(float64); ok {
		v := int(n)
		a.cacheRead = &v
	}
}

// toolCalls reads a list of tool calls. A streamed OpenAI call comes in
// pieces with an index; Ollama's and a whole answer's come whole.
func (a *assembler) toolCalls(list []any) {
	for _, x := range list {
		tc, _ := x.(map[string]any)
		if tc == nil {
			continue
		}
		fn, _ := tc["function"].(map[string]any)
		name, _ := fn["name"].(string)
		args := argString(fn["arguments"])
		if idx, ok := tc["index"].(float64); ok {
			if t := a.toolIdx[int(idx)]; t != nil {
				t.Name += name
				t.Arguments += args
				continue
			}
			t := &ToolCall{Name: name, Arguments: args}
			a.toolIdx[int(idx)] = t
			a.tools = append(a.tools, t)
			continue
		}
		a.tools = append(a.tools, &ToolCall{Name: name, Arguments: args})
	}
}

// object reads one JSON object of an answer, of any wire.
func (a *assembler) object(data []byte) {
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return
	}
	if u, ok := m["usage"].(map[string]any); ok {
		a.usage(u)
	}
	if um, ok := m["usageMetadata"].(map[string]any); ok {
		a.geminiUsage(um)
	}
	if a.messages(m) {
		return
	}
	// The native Gemini generateContent wire.
	if cands, ok := m["candidates"].([]any); ok && len(cands) > 0 {
		c, _ := cands[0].(map[string]any)
		if content, ok := c["content"].(map[string]any); ok {
			parts, _ := content["parts"].([]any)
			for _, x := range parts {
				pm, _ := x.(map[string]any)
				if pm == nil {
					continue
				}
				if th, _ := pm["thought"].(bool); th {
					continue
				}
				if t, ok := pm["text"].(string); ok {
					a.addText(t)
				}
				if fc, ok := pm["functionCall"].(map[string]any); ok {
					name, _ := fc["name"].(string)
					a.tools = append(a.tools, &ToolCall{Name: name, Arguments: argString(fc["args"])})
				}
			}
		}
		if s, ok := c["finishReason"].(string); ok && s != "" {
			a.stop = s
		}
		return
	}
	// The responses wire.
	switch m["type"] {
	case "response.output_text.delta":
		a.deltas = true
		a.addText(argString(m["delta"]))
		return
	case "response.completed", "response.incomplete", "response.failed":
		if r, ok := m["response"].(map[string]any); ok {
			a.response(r)
		}
		return
	}
	if m["object"] == "response" {
		a.response(m)
		return
	}
	// The OpenAI chat and completions wires.
	if choices, ok := m["choices"].([]any); ok && len(choices) > 0 {
		c, _ := choices[0].(map[string]any)
		for _, k := range []string{"delta", "message"} {
			if msg, ok := c[k].(map[string]any); ok {
				a.addText(argString(msg["content"]))
				if tc, ok := msg["tool_calls"].([]any); ok {
					a.toolCalls(tc)
				}
			}
		}
		if t, ok := c["text"].(string); ok {
			a.addText(t)
		}
		if s, ok := c["finish_reason"].(string); ok && s != "" {
			a.stop = s
		}
		return
	}
	// Ollama's wire.
	if msg, ok := m["message"].(map[string]any); ok {
		a.addText(argString(msg["content"]))
		if tc, ok := msg["tool_calls"].([]any); ok {
			a.toolCalls(tc)
		}
	}
	if s, ok := m["response"].(string); ok {
		a.addText(s)
	}
	if s, ok := m["done_reason"].(string); ok && s != "" {
		a.stop = s
	}
	if n, ok := m["prompt_eval_count"].(float64); ok {
		v := int(n)
		a.in = &v
	}
	if n, ok := m["eval_count"].(float64); ok {
		v := int(n)
		a.out = &v
	}
}

// response reads a whole response of the responses wire: its status, its
// usage, its function calls, and its text when no delta gave it.
func (a *assembler) response(r map[string]any) {
	if s, ok := r["status"].(string); ok {
		a.stop = s
	}
	if u, ok := r["usage"].(map[string]any); ok {
		a.usage(u)
	}
	out, _ := r["output"].([]any)
	for _, x := range out {
		item, _ := x.(map[string]any)
		switch item["type"] {
		case "function_call":
			name, _ := item["name"].(string)
			a.tools = append(a.tools, &ToolCall{Name: name, Arguments: argString(item["arguments"])})
		case "message":
			if a.deltas {
				continue
			}
			parts, _ := item["content"].([]any)
			for _, p := range parts {
				if pm, ok := p.(map[string]any); ok {
					a.addText(argString(pm["text"]))
				}
			}
		}
	}
}

// messages reads one object of the Anthropic Messages wire: an event of
// a stream, or a whole answer. It reports whether the object was one.
// It must come before the Ollama branch: message_start carries a
// "message" field too.
func (a *assembler) messages(m map[string]any) bool {
	index := func() int { n, _ := m["index"].(float64); return int(n) }
	switch m["type"] {
	case "message_start":
		if msg, ok := m["message"].(map[string]any); ok {
			if u, ok := msg["usage"].(map[string]any); ok {
				a.usage(u)
			}
		}
	case "content_block_start":
		b, _ := m["content_block"].(map[string]any)
		switch b["type"] {
		case "text":
			a.addText(argString(b["text"]))
		case "tool_use":
			// A streamed tool call starts with an empty input and gets
			// its JSON in pieces.
			args := ""
			if in, ok := b["input"].(map[string]any); !ok || len(in) > 0 {
				args = argString(b["input"])
			}
			name, _ := b["name"].(string)
			t := &ToolCall{Name: name, Arguments: args}
			a.toolIdx[index()] = t
			a.tools = append(a.tools, t)
		}
	case "content_block_delta":
		d, _ := m["delta"].(map[string]any)
		switch d["type"] {
		case "text_delta":
			a.addText(argString(d["text"]))
		case "input_json_delta":
			if t := a.toolIdx[index()]; t != nil {
				t.Arguments += argString(d["partial_json"])
			}
		}
	case "message_delta":
		if d, ok := m["delta"].(map[string]any); ok {
			if s, ok := d["stop_reason"].(string); ok && s != "" {
				a.stop = s
			}
		}
	case "content_block_stop", "message_stop", "ping":
	case "error":
		// An error event: the Messages wire's overload half way, or the
		// responses wire's.
		e := m["error"]
		if e == nil {
			e = m
		}
		a.streamErr, _ = capText(argString(e), errorCap)
	case "message":
		parts, _ := m["content"].([]any)
		for _, x := range parts {
			p, _ := x.(map[string]any)
			switch p["type"] {
			case "text":
				a.addText(argString(p["text"]))
			case "tool_use":
				name, _ := p["name"].(string)
				a.tools = append(a.tools, &ToolCall{Name: name, Arguments: argString(p["input"])})
			}
		}
		if s, ok := m["stop_reason"].(string); ok && s != "" {
			a.stop = s
		}
	default:
		return false
	}
	return true
}
