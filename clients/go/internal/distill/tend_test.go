package distill

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/internal/embed/potion"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/tracejournal"
)

// tests/test_distiller_tend.py and the local tend of
// tests/test_auto_tend_prompts.py (security round 3): a local tend resolves
// each pointer in memory and embeds the prompts; no model names a cluster;
// the row is the public view and the runnable body is local.

type tendFloor struct {
	home, dd string
	j        *tracejournal.Journal
	s        *pathways.Store
}

func newTendFloor(t *testing.T) *tendFloor {
	t.Helper()
	home := t.TempDir()
	dd := filepath.Join(home, "data")
	j, err := tracejournal.Open(dd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	s, err := pathways.Open(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return &tendFloor{home, dd, j, s}
}

// trace logs one successful run of command under task.
func (f *tendFloor) trace(t *testing.T, i int, task, command string) {
	t.Helper()
	env := obj(t, pmodel.Envelope, fmt.Sprintf(`{"id":"env_%d","generated_by":"test","task":%q,`+
		`"permissions":{"shell":true,"shell_allowlist":["find"],"file_read":["**"],"file_write":["**"]}}`, i, task))
	plan := obj(t, pmodel.ActionPlan, fmt.Sprintf(`{"id":"plan_%d","source":"t","task":%q,`+
		`"steps":[{"id":"s1","type":"shell","command":%q}]}`, i, task, command))
	res := pyjson.NewObject().Set("ok", true).Set("violations", []any{}).Set("warnings", []any{}).
		Set("envelope_id", fmt.Sprintf("env_%d", i)).Set("plan_id", fmt.Sprintf("plan_%d", i)).Set("duration_ms", 0.1)
	id := fmt.Sprintf("trace_%d", i)
	if err := f.j.Log(task, env, plan, res, id, fmt.Sprintf("2026-11-14T10:00:0%dZ", i)); err != nil {
		t.Fatal(err)
	}
}

func (f *tendFloor) transcript(t *testing.T, sid, prompt string) {
	t.Helper()
	p := filepath.Join(f.home, ".claude", "projects", "-work", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	row := fmt.Sprintf(`{"type":"user","timestamp":"2026-11-14T10:00:00Z","message":{"content":%q}}`, prompt)
	if err := os.WriteFile(p, []byte(row+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tend runs a local tend whose embedder gives every task one vector, and
// returns the report and the texts it embedded. LLM is nil: a model call
// would panic.
func (f *tendFloor) tend(t *testing.T, local bool) (Report, []string) {
	t.Helper()
	m, err := pathways.SelectMatcher("lexical", potion.Env{})
	if err != nil {
		t.Fatal(err)
	}
	traces, err := f.j.ListSuccessful(nil)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	d := &Distiller{J: f.j, S: DiskStore{f.s}, M: m, Opt: Options{Model: "ollama/q", MinTraces: 3, LookbackDays: 30,
		ValidationSplit: 0.6, Threshold: 0.9, Now: func() float64 { return 1.0 }, Identity: m.Identity,
		Z3TimeoutMs: 5000, LocalModel: local, Home: f.home}}
	d.encodeTasks = func(texts []string) ([][]float64, error) {
		seen = append(seen, texts...)
		out := make([][]float64, len(texts))
		for i := range out {
			out[i] = []float64{1, 1, 1, 1}
		}
		return out, nil
	}
	if err := d.Prepare(traces); err != nil {
		t.Fatal(err)
	}
	rep, err := d.Tend(traces)
	if err != nil {
		t.Fatal(err)
	}
	return rep, seen
}

func commands(p *pathways.Pathway) []string {
	var out []string
	for _, s := range p.Obj.Value("plan_template").(*pyjson.Object).Value("steps").([]any) {
		out = append(out, s.(*pyjson.Object).Value("command").(string))
	}
	return out
}

// The row is the public view, written from the step types; the runnable
// body is local. No model was asked to name the cluster (LLM is nil).
func TestTendCreatesAPathwayFromACluster(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		f.trace(t, i, fmt.Sprintf("find stale tmp files run %d", i), "find /tmp -name '*.tmp'")
	}
	rep, _ := f.tend(t, true)
	if rep.Created != 1 || rep.Skipped != 0 {
		t.Fatalf("%+v", rep)
	}
	all, err := f.s.ReadAll(nil)
	if err != nil || len(all) != 1 {
		t.Fatalf("%v %v", all, err)
	}
	row := all[0]
	if row.Task() != "A pathway of 1 step: shell 1." || !reflect.DeepEqual(commands(row), []string{"find"}) {
		t.Fatalf("row %q %v", row.Task(), commands(row))
	}
	if params := row.Obj.Value("parameters").([]any); len(params) != 0 {
		t.Fatalf("the row kept parameters: %v", params)
	}
	body, err := pathways.LocalPathway(f.s, row.ID())
	if err != nil || body == nil {
		t.Fatalf("%v %v", body, err)
	}
	if !reflect.DeepEqual(commands(body), []string{"find /tmp -name '*.tmp'"}) || body.Task() != row.Task() {
		t.Fatalf("body %q %v", body.Task(), commands(body))
	}
	if env := body.Obj.Value("envelope").(*pyjson.Object); env.Value("task") != row.Task() {
		t.Fatalf("envelope task %q", env.Value("task"))
	}
}

// A local tend reads each pointer's prompt from its transcript, in memory,
// and embeds the prompts; a pointer that no longer resolves leaves its
// trace out. Neither store holds a prompt.
func TestALocalTendResolvesPointersInMemory(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		sid := fmt.Sprintf("s%d", i)
		f.transcript(t, sid, "please file the zebra-quokka-7731 notes")
		f.trace(t, i, "captured session "+sid+" prompt 0", "find /tmp")
	}
	f.trace(t, 3, "captured session gone prompt 0", "find /tmp")
	rep, seen := f.tend(t, true)
	if rep.Created != 1 {
		t.Fatalf("%+v", rep)
	}
	want := []string{"please file the zebra-quokka-7731 notes", "please file the zebra-quokka-7731 notes",
		"please file the zebra-quokka-7731 notes"}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("embedded %q", seen)
	}
	if !reflect.DeepEqual(rep.Warnings, []string{"tend: left out 1 trace(s) whose prompt its transcript no longer gives."}) {
		t.Fatalf("%q", rep.Warnings)
	}
	for _, name := range []string{"pathways.db", pathways.LocalDBName} {
		b, err := os.ReadFile(filepath.Join(f.dd, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "zebra-quokka-7731") {
			t.Fatalf("the prompt reached %s", name)
		}
	}
}

// A remote tend resolves nothing: it sees no trace at all.
func TestARemoteTendResolvesNothing(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		sid := fmt.Sprintf("s%d", i)
		f.transcript(t, sid, "please file the notes")
		f.trace(t, i, "captured session "+sid+" prompt 0", "find /tmp")
	}
	rep, seen := f.tend(t, false)
	if rep.Created != 0 || seen != nil {
		t.Fatalf("%+v %q", rep, seen)
	}
}

// A pathway the public view refuses is not stored, with Python's warning.
func TestAPathwayTheViewRefusesIsNotStoredByTend(t *testing.T) {
	f := newTendFloor(t)
	d := &Distiller{S: DiskStore{f.s}}
	p := pyjson.NewObject().Set("id", "pw").Set("task_description", "t").Set("task_embedding", []any{0.5}).
		Set("embedding_model", "").Set("embedding_model_version", "").
		Set("envelope", obj(t, pmodel.Envelope, `{"id":"e","generated_by":"t","task":"t","permissions":{}}`)).
		Set("plan_template", obj(t, pmodel.ActionPlan, `{"id":"p","source":"t","task":"t",`+
			`"steps":[{"id":"s1","type":"agentic","prompt":"x","workspace":"/w"}]}`)).
		Set("source_trace_ids", []any{}).Set("version", pyjson.Int{Text: "1"}).Set("hit_count", pyjson.Int{Text: "0"}).
		Set("distilled_at", 1.0).Set("last_activation_at", 0.0).Set("failure_count", pyjson.Int{Text: "0"}).
		Set("activation_count", pyjson.Int{Text: "0"}).Set("structure_signature", nil).Set("parameters", []any{})
	why, err := d.store(&pathways.Pathway{Obj: p})
	if err != nil || why != "step s1 (agentic) is not a step the public view keeps; a pathway with it is not shown or exported" {
		t.Fatalf("%q %v", why, err)
	}
	if rows, _ := f.s.All(); len(rows) != 0 {
		t.Fatal("stored")
	}
}
