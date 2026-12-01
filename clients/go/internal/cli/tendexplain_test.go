package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/tracejournal"
)

// `tend --explain-clusters` (tests/test_tend_explain_clusters.py): a dry
// run that prints each cluster's size, project folder names (for
// information; tend does not group by them) and cosine ranges, then a
// totals line; never a prompt, a task text, a command or a
// path inside a project. It writes nothing and honours tend's trace check.

const explainCanary = "zebra-quokka-7731"

func explainObj(t *testing.T, m *pmodel.Model, text string) *pyjson.Object {
	t.Helper()
	v, err := pmodel.ValidateJSON(m.Name, m, text)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*pyjson.Object)
}

// explainFloor seeds three traces in each of two projects, identical
// prompts and plans, interleaved; beta's are the newer of each pair.
func explainFloor(t *testing.T) (home, dd string) {
	t.Helper()
	home, dd = autoTendHome(t, "matcher_model: lexical\n")
	recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/q")
	j, err := tracejournal.Open(dd)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	// A day ago, so the traces stay inside tend's 30-day window on any date.
	day := time.Now().UTC().Add(-24 * time.Hour).Format("2006-01-02")
	k := 0
	for i := 0; i < 3; i++ {
		for _, project := range []string{"-work-alpha", "-work-beta"} {
			sid := fmt.Sprintf("%s%d", project[6:], i)
			tr := filepath.Join(home, ".claude", "projects", project, sid+".jsonl")
			if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
				t.Fatal(err)
			}
			row := `{"type":"user","timestamp":"` + day + `T10:00:00.000Z","message":{"content":"tidy the notes ` + explainCanary + `"}}`
			if err := os.WriteFile(tr, []byte(row+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			task := "captured session " + sid + " prompt 0"
			cmd := "find /work/" + explainCanary
			env := explainObj(t, pmodel.Envelope, fmt.Sprintf(`{"id":"env_%d","generated_by":"t","task":%q,`+
				`"permissions":{"shell":true,"shell_allowlist":["find"],"file_read":["**"]}}`, k, task))
			plan := explainObj(t, pmodel.ActionPlan, fmt.Sprintf(`{"id":"plan_%d","source":"t","task":%q,`+
				`"steps":[{"id":"s1","type":"shell","command":%q}]}`, k, task, cmd))
			res := pyjson.NewObject().Set("ok", true).Set("violations", []any{}).Set("warnings", []any{}).
				Set("envelope_id", fmt.Sprintf("env_%d", k)).Set("plan_id", fmt.Sprintf("plan_%d", k)).Set("duration_ms", 0.1)
			if err := j.Log(task, env, plan, res, fmt.Sprintf("trace_%d", k), fmt.Sprintf("%sT10:00:0%dZ", day, k)); err != nil {
				t.Fatal(err)
			}
			k++
		}
	}
	return home, dd
}

func snapshotDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTendExplainTextHoldsNoPromptAndWritesNothing(t *testing.T) {
	home, dd := explainFloor(t)
	before := snapshotDir(t, dd)
	code, out, errs := runLocal(t, home, "tend", "--data-dir", dd, "--model", "ollama/q", "--explain-clusters")
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errs)
	}
	for _, bad := range []string{explainCanary, "tidy", "find", "/work"} {
		if strings.Contains(out+errs, bad) {
			t.Fatalf("%q in %q", bad, out)
		}
	}
	want := []string{
		"cluster 1: projects=-work-beta,-work-alpha size=6 task min=1.000 median=1.000 max=1.000 shape min=1.000 median=1.000 max=1.000 permissions kept=2 lifted=2",
		"total: 1 cluster(s), 6 trace(s), 2 project(s), 1 at or above min_traces=3",
	}
	if got := strings.Split(strings.TrimSuffix(out, "\n"), "\n"); !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	if after := snapshotDir(t, dd); !reflect.DeepEqual(after, before) {
		t.Fatal("the explain pass changed the data directory")
	}
	if _, err := os.Stat(filepath.Join(dd, "pathways.db")); !os.IsNotExist(err) {
		t.Fatalf("pathways.db: %v", err)
	}
}

