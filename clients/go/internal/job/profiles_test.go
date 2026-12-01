package job

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"daisugi-verify/internal/pyjson"
)

// profileRow is one fake profile: its wire, whether it is local, and its
// answer (empty: the honest sum) or its error.
type profileRow struct {
	wire   string
	local  bool
	answer string
	err    error
}

type profileTable struct {
	rows  map[string]profileRow
	calls []string
}

func (pt *profileTable) resolve(name string) (*Target, string) {
	row, ok := pt.rows[name]
	if !ok {
		return nil, "no agent profile named '" + name + "'"
	}
	return &Target{Name: name, Wire: row.wire, Model: name + "-model", Local: row.local,
		Call: func(prompt string, tools []string) (string, error) {
			pt.calls = append(pt.calls, name)
			if row.err != nil {
				return "", row.err
			}
			if row.answer == "" {
				return addNumbers(prompt), nil
			}
			return row.answer, nil
		}}, ""
}

func profileOptions(tmp string, pt *profileTable, model *fakeModel) *Options {
	o := options(tmp, model)
	o.ResolveProfile = pt.resolve
	return o
}

func tries(t *testing.T, step any) []string {
	t.Helper()
	var out []string
	list, _ := step.(*pyjson.Object).Value("tries").([]any)
	for _, x := range list {
		o := x.(*pyjson.Object)
		out = append(out, o.Value("profile").(string)+" "+o.Value("result").(string))
	}
	return out
}

func withProfiles(t *testing.T, job, lines string) {
	editJob(t, job, "  prompt: prompts/judge.md\n", lines+"  prompt: prompts/judge.md\n")
}

func TestAStepRunsOnItsFirstProfileAndRecordsIt(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	withProfiles(t, job, "  profiles: [first, second]\n")
	pt := &profileTable{rows: map[string]profileRow{"first": {wire: "anthropic"}, "second": {wire: "openai"}}}
	model := &fakeModel{answer: addNumbers}
	got := RunJob(job, day, false, "", profileOptions(tmp, pt, model))
	if got.Status != "succeeded" || len(model.calls) != 0 || !reflect.DeepEqual(pt.calls, []string{"first"}) {
		t.Fatalf("%s %v %v", got.Status, model.calls, pt.calls)
	}
	judge := got.Steps[1].(*pyjson.Object)
	if judge.Value("profile") != "first" || judge.Value("model") != "first-model" {
		t.Fatalf("judge %v", judge)
	}
	if want := []string{"first ok"}; !reflect.DeepEqual(tries(t, judge), want) {
		t.Fatalf("tries %v", tries(t, judge))
	}
}

func TestAFailedCallFallsBackToTheNextProfile(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	withProfiles(t, job, "  profiles: [down, up]\n")
	pt := &profileTable{rows: map[string]profileRow{
		"down": {wire: "agy", err: &CallError{Class: "TimeoutError", Msg: "slow"}},
		"up":   {wire: "claude-code"},
	}}
	got := RunJob(job, day, false, "", profileOptions(tmp, pt, nil))
	if got.Status != "succeeded" {
		t.Fatalf("%+v", got)
	}
	judge := got.Steps[1].(*pyjson.Object)
	if judge.Value("profile") != "up" || judge.Value("model") != "up-model" {
		t.Fatalf("judge %v", judge)
	}
	if want := []string{"down failed: TimeoutError", "up ok"}; !reflect.DeepEqual(tries(t, judge), want) {
		t.Fatalf("tries %v", tries(t, judge))
	}
	raw, _ := os.ReadFile(filepath.Join(job, "runs", got.ID, "logs", "judge.log"))
	if string(raw) != "profile down: TimeoutError: slow\n" {
		t.Fatalf("log %q", raw)
	}
}

