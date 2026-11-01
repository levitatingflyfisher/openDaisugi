package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"daisugi-verify/internal/fence"
	"daisugi-verify/internal/tracejournal"
)

// The resident MCP service (the interface of 15 Nov): one MCP session per
// connection on a 0600 socket in a 0700 folder; the first line is coppice's
// header naming the pane and its plan file; a header caller's run_plan runs
// each step in a child under `daisugi fence --plan-from`, at most one run
// per pane, and its trace carries the fenced origin.

// shortDir is a temp folder short enough for a unix socket path.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "rs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestResidentSocketPathDefault(t *testing.T) {
	p, err := residentSocketPath(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"})
	if err != nil || p != "/run/user/1000/opendaisugi/mcp.sock" {
		t.Fatalf("%q %v", p, err)
	}
	for _, env := range []map[string]string{{}, {"XDG_RUNTIME_DIR": "run/user/1000"}} {
		if _, err := residentSocketPath(env); err == nil {
			t.Fatalf("%v: no error", env)
		}
	}
}

// residentFloor is a resident service on a temp socket, with a pane's plan
// file and workspace.
type residentFloor struct {
	home, sock, plan, ws string
	rs                   *residentService
	l                    net.Listener
	done                 chan struct{}
}

func writePaneFile(t *testing.T, dir, ws string, mode os.FileMode) string {
	t.Helper()
	pf := fence.PlanFile{V: 1, Input: fence.Input{Workspace: ws, Home: "/home/user"},
		Plan: fence.Output{Rules: []fence.Rule{{Path: ws, Mode: "rw"}, {Path: "/usr", Mode: "ro"}}},
		Argv: []string{"claude"}, Environ: []string{"HOME=/home/user"}, Workspace: ws}
	b, _ := json.Marshal(pf)
	p := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func newResidentFloor(t *testing.T) *residentFloor {
	t.Helper()
	base := shortDir(t)
	f := &residentFloor{home: filepath.Join(base, "h"), sock: filepath.Join(base, "run", "opendaisugi", "mcp.sock"),
		ws: filepath.Join(base, "ws"), done: make(chan struct{})}
	for _, d := range []string{f.home, f.ws, filepath.Join(base, "pane")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.plan = writePaneFile(t, filepath.Join(base, "pane"), f.ws, 0o600)
	e := &Env{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
		Environ: []string{"HOME=" + f.home, "PATH=/nonexistent"}}
	e.env = map[string]string{"HOME": f.home, "PATH": "/nonexistent"}
	rs, err := newResidentService(e, filepath.Join(f.home, "data"), "test-model")
	if err != nil {
		t.Fatal(err)
	}
	f.rs = rs
	if f.l, err = listenResident(f.sock); err != nil {
		t.Fatal(err)
	}
	go func() { _ = rs.serve(f.l); close(f.done) }()
	t.Cleanup(func() { f.l.Close(); <-f.done; rs.close() })
	return f
}

func (f *residentFloor) header(pane string) string {
	b, _ := json.Marshal(map[string]any{"v": 1, "pane": pane, "plan": f.plan, "workspace": f.ws})
	return string(b) + "\n"
}

// session sends lines on one connection and returns every line the
// service writes until it closes the connection or wantLines arrive.
func (f *residentFloor) session(t *testing.T, send string, wantLines int) []string {
	t.Helper()
	c, err := net.Dial("unix", f.sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, send); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
	var out []string
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for len(out) < wantLines && sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

func TestResidentSocketIsPrivate(t *testing.T) {
	f := newResidentFloor(t)
	st, err := os.Lstat(f.sock)
	if err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Fatalf("socket %v %v", st.Mode(), err)
	}
	if st, _ := os.Stat(filepath.Dir(f.sock)); st.Mode().Perm() != 0o700 {
		t.Fatalf("folder %v", st.Mode())
	}
	// A second service on the same socket is refused while the first answers.
	if _, err := listenResident(f.sock); err == nil || !strings.Contains(err.Error(), "already answers") {
		t.Fatalf("second listen: %v", err)
	}
}

func TestResidentClosesAConnectionWithoutAGoodHeader(t *testing.T) {
	f := newResidentFloor(t)
	bad0644 := writePaneFile(t, t.TempDir(), f.ws, 0o644)
	for name, first := range map[string]string{
		"no header":        mcpInit,
		"not json":         "hello\n",
		"version 2":        `{"v":2,"pane":"p","plan":"` + f.plan + `","workspace":"` + f.ws + `"}` + "\n",
		"no pane":          `{"v":1,"pane":"","plan":"` + f.plan + `","workspace":"` + f.ws + `"}` + "\n",
		"missing plan":     `{"v":1,"pane":"p","plan":"/nonexistent/plan.json","workspace":"` + f.ws + `"}` + "\n",
		"plan 0644":        `{"v":1,"pane":"p","plan":"` + bad0644 + `","workspace":"` + f.ws + `"}` + "\n",
		"relative plan":    `{"v":1,"pane":"p","plan":"plan.json","workspace":"` + f.ws + `"}` + "\n",
		"an extra key":     `{"v":1,"pane":"p","plan":"` + f.plan + `","workspace":"` + f.ws + `","x":1}` + "\n",
		"relative workdir": `{"v":1,"pane":"p","plan":"` + f.plan + `","workspace":"ws"}` + "\n",
	} {
		if got := f.session(t, first+mcpInit, 1); len(got) != 0 {
			t.Errorf("%s: the service answered %q", name, got)
		}
	}
	if got := f.session(t, f.header("p")+mcpInit, 1); len(got) != 1 || !strings.Contains(got[0], `"serverInfo"`) {
		t.Fatalf("a good header: %q", got)
	}
}

// spyFenced replaces the fenced child with a spy that records each start
// and answers a step result. hold, when set, blocks each start until it
// is closed.
type spyFenced struct {
	mu    sync.Mutex
	calls []spyCall
	hold  chan struct{}
	start chan struct{}
}

type spyCall struct {
	argv  []string
	dir   string
	stdin map[string]any
}

func (s *spyFenced) install(t *testing.T) {
	t.Helper()
	old := fencedCommand
	t.Cleanup(func() { fencedCommand = old })
	fencedCommand = func(argv []string, dir string, stdin []byte, _ time.Duration, _ int) ([]byte, error) {
		var req map[string]any
		_ = json.Unmarshal(stdin, &req)
		s.mu.Lock()
		s.calls = append(s.calls, spyCall{argv, dir, req})
		s.mu.Unlock()
		if s.start != nil {
			s.start <- struct{}{}
		}
		if s.hold != nil {
			<-s.hold
		}
		return []byte(`{"rc":0,"stdout":"hi\n","duration_ms":1.5,"timed_out":false,"model":null,"tokens":null,` +
			`"cost_usd":null,"reversibility":null,"reversal":null}`), nil
	}
}

const echoRun = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run_plan","arguments":` +
	`{"plan":{"source":"s","task":"t","steps":[{"id":"a","type":"shell","command":"echo hi"}]},` +
	`"envelope":{"generated_by":"g","task":"t","permissions":{"shell":true,"shell_allowlist":["echo"]}},` +
	`"dry_run":true}}}` + "\n"

func TestAFencedPanesRunPlanRunsUnderItsFence(t *testing.T) {
	f := newResidentFloor(t)
	spy := &spyFenced{}
	spy.install(t)
	got := f.session(t, f.header("lead-1")+mcpInit+echoRun, 2)
	if len(got) != 2 || !strings.Contains(got[1], `"status":"succeeded"`) {
		t.Fatalf("%q", got)
	}
	if len(spy.calls) != 1 {
		t.Fatalf("%d starts", len(spy.calls))
	}
	c := spy.calls[0]
	self, _ := os.Executable()
	want := []string{self, "fence", "--plan-from", f.plan, "--", self, "mcp", "fenced-step"}
	if strings.Join(c.argv, " ") != strings.Join(want, " ") {
		t.Fatalf("argv %q", c.argv)
	}
	if c.dir != f.ws || c.stdin["kind"] != "shell" || c.stdin["dry_run"] != true {
		t.Fatalf("dir %q stdin %v", c.dir, c.stdin)
	}
	if step, _ := c.stdin["step"].(map[string]any); step["command"] != "echo hi" {
		t.Fatalf("step %v", c.stdin["step"])
	}
	// The service wrote the trace, with the fenced origin.
	j, err := tracejournal.Open(filepath.Join(f.home, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	rows, err := j.ListRecent(5)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%v %v", rows, err)
	}
	rec, err := j.LoadTrace(rows[0].ID.(string))
	if err != nil {
		t.Fatal(err)
	}
	if !tracejournal.IsFencedOrigin(rec.Origin) || !strings.Contains(string(mustRead(t, j.TracePath(rec.ID.(string)))),
		"origin:\n  fenced: true\n  pane: lead-1\n") {
		t.Fatalf("origin %v", rec.Origin)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAPaneRunsOneRunPlanAtATime(t *testing.T) {
	f := newResidentFloor(t)
	spy := &spyFenced{hold: make(chan struct{}), start: make(chan struct{}, 4)}
	spy.install(t)
	first := make(chan []string, 1)
	go func() { first <- f.session(t, f.header("lead-1")+mcpInit+echoRun, 2) }()
	<-spy.start // the first run's step is running, in its fenced child
	second := f.session(t, f.header("lead-1")+mcpInit+echoRun, 2)
	if len(second) != 2 || !strings.Contains(second[1], `"isError":true`) || !strings.Contains(second[1], oneRunReason) {
		t.Fatalf("second run: %q", second)
	}
	// Another pane is not held up by this one: its step starts too.
	other := make(chan []string, 1)
	go func() { other <- f.session(t, f.header("lead-2")+mcpInit+echoRun, 2) }()
	<-spy.start
	close(spy.hold)
	for _, ch := range []chan []string{first, other} {
		if got := <-ch; len(got) != 2 || !strings.Contains(got[1], `"status":"succeeded"`) {
			t.Fatalf("%q", got)
		}
	}
	// The pane's run has ended: it may run again.
	spy.hold = nil
	spy.start = nil
	if got := f.session(t, f.header("lead-1")+mcpInit+echoRun, 2); !strings.Contains(got[1], `succeeded`) {
		t.Fatalf("%q", got)
	}
}

func TestAFencedPaneIsNotServedSpawnOrAPathOutsideItsFence(t *testing.T) {
	f := newResidentFloor(t)
	spawnCall := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"spawn","arguments":` +
		`{"path":"/etc/hostname","question":"q"}}}` + "\n"
	got := f.session(t, f.header("p")+mcpInit+spawnCall, 2)
	if len(got) != 2 || !strings.Contains(got[1], `"isError":true`) || !strings.Contains(got[1], spawnRefusal) {
		t.Fatalf("spawn: %q", got)
	}
	step := func(path string) string {
		return `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"verify_completed_step","arguments":` +
			`{"step":{"id":"a","type":"shell","command":"ls"},"envelope":{"generated_by":"g","task":"t",` +
			`"permissions":{"shell":true},"postconditions":[{"type":"file_exists","path":"` + path + `","enforce":true}]}}}}` + "\n"
	}
	got = f.session(t, f.header("p")+mcpInit+step("/etc/hostname"), 2)
	if len(got) != 2 || !strings.Contains(got[1], `"isError":true`) || !strings.Contains(got[1], "does not let it read") {
		t.Fatalf("outside: %q", got)
	}
	got = f.session(t, f.header("p")+mcpInit+step(f.ws+"/x"), 2)
	if len(got) != 2 || strings.Contains(got[1], `"isError":true`) {
		t.Fatalf("inside: %q", got)
	}
}

// The internal verb the fenced child runs: one step, its result as JSON.
func TestFencedStepRunsOneStep(t *testing.T) {
	req := `{"v":1,"kind":"shell","dry_run":false,"step":{"id":"a","type":"shell","command":"echo hi"},` +
		`"envelope":{"generated_by":"g","task":"t","permissions":{"shell":true,"shell_allowlist":["echo"]}},` +
		`"timeout_s":30,"max_output_bytes":1000}`
	var out, errb bytes.Buffer
	code := Main(&Env{Args: []string{"mcp", "fenced-step"}, Stdin: strings.NewReader(req), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin", "DAISUGI_FENCED=landlock"}})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	var r map[string]any
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r["rc"] != float64(0) || r["stdout"] != "hi\n" {
		t.Fatalf("%v %s", err, out.String())
	}
	// Outside the fence it runs nothing.
	out.Reset()
	errb.Reset()
	code = Main(&Env{Args: []string{"mcp", "fenced-step"}, Stdin: strings.NewReader(req), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}})
	if code == 0 || out.Len() != 0 {
		t.Fatalf("unfenced: exit %d %q", code, out.String())
	}
}

// The in-pane relay: with COPPICE_PANE_SOCKET set, `mcp serve` copies its
// stdio to the socket and back, and opens nothing in the data folder.
func TestTheInPaneRelayCopiesBothWaysAndOpensNoStore(t *testing.T) {
	base := shortDir(t)
	sock := filepath.Join(base, "agent.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			io.WriteString(c, "echo:"+sc.Text()+"\n")
		}
	}()
	home := filepath.Join(base, "home")
	data := filepath.Join(base, "data")
	var out, errb bytes.Buffer
	code := Main(&Env{Args: []string{"mcp", "serve"}, Stdin: strings.NewReader("one\ntwo\n"), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + home, "OPENDAISUGI_HOME=" + data, "PATH=/nonexistent", "COPPICE_PANE_SOCKET=" + sock}})
	if code != 0 || out.String() != "echo:one\necho:two\n" {
		t.Fatalf("exit %d %q %q", code, out.String(), errb.String())
	}
	for _, p := range []string{data, home} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("the relay made %s", p)
		}
	}
}

func TestTheInPaneRelayThatCannotConnectSaysSoAndFails(t *testing.T) {
	base := shortDir(t)
	data := filepath.Join(base, "data")
	var out, errb bytes.Buffer
	code := Main(&Env{Args: []string{"mcp", "serve"}, Stdin: strings.NewReader(mcpInit), Stdout: &out, Stderr: &errb,
		Environ: []string{"HOME=" + base, "OPENDAISUGI_HOME=" + data, "PATH=/nonexistent",
			"COPPICE_PANE_SOCKET=" + filepath.Join(base, "none.sock")}})
	if code == 0 || out.Len() != 0 || strings.Count(errb.String(), "\n") != 1 {
		t.Fatalf("exit %d %q %q", code, out.String(), errb.String())
	}
	if _, err := os.Stat(data); err == nil {
		t.Fatal("the relay made the data folder")
	}
}
