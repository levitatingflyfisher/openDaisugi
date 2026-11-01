package allotment

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Wire-agnostic HTTP response synthesizer for local script rules
// (ADR-0036, points 2(a) and 2(c)). When a verified script answers a
// call at the door, the caller receives a valid response in the exact
// wire format and streaming mode it requested, with zero token counts.

// SynthAnswer formats ans as an HTTP response body and content type
// matching route and the caller's request body (JSON, SSE or NDJSON).
// ok is false for routes that have no text/tool answer wire.
func SynthAnswer(route string, reqBody []byte, model string, ans Answer) (contentType string, body []byte, ok bool) {
	stream := wantsStream(route, reqBody)
	stop := ans.Stop
	if stop == "" {
		stop = "stop"
	}
	switch route {
	case "/v1/chat/completions":
		ct, b := synthChatCompletions(model, ans, stop, stream)
		return ct, b, true
	case "/v1/completions":
		ct, b := synthCompletions(model, ans, stop, stream)
		return ct, b, true
	case "/v1/responses":
		ct, b := synthResponses(model, ans, stream)
		return ct, b, true
	case "/v1/messages":
		ct, b := synthMessages(model, ans, stop, stream)
		return ct, b, true
	case "/api/chat":
		ct, b := synthOllamaChat(model, ans, stop, stream)
		return ct, b, true
	case "/api/generate":
		ct, b := synthOllamaGenerate(model, ans, stop, stream)
		return ct, b, true
	default:
		return "", nil, false
	}
}

// WriteSynthAnswer writes a synthesized 200 OK answer to w.
func WriteSynthAnswer(w http.ResponseWriter, route string, reqBody []byte, model string, ans Answer) bool {
	ct, body, ok := SynthAnswer(route, reqBody, model, ans)
	if !ok {
		return false
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	return true
}

func wantsStream(route string, reqBody []byte) bool {
	var m map[string]any
	if json.Unmarshal(reqBody, &m) != nil {
		return false
	}
	if s, ok := m["stream"].(bool); ok {
		return s
	}
	// Ollama /api/chat and /api/generate default stream to true only when
	// omitted, but callers using JSON decoders accept a single NDJSON/JSON
	// object either way. Keep non-stream JSON unless stream: true is set.
	_ = route
	return false
}

func mustJSON(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func sseEvent(event string, payload any) []byte {
	var b bytes.Buffer
	if event != "" {
		b.WriteString("event: ")
		b.WriteString(event)
		b.WriteByte('\n')
	}
	b.WriteString("data: ")
	b.Write(mustJSON(payload))
	b.WriteString("\n\n")
	return b.Bytes()
}

func openaiToolCalls(tools []ToolCall, withIndex bool) []map[string]any {
	if len(tools) == 0 {
		return nil
	}
	out := make([]map[string]any, len(tools))
	for i, tc := range tools {
		entry := map[string]any{
			"id":   fmt.Sprintf("call_script_%d", i),
			"type": "function",
			"function": map[string]any{
				"name":      tc.Name,
				"arguments": tc.Arguments,
			},
		}
		if withIndex {
			entry["index"] = i
		}
		out[i] = entry
	}
	return out
}

func synthChatCompletions(model string, ans Answer, stop string, stream bool) (string, []byte) {
	if !stream {
		msg := map[string]any{"role": "assistant", "content": ans.Output}
		if tcs := openaiToolCalls(ans.ToolCalls, false); len(tcs) > 0 {
			msg["tool_calls"] = tcs
			if stop == "stop" {
				stop = "tool_calls"
			}
		}
		payload := map[string]any{
			"id":     "chatcmpl-script",
			"object": "chat.completion",
			"model":  model,
			"choices": []any{map[string]any{
				"index":         0,
				"message":       msg,
				"finish_reason": stop,
			}},
			"usage": map[string]any{
				"prompt_tokens":     0,
				"completion_tokens": 0,
				"total_tokens":      0,
			},
		}
		return "application/json", append(mustJSON(payload), '\n')
	}
	var b bytes.Buffer
	delta := map[string]any{"role": "assistant"}
	if ans.Output != "" {
		delta["content"] = ans.Output
	}
	if tcs := openaiToolCalls(ans.ToolCalls, true); len(tcs) > 0 {
		delta["tool_calls"] = tcs
		if stop == "stop" {
			stop = "tool_calls"
		}
	}
	b.Write(sseEvent("", map[string]any{
		"id":      "chatcmpl-script",
		"object":  "chat.completion.chunk",
		"model":   model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}},
	}))
	b.Write(sseEvent("", map[string]any{
		"id":      "chatcmpl-script",
		"object":  "chat.completion.chunk",
		"model":   model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": stop}},
		"usage":   map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
	}))
	b.WriteString("data: [DONE]\n\n")
	return "text/event-stream", b.Bytes()
}

