package tracejournal

import (
	"os"
	"strings"
	"testing"

	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
)

// tests/test_fenced_origin.py: a trace a fenced pane caused records its
// origin, last in the body; every other body is as before.

func originParts(t *testing.T) (env, plan, res *pyjson.Object) {
	t.Helper()
	e, err := pmodel.ValidateJSON("Envelope", pmodel.Envelope,
		`{"id":"env_1","generated_by":"test","task":"t","permissions":{"shell":true}}`)
	if err != nil {
		t.Fatal(err)
	}
	res = pyjson.NewObject().Set("ok", true).Set("violations", []any{}).Set("warnings", []any{}).
		Set("envelope_id", "env_1").Set("plan_id", "plan_1").Set("duration_ms", 0.1)
	return e.(*pyjson.Object), plan1(t), res
}

func plan1(t *testing.T) *pyjson.Object {
	return plan(t, `{"id":"plan_1","source":"t","task":"t","steps":[{"id":"s1","type":"shell","command":"ls"}]}`)
}

func fencedOrigin() *pyjson.Object {
	return pyjson.NewObject().Set("fenced", true).Set("pane", "lead-1")
}

func TestOriginRoundTripsThroughTheJournal(t *testing.T) {
	j, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	env, p, res := originParts(t)
	if err := j.LogOrigin("t", env, p, res, "t-fenced", "2026-11-15T00:00:00Z", fencedOrigin()); err != nil {
		t.Fatal(err)
	}
	if err := j.Log("t", env, p, res, "t-plain", "2026-11-15T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	rec, err := j.LoadTrace("t-fenced")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Origin == nil || pyjson.Dumps(rec.Origin, true) != pyjson.Dumps(fencedOrigin(), true) {
		t.Fatalf("origin %v", rec.Origin)
	}
	plain, err := j.LoadTrace("t-plain")
	if err != nil || plain.Origin != nil {
		t.Fatalf("%v %v", plain.Origin, err)
	}
	b, _ := os.ReadFile(j.TracePath("t-fenced"))
	if !strings.HasSuffix(string(b), "origin:\n  fenced: true\n  pane: lead-1\n") {
		t.Fatalf("body ends %q", b[len(b)-60:])
	}
	b, _ = os.ReadFile(j.TracePath("t-plain"))
	if strings.Contains(string(b), "origin:") {
		t.Fatal("an unfenced body holds an origin")
	}
}

func TestOriginRoundTripsThroughLogRun(t *testing.T) {
	j, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	env, p, res := originParts(t)
	sess := pyjson.NewObject().Set("id", "run_1").Set("status", "succeeded")
	r := Run{Task: "t", Env: env, Plan: p, Verification: res, Session: sess, RunID: "run_1", Status: "succeeded",
		Origin: fencedOrigin()}
	if err := j.LogRun(r, "t-run", "2026-11-15T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	rec, err := j.LoadTrace("t-run")
	if err != nil || !IsFencedOrigin(rec.Origin) || rec.Origin.(*pyjson.Object).Value("pane") != "lead-1" {
		t.Fatalf("%v %v", rec, err)
	}
}

func TestWhatCountsAsAFencedOrigin(t *testing.T) {
	for _, c := range []struct {
		in   any
		want bool
	}{
		{nil, false},
		{fencedOrigin(), true},
		{pyjson.NewObject().Set("fenced", false), false},
		{pyjson.NewObject().Set("pane", "p"), true},
		{"odd", true},
	} {
		if got := IsFencedOrigin(c.in); got != c.want {
			t.Errorf("IsFencedOrigin(%v) = %v", c.in, got)
		}
	}
}
