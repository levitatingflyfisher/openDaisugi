// Package warden is a port of opendaisugi.warden: one hook payload in, the
// host's verdict contract out, with the same audit log, session tree and
// coppice report the Python warden writes.
//
// The port answers every call itself; it never runs Python. Python stays
// the oracle the tests compare against. A call the port cannot decide is
// denied with a reason (see unported), never allowed.
//
// A Python exception the oracle would raise is a panic with a
// *pystr.Exception here, recovered where the oracle catches it and handled
// the way the oracle handles it.
package warden

import (
	"daisugi-verify/internal/fenceruns"
	"daisugi-verify/internal/statefile"
	"fmt"
	"math"
	"strings"
	"sync"
	"syscall"
	"time"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/shell"
	"daisugi-verify/internal/spawn"
	"daisugi-verify/internal/tsbash"
	"daisugi-verify/internal/verify"
)

// MaxPayloadBytes and MaxShellCommandChars are warden.MAX_PAYLOAD_BYTES and
// warden.MAX_SHELL_COMMAND_CHARS: past them the warden denies an input unread,
// so no verdict depends on how fast the box reads it.
const (
	MaxPayloadBytes      = 16 * 1024 * 1024
	MaxShellCommandChars = 256 * 1024
)

// unportedCall is the panic value for a call the port cannot decide.
type unportedCall struct{ reason string }

// unported denies the call: the port does not model what the oracle does
// here, so it refuses rather than guess.
func unported(reason string) { panic(unportedCall{reason}) }

// Result is what the warden process emits.
type Result struct {
	Stdout string
	Stderr string
	Exit   int
	// Native is false when the port could not decide the call and denied
	// it; Why says why.
	Native bool
	Why    string
	// Crashed is true when RunGuarded's child ended abnormally and the
	// call was denied for it.
	Crashed bool
	// OutStdout and OutStderr are the outcome as warden.WardenOutcome holds
	// it, before main() prints it: no newline added, a lone surrogate
	// kept, argparse's own text left out. A resident server's reply
	// carries these.
	OutStdout, OutStderr string
	// Notes are the stderr notes of a resident call's child (GR-R-3), for
	// the server to print; a hook call's child puts them in Stderr.
	Notes string
	// Help is argparse's --help: SystemExit(0), which run_argv lets
	// through. A resident server gives no reply to it.
	Help bool
}

// runner holds one call's inputs.
type runner struct {
	// dotsMatch is floor_config._DOTS_MATCH: within one shell check, the
	// line may turn dotglob on, so a * matches a dot-name too.
	dotsMatch bool
	// markAfterHard: this call is one record, so once its hard rules pass
	// the child may tell its parent (markHardRulesPassed).
	markAfterHard bool
	// policy: the policy layers this call is judged with, read once per
	// call (warden._CALL.policy).
	policy *policy
	// statePlain: the warden-state rule reads each plain-name cd as
	// cd ./name, for its refusal's hint (refusal_for's plain_here).
	statePlain bool
	// approved: the owner approved this one call, so its standing rules
	// are lifted once (warden._CALL.approved).
	approved    bool
	env         map[string]string
	home        string
	cwd         string
	root        string
	defaultRoot string

	mode    string
	fmt     string
	session *string
	// narrow is --narrow: a second envelope file every allowed call must
	// also pass (a persona's warden-envelope.json), or nil.
	narrow         *string
	captures       *string
	verifyTimeoutS float64
	ask            bool
	askTimeoutS    float64
	checkpoints    bool
	// claudeAsk is --claude-ask: an unknown call answers Claude Code's ask.
	claudeAsk bool

	t0 time.Time
	// verify is verifyRecord unless a test replaces it.
	verify func(*record, *envelope) []violation

	realMu    sync.Mutex
	realCache map[string]realAnswer

	// shellCache keeps this call's decompositions.
	shellCache shell.Cache
	// fed keeps this call's shell.Feeds answers.
	fed map[string][]string

	// vacuityCache is vacuity._VACUITY_CACHE for this call, keyed by the
	// expression's JSON.
	vacuityCache map[string]string

	// pin is the dialect hash config.yaml pins (warden._configured_dialect_pin),
	// read before each verification; nil is audit. wordAudit collects the
	// dialect audit warnings of the verification running now.
	pin       *string
	wordAudit []string
	// fenceEnforced collects a fenced call's shell file accesses, which the
	// kernel fence stops and the warden records instead of denying
	// (ADR-0028); verify.FencePrefix is not part of them.
	fenceEnforced []string
	// dialectBase is the call's cwd, normalized (verify._dialect_base), ""
	// when it is not absolute: the base a word is placed from. wordBase is
	// set to it while a word's unfolding is evaluated.
	dialectBase string
	// argEnv and argCwd are the envelope and the call cwd a path_in in an
	// mcp_rules entry reads while that rule runs (nil outside a rule).
	argEnv   *envelope
	argCwd   string
	wordBase string

	// resident is set on a call a resident server serves; caller is the
	// pane identity its request named (see resident.go).
	resident bool
	caller   Caller

	// depth is the Python frame depth the oracle's main thread is at in
	// the function being run. Functions that stand for a Python function
	// start with `defer r.enter()()`, so a walk deep enough to pass
	// Python's recursion limit raises RecursionError where the oracle's
	// does. The verifier's worker thread counts its own depth.
	depth int
}

