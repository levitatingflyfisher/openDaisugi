package job

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/internal/dagcompile"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/supervise"
	"daisugi-verify/internal/tracejournal"
)

// Run a job: its steps in graph order, the record, and the trace.
//
//   - A script step becomes a ShellStep. Every script step is verified
//     against the job's envelope before anything runs, and each one again
//     as it runs under the supervisor, from the job folder.
//   - An llm step is one model call per input (or per foreach file). The
//     answer is checked against the step's schema and written to its
//     output.
//   - A human step stops what depends on it. The run ends as waiting with
//     the question in runs/<run id>/waiting.json; AnswerJob goes on.
//   - A failed or waiting step blocks only the steps that depend on it.
//
// A dry run runs the scripts (with --dry-run where a step says the
// program takes it, not at all where it says skip) and makes no model
// call: an llm step's output is taken from a stand-in, a file already at
// the output's place.
//
// The record of a run is runs/<run id>/run.json. The inputs and outputs
// of each llm step are kept by content hash in runs/blobs/ so a later
// promotion can replay them. The journal gets one trace per run, with
// hashes and statuses only.

const (
	runsName    = "runs"
	blobsName   = "blobs"
	recordName  = "run.json"
	WaitingName = "waiting.json"

	// The most input text one model call is given.
	maxInputBytes = 4 * 1024 * 1024
	// How much of a script's output the supervisor is handed back.
	maxOutputBytes = 64 * 1024
)

// A step in one of these states lets the steps after it run.
var done = []string{"ok", "skipped", "stand-in", "answered"}

// A step in one of these states is not looked at again when a run goes on.
var settled = append(append([]string{}, done...), "failed", "rejected", "waiting")

var runIDRe = regexp.MustCompile(`^[0-9]{4,}$`)

// CallError is a failed model call: the class the oracle's exception has,
// and its text.
type CallError struct{ Class, Msg string }

func (e *CallError) Error() string { return e.Msg }

// ModelCall is model_call(model, prompt, tools): the model's answer as
// text.
type ModelCall func(model, prompt string, tools []string) (string, error)

// Options is what a run needs from its caller. Approval is the
// supervisor's approval strategy. DataDir holds the journal; "" writes no
// trace. Origin is a fenced caller's origin and Executors its fenced
// executors: both carry through to every script step and to the trace.
// IsLocal is the trace check's question. SelfImprove is the config setting;
// when false, a run never looks at promotion.
type Options struct {
	ModelCall    ModelCall
	DefaultModel string
	Approval     supervise.Approver
	DataDir      string
	Origin       *pyjson.Object
	Executors    map[string]supervise.Executor
	IsLocal      func(model string) bool
	// ToolRefusal is why the caller's model client cannot give a step
	// its tools, or ""; nil asks nothing (a caller's own ModelCall is
	// handed the tools).
	ToolRefusal func(model string, tools []string) string
	SelfImprove bool
	MetaDir     string
	// DAGCompile, when non-nil, delegates near-repeat llm steps to the
	// unified dagcompile engine (CPU-ARC parameterized script synthesis
	// with sandbox + held-out variant verification).
	DAGCompile *dagcompile.CompileOptions
	// Environ is the environment a script step runs in; nil is this
	// process's.
	Environ []string
	// Profiles is the agent profiles (--profile then --fallback-profiles)
	// a step that names neither model nor profiles runs on; empty keeps
	// the configured model.
	Profiles []string
	// ResolveProfile is a profile ready to call, or why not. A step with
	// profiles and no ResolveProfile has every profile passed over.
	ResolveProfile func(name string) (*Target, string)
}

// Target is profiles.Target: a profile ready to take a step, its wire
// and model, whether its requests stay on this machine, and its call.
type Target struct {
	Name, Wire, Model string
	Local             bool
	Call              func(prompt string, tools []string) (string, error)
}

// SearchWire is the wire that gives a step the search tool.
const SearchWire = "claude-code"

// PassOver is profiles.pass_over: why a resolved profile cannot take this
// step, or "".
func PassOver(t *Target, captured bool, tools []string) string {
	if captured && !t.Local {
		return fmt.Sprintf("the inputs come from captured sessions and profile %s is not local", t.Name)
	}
	if len(tools) > 0 && t.Wire != SearchWire {
		return fmt.Sprintf("the search tool needs the claude-code wire; profile %s uses %s", t.Name, t.Wire)
	}
	return ""
}

// RunResult is what a run came to. Status is succeeded, failed, waiting
// or rejected for a run that has a record, and invalid or refused (with
// Problems) for one that never started. Err is a failure of the journal.
type RunResult struct {
	Status   string
	ID       string
	Job      string
	Date     string
	DryRun   bool
	Steps    []any
	TraceID  string
	Problems []string
	Improve  *ImproveReport
	Err      error
}

// --- small helpers ---------------------------------------------------------

func hex8() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }

func sha256Bytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hashJSON(v any) string { return sha256Bytes([]byte(pyjson.Canonical(v))) }

// sorted is v with every mapping's keys in order (sort_keys=True).
func sorted(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = sorted(e)
		}
		return out
	case *pyjson.Object:
		keys := append([]string{}, x.Keys()...)
		sort.Strings(keys)
		out := pyjson.NewObjectCap(len(keys))
		for _, k := range keys {
			out.Set(k, sorted(x.Value(k)))
		}
		return out
	}
	return v
}

// Canonical is the text an llm step's output file holds.
func Canonical(v any) string { return pyjson.DumpsIndent(sorted(v), 1, false) + "\n" }

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o666); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeJSON(path string, v any) error { return writeFile(path, []byte(Canonical(v))) }

func obj() *pyjson.Object { return pyjson.NewObject() }

func pyInt(n int) pyjson.Int { return pyjson.Int{Text: strconv.Itoa(n)} }

