package job

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/supervise"
)

const day = "2026-11-16" // a Monday

// fakeModel answers from a function and keeps every call.
type fakeModel struct {
	answer func(prompt string) string
	calls  [][3]string
	err    error
}

func (f *fakeModel) call(model, prompt string, tools []string) (string, error) {
	f.calls = append(f.calls, [3]string{model, prompt, strings.Join(tools, ",")})
	if f.err != nil {
		return "", f.err
	}
	return f.answer(prompt), nil
}

// addNumbers is the honest answer to the three-step job's judge prompt.
func addNumbers(prompt string) string {
	lines := strings.Split(strings.TrimSpace(prompt), "\n")
	total := 0
	for _, w := range strings.Fields(lines[len(lines)-1]) {
		n, _ := strconv.Atoi(w)
		total += n
	}
	return `{"total": ` + strconv.Itoa(total) + `}`
}

func fixed(text string) func(string) string { return func(string) string { return text } }

func options(tmp string, model *fakeModel) *Options {
	if model == nil {
		model = &fakeModel{answer: addNumbers}
	}
	return &Options{ModelCall: model.call, DefaultModel: "fake/model", Approval: supervise.Always{},
		DataDir: filepath.Join(tmp, "data-home"), IsLocal: func(string) bool { return false }}
}

func states(steps []any) []string {
	var out []string
	for _, s := range steps {
		o := s.(*pyjson.Object)
		out = append(out, o.Value("step").(string)+" "+o.Value("kind").(string)+" "+o.Value("status").(string))
	}
	return out
}

func readJSON(t *testing.T, path string) *pyjson.Object {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return mustJSON(t, string(raw)).(*pyjson.Object)
}

func TestAScriptLLMScriptJobGivesItsOutputs(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	model := &fakeModel{answer: addNumbers}
	got := RunJob(job, day, false, "", options(tmp, model))
	if got.Status != "succeeded" {
		t.Fatalf("%+v", got)
	}
	want := []string{"gather script ok", "judge llm ok", "publish script ok"}
	if !reflect.DeepEqual(states(got.Steps), want) {
		t.Fatalf("steps %v", states(got.Steps))
	}
	for _, name := range []string{"sum.json", "published.json"} {
		raw, _ := os.ReadFile(filepath.Join(job, "data", day, name))
		if string(raw) != "{\n \"total\": 7\n}\n" {
			t.Fatalf("%s holds %q", name, raw)
		}
	}
	if len(model.calls) != 1 || model.calls[0][0] != "fake/model" || model.calls[0][2] != "" {
		t.Fatalf("calls %v", model.calls)
	}
	if p := model.calls[0][1]; p != "Add the numbers. SECRET-PROMPT-TEXT\n\n--- data/2026-11-16/numbers.txt ---\n3 4\n" {
		t.Fatalf("prompt %q", p)
	}
	record := readJSON(t, filepath.Join(job, "runs", got.ID, "run.json"))
	if record.Value("status") != "succeeded" || record.Value("date") != day {
		t.Fatalf("record %v", pyjson.Dumps(record, false))
	}
	steps := record.Value("steps").([]any)
	judge := steps[1].(*pyjson.Object)
	if judge.Value("validation") != "ok" || len(judge.Value("input_hash").(string)) != 64 {
		t.Fatalf("judge %v", pyjson.Dumps(judge, false))
	}
	if steps[0].(*pyjson.Object).Value("exit") != (pyjson.Int{Text: "0"}) {
		t.Fatalf("gather %v", pyjson.Dumps(steps[0], false))
	}
}

func TestAnAnswerThatBreaksTheSchemaFailsTheStepAndBlocksTheNext(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	got := RunJob(job, day, false, "", options(tmp, &fakeModel{answer: fixed(`{"total": "seven"}`)}))
	want := []string{"gather script ok", "judge llm failed", "publish script blocked"}
	if got.Status != "failed" || !reflect.DeepEqual(states(got.Steps), want) {
		t.Fatalf("%s %v", got.Status, states(got.Steps))
	}
	if v := got.Steps[1].(*pyjson.Object).Value("validation"); v != "invalid: $.total: not of type integer" {
		t.Fatalf("validation %v", v)
	}
	if _, err := os.Stat(filepath.Join(job, "data", day, "sum.json")); err == nil {
		t.Fatal("the bad answer was written")
	}
}

