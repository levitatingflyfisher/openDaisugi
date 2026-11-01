package job

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"daisugi-verify/internal/pyjson"
)

func TestAGoodJobHasNoProblems(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	if got := ValidateJob(job, true); len(got) != 0 {
		t.Fatalf("problems: %q", got)
	}
	j, _ := LoadJob(job)
	var ids []string
	for _, s := range StepOrder(j) {
		ids = append(ids, s.ID)
	}
	if !reflect.DeepEqual(ids, []string{"gather", "judge", "publish"}) {
		t.Fatalf("order %v", ids)
	}
}

func TestValidateCatchesACycle(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	editJob(t, job, "- id: gather\n  kind: script\n", "- id: gather\n  kind: script\n  depends_on: [publish]\n")
	got := ValidateJob(job, true)
	if !has(got, "cycle among: gather, judge, publish") {
		t.Fatalf("problems: %q", got)
	}
}

func TestValidateCatchesAMissingInput(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	editJob(t, job, "  inputs:\n  - data/{date}/numbers.txt\n", "  inputs:\n  - data/{date}/other.txt\n")
	got := ValidateJob(job, true)
	want := "judge: input data/{date}/other.txt is made by no earlier step and is not in the job folder"
	if !reflect.DeepEqual(got, []string{want}) {
		t.Fatalf("problems: %q", got)
	}
}

func TestValidateCatchesAMissingScriptAndOneThatCannotRun(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	if err := os.Chmod(filepath.Join(job, "scripts/publish.sh"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(job, "scripts/gather.sh")); err != nil {
		t.Fatal(err)
	}
	got := ValidateJob(job, true)
	want := []string{"gather: script not found: scripts/gather.sh", "publish: script is not executable: scripts/publish.sh"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("problems: %q", got)
	}
}

func TestValidateCatchesAMissingPromptAndSchema(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	os.Remove(filepath.Join(job, "prompts/judge.md"))
	os.Remove(filepath.Join(job, "schemas/sum.schema.json"))
	got := ValidateJob(job, true)
	want := []string{"judge: prompt not found: prompts/judge.md", "judge: schema not found: schemas/sum.schema.json"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("problems: %q", got)
	}
}

func TestValidateCatchesTheShape(t *testing.T) {
	job := filepath.Join(t.TempDir(), "bad")
	envelope(t, job)
	write(t, filepath.Join(job, "job.yaml"), `name: Bad Name
extra: 1
steps:
- id: a
  kind: robot
- id: b
  kind: script
  colour: red
  days: [someday]
- id: b
  kind: human
- id: c
  kind: llm
  outputs: [../x.json, y.json]
  tools: [browse]
- id: d
  kind: human
  outputs: ["out/{stem}.json"]
  depends_on: [nobody]
- 7
`, 0o644)
	got := ValidateJob(job, true)
	want := []string{
		"unknown key `extra`",
		"`name` must be lower-case letters, digits and hyphens",
		"a: unknown kind 'robot'",
		"b: unknown key `colour`",
		"b: unknown day 'someday' (use mon, tue, wed, thu, fri, sat, sun)",
		"b: a script step needs `run`",
		"step 3: the id 'b' is used twice",
		"c: unknown tool 'browse'",
		"c: an llm step needs `prompt`",
		"c: an llm step needs `schema`",
		"c: an llm step has exactly one output",
		"c: the path ../x.json must stay inside the job folder",
		"d: a human step needs `question`",
		"d: the path out/{stem}.json uses {stem}, which is not filled here",
		"step 6: must be a mapping",
		"d: depends on unknown step 'nobody'",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("problems:\n%q\nwant\n%q", got, want)
	}
}

func TestAJobNeedsAnEnvelope(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	os.Remove(filepath.Join(job, "envelope.yaml"))
	got := ValidateJob(job, true)
	want := []string{"envelope.yaml is missing: a job runs only inside its envelope"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("problems: %q", got)
	}
}

func TestValidateNamesAScriptOutsideTheEnvelope(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	envelope(t, job, "scripts/gather.sh")
	got := ValidateJob(job, true)
	if len(got) != 1 || !has(got, "publish: outside the envelope: ") {
		t.Fatalf("problems: %q", got)
	}
}

func TestForeachNeedsTheStemInItsOutput(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	editJob(t, job, "  prompt: prompts/judge.md\n", "  prompt: prompts/judge.md\n  foreach: data/{date}/*.txt\n")
	got := ValidateJob(job, true)
	if !has(got, "judge: a foreach step's outputs need {stem}, or each file would overwrite the last") {
		t.Fatalf("problems: %q", got)
	}
}

func TestASchemaKeywordDaisugiDoesNotCheckIsAProblem(t *testing.T) {
	job := threeStepJob(t, t.TempDir())
	write(t, filepath.Join(job, "schemas/sum.schema.json"), `{"type": "object", "oneOf": []}`, 0o644)
	got := ValidateJob(job, true)
	want := []string{"judge: schema schemas/sum.schema.json: $: the keyword `oneOf` is not checked here"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("problems: %q", got)
	}
}

func TestSchemaSubset(t *testing.T) {
	schema := mustJSON(t, `{"type": "object", "required": ["name", "n"], "additionalProperties": false,
	 "properties": {"name": {"type": "string", "minLength": 2, "pattern": "^[a-z]+$"},
	  "n": {"type": "integer", "minimum": 1, "maximum": 9},
	  "tags": {"type": "array", "maxItems": 2, "items": {"enum": ["a", "b"]}},
	  "flag": {"const": true}}}`)
	if got := CheckSchema(schema, "$"); len(got) != 0 {
		t.Fatalf("schema problems %q", got)
	}
	for _, c := range []struct {
		value string
		want  []string
	}{
		{`{"name": "ab", "n": 3}`, nil},
		{`[1]`, []string{"$: not of type object"}},
		{`{"name": "a", "n": 3}`, []string{"$.name: shorter than 2"}},
		{`{"name": "AB", "n": 3}`, []string{"$.name: does not match the pattern"}},
		{`{"name": "ab", "n": 0}`, []string{"$.n: below the minimum 1"}},
		{`{"name": "ab", "n": 3.0}`, nil},
		{`{"name": "ab", "n": 3.5}`, []string{"$.n: not of type integer"}},
		{`{"name": "ab", "n": true}`, []string{"$.n: not of type integer"}},
		{`{"name": "ab"}`, []string{"$: the key `n` is missing"}},
		{`{"name": "ab", "n": 3, "x": 1}`, []string{"$.x: not an allowed key"}},
		{`{"name": "ab", "n": 3, "tags": ["a", "c", "b"]}`, []string{"$.tags: more than 2 items", "$.tags[1]: not one of the allowed values"}},
		{`{"name": "ab", "n": 3, "flag": 1}`, nil},
		{`{"name": "ab", "n": 3, "flag": false}`, []string{"$.flag: not the fixed value"}},
	} {
		got := ValidateValue(mustJSON(t, c.value), schema, "$")
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q, want %q", c.value, got, c.want)
		}
	}
}

func mustJSON(t *testing.T, text string) any {
	t.Helper()
	v, err := pyjson.Loads(text)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