// enter models a Python call from the current frame: one frame deeper,
// raising RecursionError past the limit. The returned func leaves it.
func (r *runner) enter() func() {
	r.depth++
	if r.depth > shell.RecursionLimit {
		r.depth--
		panic(pystr.RecursionError())
	}
	return r.leave
}

func (r *runner) leave() { r.depth-- }

// catch runs fn and returns the Python exception it raised, if any, as a
// try/except Exception block would. Anything else keeps unwinding.
func catch(fn func()) (exc *pystr.Exception) {
	defer func() {
		if p := recover(); p != nil {
			if e, ok := p.(*pystr.Exception); ok {
				exc = e
				return
			}
			panic(p)
		}
	}()
	fn()
	return nil
}

// verifyWithDeadline runs the verifier under --verify-timeout, as the
// Python warden runs it in a worker thread. late is true when the budget
// ran out; the worker is abandoned, as Python abandons its daemon thread.
//
// The verifier is warden._dispatch_verify: config.yaml's verifier_client is
// read first, and a client other than python runs beside the verdict
// (verifyVia). ok is false when the verdict denies, which a client can
// make so with no violation of its own.
func (r *runner) verifyWithDeadline(rec *record, env *envelope) (vs []violation, ok bool, late bool) {
	fn := r.verify
	if fn == nil {
		fn = r.verifyRecord
	}
	// The oracle starts its verifier thread and joins it for timeout_s. A
	// timeout the join cannot take raises there, and a budget under a
	// second is one the oracle's thread usually loses: the port denies
	// both ways at once, never looser than the oracle (see ADJUDICATIONS,
	// GT-30).
	switch t := r.verifyTimeoutS; {
	case math.IsNaN(t):
		panic(pystr.NewException("ValueError", "Invalid value NaN (not a number)"))
	case t*1e9 >= 9.223372036854775807e18:
		panic(pystr.NewException("OverflowError", "timestamp out of range for platform time_t"))
	case t < 1:
		return nil, false, true
	}
	var out []violation
	allOK := true
	if r.runBounded(func() {
		client := r.verifierClient()
		r.pin = r.dialectPin()
		if r.pin == nil && r.mode == "enforce" {
			// Enforce mode enforces the words with this build's dialect (SG-9).
			h := verify.DialectHash
			r.pin = &h
		}
		r.wordAudit = nil
		r.fenceEnforced = nil
		t := time.Now()
		out = fn(rec, env)
		r.recordVerify(rec, env, out)
		allOK = len(out) == 0
		if client != "python" {
			out, allOK = r.verifyVia(client, rec, env, out, time.Since(t).Seconds())
		}
	}) {
		return nil, false, true
	}
	return out, allOK, false
}

// resolvedScopeGlobs expands globs whose static prefix traverses a real OS
// symlink (for instance /tmp -> /private/tmp) so legitimate workspace paths
// still match after symlink resolution, while symlinks escaping the workspace
// do not.
func resolvedScopeGlobs(globs []string) []string {
	var extra []string
	for _, g := range globs {
		if strings.HasSuffix(g, "/**") && strings.HasPrefix(g, "/") {
			prefix := strings.TrimSuffix(g, "/**")
			if prefix != "" {
				if realPrefix, loop := resolveSymlinksClean(prefix, ""); !loop && realPrefix != "" && realPrefix != normpath(prefix) {
					extra = append(extra, realPrefix+"/**")
				}
			}
		}
	}
	if len(extra) == 0 {
		return globs
	}
	out := make([]string, 0, len(globs)+len(extra))
	out = append(out, globs...)
	out = append(out, extra...)
	return out
}

// pathMatches is verify._path_matches_any with symlink-escape enforcement.
// Both the lexical path and its symlink-resolved target must lie within globs
// (failing closed on symlink loops). A glob past the matcher's step limit
// raises GlobTooComplex, as the oracle's does.
func (r *runner) pathMatches(path string, globs []string) bool {
	defer func() {
		if p := recover(); p != nil {
			if g, ok := p.(verify.GlobTooComplex); ok {
				panic(pystr.NewException("GlobTooComplex", fmt.Sprintf(
					"file glob %s is too complex to match: more than %d steps", pystr.Repr(g.Glob), g.Limit)))
			}
			panic(p)
		}
	}()
	if !verify.PathMatchesAny(path, globs) {
		return false
	}
	if verify.CoversEverything(globs) {
		return true
	}
	resolved, loop := resolveSymlinksClean(path, r.dialectBase)
	if loop {
		return false
	}
	if resolved != "" && resolved != normpath(path) {
		return verify.PathMatchesAny(resolved, resolvedScopeGlobs(globs))
	}
	return true
}

// runBounded runs fn under the --verify-timeout budget. It is true when
// the budget ran out first; fn's worker is then abandoned (the process
// ends soon after). A panic in fn, a hand-off to Python included, is
// raised again here.
func (r *runner) runBounded(fn func()) (late bool) {
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		fn()
	}()
	timer := time.NewTimer(time.Duration(r.verifyTimeoutS * float64(time.Second)))
	defer timer.Stop()
	select {
	case p := <-done:
		if p != nil {
			panic(p)
		}
		return false
	case <-timer.C:
		return true
	}
}

func (r *runner) now() time.Time { return time.Now() }

// fenced is warden.caller_fenced: the resident warden found a fence run
// above the caller's SO_PEERCRED pid (ADR-0028). An in-process call is
// never fenced, and no variable makes one so.
func (r *runner) fenced() bool { return r.resident && r.caller.Workspace != "" }

