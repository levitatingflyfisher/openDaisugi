package envgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"daisugi-verify/internal/embed/potion"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/pando"
)

// envelope_for answers with the pathway's local body: its real
// permissions and the step-type task, never a prompt (security round 3,
// tests/test_pathway_local_readers.py).

// twoHalfStore is a store holding the readers test's pathway in two
// halves, its vector the lexical one of "anything" so a find matches it.
func twoHalfStore(t *testing.T) *pathways.Store {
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
	for _, x := range emb.Encode("anything") {
		vec = append(vec, x)
	}
	p := v.(*pyjson.Object)
	p.Set("task_embedding", vec).Set("embedding_model", m.Identity).
		Set("embedding_model_version", pathways.EmbeddingModelVersion).Set("parameters", []any{})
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

func TestEnvelopeForAnswersWithTheRealPermissionsAndNoPrompt(t *testing.T) {
	s := twoHalfStore(t)
	o := Options{Task: "anything", Store: s, MatcherKey: "lexical", Stakes: "medium", MaxTaskChars: 4000}
	o.Defaults()
	res, err := Generate(o)
	if err != nil {
		t.Fatal(err)
	}
	env := res.Envelope
	if env.Value("generated_by") != "compiled-pathway:pw" {
		t.Fatalf("%v", env.Value("generated_by"))
	}
	fr := env.Value("permissions").(*pyjson.Object).Value("file_read").([]any)
	if len(fr) != 1 || fr[0] != "/home/u/code/**" {
		t.Fatalf("file_read %v", fr)
	}
	if env.Value("task") != "A pathway of 1 step: shell 1." {
		t.Fatalf("task %q", env.Value("task"))
	}
}

// rowOnly is twoHalfStore with its local body gone, as a registry pull
// leaves a pathway.
func rowOnly(t *testing.T) *pathways.Store {
	t.Helper()
	s := twoHalfStore(t)
	l, err := pathways.OpenLocal(pathways.LocalPath(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.Delete("pw"); err != nil {
		t.Fatal(err)
	}
	return s
}

// With no local body, envelope_for generates a fresh envelope, as if
// nothing matched (security distill-pointers Medium): the public row's
// envelope, with ~ paths, is never served.
func TestWithNoLocalBodyEnvelopeForGeneratesFresh(t *testing.T) {
	s := rowOnly(t)
	cache, err := OpenCache(filepath.Join(t.TempDir(), "envelope_cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Task: "anything", Store: s, MatcherKey: "lexical", Stakes: "medium", MaxTaskChars: 4000, Cache: cache}
	o.Defaults()
	fresh := envOf(t, `{"generated_by": "fresh", "task": "anything", "permissions": {"file_read": ["/srv/**"]}}`)
	cache.Put(fresh, o.key(o.Models[0], nil))
	res, err := Generate(o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Envelope.Value("generated_by") != "fresh" {
		t.Fatalf("%v", res.Envelope.Value("generated_by"))
	}
	row, err := s.Get("pw")
	if err != nil || row["hit_count"] != int64(0) {
		t.Fatalf("the hit was counted: %v %v", row["hit_count"], err)
	}
}

// The data folder the stores make is 0700 and pathways_local.db 0600
// (security Low): it holds the commands as captured.
func TestTheLocalTableIsPrivate(t *testing.T) {
	dd := filepath.Join(t.TempDir(), "fresh", "data")
	s, err := pathways.Open(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l, err := pathways.OpenLocal(pathways.LocalPath(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	for path, want := range map[string]os.FileMode{dd: 0o700, filepath.Join(dd, pathways.LocalDBName): 0o600} {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v", path, st.Mode().Perm(), err)
		}
	}
}