func TestAnAnswerInACodeFenceIsReadAndAStepModelWins(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	editJob(t, job, "  prompt: prompts/judge.md\n", "  prompt: prompts/judge.md\n  model: fake/other\n")
	model := &fakeModel{answer: fixed("```json\n{\"total\": 7}\n```")}
	got := RunJob(job, day, false, "", options(tmp, model))
	if got.Status != "succeeded" || model.calls[0][0] != "fake/other" {
		t.Fatalf("%s %v", got.Status, model.calls)
	}
}

func humanJob(t *testing.T, tmp string) string {
	job := threeStepJob(t, tmp)
	editJob(t, job, "- id: publish\n  kind: script\n  depends_on:\n  - judge\n", `- id: approve
  kind: human
  depends_on:
  - judge
  question: Publish this sum?
  inputs:
  - data/{date}/sum.json
  outputs:
  - data/{date}/approved.json
- id: publish
  kind: script
  depends_on:
  - approve
`)
	return job
}

func TestAHumanStepStopsTheRunAsWaitingAndAnAnswerResumesIt(t *testing.T) {
	tmp := t.TempDir()
	job := humanJob(t, tmp)
	opts := options(tmp, nil)
	got := RunJob(job, day, false, "", opts)
	want := []string{"gather script ok", "judge llm ok", "approve human waiting", "publish script blocked"}
	if got.Status != "waiting" || !reflect.DeepEqual(states(got.Steps), want) {
		t.Fatalf("%s %v %v", got.Status, states(got.Steps), got.Problems)
	}
	raw, _ := os.ReadFile(filepath.Join(job, "runs", got.ID, "waiting.json"))
	wantWaiting := "{\n \"run\": \"0001\",\n \"steps\": [\n  {\n   \"output\": \"data/2026-11-16/approved.json\",\n" +
		"   \"question\": \"Publish this sum?\",\n   \"step\": \"approve\"\n  }\n ]\n}\n"
	if string(raw) != wantWaiting {
		t.Fatalf("waiting.json %q", raw)
	}
	first := got.TraceID
	// An answer to a step that is not waiting is refused.
	if bad := AnswerJob(job, got.ID, "judge", "", true, opts); bad.Status != "refused" ||
		!reflect.DeepEqual(bad.Problems, []string{"step judge of run 0001 is not waiting"}) {
		t.Fatalf("%+v", bad)
	}
	if bad := AnswerJob(job, got.ID, "approve", "", false, opts); bad.Status != "refused" ||
		!reflect.DeepEqual(bad.Problems, []string{"give the answer as a file, or say yes: one of the two"}) {
		t.Fatalf("%+v", bad)
	}
	if bad := AnswerJob(job, "0009", "approve", "", true, opts); bad.Status != "refused" ||
		!reflect.DeepEqual(bad.Problems, []string{"no run 0009"}) {
		t.Fatalf("%+v", bad)
	}
	done := AnswerJob(job, got.ID, "approve", "", true, opts)
	want = []string{"gather script ok", "judge llm ok", "approve human answered", "publish script ok"}
	if done.Status != "succeeded" || !reflect.DeepEqual(states(done.Steps), want) {
		t.Fatalf("%s %v", done.Status, states(done.Steps))
	}
	if raw, _ := os.ReadFile(filepath.Join(job, "data", day, "approved.json")); string(raw) != "{\n \"answer\": \"yes\"\n}\n" {
		t.Fatalf("approved.json %q", raw)
	}
	if _, err := os.Stat(filepath.Join(job, "runs", got.ID, "waiting.json")); err == nil {
		t.Fatal("waiting.json is still there")
	}
	// A run that went on keeps one trace.
	if first == "" || done.TraceID != first {
		t.Fatalf("trace %q then %q", first, done.TraceID)
	}
	traces, _ := filepath.Glob(filepath.Join(tmp, "data-home", "journal", "traces", "*.yaml"))
	if len(traces) != 1 {
		t.Fatalf("traces %v", traces)
	}
}

func TestAScriptStepOutsideTheEnvelopeIsRefusedBeforeAnythingRuns(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	envelope(t, job, "scripts/gather.sh")
	got := RunJob(job, day, false, "", options(tmp, nil))
	if got.Status != "rejected" || !reflect.DeepEqual(states(got.Steps), []string{"publish script rejected"}) {
		t.Fatalf("%s %v", got.Status, states(got.Steps))
	}
	if _, err := os.Stat(filepath.Join(job, "data")); err == nil {
		t.Fatal("a step ran")
	}
}