func (r *runner) elapsedMS() float64 {
	return float64(time.Since(r.t0).Nanoseconds()) / 1e6
}

// safeSession is hook._safe_session_id on a decoded JSON value.
func (r *runner) safeSession(v any) string {
	return safeSessionID(pyStrOr(v))
}

// catchArgvExit runs fn and returns the argparse exit it raised, if any.
func catchArgvExit(fn func()) (ex *argvExit) {
	defer func() {
		if p := recover(); p != nil {
			if e, ok := p.(argvExit); ok {
				ex = &e
				return
			}
			panic(p)
		}
	}()
	fn()
	return nil
}

// Run answers one call.
func Run(argv []string, stdin []byte, environ []string) Result {
	env := map[string]string{}
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	// CPython coerces a C locale to C.UTF-8 at startup and exports it to
	// its children; the grammar reads the same LC_CTYPE.
	if c := tsbash.PythonLocale(); c != "" {
		env["LC_CTYPE"] = c
	}
	res, why := runNative(argv, stdin, env, nil)
	return finish(DenyFormat(argv), res, why)
}

// finish turns runNative's answer into the call's result: a deny in
// format f when the port could not decide.
func finish(f string, res Result, why string) Result {
	if why == "" {
		res.Native = true
		return res
	}
	out := DenyResult(f, "the Go warden cannot decide this call ("+why+"), so it denies it")
	out.Why = why
	return out
}

// DenyResult is the host's deny contract for format f, with reason. An
// unknown format gets the plain deny: exit 2 and a line on stderr.
func DenyResult(f, reason string) Result {
	return outcome(&decision{Allow: false, WouldDeny: true, Reason: reason}, f)
}

// FormatFromArgv is warden._fmt_from_argv: the --format value, or claude.
func FormatFromArgv(argv []string) string {
	for i, a := range argv {
		if a == "--format" && i+1 < len(argv) {
			return argv[i+1]
		}
		if strings.HasPrefix(a, "--format=") {
			return strings.SplitN(a, "=", 2)[1]
		}
	}
	return "claude"
}

// runNative decides one call. With rc set the call is a resident
// server's: argv is already text (the request's JSON strings), and the
// reports and data directories follow the caller rc names.
func runNative(argv []string, stdin []byte, env map[string]string, rc *Caller) (res Result, why string) {
	defer func() {
		if p := recover(); p != nil {
			if d, ok := p.(unportedCall); ok {
				why = d.reason
				return
			}
			why = fmt.Sprintf("unexpected: %v", p)
		}
	}()
	r := &runner{env: env, t0: time.Now()}
	// sys.argv as Python decodes it: undecodable bytes as surrogates. A
	// resident request's argv is already text.
	args := make([]string, len(argv))
	for i, a := range argv {
		if rc != nil {
			args[i] = a
		} else {
			args[i] = pystr.FSDecode([]byte(a))
		}
	}
	if rc != nil {
		r.resident = true
		r.caller = *rc
	}
	var o options
	columns := terminalColumns(env)
	delete(env, ttyColumnsEnv)
	if ex := catchArgvExit(func() { o = parseArgv(args, columns) }); ex != nil {
		if ex.code == 0 {
			// --help: argparse exits 0 and run_argv lets the exit through.
			return Result{Stdout: ex.stdout, Exit: 0, Help: true}, ""
		}
		// A malformed argv: argparse prints the usage and the error and
		// exits 2, which run_argv turns into the enforce escape, the same
		// escape warden._escape_outcome builds. --format never parsed either,
		// so this reads it the same best-effort way _fmt_from_argv does
		// (FormatFromArgv), not from the unparsed `o`. A stdout-block host
		// (hermes, openclaw) never reads the exit code. The plain exit-2
		// deny below is the only body claude/pi/opencode ever see, and it
		// is invisible to a stdout-block host, so that host gets its own
		// deny body on stdout at exit 0 instead, the same shape outcome()
		// already gives a stdout-block format everywhere else.
		f := FormatFromArgv(argv)
		reason := "warden escape: 2"
		if f == "hermes" || f == "openclaw" {
			return Result{Stdout: stdoutFor(f, true, reason) + "\n",
				Stderr: pystr.BackslashReplace(ex.stderr), Exit: 0,
				OutStdout: stdoutFor(f, true, reason)}, ""
		}
		return Result{Stderr: pystr.BackslashReplace(ex.stderr) +
			"openDaisugi warden: DENIED (fail-closed on error): 2\n", Exit: 2,
			OutStderr: "openDaisugi warden: DENIED (fail-closed on error): 2"}, ""
	}
	r.fmt = "claude"
	if o.format != nil {
		r.fmt = *o.format
	}
	r.verifyTimeoutS = 10
	if o.verifyTimeout != nil {
		r.verifyTimeoutS = *o.verifyTimeout
	}
	r.ask = o.ask
	r.askTimeoutS = 90
	if o.askTimeout != nil {
		r.askTimeoutS = *o.askTimeout
	}
	r.checkpoints = o.checkpoints
	r.claudeAsk = o.claudeAsk
	r.session = o.session
	if o.narrow != nil {
		n := pathStr(*o.narrow)
		r.narrow = &n
	}
	if o.captures != nil {
		c := pathStr(*o.captures)
		r.captures = &c
	}
	r.checkEnv()
	r.defaultRoot = pathJoin(r.dataHome(), "warden")
	r.root = r.defaultRoot
	if o.root != nil {
		r.root = pathStr(*o.root)
	}
	r.mode = r.effectiveMode(r.resolveMode(o.mode))
	// warden_and_contract runs at frame 6 of `python -m opendaisugi.warden`:
	// runpy's two frames, the module, main and run_argv sit under it.
	r.depth = 5
	var pl *plan
	if exc := catch(func() { pl = r.decide(stdin) }); exc != nil {
		// warden_and_contract's own except: an error outside evaluate_call
		// (a registered envelope that does not load, say) writes nothing
		// and follows the mode's failure policy.
		d := r.deny("warden I/O error (denied fail-closed): " + exc.Msg)
		if r.mode != "enforce" {
			d = &decision{Allow: true, WouldDeny: true, Reason: "warden I/O error (audit mode allows): " + exc.Msg,
				ElapsedMS: r.elapsedMS(), Tier: tierPermanent}
		}
		return outcome(d, r.fmt), ""
	}
	pl.apply(r)
	return pl.result, ""
}

