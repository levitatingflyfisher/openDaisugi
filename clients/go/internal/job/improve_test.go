package job

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/internal/pyjson"
)

const (
	metaMark = "Write one Python script"
	promoted = "scripts/promoted/judge.py"
	goodSrc  = `#!/usr/bin/env python3
import json, sys
out, numbers = sys.argv[1], sys.argv[2]
total = sum(int(w) for w in open(numbers).read().split())
json.dump({"total": total}, open(out, "w"))
`
)

var wrongSrc = strings.Replace(goodSrc, `"total": total`, `"total": total + 1`, 1)

func days(from, to int) []string {
	var out []string
	for d := 16 + from; d < 16+to; d++ {
		out = append(out, fmt.Sprintf("2026-11-%02d", d))
	}
	return out
}

// models is the job's model and the meta-model in one: a prompt that asks
// for a script gets source; any other gets the sum.
type models struct {
	source    string
	calls     int
	metaCalls []string
}

func (m *models) call(model, prompt string, tools []string) (string, error) {
	if strings.Contains(prompt, metaMark) {
		m.metaCalls = append(m.metaCalls, prompt)
		return pyjson.Dumps(pyjson.NewObject().Set("source", m.source), true), nil
	}
	m.calls++
	return addNumbers(prompt), nil
}

func improving(tmp string, m *models) *Options {
	o := options(tmp, nil)
	o.ModelCall = m.call
	o.SelfImprove = true
	return o
}

func readyJob(t *testing.T, tmp string, allowPromoted bool) string {
	job := threeStepJob(t, filepath.Join(tmp, "jobs"))
	allow := []string{"scripts/gather.sh", "scripts/publish.sh"}
	if allowPromoted {
		allow = append(allow, promoted)
	}
	envelope(t, job, allow...)
	return job
}

func runDays(t *testing.T, job string, opts *Options, dates []string) *RunResult {
	t.Helper()
	var last *RunResult
	for _, d := range dates {
		last = RunJob(job, d, false, "", opts)
		if last.Err != nil {
			t.Fatal(last.Err)
		}
	}
	return last
}

func stepOf(t *testing.T, job, id string) *Step {
	t.Helper()
	j, problems := LoadJob(job)
	if j == nil || len(problems) > 0 {
		t.Fatalf("job.yaml: %q", problems)
	}
	return j.Step(id)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestWithTheSettingOffNothingHappens(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, true)
	before := readFile(t, filepath.Join(job, "job.yaml"))
	m := &models{source: goodSrc}
	opts := improving(tmp, m)
	opts.SelfImprove = false
	if last := runDays(t, job, opts, days(0, 6)); last.Status != "succeeded" || last.Improve != nil {
		t.Fatalf("%+v", last)
	}
	report := ImproveJob(job, opts)
	if !report.Off || !reflect.DeepEqual(report.Lines, []string{"self_improve is off. Nothing was done."}) {
		t.Fatalf("%+v", report)
	}
	if len(m.metaCalls) != 0 || readFile(t, filepath.Join(job, "job.yaml")) != before {
		t.Fatal("something happened")
	}
	for _, p := range []string{filepath.Join(job, "scripts/promoted"), filepath.Join(tmp, "jobs/meta-convert"),
		filepath.Join(job, "runs/improve.json")} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s was made", p)
		}
	}
}

