package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func jobWrite(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// jobHome is a home with a three-step job (gather, judge, publish) and a
// fake `claude` that answers every prompt with a sum of 7 and records its
// argv and stdin.
func jobHome(t *testing.T) (home, jobDir string) {
	home = t.TempDir()
	jobDir = filepath.Join(home, "jobs", "demo")
	jobWrite(t, filepath.Join(jobDir, "scripts/gather.sh"),
		"#!/bin/sh\nmkdir -p \"data/$1\"\nprintf \"3 4\\n\" > \"data/$1/numbers.txt\"\n", 0o755)
	jobWrite(t, filepath.Join(jobDir, "scripts/publish.sh"),
		"#!/bin/sh\ncp \"data/$1/sum.json\" \"data/$1/published.json\"\n", 0o755)
	jobWrite(t, filepath.Join(jobDir, "prompts/judge.md"), "Add the numbers.\n", 0o644)
	jobWrite(t, filepath.Join(jobDir, "schemas/sum.schema.json"),
		`{"type": "object", "required": ["total"], "properties": {"total": {"type": "integer"}}}`, 0o644)
	jobWrite(t, filepath.Join(jobDir, "envelope.yaml"),
		"generated_by: test\ntask: the job's scripts\npermissions:\n  shell: true\n  shell_allowlist:\n  - scripts/gather.sh\n  - scripts/publish.sh\n", 0o644)
	jobWrite(t, filepath.Join(jobDir, "job.yaml"), `name: demo
steps:
- id: gather
  kind: script
  run: scripts/gather.sh {date}
  outputs: ["data/{date}/numbers.txt"]
- id: judge
  kind: llm
  depends_on: [gather]
  prompt: prompts/judge.md
  schema: schemas/sum.schema.json
  inputs: ["data/{date}/numbers.txt"]
  outputs: ["data/{date}/sum.json"]
- id: approve
  kind: human
  depends_on: [judge]
  question: Publish this sum?
  outputs: ["data/{date}/approved.json"]
- id: publish
  kind: script
  depends_on: [approve]
  run: scripts/publish.sh {date}
  inputs: ["data/{date}/sum.json"]
  outputs: ["data/{date}/published.json"]
`, 0o644)
	jobWrite(t, filepath.Join(home, "bin/claude"),
		"#!/bin/sh\nhere=$(dirname \"$0\")\necho \"$@\" > \"$here/claude.argv\"\ncat > \"$here/claude.stdin\"\necho '{\"total\": 7}'\n", 0o755)
	return home, jobDir
}

func runJob(t *testing.T, home string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Main(&Env{Args: args, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + home, "PATH=" + filepath.Join(home, "bin") + ":/usr/bin:/bin",
			"TMPDIR=" + t.TempDir()}})
	return code, out.String(), errb.String()
}

func TestJobValidate(t *testing.T) {
	home, jobDir := jobHome(t)
	code, out, _ := runJob(t, home, "job", "validate", jobDir)
	want := "demo: 4 steps (2 script, 1 llm, 1 human)\n  1. gather (script)\n  2. judge (llm)\n  3. approve (human)\n  4. publish (script)\nOK\n"
	if code != 0 || out != want {
		t.Fatalf("exit %d\n%s", code, out)
	}
	os.Remove(filepath.Join(jobDir, "scripts/gather.sh"))
	code, out, _ = runJob(t, home, "job", "validate", jobDir)
	if code != 1 || !strings.HasSuffix(out, "  PROBLEM gather: script not found: scripts/gather.sh\n1 problem\n") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if code, _, errs := runJob(t, home, "job", "validate"); code != 2 || !strings.Contains(errs, "Missing argument 'JOB_DIR'.") {
		t.Fatalf("exit %d\n%s", code, errs)
	}
}