func text(o *pyjson.Object, key string) string {
	s, _ := o.Value(key).(string)
	return s
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func since(start time.Time) float64 {
	return pyjson.Round(float64(time.Since(start).Nanoseconds())/1e6, 1)
}

// hashFiles is each file's path and SHA-256, and one hash over them all.
// In the one hash the run's date reads as {date}, so the same files on
// another night give the same hash.
func hashFiles(jobDir string, paths []string, date string) ([]any, string) {
	rows := make([]any, len(paths))
	pairs := make([]any, len(paths))
	for i, p := range paths {
		raw, _ := os.ReadFile(filepath.Join(jobDir, p))
		digest := sha256Bytes(raw)
		rows[i] = obj().Set("path", p).Set("sha256", digest)
		pairs[i] = []any{strings.ReplaceAll(p, date, "{date}"), digest}
	}
	return rows, hashJSON(pairs)
}

// ParseAnswer is a model's answer as JSON. A code fence around it is
// taken off.
var answerFence = regexp.MustCompile("(?s)```[A-Za-z0-9_-]*\n(.*?)\n```")

// ParseAnswer reads a model's answer as JSON: the whole text, else the
// first code fence in it, else the span from its first { to its last }, so
// prose a model puts around the JSON is left out.
func ParseAnswer(answer string) (any, string) {
	body := pystr.Strip(answer)
	tries := []string{body}
	if m := answerFence.FindStringSubmatch(body); m != nil {
		tries = append(tries, m[1])
	}
	if start, end := strings.Index(body, "{"), strings.LastIndex(body, "}"); start >= 0 && start < end {
		tries = append(tries, body[start:end+1])
	}
	for _, t := range tries {
		if v, err := pyjson.Loads(t); err == nil {
			return v, ""
		}
	}
	return nil, "not JSON"
}

// jobShell runs one script step from the job folder, with its output
// sent to a log file in the run's folder. The whole process group is
// ended on a timeout.
type jobShell struct {
	cwd, log string
	environ  []string
}

func (s jobShell) Run(step *pyjson.Object, timeoutS, maxOut int) (supervise.ExecResult, error) {
	if err := os.MkdirAll(filepath.Dir(s.log), 0o777); err != nil {
		return supervise.ExecResult{}, err
	}
	start := time.Now()
	out, err := os.OpenFile(s.log, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return supervise.ExecResult{}, err
	}
	cmd := exec.Command("/bin/sh", "-c", text(step, "command"))
	cmd.Dir = s.cwd
	cmd.Env = s.environ
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		out.Close()
		return supervise.ExecResult{}, err
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	timedOut := false
	select {
	case <-waited:
	case <-time.After(time.Duration(timeoutS) * time.Second):
		timedOut = true
		for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
			if err := syscall.Kill(-cmd.Process.Pid, sig); err != nil {
				<-waited
				break
			}
			ended := false
			select {
			case <-waited:
				ended = true
			case <-time.After(2 * time.Second):
			}
			if ended {
				break
			}
			if sig == syscall.SIGKILL {
				<-waited
			}
		}
	}
	out.Close()
	rc := -1
	if st := cmd.ProcessState; st != nil {
		rc = st.ExitCode()
		if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			rc = -int(ws.Signal())
		}
	}
	raw, _ := os.ReadFile(s.log)
	if keep := min(maxOut, maxOutputBytes); len(raw) > keep {
		raw = raw[len(raw)-keep:]
	}
	return supervise.ExecResult{RC: rc, Stdout: pystr.DecodeReplace(raw),
		DurationMs: float64(time.Since(start).Nanoseconds()) / 1e6, TimedOut: timedOut}, nil
}

// --- the run ---------------------------------------------------------------

// run is a run in progress.
type run struct {
	job    *Job
	env    *Envelope
	opts   *Options
	record *pyjson.Object
	dir    string
	// shellSteps are the script steps run since the record was last
	// finished; verification is the whole-plan check, kept for the trace.
	shellSteps   []Command
	verification *pyjson.Object
	err          error
}

func (r *run) date() string { return text(r.record, "date") }

func (r *run) dry() bool { return r.record.Value("dry_run") == true }

func (r *run) steps() []any { return list(r.record.Value("steps")) }

func (r *run) entry(id string) *pyjson.Object {
	for _, e := range r.steps() {
		if o, _ := e.(*pyjson.Object); o != nil && o.Value("step") == id {
			return o
		}
	}
	return nil
}

func (r *run) put(entry *pyjson.Object) {
	steps := r.steps()
	for i, e := range steps {
		if o, _ := e.(*pyjson.Object); o != nil && o.Value("step") == entry.Value("step") {
			steps[i] = entry
			return
		}
	}
	r.record.Set("steps", append(steps, entry))
}

func status(e *pyjson.Object) string {
	if e == nil {
		return ""
	}
	return text(e, "status")
}

// RunsDir is the job's runs folder.
func RunsDir(jobDir string) string { return filepath.Join(jobDir, runsName) }

