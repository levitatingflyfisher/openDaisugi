package job

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// write puts text at path, making its folder.
func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func script(t *testing.T, job, rel, body string) {
	write(t, filepath.Join(job, rel), "#!/bin/sh\n"+body, 0o755)
}

func envelope(t *testing.T, job string, allow ...string) {
	text := "generated_by: test\ntask: the job's scripts\npermissions:\n"
	if len(allow) == 0 {
		text += "  shell: false\n"
	} else {
		text += "  shell: true\n  shell_allowlist:\n"
		for _, a := range allow {
			text += "  - " + a + "\n"
		}
	}
	write(t, filepath.Join(job, "envelope.yaml"), text, 0o644)
}

const threeSteps = `name: demo
steps:
- id: gather
  kind: script
  run: scripts/gather.sh {date}
  outputs:
  - data/{date}/numbers.txt
- id: judge
  kind: llm
  depends_on:
  - gather
  prompt: prompts/judge.md
  schema: schemas/sum.schema.json
  inputs:
  - data/{date}/numbers.txt
  outputs:
  - data/{date}/sum.json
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

const sumSchema = `{"type": "object", "additionalProperties": false, "required": ["total"],
 "properties": {"total": {"type": "integer"}, "words": {"type": "array"}}}`

// threeStepJob is gather (script) -> judge (llm) -> publish (script).
func threeStepJob(t *testing.T, tmp string) string {
	job := filepath.Join(tmp, "demo")
	script(t, job, "scripts/gather.sh", "mkdir -p \"data/$1\"\nprintf \"3 4\\n\" > \"data/$1/numbers.txt\"\n")
	script(t, job, "scripts/publish.sh", "cp \"data/$1/sum.json\" \"data/$1/published.json\"\n")
	write(t, filepath.Join(job, "prompts/judge.md"), "Add the numbers. SECRET-PROMPT-TEXT\n", 0o644)
	write(t, filepath.Join(job, "schemas/sum.schema.json"), sumSchema, 0o644)
	envelope(t, job, "scripts/gather.sh", "scripts/publish.sh")
	write(t, filepath.Join(job, "job.yaml"), threeSteps, 0o644)
	return job
}

// editJob rewrites job.yaml through a text replacement.
func editJob(t *testing.T, job, old, new string) {
	t.Helper()
	p := filepath.Join(job, "job.yaml")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), old) {
		t.Fatalf("job.yaml does not hold %q", old)
	}
	write(t, p, strings.Replace(string(raw), old, new, 1), 0o644)
}

func has(lines []string, part string) bool {
	for _, l := range lines {
		if strings.Contains(l, part) {
			return true
		}
	}
	return false
}
