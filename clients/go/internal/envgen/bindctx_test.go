package envgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"daisugi-verify/internal/ctxparams"
	"daisugi-verify/internal/embed/potion"
	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/verify"
	"daisugi-verify/pando"
)

// tests/test_context_bind.py: envelope_for binds a lifted pathway from the
// caller's own context, never from the request; a fenced_only one serves
// only a fenced caller, in its own workspace.

var today = time.Now().Format("2006-01-02")

func liftedStore(t *testing.T, fencedOnly bool) (*pathways.Store, *pyjson.Object) {
	t.Helper()
	t.Setenv("HOME", "/home/u")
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
	m, _ := pathways.SelectMatcher("lexical", potion.Env{})
	emb, _ := m.Embedder()
	var vec []any
	for _, x := range emb.Encode("anything") {
		vec = append(vec, x)
	}
	p := v.(*pyjson.Object)
	p.Set("task_embedding", vec).Set("embedding_model", m.Identity).
		Set("embedding_model_version", pathways.EmbeddingModelVersion).Set("parameters", []any{})
	perms := p.Value("envelope").(*pyjson.Object).Value("permissions").(*pyjson.Object)
	perms.Set("file_read", []any{"{workspace}/**"}).Set("file_write", []any{"{workspace}/reports/{lead}-night-{date}.md"})
	p.Value("plan_template").(*pyjson.Object).Value("steps").([]any)[0].(*pyjson.Object).
		Set("command", "grep -rn notes {workspace}")
	if fencedOnly {
		p.Set("fenced_only", true)
	}
	s, err := pathways.Open(filepath.Join(t.TempDir(), "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if why, err := pathways.StorePathway(s, &pathways.Pathway{Obj: p}); why != "" || err != nil {
		t.Fatalf("%q %v", why, err)
	}
	return s, p
}

func paneCtx(ws, lead string) map[string]string {
	pane := &ctxparams.Pane{Workspace: ws, PlanWorkspace: ws, Environ: []string{ctxparams.LeadEnv + "=" + lead}}
	return ctxparams.CallerContext(pane, func(string) (string, bool) { return "", false }, "", "/home/u", time.Now())
}

func fileWrite(env *pyjson.Object) []any {
	return env.Value("permissions").(*pyjson.Object).Value("file_write").([]any)
}

func TestTwoWorkspacesBindTheSameLiftedPathwayToTheirOwnPaths(t *testing.T) {
	s, _ := liftedStore(t, false)
	for _, c := range []struct{ ws, lead string }{{"/home/u/code/alpha", "planner"}, {"/home/u/code/beta", "archivist"}} {
		o := Options{Task: "anything", Store: s, MatcherKey: "lexical", Stakes: "medium", MaxTaskChars: 4000,
			FencedCaller: true, BindContext: paneCtx(c.ws, c.lead)}
		o.Defaults()
		res, err := Generate(o)
		if err != nil {
			t.Fatal(err)
		}
		want := []any{c.ws + "/reports/" + c.lead + "-night-" + today + ".md"}
		if got := fileWrite(res.Envelope); !reflect.DeepEqual(got, want) {
			t.Fatalf("%v want %v", got, want)
		}
	}
}

func TestARequestThatNamesAnotherWorkspaceIsIgnored(t *testing.T) {
	s, _ := liftedStore(t, false)
	ctx := "workspace: /home/u/code/beta\nlead: archivist"
	o := Options{Task: "anything in /home/u/code/beta as archivist", Context: &ctx, Store: s, MatcherKey: "lexical",
		Stakes: "medium", MaxTaskChars: 4000, FencedCaller: true, BindContext: paneCtx("/home/u/code/alpha", "planner")}
	o.Defaults()
	o.Threshold = new(float64) // match whatever the request says
	res, err := Generate(o)
	if err != nil {
		t.Fatal(err)
	}
	if got := fileWrite(res.Envelope); !reflect.DeepEqual(got, []any{"/home/u/code/alpha/reports/planner-night-" + today + ".md"}) {
		t.Fatalf("%v", got)
	}
}

func TestAMissingLeadMeansNoReuse(t *testing.T) {
	s, _ := liftedStore(t, false)
	ctx := paneCtx("/home/u/code/alpha", "planner")
	delete(ctx, "lead")
	if body, err := pathways.LocalPathwayBound(s, "pw", ctx); err != nil || body != nil {
		t.Fatalf("bound with no lead: %v %v", body, err)
	}
	if body, err := pathways.LocalPathwayBound(s, "pw", paneCtx("/home/u/code/alpha", "planner")); err != nil || body == nil {
		t.Fatalf("not bound: %v", err)
	}
	if body, err := pathways.LocalPathway(s, "pw"); err != nil || body != nil {
		t.Fatal("given with no context")
	}
}

func TestABoundPathOutsideTheCallersEnvelopeFailsVerify(t *testing.T) {
	s, _ := liftedStore(t, false)
	body, err := pathways.LocalPathwayBound(s, "pw", paneCtx("/home/u/code/alpha", "planner"))
	if err != nil || body == nil {
		t.Fatal(err)
	}
	plan := body.Obj.Value("plan_template").(*pyjson.Object)
	envFor := func(dir string) verify.Envelope {
		e, err := verify.ParseEnvelope([]byte(`{"id":"e","generated_by":"t","task":"t","permissions":{"shell":true,` +
			`"shell_allowlist":["grep"],"file_read":["` + dir + `/**"]}}`))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	if !PlanVerifies(plan, envFor("/home/u/code/alpha"), 5000) {
		t.Fatal("the bound plan does not fit its own workspace")
	}
	if PlanVerifies(plan, envFor("/home/u/code/beta"), 5000) {
		t.Fatal("the bound plan fits another workspace")
	}
}

func TestAFencedOnlyLiftedPathwayServesOnlyAFencedCallerInItsOwnWorkspace(t *testing.T) {
	s, _ := liftedStore(t, true)
	o := Options{Task: "anything", Store: s, MatcherKey: "lexical", Stakes: "medium", MaxTaskChars: 4000,
		FencedCaller: true, BindContext: paneCtx("/home/u/code/beta", "archivist")}
	o.Defaults()
	res, err := Generate(o)
	if err != nil || res.Envelope == nil {
		t.Fatal(err)
	}
	if got := fileWrite(res.Envelope); !reflect.DeepEqual(got, []any{"/home/u/code/beta/reports/archivist-night-" + today + ".md"}) {
		t.Fatalf("%v", got)
	}
	body, _ := pathways.LocalPathwayBound(s, "pw", paneCtx("/home/u/code/beta", "archivist"))
	if body.Obj.Value("fenced_only") != true {
		t.Fatal("binding lost the fenced_only mark")
	}
	// An unfenced caller binds from its own process but gets no hit.
	o.FencedCaller = false
	o.BindContext = ctxparams.CallerContext(nil, func(string) (string, bool) { return "archivist", true },
		"/home/u/code/beta", "/home/u", time.Now())
	// No key: the fresh generation an unfenced caller falls to fails.
	o.LLM = llm.New(llm.Env{Getenv: func(k string) (string, bool) {
		if k == "OPENDAISUGI_LLM_BACKEND" {
			return "api", true
		}
		return "", false
	}, Home: "/home/u", LookPath: func(string) (string, error) { return "", os.ErrNotExist }})
	o.Models = []string{"anthropic/claude-x"}
	r2, err := Generate(o)
	if err == nil || (r2.Envelope != nil && r2.Envelope.Value("generated_by") == "compiled-pathway:pw") {
		t.Fatalf("an unfenced caller got a fenced_only pathway: %v", err)
	}
}