// checkEnv hands the call to Python when the environment asks for a
// behavior the port does not carry.
func (r *runner) checkEnv() {
	// Path.home(): HOME as it is (relative or empty included), or this
	// user's password entry when HOME is unset.
	r.home = r.expanduser("~")
	if strings.HasPrefix(r.home, "~") {
		// Python cannot import the warden without a home directory: it
		// fails before it reads the call.
		unported("no home directory: HOME is unset and the password database has no entry")
	}
}

// environ is os.environ as the oracle's children get it.
func (r *runner) environ() []string {
	out := make([]string, 0, len(r.env))
	for k, v := range r.env {
		out = append(out, k+"="+v)
	}
	return out
}

// decision is warden.WardenDecision.
type decision struct {
	Allow      bool
	WouldDeny  bool
	Reason     string
	ToolName   any // string or nil
	StepType   any // string or nil
	Detail     string
	ElapsedMS  float64
	Violations []violation
	EnvelopeID any
	PlanID     any
	PaneRule   bool
	Tier       string
	// An answered ask: the operator's edit of the call, who answered and
	// how that name is known.
	Ask          bool
	UpdatedInput any
	AnsweredBy   any
	WhoFrom      any
	// WordAudit is WardenDecision.word_audit: the dialect audit warnings.
	WordAudit []string
	// FenceEnforced is WardenDecision.fence_enforced (ADR-0028).
	FenceEnforced []string
	// Graft is WardenDecision.graft: the graft rule that matched, or nil.
	Graft *pyjson.Object
	// Unknown is WardenDecision.unknown: a line the warden cannot read, or
	// a call the envelope does not cover. A host that can ask may ask.
	Unknown bool
	// HostAsk is WardenDecision.host_ask: the host was told to ask. Allow
	// stays false and WouldDeny true, so every other reader sees a deny.
	HostAsk bool
}

// verdict is WardenDecision.verdict: allow, ask or deny.
func (d *decision) verdict() string {
	switch {
	case d.HostAsk:
		return "ask"
	case d.Allow:
		return "allow"
	}
	return "deny"
}

// askNote is warden.ASK_NOTE: what an ask adds to the rule's reason.
const askNote = "Claude Code asks the person to allow this one call; with no one to answer, it is denied."

// askingModes is warden._ASKING_MODES: the permission modes in which Claude
// Code shows a hook's ask as its prompt, or denies it (dontAsk).
// bypassPermissions is left out: its docs do not say it prompts. auto is
// left out until a live test shows a person gets the prompt.
var askingModes = map[string]bool{"default": true, "acceptEdits": true, "plan": true, "dontAsk": true}

// hostCanAsk is warden.host_can_ask: the claude format, --claude-ask, a
// payload that names a permission mode that prompts or denies, and no
// turn_id. Codex runs the claude-shaped hook, reads ask as allow, and
// sends turn_id, which Claude Code does not.
func hostCanAsk(f string, claudeAsk bool, p *pyjson.Object, isObj bool) bool {
	if !claudeAsk || f != "claude" || !isObj {
		return false
	}
	if _, has := p.Get("turn_id"); has {
		return false
	}
	m, ok := p.Value("permission_mode").(string)
	return ok && askingModes[m]
}

// hostAsk is warden._host_ask: an unknown call, answered ask. No phone
// proposal is written: the host's prompt is the approval.
func hostAsk(d *decision) *decision {
	cp := *d
	cp.HostAsk = true
	cp.Reason = d.Reason + " " + askNote
	return &cp
}

// asks is warden._asks.
func asks(d *decision, canAsk bool) bool {
	return canAsk && d.Unknown && d.WouldDeny && !d.Allow
}

// uncoveredAccess is warden._UNCOVERED_ACCESS: the shell-access findings
// of the permissions stage.
var uncoveredAccess = map[string]bool{"shell_write": true, "shell_read": true, "redirect_write": true,
	"redirect_read": true, "shell_write_tree": true, "shell_read_tree": true}

