package warden

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/statefile"
)

// A host reads anything but a deny contract as an allow: Claude Code
// treats every exit code other than 2 as allow, and hermes and openclaw
// read an empty stdout as allow. A Go runtime fatal error (a stack past
// its limit, running out of memory, a concurrent map write) cannot be
// recovered inside the process that hit it. So the binary decides each
// call in a child process of itself, and the parent turns any abnormal
// end of the child into the format's deny contract.

// ChildEnv marks the child process. It is removed from the environment
// the child decides with, so nothing the warden starts inherits it.
const ChildEnv = "DAISUGI_WARDEN_CHILD"

// DefaultDeadline bounds a child whose argv gives no budget to go by.
const DefaultDeadline = 13 * time.Second

// ChildDeadline is how long the parent waits for the child: the verify
// budget, plus the ask budget with --ask, plus 3 s. The installer gives
// the host hook at least the verify budget plus 5 s (the ask budget too
// with --ask), and a host that times a hook out lets the call through,
// so the child must end, and deny, first. The rules that run before the
// verifier have no budget of their own; this bounds them too.
func ChildDeadline(argv []string) time.Duration {
	args := make([]string, len(argv))
	for i, a := range argv {
		args[i] = pystr.FSDecode([]byte(a))
	}
	return childDeadlineText(args)
}

// childDeadlineText is ChildDeadline for an argv that is already text.
func childDeadlineText(args []string) (d time.Duration) {
	defer func() {
		if recover() != nil {
			d = DefaultDeadline
		}
	}()
	o := parseArgv(args, 80)
	budget := 10.0
	if o.verifyTimeout != nil {
		budget = *o.verifyTimeout
	}
	if o.ask {
		ask := 90.0
		if o.askTimeout != nil {
			ask = *o.askTimeout
		}
		budget += max(ask, 0)
	}
	if math.IsNaN(budget) || budget > 3600 {
		budget = 3600
	}
	budget = max(budget, 1) + 3
	return time.Duration(budget * float64(time.Second))
}

// frame is what the child writes to its stdout, and nothing else.
type frame struct {
	// The streams go as bytes: a stream may hold text that is not UTF-8.
	Stdout []byte `json:"stdout"`
	Stderr []byte `json:"stderr"`
	// The outcome text a resident server replies with (Result.OutStdout
	// and OutStderr), and whether argparse printed --help.
	OutStdout []byte `json:"out_stdout"`
	OutStderr []byte `json:"out_stderr"`
	Help      bool   `json:"help"`
	Notes     []byte `json:"notes"`
	Exit      int    `json:"exit"`
	Native    bool   `json:"native"`
	Why       string `json:"why"`
	Done      bool   `json:"done"`
	Nonce     string `json:"nonce"`
}

// frameFD is where the child writes its frame: a pipe only the parent
// holds, passed as the child's fd 3.
const frameFD = 3

// ChildPipe is the frame pipe of a child the parent started, or nil. A
// process is a child only when ChildEnv names a nonce AND fd 3 is a pipe:
// a host that merely sets ChildEnv gets the parent, never a process that
// prints no verdict and exits 0.
func ChildPipe(nonce string) *os.File {
	if nonce == "" {
		return nil
	}
	var st syscall.Stat_t
	if syscall.Fstat(frameFD, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return nil
	}
	// Nothing the warden starts may hold the frame pipe open: the parent
	// reads the end of the frame as the child closing it.
	syscall.CloseOnExec(frameFD)
	f := os.NewFile(frameFD, "frame")
	childMark.f, childMark.line = f, hardRulesMark(nonce)
	return f
}

// hardRulesMark is the line a child writes on its frame pipe, before its
// frame, once the hard rules of a call have passed. The rules that hold in
// audit mode have run by then; what is left (the envelope, the verifier,
// the tier) only records in audit mode. The nonce keeps it the child's own.
func hardRulesMark(nonce string) []byte {
	return []byte("hard-rules-passed " + nonce + "\n")
}

// childMark is this process's frame pipe and mark when it is a child.
var childMark struct {
	once sync.Once
	f    *os.File
	line []byte
}

// markHardRulesPassed tells the parent, once, that the hard rules passed.
// Outside a child it does nothing.
func markHardRulesPassed() {
	if childMark.f == nil {
		return
	}
	childMark.once.Do(func() { _, _ = childMark.f.Write(childMark.line) })
}

// ChildDeny is what a child writes on its own stdout and exit code: the
// format's deny. The verdict goes to the parent on the frame pipe only,
// so a child started by mistake reads as a deny to any host.
func ChildDeny(argv []string) Result {
	return DenyResult(DenyFormat(argv), "this process decided the call for its parent warden, which gives the verdict")
}

