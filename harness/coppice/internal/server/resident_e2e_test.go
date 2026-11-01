package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/toolchain"
)

// The resident MCP service end to end, on the real box: a coppice server
// fences a pane with the real `daisugi fence` (which writes the pane's plan
// file), gives it its socket, and forwards a connection to a real
// `daisugi mcp serve --resident`. Through the pane's socket an MCP session
// lists the tools and runs a written plan: each step runs in a child under
// the pane's own fence, the trace carries the fenced origin with the pane's
// id, and a step that reads ~/.ssh is denied by the kernel.

// residentBin builds this tree's daisugi once per test run (or takes
// RESIDENT_E2E_BIN).
func residentBin(t *testing.T) string {
	t.Helper()
	if b := os.Getenv("RESIDENT_E2E_BIN"); b != "" {
		return b
	}
	dir, err := os.MkdirTemp("", "rbin")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	bin := filepath.Join(dir, "daisugi")
	src, err := filepath.Abs("../../../../clients/go")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-tags", "netgo", "-o", bin, "./cmd/daisugi")
	cmd.Dir = src
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot build daisugi here, so the end-to-end test is skipped: %v\n%s", err, out)
	}
	return bin
}

// stopServersUnder ends, by exact pid, each `warden serve` whose arguments
// name a path under base: the real fence starts the resident warden
// outside the pane, and nothing else would end it.
func stopServersUnder(base string) {
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		raw, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		serve, under := false, false
		for i, a := range args {
			if a == "serve" && i > 0 && args[i-1] == "warden" {
				serve = true
			}
			if strings.HasPrefix(a, base+"/") || strings.HasPrefix(a, "--root="+base+"/") {
				under = true
			}
		}
		if serve && under {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

func waitForE2E(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited 20s for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEndToEndAFencedPanesRunPlanRunsUnderItsFence(t *testing.T) {
	toolchain.RequireOrSkip(t)
	if landlockABI() < fenceMinABI {
		t.Skip("this kernel cannot run the fence, so the end-to-end test is skipped")
	}
	bin := residentBin(t)
	t.Setenv("COPPICE_DAISUGI_BIN", bin)
	saveFakeHarness(t)
	home := os.Getenv("HOME") // the test's scratch home (testhome)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "key"), []byte("SECRET-E2E"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := os.MkdirTemp("", "rws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(ws) })
	if ws, err = filepath.EvalSymlinks(ws); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "ok"), []byte("OK-FROM-WS"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newTestServer(t)
	// The test temp dir holds the data dir and the warden root beside it.
	t.Cleanup(func() { stopServersUnder(filepath.Dir(s.cfg.DataDir)) })
	rt := shortRuntime(t, s)
	armWarden(t, s)

	// The resident service, on the socket coppice forwards to.
	data := filepath.Join(t.TempDir(), "data")
	sock := filepath.Join(rt, "opendaisugi", "mcp.sock")
	svc := exec.Command(bin, "mcp", "serve", "--resident", "--socket", sock)
	svc.Env = []string{"HOME=" + home, "OPENDAISUGI_HOME=" + data, "PATH=/usr/bin:/bin", "DAISUGI_APPROVE=always"}
	var svcLog strings.Builder
	svc.Stderr = &svcLog
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Process.Kill(); _ = svc.Wait() })
	waitForE2E(t, "the resident socket", func() bool { _, err := os.Stat(sock); return err == nil })

	// A pane fenced by the real fence, in the workspace.
	got := roundTrip(t, s, `{"id":"1","cmd":"pane.create","harness":"fakeh","cwd":"`+ws+`"}`)
	if !got[0].OK {
		t.Fatalf("pane.create: %s", got[0].Error)
	}
	id, _ := result(t, got[0])["pane"].(string)
	t.Cleanup(func() { closePane(t, s, id) })
	dir := filepath.Join(serverPanes(s, rt), paneHash(id))
	waitForE2E(t, "the pane's plan file", func() bool { _, err := os.Stat(filepath.Join(dir, "plan.json")); return err == nil })

	c, err := net.Dial("unix", filepath.Join(dir, "agent.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	call := func(n int, name string, args string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n",
			n, name, args)
	}
	env := `{"generated_by":"e2e","task":"t","permissions":{"shell":true,"shell_allowlist":["cat","printenv"],` +
		`"file_read":["/**"]}}`
	good := `{"plan":{"source":"e2e","task":"t","steps":[{"id":"a","type":"shell","command":"cat ` + filepath.Join(ws, "ok") + `"},` +
		`{"id":"b","type":"shell","command":"printenv DAISUGI_FENCED","depends_on":["a"]}]},"envelope":` + env +
		`,"dry_run":false}`
	secret := `{"plan":{"source":"e2e","task":"t","steps":[{"id":"a","type":"shell","command":"cat ` +
		filepath.Join(home, ".ssh", "key") + `"}]},"envelope":` + env + `,"dry_run":false}`
	send := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
		`"capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n" +
		call(3, "run_plan", good) + call(4, "run_plan", secret)
	if _, err := io.WriteString(c, send); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(60 * time.Second))
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	var lines []string
	for len(lines) < 4 && sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if len(lines) != 4 {
		t.Fatalf("%d answers: %q\nservice: %s", len(lines), lines, svcLog.String())
	}
	if !strings.Contains(lines[1], `"name":"run_plan"`) {
		t.Fatalf("tools/list: %s", lines[1])
	}
	status := func(line string) string {
		var r struct {
			Result struct {
				StructuredContent struct {
					Status string `json:"status"`
				} `json:"structuredContent"`
			} `json:"result"`
		}
		_ = json.Unmarshal([]byte(line), &r)
		return r.Result.StructuredContent.Status
	}
	if status(lines[2]) != "succeeded" {
		t.Fatalf("the workspace run: %s\nservice: %s", lines[2], svcLog.String())
	}
	if status(lines[3]) != "failed" {
		t.Fatalf("the ~/.ssh run: %s", lines[3])
	}

	// The service wrote both traces, each with the fenced origin of this pane.
	traces, _ := filepath.Glob(filepath.Join(data, "journal", "traces", "*.yaml"))
	if len(traces) != 2 {
		t.Fatalf("%d traces", len(traces))
	}
	var bodies []string
	for _, p := range traces {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, string(b))
		if !strings.Contains(string(b), "origin:\n  fenced: true\n  pane: "+id+"\n") {
			t.Fatalf("a trace without this pane's fenced origin:\n%s", b)
		}
		if strings.Contains(string(b), "SECRET-E2E") {
			t.Fatal("a trace holds the secret")
		}
	}
	all := strings.Join(bodies, "\n")
	// The step read the workspace, and ran in a fenced child.
	if !strings.Contains(all, "OK-FROM-WS") || !strings.Contains(all, "landlock") {
		t.Fatalf("the steps did not run in the fenced child:\n%s", all)
	}
}
