package cli

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/tracejournal"
)

// Security condition 3, end to end in this port: a captured session with one
// record the resident warden stamped fenced is converted (hook to-trace and
// auto-tend) into a trace with that origin, and the pathway tend distils
// from such traces is fenced_only.

const fencedRecordOrigin = `"origin": {"fenced": true, "workspace": "/work/proj"}`

// stampFirst gives a session's first capture record the fenced origin, as
// the resident warden writes it.
func stampFirst(t *testing.T, dd, sid string) {
	t.Helper()
	p := filepath.Join(dd, "captures", sid+".jsonl")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitN(string(b), "\n", 2)
	lines[0] = strings.TrimSuffix(lines[0], "}") + ", " + fencedRecordOrigin + "}"
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
}

func traceOrigins(t *testing.T, dd string) map[string]any {
	t.Helper()
	j, err := tracejournal.Open(dd)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	rows, err := j.ListRecent(100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	for _, r := range rows {
		rec, err := j.LoadTrace(r.ID.(string))
		if err != nil {
			t.Fatal(err)
		}
		out[r.Task.(string)] = rec.Origin
	}
	return out
}

func TestHookToTraceCarriesTheSessionsOrigin(t *testing.T) {
	home, dd := autoTendHome(t, "matcher_model: lexical\n")
	canarySession(t, home, dd, "s0")
	canarySession(t, home, dd, "s1")
	stampFirst(t, dd, "s1")
	for _, sid := range []string{"s0", "s1"} {
		code, out, errs := run(t, home, "", "hook", "to-trace", sid, "--data-dir", dd, "--captures-root",
			filepath.Join(dd, "captures"), "--task", "task "+sid)
		if code != 0 {
			t.Fatalf("%s: exit %d %q %q", sid, code, out, errs)
		}
	}
	got := traceOrigins(t, dd)
	if got["task s0"] != nil || !tracejournal.IsFencedOrigin(got["task s1"]) {
		t.Fatalf("%v", got)
	}
}

func TestAPathwayFromFencedCapturesIsFencedOnly(t *testing.T) {
	home, dd := autoTendHome(t, "auto_tend: true\nmatcher_model: lexical\n")
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/q")
	for i := 0; i < 3; i++ {
		canarySession(t, home, dd, fmt.Sprintf("s%d", i))
	}
	stampFirst(t, dd, "s1")
	autoTendCut(t, home, dd)
	fenced := 0
	for _, o := range traceOrigins(t, dd) {
		if tracejournal.IsFencedOrigin(o) {
			fenced++
		}
	}
	if fenced != 1 {
		t.Fatalf("%d fenced traces after auto-tend", fenced)
	}
	db, err := sql.Open("sqlite3", filepath.Join(dd, "journal", "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE traces SET run_id = 'run_' || id, run_status = 'succeeded'"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	code, out, errs := runLocal(t, home, "tend", "--model", "ollama/q", "--data-dir", dd)
	if code != 0 || !strings.Contains(out, "created=1 ") {
		t.Fatalf("tend: exit %d %q %q", code, out, errs)
	}
	s, err := pathways.Open(filepath.Join(dd, "pathways.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	all, err := s.ReadAll(nil)
	if err != nil || len(all) != 1 || all[0].Obj.Value("fenced_only") != true {
		t.Fatalf("%v %v", all, err)
	}
}