func TestAJobWithAProblemOrABadDateDoesNotRun(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	got := RunJob(job, "16 Nov", false, "", options(tmp, nil))
	if got.Status != "invalid" || !reflect.DeepEqual(got.Problems,
		[]string{"the date must be YYYY-MM-DD or YYYY-MM-DD-suffix, not '16 Nov'"}) {
		t.Fatalf("%+v", got)
	}
	got = RunJob(job, day, false, "nowhere", options(tmp, nil))
	if got.Status != "invalid" || !reflect.DeepEqual(got.Problems, []string{"--from names no step: nowhere"}) {
		t.Fatalf("%+v", got)
	}
	os.Remove(filepath.Join(job, "scripts/gather.sh"))
	got = RunJob(job, day, false, "", options(tmp, nil))
	if got.Status != "invalid" || !has(got.Problems, "gather: script not found") {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(job, "runs")); err == nil {
		t.Fatal("a run was recorded")
	}
}

func TestTheTraceHasJobStepsAndOriginAndNoPromptText(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	opts := options(tmp, nil)
	opts.Origin = pyjson.NewObject().Set("fenced", true).Set("pane", "p1")
	got := RunJob(job, day, false, "", opts)
	raw, err := os.ReadFile(filepath.Join(tmp, "data-home", "journal", "traces", got.TraceID+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{"task: job demo\n", "\njob: demo\n", "job_run:\n  id: '0001'\n  date: '2026-11-16'\n  dry_run: false\n  status: succeeded\n",
		"  - step: judge\n    kind: llm\n    status: ok\n", "origin:\n  fenced: true\n  pane: p1\n  job: demo\n",
		"command: scripts/gather.sh 2026-11-16\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the trace lacks %q:\n%s", want, text)
		}
	}
	for _, never := range []string{"SECRET-PROMPT-TEXT", "numbers.txt", "fake/model"} {
		if strings.Contains(text, never) {
			t.Errorf("the trace holds %q", never)
		}
	}
}

func TestADryRunSkipsTheModelAndTakesAStandIn(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	model := &fakeModel{answer: addNumbers}
	got := RunJob(job, day, true, "", options(tmp, model))
	want := []string{"gather script ok", "judge llm skipped", "publish script failed"}
	if got.Status != "failed" || !reflect.DeepEqual(states(got.Steps), want) || len(model.calls) != 0 {
		t.Fatalf("%s %v", got.Status, states(got.Steps))
	}
	if r := got.Steps[1].(*pyjson.Object).Value("reason"); r != "dry run, and no stand-in" {
		t.Fatalf("reason %v", r)
	}
	write(t, filepath.Join(job, "data", day, "sum.json"), "{\"total\": 9}\n", 0o644)
	got = RunJob(job, day, true, "", options(tmp, model))
	want = []string{"gather script ok", "judge llm stand-in", "publish script ok"}
	if got.Status != "succeeded" || !reflect.DeepEqual(states(got.Steps), want) || len(model.calls) != 0 {
		t.Fatalf("%s %v", got.Status, states(got.Steps))
	}
}

func TestAForeachStepAsksOncePerFileAndSkipsAnEmptyOne(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	script(t, job, "scripts/gather.sh", "mkdir -p \"data/$1/parts\"\nprintf \"3 4\\n\" > \"data/$1/numbers.txt\"\n"+
		"printf \"1 2\\n\" > \"data/$1/parts/a.txt\"\nprintf \"5 5\\n\" > \"data/$1/parts/b.txt\"\n: > \"data/$1/parts/c.txt\"\n")
	script(t, job, "scripts/publish.sh", "cat data/$1/sums/*.json > \"data/$1/published.json\"\n")
	write(t, filepath.Join(job, "job.yaml"), `name: demo
steps:
- id: gather
  kind: script
  run: scripts/gather.sh {date}
  outputs: ["data/{date}/parts/"]
- id: judge
  kind: llm
  depends_on: [gather]
  prompt: prompts/judge.md
  schema: schemas/sum.schema.json
  foreach: data/{date}/parts/*.txt
  outputs: ["data/{date}/sums/{stem}.json"]
- id: publish
  kind: script
  depends_on: [judge]
  run: scripts/publish.sh {date}
  inputs: ["data/{date}/sums/"]
  outputs: ["data/{date}/published.json"]
`, 0o644)
	model := &fakeModel{answer: addNumbers}
	got := RunJob(job, day, false, "", options(tmp, model))
	if got.Status != "succeeded" || len(model.calls) != 2 {
		t.Fatalf("%s %v %d calls", got.Status, pyjson.Dumps(got.Steps, false), len(model.calls))
	}
	judge := got.Steps[1].(*pyjson.Object)
	items := judge.Value("items").([]any)
	if len(items) != 2 || items[0].(*pyjson.Object).Value("item") != "a" ||
		items[1].(*pyjson.Object).Value("file") != "data/2026-11-16/parts/b.txt" {
		t.Fatalf("items %v", pyjson.Dumps(items, false))
	}
	if _, has := items[0].(*pyjson.Object).Get("step"); has {
		t.Fatal("an item keeps its step name")
	}
	if raw, _ := os.ReadFile(filepath.Join(job, "data", day, "sums/b.json")); string(raw) != "{\n \"total\": 10\n}\n" {
		t.Fatalf("b.json %q", raw)
	}
}

