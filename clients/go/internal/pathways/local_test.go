package pathways

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/pando"
)

// A pathway is stored in two halves (security round 3,
// tests/test_pathway_local_readers.py): its public view in pathways.db,
// which every reader sees, and its full body, every task text the
// step-type description, in pathways_local.db, read only through
// LocalPathway. testdata/local_body.json is the oracle's answer for one
// pathway (pathway_local.store_pathway, HOME=/home/u).

const localCanary = "heron-ibex-4402"

type localOracle struct {
	Input string         `json:"input"`
	Body  string         `json:"body"`
	Row   map[string]any `json:"row"`
}

func readLocalOracle(t *testing.T) localOracle {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "local_body.json"))
	if err != nil {
		t.Fatal(err)
	}
	var o localOracle
	if err := json.Unmarshal(b, &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func pathwayOf(t *testing.T, text string) *Pathway {
	t.Helper()
	v, err := pmodel.ValidateJSON("CompiledPathway", pmodel.CompiledPathway, text)
	if err != nil {
		t.Fatal(err)
	}
	return &Pathway{Obj: v.(*pyjson.Object)}
}

func TestTheRowIsPublicAndTheBodyIsLocal(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	// The view's ~ is the password database's home, swapped for the test.
	t.Cleanup(pando.SwapWardenHome(func() string { return "/home/u" }))
	o := readLocalOracle(t)
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if why, err := StorePathway(s, pathwayOf(t, o.Input)); why != "" || err != nil {
		t.Fatalf("not stored: %q %v", why, err)
	}
	// The local body is the oracle's text, byte for byte.
	db, err := sql.Open("sqlite3", filepath.Join(dir, LocalDBName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var body string
	if err := db.QueryRow("SELECT body FROM pathway_local WHERE id = 'pw'").Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != o.Body {
		t.Fatalf("body:\n%s\nwant:\n%s", body, o.Body)
	}
	// The row is the public view, column for column.
	row, err := s.Get("pw")
	if err != nil || row == nil {
		t.Fatalf("row %v %v", row, err)
	}
	for k, want := range o.Row {
		got := row[k]
		if f, ok := want.(float64); ok {
			switch g := got.(type) {
			case int64:
				got = float64(g)
			}
			want = f
		}
		if got != want {
			t.Errorf("%s: %#v want %#v", k, got, want)
		}
	}
	if strings.Contains(fmt.Sprint(row), localCanary) {
		t.Fatal("the command reached the row")
	}
	full, err := LocalPathway(s, "pw")
	if err != nil || full == nil {
		t.Fatalf("local %v %v", full, err)
	}
	steps := planSteps(full.Obj.Value("plan_template").(*pyjson.Object))
	if steps[0].Value("command") != "grep -rn "+localCanary+" /home/u/code" {
		t.Fatalf("%v", steps[0].Value("command"))
	}
	env := full.Obj.Value("envelope").(*pyjson.Object)
	if full.Task() != "A pathway of 1 step: shell 1." || env.Value("task") != full.Task() {
		t.Fatalf("%q %q", full.Task(), env.Value("task"))
	}
	if ok, err := s.Delete("pw"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if full, err := LocalPathway(s, "pw"); full != nil || err != nil {
		t.Fatalf("a deleted row still has a body: %v %v", full, err)
	}
}

// A pathway the public view refuses is not stored at all.
func TestAPathwayTheViewRefusesIsNotStored(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	// The view's ~ is the password database's home, swapped for the test.
	t.Cleanup(pando.SwapWardenHome(func() string { return "/home/u" }))
	o := readLocalOracle(t)
	agentic := strings.Replace(o.Input, `"type":"shell","command":"grep -rn heron-ibex-4402 /home/u/code"`,
		`"type":"agentic","prompt":"do it","workspace":"/home/u/code"`, 1)
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	why, err := StorePathway(s, pathwayOf(t, agentic))
	if err != nil || why != "step s1 (agentic) is not a step the public view keeps; a pathway with it is not shown or exported" {
		t.Fatalf("%q %v", why, err)
	}
	if rows, _ := s.All(); len(rows) != 0 {
		t.Fatalf("stored: %v", rows)
	}
	var np *NotPublicError
	if _, _, err := Halves(pathwayOf(t, agentic)); !errors.As(err, &np) {
		t.Fatalf("%v", err)
	}
}

// A store with a row and no local body (an old tend's) has no body.
func TestARowWithNoLocalBodyHasNone(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	// The view's ~ is the password database's home, swapped for the test.
	t.Cleanup(pando.SwapWardenHome(func() string { return "/home/u" }))
	o := readLocalOracle(t)
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := pathwayOf(t, o.Input).PyRow()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(r); err != nil {
		t.Fatal(err)
	}
	if full, err := LocalPathway(s, "pw"); full != nil || err != nil {
		t.Fatalf("%v %v", full, err)
	}
	if full, err := LocalPathway(s, "gone"); full != nil || err != nil {
		t.Fatalf("%v %v", full, err)
	}
}
