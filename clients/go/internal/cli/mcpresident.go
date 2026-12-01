package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"daisugi-verify/internal/ctxparams"
	"daisugi-verify/internal/envgen"
	"daisugi-verify/internal/fence"
	"daisugi-verify/internal/mcpwire"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/supervise"
	"daisugi-verify/internal/tracejournal"
	"daisugi-verify/pando"
)

// The resident MCP service (the interface of 15 Nov 2026, with five security
// conditions). A fenced pane cannot run `daisugi mcp serve` itself: the
// server opens the stores in the data folder, which is warden state the
// fence keeps shut. So `daisugi mcp serve --resident` runs outside every
// fence and listens on $XDG_RUNTIME_DIR/opendaisugi/mcp.sock (a 0600 socket
// in a 0700 folder). Only coppice reaches it: coppice gives each fenced pane
// a socket of its own and, on each connection, writes one header line that
// names the pane, its plan file and its workspace from coppice's own record
// (condition 1: the caller is known by socket; condition 2: the plan, cwd
// and env never come from the request). Then the usual MCP lines follow.
//
// For such a caller the tools are those of `daisugi mcp serve`, except:
//   - run_plan verifies as today, then runs each step in a child under
//     `daisugi fence --plan-from <plan file> -- daisugi mcp fenced-step`,
//     with the pane's workspace as its cwd; it never runs a step unfenced;
//     a pane runs one run_plan at a time (condition 4); the service writes
//     the trace, with origin {"fenced": true, "pane": <id>} (condition 3);
//   - spawn is not served: it reads a file as the service, outside the
//     pane's fence;
//   - verify_completed_step does not look at a path the pane's fence does
//     not let it read.
//
// Inside the pane, `daisugi mcp serve` sees COPPICE_PANE_SOCKET and only
// relays its stdio to that socket: it opens no store (condition 5).

// residentHeaderVersion is the version of coppice's header line.
const residentHeaderVersion = 1

// maxHeaderLine and headerWait bound the header: a connection that sends
// no header line in time, or a longer one, is closed.
const (
	maxHeaderLine = 64 << 10
	headerWait    = 5 * time.Second
	// maxMCPLine bounds one MCP line on a resident session: a longer one
	// ends the session.
	maxMCPLine = 64 << 20
)

// The fixed reasons a header caller is refused with.
const (
	oneRunReason = "a run_plan for this pane is already running; a pane runs one run_plan at a time"
	spawnRefusal = "spawn reads a file as the service, outside the pane's fence, so it is not served to a fenced pane"
)

// paneCaller is a connection's caller as coppice's header names it.
// bindContext is context_params.caller_context: what a lifted pathway
// binds from. A fenced pane (caller): its header's workspace when its plan
// file names the same, and the label in the plan file's environ. Else this
// process: its cwd and COPPICE_PANE_LABEL. Both: the password database's
// home and today.
func (e *Env) bindContext(caller *paneCaller) map[string]string {
	var pane *ctxparams.Pane
	if caller != nil {
		pane = &ctxparams.Pane{Workspace: caller.Workspace, PlanWorkspace: caller.Plan.Workspace,
			Environ: caller.Plan.Environ}
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	return ctxparams.CallerContext(pane, e.lookup, cwd, pando.WardenHome(), time.Now())
}

type paneCaller struct {
	Pane, PlanPath, Workspace string
	Plan                      fence.PlanFile
}

type paneHeader struct {
	V         int    `json:"v"`
	Pane      string `json:"pane"`
	Plan      string `json:"plan"`
	Workspace string `json:"workspace"`
}

// parsePaneHeader reads coppice's header line and the plan file it names.
// Anything else than a version 1 header with a plain pane id and absolute
// clean paths, whose plan file fence.ReadPlanFile takes, is an error: the
// connection is then closed.
func parsePaneHeader(line []byte) (*paneCaller, error) {
	var h paneHeader
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return nil, fmt.Errorf("the first line is not a header: %v", err)
	}
	if h.V != residentHeaderVersion {
		return nil, fmt.Errorf("a header of version %d; this service reads version %d", h.V, residentHeaderVersion)
	}
	if h.Pane == "" || len(h.Pane) > 256 || strings.IndexFunc(h.Pane, unicode.IsControl) >= 0 {
		return nil, errors.New("the header names no plain pane id")
	}
	for what, p := range map[string]string{"plan": h.Plan, "workspace": h.Workspace} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return nil, fmt.Errorf("the header's %s is not an absolute clean path", what)
		}
	}
	pf, err := fence.ReadPlanFile(h.Plan)
	if err != nil {
		return nil, fmt.Errorf("the plan file %s: %v", h.Plan, err)
	}
	return &paneCaller{Pane: h.Pane, PlanPath: h.Plan, Workspace: h.Workspace, Plan: pf}, nil
}