func newRunDir(jobDir string) (string, error) {
	base := RunsDir(jobDir)
	if err := os.MkdirAll(base, 0o777); err != nil {
		return "", err
	}
	for {
		highest := 0
		entries, _ := os.ReadDir(base)
		for _, e := range entries {
			if runIDRe.MatchString(e.Name()) {
				if n, err := strconv.Atoi(e.Name()); err == nil && n > highest {
					highest = n
				}
			}
		}
		path := filepath.Join(base, fmt.Sprintf("%04d", highest+1))
		err := os.Mkdir(path, 0o777)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
}

// jobOrigin is the origin a job's trace carries: the caller's own (a
// fenced pane's mark stays as it is), or fenced: false for this box's own
// work, with the job's name.
func jobOrigin(job string, origin *pyjson.Object) *pyjson.Object {
	base := obj()
	if origin != nil {
		for _, k := range origin.Keys() {
			base.Set(k, origin.Value(k))
		}
	} else {
		base.Set("fenced", false)
	}
	return base.Set("job", job)
}

// startRun makes the run's folder and its empty record. extra is added
// to the record, key by key.
func startRun(job *Job, env *Envelope, opts *Options, date string, dry bool, extra *pyjson.Object) (*run, error) {
	path, err := newRunDir(job.Dir)
	if err != nil {
		return nil, err
	}
	record := obj().Set("id", filepath.Base(path)).Set("job", job.Name).Set("date", date).Set("dry_run", dry).
		Set("status", "running").Set("started_at", now()).Set("ended_at", nil).
		Set("origin", jobOrigin(job.Name, opts.Origin)).Set("trace_id", nil).Set("steps", []any{})
	for _, k := range extra.Keys() {
		record.Set(k, extra.Value(k))
	}
	return &run{job: job, env: env, opts: opts, record: record, dir: path}, nil
}

func invalid(status string, problems ...string) *RunResult {
	return &RunResult{Status: status, Problems: problems}
}

// RunJob runs the job in jobDir for date (today when ""). from is the
// step to start at, or "".
func RunJob(jobDir, date string, dry bool, from string, opts *Options) *RunResult {
	var d, f *string
	if date != "" {
		d = &date
	}
	if from != "" {
		f = &from
	}
	return RunJobAt(jobDir, d, dry, f, opts)
}

// RunJobAt is RunJob with a date and a first step that may be given as
// empty text, which the oracle refuses: nil is "not given".
func RunJobAt(jobDir string, dateArg *string, dry bool, from *string, opts *Options) *RunResult {
	if opts == nil {
		opts = &Options{}
	}
	date := time.Now().Format("2006-01-02")
	if dateArg != nil {
		date = *dateArg
	}
	if !ValidDate(date) {
		return invalid("invalid", "the date must be YYYY-MM-DD or YYYY-MM-DD-suffix, not "+pystr.Repr(date))
	}
	if problems := ValidateJob(jobDir, false); len(problems) > 0 {
		return invalid("invalid", problems...)
	}
	job, _ := LoadJob(jobDir)
	env, bad := ReadEnvelope(jobDir)
	if job == nil || env == nil {
		return invalid("invalid", bad)
	}
	extra := obj().Set("from", nil)
	if from != nil {
		if job.Step(*from) == nil {
			return invalid("invalid", "--from names no step: "+*from)
		}
		extra.Set("from", *from)
	}
	if len(opts.Profiles) > 0 {
		names := make([]any, len(opts.Profiles))
		for i, n := range opts.Profiles {
			names[i] = n
		}
		extra.Set("profiles", names)
	}
	r, err := startRun(job, env, opts, date, dry, extra)
	if err != nil {
		return &RunResult{Status: "invalid", Err: err}
	}
	return r.goOn()
}

// goOn verifies what has not run, runs it, and finishes the run.
func (r *run) goOn() *RunResult {
	if rejected := r.verifyAll(); len(rejected) > 0 {
		for _, e := range rejected {
			r.put(e)
		}
	} else {
		r.advance()
	}
	return thenImprove(r, FinishRun(r))
}

// AnswerJob answers a waiting human step and goes on with the run. The
// answer is the content of file, or {"answer": "yes"} with yes.
func AnswerJob(jobDir, runID, stepID, file string, yes bool, opts *Options) *RunResult {
	if opts == nil {
		opts = &Options{}
	}
	if (file == "") == !yes {
		return invalid("refused", "give the answer as a file, or say yes: one of the two")
	}
	path := filepath.Join(RunsDir(jobDir), runID)
	noRun := invalid("refused", "no run "+runID)
	if !runIDRe.MatchString(runID) || !isFile(filepath.Join(path, recordName)) {
		return noRun
	}
	if problems := ValidateJob(jobDir, false); len(problems) > 0 {
		return invalid("invalid", problems...)
	}
	job, _ := LoadJob(jobDir)
	env, bad := ReadEnvelope(jobDir)
	if job == nil || env == nil {
		return invalid("invalid", bad)
	}
	record := readRecord(filepath.Join(path, recordName))
	if record == nil {
		return noRun
	}
	if names, ok := record.Value("profiles").([]any); ok {
		// A run goes on with the profiles it started with.
		o := *opts
		o.Profiles = make([]string, len(names))
		for i, n := range names {
			o.Profiles[i] = fmt.Sprint(n)
		}
		opts = &o
	}
	r := &run{job: job, env: env, opts: opts, record: record, dir: path}
	entry, step := r.entry(stepID), job.Step(stepID)
	if entry == nil || step == nil || status(entry) != "waiting" {
		return invalid("refused", fmt.Sprintf("step %s of run %s is not waiting", stepID, runID))
	}
	var data []byte
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return invalid("refused", fmt.Sprintf("the answer file %s cannot be read", file))
		}
		data = raw
	} else {
		data = []byte(Canonical(obj().Set("answer", "yes")))
	}
	target := filepath.Join(jobDir, Fill(step.Outputs[0], r.date(), "", ""))
	if err := os.MkdirAll(filepath.Dir(target), 0o777); err == nil {
		err = os.WriteFile(target, data, 0o666)
		r.err = err
	} else {
		r.err = err
	}
	entry.Set("status", "answered").Set("output_hash", sha256Bytes(data))
	return r.goOn()
}

func readRecord(path string) *pyjson.Object {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	v, err := pyjson.Loads(string(raw))
	if err != nil {
		return nil
	}
	o, _ := v.(*pyjson.Object)
	return o
}

// verifyAll verifies every script step that has not run yet against the
// envelope, before any of them runs. It returns one rejected entry per
// refused step. The whole-plan result is kept for the trace.
func (r *run) verifyAll() []*pyjson.Object {
	var rejected []*pyjson.Object
	var checked []Command
	for _, step := range StepOrder(r.job) {
		if step.Kind != "script" || in(settled, status(r.entry(step.ID))) {
			continue
		}
		command := ScriptCommand(step, r.date(), "item", "item", r.dry())
		checked = append(checked, Command{step.ID, command})
		if why := StepRefusal(r.job, step, r.env, command); why != "" {
			rejected = append(rejected, entry(step, "rejected").Set("reason", why))
		}
	}
	if p, _ := plan(r.job, r.env, checked); p != nil && p.verification != nil {
		r.verification = p.verification
	}
	return rejected
}

func entry(step *Step, status string) *pyjson.Object {
	return obj().Set("step", step.ID).Set("kind", step.Kind).Set("status", status).Set("input_hash", nil).
		Set("output_hash", nil).Set("exit", nil).Set("validation", nil).Set("duration_ms", 0.0)
}