func TestAfterFiveSameRunsAScriptThatReplaysIsSwappedIn(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, true)
	before := readFile(t, filepath.Join(job, "job.yaml"))
	m := &models{source: goodSrc}
	opts := improving(tmp, m)
	early := runDays(t, job, opts, days(0, 4))
	if len(m.metaCalls) != 0 || !reflect.DeepEqual(early.Improve.Lines, []string{"judge: 4 of the 5 runs it needs"}) {
		t.Fatalf("%+v", early.Improve)
	}
	fifth := runDays(t, job, opts, days(4, 5))
	if !reflect.DeepEqual(fifth.Improve.Promoted, []string{"judge"}) || len(m.metaCalls) != 1 {
		t.Fatalf("%q", fifth.Improve.Lines)
	}
	wantLine := "judge: promoted to scripts/promoted/judge.py: replayed 5 runs (the file before it is job.yaml.1)"
	if !reflect.DeepEqual(fifth.Improve.Lines, []string{wantLine}) {
		t.Fatalf("%q", fifth.Improve.Lines)
	}
	step := stepOf(t, job, "judge")
	if step.Kind != "script" || step.Run != promoted+" 'data/{date}/sum.json' 'data/{date}/numbers.txt'" || step.Prompt != "" {
		t.Fatalf("%+v", step)
	}
	wantFrom := `{"prompt": "prompts/judge.md", "schema": "schemas/sum.schema.json", "at_run": "0005", "meta_run": "0001"}`
	if got := pyjson.Dumps(step.PromotedFrom, false); got != wantFrom {
		t.Fatalf("promoted_from %s", got)
	}
	// The file as PyYAML writes it.
	wantYAML := `name: demo
steps:
- id: gather
  kind: script
  run: scripts/gather.sh {date}
  outputs:
  - data/{date}/numbers.txt
- id: judge
  kind: script
  run: scripts/promoted/judge.py 'data/{date}/sum.json' 'data/{date}/numbers.txt'
  depends_on:
  - gather
  inputs:
  - data/{date}/numbers.txt
  outputs:
  - data/{date}/sum.json
  promoted_from:
    prompt: prompts/judge.md
    schema: schemas/sum.schema.json
    at_run: '0005'
    meta_run: '0001'
- id: publish
  kind: script
  depends_on:
  - judge
  run: scripts/publish.sh {date}
  inputs:
  - data/{date}/sum.json
  outputs:
  - data/{date}/published.json
`
	if got := readFile(t, filepath.Join(job, "job.yaml")); got != wantYAML {
		t.Fatalf("job.yaml:\n%s", got)
	}
	if st, err := os.Stat(filepath.Join(job, promoted)); err != nil || st.Mode()&0o111 == 0 ||
		readFile(t, filepath.Join(job, promoted)) != goodSrc {
		t.Fatal("the script is not in place")
	}
	if readFile(t, filepath.Join(job, "job.yaml.1")) != before {
		t.Fatal("the revision before the swap is not kept")
	}
	if got := ValidateJob(job, true); len(got) != 0 {
		t.Fatalf("problems %q", got)
	}
	if _, err := os.Stat(filepath.Join(job, "runs/replay")); err == nil {
		t.Fatal("the replay scratch is still there")
	}
	asked := m.metaCalls[0]
	if !strings.Contains(asked, "Add the numbers. SECRET-PROMPT-TEXT") || strings.Count(asked, "3 4") < 5 {
		t.Fatalf("the meta-model saw:\n%s", asked)
	}
	// The promotion is a run of the meta-job, with its steps, and a trace.
	meta := filepath.Join(tmp, "jobs/meta-convert")
	if got := ValidateJob(meta, true); len(got) != 0 {
		t.Fatalf("meta problems %q", got)
	}
	runs := LoadRuns(meta)
	if len(runs) != 1 || runs[0].Value("job") != "meta-convert" || runs[0].Value("purpose") != "promotion" ||
		pyjson.Dumps(runs[0].Value("target"), false) != `{"job": "demo", "step": "judge"}` {
		t.Fatalf("%s", pyjson.Dumps(runs, false))
	}
	want := []string{"write-script llm ok", "replay script ok", "swap script ok"}
	if !reflect.DeepEqual(states(list(runs[0].Value("steps"))), want) {
		t.Fatalf("%v", states(list(runs[0].Value("steps"))))
	}
	trace := readFile(t, filepath.Join(tmp, "data-home/journal/traces", text(runs[0], "trace_id")+".yaml"))
	if !strings.Contains(trace, "\njob: meta-convert\n") || !strings.Contains(trace, "  purpose: promotion\n  target:\n    job: demo\n    step: judge\n") ||
		strings.Contains(trace, "import json") {
		t.Fatalf("trace:\n%s", trace)
	}
	// The same check ran on the meta-job: one run is not five.
	if fifth.Improve.Meta == nil || !reflect.DeepEqual(fifth.Improve.Meta.Lines, []string{"write-script: 1 of the 5 runs it needs"}) {
		t.Fatalf("meta %+v", fifth.Improve.Meta)
	}
	// The next run uses the script: no model call, the same answer.
	sixth := runDays(t, job, opts, days(5, 6))
	judge := sixth.Steps[1].(*pyjson.Object)
	if sixth.Status != "succeeded" || m.calls != 5 || judge.Value("kind") != "script" || judge.Value("validation") != "ok" {
		t.Fatalf("%s %d %s", sixth.Status, m.calls, pyjson.Dumps(judge, false))
	}
}

