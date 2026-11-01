package supervise

import (
	"math/big"
	"testing"
)

// OnUse hears the tokens a claude -p node reports, so a caller such as the
// pure steward can log them per call. A nil OnUse changes nothing.
func TestAgenticOnUseHearsTheNodesTokens(t *testing.T) {
	dir, ws, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	env := agenticEnvelope(t, "env_parent", []string{ws + "/**"}, false)
	var got *big.Int
	calls := 0
	a := &Agentic{Envelope: env, Model: "haiku", Self: "/opt/daisugi", TempDir: tmp,
		Claude: fakeAgent(t, dir, `{"type": "result", "is_error": false, "result": "done", "usage": {"input_tokens": 100, "output_tokens": 20, "cache_read_input_tokens": 3000, "cache_creation_input_tokens": 400}}`),
		OnUse:  func(tokens *big.Int) { got, calls = tokens, calls+1 }}
	r, err := a.Run(agenticStep(ws, []string{"Read"}, nil), 30, 1000)
	if err != nil || r.RC != 0 || r.Stdout != "done" {
		t.Fatalf("got %+v %v", r, err)
	}
	if calls != 1 || got == nil || got.Int64() != 3520 {
		t.Fatalf("OnUse heard %v in %d calls, want 3520 in 1", got, calls)
	}
}
