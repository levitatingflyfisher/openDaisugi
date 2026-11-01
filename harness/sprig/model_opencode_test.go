package sprig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeFakeOpenCode(t *testing.T, dir, scriptBody string) string {
	t.Helper()
	bin := filepath.Join(dir, "opencode")
	src := "#!/usr/bin/env python3\nimport json, os, sys, time\n" + scriptBody
	if err := os.WriteFile(bin, []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestOpenCodeArgsBindsModelWithEquals(t *testing.T) {
	args := opencodeArgs("opencode", "anthropic/claude-haiku-4-5")
	joined := strings.Join(args, " ")
	for _, want := range []string{"run", "--format json", "--model=anthropic/claude-haiku-4-5"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("want %q in argv, got %v", want, args)
		}
	}
	for _, a := range args {
		if a == "anthropic/claude-haiku-4-5" || strings.HasPrefix(a, "--pure") {
			t.Fatalf("disallowed argv token %q in %v", a, args)
		}
	}
	noModel := opencodeArgs("opencode", "")
	for _, a := range noModel {
		if strings.HasPrefix(a, "--model") {
			t.Fatalf("empty model must omit --model, got %v", noModel)
		}
	}
}

func TestParseOpenCodeOutputNDJSONAndResultAndErrors(t *testing.T) {
	ndjson := strings.Join([]string{
		`{"type":"step_start"}`,
		`{"type":"text","part":{"text":"hello "}}`,
		`{"type":"text","part":{"text":"world"}}`,
		`{"type":"step_finish","part":{"tokens":{"input":80,"output":12,"cache":{"read":30,"write":5}}}}`,
	}, "\n")
	text, usage, err := parseOpenCodeOutput(ndjson)
	if err != nil {
		t.Fatalf("parseOpenCodeOutput failed: %v", err)
	}
	if text != "hello world" {
		t.Fatalf("text = %q, want %q", text, "hello world")
	}
	if usage.Fresh != 80 || usage.Out != 12 || usage.CacheRead != 30 || usage.CacheWrite != 5 {
		t.Fatalf("unexpected usage: %+v", usage)
	}

	// Single JSON result envelope.
	envText, envUsage, err := parseOpenCodeOutput(`{"type":"result","result":"done","usage":{"input_tokens":10,"output_tokens":4}}`)
	if err != nil || envText != "done" || envUsage.Fresh != 10 || envUsage.Out != 4 {
		t.Fatalf("envelope parse got (%q, %+v, %v)", envText, envUsage, err)
	}

	// Error and malformed cases fail closed.
	for _, bad := range []string{
		"",
		"not json",
		`{"type":"error","error":"auth failed"}`,
		`{"type":"result","is_error":true,"result":"boom"}`,
		`{"type":"step_start"}`,
	} {
		if _, _, err := parseOpenCodeOutput(bad); err == nil {
			t.Fatalf("expected error for input %q", bad)
		}
	}
}

func TestOpenCodeModelRunsLockedEnvWarmCWDAndToolTurn(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	fakeDir := t.TempDir()
	workDir := t.TempDir()
	target := filepath.Join(workDir, "note.txt")
	if err := os.WriteFile(target, []byte("from-opencode\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeFakeOpenCode(t, fakeDir, `
d = `+strconv.Quote(fakeDir)+`
prompt = sys.stdin.read()
with open(os.path.join(d, "meta.json"), "w") as mf:
    json.dump({"argv": sys.argv[1:], "cwd": os.getcwd(), "env": dict(os.environ)}, mf)
if "[tool-result]" not in prompt:
    body = json.dumps({"tool": "read", "input": {"path": `+strconv.Quote(target)+`}})
    reply = "`+"```"+`sprig-tool\n" + body + "\n`+"```"+`"
    print(json.dumps({"type": "text", "part": {"text": reply}}))
    print(json.dumps({"type": "step_finish", "part": {"tokens": {"input": 50, "output": 10, "cache": {"read": 20, "write": 0}}}}))
else:
    print(json.dumps({"type": "text", "part": {"text": "read says from-opencode"}}))
    print(json.dumps({"type": "step_finish", "part": {"tokens": {"input": 15, "output": 8, "cache": {"read": 60, "write": 0}}}}))
`)

	t.Setenv("PATH", fakeDir+":"+os.Getenv("PATH"))
	t.Setenv("OPENCODE_PURE", "1")
	t.Setenv("ANTHROPIC_API_KEY", "secret-ant")
	t.Setenv("OPENAI_API_KEY", "secret-oai")

	warden, wlog := recordingWarden(t)
	var out, errb bytes.Buffer
	code := (&CLI{Version: "t", NewModel: DefaultNewModel}).Run([]string{
		"--wire", "opencode",
		"--warden-cmd", warden,
		"--json",
		"read note.txt",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d, stderr=%s", code, errb.String())
	}

	var meta struct {
		Argv []string          `json:"argv"`
		Cwd  string            `json:"cwd"`
		Env  map[string]string `json:"env"`
	}
	mb, err := os.ReadFile(filepath.Join(fakeDir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(mb, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Cwd != stableNeutralDir() {
		t.Fatalf("opencode cwd = %q, want stableNeutralDir %q", meta.Cwd, stableNeutralDir())
	}
	if meta.Env["DAISUGI_PANDO_SKIP"] != "1" {
		t.Fatalf("want DAISUGI_PANDO_SKIP=1, got %q", meta.Env["DAISUGI_PANDO_SKIP"])
	}
	if _, leaked := meta.Env["OPENCODE_PURE"]; leaked {
		t.Fatalf("OPENCODE_PURE leaked into opencode subprocess env")
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY"} {
		if meta.Env[k] != "" {
			t.Fatalf("provider key %s leaked into opencode subprocess env", k)
		}
	}

	wb, _ := os.ReadFile(wlog)
	if !strings.Contains(string(wb), `"tool_name":"Read"`) {
		t.Fatalf("warden did not gate Read: %s", wb)
	}

	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("stdout not JSON: %q", out.String())
	}
	if doc["answer"] != "read says from-opencode" || doc["model"] != "opencode" {
		t.Fatalf("unexpected json output: %v", doc)
	}
	usage, _ := doc["usage"].(map[string]any)
	if usage["input_tokens"] != float64(65) || usage["cache_read_input_tokens"] != float64(80) || usage["output_tokens"] != float64(18) {
		t.Fatalf("unexpected usage: %v", usage)
	}
}

func TestOpenCodeModelEnforcesTimeout(t *testing.T) {
	fakeDir := t.TempDir()
	bin := writeFakeOpenCode(t, fakeDir, "time.sleep(5)\n")
	m := NewOpenCodeModel()
	m.Binary = bin
	m.Timeout = 150 * time.Millisecond
	_, err := m.Next([]Message{{Role: "user", Text: "hang"}})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("want timeout error, got %v", err)
	}
}
