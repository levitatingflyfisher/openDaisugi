package allotment

import "testing"

func TestReadAnswerReadsABodyAsTheDoorRecordsIt(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"content":"hi there","tool_calls":[{"function":{"name":"put","arguments":"{\"a\":1}"}}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3}}`)
	a := ReadAnswer("application/json", 200, body)
	if a.Output != "hi there" || a.Stop != "stop" || len(a.ToolCalls) != 1 || a.ToolCalls[0].Name != "put" ||
		a.ToolCalls[0].Arguments != `{"a":1}` || a.TokensIn == nil || *a.TokensIn != 7 || a.TokensOut == nil || *a.TokensOut != 3 {
		t.Fatalf("got %+v", a)
	}
	sse := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"b\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	if a := ReadAnswer("text/event-stream", 200, sse); a.Output != "ab" || a.Stop != "stop" {
		t.Fatalf("stream: got %+v", a)
	}
	if a := ReadAnswer("application/json", 500, []byte("boom")); a.Error != "boom" || a.Output != "" {
		t.Fatalf("error: got %+v", a)
	}
}
