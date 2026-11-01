package distill

import (
	"fmt"
	"os"
	"testing"

	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
)

// tests/test_fenced_origin.py: one trace a fenced pane caused, or one whose
// body does not load, marks the distilled pathway fenced_only; the row and
// the local body both keep the mark.

func (f *tendFloor) originTrace(t *testing.T, i int, origin *pyjson.Object) {
	t.Helper()
	task := fmt.Sprintf("find stale tmp files run %d", i)
	env := obj(t, pmodel.Envelope, fmt.Sprintf(`{"id":"env_%d","generated_by":"test","task":%q,`+
		`"permissions":{"shell":true,"shell_allowlist":["find"],"file_read":["**"],"file_write":["**"]}}`, i, task))
	plan := obj(t, pmodel.ActionPlan, fmt.Sprintf(`{"id":"plan_%d","source":"t","task":%q,`+
		`"steps":[{"id":"s1","type":"shell","command":"find /tmp"}]}`, i, task))
	res := pyjson.NewObject().Set("ok", true).Set("violations", []any{}).Set("warnings", []any{}).
		Set("envelope_id", fmt.Sprintf("env_%d", i)).Set("plan_id", fmt.Sprintf("plan_%d", i)).Set("duration_ms", 0.1)
	if err := f.j.LogOrigin(task, env, plan, res, fmt.Sprintf("trace_%d", i),
		fmt.Sprintf("2026-11-14T10:00:0%dZ", i), origin); err != nil {
		t.Fatal(err)
	}
}

func (f *tendFloor) onlyPathway(t *testing.T) (row, body *pathways.Pathway) {
	t.Helper()
	all, err := f.s.ReadAll(nil)
	if err != nil || len(all) != 1 {
		t.Fatalf("%v %v", all, err)
	}
	body, err = pathways.LocalPathway(f.s, all[0].ID())
	if err != nil || body == nil {
		t.Fatalf("%v %v", body, err)
	}
	return all[0], body
}

func TestOneFencedTraceMarksThePathway(t *testing.T) {
	f := newTendFloor(t)
	f.originTrace(t, 0, nil)
	f.originTrace(t, 1, pyjson.NewObject().Set("fenced", true).Set("pane", "lead-1"))
	f.originTrace(t, 2, nil)
	if rep, _ := f.tend(t, true); rep.Created != 1 {
		t.Fatalf("%+v", rep)
	}
	row, body := f.onlyPathway(t)
	if row.Obj.Value("fenced_only") != true || body.Obj.Value("fenced_only") != true {
		t.Fatalf("row %v body %v", row.Obj.Value("fenced_only"), body.Obj.Value("fenced_only"))
	}
}

func TestUnfencedTracesLeaveThePathwayUnmarked(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		f.originTrace(t, i, nil)
	}
	if rep, _ := f.tend(t, true); rep.Created != 1 {
		t.Fatalf("%+v", rep)
	}
	row, body := f.onlyPathway(t)
	if row.Obj.Value("fenced_only") != nil || body.Obj.Value("fenced_only") != nil {
		t.Fatal("marked")
	}
}

func TestATraceWhoseBodyDoesNotLoadCountsAsFenced(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		f.originTrace(t, i, nil)
	}
	// The oldest trace (a test-set one) has lost its body.
	if err := os.Remove(f.j.TracePath("trace_0")); err != nil {
		t.Fatal(err)
	}
	if rep, _ := f.tend(t, true); rep.Created != 1 {
		t.Fatalf("%+v", rep)
	}
	if row, _ := f.onlyPathway(t); row.Obj.Value("fenced_only") != true {
		t.Fatal("not marked")
	}
}