func TestAScriptThatFailsTheReplayIsNotSwappedInAndWaits(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, true)
	before := readFile(t, filepath.Join(job, "job.yaml"))
	m := &models{source: wrongSrc}
	opts := improving(tmp, m)
	fifth := runDays(t, job, opts, days(0, 5))
	want := []string{"judge: not promoted: the script's output differs from the stored one (run 0001)"}
	if len(fifth.Improve.Promoted) != 0 || !reflect.DeepEqual(fifth.Improve.Lines, want) {
		t.Fatalf("%q", fifth.Improve.Lines)
	}
	if readFile(t, filepath.Join(job, "job.yaml")) != before {
		t.Fatal("job.yaml changed")
	}
	run := LoadRuns(filepath.Join(tmp, "jobs/meta-convert"))[0]
	wantSteps := []string{"write-script llm ok", "replay script failed", "swap script skipped"}
	if run.Value("status") != "failed" || !reflect.DeepEqual(states(list(run.Value("steps"))), wantSteps) {
		t.Fatalf("%s", pyjson.Dumps(run, false))
	}
	later := runDays(t, job, opts, days(5, 9))
	if len(m.metaCalls) != 1 || !reflect.DeepEqual(later.Improve.Lines, []string{"judge: tried at run 0005; waits for 1 more run"}) {
		t.Fatalf("%q", later.Improve.Lines)
	}
	runDays(t, job, opts, days(9, 10))
	if len(m.metaCalls) != 2 {
		t.Fatalf("%d meta calls", len(m.metaCalls))
	}
}

func TestAScriptTheEnvelopeDoesNotAllowIsNotSwappedIn(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, false)
	m := &models{source: goodSrc}
	fifth := runDays(t, job, improving(tmp, m), days(0, 5))
	want := []string{"judge: not promoted: the job's envelope does not allow " + promoted + "; add it to shell_allowlist"}
	if !reflect.DeepEqual(fifth.Improve.Lines, want) {
		t.Fatalf("%q", fifth.Improve.Lines)
	}
	if stepOf(t, job, "judge").Kind != "llm" {
		t.Fatal("the step was swapped")
	}
	// Checked before the meta-job runs: no model call and no try counted,
	// so once the envelope allows it the next improve promotes.
	if len(m.metaCalls) != 0 {
		t.Fatalf("%d meta calls", len(m.metaCalls))
	}
	envelope(t, job, "scripts/gather.sh", "scripts/publish.sh", promoted)
	if report := ImproveJob(job, improving(tmp, m)); !reflect.DeepEqual(report.Promoted, []string{"judge"}) {
		t.Fatalf("%q", report.Lines)
	}
}