func TestEveryProfileFailingFailsTheStep(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	withProfiles(t, job, "  profiles: [a, b]\n")
	pt := &profileTable{rows: map[string]profileRow{
		"a": {wire: "openai", err: errors.New("x")},
		"b": {wire: "agy", err: &CallError{Class: "OSError", Msg: "y"}},
	}}
	got := RunJob(job, day, false, "", profileOptions(tmp, pt, nil))
	judge := got.Steps[1].(*pyjson.Object)
	if judge.Value("status") != "failed" || judge.Value("validation") != "the model call failed: OSError" {
		t.Fatalf("judge %v", judge)
	}
	if want := []string{"a failed: RuntimeError", "b failed: OSError"}; !reflect.DeepEqual(tries(t, judge), want) {
		t.Fatalf("tries %v", tries(t, judge))
	}
}

func TestABadAnswerDoesNotFallBack(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	withProfiles(t, job, "  profiles: [a, b]\n")
	pt := &profileTable{rows: map[string]profileRow{"a": {wire: "openai", answer: `{"total": "seven"}`}, "b": {wire: "openai"}}}
	got := RunJob(job, day, false, "", profileOptions(tmp, pt, nil))
	judge := got.Steps[1].(*pyjson.Object)
	if judge.Value("status") != "failed" || !reflect.DeepEqual(pt.calls, []string{"a", "a"}) {
		t.Fatalf("judge %v calls %v", judge, pt.calls)
	}
	if want := []string{"a invalid"}; !reflect.DeepEqual(tries(t, judge), want) {
		t.Fatalf("tries %v", tries(t, judge))
	}
}

func TestCapturedInputsAndSearchPassOverAProfile(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	withProfiles(t, job, "  profiles: [ghost, cloud, box]\n  captured: true\n")
	pt := &profileTable{rows: map[string]profileRow{"cloud": {wire: "anthropic"}, "box": {wire: "openai", local: true}}}
	got := RunJob(job, day, false, "", profileOptions(tmp, pt, nil))
	judge := got.Steps[1].(*pyjson.Object)
	want := []string{
		"ghost skipped: no agent profile named 'ghost'",
		"cloud skipped: the inputs come from captured sessions and profile cloud is not local",
		"box ok",
	}
	if !reflect.DeepEqual(tries(t, judge), want) || !reflect.DeepEqual(pt.calls, []string{"box"}) {
		t.Fatalf("tries %v calls %v", tries(t, judge), pt.calls)
	}

	job = threeStepJob(t, t.TempDir())
	withProfiles(t, job, "  profiles: [a]\n  tools: [search]\n")
	pt = &profileTable{rows: map[string]profileRow{"a": {wire: "agy"}}}
	got = RunJob(job, day, false, "", profileOptions(tmp, pt, nil))
	judge = got.Steps[1].(*pyjson.Object)
	if judge.Value("validation") != "refused: no profile named can take this step" || len(pt.calls) != 0 {
		t.Fatalf("judge %v", judge)
	}
}

func TestAStepModelWinsOverRunProfilesAndTheSpecChecksProfiles(t *testing.T) {
	tmp := t.TempDir()
	job := threeStepJob(t, tmp)
	withProfiles(t, job, "  model: fake/own\n")
	pt := &profileTable{rows: map[string]profileRow{"p": {wire: "openai"}}}
	model := &fakeModel{answer: addNumbers}
	o := profileOptions(tmp, pt, model)
	o.Profiles = []string{"p"}
	RunJob(job, day, false, "", o)
	if len(pt.calls) != 0 || model.calls[0][0] != "fake/own" {
		t.Fatalf("calls %v %v", pt.calls, model.calls)
	}
	editJob(t, job, "  model: fake/own\n", "  model: fake/own\n  profiles: [a, a]\n")
	problems := ValidateJob(job, false)
	for _, want := range []string{"judge: name a `model` or `profiles`, not both", "judge: profile a is named twice"} {
		if !has(problems, want) {
			t.Fatalf("problems %v lack %q", problems, want)
		}
	}
	if ProfileList([]string{"no spaces"}) != "profile name 'no spaces' is not valid (use 1 to 64 of A-Z a-z 0-9 . _ -)" {
		t.Fatal(ProfileList([]string{"no spaces"}))
	}
}
