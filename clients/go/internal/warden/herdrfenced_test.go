package warden

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeHerdrBin is a herdr on PATH that logs its argv: a fenced hook must
// never run it.
func fakeHerdrBin(t *testing.T, dir string) (bin, log string) {
	t.Helper()
	bin = filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o700)
	log = filepath.Join(dir, "herdr.log")
	fake := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(bin, "herdr"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

// fakeResident listens on <data>/warden/warden.sock, 0600, and hands back
// each request line it reads, replying exit 0.
func fakeResident(t *testing.T, data string) <-chan string {
	t.Helper()
	root := filepath.Join(data, "warden")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(root, "warden.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(sock, 0o600)
	// The hook asks only the recorded resident warden: this process.
	if err := WriteResidentRecord(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	lines := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			lines <- line
			c.Write([]byte(`{"v": 1, "stdout": "", "stderr": "", "exit_code": 0}` + "\n"))
			c.Close()
		}
	}()
	return lines
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

const notifyPayload = `{"session_id": "s", "hook_event_name": "Notification", ` +
	`"notification_type": "permission_prompt", "message": "Claude needs your permission to use Bash"}`

func TestAFencedHookSendsItsHerdrReportThroughTheResidentWarden(t *testing.T) {
	dir := shortDir(t)
	bin, log := fakeHerdrBin(t, dir)
	data := filepath.Join(dir, "data")
	lines := fakeResident(t, data)
	env := map[string]string{"HOME": dir, "OPENDAISUGI_HOME": data, "PATH": bin + ":/usr/bin:/bin",
		"HERDR_PANE_ID": "w1:p1", FencedEnv: "1"}
	for _, c := range []struct{ event, payload, state string }{
		{"notification", notifyPayload, "blocked"},
		{"stop", `{"session_id": "s", "hook_event_name": "Stop"}`, "idle"},
	} {
		HookRecord([]byte(c.payload), filepath.Join(data, "captures"), "claude", c.event, env)
		want := `{"v": 1, "herdr_report": {"pane": "w1:p1", "agent": "claude-code", "state": "` + c.state + `"}}` + "\n"
		select {
		case got := <-lines:
			if got != want {
				t.Errorf("%s: got %q want %q", c.event, got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no request reached the resident warden", c.event)
		}
	}
	if b, err := os.ReadFile(log); err == nil {
		t.Errorf("the fenced hook ran herdr itself: %q", b)
	}
}

func TestAnUnfencedHookStillRunsHerdrItself(t *testing.T) {
	dir := shortDir(t)
	bin, log := fakeHerdrBin(t, dir)
	data := filepath.Join(dir, "data")
	lines := fakeResident(t, data)
	env := map[string]string{"HOME": dir, "OPENDAISUGI_HOME": data, "PATH": bin + ":/usr/bin:/bin",
		"HERDR_PANE_ID": "w1:p1"}
	HookRecord([]byte(notifyPayload), filepath.Join(data, "captures"), "claude", "notification", env)
	b, _ := os.ReadFile(log)
	if strings.TrimSpace(string(b)) != "pane report-agent w1:p1 --source daisugi --agent claude-code --state blocked" {
		t.Errorf("herdr got %q", b)
	}
	select {
	case got := <-lines:
		t.Errorf("an unfenced hook asked the resident warden: %q", got)
	default:
	}
}
