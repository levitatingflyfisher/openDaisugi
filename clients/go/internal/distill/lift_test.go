package distill

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/tracejournal"
)

// tests/test_context_params.py: two leads' "write today's report" runs
// give one pathway whose intersection keeps
// {workspace}/reports/{lead}-night-{date}.md; its public view holds no
// real path; and the body is never reused until step 3 binds it.

const liftHome = "/home/u"

func (f *tendFloor) report(t *testing.T, i int, venture, lead, date string) {
	t.Helper()
	ws := liftHome + "/code/" + venture
	task := fmt.Sprintf("write today's report %d", i)
	out := ws + "/reports/" + lead + "-night-" + date + ".md"
	env := obj(t, pmodel.Envelope, fmt.Sprintf(`{"id":"env_%d","generated_by":"t","task":%q,`+
		`"permissions":{"file_read":[%q],"file_write":[%q]}}`, i, task, ws+"/AGENTS.md", out))
	plan := obj(t, pmodel.ActionPlan, fmt.Sprintf(`{"id":"plan_%d","source":"hook-capture","task":%q,"steps":[`+
		`{"id":"s1","type":"file_read","path":%q},`+
		`{"id":"s2","type":"file_write","path":%q,"content":"","depends_on":["s1"]}]}`, i, task, ws+"/AGENTS.md", out))
	res := pyjson.NewObject().Set("ok", true).Set("violations", []any{}).Set("warnings", []any{}).
		Set("envelope_id", fmt.Sprintf("env_%d", i)).Set("plan_id", fmt.Sprintf("plan_%d", i)).Set("duration_ms", 0.1)
	ctx := pyjson.NewObject().Set("date", date).Set("home", liftHome).
		Set("lead", lead).Set("lead_memory_dir", liftHome+"/.claude/projects/-home-u-code-"+lead).
		Set("venture", venture).Set("workspace", ws)
	if err := f.j.LogContext(task, env, plan, res, fmt.Sprintf("trace_%d", i), fmt.Sprintf("2026-11-1%dT10:00:00Z", i), ctx); err != nil {
		t.Fatal(err)
	}
}

func (f *tendFloor) twoLeads(t *testing.T) {
	t.Helper()
	for i, r := range [][3]string{{"alpha", "planner", "2026-11-11"}, {"beta", "archivist", "2026-11-12"},
		{"alpha", "planner", "2026-11-13"}, {"beta", "archivist", "2026-11-14"}, {"alpha", "planner", "2026-11-15"}} {
		f.report(t, i+1, r[0], r[1], r[2])
	}
}