func TestDaysWhenFromAndCaptured(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	editJob(t, job, "  run: scripts/publish.sh {date}\n", "  run: scripts/publish.sh {date}\n  days: [tue]\n")
	got := RunJob(job, day, false, "", options(tmp, nil))
	last := got.Steps[2].(*pyjson.Object)
	if got.Status != "succeeded" || last.Value("status") != "skipped" || last.Value("reason") != "does not run on mon" {
		t.Fatalf("%s %v", got.Status, pyjson.Dumps(last, false))
	}
	editJob(t, job, "  days: [tue]\n", "  when: data/{date}/flag.json\n")
	write(t, filepath.Join(job, "data", day, "flag.json"), "[]\n", 0o644)
	got = RunJob(job, day, false, "", options(tmp, nil))
	last = got.Steps[2].(*pyjson.Object)
	if last.Value("status") != "skipped" || last.Value("reason") != "nothing in data/2026-11-16/flag.json" {
		t.Fatalf("%v", pyjson.Dumps(last, false))
	}
	write(t, filepath.Join(job, "data", day, "flag.json"), "[1]\n", 0o644)
	got = RunJob(job, day, false, "publish", options(tmp, nil))
	want := []string{"gather script skipped", "judge llm skipped", "publish script ok"}
	if !reflect.DeepEqual(states(got.Steps), want) || got.Steps[0].(*pyjson.Object).Value("reason") != "before --from" {
		t.Fatalf("%v", pyjson.Dumps(got.Steps, false))
	}
	editJob(t, job, "  prompt: prompts/judge.md\n", "  prompt: prompts/judge.md\n  captured: true\n")
	model := &fakeModel{answer: addNumbers}
	got = RunJob(job, day, false, "", options(tmp, model))
	v := got.Steps[1].(*pyjson.Object).Value("validation")
	if got.Status != "failed" || len(model.calls) != 0 ||
		v != "refused: the inputs come from captured sessions and fake/model is not a local model" {
		t.Fatalf("%s %v", got.Status, v)
	}
	opts := options(tmp, model)
	opts.IsLocal = func(string) bool { return true }
	if got = RunJob(job, day, false, "", opts); got.Status != "succeeded" {
		t.Fatalf("%s", got.Status)
	}
}

func TestAFailingScriptAModelErrorAndRuns(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	model := &fakeModel{err: &CallError{Class: "RuntimeError", Msg: "boom"}}
	got := RunJob(job, day, false, "", options(tmp, model))
	if v := got.Steps[1].(*pyjson.Object).Value("validation"); got.Status != "failed" || v != "the model call failed: RuntimeError" {
		t.Fatalf("%s %v", got.Status, v)
	}
	if raw, _ := os.ReadFile(filepath.Join(job, "runs/0001/logs/judge.log")); string(raw) != "RuntimeError: boom\n" {
		t.Fatalf("log %q", raw)
	}
	script(t, job, "scripts/gather.sh", "echo no luck\nexit 3\n")
	got = RunJob(job, day, false, "", options(tmp, nil))
	first := got.Steps[0].(*pyjson.Object)
	if got.Status != "failed" || first.Value("reason") != "exit 3" || first.Value("exit") != (pyjson.Int{Text: "3"}) {
		t.Fatalf("%s %v", got.Status, pyjson.Dumps(first, false))
	}
	if raw, _ := os.ReadFile(filepath.Join(job, "runs/0002/logs/gather.log")); string(raw) != "no luck\n" {
		t.Fatalf("log %q", raw)
	}
	script(t, job, "scripts/gather.sh", "true\n")
	os.RemoveAll(filepath.Join(job, "data"))
	got = RunJob(job, day, false, "", options(tmp, nil))
	if r := got.Steps[0].(*pyjson.Object).Value("reason"); r != "did not write data/2026-11-16/numbers.txt" {
		t.Fatalf("reason %v", r)
	}
	rows := ListRuns(job)
	if len(rows) != 3 {
		t.Fatalf("rows %v", pyjson.Dumps(rows, false))
	}
	row := rows[1].(*pyjson.Object)
	for key, want := range map[string]any{"id": "0002", "date": day, "status": "failed", "dry_run": false,
		"steps": pyjson.Int{Text: "3"}, "ok": pyjson.Int{Text: "0"}, "failed": pyjson.Int{Text: "1"}, "waiting": pyjson.Int{Text: "0"}} {
		if row.Value(key) != want {
			t.Errorf("%s is %v, want %v", key, row.Value(key), want)
		}
	}
}