// uncovered is warden._uncovered: one violation that says only that the
// envelope does not cover the call, named shape by shape by its detail
// keys.
func uncovered(v violation) bool {
	if v.Stage != "permissions" || v.Detail == nil {
		return false
	}
	d := v.Detail
	step := d.Value("step")
	keys := map[string]bool{}
	for _, k := range d.Keys() {
		if k != "step" {
			keys[k] = true
		}
	}
	only := func(want ...string) bool {
		if len(keys) != len(want) {
			return false
		}
		for _, w := range want {
			if !keys[w] {
				return false
			}
		}
		return true
	}
	stepText := pyStrOf(step)
	switch {
	case only("command_head", "depth"):
		return true
	case only("mcp_tool"):
		tool := pyStrOf(d.Value("mcp_tool"))
		return strings.HasPrefix(v.Message, "Step '"+stepText+"' MCP tool '"+tool+"' not in mcp_allowlist [")
	case len(keys) == 1:
		for k := range keys {
			if uncoveredAccess[k] {
				s, ok := d.Value(k).(string)
				if !ok {
					return false
				}
				for _, dev := range []string{"/dev/tcp", "/dev/udp"} {
					if s == dev || strings.HasPrefix(s, dev+"/") {
						return false
					}
				}
				return true
			}
			return k == "shell_writes_unknown" || k == "shell_reads_unknown" || k == "path"
		}
	case only("host", "url"), only("mcp_tool", "argument"):
		return true
	case len(keys) == 0:
		return v.Message == "Step '"+stepText+"' requires shell but envelope forbids it" ||
			v.Message == "Step '"+stepText+"' requires network but envelope forbids it"
	}
	return false
}

// envelopeMiss is warden._envelope_miss: there is a violation and every
// one is an uncovered one.
func envelopeMiss(vs []violation) bool {
	for _, v := range vs {
		if !uncovered(v) {
			return false
		}
	}
	return len(vs) > 0
}

func (d *decision) clause() string {
	if len(d.Violations) > 0 {
		return d.Violations[0].Stage + ": " + d.Violations[0].Message
	}
	return d.Reason
}

func (d *decision) counterexample() *pyjson.Object {
	if len(d.Violations) > 0 && d.Violations[0].Detail != nil {
		return d.Violations[0].Detail
	}
	return pyjson.NewObject()
}

func (r *runner) deny(reason string) *decision {
	return &decision{Allow: r.mode == "audit", WouldDeny: true, Reason: reason,
		ElapsedMS: r.elapsedMS(), Tier: tierPermanent}
}

func strOrNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// evaluateCall is warden.evaluate_call for a payload that is an object.
func (r *runner) evaluateCall(p *pyjson.Object, env *envelope, cwd string) (d *decision) {
	defer r.enter()()
	// Fail-closed: any error denies.
	if exc := catch(func() { d = r.evaluateCallBody(p, env, cwd) }); exc != nil {
		d = r.deny("warden internal error (denied fail-closed): " + exc.Msg)
	}
	return d
}

func (r *runner) evaluateCallBody(p *pyjson.Object, env *envelope, cwd string) *decision {
	tn := toolNameOf(p)
	if tn == nil {
		return r.deny("no tool name in hook payload")
	}
	if name, ok := tn.(string); ok && isPatchCall(name, r.fmt) {
		return r.decidePatch(p, name, env, cwd)
	}
	rec, ok := r.payloadToRecord(p, r.fmt)
	if !ok {
		rec = nil
	}
	// The record exists only for a str tool name.
	name, _ := tn.(string)
	r.markAfterHard = true
	defer func() { r.markAfterHard = false }()
	return r.decideRecord(p, rec, name, env, cwd)
}