func TestJobRunAnswerAndRuns(t *testing.T) {
	home, jobDir := jobHome(t)
	code, out, errs := runJob(t, home, "job", "run", jobDir, "--date", "2026-11-16")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	lines := strings.Split(out, "\n")
	if lines[0] != "Run 0001 of demo for 2026-11-16: waiting" ||
		!strings.HasPrefix(lines[1], "  gather   script  ok        ") || !strings.HasSuffix(lines[1], " ms") ||
		!strings.HasPrefix(lines[3], "  approve  human   waiting   0.0 ms") ||
		!strings.HasPrefix(lines[4], "  publish  script  blocked   0.0 ms") ||
		lines[5] != "Waiting: approve: Publish this sum?" ||
		lines[6] != "Answer: daisugi job answer "+jobDir+" 0001 --step approve --yes" {
		t.Fatalf("%s", out)
	}
	// The plain call: no --output-format, cold-prefix flags stripped, prompt under [user].
	argv, _ := os.ReadFile(filepath.Join(home, "bin/claude.argv"))
	stdin, _ := os.ReadFile(filepath.Join(home, "bin/claude.stdin"))
	if string(argv) != "-p --model=haiku --no-session-persistence --tools  --strict-mcp-config --mcp-config={\"mcpServers\":{}}\n" ||
		string(stdin) != "[user]\nAdd the numbers.\n\n--- data/2026-11-16/numbers.txt ---\n3 4\n" {
		t.Fatalf("argv %q stdin %q", argv, stdin)
	}
	code, out, _ = runJob(t, home, "job", "answer", jobDir, "0001", "--step", "approve", "--yes", "--json")
	if code != 0 || !strings.Contains(out, "\"status\": \"succeeded\"") || !strings.HasPrefix(out, "{\n \"date\": \"2026-11-16\",\n \"dry_run\": false,\n \"id\": \"0001\",") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	code, out, _ = runJob(t, home, "job", "runs", jobDir)
	if code != 0 || !strings.HasPrefix(out, "0001  2026-11-16  succeeded  4 steps, 4 done, 0 failed, 0 waiting, ") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// Exit codes: 2 for a job that does not start, 1 for a failed run.
	if code, out, _ = runJob(t, home, "job", "run", jobDir, "--date", "tomorrow"); code != 2 ||
		out != "the date must be YYYY-MM-DD or YYYY-MM-DD-suffix, not 'tomorrow'\n" {
		t.Fatalf("exit %d\n%s", code, out)
	}
	jobWrite(t, filepath.Join(home, "bin/claude"), "#!/bin/sh\ncat > /dev/null\necho no\n", 0o755)
	if code, out, _ = runJob(t, home, "job", "run", jobDir, "--date", "2026-11-17"); code != 1 ||
		!strings.Contains(out, "  judge    llm     failed    ") || !strings.Contains(out, "  (invalid: not JSON)\n") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestJobImproveDoesNothingWhileTheSettingIsOff(t *testing.T) {
	home, jobDir := jobHome(t)
	before, _ := os.ReadFile(filepath.Join(jobDir, "job.yaml"))
	code, out, _ := runJob(t, home, "job", "improve", jobDir)
	if code != 0 || out != "self_improve is off. Nothing was done.\n" {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if after, _ := os.ReadFile(filepath.Join(jobDir, "job.yaml")); string(after) != string(before) {
		t.Fatal("job.yaml changed")
	}
	// The group is hidden at the top, and improve inside it.
	if _, out, _ := runJob(t, home, "--help"); strings.Contains(out, "\n  job ") {
		t.Fatal("the top-level help lists job")
	}
	if _, out, _ := runJob(t, home, "job", "--help"); strings.Contains(out, "improve") || !strings.Contains(out, "  validate ") {
		t.Fatalf("job help:\n%s", out)
	}
}

func searchJob(t *testing.T) (home, jobDir string) {
	home, jobDir = jobHome(t)
	p := filepath.Join(jobDir, "job.yaml")
	raw, _ := os.ReadFile(p)
	jobWrite(t, p, strings.Replace(string(raw), "  prompt: prompts/judge.md\n", "  prompt: prompts/judge.md\n  tools: [search]\n", 1), 0o644)
	return home, jobDir
}

// On the claude-code backend a step with tools: [search] is `claude -p`
// with its web search tool allowed, and nothing else.
func TestJobSearchToolOnTheClaudeCodeBackend(t *testing.T) {
	home, jobDir := searchJob(t)
	code, out, errs := runJob(t, home, "job", "run", jobDir, "--date", "2026-11-16")
	if code != 0 || !strings.Contains(out, "  judge    llm     ok  ") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	argv, _ := os.ReadFile(filepath.Join(home, "bin/claude.argv"))
	stdin, _ := os.ReadFile(filepath.Join(home, "bin/claude.stdin"))
	// The oracle's order: the cold-prefix flags, then the call's own.
	if string(argv) != "-p --model=haiku --no-session-persistence --allowedTools WebSearch\n" || !strings.HasPrefix(string(stdin), "[user]\nAdd the numbers.\n") {
		t.Fatalf("argv %q stdin %q", argv, stdin)
	}
}

// On the HTTP backend there is no search API, so the step fails with a
// plain reason and no request is made.
func TestJobSearchToolOnTheHTTPBackend(t *testing.T) {
	home, jobDir := searchJob(t)
	var out, errb bytes.Buffer
	code := Main(&Env{Args: []string{"job", "run", jobDir, "--date", "2026-11-16"}, Stdin: strings.NewReader(""),
		Stdout: &out, Stderr: &errb, Environ: []string{"HOME=" + home, "PATH=" + filepath.Join(home, "bin") + ":/usr/bin:/bin",
			"TMPDIR=" + t.TempDir(), "OPENDAISUGI_LLM_BACKEND=api", "ANTHROPIC_API_KEY=sk-test-0000",
			"ANTHROPIC_API_BASE=http://127.0.0.1:9"}})
	want := "  (refused: the search tool needs the claude-code backend: no search API is set up for the HTTP backend)\n"
	if code != 1 || !strings.Contains(out.String(), want) {
		t.Fatalf("exit %d\n%s\n%s", code, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(home, "bin/claude.argv")); err == nil {
		t.Fatal("claude was called")
	}
}