func TestAPromotedScriptThatFailsTwiceIsDemoted(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, true)
	m := &models{source: goodSrc}
	opts := improving(tmp, m)
	runDays(t, job, opts, days(0, 5))
	script(t, job, promoted, "exit 1\n") // the script stops working
	sixth := runDays(t, job, opts, days(5, 6))
	if sixth.Status != "failed" || !reflect.DeepEqual(sixth.Improve.Lines,
		[]string{"judge: the promoted script failed in 1 run; 2 demote it"}) {
		t.Fatalf("%s %q", sixth.Status, sixth.Improve.Lines)
	}
	seventh := runDays(t, job, opts, days(6, 7))
	if !reflect.DeepEqual(seventh.Improve.Demoted, []string{"judge"}) {
		t.Fatalf("%q", seventh.Improve.Lines)
	}
	step := stepOf(t, job, "judge")
	if step.Kind != "llm" || step.Prompt != "prompts/judge.md" || step.Schema != "schemas/sum.schema.json" ||
		step.Run != "" || step.PromotedFrom != nil {
		t.Fatalf("%+v", step)
	}
	yaml := readFile(t, filepath.Join(job, "job.yaml"))
	if !strings.Contains(yaml, "  note: 'demoted on ") || !strings.Contains(yaml, promoted+" failed in runs 0006 and 0007") {
		t.Fatalf("job.yaml:\n%s", yaml)
	}
	if _, err := os.Stat(filepath.Join(job, "job.yaml.2")); err != nil {
		t.Fatal("job.yaml.2 is missing")
	}
	metaRuns := LoadRuns(filepath.Join(tmp, "jobs/meta-convert"))
	if len(metaRuns) != 2 || metaRuns[1].Value("purpose") != "demotion" ||
		!reflect.DeepEqual(states(list(metaRuns[1].Value("steps"))), []string{"swap script ok"}) {
		t.Fatalf("%s", pyjson.Dumps(metaRuns, false))
	}
	eighth := runDays(t, job, opts, days(7, 8))
	if eighth.Status != "succeeded" || m.calls != 6 || len(m.metaCalls) != 1 ||
		!reflect.DeepEqual(eighth.Improve.Lines, []string{"judge: tried at run 0007; waits for 4 more runs"}) {
		t.Fatalf("%s %d %q", eighth.Status, m.calls, eighth.Improve.Lines)
	}
}

func TestInAGitRepoTheSwapIsACommit(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, true)
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", job}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	git("config", "commit.gpgsign", "false")
	git("add", "job.yaml", "envelope.yaml", "scripts", "prompts", "schemas")
	git("commit", "-q", "-m", "the job")
	fifth := runDays(t, job, improving(tmp, &models{source: goodSrc}), days(0, 5))
	if !reflect.DeepEqual(fifth.Improve.Lines, []string{"judge: promoted to scripts/promoted/judge.py: replayed 5 runs (committed)"}) {
		t.Fatalf("%q", fifth.Improve.Lines)
	}
	if _, err := os.Stat(filepath.Join(job, "job.yaml.1")); err == nil {
		t.Fatal("job.yaml.1 was written")
	}
	if log := strings.Split(git("log", "--format=%s"), "\n"); log[0] != "job demo: promote step judge to a script (replayed 5 runs)" {
		t.Fatalf("log %q", log)
	}
	if changed := strings.Fields(git("show", "--name-only", "--format=", "HEAD")); !reflect.DeepEqual(changed, []string{"job.yaml", promoted}) {
		t.Fatalf("changed %q", changed)
	}
}

