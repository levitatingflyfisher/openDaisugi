package distill

import (
	"fmt"
	"testing"

	"daisugi-verify/internal/garden"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/tracejournal"
)

// run is one train trace whose envelope admits exactly its own command,
// as a captured session's inferred envelope does.
func run(t *testing.T, i int, heads, command string) *tracejournal.Record {
	t.Helper()
	env := obj(t, pmodel.Envelope, fmt.Sprintf(`{"id":"env_%d","generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":%s,"file_read":["**"],"file_write":["**"]}}`, i, heads))
	plan := obj(t, pmodel.ActionPlan, fmt.Sprintf(`{"id":"p%d","source":"s","task":"t","steps":[{"id":"s1","type":"shell","command":%q}]}`, i, command))
	return &tracejournal.Record{Envelope: env, Plan: plan}
}

func shared(recs []*tracejournal.Record) *pyjson.Object {
	perms := make([]*pyjson.Object, len(recs))
	for i, r := range recs {
		perms[i] = r.Envelope.Value("permissions").(*pyjson.Object)
	}
	return garden.IntersectPermissions(perms)
}

// The cluster's envelope is the permissions every train run shares. One
// run used git, the others only find. The template is the last run whose
// plan fits; before, the last run was taken whatever it used, and the
// cluster was dropped ("'git' not in allowlist").
func TestTheTemplateIsARunThatFitsTheSharedPermissions(t *testing.T) {
	recs := []*tracejournal.Record{run(t, 0, `["find"]`, "find /tmp"), run(t, 1, `["find"]`, "find /var"),
		run(t, 2, `["find","git"]`, "git status")}
	d := &Distiller{Opt: Options{Z3TimeoutMs: 500}}
	rep, env, err := d.representative(recs, shared(recs))
	if err != nil {
		t.Fatal(err)
	}
	if rep != recs[1] {
		t.Fatalf("representative: %s", pyjson.Dumps(rep.Plan, false))
	}
	if env.Value("generated_by") != "distilled" || env.Value("id") != "env_1" {
		t.Fatalf("envelope: %s", pyjson.Dumps(env, false))
	}
	if ok, why, err := d.verified(rep.Plan, env); !ok || err != nil {
		t.Fatalf("the template does not fit its envelope: %s %v", why, err)
	}
}

// When no run fits, the last run is kept and the envelope is not widened:
// the verify after it drops the cluster, as before.
func TestNoRunFitsKeepsTheLastAndTheSharedPermissions(t *testing.T) {
	recs := []*tracejournal.Record{run(t, 0, `["ls"]`, "ls x"), run(t, 1, `["cat"]`, "cat x"), run(t, 2, `["git"]`, "git x")}
	d := &Distiller{Opt: Options{Z3TimeoutMs: 500}}
	rep, env, err := d.representative(recs, shared(recs))
	if err != nil {
		t.Fatal(err)
	}
	if rep != recs[2] {
		t.Fatalf("representative: %s", pyjson.Dumps(rep.Plan, false))
	}
	if got := env.Value("permissions").(*pyjson.Object).Value("shell_allowlist").([]any); len(got) != 0 {
		t.Fatalf("allowlist widened: %v", got)
	}
}