// decideRecord is warden._decide.
func (r *runner) decideRecord(p *pyjson.Object, rec *record, toolName string, env *envelope, cwd string) *decision {
	hard := func(reason string) *decision {
		d := &decision{Allow: false, WouldDeny: true, Reason: reason, ToolName: toolName,
			ElapsedMS: r.elapsedMS(), PaneRule: true, Tier: tierPermanent}
		if rec != nil {
			d.StepType = rec.StepType
			d.Detail = rec.Command
			if d.Detail == "" {
				d.Detail = rec.Path
			}
		}
		return d
	}
	defer r.enter()()
	if rec != nil && rec.StepType == "shell" {
		if c, ok := rec.CommandRaw.(string); ok && pystr.Len(c) > MaxShellCommandChars {
			d := r.deny(fmt.Sprintf("shell command is longer than %d characters; the warden does not read it",
				MaxShellCommandChars))
			d.ToolName, d.StepType, d.Detail = toolName, "shell", c
			return d
		}
	}
	// The rules run with no deadline of their own, as in the oracle. The
	// process has one (see the command's crash guard), so a rule that
	// hangs still ends in a deny.
	// The standing rules judge what the line touches, so they read it with
	// the data it writes cut out. The envelope reads it whole.
	judged := rec
	if rec != nil && rec.StepType == "shell" {
		if _, ok := rec.CommandRaw.(string); ok {
			j := *rec
			j.Command = shell.Dataless(rec.Command)
			j.CommandRaw = j.Command
			judged = &j
		}
	}
	if !r.approved {
		// The invariants: what keeps the guarded agent from disarming or
		// rewriting its own warden. They run first, and no policy layer
		// can lift one.
		refusal := ""
		switch {
		case r.paneRuleHit(cwd, judged):
			refusal = paneRefusal
		case r.homeOpaqueHit(judged):
			refusal = homeOpaqueRefusal
		case r.floorHit(cwd, judged, daisugiGuard):
			refusal = daisugiRefusal
		case r.floorHit(cwd, judged, opencodeGuard):
			refusal = opencodeRefusal
		}
		if refusal == "" {
			refusal = r.hookConfigHit(p, cwd, judged)
		}
		if refusal == "" {
			refusal = r.treeWriteReason(r.safeSession(p.Value("session_id")), judged)
		}
		if refusal == "" && r.wardenChangeHit(judged) {
			refusal = wardenChangeRefusal
		}
		if refusal != "" {
			return hard(refusal)
		}
		// The state rule cuts the data itself: it asks whether the line
		// names a data dir of the whole line, and places the writes from
		// the cut one (security O45).
		if dir, hit := r.wardenStateHit(cwd, rec); hit {
			return hard(r.wardenStateRefusalFor(dir, cwd, rec))
		}
		// The policy: the rules in the layers in force (warden_policy).
		pol := r.callPolicy(p)
		if len(pol.strict) > 0 {
			return hard(pol.strict[0])
		}
		if rule, reason, hit := r.policyFirstHit(pol, cwd, judged); hit {
			d := hard(reason)
			d.Unknown = rule.decision == "ask"
			return d
		}
		// The unread rule runs last, after every other rule: its deny is
		// the one a host may turn into an ask. An operator verb in a line
		// the warden cannot read stays a hard deny.
		if r.unreadHit(judged) {
			d := hard(unreadRefusal)
			d.Unknown = !namesOperatorVerb(judged.Command)
			return d
		}
		// A write of daisugi's own that is no invariant: a write to the
		// owner's conversation memory. It runs after every deny, so its
		// ask never lifts one; a read of the memory passes.
		if r.pandoWriteHit(cwd, judged) {
			d := hard(pandoRefusal)
			d.Unknown = true
			return d
		}
	}
	if r.markAfterHard {
		markHardRulesPassed()
	}
	if dl, ok := env.deadline(); ok && r.wardenNow() > dl {
		d := r.deny(deadlineReason(dl))
		d.ToolName = toolName
		if rec != nil {
			d.StepType = rec.StepType
			d.Detail = rec.Command
			if d.Detail == "" {
				d.Detail = rec.Path
			}
		}
		return d
	}
	if rec == nil {
		d := r.deny("unrecognized tool " + pyjson.Repr(toolName) +
			" — not in the warden's classification map, denied by default")
		d.ToolName = toolName
		return d
	}
	// _decide works the workspace out before it calls evaluate_record, so
	// a path error there comes first.
	projectDir, set := r.env["CLAUDE_PROJECT_DIR"]
	root := r.workspaceRoot(p.Value("cwd"), projectDir, set)
	var callCwd *string
	if c, ok := p.Value("cwd").(string); ok {
		callCwd = &c
	}
	d := r.evaluateRecord(rec, env, root, callCwd)
	if !d.WouldDeny && rec.StepType == "mcp" && rec.MCPServer == spawn.Server && rec.MCPTool == spawn.Name {
		d = r.decideSpawnCall(p, rec, d, env, root, callCwd)
	}
	return d
}

// evaluateRecord is warden.evaluate_record with its tier.
func (r *runner) evaluateRecord(rec *record, env *envelope, root *workspace, callCwd *string) *decision {
	defer r.enter()()
	detail := rec.Command
	if detail == "" {
		detail = rec.Path
	}
	if detail == "" {
		detail = rec.URL
	}
	planID := "plan_" + randomHex(4)
	var vs []violation
	var ok, late bool
	if exc := catch(func() {
		// _records_to_steps validates the step model before verify runs.
		rec.stepFieldCheck()
		r.dialectBase = verify.DialectBase(callCwd)
		vs, ok, late = r.verifyWithDeadline(rec, env)
	}); exc != nil {
		// _evaluate_record's fail-closed except.
		d := r.deny(r.internalError(exc.Msg))
		d.ToolName, d.StepType, d.Detail = rec.ToolName, rec.StepType, detail
		d.Tier = r.tier(rec, d, root, callCwd)
		return d
	}
	if late {
		// warden._verify_with_timeout's TimeoutError, as _evaluate_record
		// words it: a deny with no clause behind it, so permanent.
		d := r.deny(r.internalError("verifier exceeded the warden's inner time budget (" +
			pyjson.FloatRepr(r.verifyTimeoutS) + "s)"))
		d.ToolName, d.StepType, d.Detail = rec.ToolName, rec.StepType, detail
		d.Tier = r.tier(rec, d, root, callCwd)
		return d
	}
	var d *decision
	defer func() {
		if d != nil {
			d.WordAudit = r.wordAudit
			d.FenceEnforced = r.fenceEnforced
		}
	}()
	if ok {
		d = &decision{Allow: true, WouldDeny: false, Reason: "verified in envelope"}
	} else {
		parts := make([]string, len(vs))
		for i, v := range vs {
			parts[i] = v.Stage + ": " + v.Message
		}
		summary := strings.Join(parts, "; ")
		if summary == "" {
			summary = "verification failed"
		}
		d = r.deny(summary)
		d.Violations = vs
		d.Unknown = envelopeMiss(vs)
	}
	d.ToolName, d.StepType, d.Detail = rec.ToolName, rec.StepType, detail
	d.EnvelopeID, d.PlanID = env.ID, planID
	d.ElapsedMS = r.elapsedMS()
	d.Tier = r.tier(rec, d, root, callCwd)
	return d
}

