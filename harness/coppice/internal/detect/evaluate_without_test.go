package detect

import "testing"

// Claude's line for a wait on background agents sits above its input box.
// With the rule the screen reads working. Without it the screen reads what
// lies under the line: the input box, idle and on the screen.
func TestEvaluateWithoutReadsTheScreenUnderARule(t *testing.T) {
	c, ok := loadedSet(t).For("claude")
	if !ok {
		t.Fatal("no claude manifest")
	}
	in := Input{Screen: "✻ Waiting for 2 background agents to finish\n" +
		"────────────────────\n❯ \n────────────────────\n"}
	got := c.Evaluate(in)
	if !got.Matched || got.RuleID != "background_agents_working" || got.State != StateWorking {
		t.Fatalf("Evaluate = %s %s, want background_agents_working working", got.RuleID, got.State)
	}
	skip := map[string]bool{"background_agents_working": true}
	under := c.EvaluateWithout(in, skip)
	if !under.Matched || under.RuleID != "live_prompt_box" || !under.VisibleIdle || under.Region != "prompt_box_body" {
		t.Fatalf("EvaluateWithout = %+v, want live_prompt_box, idle and visible", under)
	}
	for _, e := range under.Evaluated {
		if skip[e.ID] {
			t.Fatalf("a skipped rule was evaluated: %+v", e)
		}
	}
	// Skipping nothing is Evaluate.
	if same := c.EvaluateWithout(in, nil); same.RuleID != got.RuleID || len(same.Evaluated) != len(got.Evaluated) {
		t.Fatalf("EvaluateWithout(nil) = %s, want %s", same.RuleID, got.RuleID)
	}
}
