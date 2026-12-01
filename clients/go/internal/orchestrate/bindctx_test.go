package orchestrate

import (
	"reflect"
	"testing"
	"time"

	"daisugi-verify/internal/ctxparams"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pyjson"
)

// tests/test_context_bind.py: orchestrate binds a lifted pathway from its
// own process (cwd, COPPICE_PANE_LABEL, the password-database home); with
// no lead it plans fresh.
func TestOrchestrateBindsFromItsOwnProcess(t *testing.T) {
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
	body.Obj.Set("parameters", []any{})
	body.Obj.Value("plan_template").(*pyjson.Object).Value("steps").([]any)[0].(*pyjson.Object).
		Set("command", "grep -rn notes {workspace}/reports/{lead}-{date}.md")
	if why, err := pathways.StorePathway(s, body); why != "" || err != nil {
		t.Fatalf("%q %v", why, err)
	}
	label := func(v string) func(string) (string, bool) {
		return func(k string) (string, bool) { return v, v != "" && k == ctxparams.LeadEnv }
	}
	now := time.Now()
	o := Options{Store: s, MatcherKey: "lexical", Threshold: -1, Prompt: "find the notes",
		DecomposeModel: "anthropic/claude-x",
		BindContext:    ctxparams.CallerContext(nil, label("planner"), "/srv/ws", "/home/u", now)}
	plan := o.maybeReuse()
	if plan == nil {
		t.Fatal("not reused")
	}
	got := plan.Value("steps").([]any)[0].(*pyjson.Object).Value("command")
	want := "grep -rn notes /srv/ws/reports/planner-" + now.Format("2006-01-02") + ".md"
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	o.BindContext = ctxparams.CallerContext(nil, label(""), "/srv/ws", "/home/u", now)
	if o.maybeReuse() != nil {
		t.Fatal("reused with no lead")
	}
}
