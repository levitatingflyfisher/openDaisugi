package orchestrate

import (
	"testing"

	"daisugi-verify/internal/pathways"
)

// tests/test_fenced_only_readers.py: a fenced_only local body is reused
// only for a fenced caller (security condition 3); otherwise orchestrate plans
// fresh, as when there is no local body.
func TestOrchestrateReusesAFencedOnlyBodyOnlyForAFencedCaller(t *testing.T) {
	for _, fenced := range []bool{false, true} {
		s := typedTwoHalfStore(t, "find the notes")
		l, err := pathways.OpenLocal(pathways.LocalPath(s.Path))
		if err != nil {
			t.Fatal(err)
		}
		body, err := l.Get("pw")
		l.Close()
		if err != nil || body == nil {
			t.Fatalf("%v %v", body, err)
		}
		body.Obj.Set("fenced_only", true).Set("parameters", []any{})
		if why, err := pathways.StorePathway(s, body); why != "" || err != nil {
			t.Fatalf("%q %v", why, err)
		}
		o := Options{Store: s, MatcherKey: "lexical", Threshold: -1, Prompt: "find the notes",
			DecomposeModel: "anthropic/claude-x", FencedCaller: fenced}
		plan := o.maybeReuse()
		if (plan != nil) != fenced {
			t.Fatalf("fenced=%v: reused %v", fenced, plan != nil)
		}
	}
}