// advance takes each step in graph order once. A step whose dependencies
// are not all done is blocked, and looked at again if the run goes on.
func (r *run) advance() {
	steps := StepOrder(r.job)
	beforeFrom := map[string]bool{}
	if start := text(r.record, "from"); start != "" {
		for _, step := range steps {
			if step.ID == start {
				break
			}
			beforeFrom[step.ID] = true
		}
	}
	for _, step := range steps {
		if in(settled, status(r.entry(step.ID))) {
			continue
		}
		if beforeFrom[step.ID] {
			r.put(entry(step, "skipped").Set("reason", "before --from"))
			continue
		}
		ready := true
		for _, d := range step.DependsOn {
			ready = ready && in(done, status(r.entry(d)))
		}
		if !ready {
			r.put(entry(step, "blocked"))
			continue
		}
		r.put(r.runStep(step))
		r.save()
	}
}

// holdsSomething reports a `when` file that holds something: it exists
// and is not empty, and when it is JSON, it is not an empty list or
// mapping.
func holdsSomething(path string) bool {
	raw, ok := readText(path)
	body := pystr.Strip(raw)
	if !ok || body == "" {
		return false
	}
	v, err := pyjson.Loads(body)
	if err != nil {
		return true
	}
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case *pyjson.Object:
		return x.Len() > 0
	}
	return true
}

func weekday(date string) string {
	t, _ := time.Parse("2006-01-02", date[:10])
	return Days[(int(t.Weekday())+6)%7]
}

// stem is Path(f).stem: the name without its last suffix.
func stem(f string) string {
	name := filepath.Base(f)
	if i := strings.LastIndex(name, "."); i > 0 && i < len(name)-1 {
		return name[:i]
	}
	return name
}

func (r *run) runStep(step *Step) *pyjson.Object {
	dayName := weekday(r.date())
	if len(step.Days) > 0 && !in(step.Days, dayName) {
		return entry(step, "skipped").Set("reason", "does not run on "+dayName)
	}
	if step.When != "" {
		rel := Fill(step.When, r.date(), "", "")
		if !holdsSomething(within(r.job.Dir, rel)) {
			return entry(step, "skipped").Set("reason", "nothing in "+rel)
		}
	}
	if step.Kind == "human" {
		return entry(step, "waiting")
	}
	if step.Foreach == "" {
		return r.runItem(step, "", "")
	}
	pattern := Fill(step.Foreach, r.date(), "", "")
	var items []*pyjson.Object
	for _, f := range FilesOf(r.job.Dir, pattern) {
		if st, err := os.Stat(filepath.Join(r.job.Dir, f)); err != nil || st.Size() == 0 {
			continue
		}
		item := r.runItem(step, stem(f), f)
		item.Set("item", stem(f)).Set("file", f)
		items = append(items, item)
		r.save()
	}
	return fold(step, items)
}

// fold is one entry for a foreach step, from its items.
func fold(step *Step, items []*pyjson.Object) *pyjson.Object {
	has := map[string]bool{}
	durations := make([]float64, len(items))
	ins, outs, all := make([]any, len(items)), make([]any, len(items)), make([]any, len(items))
	for i, it := range items {
		has[status(it)] = true
		durations[i], _ = floatOf(it.Value("duration_ms"))
		ins[i], outs[i], all[i] = it.Value("input_hash"), it.Value("output_hash"), it
	}
	state := "skipped"
	switch {
	case has["failed"] || has["rejected"]:
		state = "failed"
	case has["ok"]:
		state = "ok"
	case has["stand-in"]:
		state = "stand-in"
	}
	e := entry(step, state).Set("duration_ms", pyjson.Round(pyjson.SumFloats(durations), 1)).
		Set("input_hash", hashJSON(ins)).Set("output_hash", hashJSON(outs)).Set("items", all)
	if len(items) == 0 {
		e.Set("reason", "no file to work on")
	}
	for _, it := range items {
		it.Delete("step")
		it.Delete("kind")
	}
	return e
}

func (r *run) runItem(step *Step, stem, file string) *pyjson.Object {
	started := time.Now()
	var e *pyjson.Object
	if step.Kind == "script" {
		e = r.runScript(step, stem, file, false)
		if n, ok := e.Value("exit").(pyjson.Int); ok && step.Redo != "" && !r.dry() {
			if rc, err := strconv.Atoi(n.Text); err == nil && rc > 0 {
				e = r.redoAndAgain(step, e)
			}
		}
	} else {
		e = runLLM(r, step, stem, file, step.Captured, "")
	}
	return e.Set("duration_ms", since(started))
}

func (r *run) outputs(step *Step, stem string) []string {
	out := make([]string, len(step.Outputs))
	for i, o := range step.Outputs {
		out[i] = Fill(o, r.date(), stem, "")
	}
	return out
}

func missingOutput(jobDir string, outputs []string) string {
	for _, out := range outputs {
		target := filepath.Join(jobDir, out)
		if strings.HasSuffix(out, "/") {
			if !isDir(target) {
				return out
			}
		} else if _, err := os.Stat(target); err != nil {
			return out
		}
	}
	return ""
}

func (r *run) inputFiles(step *Step, stem, file string) []string {
	var found []string
	if file != "" {
		found = append(found, file)
	}
	for _, pattern := range step.Inputs {
		for _, f := range FilesOf(r.job.Dir, Fill(pattern, r.date(), stem, "")) {
			if !in(found, f) {
				found = append(found, f)
			}
		}
	}
	return found
}

func (r *run) outputFiles(outputs []string) []string {
	var files []string
	for _, o := range outputs {
		files = append(files, FilesOf(r.job.Dir, o)...)
	}
	return files
}

// standIn is a step a dry run does not run: its outputs are taken as
// they lie.
func (r *run) standIn(step *Step, stem string) *pyjson.Object {
	outputs := r.outputs(step, stem)
	if len(outputs) > 0 && missingOutput(r.job.Dir, outputs) == "" {
		_, digest := hashFiles(r.job.Dir, r.outputFiles(outputs), r.date())
		return entry(step, "stand-in").Set("output_hash", digest).Set("reason", "dry run")
	}
	return entry(step, "skipped").Set("reason", "dry run, and no stand-in")
}