// tier is warden._tier: an allow is silent, a deny with no violation behind
// it is permanent, and any other deny takes the tier of the call's effect
// class. Any error is permanent.
func (r *runner) tier(rec *record, d *decision, root *workspace, callCwd *string) (t string) {
	defer r.enter()()
	if exc := catch(func() {
		switch {
		case !d.WouldDeny:
			t = tierSilent
		case len(d.Violations) == 0:
			t = tierPermanent
		default:
			t = tierFor(r.effectClass(rec, root, callCwd))
		}
	}); exc != nil {
		t = tierPermanent
	}
	return t
}

var harnessByFmt = map[string]string{
	"claude": "claude-code", "codex": "codex", "hermes": "hermes", "openclaw": "openclaw", "pi": "pi",
}

func harnessOf(f string) string {
	if h, ok := harnessByFmt[f]; ok {
		return h
	}
	return f
}

// decide is warden.warden_and_contract up to its writes: it returns every
// line to write and the host outcome, and writes nothing.
func (r *runner) decide(stdin []byte) *plan {
	defer r.enter()()
	// warden_and_contract calls _warden_and_contract: one more frame.
	defer r.enter()()
	pl := &plan{}
	if r.isDisarmed() {
		d := &decision{Allow: true, Reason: "warden disarmed by operator (marker file present)",
			ElapsedMS: r.elapsedMS(), Tier: tierPermanent}
		pl.audit(r, "no-session", d, nil, nil)
		pl.result = outcome(d, r.fmt)
		return pl
	}
	// raw.decode("utf-8", "replace"), then json.loads when the text is
	// not blank; any error leaves no payload.
	var payload any
	tooBig := len(stdin) > MaxPayloadBytes
	text := ""
	if !tooBig {
		text = pystr.DecodeReplace(stdin)
	}
	if pyStrip(text) != "" {
		if v, err := pyjson.Loads(text); err == nil {
			payload = v
		}
	}
	p, isObj := payload.(*pyjson.Object)
	var payloadSession any
	if isObj {
		payloadSession = p.Value("session_id")
	}
	// The policy layers in force for this call: read once, used by every
	// record of it, and named on its audit line.
	r.policy = r.readPolicy(p, isObj)
	defer func() { r.policy = nil }()
	// The payload's session id is recorded but never selects an envelope:
	// pinned, the pin's own envelope or none; unpinned, default.
	var sessionID any = payloadSession
	var pin any
	if r.session != nil && *r.session != "" {
		sessionID = *r.session
		pin = *r.session
	}
	// The rules read str(payload.get("cwd") or "").
	cwd := ""
	if isObj {
		cwd = pyStrOr(p.Value("cwd"))
	}
	canAsk := hostCanAsk(r.fmt, r.claudeAsk, p, isObj)
	why := r.residentRefusal(p, isObj)
	var env *envelope
	var refusal string
	if why == "" {
		env, refusal = r.loadEnvelopeChecked(pin)
	}
	var d *decision
	switch {
	case why != "":
		// Denied in every mode: the server makes the writes, so it must
		// not make them where the caller points (FN-R-21).
		d = &decision{Allow: false, WouldDeny: true, Reason: why, ElapsedMS: r.elapsedMS(), Tier: tierPermanent}
	case env == nil && refusal != "":
		// A refusal is not an absence: say which file, and the fix (GR-R-8).
		d = r.deny("the warden refused its envelope state: " + refusal)
	case env == nil:
		d = r.deny("no envelope registered for this session — run `daisugi warden register <envelope.json>` to authorize it, or `daisugi warden disarm` to switch the warden off")
		// Security O36: the standing rules deny in every mode,
		// with or without an envelope. Judge the call against an envelope
		// that permits nothing, and keep only a standing-rule refusal; any
		// other call keeps the no-envelope answer above.
		if !tooBig && payload != nil && isObj {
			if none := noEnvelope(); none != nil {
				if s := r.evaluateCall(p, none, cwd); asks(s, canAsk) {
					d = hostAsk(s)
				} else if s.PaneRule && s.WouldDeny {
					d = r.standingOnce(p, s, none, cwd)
				}
			}
		}
	case tooBig:
		d = r.deny(fmt.Sprintf("hook payload is larger than %d bytes; the warden does not read it", MaxPayloadBytes))
	case payload == nil:
		d = r.deny("hook payload was not parseable JSON")
	case !isObj:
		d = r.deny("hook payload is not a JSON object")
	default:
		d = r.evaluateCall(p, env, cwd)
		if asks(d, canAsk) {
			d = hostAsk(d)
		} else if d.PaneRule && d.WouldDeny {
			d = r.standingOnce(p, d, env, cwd)
		}
		if r.ask && r.mode == "enforce" && d.WouldDeny && !d.PaneRule && !d.HostAsk {
			d = r.maybeAsk(p, d, sessionID)
			if d.Allow && d.UpdatedInput != nil {
				d = r.recheckEdit(p, d, env, cwd)
			}
		}
		if !d.Ask {
			d = r.maybeGraft(p, d, env, sessionID)
		}
	}
	if r.narrow != nil && !d.WouldDeny {
		d = r.narrowed(p, isObj, d, cwd)
	}
	sid := r.safeSession(sessionID)
	join := pyjson.NewObject()
	if isObj {
		join = joinOf(p)
	}
	pl.audit(r, sid, d, payloadSession, join)
	if isObj {
		pl.tree(r, sid, p, d)
		if r.checkpoints && d.Allow {
			pl.checkpoint = r.dueCheckpoint(p, sessionID)
		}
		if r.captures != nil && d.Allow {
			// hook.record_call, best-effort: an error writes nothing.
			_ = catch(func() {
				if rec, ok := r.payloadToRecord(p, r.fmt); ok {
					pl.capture(r, rec)
				}
			})
		}
		pl.state(r, sid, p, d)
	}
	pl.result = outcome(d, r.fmt)
	pl.mustLog = r.mode == "enforce" && d.Allow
	return pl
}

