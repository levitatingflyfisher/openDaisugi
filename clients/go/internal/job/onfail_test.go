package job

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/internal/pyjson"
)

const redoNote = "A check failed on your last answer"
const redoReason = "the total 999 is wrong SECRET-REASON"

// checkScript fails on a sum of 999, naming the item in check.json's redo.
const checkScript = `d="data/$1"
bad=$(grep -l '"total": 999' "$d"/sums/*.json)
if [ -z "$bad" ]; then echo '{"pass": true}' > "$d/check.json"; exit 0; fi
s=$(basename "$bad" .json)
printf '{"pass": false, "redo": {"%s": ["` + redoReason + `"]}}\n' "$s" > "$d/check.json"
exit 1
`

// checkedJob is split (script) -> sum (llm, per part a and b) -> check
// (script, with on_fail).
func checkedJob(t *testing.T, tmp, onFail string) string {
	job := filepath.Join(tmp, "per")
	script(t, job, "scripts/split.sh", "mkdir -p \"data/$1/parts\"\nprintf \"1 2\\n\" > \"data/$1/parts/a.txt\"\n"+
		"printf \"5 5\\n\" > \"data/$1/parts/b.txt\"\n")
	script(t, job, "scripts/check.sh", checkScript)
	write(t, filepath.Join(job, "prompts/sum.md"), "Add the numbers for {stem} on {date}. SECRET-PROMPT.\n", 0o644)
	write(t, filepath.Join(job, "schemas/sum.schema.json"), sumSchema, 0o644)
	envelope(t, job, "scripts/split.sh", "scripts/check.sh")
	write(t, filepath.Join(job, "job.yaml"), `name: per
steps:
- id: split
  kind: script
  run: scripts/split.sh {date}
  outputs: ["data/{date}/parts/"]
- id: sum
  kind: llm
  depends_on: [split]
  foreach: data/{date}/parts/*.txt
  prompt: prompts/sum.md
  schema: schemas/sum.schema.json
  outputs: ["data/{date}/sums/{stem}.json"]
- id: check
  kind: script
  depends_on: [sum]
  run: scripts/check.sh {date}
  inputs: ["data/{date}/sums/"]
  outputs: ["data/{date}/check.json"]
  on_fail: `+onFail+`
`, 0o644)
	return job
}

const fromCheck = "\n    redo: sum\n    from: data/{date}/check.json"

// wrongForB says 999 for part b, until the prompt says a check failed (or
// always, with always set).
func wrongForB(always bool) func(string) string {
	return func(prompt string) string {
		if strings.Contains(prompt, "for b on") && (always || !strings.Contains(prompt, redoNote)) {
			return `{"total": 999, "words": ["SECRET-ANSWER"]}`
		}
		return addNumbers(strings.Split(prompt, "\n\n"+redoNote)[0])
	}
}