// runCommand verifies one command against the envelope and runs it under
// the supervisor. It returns the status (ok, failed or rejected), the
// exit code and a reason.
func runCommand(r *run, shellID, command, cwd, log string) (string, *int, string) {
	p, why := plan(r.job, r.env, []Command{{shellID, command}})
	if p != nil && !p.result.OK {
		return "rejected", nil, p.firstViolation()
	}
	if why != "" {
		return "rejected", nil, why
	}
	executors := r.opts.Executors
	if executors == nil {
		executors = map[string]supervise.Executor{"shell": jobShell{cwd: cwd, log: log, environ: r.opts.Environ}}
	}
	timeout := 30
	if n, ok := r.env.perm("max_execution_time_s").(pyjson.Int); ok {
		timeout, _ = strconv.Atoi(n.Text)
	}
	approval := r.opts.Approval
	if approval == nil {
		approval = supervise.Default{Getenv: func(k string) (string, bool) { return os.LookupEnv(k) }}
	}
	sup := &supervise.Supervisor{Executors: executors, Approval: approval, Z3TimeoutMs: 500,
		StepTimeoutS: timeout, MaxOutputBytes: maxOutputBytes}
	sess := sup.Run(p.plan, r.env.Dump, r.env.V, p.verification)
	if sess.Status == supervise.Rejected {
		for _, v := range list(sess.Verification.Value("violations")) {
			if o, _ := v.(*pyjson.Object); o != nil {
				return "rejected", nil, text(o, "message")
			}
		}
		return "rejected", nil, "not proven"
	}
	r.shellSteps = append(r.shellSteps, Command{shellID, command})
	if len(sess.Steps) == 0 {
		return "failed", nil, "the step did not run"
	}
	outcome := sess.Steps[0]
	if sess.Status == supervise.Succeeded {
		return "ok", outcome.RC, ""
	}
	denied := outcome.ApprovedBy != nil && *outcome.ApprovedBy == "denied"
	if denied {
		return "failed", nil, "not approved"
	}
	if outcome.RC == nil {
		return "failed", nil, "did not run"
	}
	return "failed", outcome.RC, fmt.Sprintf("exit %d", *outcome.RC)
}

const redoClose = "Answer again, fixing it, with only the JSON the schema asks for.\n"

// RedoNote is what a redone llm item is told after its prompt: the
// check's reasons, one a line, or that a check failed when there are none.
func RedoNote(reasons []string) string {
	if len(reasons) == 0 {
		return "\n\nA check failed on your last answer.\n" + redoClose
	}
	var b strings.Builder
	for _, r := range reasons {
		b.WriteString("- " + r + "\n")
	}
	return "\n\nA check failed on your last answer:\n" + b.String() + redoClose
}

// redoReasons is the redo mapping of a failed script's file: item stem to
// the reasons, in the file's order. ok is false when there is no file, no
// JSON, or no such mapping (then every item is redone).
func redoReasons(jobDir, rel string) (stems []string, reasons map[string][]string, ok bool) {
	if rel == "" {
		return nil, nil, false
	}
	raw, read := readText(filepath.Join(jobDir, rel))
	if !read {
		return nil, nil, false
	}
	doc, err := pyjson.Loads(raw)
	if err != nil {
		return nil, nil, false
	}
	o, _ := doc.(*pyjson.Object)
	if o == nil {
		return nil, nil, false
	}
	redo, _ := o.Value("redo").(*pyjson.Object)
	if redo == nil {
		return nil, nil, false
	}
	reasons = map[string][]string{}
	for _, stem := range redo.Keys() {
		got := []string{}
		for _, v := range list(redo.Value(stem)) {
			if t, isText := v.(string); isText {
				got = append(got, t)
			}
		}
		stems = append(stems, stem)
		reasons[stem] = got
	}
	return stems, reasons, true
}

// redoAndAgain: a script with on_fail exited non-zero. It runs the llm
// step again for the items named, then the script once more, and returns
// the script's entry: the second run's, with what was redone; or the
// first one as it was when there is nothing to redo.
func (r *run) redoAndAgain(step *Step, failedEntry *pyjson.Object) *pyjson.Object {
	target := r.job.Step(step.Redo)
	prior := r.entry(step.Redo)
	if target == nil || prior == nil {
		return failedEntry
	}
	stems, named, hasNamed := redoReasons(r.job.Dir, Fill(step.RedoFrom, r.date(), "", ""))
	type todo struct{ stem, file string }
	var work []todo
	beforeFrom := text(prior, "reason") == "before --from"
	if target.Foreach != "" {
		var done []todo
		if beforeFrom {
			// A rerun from a later step: the items are those whose output is
			// on disk from the run before.
			for _, f := range FilesOf(r.job.Dir, Fill(target.Foreach, r.date(), "", "")) {
				if missingOutput(r.job.Dir, r.outputs(target, stem(f))) == "" {
					done = append(done, todo{stem(f), f})
				}
			}
		} else {
			for _, it := range list(prior.Value("items")) {
				o, _ := it.(*pyjson.Object)
				if o == nil || status(o) != "ok" {
					continue
				}
				done = append(done, todo{text(o, "item"), text(o, "file")})
			}
		}
		for _, d := range done {
			if _, has := named[d.stem]; hasNamed && !has {
				continue
			}
			work = append(work, d)
		}
	} else if status(prior) == "ok" || (beforeFrom && missingOutput(r.job.Dir, r.outputs(target, "")) == "") {
		work = append(work, todo{"", ""})
	}
	if len(work) == 0 {
		return failedEntry.Set("not_redone", "no item of "+target.ID+" to redo")
	}
	items := []any{}
	done := []any{}
	for _, w := range work {
		var reasons []string
		if target.Foreach != "" {
			reasons = named[w.stem]
		} else {
			for _, s := range stems {
				reasons = append(reasons, named[s]...)
			}
		}
		started := time.Now()
		item := runLLM(r, target, w.stem, w.file, target.Captured, RedoNote(reasons))
		item.Set("duration_ms", since(started))
		item.Delete("step")
		item.Delete("kind")
		if target.Foreach != "" {
			item.Set("item", w.stem).Set("file", w.file)
			done = append(done, w.stem)
		}
		items = append(items, item)
		r.save()
	}
	e := r.runScript(step, "", "", true)
	e.Set("redone", obj().Set("step", target.ID).Set("items", done))
	return e.Set("redo_items", items)
}

