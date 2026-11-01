package distill

import (
	"testing"

	"daisugi-verify/internal/pyjson"
)

// The oracle's tests/test_distiller_prompt_size.py: one line per step,
// its type and main field, the same words in every port.
func TestPlanBriefIsTypeAndMainField(t *testing.T) {
	step := func(kv ...any) *pyjson.Object {
		o := pyjson.NewObject()
		for i := 0; i < len(kv); i += 2 {
			o.Set(kv[i].(string), kv[i+1])
		}
		return o
	}
	plan := pyjson.NewObject().Set("steps", []any{
		step("id", "s0", "type", "shell", "command", "ls"),
		step("id", "s1", "type", "shell", "command", "pwd"),
		step("id", "s2", "type", "mcp", "server", "x", "tool", "y"),
		step("id", "s3", "type", "agentic"),
	})
	if got := planBrief(plan); got != "- shell: ls\n- shell: pwd\n- mcp: x/y\n- agentic" {
		t.Fatalf("%q", got)
	}
	if got := planBrief(pyjson.NewObject()); got != "(no steps)" {
		t.Fatalf("%q", got)
	}
}