// ChildFrame decides one call in the child and returns the bytes to write
// to its stdout. A panic here still produces a deny frame; a fatal error
// produces none, and the parent denies.
func ChildFrame(argv []string, stdin []byte, environ []string) (out []byte) {
	env := make([]string, 0, len(environ))
	nonce := ""
	resident := false
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, ChildEnv+"="); ok {
			nonce = v
			continue
		}
		if strings.HasPrefix(kv, ResidentEnv+"=") {
			resident = true
			continue
		}
		env = append(env, kv)
	}
	f := func() string { return DenyFormat(argv) }
	var q *Request
	if resident {
		// A resident server's child: stdin is the request, not a payload.
		var err error
		if q, err = decodeRequest(stdin); err != nil {
			res := DenyResult("claude", "the Go warden could not read its server's request, so it denies it")
			return encodeFrame(res, "resident request: "+err.Error(), nonce)
		}
		f = func() string { return denyFormatText(q.Argv, q.Argv) }
	}
	defer func() {
		if p := recover(); p != nil {
			res := DenyResult(f(), fmt.Sprintf("the Go warden failed on this call (%v), so it denies it", p))
			out = encodeFrame(res, fmt.Sprintf("panic: %v", p), nonce)
		}
	}()
	testCrash(env)
	// A note about a refused state file (GR-R-3) is kept for the answer.
	statefile.CollectNotes()
	var res Result
	if q != nil {
		res = RunResident(q, env)
	} else {
		res = Run(argv, stdin, env)
	}
	if notes := statefile.TakeNotes(); q != nil {
		res.Notes = string(notes)
	} else if len(notes) > 0 {
		res.Stderr = string(notes) + res.Stderr
	}
	return encodeFrame(res, res.Why, nonce)
}

func encodeFrame(res Result, why, nonce string) []byte {
	b, _ := json.Marshal(frame{Stdout: []byte(res.Stdout), Stderr: []byte(res.Stderr), Exit: res.Exit,
		OutStdout: []byte(res.OutStdout), OutStderr: []byte(res.OutStderr), Help: res.Help,
		Native: res.Native, Why: why, Done: true, Nonce: nonce, Notes: []byte(res.Notes)})
	return b
}

// fromFrame is the Result a complete frame carries.
func fromFrame(f frame) Result {
	return Result{Stdout: string(f.Stdout), Stderr: string(f.Stderr), Exit: f.Exit, Native: f.Native, Why: f.Why,
		OutStdout: string(f.OutStdout), OutStderr: string(f.OutStderr), Help: f.Help, Notes: string(f.Notes)}
}

// ChildEnviron is environ as the child gets it: the width of the terminal
// on this process's stdout, when there is one, rides along, since the
// child's own stdout is a pipe and argparse wraps its usage to that width.
func ChildEnviron(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		// A host that sets ResidentEnv must not make the child read the
		// hook payload as a resident request.
		if !strings.HasPrefix(kv, ttyColumnsEnv+"=") && !strings.HasPrefix(kv, ResidentEnv+"=") {
			out = append(out, kv)
		}
	}
	var ws struct{ Row, Col, X, Y uint16 }
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, 1, syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws))); e == 0 {
		out = append(out, fmt.Sprintf("%s=%d", ttyColumnsEnv, ws.Col))
	}
	return out
}

// RunGuarded decides one call in a child process of exe (this binary) and
// returns its result. Anything but a complete frame from a child that
// exited 0 is a deny: a signal, a fatal error, a crash before the frame, a
// frame cut short, or a child past the deadline, which is killed.
func RunGuarded(exe string, argv []string, stdin []byte, environ []string, deadline time.Duration) Result {
	return RunGuardedAs(exe, nil, argv, stdin, environ, deadline)
}

// RunGuardedAs is RunGuarded for a binary whose child is started with
// sub before the warden's argv (the daisugi CLI's child runs
// `daisugi warden check ...`). The child must answer with ChildFrame when
// ChildEnv is set.
func RunGuardedAs(exe string, sub, argv []string, stdin []byte, environ []string, deadline time.Duration) Result {
	// A hook process denies on an interrupt or a terminate. The resident
	// server does not: it keeps its own signal behaviour.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	return runGuarded(exe, append(append([]string{}, sub...), argv...), DenyFormat(argv), ModeFor(argv, environ), stdin, environ, deadline, sigCh)
}

// AuditEscapeResult is warden._escape_outcome in audit mode: the format's
// allow body and exit 0. An audit warden never blocks.
func AuditEscapeResult(f, why string) Result {
	body := stdoutFor(f, false, "")
	res := Result{Stdout: body + "\n", Exit: 0, OutStdout: body}
	res.Why = why
	return res
}