func (r *run) runScript(step *Step, stem, file string, again bool) *pyjson.Object {
	if r.dry() && step.DryRun == "skip" {
		return r.standIn(step, stem)
	}
	jobDir := r.job.Dir
	_, inputHash := hashFiles(jobDir, r.inputFiles(step, stem, file), r.date())
	command := ScriptCommand(step, r.date(), stem, file, r.dry())
	name := step.ID
	if stem != "" {
		name = step.ID + "." + stem
	}
	if again {
		name += ".again"
	}
	outputs := r.outputs(step, stem)
	for _, out := range outputs {
		// The folder an output goes in is there before the script runs.
		_ = os.MkdirAll(filepath.Dir(filepath.Join(jobDir, strings.TrimRight(out, "/"))), 0o777)
	}
	state, rc, reason := runCommand(r, name, command, jobDir, filepath.Join(r.dir, "logs", name+".log"))
	e := entry(step, state).Set("input_hash", inputHash)
	if rc != nil {
		e.Set("exit", pyInt(*rc))
	}
	if reason != "" {
		e.Set("reason", reason)
	}
	if state != "ok" {
		return e
	}
	if missing := missingOutput(jobDir, outputs); missing != "" {
		return e.Set("status", "failed").Set("reason", "did not write "+missing)
	}
	_, digest := hashFiles(jobDir, r.outputFiles(outputs), r.date())
	e.Set("output_hash", digest)
	if step.PromotedFrom != nil {
		if schemaRel := text(step.PromotedFrom, "schema"); schemaRel != "" {
			// A promoted script still answers to the schema its llm step had.
			check := checkFile(jobDir, outputs[0], schemaRel)
			e.Set("validation", check)
			if check != "ok" {
				e.Set("status", "failed").Set("reason", "the promoted script's output broke the schema")
			}
		}
	}
	return e
}

func checkFile(jobDir, rel, schemaRel string) string {
	schema, problems := ReadSchema(jobDir, schemaRel)
	if schema == nil {
		return "invalid: " + problems[0]
	}
	raw, ok := readText(filepath.Join(jobDir, rel))
	if !ok {
		return "invalid: not JSON"
	}
	value, err := pyjson.Loads(raw)
	if err != nil {
		return "invalid: not JSON"
	}
	if found := ValidateValue(value, schema, "$"); len(found) > 0 {
		return "invalid: " + found[0]
	}
	return "ok"
}

// storeBlob keeps data under its hash in runs/blobs/. It returns the hash.
func storeBlob(jobDir string, data []byte) string {
	digest := sha256Bytes(data)
	path := filepath.Join(RunsDir(jobDir), blobsName, digest)
	if _, err := os.Stat(path); err != nil {
		_ = writeFile(path, data)
	}
	return digest
}

func readBlob(jobDir, digest string) ([]byte, error) {
	return os.ReadFile(filepath.Join(RunsDir(jobDir), blobsName, digest))
}

// BuildPrompt is the text one model call is given: the prompt file with
// {date} and {stem} filled in, then each input file under a line with its
// path.
func BuildPrompt(jobDir string, step *Step, files []string, date, stem string) string {
	prompt, _ := readText(within(jobDir, step.Prompt))
	parts := []string{strings.TrimRight(Fill(prompt, date, stem, ""), "\n")}
	for _, f := range files {
		raw, _ := os.ReadFile(filepath.Join(jobDir, f))
		parts = append(parts, fmt.Sprintf("--- %s ---\n%s", f, strings.TrimRight(pystr.DecodeReplace(raw), "\n")))
	}
	return strings.Join(parts, "\n\n") + "\n"
}