func TestTendExplainJSON(t *testing.T) {
	home, dd := explainFloor(t)
	code, out, errs := runLocal(t, home, "tend", "--data-dir", dd, "--model", "ollama/q", "--explain-clusters", "--json")
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errs)
	}
	one := `{
      "min": 1.0,
      "median": 1.0,
      "max": 1.0
    }`
	rng := strings.ReplaceAll(one, "\n", "\n  ")
	want := `{
  "clusters": [
    {
      "projects": [
        "-work-beta",
        "-work-alpha"
      ],
      "size": 6,
      "task": ` + rng + `,
      "shape": ` + rng + `,
      "permissions": {
        "kept": 2,
        "with_lifting": 2
      }
    }
  ],
  "totals": {
    "clusters": 1,
    "traces": 6,
    "projects": 2,
    "distillable": 1,
    "min_traces": 3
  },
  "warnings": [],
  "matchers": null
}
`
	if out != want {
		t.Fatalf("got\n%s\nwant\n%s", out, want)
	}
}

func TestTendExplainStopsAtTheTraceCheck(t *testing.T) {
	home, dd := explainFloor(t)
	code, out, errs := runLocal(t, home, "tend", "--data-dir", dd, "--explain-clusters")
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errs)
	}
	want := "  warning: tend: left out all 6 trace(s); anthropic/claude-sonnet-4-20250514 is not a local model, " +
		"and a trace's task may hold the owner's words.\n" +
		"  warning: tend: only 0 successful trace(s) in the last 30 days, below min_traces=3; no pathways distilled.\n"
	if out != want {
		t.Fatalf("%q", out)
	}
}

func TestTendExplainWithNoJournalWritesNothing(t *testing.T) {
	home, _ := autoTendHome(t, "matcher_model: lexical\n")
	dd := filepath.Join(home, "empty")
	if err := os.MkdirAll(dd, 0o700); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runLocal(t, home, "tend", "--data-dir", dd, "--explain-clusters")
	if code != 0 || !strings.Contains(out, "below min_traces=3") {
		t.Fatalf("exit %d %q %q", code, out, errs)
	}
	if entries, _ := os.ReadDir(dd); len(entries) != 0 {
		t.Fatalf("wrote %v", entries)
	}
}

// --compare-matchers: today's matcher and each meaning-based one that runs
// here with no download. In a fresh home potion is not in the cache, and
// nothing is fetched; this binary carries no int8.
func TestTendCompareMatchersHoldsNoPromptAndFetchesNothing(t *testing.T) {
	home, dd := explainFloor(t)
	before := snapshotDir(t, home)
	code, out, errs := runLocal(t, home, "tend", "--data-dir", dd, "--model", "ollama/q", "--compare-matchers")
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errs)
	}
	for _, bad := range []string{explainCanary, "tidy", "find", "/work"} {
		if strings.Contains(out+errs, bad) {
			t.Fatalf("%q in %q", bad, out)
		}
	}
	want := []string{
		"matcher lexical (today): threshold=0.25 clusters=1 sizes=6 task median=1.000 shape median=1.000 1 at or above min_traces=3",
		"matcher potion: not available: its model is not in the local cache",
		"matcher int8: not available: this binary does not carry it",
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("out %q errs %q", out, errs)
	}
	if got := lines[2:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	if after := snapshotDir(t, home); !reflect.DeepEqual(after, before) {
		t.Fatal("the compare wrote under the home (a fetch?)")
	}
	code, out, _ = runLocal(t, home, "tend", "--data-dir", dd, "--model", "ollama/q", "--compare-matchers", "--json")
	if code != 0 || strings.Contains(out, explainCanary) || !strings.Contains(out, `"matcher": "potion",
      "today": false,
      "available": false,
      "reason": "its model is not in the local cache",
      "threshold": 0.59,
      "clusters": null,`) {
		t.Fatalf("%s", out)
	}
}