// runGuarded starts exe with args as the child, and denies in format f
// when the child gives no complete answer. mode is the mode the child
// checks in: a signal during the check ends in the mode's verdict.
func runGuarded(exe string, args []string, f, mode string, stdin []byte, environ []string, deadline time.Duration, sigCh <-chan os.Signal) Result {
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	nonce := randomHex(16)
	cmd.Env = append(append([]string{}, environ...), ChildEnv+"="+nonce)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	inGroup(cmd)
	var passed atomic.Bool
	fail := func(why string) Result {
		if mode == "audit" && passed.Load() {
			// The hard rules passed, and nothing after them denies in
			// audit mode, so a busy box does not turn the call into a
			// refusal. Before the mark, the call is denied as in enforce
			// mode: a slow line must not get past a hard rule (GT-15).
			return AuditEscapeResult(f, why+", after the hard rules passed; audit mode allows")
		}
		res := DenyResult(f, "the Go warden ended abnormally ("+why+"), so it denies this call")
		res.Why = why
		res.Crashed = true
		return res
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return fail("no frame pipe: " + err.Error())
	}
	cmd.ExtraFiles = []*os.File{pw}
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		return fail(err.Error())
	}
	pw.Close()
	frameCh := make(chan []byte, 1)
	go func() {
		// The child may write the hard-rules mark before its frame.
		mark := hardRulesMark(nonce)
		var b []byte
		chunk := make([]byte, 64<<10)
		for {
			n, err := pr.Read(chunk)
			b = append(b, chunk[:n]...)
			if !passed.Load() && len(b) >= len(mark) && bytes.Equal(b[:len(mark)], mark) {
				passed.Store(true)
				b = b[len(mark):]
			}
			if err != nil {
				break
			}
		}
		pr.Close()
		frameCh <- b
	}()
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	// The verdict is the frame alone. The child's own exit code is the
	// format's deny (ChildDeny), so it is read only to say why a child
	// that wrote no frame ended.
	var fr frame
	complete := func(raw []byte) bool {
		fr = frame{}
		return json.Unmarshal(raw, &fr) == nil && fr.Done && fr.Nonce == nonce
	}
	var raw []byte
	select {
	case sig := <-sigCh:
		// An interrupt or a terminate during the check: the host reads a
		// process that dies by signal as no verdict, so a verdict is given
		// here, and the child is killed and reaped. Any process of the user
		// may send it (O30), so audit allows only once the hard rules have
		// passed (fail says so), and denies before, as enforce does.
		_ = killGroup(cmd)
		<-waitCh
		return fail("signal: " + sig.String())
	case raw = <-frameCh:
		// The child closes the pipe once its frame is written, and has
		// done all its work by then: only its own deny and its exit are
		// left. A complete frame is the answer at once; the child and its
		// process group are killed and reaped, so none of them outlives
		// this call.
		if ctx.Err() == nil && complete(raw) {
			_ = killGroup(cmd)
			<-waitCh
			return fromFrame(fr)
		}
		err = <-waitCh
	case err = <-waitCh:
		select {
		case raw = <-frameCh:
		case <-time.After(time.Second):
			// A grandchild holding the pipe open: no complete frame.
		}
	}
	if ctx.Err() != nil {
		return fail(fmt.Sprintf("no answer within %s", deadline))
	}
	if !complete(raw) {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			line := firstLine(strings.TrimSpace(stderr.String()))
			if len(line) > 200 {
				line = line[:200]
			}
			return fail(fmt.Sprintf("%s: %s", ee.ProcessState.String(), line))
		}
		if err != nil {
			return fail(err.Error())
		}
		return fail("the child wrote no complete answer")
	}
	return fromFrame(fr)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// testCrash makes the child end abnormally on request, so the tests can
// see the parent deny. It can only turn a call into a deny.
func testCrash(env []string) {
	mode := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "DAISUGI_WARDEN_TEST_CRASH="); ok {
			mode = v
		}
	}
	switch mode {
	case "exit0":
		os.Exit(0)
	case "exit1":
		os.Exit(1)
	case "fatal":
		// A concurrent map write is a fatal error no recover can catch.
		m := map[int]int{}
		done := make(chan struct{})
		for g := 0; g < 4; g++ {
			go func() {
				for i := 0; ; i++ {
					m[i%64] = i
				}
			}()
		}
		<-done
	case "stack":
		var deep func(int) int
		deep = func(n int) int { var pad [1024]byte; return deep(n+1) + int(pad[n%1024]) }
		deep(0)
	case "hang":
		select {}
	case "panic":
		panic("test panic")
	}
}
