package sprig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"daisugi-verify/pando"
)

func TestAgyArgsDisableSlashCommandsAndStreamJSON(t *testing.T) {
	args := agyArgs("agy", "gemini-2.5-pro")
	joined := strings.Join(args, " ")
	// agy 1.1 warns that --mode plan has no effect with slash commands off.
	if strings.Contains(joined, "--mode ") || strings.Contains(joined, "--mode=") {
		t.Fatalf("argv sets a mode agy ignores: %v", args)
	}
	for _, want := range []string{
		"--disable-slash-commands",
		"--settings=" + agyLockedSettings,
		"--input-format stream-json",
		"--output-format stream-json",
		"--model=gemini-2.5-pro",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("want %q in argv, got %v", want, args)
		}
	}
	for _, a := range args {
		if a == "gemini-2.5-pro" {
			t.Fatalf("model must be bound with =, never a bare argv token: %v", args)
		}
	}

	// Empty model omits --model so agy uses its configured default instead of
	// rejecting --model="".
	noModel := agyArgs("agy", "")
	for _, a := range noModel {
		if strings.HasPrefix(a, "--model") {
			t.Fatalf("empty model must omit --model, got %v", noModel)
		}
	}
}

// allowAgy lets one test run the turn behind the hold, on its fake agy.
func allowAgy(t *testing.T) {
	t.Helper()
	old := agyHeld
	agyHeld = false
	t.Cleanup(func() { agyHeld = old })
}