func TestAFailedCheckRedoesTheNamedItemsOnceAndPasses(t *testing.T) {
	tmp := t.TempDir()
	job := checkedJob(t, tmp, fromCheck)
	model := &fakeModel{answer: wrongForB(false)}
	got := RunJob(job, day, false, "", options(tmp, model))
	if got.Status != "succeeded" || len(model.calls) != 3 {
		t.Fatalf("%s %d calls %v %q", got.Status, len(model.calls), pyjson.Dumps(got.Steps, false), got.Problems)
	}
	want := model.calls[1][1] + "\n\n" + redoNote + ":\n- " + redoReason +
		"\nAnswer again, fixing it, with only the JSON the schema asks for.\n"
	if model.calls[2][1] != want {
		t.Fatalf("redo prompt %q", model.calls[2][1])
	}
	check := got.Steps[2].(*pyjson.Object)
	if pyjson.Dumps(check.Value("redone"), false) != `{"step": "sum", "items": ["b"]}` {
		t.Fatalf("redone %v", pyjson.Dumps(check.Value("redone"), false))
	}
	items := list(check.Value("redo_items"))
	if len(items) != 1 || text(items[0].(*pyjson.Object), "item") != "b" || status(items[0].(*pyjson.Object)) != "ok" {
		t.Fatalf("redo items %v", pyjson.Dumps(items, false))
	}
	for _, log := range []string{"check.log", "check.again.log"} {
		if !isFile(filepath.Join(job, "runs", got.ID, "logs", log)) {
			t.Errorf("no %s", log)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(tmp, "data-home", "journal", "traces", got.TraceID+".yaml"))
	for _, never := range []string{"SECRET-REASON", "SECRET-PROMPT", "SECRET-ANSWER", redoNote} {
		if strings.Contains(string(raw), never) {
			t.Errorf("the trace holds %q", never)
		}
	}
	if !strings.Contains(string(raw), "redone:\n      step: sum\n      items:\n      - b\n") {
		t.Errorf("the trace lacks the redo:\n%s", raw)
	}
}

func TestACheckThatFailsAgainFailsTheStep(t *testing.T) {
	tmp := t.TempDir()
	job := checkedJob(t, tmp, fromCheck)
	model := &fakeModel{answer: wrongForB(true)}
	got := RunJob(job, day, false, "", options(tmp, model))
	check := got.Steps[2].(*pyjson.Object)
	if got.Status != "failed" || len(model.calls) != 3 || status(check) != "failed" || text(check, "reason") != "exit 1" {
		t.Fatalf("%s %d calls %v", got.Status, len(model.calls), pyjson.Dumps(check, false))
	}
}

func TestWithoutFromEveryItemIsRedoneWithNoReasons(t *testing.T) {
	tmp := t.TempDir()
	job := checkedJob(t, tmp, "{redo: sum}")
	model := &fakeModel{answer: wrongForB(false)}
	got := RunJob(job, day, false, "", options(tmp, model))
	if got.Status != "succeeded" || len(model.calls) != 4 {
		t.Fatalf("%s %d calls", got.Status, len(model.calls))
	}
	plain := "\n\n" + redoNote + ".\nAnswer again, fixing it, with only the JSON the schema asks for.\n"
	if model.calls[2][1] != model.calls[0][1]+plain || model.calls[3][1] != model.calls[1][1]+plain {
		t.Fatalf("redo prompts %q %q", model.calls[2][1], model.calls[3][1])
	}
}

func TestADryRunDoesNoRedo(t *testing.T) {
	tmp := t.TempDir()
	job := checkedJob(t, tmp, fromCheck)
	trial := day + "-dryrun"
	write(t, filepath.Join(job, "data", trial, "sums/a.json"), "{\"total\": 3}\n", 0o644)
	write(t, filepath.Join(job, "data", trial, "sums/b.json"), "{\n \"total\": 999\n}\n", 0o644)
	model := &fakeModel{answer: wrongForB(false)}
	got := RunJob(job, trial, true, "", options(tmp, model))
	check := got.Steps[2].(*pyjson.Object)
	if _, redone := check.Get("redone"); got.Status != "failed" || len(model.calls) != 0 || redone {
		t.Fatalf("%s %v", got.Status, pyjson.Dumps(check, false))
	}
}

func TestValidateChecksOnFail(t *testing.T) {
	for _, c := range []struct{ onFail, want string }{
		{"{redo: split}", "check: `on_fail.redo` must name an llm step this step depends on, directly or not"},
		{"sum", "check: `on_fail` must be a mapping with `redo` and an optional `from`"},
		{"{redo: sum, again: 2}", "check: `on_fail` has an unknown key `again`"},
		{"{redo: sum, from: ../x.json}", "check: `on_fail.from` the path ../x.json must stay inside the job folder"},
		{"{redo: sum, from: 'data/*.json'}", "check: `on_fail.from` data/*.json must be one path, not a pattern"},
		{"{redo: sum, from: other.json}", "check: `on_fail.from` other.json must be a file this step writes"},
	} {
		job := checkedJob(t, t.TempDir(), c.onFail)
		if got := ValidateJob(job, true); !reflect.DeepEqual(got, []string{c.want}) {
			t.Errorf("%s: %q", c.onFail, got)
		}
	}
	job := checkedJob(t, t.TempDir(), fromCheck)
	if got := ValidateJob(job, true); len(got) != 0 {
		t.Fatalf("%q", got)
	}
	editJob(t, job, "  outputs: [\"data/{date}/sums/{stem}.json\"]\n",
		"  outputs: [\"data/{date}/sums/{stem}.json\"]\n  on_fail: {redo: sum}\n")
	if got := ValidateJob(job, true); !reflect.DeepEqual(got, []string{"sum: `on_fail` belongs to a script step"}) {
		t.Fatalf("%q", got)
	}
}

// The brief's 17 Nov rerun with --from check: the llm step is skipped as
// "before --from", yet its outputs are on disk, so the redo still runs.
func TestARerunFromTheCheckRedoesTheNamedItemFromItsStoredOutput(t *testing.T) {
	tmp := t.TempDir()
	job := checkedJob(t, tmp, fromCheck)
	if first := RunJob(job, day, false, "", options(tmp, &fakeModel{answer: wrongForB(true)})); first.Status != "failed" {
		t.Fatalf("first %s", first.Status)
	}
	model := &fakeModel{answer: wrongForB(false)}
	got := RunJob(job, day, false, "check", options(tmp, model))
	if got.Status != "succeeded" || len(model.calls) != 1 || !strings.Contains(model.calls[0][1], "for b on") {
		t.Fatalf("%s %d calls %v", got.Status, len(model.calls), pyjson.Dumps(got.Steps, false))
	}
	if v := pyjson.Dumps(got.Steps[2].(*pyjson.Object).Value("redone"), false); v != `{"step": "sum", "items": ["b"]}` {
		t.Fatalf("redone %v", v)
	}
}

func TestAFailedCheckWithNothingToRedoSaysWhy(t *testing.T) {
	tmp := t.TempDir()
	job := checkedJob(t, tmp, fromCheck)
	script(t, job, "scripts/check.sh", strings.Replace(checkScript, `"redo": {"%s"`, `"redo": {"zz%s"`, 1))
	got := RunJob(job, day, false, "", options(tmp, &fakeModel{answer: wrongForB(false)}))
	if v := got.Steps[2].(*pyjson.Object).Value("not_redone"); v != "no item of sum to redo" {
		t.Fatalf("not_redone %v", v)
	}
}