func TestNoCandidates(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, true)
	// A step that answers one input two ways is no candidate.
	n := 0
	moody := &fakeModel{answer: func(prompt string) string {
		if strings.Contains(prompt, metaMark) {
			t.Error("the meta-model must not be asked")
		}
		n++
		return fmt.Sprintf(`{"total": %d}`, 7+n%2)
	}}
	opts := options(tmp, moody)
	opts.SelfImprove = true
	fifth := runDays(t, job, opts, days(0, 5))
	if !reflect.DeepEqual(fifth.Improve.Lines, []string{"judge: gave different outputs for the same input"}) {
		t.Fatalf("%q", fifth.Improve.Lines)
	}
	// Runs from a fenced caller are not promoted by an unfenced one.
	tmp = t.TempDir()
	job = readyJob(t, tmp, true)
	m := &models{source: goodSrc}
	fenced := improving(tmp, m)
	fenced.SelfImprove = false
	fenced.Origin = pyjson.NewObject().Set("fenced", true).Set("pane", "p1")
	runDays(t, job, fenced, days(0, 5))
	report := ImproveJob(job, improving(tmp, m))
	if !reflect.DeepEqual(report.Lines, []string{"judge: not promoted: its runs came from a fenced caller"}) || len(m.metaCalls) != 0 {
		t.Fatalf("%q", report.Lines)
	}
	// A meta-job without the write step stops the promotion.
	tmp = t.TempDir()
	job = readyJob(t, tmp, true)
	if err := os.Rename(threeStepJob(t, filepath.Join(tmp, "x")), filepath.Join(tmp, "jobs/meta-convert")); err != nil {
		t.Fatal(err)
	}
	fifth = runDays(t, job, improving(tmp, &models{source: goodSrc}), days(0, 5))
	want := []string{"judge: not promoted: the meta-job in meta-convert has no llm step `write-script`"}
	if !reflect.DeepEqual(fifth.Improve.Lines, want) {
		t.Fatalf("%q", fifth.Improve.Lines)
	}
	// That stop is not a try: once the meta-job is fixed, the next improve
	// promotes (the brief, 18 Nov).
	if err := os.RemoveAll(filepath.Join(tmp, "jobs/meta-convert")); err != nil {
		t.Fatal(err)
	}
	if report := ImproveJob(job, improving(tmp, &models{source: goodSrc})); !reflect.DeepEqual(report.Promoted, []string{"judge"}) {
		t.Fatalf("%q", report.Lines)
	}
}

// The meta-job's files are the oracle's own, byte for byte.
func TestTheMetaJobIsTheOracles(t *testing.T) {
	oracle := filepath.Join("..", "..", "..", "..", "src", "opendaisugi", "job", "meta")
	if _, err := os.Stat(oracle); err != nil {
		t.Skip("the oracle's source is not beside this module")
	}
	for _, rel := range metaFiles {
		if readFile(t, filepath.Join(oracle, rel)) != readFile(t, filepath.Join("meta", rel)) {
			t.Errorf("%s differs from the oracle's", rel)
		}
	}
}

// bareGit is a repo with no identity anywhere: no global or system config.
func bareGit(t *testing.T, tmp, job string) func(args ...string) string {
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(tmp, "no-global"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, v := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "EMAIL"} {
		t.Setenv(v, "")
		os.Unsetenv(v)
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", job}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "commit.gpgsign", "false")
	return git
}

// The brief, 18 Nov: the box has no git identity, so the swap's commit
// failed and job.yaml.1 was kept. The runner passes the project's own
// identity when the repo has none.
func TestInAGitRepoWithNoIdentityTheSwapIsStillACommit(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, true)
	git := bareGit(t, tmp, job)
	seed := []string{"-c", "user.name=Seed", "-c", "user.email=seed@example.invalid"}
	git(append(seed, "add", ".")...)
	git(append(seed, "commit", "-q", "-m", "the job")...)
	runDays(t, job, improving(tmp, &models{source: goodSrc}), days(0, 5))
	if _, err := os.Stat(filepath.Join(job, "job.yaml.1")); err == nil {
		t.Fatal("job.yaml.1 was written")
	}
	if who := git("log", "-1", "--format=%an <%ae>"); who != "OpenDaisugi Contributors <opendaisugi@users.noreply.github.com>\n" {
		t.Fatalf("author %q", who)
	}
}

func TestARepoWithItsOwnIdentityKeepsIt(t *testing.T) {
	tmp := t.TempDir()
	job := readyJob(t, tmp, true)
	git := bareGit(t, tmp, job)
	git("config", "user.name", "Friend")
	git("config", "user.email", "friend@example.invalid")
	git("add", ".")
	git("commit", "-q", "-m", "the job")
	runDays(t, job, improving(tmp, &models{source: goodSrc}), days(0, 5))
	if who := git("log", "-1", "--format=%an <%ae>"); who != "Friend <friend@example.invalid>\n" {
		t.Fatalf("author %q", who)
	}
}