func synthCompletions(model string, ans Answer, stop string, stream bool) (string, []byte) {
	if !stream {
		payload := map[string]any{
			"id":      "cmpl-script",
			"object":  "text_completion",
			"model":   model,
			"choices": []any{map[string]any{"index": 0, "text": ans.Output, "finish_reason": stop}},
			"usage":   map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
		}
		return "application/json", append(mustJSON(payload), '\n')
	}
	var b bytes.Buffer
	b.Write(sseEvent("", map[string]any{
		"id":      "cmpl-script",
		"object":  "text_completion",
		"model":   model,
		"choices": []any{map[string]any{"index": 0, "text": ans.Output, "finish_reason": stop}},
		"usage":   map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
	}))
	b.WriteString("data: [DONE]\n\n")
	return "text/event-stream", b.Bytes()
}

func synthResponses(model string, ans Answer, stream bool) (string, []byte) {
	var out []any
	if ans.Output != "" {
		out = append(out, map[string]any{
			"type": "message",
			"role": "assistant",
			"content": []any{map[string]any{
				"type": "output_text",
				"text": ans.Output,
			}},
		})
	}
	for i, tc := range ans.ToolCalls {
		out = append(out, map[string]any{
			"type":      "function_call",
			"call_id":   fmt.Sprintf("call_script_%d", i),
			"name":      tc.Name,
			"arguments": tc.Arguments,
		})
	}
	resp := map[string]any{
		"id":     "resp-script",
		"object": "response",
		"model":  model,
		"status": "completed",
		"output": out,
		"usage":  map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0},
	}
	if !stream {
		return "application/json", append(mustJSON(resp), '\n')
	}
	var b bytes.Buffer
	if ans.Output != "" {
		b.Write(sseEvent("response.output_text.delta", map[string]any{
			"type":  "response.output_text.delta",
			"delta": ans.Output,
		}))
	}
	b.Write(sseEvent("response.completed", map[string]any{
		"type":     "response.completed",
		"response": resp,
	}))
	return "text/event-stream", b.Bytes()
}