func runLLM(r *run, step *Step, stem, file string, captured bool, note string) *pyjson.Object {
	if r.dry() {
		return r.standIn(step, stem)
	}
	jobDir := r.job.Dir
	failed := func(validation string) *pyjson.Object {
		return entry(step, "failed").Set("validation", validation)
	}
	for _, pattern := range step.Inputs {
		literal := Fill(pattern, r.date(), stem, "")
		if !hasMagic(literal) && !strings.HasSuffix(literal, "/") && !isFile(filepath.Join(jobDir, literal)) {
			return failed(fmt.Sprintf("refused: the input %s is missing", literal))
		}
	}
	files := r.inputFiles(step, stem, file)
	var size int64
	for _, f := range files {
		if st, err := os.Stat(filepath.Join(jobDir, f)); err == nil {
			size += st.Size()
		}
	}
	if size > maxInputBytes {
		return failed(fmt.Sprintf("refused: the inputs are larger than %d bytes", maxInputBytes))
	}
	schema, problems := ReadSchema(jobDir, step.Schema)
	if schema == nil {
		return failed("refused: " + problems[0])
	}
	names := step.Profiles
	if len(names) == 0 && step.Model == "" {
		names = r.opts.Profiles
	}
	tries := []any{}
	try := func(name, result string) {
		tries = append(tries, obj().Set("profile", name).Set("result", result))
	}
	var targets []*Target
	var model string
	if len(names) > 0 {
		for _, n := range names {
			var t *Target
			why := "no agent profile named '" + n + "'"
			if r.opts.ResolveProfile != nil {
				t, why = r.opts.ResolveProfile(n)
			}
			if t != nil {
				why = PassOver(t, captured, step.Tools)
			}
			if why != "" {
				try(n, "skipped: "+why)
			} else {
				targets = append(targets, t)
			}
		}
		if len(targets) == 0 {
			return failed("refused: no profile named can take this step").Set("tries", tries)
		}
		model = targets[0].Model
	} else {
		model = step.Model
		if model == "" {
			model = r.opts.DefaultModel
		}
		if model == "" {
			return failed("refused: no model is configured")
		}
		if captured && (r.opts.IsLocal == nil || !r.opts.IsLocal(model)) {
			return failed(fmt.Sprintf("refused: the inputs come from captured sessions and %s is not a local model", model))
		}
		if len(step.Tools) > 0 && r.opts.ToolRefusal != nil {
			if why := r.opts.ToolRefusal(model, append([]string{}, step.Tools...)); why != "" {
				return failed("refused: " + why)
			}
		}
	}
	inputs, filesHash := hashFiles(jobDir, files, r.date())
	promptRaw, _ := os.ReadFile(within(jobDir, step.Prompt))
	schemaRaw, _ := os.ReadFile(within(jobDir, step.Schema))
	promptSHA, schemaSHA := storeBlob(jobDir, promptRaw), storeBlob(jobDir, schemaRaw)
	for _, f := range files {
		raw, _ := os.ReadFile(filepath.Join(jobDir, f))
		storeBlob(jobDir, raw)
	}
	e := entry(step, "failed").Set("input_hash", hashJSON([]any{promptSHA, schemaSHA, filesHash})).
		Set("model", model).Set("prompt_sha256", promptSHA).Set("schema_sha256", schemaSHA).Set("inputs", inputs)
	if len(names) > 0 {
		e.Set("profile", targets[0].Name)
	}
	prompt := BuildPrompt(jobDir, step, files, r.date(), stem) + note
	name := step.ID
	if stem != "" {
		name = step.ID + "." + stem
	}
	logs := filepath.Join(r.dir, "logs")
	asked := prompt
	var value any
	queue := targets
	var current *Target
	// tried sets the entry's tries last, as the oracle's dict holds the
	// list it keeps appending to.
	tried := func(o *pyjson.Object) *pyjson.Object {
		if len(names) > 0 {
			o.Set("tries", tries)
		}
		return o
	}
	for attempt := 0; attempt < 2; attempt++ {
		var answer string
		var callErr error = &CallError{Class: "RuntimeError", Msg: "no model client is set"}
		var target *Target
		if len(queue) > 0 {
			target = queue[0]
			current = target
			answer, callErr = target.Call(asked, append([]string{}, step.Tools...))
		} else if r.opts.ModelCall != nil {
			answer, callErr = r.opts.ModelCall(model, asked, append([]string{}, step.Tools...))
		}
		if callErr != nil {
			// Any failure of the call fails the step.
			class := "RuntimeError"
			var ce *CallError
			if errors.As(callErr, &ce) {
				class = ce.Class
			}
			_ = os.MkdirAll(logs, 0o777)
			e.Set("validation", "the model call failed: "+class)
			if target == nil {
				_ = os.WriteFile(filepath.Join(logs, name+".log"), []byte(fmt.Sprintf("%s: %s\n", class, callErr.Error())), 0o666)
				return e
			}
			// A call that fails moves on to the next profile, asked afresh.
			if f, err := os.OpenFile(filepath.Join(logs, name+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666); err == nil {
				fmt.Fprintf(f, "profile %s: %s: %s\n", target.Name, class, callErr.Error())
				f.Close()
			}
			try(target.Name, "failed: "+class)
			queue = queue[1:]
			if len(queue) == 0 {
				return tried(e)
			}
			e.Set("profile", queue[0].Name).Set("model", queue[0].Model)
			e.Delete("retried")
			asked, attempt = prompt, -1
			continue
		}
		var bad string
		value, bad = ParseAnswer(answer)
		if bad == "" {
			if found := ValidateValue(value, schema, "$"); len(found) > 0 {
				bad = found[0]
			}
		}
		if bad == "" {
			break
		}
		// A bad answer is kept in the job folder's logs, never in the trace,
		// and asked again once with the reason.
		_ = os.MkdirAll(logs, 0o777)
		if f, err := os.OpenFile(filepath.Join(logs, name+".answer.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666); err == nil {
			fmt.Fprintf(f, "--- answer %d: invalid: %s\n%s\n", attempt+1, bad, answer)
			f.Close()
		}
		e.Set("validation", "invalid: "+bad)
		if attempt == 1 {
			if target != nil {
				try(target.Name, "invalid")
			}
			return tried(e)
		}
		e.Set("retried", "invalid: "+bad)
		asked = prompt + "\n\nYour last answer was invalid: " + bad +
			". Answer again with only the JSON the schema asks for, and nothing else.\n"
	}
	if current != nil {
		try(current.Name, "ok")
	}
	tried(e)
	out := r.outputs(step, stem)[0]
	data := []byte(Canonical(value))
	target := filepath.Join(jobDir, out)
	_ = os.MkdirAll(filepath.Dir(target), 0o777)
	if err := os.WriteFile(target, data, 0o666); err != nil {
		return e.Set("validation", "the output cannot be written")
	}
	digest := storeBlob(jobDir, data)
	return e.Set("status", "ok").Set("validation", "ok").Set("output_hash", digest).
		Set("outputs", []any{obj().Set("path", out).Set("sha256", digest)})
}

func (r *run) status() string {
	has := map[string]bool{}
	for _, e := range r.steps() {
		has[status(e.(*pyjson.Object))] = true
	}
	switch {
	case has["rejected"]:
		return "rejected"
	case has["failed"]:
		return "failed"
	case has["waiting"]:
		return "waiting"
	}
	return "succeeded"
}

func (r *run) save() {
	if err := writeJSON(filepath.Join(r.dir, recordName), r.record); err != nil && r.err == nil {
		r.err = err
	}
}

// traceSteps is a run's step entries as the trace carries them: kinds,
// hashes, statuses and durations. File paths and model names stay in the
// job folder's own record.
func traceSteps(steps []any) []any {
	keep := []string{"step", "item", "kind", "status", "input_hash", "output_hash", "exit", "validation",
		"duration_ms", "reason"}
	out := make([]any, 0, len(steps))
	for _, s := range steps {
		e, _ := s.(*pyjson.Object)
		if e == nil {
			continue
		}
		row := obj()
		for _, k := range keep {
			if v, has := e.Get(k); has {
				row.Set(k, v)
			}
		}
		if items, has := e.Get("items"); has {
			row.Set("items", traceSteps(list(items)))
		}
		if redone, _ := e.Value("redone").(*pyjson.Object); redone != nil {
			// The step redone and the item stems: never the check's reasons.
			row.Set("redone", obj().Set("step", redone.Value("step")).Set("items", append([]any{}, list(redone.Value("items"))...)))
			row.Set("redo_items", traceSteps(list(e.Value("redo_items"))))
		}
		out = append(out, row)
	}
	return out
}

// writeTrace writes (or writes again) the run's one trace in the journal.
func (r *run) writeTrace() error {
	if r.opts.DataDir == "" {
		return nil
	}
	result := r.verification
	if result == nil {
		p, why := plan(r.job, r.env, nil)
		if why != "" {
			return errors.New(why)
		}
		result = p.verification
	}
	var commands []Command
	for _, c := range list(r.record.Value("commands")) {
		if o, _ := c.(*pyjson.Object); o != nil {
			commands = append(commands, Command{text(o, "id"), text(o, "command")})
		}
	}
	p, why := planDump(r.job, commands)
	if why != "" {
		return errors.New(why)
	}
	body := obj().Set("id", r.record.Value("id")).Set("date", r.record.Value("date")).
		Set("dry_run", r.record.Value("dry_run")).Set("status", r.record.Value("status")).
		Set("steps", traceSteps(r.steps()))
	for _, key := range []string{"purpose", "target"} {
		if v, has := r.record.Get(key); has {
			body.Set(key, v)
		}
	}
	j, err := tracejournal.Open(r.opts.DataDir)
	if err != nil {
		return err
	}
	defer j.Close()
	created := now()
	traceID := text(r.record, "trace_id")
	if traceID == "" {
		traceID = created[:10] + "-" + hex8()
	}
	origin, _ := r.record.Value("origin").(*pyjson.Object)
	if err := j.LogJob(r.job.Name, body, r.env.Dump, p, result, origin, traceID, created); err != nil {
		return err
	}
	r.record.Set("trace_id", traceID)
	return nil
}

// FinishRun closes a run's record: its status, the waiting file, the
// trace and run.json.
func FinishRun(r *run) *RunResult {
	record := r.record
	record.Set("status", r.status()).Set("ended_at", now())
	var waiting []any
	for _, s := range r.steps() {
		e := s.(*pyjson.Object)
		if status(e) != "waiting" {
			continue
		}
		step := r.job.Step(text(e, "step"))
		waiting = append(waiting, obj().Set("step", step.ID).Set("question", step.Question).
			Set("output", Fill(step.Outputs[0], r.date(), "", "")))
	}
	if len(waiting) > 0 {
		_ = writeJSON(filepath.Join(r.dir, WaitingName), obj().Set("run", record.Value("id")).Set("steps", waiting))
	} else {
		_ = os.Remove(filepath.Join(r.dir, WaitingName))
	}
	// The script steps of the run so far, so a run that goes on later
	// writes its trace with all of them.
	commands := append([]any{}, list(record.Value("commands"))...)
	for _, c := range r.shellSteps {
		commands = append(commands, obj().Set("id", c.ID).Set("command", c.Command))
	}
	record.Set("commands", commands)
	r.shellSteps = nil
	if err := r.writeTrace(); err != nil && r.err == nil {
		r.err = err
	}
	r.save()
	return &RunResult{Status: text(record, "status"), ID: text(record, "id"), Job: r.job.Name, Date: r.date(),
		DryRun: r.dry(), Steps: r.steps(), TraceID: text(record, "trace_id"), Err: r.err}
}

// thenImprove is the check at the end of a run. It happens only when the
// setting is on, and never for a dry run or a run that still waits.
func thenImprove(r *run, result *RunResult) *RunResult {
	if !r.opts.SelfImprove || result.DryRun {
		return result
	}
	if result.Status == "succeeded" || result.Status == "failed" {
		result.Improve = ImproveJob(r.job.Dir, r.opts)
	}
	return result
}

// LoadRuns is every run's record, oldest first.
func LoadRuns(jobDir string) []*pyjson.Object {
	entries, err := os.ReadDir(RunsDir(jobDir))
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if runIDRe.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	key := func(n string) string { return strings.Repeat("0", max(0, 12-len(n))) + n }
	sort.SliceStable(names, func(i, j int) bool { return key(names[i]) < key(names[j]) })
	var out []*pyjson.Object
	for _, n := range names {
		if rec := readRecord(filepath.Join(RunsDir(jobDir), n, recordName)); rec != nil {
			out = append(out, rec)
		}
	}
	return out
}

// ListRuns is the run list, numbers only: per run its id, date and
// status, and how many steps it has, how many are done, failed or
// waiting, and how long the steps took.
func ListRuns(jobDir string) []any {
	rows := []any{}
	for _, record := range LoadRuns(jobDir) {
		steps := list(record.Value("steps"))
		ok, failed, waiting := 0, 0, 0
		durations := make([]float64, 0, len(steps))
		for _, s := range steps {
			e, _ := s.(*pyjson.Object)
			st := status(e)
			switch {
			case in(done, st):
				ok++
			case st == "failed" || st == "rejected":
				failed++
			case st == "waiting":
				waiting++
			}
			d := 0.0
			if e != nil {
				d, _ = floatOf(e.Value("duration_ms"))
			}
			durations = append(durations, d)
		}
		rows = append(rows, obj().Set("id", record.Value("id")).Set("date", record.Value("date")).
			Set("status", record.Value("status")).Set("dry_run", pyjson.Truthy(record.Value("dry_run"))).
			Set("steps", pyInt(len(steps))).Set("ok", pyInt(ok)).Set("failed", pyInt(failed)).
			Set("waiting", pyInt(waiting)).Set("duration_ms", pyjson.Round(pyjson.SumFloats(durations), 1)))
	}
	return rows
}

// Waiting is the steps a run waits on, as waiting.json lists them.
func Waiting(jobDir, runID string) []any {
	rec := readRecord(filepath.Join(RunsDir(jobDir), runID, WaitingName))
	if rec == nil {
		return nil
	}
	return list(rec.Value("steps"))
}