func TestToolsAreHandedToTheCallAndAClientThatHasNoneRefuses(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	editJob(t, job, "  prompt: prompts/judge.md\n", "  prompt: prompts/judge.md\n  tools: [search]\n")
	model := &fakeModel{answer: addNumbers}
	if got := RunJob(job, day, false, "", options(tmp, model)); got.Status != "succeeded" || model.calls[0][2] != "search" {
		t.Fatalf("%s %v", got.Status, model.calls)
	}
	// The configured client says why it cannot give the step its tools,
	// and no call is made.
	opts := options(tmp, model)
	opts.ToolRefusal = func(model string, tools []string) string {
		if model != "fake/model" || len(tools) != 1 || tools[0] != "search" {
			t.Errorf("asked about %s %v", model, tools)
		}
		return "the search tool needs the claude-code backend: no search API is set up for the HTTP backend"
	}
	got := RunJob(job, day, false, "", opts)
	want := "refused: the search tool needs the claude-code backend: no search API is set up for the HTTP backend"
	if v := got.Steps[1].(*pyjson.Object).Value("validation"); got.Status != "failed" || v != want || len(model.calls) != 1 {
		t.Fatalf("%s %v %d calls", got.Status, v, len(model.calls))
	}
}

// A bad answer is asked again once (the daily brief's first real run, 17 Nov).

func TestJSONWithProseAroundItIsRead(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	said := "Here is the total.\n\n```json\n{\"total\": 7}\n```\n\nI added 3 and 4."
	got := RunJob(job, day, false, "", options(tmp, &fakeModel{answer: fixed(said)}))
	if got.Status != "succeeded" {
		t.Fatalf("%s %v", got.Status, states(got.Steps))
	}
}

func TestABadAnswerIsAskedAgainOnceWithTheReason(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	answers := []string{`{"total": "seven"}`, `{"total": 7}`}
	model := &fakeModel{answer: func(string) string { a := answers[0]; answers = answers[1:]; return a }}
	got := RunJob(job, day, false, "", options(tmp, model))
	if got.Status != "succeeded" || len(model.calls) != 2 {
		t.Fatalf("%s %d", got.Status, len(model.calls))
	}
	again := model.calls[1][1]
	if !strings.HasPrefix(again, model.calls[0][1]) || !strings.Contains(again, "$.total: not of type integer") {
		t.Fatalf("second prompt %q", again)
	}
	judge := got.Steps[1].(*pyjson.Object)
	if judge.Value("validation") != "ok" || judge.Value("retried") != "invalid: $.total: not of type integer" {
		t.Fatalf("judge %v", pyjson.Dumps(judge, false))
	}
}

func TestTwoBadAnswersFailTheStepAndBothAreKeptInTheLogs(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	model := &fakeModel{answer: fixed("I cannot add these.")}
	got := RunJob(job, day, false, "", options(tmp, model))
	if got.Status != "failed" || len(model.calls) != 2 {
		t.Fatalf("%s %d", got.Status, len(model.calls))
	}
	if v := got.Steps[1].(*pyjson.Object).Value("validation"); v != "invalid: not JSON" {
		t.Fatalf("validation %v", v)
	}
	log, err := os.ReadFile(filepath.Join(job, "runs", got.ID, "logs", "judge.answer.log"))
	if err != nil || strings.Count(string(log), "I cannot add these.") != 2 {
		t.Fatalf("log %q %v", log, err)
	}
}
