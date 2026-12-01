package allotment

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

// The Anthropic Messages wire, as Claude Code and sprig's anthropic wire
// send it: POST /v1/messages (Claude Code adds ?beta=true), the answer a
// stream of named SSE events.

const fakeOAuth = "sk-ant-oat01-fake-0123456789abcdefOAUTH"

// writeEvents writes SSE events as the Messages API names them: an
// event line, a data line and a blank line each, flushed one by one.
func writeEvents(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	for _, ev := range events {
		typ := ev[strings.Index(ev, `"type":"`)+8:]
		typ = typ[:strings.IndexByte(typ, '"')]
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ, ev)
		w.(http.Flusher).Flush()
	}
}

func TestTheDoorRecordsAMessagesStreamJoined(t *testing.T) {
	r := newRecordRig(t, nil, func(w http.ResponseWriter, q *http.Request) {
		writeEvents(w,
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[],"stop_reason":null,"usage":{"input_tokens":25,"cache_creation_input_tokens":7,"cache_read_input_tokens":100,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Let me see."}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"c2ln"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"ping"}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hel"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"lo"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"Read","input":{}}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":""}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\": \"/a"}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"}"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":15}}`,
			`{"type":"message_stop"}`,
		)
	})
	body := `{"model":"claude-x","max_tokens":100,"stream":true,"system":[{"type":"text","text":"Be brief."}],"messages":[{"role":"user","content":"Say hello to 42"}]}`
	if code, _ := r.post(t, "/v1/messages?beta=true", body, "x-api-key", fakeKey, "anthropic-version", "2023-06-01"); code != 200 {
		t.Fatalf("exit %d", code)
	}
	recs, _ := r.records(t)
	if len(recs) != 1 {
		t.Fatalf("%d records, want 1", len(recs))
	}
	c := recs[0]
	if c.Door != "bifrost" || c.Route != "/v1/messages" || c.Model != "claude-x" || c.Status != 200 || c.Error != "" {
		t.Fatalf("the record is %+v", c)
	}
	if c.Output != "Hello" || c.Stop != "tool_use" {
		t.Fatalf("the output was assembled as %q, stop %q", c.Output, c.Stop)
	}
	if c.TokensIn == nil || *c.TokensIn != 25 || c.TokensOut == nil || *c.TokensOut != 15 {
		t.Fatalf("tokens in %v, out %v", c.TokensIn, c.TokensOut)
	}
	if c.CacheReadTokens == nil || *c.CacheReadTokens != 100 || c.CacheWriteTokens == nil || *c.CacheWriteTokens != 7 {
		t.Fatalf("cache read %v, write %v", c.CacheReadTokens, c.CacheWriteTokens)
	}
	if len(c.ToolCalls) != 1 || c.ToolCalls[0].Name != "Read" || c.ToolCalls[0].Arguments != `{"file_path": "/a"}` {
		t.Fatalf("the tool calls are %+v", c.ToolCalls)
	}
	if string(c.Request) != body || c.Template != TemplateHash([]byte(body)) {
		t.Fatalf("the request is %s, template %s", c.Request, c.Template)
	}
}

// sprig's anthropic wire asks for no stream: the answer is one message.
func TestTheDoorRecordsAMessagesAnswerThatIsNotStreamed(t *testing.T) {
	r := newRecordRig(t, nil, func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_2","type":"message","role":"assistant","model":"claude-x",`+
			`"content":[{"type":"text","text":"Writing it."},{"type":"tool_use","id":"t1","name":"write","input":{"path":"a","content":"b"}}],`+
			`"stop_reason":"tool_use","usage":{"input_tokens":30,"output_tokens":9,"cache_read_input_tokens":0}}`)
	})
	r.post(t, "/v1/messages", `{"model":"claude-x","max_tokens":10,"messages":[{"role":"user","content":[{"type":"text","text":"make a file"}]}]}`)
	recs, _ := r.records(t)
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	c := recs[0]
	if c.Output != "Writing it." || c.Stop != "tool_use" || *c.TokensIn != 30 || *c.TokensOut != 9 || c.CacheReadTokens == nil || *c.CacheReadTokens != 0 {
		t.Fatalf("the record is %+v", c)
	}
	if len(c.ToolCalls) != 1 || c.ToolCalls[0].Name != "write" || c.ToolCalls[0].Arguments != `{"content":"b","path":"a"}` {
		t.Fatalf("the tool calls are %+v", c.ToolCalls)
	}
}