func stringsOf(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestTwoLeadsReportsGiveOnePathwayThatKeepsThePath(t *testing.T) {
	f := newTendFloor(t)
	f.twoLeads(t)
	rep, _ := f.tend(t, true)
	if rep.Created != 1 {
		t.Fatalf("%+v", rep)
	}
	all, err := f.s.ReadAll(nil)
	if err != nil || len(all) != 1 {
		t.Fatalf("%v %v", all, err)
	}
	row := all[0]
	rec, _ := f.j.LoadTrace("trace_1")
	if rec.Context["lead"] != "planner" {
		t.Fatalf("the context did not round-trip: %v", rec.Context)
	}
	// The local body: what LocalPathway would give, read from its table.
	local, err := pathways.OpenLocal(pathways.LocalPath(f.s.Path))
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	body, err := local.Get(row.ID())
	if err != nil || body == nil {
		t.Fatalf("%v %v", body, err)
	}
	perms := body.Obj.Value("envelope").(*pyjson.Object).Value("permissions").(*pyjson.Object)
	if got := stringsOf(perms.Value("file_write")); !reflect.DeepEqual(got, []string{"{workspace}/reports/{lead}-night-{date}.md"}) {
		t.Fatalf("file_write %q", got)
	}
	if got := stringsOf(perms.Value("file_read")); !reflect.DeepEqual(got, []string{"{workspace}/AGENTS.md"}) {
		t.Fatalf("file_read %q", got)
	}
	var paths []string
	for _, s := range body.Obj.Value("plan_template").(*pyjson.Object).Value("steps").([]any) {
		paths = append(paths, s.(*pyjson.Object).Value("path").(string))
	}
	if !reflect.DeepEqual(paths, []string{"{workspace}/AGENTS.md", "{workspace}/reports/{lead}-night-{date}.md"}) {
		t.Fatalf("paths %q", paths)
	}
	if !pathways.NeedsBinding(body) {
		t.Fatal("a lifted body does not need binding")
	}
	// The public view of a lifted pathway holds no real path.
	public := pathways.DumpJSON(row.Obj)
	for _, bad := range []string{liftHome, "alpha", "planner"} {
		if strings.Contains(public, bad) {
			t.Fatalf("%q in the public row", bad)
		}
	}
	paths2 := pathways.DumpJSON(row.Obj.Value("envelope")) + pathways.DumpJSON(row.Obj.Value("plan_template"))
	if strings.Contains(paths2, "2026-11-1") {
		t.Fatal("a date in the public row's paths")
	}
	// Never reused until step 3 binds it.
	if got, err := pathways.LocalPathway(f.s, row.ID()); err != nil || got != nil {
		t.Fatalf("a lifted body was given for reuse: %v %v", got, err)
	}
}

func TestExplainFillsTheWithLiftingColumn(t *testing.T) {
	f := newTendFloor(t)
	f.twoLeads(t)
	p := f.explainPrepared(t).Clusters[0].Permissions
	if p.Kept == nil || p.WithLifting == nil || *p.Kept != 0 || *p.WithLifting != 2 {
		t.Fatalf("%+v", p)
	}
}

func TestLiftingChangesPathsAndCommandsOnly(t *testing.T) {
	f := newTendFloor(t)
	f.report(t, 1, "alpha", "planner", "2026-11-14")
	rec, err := f.j.LoadTrace("trace_1")
	if err != nil {
		t.Fatal(err)
	}
	lifted := liftRecord(rec)
	if lifted.ID != rec.ID || lifted.Task != rec.Task || lifted.Result != rec.Result ||
		!reflect.DeepEqual(lifted.Context, rec.Context) {
		t.Fatal("lifting changed more than the paths")
	}
	if lifted.Envelope.Value("id") != rec.Envelope.Value("id") || lifted.Plan.Value("id") != rec.Plan.Value("id") {
		t.Fatal("ids changed")
	}
	// The record itself is untouched.
	if p := rec.Plan.Value("steps").([]any)[0].(*pyjson.Object).Value("path"); p != liftHome+"/code/alpha/AGENTS.md" {
		t.Fatalf("the source record changed: %v", p)
	}
}

// With the fenced-origin mark merged in: a fenced trace's origin survives
// lifting, and the lifted pathway is fenced_only; binding keeps the mark.
func TestOriginAndFencedOnlySurviveLiftingAndBinding(t *testing.T) {
	f := newTendFloor(t)
	f.twoLeads(t)
	// One more run of the same job, made for a fenced pane.
	ws := liftHome + "/code/beta"
	out := ws + "/reports/archivist-night-2026-11-16.md"
	env := obj(t, pmodel.Envelope, `{"id":"env_6","generated_by":"t","task":"write today's report 6",`+
		`"permissions":{"file_read":["`+ws+`/AGENTS.md"],"file_write":["`+out+`"]}}`)
	plan := obj(t, pmodel.ActionPlan, `{"id":"plan_6","source":"hook-capture","task":"write today's report 6","steps":[`+
		`{"id":"s1","type":"file_read","path":"`+ws+`/AGENTS.md"},`+
		`{"id":"s2","type":"file_write","path":"`+out+`","content":"","depends_on":["s1"]}]}`)
	res := pyjson.NewObject().Set("ok", true).Set("violations", []any{}).Set("warnings", []any{}).
		Set("envelope_id", "env_6").Set("plan_id", "plan_6").Set("duration_ms", 0.1)
	ctx := pyjson.NewObject().Set("date", "2026-11-16").Set("home", liftHome).Set("lead", "archivist").
		Set("venture", "beta").Set("workspace", ws)
	origin := pyjson.NewObject().Set("fenced", true).Set("pane", "lead-1")
	if err := f.j.LogTrace("write today's report 6", env, plan, res, "trace_6", "2026-11-16T10:00:00Z", origin, ctx); err != nil {
		t.Fatal(err)
	}
	rec, err := f.j.LoadTrace("trace_6")
	if err != nil {
		t.Fatal(err)
	}
	if lifted := liftRecord(rec); !tracejournal.IsFencedOrigin(lifted.Origin) {
		t.Fatal("lifting lost the origin")
	}
	rep, _ := f.tend(t, true)
	if rep.Created != 1 {
		t.Fatalf("%+v", rep)
	}
	all, _ := f.s.ReadAll(nil)
	local, err := pathways.OpenLocal(pathways.LocalPath(f.s.Path))
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	body, _ := local.Get(all[0].ID())
	if body.Obj.Value("fenced_only") != true || !pathways.NeedsBinding(body) {
		t.Fatal("the lifted pathway is not fenced_only")
	}
	bound := pathways.BindPathway(body, map[string]string{"workspace": ws, "lead": "archivist",
		"date": "2026-11-17", "home": liftHome})
	if bound == nil || bound.Obj.Value("fenced_only") != true {
		t.Fatal("binding lost the fenced_only mark")
	}
}