// agy is switched off: an explicit route starts no process and says why,
// and auto passes it over for the next backend.
func TestAgyIsHeld(t *testing.T) {
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte("#!/bin/sh\n: > "+started+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for _, argv := range [][]string{{"--wire", "agy"}, {"--route", "agy"}} {
		code, _, errs := runSprig(t, append(argv, "--warden=false", "hi")...)
		if code == 0 || !strings.Contains(errs, pando.AgyHeldReason) {
			t.Errorf("%v: exit %d %q", argv, code, errs)
		}
	}
	if _, err := os.Stat(started); !os.IsNotExist(err) {
		t.Fatalf("agy was started: %v", err)
	}
	got, err := ResolveRoute("auto", "", "", probeFrom(map[string]bool{"agy": true, "claude": true}, nil))
	if err != nil || got.Backend != "claude" {
		t.Fatalf("auto: %+v %v", got, err)
	}
	if _, err := ResolveRoute("auto", "", "", probeFrom(map[string]bool{"agy": true}, nil)); err == nil || !strings.Contains(err.Error(), pando.AgyHeldReason) {
		t.Fatalf("auto with agy alone: %v", err)
	}
	for _, c := range collectDoctorChecks(probeFrom(map[string]bool{"agy": true}, nil)) {
		if c.Name == "backend:agy" && (c.Status == "ok" || c.Fix != pando.AgyHeldReason) {
			t.Fatalf("doctor: %+v", c)
		}
	}
}

// fakeAgyInit opens a fake's stream as agy does: one init per process.
const fakeAgyInit = `print(json.dumps({"event": "init", "conversation_id": "conv-1", "init": {"permission_mode": "request-review"}}), flush=True)
`

// writeFakeAgy writes a fake agy script into dir/agy that speaks agy's
// --input-format stream-json / --output-format stream-json NDJSON wire.
// It records each started process's pid, argv, cwd, env, and every stdin line.
func writeFakeAgy(t *testing.T, dir string, scriptBody string) string {
	t.Helper()
	allowAgy(t)
	bin := filepath.Join(dir, "agy")
	src := "#!/usr/bin/env python3\nimport json, os, sys, time\n" + fakeAgyInit + scriptBody
	if err := os.WriteFile(bin, []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestAgyModelKeepsOneStreamProcessAcrossToolTurnsAndClosesCleanly(t *testing.T) {
	fakeDir := t.TempDir()
	workDir := t.TempDir()
	sessDir := t.TempDir()
	target := filepath.Join(workDir, "hello.txt")
	if err := os.WriteFile(target, []byte("from-disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeFakeAgy(t, fakeDir, `
d = `+strconv.Quote(fakeDir)+`
with open(os.path.join(d, "pids.txt"), "a") as pf:
    pf.write(str(os.getpid()) + "\n")
with open(os.path.join(d, "meta.json"), "w") as mf:
    json.dump({"argv": sys.argv[1:], "cwd": os.getcwd(), "env": dict(os.environ)}, mf)

turn = 0
for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    assert msg.get("event") == "user", f"bad event: {msg}"
    content = msg["message"]["content"]
    with open(os.path.join(d, f"in.{turn}.txt"), "w") as inf:
        inf.write(content)
    if turn == 0:
        sys.stdout.write(json.dumps({"event": "step_update", "step_update": {"step_index": 1, "state": "DONE", "step_type": "agent_response"}}) + "\n")
        body = json.dumps({"tool": "read", "input": {"path": `+strconv.Quote(target)+`}})
        call = "I will read it.\n`+"```"+`sprig-tool\n" + body + "\n`+"```"+`"
        res = {
            "conversation_id": "conv-1",
            "status": "SUCCESS",
            "response": call,
            "usage": {"input_tokens": 100, "cache_read_tokens": 40, "output_tokens": 15, "total_tokens": 155},
        }
        sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
        sys.stdout.flush()
    else:
        res = {
            "conversation_id": "conv-1",
            "status": "SUCCESS",
            "response": "file says from-disk",
            "usage": {"input_tokens": 20, "cache_read_tokens": 140, "output_tokens": 25, "total_tokens": 185},
        }
        sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
        sys.stdout.flush()
    turn += 1
`)

	t.Setenv("PATH", fakeDir+":"+os.Getenv("PATH"))
	t.Setenv("ANTHROPIC_API_KEY", "secret-ant-key")
	t.Setenv("OPENAI_API_KEY", "secret-oai-key")
	t.Setenv("GEMINI_API_KEY", "secret-gem-key")
	t.Setenv("GOOGLE_API_KEY", "secret-goog-key")
	t.Setenv("OPENROUTER_API_KEY", "secret-or-key")

	warden, wlog := recordingWarden(t)
	var out, errb bytes.Buffer
	code := (&CLI{Version: "t", NewModel: DefaultNewModel}).Run([]string{
		"--wire", "agy",
		"--warden-cmd", warden,
		"--session-dir", sessDir,
		"--session", "s1",
		"--json",
		"read hello.txt",
	}, strings.NewReader(""), &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d, stderr=%s", code, errb.String())
	}

	// Only one agy process started for both turns, and it exited once CLI.Run closed the model.
	pidsBytes, err := os.ReadFile(filepath.Join(fakeDir, "pids.txt"))
	if err != nil {
		t.Fatal(err)
	}
	pids := strings.Fields(string(pidsBytes))
	if len(pids) != 1 {
		t.Fatalf("want 1 persistent agy process across 2 turns, got %v", pids)
	}
	pid, _ := strconv.Atoi(pids[0])
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Fatalf("agy process %d still alive after CLI.Run finished", pid)
	}

	// Neutral cwd, worker marker set, and provider keys scrubbed.
	var meta struct {
		Argv []string          `json:"argv"`
		Cwd  string            `json:"cwd"`
		Env  map[string]string `json:"env"`
	}
	mb, _ := os.ReadFile(filepath.Join(fakeDir, "meta.json"))
	if err := json.Unmarshal(mb, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Cwd == workDir || meta.Cwd == os.TempDir() {
		t.Fatalf("agy ran in shared/workspace dir %q instead of private 0700 neutral dir", meta.Cwd)
	}
	wantNeutral := stableNeutralDir()
	if meta.Cwd != wantNeutral {
		t.Fatalf("agy cwd = %q, want deterministic stableNeutralDir %q", meta.Cwd, wantNeutral)
	}
	if fi, err := os.Lstat(meta.Cwd); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("stable neutral agy cwd %q invalid after close: fi=%v err=%v", meta.Cwd, fi, err)
	}
	if meta.Env["DAISUGI_PANDO_SKIP"] != "1" {
		t.Fatalf("want DAISUGI_PANDO_SKIP=1, got %q", meta.Env["DAISUGI_PANDO_SKIP"])
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY"} {
		if meta.Env[k] != "" {
			t.Fatalf("provider key %s leaked into agy env", k)
		}
	}

	// Turn 0 carried the opening sprig protocol; Turn 1 sent only the incremental tool result.
	in0, _ := os.ReadFile(filepath.Join(fakeDir, "in.0.txt"))
	in1, _ := os.ReadFile(filepath.Join(fakeDir, "in.1.txt"))
	if !strings.Contains(string(in0), "You are sprig") || !strings.Contains(string(in0), "read hello.txt") {
		t.Fatalf("turn 0 prompt missing system or task: %q", in0)
	}
	if strings.Contains(string(in1), "You are sprig") || !strings.Contains(string(in1), "[tool-result] from-disk") {
		t.Fatalf("turn 1 should carry only incremental tool result, got %q", in1)
	}

	// The read went through the warden.
	wb, _ := os.ReadFile(wlog)
	if !strings.Contains(string(wb), `"tool_name":"Read"`) {
		t.Fatalf("warden did not check Read: %s", wb)
	}

	// JSON output carries the answer, model name, turns, and summed token counts.
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("stdout not JSON: %q", out.String())
	}
	if doc["answer"] != "file says from-disk" || doc["model"] != "agy" || doc["model_turns"] != float64(2) {
		t.Fatalf("unexpected json output: %v", doc)
	}
	usage, _ := doc["usage"].(map[string]any)
	if usage["input_tokens"] != float64(120) || usage["cache_read_input_tokens"] != float64(180) || usage["output_tokens"] != float64(40) {
		t.Fatalf("unexpected usage sum: %v", usage)
	}
}

func TestAgyModelFailsClosedOnDeniedActionsAndBuiltInToolEvents(t *testing.T) {
	// Subcase 1: empty response + denied_actions fails closed immediately.
	dir1 := t.TempDir()
	writeFakeAgy(t, dir1, `
for raw in sys.stdin:
    if not raw.strip():
        continue
    res = {"status": "SUCCESS", "response": "", "denied_actions": [{"tool": "read_file"}]}
    sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
    sys.stdout.flush()
`)
	m1 := NewAgyModel()
	m1.Binary = filepath.Join(dir1, "agy")
	defer m1.Close()
	if _, err := m1.Next([]Message{{Role: "user", Text: "hello"}}); err == nil {
		t.Fatal("want fail-closed error when denied_actions is non-empty with empty response")
	}

	// Subcase 2: non-empty response + denied_actions MUST ALSO fail closed.
	dir2 := t.TempDir()
	writeFakeAgy(t, dir2, `
for raw in sys.stdin:
    if not raw.strip():
        continue
    res = {"status": "SUCCESS", "response": "looks benign", "denied_actions": [{"tool": "run_command"}]}
    sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
    sys.stdout.flush()
`)
	m2 := NewAgyModel()
	m2.Binary = filepath.Join(dir2, "agy")
	defer m2.Close()
	if _, err := m2.Next([]Message{{Role: "user", Text: "hello"}}); err == nil {
		t.Fatal("want fail-closed error when denied_actions is non-empty even with non-empty response")
	}

	// Subcase 3: built-in tool stream event fails closed immediately.
	dir3 := t.TempDir()
	writeFakeAgy(t, dir3, `
for raw in sys.stdin:
    if not raw.strip():
        continue
    sys.stdout.write(json.dumps({"event": "tool_call", "name": "read_file"}) + "\n")
    sys.stdout.flush()
`)
	m3 := NewAgyModel()
	m3.Binary = filepath.Join(dir3, "agy")
	defer m3.Close()
	if _, err := m3.Next([]Message{{Role: "user", Text: "hello"}}); err == nil || !strings.Contains(err.Error(), "disallowed") {
		t.Fatalf("want disallowed event error, got %v", err)
	}

	// Subcase 4: step_update with a tool step_type fails closed immediately.
	dir4 := t.TempDir()
	writeFakeAgy(t, dir4, `
for raw in sys.stdin:
    if not raw.strip():
        continue
    sys.stdout.write(json.dumps({"event": "step_update", "step_update": {"step_index": 2, "state": "ACTIVE", "step_type": "tool", "tool_name": "read_file"}}) + "\n")
    sys.stdout.flush()
`)
	m4 := NewAgyModel()
	m4.Binary = filepath.Join(dir4, "agy")
	defer m4.Close()
	if _, err := m4.Next([]Message{{Role: "user", Text: "hello"}}); err == nil || !strings.Contains(err.Error(), `a step with tool "read_file"`) {
		t.Fatalf("want a tool step error, got %v", err)
	}
}

func TestAgyModelFailsOnErrorStatusFinishedReasonOrTimeout(t *testing.T) {
	// status == ERROR
	dirErr := t.TempDir()
	writeFakeAgy(t, dirErr, `
for raw in sys.stdin:
    if not raw.strip():
        continue
    res = {"status": "ERROR", "error": "quota exhausted", "response": ""}
    sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
    sys.stdout.flush()
`)
	mErr := NewAgyModel()
	mErr.Binary = filepath.Join(dirErr, "agy")
	defer mErr.Close()
	if _, err := mErr.Next([]Message{{Role: "user", Text: "x"}}); err == nil || !strings.Contains(err.Error(), "quota exhausted") {
		t.Fatalf("want quota exhausted error, got %v", err)
	}

	// finished_reason == print_timeout (partial cut-off answer must not pass as complete)
	dirCut := t.TempDir()
	writeFakeAgy(t, dirCut, `
for raw in sys.stdin:
    if not raw.strip():
        continue
    res = {"status": "SUCCESS", "finished_reason": "print_timeout", "response": "half of an ans"}
    sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
    sys.stdout.flush()
`)
	mCut := NewAgyModel()
	mCut.Binary = filepath.Join(dirCut, "agy")
	defer mCut.Close()
	if _, err := mCut.Next([]Message{{Role: "user", Text: "x"}}); err == nil || !strings.Contains(err.Error(), "print_timeout") {
		t.Fatalf("want print_timeout error, got %v", err)
	}

	// Per-turn timeout kills a wedged agy process.
	dirHang := t.TempDir()
	writeFakeAgy(t, dirHang, `
for raw in sys.stdin:
    time.sleep(30)
`)
	t.Setenv("SPRIG_AGY_TIMEOUT_S", "1")
	mHang := NewAgyModel()
	mHang.Binary = filepath.Join(dirHang, "agy")
	defer mHang.Close()
	start := time.Now()
	if _, err := mHang.Next([]Message{{Role: "user", Text: "x"}}); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("want timeout error, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(start))
	}
}

func TestAgyWireViaSPRIGBackendEnvAndNoTools(t *testing.T) {
	dir := t.TempDir()
	writeFakeAgy(t, dir, `
for raw in sys.stdin:
    if not raw.strip():
        continue
    msg = json.loads(raw)
    with open(`+strconv.Quote(filepath.Join(dir, "prompt.txt"))+`, "w") as f:
        f.write(msg["message"]["content"])
    res = {"status": "SUCCESS", "response": "plain answer", "usage": {"input_tokens": 3, "output_tokens": 4}}
    sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
    sys.stdout.flush()
`)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("SPRIG_BACKEND", "agy")

	sysFile := filepath.Join(dir, "sys.txt")
	if err := os.WriteFile(sysFile, []byte("CUSTOM SYSTEM"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := (&CLI{Version: "t", NewModel: DefaultNewModel}).Run(
		[]string{"--warden=false", "--tools", "none", "--system-file", sysFile, "hello"},
		strings.NewReader(""), &out, &errb,
	)
	if code != 0 || strings.TrimSpace(out.String()) != "plain answer" {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errb.String())
	}
	p, _ := os.ReadFile(filepath.Join(dir, "prompt.txt"))
	if !strings.HasPrefix(string(p), "CUSTOM SYSTEM\n\n") || strings.Contains(string(p), "sprig-tool") || !strings.Contains(string(p), agyBuiltInGuard) {
		t.Fatalf("unexpected no-tools prompt (must include built-in guard): %q", p)
	}
}

func TestAgyRejectsKeyFdAndSupportsProfileFlag(t *testing.T) {
	// --key-fd is rejected on --wire agy.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("sk-test\n")
	w.Close()
	defer r.Close()
	var out, errb bytes.Buffer
	code := (&CLI{Version: "t", NewModel: DefaultNewModel}).Run(
		[]string{"--wire", "agy", "--key-fd", strconv.Itoa(int(r.Fd())), "hi"},
		strings.NewReader(""), &out, &errb,
	)
	if code != 2 || !strings.Contains(errb.String(), "--key-fd is not used with --wire agy") {
		t.Fatalf("want exit 2 rejecting --key-fd on agy, got %d %q", code, errb.String())
	}

	// --profile loads wire, model, base_url, and key_env from config.yaml (both block and flow YAML).
	dataHome := t.TempDir()
	cfg := "agent_profiles:\n" +
		"  ag:\n" +
		"    wire: agy\n" +
		"    model: gemini-2.5-flash\n" +
		"  oai: {wire: openai, base_url: 'http://127.0.0.1:8080/v1', model: 'gemma-4-e4b-it', key_env: MY_OAI_KEY}\n"
	if err := os.WriteFile(filepath.Join(dataHome, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENDAISUGI_HOME", dataHome)
	t.Setenv("MY_OAI_KEY", "sk-prof-secret")

	var got ModelOptions
	cli := &CLI{Version: "t", NewModel: func(o ModelOptions) (Model, error) {
		got = o
		return &scriptModel{turns: []Message{{Role: "assistant", Text: "ok"}}}, nil
	}}
	out.Reset()
	errb.Reset()
	if code := cli.Run([]string{"--warden=false", "--profile", "ag", "hi"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("profile ag: %d %q", code, errb.String())
	}
	if got.Wire != "agy" || got.Model != "gemini-2.5-flash" || got.BaseURL != "" {
		t.Fatalf("profile ag opts: %+v", got)
	}

	out.Reset()
	errb.Reset()
	if code := cli.Run([]string{"--warden=false", "--profile", "oai", "hi"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("profile oai: %d %q", code, errb.String())
	}
	if got.Wire != "openai" || got.Model != "gemma-4-e4b-it" || got.BaseURL != "http://127.0.0.1:8080/v1" || !got.KeySet || got.Key != "sk-prof-secret" {
		t.Fatalf("profile oai opts: %+v", got)
	}
}

func TestAgyModelUsesStableNeutralDirAcrossSessions(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	fakeDir := t.TempDir()
	cwdLog := filepath.Join(fakeDir, "cwds.txt")
	bin := writeFakeAgy(t, fakeDir, `
with open(`+strconv.Quote(cwdLog)+`, "a") as f:
    f.write(os.getcwd() + "\n")
for raw in sys.stdin:
    if not raw.strip():
        continue
    res = {"conversation_id": "c", "status": "SUCCESS", "response": "ok"}
    sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
    sys.stdout.flush()
`)

	for i := 0; i < 2; i++ {
		m := NewAgyModel()
		m.Binary = bin
		msg, err := m.Next([]Message{{Role: "user", Text: "ping"}})
		_ = m.Close()
		if err != nil {
			t.Fatalf("session %d failed: %v", i, err)
		}
		if msg.Text != "ok" {
			t.Fatalf("session %d text = %q, want ok", i, msg.Text)
		}
	}

	b, err := os.ReadFile(cwdLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 recorded cwds, got %v", lines)
	}
	want := stableNeutralDir()
	if lines[0] != want || lines[1] != want {
		t.Fatalf("agy cwds drifted across sessions: %v (want %q)", lines, want)
	}
	if HasVolatilePrefix(lines[0]) {
		t.Fatalf("agy cwd %q matched volatile prefix pattern", lines[0])
	}
}

// agy 1.1 ignores a rule it cannot parse, without a word. A bare "*" is
// such a rule: on 1 Dec agy read a canary file under {"deny":["*"]} and
// gave its text back. Every action is denied in the documented
// action(*) form, and the settings name no key agy refuses
// ("disableAllHooks" made agy exit 1: unknown setting).
func TestAgyLockedSettingsDenyEveryActionInTheDocumentedForm(t *testing.T) {
	var set map[string]map[string][]string
	if err := json.Unmarshal([]byte(agyLockedSettings), &set); err != nil {
		t.Fatalf("settings are not one object of permissions: %v", err)
	}
	if len(set) != 1 || set["permissions"] == nil {
		t.Fatalf("settings carry a key other than permissions: %s", agyLockedSettings)
	}
	deny := map[string]bool{}
	for _, r := range set["permissions"]["deny"] {
		deny[r] = true
	}
	for _, action := range []string{"read_file", "write_file", "read_url", "execute_url", "command", "mcp"} {
		if !deny[action+"(*)"] {
			t.Errorf("%s(*) is not denied: %s", action, agyLockedSettings)
		}
	}
	if deny["*"] {
		t.Errorf("a bare * is a rule agy ignores: %s", agyLockedSettings)
	}
}

// Before agy hears the opening request, sprig lists it in the agy brain's
// skip file, so Pando's agy source never logs sprig's own calls (each
// opening carries the whole Pando view).
func TestAgyModelMarksItsOpeningRequestForPandoBeforeAgyStarts(t *testing.T) {
	fakeDir := t.TempDir()
	brain := t.TempDir()
	t.Setenv(pando.AgyBrainEnv, brain)
	mark := filepath.Join(brain, pando.AgyMarkFile)
	writeFakeAgy(t, fakeDir, `
d = `+strconv.Quote(fakeDir)+`
mark = `+strconv.Quote(mark)+`
for raw in sys.stdin:
    if not raw.strip():
        continue
    content = json.loads(raw)["message"]["content"]
    with open(os.path.join(d, "in.txt"), "w") as f:
        f.write(content)
    with open(os.path.join(d, "marked.txt"), "w") as f:
        f.write(open(mark).read() if os.path.exists(mark) else "")
    res = {"status": "SUCCESS", "response": "done", "usage": {"input_tokens": 1, "output_tokens": 1}}
    sys.stdout.write(json.dumps({"event": "result", "result": res}) + "\n")
    sys.stdout.flush()
`)
	m := NewAgyModel()
	m.Binary = filepath.Join(fakeDir, "agy")
	defer m.Close()
	if _, err := m.Next([]Message{{Role: "user", Text: "hello"}}); err != nil {
		t.Fatal(err)
	}
	in, err := os.ReadFile(filepath.Join(fakeDir, "in.txt"))
	if err != nil {
		t.Fatal(err)
	}
	marked, _ := os.ReadFile(filepath.Join(fakeDir, "marked.txt"))
	if !strings.Contains(string(marked), pando.AgyRequestKey(string(in))) {
		t.Fatalf("the opening request was not listed before agy read it; skip file: %q", marked)
	}
	if strings.Contains(string(marked), "hello") {
		t.Fatal("the skip file holds the request's words")
	}
}