// An error event in a stream that began with 200 (an overload half way)
// is the call's error.
func TestTheDoorRecordsAnErrorEventInAMessagesStream(t *testing.T) {
	r := newRecordRig(t, nil, func(w http.ResponseWriter, q *http.Request) {
		writeEvents(w,
			`{"type":"message_start","message":{"usage":{"input_tokens":3,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Par"}}`,
			`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
		)
	})
	r.post(t, "/v1/messages", `{"model":"claude-x","stream":true,"messages":[{"role":"user","content":"x"}]}`)
	recs, _ := r.records(t)
	c := recs[0]
	if c.Status != 200 || c.Output != "Par" || !strings.Contains(c.Error, "overloaded_error") || !strings.Contains(c.Error, "Overloaded") {
		t.Fatalf("the record is %+v", c)
	}
}

// The first event of a Messages stream reaches the caller before the
// upstream has written the last.
func TestTheRecordDoorStreamsMessagesEventByEvent(t *testing.T) {
	release := make(chan struct{})
	r := newRecordRig(t, nil, func(w http.ResponseWriter, q *http.Request) {
		writeEvents(w,
			`{"type":"message_start","message":{"usage":{"input_tokens":3,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"one"}}`,
		)
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			return
		}
		writeEvents(w,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" two"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		)
	})
	req, _ := http.NewRequest("POST", r.door.URL+"/v1/messages?beta=true",
		strings.NewReader(`{"model":"claude-x","stream":true,"messages":[{"role":"user","content":"x"}]}`))
	req.Header.Set("Authorization", "Bearer "+fakeOAuth)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(resp.Body)
	var seen strings.Builder
	for !strings.Contains(seen.String(), `"text":"one"`) {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("the first events did not come before the last was written: %q %v", seen.String(), err)
		}
		seen.WriteString(line)
	}
	close(release)
	io.ReadAll(br)
	resp.Body.Close()
	recs, _ := r.records(t)
	if len(recs) != 1 || recs[0].Output != "one two" || recs[0].Stop != "end_turn" {
		t.Fatalf("the records are %+v", recs)
	}
}

// Claude Code's headers reach the upstream untouched: an API key in
// x-api-key, a subscription login's OAuth token in Authorization, the
// anthropic-version and anthropic-beta headers (the OAuth capability
// rides in anthropic-beta). None of the keys is written down. Token
// counting passes and is not recorded.
func TestTheRecordDoorPassesAnthropicHeadersAndNeverRecordsTheKeys(t *testing.T) {
	r := newRecordRig(t, nil, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v1/messages/count_tokens" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"input_tokens":12}`)
			return
		}
		if q.Header.Get("x-api-key") == "" && q.Header.Get("Authorization") == "" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("anthropic-ratelimit-unified-status", "allowed")
		writeEvents(w,
			`{"type":"message_start","message":{"usage":{"input_tokens":3,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		)
	})
	beta := "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14"
	msg := `{"model":"claude-x","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	if code, _ := r.post(t, "/v1/messages?beta=true", msg,
		"x-api-key", fakeKey, "anthropic-version", "2023-06-01", "anthropic-beta", beta); code != 200 {
		t.Fatalf("the API-key call: exit %d", code)
	}
	if code, _ := r.post(t, "/v1/messages?beta=true", msg,
		"Authorization", "Bearer "+fakeOAuth, "anthropic-version", "2023-06-01", "anthropic-beta", beta,
		"x-claude-code-session-id", "s-1"); code != 200 {
		t.Fatalf("the OAuth call: exit %d", code)
	}
	if code, body := r.post(t, "/v1/messages/count_tokens?beta=true", `{"model":"claude-x","messages":[{"role":"user","content":"hi"}]}`,
		"Authorization", "Bearer "+fakeOAuth, "anthropic-version", "2023-06-01"); code != 200 || body != `{"input_tokens":12}` {
		t.Fatalf("count_tokens: exit %d %q", code, body)
	}
	byKey := <-r.got
	byOAuth := <-r.got
	counted := <-r.got
	if byKey.Header.Get("x-api-key") != fakeKey || byKey.Header.Get("anthropic-version") != "2023-06-01" ||
		byKey.Header.Get("anthropic-beta") != beta || byKey.URL.RawQuery != "beta=true" {
		t.Fatalf("the API-key call reached the upstream as %s %v", byKey.URL, byKey.Header)
	}
	if byOAuth.Header.Get("Authorization") != "Bearer "+fakeOAuth || byOAuth.Header.Get("anthropic-beta") != beta ||
		byOAuth.Header.Get("x-claude-code-session-id") != "s-1" {
		t.Fatalf("the OAuth call reached the upstream with %v", byOAuth.Header)
	}
	if counted.URL.Path != "/v1/messages/count_tokens" || counted.Header.Get("Authorization") != "Bearer "+fakeOAuth {
		t.Fatalf("count_tokens reached the upstream as %s %v", counted.URL, counted.Header)
	}
	recs, raw := r.records(t)
	for _, s := range []string{fakeKey, fakeOAuth, "Bearer", "oauth-2025"} {
		if strings.Contains(raw, s) {
			t.Fatalf("the record holds %q:\n%s", s, raw)
		}
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Time < recs[j].Time })
	if len(recs) != 2 || recs[0].Route != "/v1/messages" || recs[1].Route != "/v1/messages" || recs[0].Output != "ok" {
		t.Fatalf("the records are %+v", recs)
	}
}

// The local door claims the card for a Messages call like any other
// model call (a local server may speak the Anthropic wire), and passes
// token counting under the same rule, unrecorded.
func TestTheLocalDoorClaimsForMessagesAndCountsTokensUnrecorded(t *testing.T) {
	ledger := &fakeDoorLedger{runs: map[string]bool{}}
	r := newRecordRig(t, ledger, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v1/messages/count_tokens" {
			io.WriteString(w, `{"input_tokens":2}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"type":"message","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn"}`)
	})
	r.post(t, "/v1/messages", `{"model":"m","messages":[{"role":"user","content":"x"}]}`)
	r.post(t, "/v1/messages/count_tokens", `{"model":"m","messages":[{"role":"user","content":"x"}]}`)
	recs, _ := r.records(t)
	if got := ledger.claims(); len(got) != 2 || got[0] != "door m" {
		t.Fatalf("the door claimed %v", got)
	}
	if len(recs) != 1 || recs[0].Route != "/v1/messages" || recs[0].Output != "hi" {
		t.Fatalf("the records are %+v", recs)
	}
}

func TestTheMessagesTemplateMasksLikeTheOtherWires(t *testing.T) {
	chat := `{"model":"m","messages":[{"role":"system","content":"Summarize the node."},` +
		`{"role":"user","content":"Node 1234 (id a1b2c3d4e5f6) said \"hello there\" in 3.5 s."}]}`
	a := `{"model":"claude-x","system":"Summarize the node.","messages":[` +
		`{"role":"user","content":"Node 1234 (id a1b2c3d4e5f6) said \"hello there\" in 3.5 s."}]}`
	// Renumbered, with the system as blocks, Claude Code's attribution
	// block first (its fingerprint changes with each conversation), an
	// answer and a tool result in between: the same template.
	b := `{"model":"claude-y","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.300.a7f; cc_entrypoint=cli; cch=9c3e1;"},` +
		`{"type":"text","text":"Summarize the node.","cache_control":{"type":"ephemeral"}}],"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"Node 98 (id 0f9e8d7c6b) said \"something else\" in 120 s."}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{"p":"x"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"file text 77"}]}]}`
	c := `{"model":"claude-x","system":"Translate the node.","messages":[` +
		`{"role":"user","content":"Node 1234 (id a1b2c3d4e5f6) said \"hello there\" in 3.5 s."}]}`
	ha, hb, hc := TemplateHash([]byte(a)), TemplateHash([]byte(b)), TemplateHash([]byte(c))
	if ha != hb {
		t.Fatalf("a renumbered Messages input changed the template:\n%q\n%q", TemplateText([]byte(a)), TemplateText([]byte(b)))
	}
	if ha != TemplateHash([]byte(chat)) {
		t.Fatal("the Messages wire gives another template than the chat wire")
	}
	if ha == hc {
		t.Fatal("a new instruction kept the template")
	}
}
