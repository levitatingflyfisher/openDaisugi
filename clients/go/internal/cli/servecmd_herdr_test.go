package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daisugi-verify/internal/fenceruns"
)

// startHerdrServer is startServer with a fake herdr on the server's PATH
// that logs its argv to <dir>/herdr.log.
func startHerdrServer(t *testing.T) (sock, log string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "gh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	bin := filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o700)
	log = filepath.Join(dir, "herdr.log")
	fake := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(bin, "herdr"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	sock = filepath.Join(dir, "warden", "warden.sock")
	var errb bytes.Buffer
	go Main(&Env{Args: []string{"warden", "serve", "--root", filepath.Join(dir, "warden")},
		Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: &errb,
		Environ: []string{"HOME=" + dir, "PATH=" + bin + ":/usr/bin:/bin", "HERDR_PANE_ID=w9:p9"}})
	for i := 0; i < 500; i++ {
		if st, err := os.Lstat(sock); err == nil && st.Mode()&os.ModeSocket != 0 && st.Mode().Perm() == 0o600 {
			return sock, log
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no socket; stderr %q", errb.String())
	return "", ""
}

func herdrLines(log string) []string {
	b, err := os.ReadFile(log)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func herdrReq(pane, agent, state string) string {
	return `{"v": 1, "herdr_report": {"pane": "` + pane + `", "agent": "` + agent + `", "state": "` + state + `"}}` + "\n"
}

const herdrOK = `{"v": 1, "stdout": "", "stderr": "", "exit_code": 0}` + "\n"

func TestWardenServeSendsAHerdrReportToTheCallersBoundPane(t *testing.T) {
	sock, log := startHerdrServer(t)
	root := filepath.Dir(sock)
	// This test process is the caller: its fence run started in w1:p1.
	if err := fenceruns.Register(root, os.Getpid(), filepath.Dir(root), "w1:p1"); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, s := range []string{"working", "blocked", "idle"} {
		if got := ask(t, sock, herdrReq("w1:p1", "claude-code", s), false); got != herdrOK {
			t.Fatalf("%s: %q", s, got)
		}
		want = append(want, "pane report-agent w1:p1 --source daisugi --agent claude-code --state "+s)
	}
	if got := herdrLines(log); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("herdr got %q", got)
	}
}

func TestWardenServeRefusesAHerdrReportForAnotherPane(t *testing.T) {
	sock, log := startHerdrServer(t)
	unbound := "daisugi herdr report: the resident warden sends a herdr report only to the herdr pane " +
		"the caller's fence run started in, so it refuses this one"
	// No fence run above the caller.
	if got := ask(t, sock, herdrReq("w1:p1", "claude-code", "idle"), false); !strings.Contains(got, unbound) ||
		!strings.Contains(got, `"exit_code": 1`) {
		t.Errorf("unbound: %q", got)
	}
	root := filepath.Dir(sock)
	if err := fenceruns.Register(root, os.Getpid(), filepath.Dir(root), "w1:p1"); err != nil {
		t.Fatal(err)
	}
	// The server's own HERDR_PANE_ID is no one's pane either.
	for _, pane := range []string{"w1:p2", "w9:p9"} {
		if got := ask(t, sock, herdrReq(pane, "claude-code", "idle"), false); !strings.Contains(got, unbound) {
			t.Errorf("%s: %q", pane, got)
		}
	}
	if got := herdrLines(log); got != nil {
		t.Errorf("herdr ran: %q", got)
	}
}

func TestWardenServeRefusesAnyOtherHerdrReportShape(t *testing.T) {
	sock, log := startHerdrServer(t)
	root := filepath.Dir(sock)
	if err := fenceruns.Register(root, os.Getpid(), filepath.Dir(root), "w1:p1"); err != nil {
		t.Fatal(err)
	}
	inner := `"pane": "w1:p1", "agent": "claude-code", "state": "idle"`
	for _, line := range []string{
		`{"v": 1, "herdr_report": {"pane": "w1:p1", "agent": "claude-code"}}`,
		`{"v": 1, "herdr_report": {` + inner + `, "source": "other"}}`,
		`{"v": 1, "herdr_report": {` + inner + `}, "argv": ["--mode", "enforce"]}`,
		`{"v": 1, "herdr_report": {` + inner + `}, "herdr_pane": "w1:p1"}`,
		`{"v": 2, "herdr_report": {` + inner + `}}`,
		`{"v": 1.0, "herdr_report": {` + inner + `}}`,
		`{"v": true, "herdr_report": {` + inner + `}}`,
		`{"herdr_report": {` + inner + `}}`,
		`{"v": 1, "herdr_report": "w1:p1"}`,
		strings.TrimSpace(herdrReq("w1:p1", "claude-code", "done")),
		strings.TrimSpace(herdrReq("w1:p1", "claude-code", "unknown")),
		strings.TrimSpace(herdrReq("w1:p1", "claude-code --state idle", "idle")),
		strings.TrimSpace(herdrReq("w1:p1", "sh", "idle")),
		strings.TrimSpace(herdrReq("-w1:p1", "claude-code", "idle")),
		strings.TrimSpace(herdrReq("w1:p1 x", "claude-code", "idle")),
		`{"v": 1, "herdr_report": {"pane": 1, "agent": "claude-code", "state": "idle"}}`,
	} {
		got := ask(t, sock, line+"\n", false)
		if !strings.Contains(got, `"stderr": "daisugi herdr report: the resident warden takes a herdr report only`) ||
			!strings.Contains(got, `"exit_code": 1`) {
			t.Errorf("%s: %q", line, got)
		}
	}
	if got := herdrLines(log); got != nil {
		t.Errorf("herdr ran: %q", got)
	}
}

// checkReq is a warden check of a Read, with the herdr pane the request
// claims ("" claims none).
func checkReq(claim string) string {
	pl := `{"session_id": "s1", "tool_name": "Read", "tool_input": {"file_path": "README.md"}}`
	line := `{"v": 1, "argv": ["--mode", "enforce", "--format", "claude"], "stdin_b64": "` + b64(pl) + `"`
	if claim != "" {
		line += `, "herdr_pane": "` + claim + `"`
	}
	return line + "}\n"
}

func hookReportReq(claim string) string {
	ev := `{"v": 1, "ts": 1.0, "session_id": "s", "harness": "claude-code", "state": "blocked", "source": "headless"}`
	line := `{"v": 1, "argv": ["hook", "report"], "stdin_b64": "` + b64(ev) + `"`
	if claim != "" {
		line += `, "herdr_pane": "` + claim + `"`
	}
	return line + "}\n"
}

// waitHerdr waits for n lines, then a little longer: a report to a second
// pane would land by then.
func waitHerdr(log string, n int) []string {
	for i := 0; i < 300 && len(herdrLines(log)) < n; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	return herdrLines(log)
}

func TestWardenServeSendsAFencedCallersFactsOnlyToItsBoundPane(t *testing.T) {
	for _, claim := range []string{"w1:p2", "w1:p1", ""} {
		sock, log := startHerdrServer(t)
		root := filepath.Dir(sock)
		if err := fenceruns.Register(root, os.Getpid(), filepath.Dir(root), "w1:p1"); err != nil {
			t.Fatal(err)
		}
		if got := ask(t, sock, checkReq(claim), false); !strings.Contains(got, `"exit_code": 0`) &&
			!strings.Contains(got, `"exit_code": 2`) {
			t.Fatalf("claim %q: %q", claim, got)
		}
		got := waitHerdr(log, 1)
		if len(got) == 0 {
			t.Errorf("claim %q: no fact reached the bound pane", claim)
		}
		for _, l := range got {
			if !strings.HasPrefix(l, "pane report-agent w1:p1 ") {
				t.Errorf("claim %q: %q", claim, got)
			}
		}
	}
}

func TestWardenServeSendsNoFactsForAFenceRunWithNoPane(t *testing.T) {
	sock, log := startHerdrServer(t)
	root := filepath.Dir(sock)
	if err := fenceruns.Register(root, os.Getpid(), filepath.Dir(root), ""); err != nil {
		t.Fatal(err)
	}
	ask(t, sock, checkReq("w1:p2"), false)
	if got := waitHerdr(log, 1); got != nil {
		t.Errorf("herdr ran: %q", got)
	}
}

func TestWardenServeSendsAFencedHookReportOnlyToItsBoundPane(t *testing.T) {
	for _, claim := range []string{"w1:p2", ""} {
		sock, log := startHerdrServer(t)
		root := filepath.Dir(sock)
		if err := fenceruns.Register(root, os.Getpid(), filepath.Dir(root), "w1:p1"); err != nil {
			t.Fatal(err)
		}
		if got := ask(t, sock, hookReportReq(claim), false); got != herdrOK {
			t.Fatalf("claim %q: %q", claim, got)
		}
		want := "pane report-agent w1:p1 --source daisugi --agent claude-code --state blocked"
		if got := waitHerdr(log, 1); strings.Join(got, "|") != want {
			t.Errorf("claim %q: %q", claim, got)
		}
	}
}

func TestWardenServeSendsAnUnfencedCallersFactsToItsClaim(t *testing.T) {
	sock, log := startHerdrServer(t)
	ask(t, sock, checkReq("w1:p2"), false)
	got := waitHerdr(log, 1)
	if len(got) == 0 {
		t.Fatal("no fact reached the claimed pane")
	}
	for _, l := range got {
		if !strings.HasPrefix(l, "pane report-agent w1:p2 ") {
			t.Errorf("%q", got)
		}
	}
}
