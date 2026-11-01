package pathways

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// tests/test_fenced_origin.py: fenced_only is dumped only when true, the
// store gains its column on the first marked put, and the public view and
// the local body keep it.

func fencedPathway(t *testing.T, fenced bool) *Pathway {
	t.Helper()
	mark := ""
	if fenced {
		mark = `,"fenced_only":true`
	}
	return validated(t, []byte(`{"id":"pw_1","task_description":"d","task_embedding":[1.0,0.0],`+
		`"envelope":{"id":"env_1","generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["find"]}},`+
		`"plan_template":{"id":"plan_1","source":"t","task":"t","steps":[{"id":"s1","type":"shell","command":"find /tmp"}]},`+
		`"source_trace_ids":["t1"],"distilled_at":1.0`+mark+`}`))
}

func TestFencedOnlyIsSparseInTheDump(t *testing.T) {
	if d := DumpJSON(fencedPathway(t, false).Obj); strings.Contains(d, "fenced_only") {
		t.Fatalf("an unmarked pathway dumps the mark: %s", d)
	}
	if d := DumpJSON(fencedPathway(t, true).Obj); !strings.HasSuffix(d, `,"fenced_only":true}`) {
		t.Fatalf("a marked pathway: %s", d)
	}
	// An explicit false is dropped, as exclude_if drops it.
	p := validated(t, []byte(strings.Replace(DumpJSON(fencedPathway(t, true).Obj), `"fenced_only":true`, `"fenced_only":false`, 1)))
	if strings.Contains(DumpJSON(p.Obj), "fenced_only") {
		t.Fatal("an explicit false is dumped")
	}
}

func storeColumns(t *testing.T, path string) map[string]bool {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("PRAGMA table_info(pathways)")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		out[name] = true
	}
	return out
}

func readOne(t *testing.T, s *Store) *Pathway {
	t.Helper()
	all, err := s.ReadAll(nil)
	if err != nil || len(all) != 1 {
		t.Fatalf("%v %v", all, err)
	}
	return all[0]
}

func TestTheStoreKeepsTheMarkAndItsShape(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pathways.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	row, err := fencedPathway(t, false).PyRow()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(row); err != nil {
		t.Fatal(err)
	}
	if storeColumns(t, path)["fenced_only"] {
		t.Fatal("a store with no fenced pathway gained the column")
	}
	if p := readOne(t, s); p.Obj.Value("fenced_only") != nil {
		t.Fatal("unmarked read as marked")
	}
	if row, err = fencedPathway(t, true).PyRow(); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(row); err != nil {
		t.Fatal(err)
	}
	if p := readOne(t, s); p.Obj.Value("fenced_only") != true {
		t.Fatalf("the mark is lost: %s", DumpJSON(p.Full().Obj))
	}
	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if p := readOne(t, ro); p.Obj.Value("fenced_only") != true {
		t.Fatal("a read-only open loses the mark")
	}
}

func TestTheLocalBodyAndThePublicViewKeepTheMark(t *testing.T) {
	l, err := OpenLocal(filepath.Join(t.TempDir(), LocalDBName))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.Put(fencedPathway(t, true)); err != nil {
		t.Fatal(err)
	}
	if p, err := l.Get("pw_1"); err != nil || p.Obj.Value("fenced_only") != true {
		t.Fatalf("%v %v", p, err)
	}
	if v := PublicViewAt(fencedPathway(t, true), "/home/user"); v == nil || v.Obj.Value("fenced_only") != true {
		t.Fatalf("the view drops the mark: %v", v)
	}
	if v := PublicViewAt(fencedPathway(t, false), "/home/user"); v == nil || v.Obj.Value("fenced_only") != nil {
		t.Fatalf("the view marks an unmarked pathway")
	}
}

// A long-lived store (the resident service's) reads the mark another
// process's put added: no pooled connection keeps the columns of the old
// schema.
func TestAWarmStoreSeesTheColumnAnotherHandleAdded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pathways.db")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	row, _ := fencedPathway(t, false).PyRow()
	if err := a.Put(row); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		readOne(t, a)
		if _, err := a.All(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	row, _ = fencedPathway(t, true).PyRow()
	if err := b.Put(row); err != nil {
		t.Fatal(err)
	}
	if p := readOne(t, a); p.Obj.Value("fenced_only") != true {
		t.Fatal("ReadAll on a warm store lost the mark")
	}
	if r, err := a.Get("pw_1"); err != nil || r["fenced_only"] != int64(1) {
		t.Fatalf("Get on a warm store: %v %v", r, err)
	}
}