// origin is the trace origin of this caller's runs.
func (c *paneCaller) origin() *pyjson.Object {
	return pyjson.NewObject().Set("fenced", true).Set("pane", c.Pane)
}

// grantsRead is whether the pane's fence lets it read path: a rule that
// reads covers the path, its symlinks followed as far as they exist (as
// os.path.realpath does). The service looks at no other path for it.
func (c *paneCaller) grantsRead(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	real := realPathLoose(path)
	for _, r := range c.Plan.Plan.Rules {
		switch r.Mode {
		case "ro", "rw", "sock", "rw+unix":
			if fence.Covers(r.Path, real) {
				return true
			}
		}
	}
	return false
}

// realPathLoose is os.path.realpath(path, strict=False): the longest part
// that exists with its symlinks followed, and the rest joined as written.
func realPathLoose(path string) string {
	p := filepath.Clean(path)
	rest := ""
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Clean(path)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// residentSocketPath is the service's default socket: in a 0700 folder
// under XDG_RUNTIME_DIR, never under the data home.
func residentSocketPath(env map[string]string) (string, error) {
	rt := env["XDG_RUNTIME_DIR"]
	if rt == "" || !filepath.IsAbs(rt) {
		return "", errors.New("XDG_RUNTIME_DIR is unset or not an absolute path; give --socket PATH")
	}
	return filepath.Join(rt, "opendaisugi", "mcp.sock"), nil
}

// listenResident listens on path: its folder made 0700 (one there already
// must be this user's), a dead socket left by an earlier service removed,
// and the socket made 0600. A live service on path is an error.
func listenResident(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || !ok || int(sys.Uid) != os.Getuid() {
		return nil, fmt.Errorf("%s is not a folder of this user", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is there and is not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("a resident service already answers on %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	old := syscall.Umask(0o177)
	l, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// residentService is one `daisugi mcp serve --resident`: the stores, opened
// once and shared by every session, and the runs in progress by pane.
type residentService struct {
	e              *Env
	dataDir, model string
	lean           bool
	store          *pathways.Store
	journal        *tracejournal.Journal
	cache          *envgen.Cache
	// callMu holds one tool call at a time across sessions; a fenced run
	// lets go of it while its child runs (unlocked).
	callMu  sync.Mutex
	runsMu  sync.Mutex
	running map[string]bool
	logMu   sync.Mutex
}

func newResidentService(e *Env, dataDir, model string) (*residentService, error) {
	rs := &residentService{e: e, dataDir: dataDir, model: model, running: map[string]bool{}}
	var err error
	if rs.cache, err = envgen.OpenCache(filepath.Join(dataDir, "envelope_cache.db")); err != nil {
		return nil, err
	}
	if rs.store, err = pathways.Open(filepath.Join(dataDir, "pathways.db")); err != nil {
		rs.close()
		return nil, err
	}
	if rs.journal, err = tracejournal.Open(dataDir); err != nil {
		rs.close()
		return nil, err
	}
	return rs, nil
}

func (rs *residentService) close() {
	if rs.store != nil {
		rs.store.Close()
	}
	if rs.journal != nil {
		rs.journal.Close()
	}
}

func (rs *residentService) logf(format string, a ...any) {
	rs.logMu.Lock()
	defer rs.logMu.Unlock()
	rs.e.errf("daisugi mcp serve --resident: "+format+"\n", a...)
}

// serve answers each connection on l in its own session until l closes.
func (rs *residentService) serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go rs.session(c)
	}
}

// startRun marks a run of pane as running; false when one already is.
func (rs *residentService) startRun(pane string) bool {
	rs.runsMu.Lock()
	defer rs.runsMu.Unlock()
	if rs.running[pane] {
		return false
	}
	rs.running[pane] = true
	return true
}

func (rs *residentService) endRun(pane string) {
	rs.runsMu.Lock()
	defer rs.runsMu.Unlock()
	delete(rs.running, pane)
}

// unlocked runs fn without the call lock: a fenced child's wait, so other
// panes' calls go on meanwhile.
func (rs *residentService) unlocked(fn func()) {
	rs.callMu.Unlock()
	defer rs.callMu.Lock()
	fn()
}

// session is one MCP session: the header first, then the MCP lines.
func (rs *residentService) session(c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(headerWait))
	br := bufio.NewReaderSize(c, 1<<16)
	line, err := readLineCapped(br, maxHeaderLine)
	if err != nil {
		rs.logf("closed a connection that sent no header line (%v)", err)
		return
	}
	caller, err := parsePaneHeader(line)
	if err != nil {
		rs.logf("closed a connection: %v", err)
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	s := &mcpServer{e: rs.e, out: c, dataDir: rs.dataDir, model: rs.model, store: rs.store, journal: rs.journal,
		cache: rs.cache, shared: true, caller: caller, resident: rs, lean: rs.lean}
	lr := mcpwire.NewLineReader(&lineCapReader{r: br, max: maxMCPLine})
	for {
		line, ok := lr.Next()
		if !ok {
			return
		}
		rs.callMu.Lock()
		s.handle(line)
		rs.callMu.Unlock()
	}
}

// readLineCapped is one line without its end, or an error when the line
// is longer than max or the input ends first.
func readLineCapped(br *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > max+1 {
			return nil, errors.New("the line is too long")
		}
		if err == nil {
			return bytes.TrimRight(buf, "\r\n"), nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

// lineCapReader ends its input when a line runs past max bytes.
type lineCapReader struct {
	r    io.Reader
	max  int
	run  int
	over bool
}

func (l *lineCapReader) Read(p []byte) (int, error) {
	if l.over {
		return 0, io.EOF
	}
	n, err := l.r.Read(p)
	for i := 0; i < n; i++ {
		if p[i] == '\n' {
			l.run = 0
			continue
		}
		l.run++
		if l.run > l.max {
			l.over = true
			return i, io.EOF
		}
	}
	return n, err
}

// residentServe is `daisugi mcp serve --resident`.
func (e *Env) residentServe(dataDir, model, socket string, lean bool) error {
	const cmd = "mcp serve"
	if socket == "" {
		var err error
		if socket, err = residentSocketPath(e.env); err != nil {
			e.errf("daisugi mcp serve --resident: %v\n", err)
			return exit(1)
		}
	}
	rs, err := newResidentService(e, dataDir, model)
	if err != nil {
		return e.fail(cmd, err)
	}
	rs.lean = lean
	defer rs.close()
	l, err := listenResident(socket)
	if err != nil {
		e.errf("daisugi mcp serve --resident: %v\n", err)
		return exit(1)
	}
	defer l.Close()
	if residentListening != nil {
		residentListening(l)
	}
	rs.logf("listening on %s", socket)
	return rs.serve(l)
}

// residentListening, when set (a test), gets the service's listener.
var residentListening func(net.Listener)

// mcpRelay is `daisugi mcp serve` inside a fenced pane: stdin to the
// pane's socket and the socket to stdout, until the service closes. It
// opens no store and reads no config.
func (e *Env) mcpRelay(sock string) error {
	c, err := net.Dial("unix", sock)
	if err != nil {
		e.errf("daisugi mcp serve: cannot reach the pane's MCP socket %s: %v\n", sock, err)
		return exit(1)
	}
	defer c.Close()
	go func() {
		_, _ = io.Copy(c, e.Stdin)
		if uc, ok := c.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
	}()
	_, _ = io.Copy(e.Stdout, c)
	return nil
}

// fencedGrace is how long past a step's own timeout the service waits for
// its fenced child before it ends it.
const fencedGrace = 15 * time.Second

// fencedArgv is the child that runs one step of a fenced pane's run_plan.
func fencedArgv(self, planPath string) []string {
	return []string{self, "fence", "--plan-from", planPath, "--", self, "mcp", "fenced-step"}
}

// fencedCommand runs a fenced child: argv in dir, stdin in, its stdout
// back. A variable so a test can spy on it.
var fencedCommand = runFencedCommand

func runFencedCommand(argv []string, dir string, stdin []byte, timeout time.Duration, maxOut int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(stdin)
	out := &cappedBuffer{max: 2*maxOut + 1<<20}
	errb := &cappedBuffer{max: 64 << 10}
	cmd.Stdout, cmd.Stderr = out, errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(firstLine(errb.String()))
		if ctx.Err() != nil {
			msg = "it did not end in time"
		}
		return nil, fmt.Errorf("%v: %s", err, msg)
	}
	if out.over {
		return nil, errors.New("its answer is larger than the step's output allows")
	}
	return out.Bytes(), nil
}

// cappedBuffer keeps at most max bytes and notes that more came.
type cappedBuffer struct {
	bytes.Buffer
	max  int
	over bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); len(p) > room {
		c.over = true
		if room > 0 {
			c.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

// fencedExecutor runs one step kind of a fenced pane's run_plan in a child
// under the pane's fence. The supervisor, its verification, its approval
// and the journal stay in the service; only the step's effect is fenced.
type fencedExecutor struct {
	kind     string
	dry      bool
	caller   *paneCaller
	env      *pyjson.Object
	unlocked func(func())
}

func (f *fencedExecutor) Configure(env *pyjson.Object) { f.env = env }

func (f *fencedExecutor) Run(step *pyjson.Object, timeoutS, maxOut int) (supervise.ExecResult, error) {
	self, err := os.Executable()
	if err != nil {
		return supervise.ExecResult{}, fmt.Errorf("the fenced step did not run: this binary's own path: %v", err)
	}
	req := pyjson.NewObject().Set("v", pyjson.Int{Text: "1"}).Set("kind", f.kind).Set("dry_run", f.dry).
		Set("step", step).Set("envelope", f.env).Set("timeout_s", pyjson.Int{Text: fmt.Sprint(timeoutS)}).
		Set("max_output_bytes", pyjson.Int{Text: fmt.Sprint(maxOut)})
	body := []byte(pathways.DumpJSON(req))
	var out []byte
	run := func() {
		out, err = fencedCommand(fencedArgv(self, f.caller.PlanPath), f.caller.Workspace, body,
			time.Duration(timeoutS)*time.Second+fencedGrace, maxOut)
	}
	if f.unlocked != nil {
		f.unlocked(run)
	} else {
		run()
	}
	if err != nil {
		return supervise.ExecResult{}, fmt.Errorf("the fenced step did not run: %v", err)
	}
	return decodeStepResult(out)
}

// stepResult is ExecResult on the wire between the fenced child and the
// service.
type stepResult struct {
	RC            *int            `json:"rc"`
	Stdout        *string         `json:"stdout"`
	DurationMs    *float64        `json:"duration_ms"`
	TimedOut      *bool           `json:"timed_out"`
	Model         *string         `json:"model"`
	Tokens        *int64          `json:"tokens"`
	CostUSD       *float64        `json:"cost_usd"`
	Reversibility *string         `json:"reversibility"`
	Reversal      json.RawMessage `json:"reversal"`
	Error         *string         `json:"error"`
}

// decodeStepResult reads the child's answer. The child ran under the
// pane's fence, so its answer is data, checked for shape and nothing more.
func decodeStepResult(b []byte) (supervise.ExecResult, error) {
	var r stepResult
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return supervise.ExecResult{}, fmt.Errorf("the fenced step's answer does not read: %v", err)
	}
	if r.Error != nil {
		return supervise.ExecResult{}, errors.New(*r.Error)
	}
	if r.RC == nil || r.Stdout == nil || r.DurationMs == nil || r.TimedOut == nil {
		return supervise.ExecResult{}, errors.New("the fenced step's answer lacks a field")
	}
	out := supervise.ExecResult{RC: *r.RC, Stdout: *r.Stdout, DurationMs: *r.DurationMs, TimedOut: *r.TimedOut,
		Model: r.Model, Tokens: r.Tokens, CostUSD: r.CostUSD, Reversibility: r.Reversibility}
	if len(r.Reversal) > 0 && string(r.Reversal) != "null" {
		v, err := pyjson.Loads(string(r.Reversal))
		o, ok := v.(*pyjson.Object)
		if err != nil || !ok {
			return supervise.ExecResult{}, errors.New("the fenced step's reversal does not read")
		}
		out.Reversal = o
	}
	return out, nil
}

// encodeStepResult is the child's answer for one result.
func encodeStepResult(r supervise.ExecResult) string {
	o := pyjson.NewObject().Set("rc", pyjson.Int{Text: fmt.Sprint(r.RC)}).Set("stdout", r.Stdout).
		Set("duration_ms", r.DurationMs).Set("timed_out", r.TimedOut)
	set := func(k string, v any, isNil bool) {
		if isNil {
			o.Set(k, nil)
		} else {
			o.Set(k, v)
		}
	}
	set("model", strOrNilPtr(r.Model), r.Model == nil)
	if r.Tokens != nil {
		o.Set("tokens", pyjson.Int{Text: fmt.Sprint(*r.Tokens)})
	} else {
		o.Set("tokens", nil)
	}
	if r.CostUSD != nil {
		o.Set("cost_usd", *r.CostUSD)
	} else {
		o.Set("cost_usd", nil)
	}
	set("reversibility", strOrNilPtr(r.Reversibility), r.Reversibility == nil)
	if r.Reversal != nil {
		o.Set("reversal", r.Reversal)
	} else {
		o.Set("reversal", nil)
	}
	return pathways.DumpJSON(o)
}

func strOrNilPtr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// maxStepRequest bounds the request the fenced child reads.
const maxStepRequest = 256 << 20

// mcpFencedStep is `daisugi mcp fenced-step`, an internal verb: hidden from
// help, and run only by the resident service, through `daisugi fence
// --plan-from`. It reads one step request on stdin, runs the step with the
// executor of its kind (DryRun for a dry run) under the fence it was
// started in, and writes the result as JSON. It opens no store. Outside a
// fence (DAISUGI_FENCED unset) it runs nothing.
func (e *Env) mcpFencedStep() error {
	if e.env["DAISUGI_FENCED"] != "landlock" {
		e.errf("daisugi mcp fenced-step: this internal verb runs only under the fence; nothing was run.\n")
		return exit(1)
	}
	body, err := io.ReadAll(io.LimitReader(e.Stdin, maxStepRequest+1))
	if err == nil && len(body) > maxStepRequest {
		err = errors.New("the request is too large")
	}
	answer := func(r supervise.ExecResult, err error) error {
		if err != nil {
			e.out("%s\n", pathways.DumpJSON(pyjson.NewObject().Set("error", err.Error())))
			return nil
		}
		e.out("%s\n", encodeStepResult(r))
		return nil
	}
	if err != nil {
		return answer(supervise.ExecResult{}, err)
	}
	raw, lerr := pyjson.Loads(string(body))
	req, ok := raw.(*pyjson.Object)
	if lerr != nil || !ok {
		return answer(supervise.ExecResult{}, errors.New("the step request does not read"))
	}
	kind, _ := req.Value("kind").(string)
	dry, _ := req.Value("dry_run").(bool)
	timeoutS, ok1 := intArg(req, "timeout_s")
	maxOut, ok2 := intArg(req, "max_output_bytes")
	if !ok1 || !ok2 || timeoutS <= 0 || maxOut <= 0 {
		return answer(supervise.ExecResult{}, errors.New("the step request has no timeout or output bound"))
	}
	plan, err := validate("ActionPlan", pmodel.ActionPlan, pyjson.NewObject().Set("source", "fenced-step").
		Set("task", "").Set("steps", []any{req.Value("step")}))
	if err != nil {
		return answer(supervise.ExecResult{}, fmt.Errorf("the step does not validate: %v", err))
	}
	step := plan.Value("steps").([]any)[0].(*pyjson.Object)
	if step.Value("type") != kind {
		return answer(supervise.ExecResult{}, errors.New("the step is not of the kind asked"))
	}
	var ex supervise.Executor
	if dry {
		ex = supervise.DryRun{}
	} else {
		ex = supervise.DefaultExecutors()[kind]
		if kind == "shell" {
			ex = supervise.Shell{Environ: e.Environ}
		}
	}
	if ex == nil {
		return answer(supervise.ExecResult{RC: 1, Stdout: fmt.Sprintf("no executor for kind '%s'", kind)}, nil)
	}
	if c, ok := ex.(supervise.Configurable); ok {
		env, err := validate("Envelope", pmodel.Envelope, req.Value("envelope"))
		if err != nil {
			return answer(supervise.ExecResult{}, fmt.Errorf("the envelope does not validate: %v", err))
		}
		c.Configure(env)
	}
	return answer(ex.Run(step, int(timeoutS), int(maxOut)))
}