func synthMessages(model string, ans Answer, stop string, stream bool) (string, []byte) {
	stopReason := stop
	if stopReason == "stop" {
		stopReason = "end_turn"
	}
	if len(ans.ToolCalls) > 0 && stopReason == "end_turn" {
		stopReason = "tool_use"
	}
	parseToolInput := func(args string) any {
		var v any
		if strings.TrimSpace(args) != "" && json.Unmarshal([]byte(args), &v) == nil {
			return v
		}
		return map[string]any{}
	}
	if !stream {
		var content []any
		if ans.Output != "" {
			content = append(content, map[string]any{"type": "text", "text": ans.Output})
		}
		for i, tc := range ans.ToolCalls {
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    fmt.Sprintf("toolu_script_%d", i),
				"name":  tc.Name,
				"input": parseToolInput(tc.Arguments),
			})
		}
		payload := map[string]any{
			"id":          "msg-script",
			"type":        "message",
			"role":        "assistant",
			"model":       model,
			"content":     content,
			"stop_reason": stopReason,
			"usage":       map[string]any{"input_tokens": 0, "output_tokens": 0},
		}
		return "application/json", append(mustJSON(payload), '\n')
	}
	var b bytes.Buffer
	b.Write(sseEvent("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":    "msg-script",
			"type":  "message",
			"role":  "assistant",
			"model": model,
			"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
		},
	}))
	idx := 0
	if ans.Output != "" {
		b.Write(sseEvent("content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         idx,
			"content_block": map[string]any{"type": "text", "text": ""},
		}))
		b.Write(sseEvent("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": idx,
			"delta": map[string]any{"type": "text_delta", "text": ans.Output},
		}))
		b.Write(sseEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx}))
		idx++
	}
	for i, tc := range ans.ToolCalls {
		b.Write(sseEvent("content_block_start", map[string]any{
			"type":  "content_block_start",
			"index": idx,
			"content_block": map[string]any{
				"type":  "tool_use",
				"id":    fmt.Sprintf("toolu_script_%d", i),
				"name":  tc.Name,
				"input": map[string]any{},
			},
		}))
		if tc.Arguments != "" {
			b.Write(sseEvent("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": idx,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": tc.Arguments},
			}))
		}
		b.Write(sseEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx}))
		idx++
	}
	b.Write(sseEvent("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason},
		"usage": map[string]any{"output_tokens": 0},
	}))
	b.Write(sseEvent("message_stop", map[string]any{"type": "message_stop"}))
	return "text/event-stream", b.Bytes()
}

func synthOllamaChat(model string, ans Answer, stop string, stream bool) (string, []byte) {
	msg := map[string]any{"role": "assistant", "content": ans.Output}
	if len(ans.ToolCalls) > 0 {
		var tcs []map[string]any
		for _, tc := range ans.ToolCalls {
			var args any = tc.Arguments
			var parsed any
			if json.Unmarshal([]byte(tc.Arguments), &parsed) == nil {
				args = parsed
			}
			tcs = append(tcs, map[string]any{"function": map[string]any{"name": tc.Name, "arguments": args}})
		}
		msg["tool_calls"] = tcs
	}
	if !stream {
		payload := map[string]any{
			"model":             model,
			"message":           msg,
			"done":              true,
			"done_reason":       stop,
			"prompt_eval_count": 0,
			"eval_count":        0,
		}
		return "application/json", append(mustJSON(payload), '\n')
	}
	var b bytes.Buffer
	b.Write(mustJSON(map[string]any{"model": model, "message": msg, "done": false}))
	b.WriteByte('\n')
	b.Write(mustJSON(map[string]any{
		"model":             model,
		"message":           map[string]any{"role": "assistant", "content": ""},
		"done":              true,
		"done_reason":       stop,
		"prompt_eval_count": 0,
		"eval_count":        0,
	}))
	b.WriteByte('\n')
	return "application/x-ndjson", b.Bytes()
}

func synthOllamaGenerate(model string, ans Answer, stop string, stream bool) (string, []byte) {
	if !stream {
		payload := map[string]any{
			"model":             model,
			"response":          ans.Output,
			"done":              true,
			"done_reason":       stop,
			"prompt_eval_count": 0,
			"eval_count":        0,
		}
		return "application/json", append(mustJSON(payload), '\n')
	}
	var b bytes.Buffer
	b.Write(mustJSON(map[string]any{"model": model, "response": ans.Output, "done": false}))
	b.WriteByte('\n')
	b.Write(mustJSON(map[string]any{
		"model":             model,
		"response":          "",
		"done":              true,
		"done_reason":       stop,
		"prompt_eval_count": 0,
		"eval_count":        0,
	}))
	b.WriteByte('\n')
	return "application/x-ndjson", b.Bytes()
}