// residentRefusal is warden._resident_refusal: why a resident call is denied
// before it is checked, or "".
func (r *runner) residentRefusal(p *pyjson.Object, isObj bool) string {
	if !r.resident {
		return ""
	}
	if r.session != nil && *r.session != "" && !fenceruns.SessionOK(*r.session) {
		return fenceruns.SessionRefusal
	}
	if !isObj {
		return ""
	}
	if sid := p.Value("session_id"); sid != nil {
		if s, ok := sid.(string); !ok || !fenceruns.SessionOK(s) {
			return fenceruns.SessionRefusal
		}
	}
	if r.checkpoints && r.caller.Workspace != "" {
		// A fenced session (FN-R-36): the server would run git on config
		// the agent writes, so it takes no checkpoint at all.
		return fenceruns.FencedCheckpointRefusal
	}
	cwd := p.Value("cwd")
	if r.checkpoints && pyjson.Truthy(cwd) {
		if r.caller.Workspace == "" {
			return fenceruns.NoWorkspaceRefusal
		}
		c, ok := cwd.(string)
		if !ok || strings.ContainsRune(c, 0) || !strings.HasPrefix(c, "/") || !fenceruns.Inside(c, r.caller.Workspace) {
			return fenceruns.OutsideRefusal
		}
		if why := fenceruns.GitDirRefusalFor(r.caller.Workspace); why != "" {
			return why
		}
	}
	return ""
}

func (r *runner) isDisarmed() bool {
	fd, ok := statefile.Open(pathStr(r.root), nil, "DISARMED", -1)
	if ok {
		syscall.Close(fd)
	}
	return ok
}

// outcome is warden._outcome, with print()'s trailing newline.
func outcome(d *decision, f string) Result {
	out, errText, code := outcomeText(d, f)
	line := func(s string) string {
		if s == "" {
			return ""
		}
		// sys.stderr writes a lone surrogate as a backslash escape.
		return pystr.BackslashReplace(s) + "\n"
	}
	return Result{Stdout: line(out), Stderr: line(errText), Exit: code, OutStdout: out, OutStderr: errText}
}

// outcomeText is warden._outcome: the stdout and stderr text and the exit
// code, before they are printed.
func outcomeText(d *decision, f string) (stdout, stderr string, exit int) {
	denyNow := !d.Allow
	if d.HostAsk && f == "claude" {
		// Claude Code's PreToolUse ask: its own prompt, with the reason.
		// Any other format reads HostAsk as the deny it also is.
		body := kv("hookSpecificOutput", kv(
			"hookEventName", "PreToolUse",
			"permissionDecision", "ask",
			"permissionDecisionReason", d.Reason))
		return pyjson.Dumps(body, true), "", 0
	}
	edited := pyjson.Truthy(d.UpdatedInput)
	noChannel := ". The operator edit cannot be carried on the " + pyjson.Repr(f) +
		" format. It has no updatedInput channel. Denied fail-closed rather than running the original input"
	switch f {
	case "claude", "pi", "opencode":
		if denyNow {
			return "", "openDaisugi warden: DENIED — " + d.Reason, 2
		}
		if edited {
			if f == "claude" {
				// The operator edited the call before allowing it.
				body := kv("hookSpecificOutput", kv(
					"hookEventName", "PreToolUse",
					"permissionDecision", "allow",
					"permissionDecisionReason", d.Reason,
					"updatedInput", d.UpdatedInput))
				return pyjson.Dumps(body, true), "", 0
			}
			return "", "openDaisugi warden: DENIED: " + d.Reason + noChannel + ".", 2
		}
		return stdoutFor(f, false, ""), "", 0
	case "hermes", "openclaw":
		if edited {
			return stdoutFor(f, true, d.Reason+noChannel), "", 0
		}
		return stdoutFor(f, denyNow, d.Reason), "", 0
	}
	return "", "openDaisugi warden: DENIED: unknown host format " + pyjson.Repr(f) +
		". Use --format claude, pi, opencode, hermes, or openclaw.", 2
}

// stdoutFor is hook.stdout_for_format.
func stdoutFor(f string, block bool, reason string) string {
	switch f {
	case "hermes":
		if block {
			return pyjson.Dumps(kv("decision", "block", "action", "block", "reason", reason), true)
		}
		return "{}"
	case "openclaw":
		if block {
			return pyjson.Dumps(kv("block", true, "blockReason", reason), true)
		}
		return "{}"
	}
	return `{"continue": true}`
}

// noEnvelopeText is an envelope that permits nothing: what a session with
// no envelope is judged against for the standing rules.
const noEnvelopeText = `{"id": "no-envelope", "generated_by": "warden", "task": "no envelope registered", "permissions": {}}`

// noEnvelope parses noEnvelopeText, or nil when it does not validate (a
// test pins that it does).
func noEnvelope() (env *envelope) {
	if exc := catch(func() { env = parseEnvelopeText(noEnvelopeText) }); exc != nil {
		return nil
	}
	return env
}
