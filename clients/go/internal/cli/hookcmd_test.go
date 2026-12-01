package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/pando"
)

func TestHookRecordWritesTheCaptureAndTheContract(t *testing.T) {
	home := t.TempDir()
	code, out, errText := run(t, home, `{"session_id": "s1", "tool_name": "Bash", "tool_input": {"command": "ls"}}`,
		"hook", "record")
	if code != 0 || out != "{\"continue\": true}\n" || errText != "" {
		t.Fatalf("exit %d, %q, %q", code, out, errText)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".opendaisugi/captures/s1.jsonl"))
	if err != nil || !strings.Contains(string(raw), `"command": "ls"`) {
		t.Fatalf("capture: %q, %v", raw, err)
	}
}

func TestHookRecordNeverFailsOnItsInput(t *testing.T) {
	for _, in := range []string{"", "{", "[1]", `{"tool_name": 5}`, "\xff\xfe", strings.Repeat("[", 5000)} {
		for _, ev := range []string{"pre_tool_use", "stop", "notification", "subagent_start", "subagent_stop"} {
			code, out, _ := run(t, t.TempDir(), in, "hook", "record", "--event", ev, "--format", "hermes")
			if code != 0 || out != "{}\n" {
				t.Fatalf("%q %s: exit %d, %q", in, ev, code, out)
			}
		}
	}
}

// The nightly timer tends. Recording a call with consent
// given starts nothing and leaves no trigger stamp.
func TestHookRecordStartsNoTend(t *testing.T) {
	home := t.TempDir()
	dd := filepath.Join(home, ".opendaisugi")
	if err := os.MkdirAll(dd, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dd, "config.yaml"), []byte("auto_tend: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := `{"session_id": "s1", "tool_name": "Bash", "tool_input": {"command": "ls"}}`
	run(t, home, in, "hook", "record")
	if _, err := os.Stat(filepath.Join(dd, ".hook-record-tend-trigger")); !os.IsNotExist(err) {
		t.Fatalf("a trigger stamp: %v", err)
	}
}

func TestHookStopReportsToCoppice(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	lines := make(chan string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			lines <- line
			_, _ = c.Write([]byte("{\"ok\": true}\n"))
			c.Close()
		}
	}()
	var out, errb strings.Builder
	code := Main(&Env{
		Args:    []string{"hook", "record", "--event", "stop"},
		Stdin:   strings.NewReader(`{"session_id": "s9"}`),
		Stdout:  &out,
		Stderr:  &errb,
		Environ: []string{"HOME=" + dir, "PATH=/nonexistent", "COPPICE_SOCK=" + sock, "COPPICE_PANE=w1:p2"},
	})
	if code != 0 {
		t.Fatalf("exit %d %q", code, errb.String())
	}
	got := <-lines
	for _, want := range []string{`"cmd": "pane.report_state"`, `"pane": "w1:p2"`, `"state": "idle"`, `"source": "headless"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("report %q lacks %s", got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".opendaisugi/sessions/s9.jsonl")); err != nil {
		t.Fatal(err)
	}
}

func writeCap(t *testing.T, root, sid string, n int) {
	t.Helper()
	writeCapTranscript(t, root, sid, n, "")
}

// writeCapTranscript is writeCap whose records name a Claude transcript.
func writeCapTranscript(t *testing.T, root, sid string, n int, transcript string) {
	t.Helper()
	tp := ""
	if transcript != "" {
		tp = fmt.Sprintf(`, "transcript_path": %q`, transcript)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(`{"captured_at": ` + string(rune('1'+i)) + `.0, "session_id": "` + sid +
			`", "tool_name": "Bash", "step_type": "shell", "command": "ls"` + tp + "}\n")
	}
	if err := os.WriteFile(filepath.Join(root, sid+".jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAutoTendReadsTheWardenRootAndSkipsTheDuplicate(t *testing.T) {
	home := t.TempDir()
	data := filepath.Join(home, ".opendaisugi")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "config.yaml"), []byte("auto_tend: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeCap(t, filepath.Join(data, "captures"), "claude-s", 2)
	writeCap(t, filepath.Join(data, "warden", "captures"), "claude-s", 2)
	writeCap(t, filepath.Join(data, "warden", "captures"), "pi-s", 1)
	code, out, errText := run(t, home, "", "hook", "auto-tend", "--force", "--skip-distill")
	if code != 0 {
		t.Fatalf("exit %d, %q, %q", code, out, errText)
	}
	if strings.Count(out, "converted claude-s") != 1 || !strings.Contains(out, "converted pi-s") ||
		!strings.Contains(out, "converted 2 sessions") {
		t.Fatalf("out = %q", out)
	}
}

// The session's context is recorded once beside its capture (context
// params, step 2): workspace, lead (the pane label), home from the
// password database, never $HOME.
func TestHookRecordWritesTheSessionContextOnce(t *testing.T) {
	home := t.TempDir()
	t.Cleanup(pando.SwapWardenHome(func() string { return "/home/u" }))
	rec := func(cwd string) {
		var out, errb bytes.Buffer
		code := Main(&Env{Args: []string{"hook", "record"}, Stdout: &out, Stderr: &errb,
			Stdin:   strings.NewReader(`{"session_id": "s1", "tool_name": "Bash", "tool_input": {"command": "ls"}, "cwd": "` + cwd + `"}`),
			Environ: []string{"HOME=" + home, "PATH=/nonexistent", "COPPICE_PANE_LABEL=planner"}})
		if code != 0 {
			t.Fatalf("exit %d %q", code, errb.String())
		}
	}
	rec("/srv/a")
	rec("/srv/b")
	side := filepath.Join(home, ".opendaisugi/captures/s1.context.json")
	raw, err := os.ReadFile(side)
	if err != nil || string(raw) != `{"home": "/home/u", "lead": "planner", "workspace": "/srv/a"}`+"\n" {
		t.Fatalf("%q %v", raw, err)
	}
	if st, _ := os.Stat(side); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}
