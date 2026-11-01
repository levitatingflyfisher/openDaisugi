package envgen

import (
	"testing"

	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
)

// tests/test_context_params.py: a path hole's bound name, the part after
// its directory, may not hold a "/" or "..": the value cannot leave its
// folder.
func TestAPathHoleValueMayNotHoldASlashOrDotDot(t *testing.T) {
	v, err := pmodel.ValidateJSON("ActionPlan", pmodel.ActionPlan,
		`{"id":"p","source":"t","task":"t","steps":[{"id":"s1","type":"file_write","path":"/w/r/a.md","content":""}]}`)
	if err != nil {
		t.Fatal(err)
	}
	plan := v.(*pyjson.Object)
	hole := []*pyjson.Object{pyjson.NewObject().Set("name", "p").Set("step_index", pyjson.Int{Text: "0"}).
		Set("step_id", "s1").Set("field", "path").Set("head", "/w/r").Set("observed", []any{})}
	bind := func(value string) *pyjson.Object {
		bound, err := ApplyBindings(plan, hole, pyjson.NewObject().Set("p", value))
		if err != nil {
			t.Fatal(err)
		}
		return bound
	}
	if b := bind("/w/r/b.md"); b == nil || b.Value("steps").([]any)[0].(*pyjson.Object).Value("path") != "/w/r/b.md" {
		t.Fatalf("a plain name was refused: %v", b)
	}
	for _, bad := range []string{"/w/r/..", "/w/r/a..md", "/w/r/.", "/w/r/", "/w/r/x/b.md"} {
		if bind(bad) != nil {
			t.Fatalf("%q was bound", bad)
		}
	}
}
