package orchestrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"daisugi-verify/internal/embed/potion"
	"daisugi-verify/internal/envgen"
	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/verify"
	"daisugi-verify/pando"
)

// orchestrate runs the pathway's local body on this box, and binds its
// parameters only with a decompose model whose requests stay local;
// otherwise it runs the template as stored and sends nothing (security round
// 3, tests/test_pathway_local_readers.py).

const localCanary = "heron-ibex-4402"

func typedTwoHalfStore(t *testing.T, task string) *pathways.Store {
	t.Helper()
	t.Setenv("HOME", "/home/u")
	// The view's ~ is the password database's home, swapped for the test.
	t.Cleanup(pando.SwapWardenHome(func() string { return "/home/u" }))
	b, err := os.ReadFile(filepath.Join("..", "pathways", "testdata", "local_body.json"))
	if err != nil {
		t.Fatal(err)
	}
	var o struct{ Input string }
	if err := json.Unmarshal(b, &o); err != nil {
		t.Fatal(err)
	}
	v, verr := pmodel.ValidateJSON("CompiledPathway", pmodel.CompiledPathway, o.Input)
	if verr != nil {
		t.Fatal(verr)
	}
	m, err := pathways.SelectMatcher("lexical", potion.Env{})
	if err != nil {
		t.Fatal(err)
	}
	emb, err := m.Embedder()
	if err != nil {
		t.Fatal(err)
	}
	var vec []any
	for _, x := range emb.Encode(task) {
		vec = append(vec, x)
	}
	p := v.(*pyjson.Object)
	p.Set("task_embedding", vec).Set("embedding_model", m.Identity).Set("embedding_model_version", pathways.EmbeddingModelVersion)
	s, err := pathways.Open(filepath.Join(t.TempDir(), "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if why, err := pathways.StorePathway(s, &pathways.Pathway{Obj: p}); why != "" || err != nil {
		t.Fatalf("%q %v", why, err)
	}
	return s
}

func TestOrchestrateRunsTheLocalTemplateAndBindsOnlyLocally(t *testing.T) {
	for _, local := range []bool{false, true} {
		s := typedTwoHalfStore(t, "find the notes")
		var bound []*pyjson.Object
		old := bindParameters
		bindParameters = func(c *llm.Client, pw *pyjson.Object, task string, env verify.Envelope, model string, z3ms int) *pyjson.Object {
			bound = append(bound, pw)
			return envgen.DeepCopy(pw.Value("plan_template").(*pyjson.Object))
		}
		o := Options{Store: s, MatcherKey: "lexical", Threshold: -1, Prompt: "find the notes",
			DecomposeModel: "anthropic/claude-x", ModelIsLocal: func(string) bool { return local }}
		plan := o.maybeReuse()
		bindParameters = old
		if plan == nil {
			t.Fatalf("local=%v: no reuse", local)
		}
		step := plan.Value("steps").([]any)[0].(*pyjson.Object)
		if step.Value("command") != "grep -rn "+localCanary+" /home/u/code" {
			t.Fatalf("local=%v: %v", local, step.Value("command"))
		}
		if local {
			if len(bound) != 1 {
				t.Fatalf("not bound: %d", len(bound))
			}
			ps := bound[0].Value("parameters").([]any)
			if len(ps) == 0 || len(ps[0].(*pyjson.Object).Value("observed").([]any)) == 0 {
				t.Fatal("bound without the local body's observed values")
			}
		} else if len(bound) != 0 {
			t.Fatal("bound with a remote model")
		}
	}
}

// With no local body, orchestrate plans fresh: the public row runs bare
// program names, and make with no target still builds (the security review).
func TestWithNoLocalBodyOrchestratePlansFresh(t *testing.T) {
	s := typedTwoHalfStore(t, "find the notes")
	l, err := pathways.OpenLocal(pathways.LocalPath(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Delete("pw"); err != nil {
		t.Fatal(err)
	}
	l.Close()
	o := Options{Store: s, MatcherKey: "lexical", Threshold: -1, Prompt: "find the notes",
		DecomposeModel: "anthropic/claude-x", ModelIsLocal: func(string) bool { return true }}
	if plan := o.maybeReuse(); plan != nil {
		t.Fatalf("reused the public row: %s", pyjson.Dumps(plan, false))
	}
}
