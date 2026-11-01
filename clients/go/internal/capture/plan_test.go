package capture

import (
	"testing"

	"daisugi-verify/internal/pyjson"
)

// A record of a type no client knows makes no step, and the next step
// depends on the last step made, as the oracle's _records_to_steps does.
func TestARecordOfUnknownTypeLeavesNoDanglingDependency(t *testing.T) {
	recs := []*pyjson.Object{
		pyjson.NewObject().Set("step_type", "shell").Set("command", "ls"),
		pyjson.NewObject().Set("step_type", "todo"),
		pyjson.NewObject().Set("step_type", "shell").Set("command", "pwd"),
	}
	plan, err := Plan(recs, "t")
	if err != nil {
		t.Fatal(err)
	}
	v, _ := plan.Get("steps")
	steps := v.([]any)
	if len(steps) != 2 {
		t.Fatalf("steps %v", steps)
	}
	last := steps[1].(*pyjson.Object)
	id, _ := last.Get("id")
	deps, _ := last.Get("depends_on")
	if id != "s2" || len(deps.([]any)) != 1 || deps.([]any)[0] != "s0" {
		t.Fatalf("id %v depends_on %v", id, deps)
	}
}
