package allotment

import (
	"reflect"
	"testing"
)

func TestSynthAnswerRoundTripsThroughReadAnswer(t *testing.T) {
	routes := []struct {
		route string
		tools bool
	}{
		{"/v1/chat/completions", true},
		{"/v1/completions", false},
		{"/v1/responses", true},
		{"/v1/messages", true},
		{"/api/chat", true},
		{"/api/generate", false},
	}
	for _, tc := range routes {
		for _, stream := range []bool{false, true} {
			req := []byte(`{"model":"big-m"}`)
			if stream {
				req = []byte(`{"model":"big-m","stream":true}`)
			}
			want := Answer{Output: `{"id":"4f3a9b21","parts":3}`}
			ct, body, ok := SynthAnswer(tc.route, req, "script", want)
			if !ok {
				t.Fatalf("%s stream=%v: not synthesized", tc.route, stream)
			}
			got := ReadAnswer(ct, 200, body)
			if got.Output != want.Output {
				t.Errorf("%s stream=%v: output %q, want %q (ct=%s body=%s)", tc.route, stream, got.Output, want.Output, ct, body)
			}
			if got.TokensIn == nil || *got.TokensIn != 0 || got.TokensOut == nil || *got.TokensOut != 0 {
				t.Errorf("%s stream=%v: tokens (%v, %v), want (0, 0)", tc.route, stream, got.TokensIn, got.TokensOut)
			}
			if !tc.tools {
				continue
			}
			wantTools := Answer{
				Output:    "checking",
				ToolCalls: []ToolCall{{Name: "lookup", Arguments: `{"id":"4f3a9b21"}`}},
			}
			ct, body, ok = SynthAnswer(tc.route, req, "script", wantTools)
			if !ok {
				t.Fatalf("%s tools stream=%v: not synthesized", tc.route, stream)
			}
			got = ReadAnswer(ct, 200, body)
			if got.Output != wantTools.Output || !reflect.DeepEqual(got.ToolCalls, wantTools.ToolCalls) {
				t.Errorf("%s tools stream=%v: got (%q, %+v), want (%q, %+v)\nbody=%s",
					tc.route, stream, got.Output, got.ToolCalls, wantTools.Output, wantTools.ToolCalls, body)
			}
		}
	}
	if _, _, ok := SynthAnswer("/v1/embeddings", []byte(`{}`), "script", Answer{}); ok {
		t.Fatal("embeddings route should not synthesize")
	}
}
