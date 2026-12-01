package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"daisugi-verify/internal/config"
	"daisugi-verify/internal/job"
	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/supervise"
	"daisugi-verify/internal/wardenroot"
)

// This file is `daisugi job` (opendaisugi.job.cli): validate, run, answer,
// runs and improve. The group is hidden in the top-level help, and
// improve inside it, as in the oracle.

const jobHelp = `Usage: daisugi job [OPTIONS] COMMAND [ARGS]...

  A repeated job as a graph of script, llm and human steps.

Commands:
  validate  Check a job folder: the file, the graph, the inputs, the scripts, the prompts, the schemas and the envelope.
  run       Run a job's steps in graph order.
  answer    Answer a waiting human step and go on with the run.
  runs      List a job's runs, numbers only.
`

var (
	jobDataOpt = opt{names: []string{"--data-dir"}, value: true, metavar: "PATH",
		help: "The data home that holds the journal and config."}
	jobJSONOpt = opt{names: []string{"--json"}, help: "Print JSON."}
)

func (e *Env) jobCmd(args []string) error {
	if len(args) == 0 || args[0] == "--help" {
		e.out("%s", jobHelp)
		return nil
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "validate":
		return e.jobValidate(rest)
	case "run":
		return e.jobRun(rest)
	case "answer":
		return e.jobAnswer(rest)
	case "runs":
		return e.jobRuns(rest)
	case "improve":
		return e.jobImprove(rest)
	}
	e.errf("Usage: daisugi job [OPTIONS] COMMAND [ARGS]...\nTry 'daisugi job --help' for help.\n\nError: No such command '%s'.\n", sub)
	return exit(2)
}

// jobArgs parses a job command's line: the job folder first, then
// (for answer) the run. dir is the folder as pathlib prints it.
func (e *Env) jobArgs(cmd, usage, summary string, args []string, opts []opt, n int) (p *parsed, dir string, err error) {
	p, perr := parseArgs(args, opts, n)
	if perr != nil {
		return nil, "", e.usageArgs(cmd, usage, perr)
	}
	if p.help {
		return nil, "", errors.Join(errHelp, e.cmdHelp(cmd, " "+usage, summary, opts))
	}
	names := strings.Fields(usage)
	if len(p.args) < n {
		return nil, "", e.usageArgs(cmd, usage, &usageError{fmt.Sprintf("Missing argument '%s'.", names[len(p.args)])})
	}
	return p, wardenroot.PathStr(p.args[0]), nil
}

// errHelp marks a command that printed its help and is done.
var errHelp = errors.New("help printed")

func helped(err error) error {
	if errors.Is(err, errHelp) {
		return nil
	}
	return err
}

// jobOptions is the run options of a command: the journal's place, and
// the model and the self_improve setting from config.yaml. Approval is
// the supervisor's default: a script the job's envelope names runs with no
// question, and anything else follows DAISUGI_APPROVE or the terminal.
func (e *Env) jobOptions(cmd string, p *parsed) (*job.Options, error) {
	data := e.dataHome()
	if p.has("--data-dir") {
		data = wardenroot.PathStr(p.str("--data-dir", ""))
	}
	cfg, err := config.Load(filepath.Join(data, "config.yaml"))
	if err != nil {
		return nil, e.refuse(cmd, fmt.Errorf("config.yaml cannot be read as the oracle reads it (%v)", err))
	}
	// One client for the whole command: it keeps one neutral working
	// directory for every `claude -p` call, as the oracle's process does.
	client := e.llmClient()
	opts := &job.Options{
		ModelCall: func(model, prompt string, tools []string) (string, error) {
			return e.jobModelCall(client, model, prompt, tools)
		},
		DefaultModel: cfg.Model,
		Approval:     supervise.Default{Getenv: e.lookup, Stdin: e.Stdin, Stdout: e.Stdout, Terminal: e.terminal},
		DataDir:      data,
		IsLocal:      func(model string) bool { return e.modelIsLocal(model, data) },
		ToolRefusal:  func(model string, tools []string) string { return jobToolRefusal(client, model, tools) },
		SelfImprove:  cfg.SelfImprove,
		Environ:      e.Environ,
	}
	opts.ResolveProfile = e.jobProfileResolver(data, client)
	if p.has("--meta") {
		opts.MetaDir = wardenroot.PathStr(p.str("--meta", ""))
	}
	return opts, nil
}

// searchClaudeArgs is what `tools: [search]` allows on the claude-code
// backend: Claude Code's own web search tool, and nothing else.
var searchClaudeArgs = []string{"--allowedTools", "WebSearch"}

const searchNeedsClaude = "the search tool needs the claude-code backend: no search API is set up for the HTTP backend"

// jobToolRefusal is run.tool_refusal: why the configured client cannot
// give a step its tools, or "". The one tool is search. On the
// claude-code backend it is `claude -p` with its web search tool allowed.
// The HTTP backend would need a search API to back a tool the model
// calls, and daisugi has no setting for one, so there the step is refused
// before a request is made.
func jobToolRefusal(c *llm.Client, model string, tools []string) string {
	if len(tools) == 0 {
		return ""
	}
	backend := c.BackendFor(model)
	if llm.Renamed(backend) || pystr.Strip(backend) == "claude-code" {
		// The call itself reports the old backend name.
		return ""
	}
	return searchNeedsClaude
}

// jobModelCall is run.default_model_call: one call to the configured
// model client. With tools (search) it is `claude -p` with its web search
// tool allowed, under the HTTP client's time limit, since a search takes
// longer than a plain call.
func (e *Env) jobModelCall(c *llm.Client, model, prompt string, tools []string) (string, error) {
	var text, class string
	var err error
	if len(tools) > 0 {
		if why := jobToolRefusal(c, model, tools); why != "" {
			return "", &job.CallError{Class: "RuntimeError", Msg: why}
		}
		plain := c.ClaudeTimeout
		c.ClaudeTimeout = time.Duration(llm.Timeout(e.lookup) * float64(time.Second))
		text, class, err = c.ClaudeText(model, prompt, searchClaudeArgs...)
		c.ClaudeTimeout = plain
	} else {
		text, class, err = c.Plain(model, prompt)
	}
	if err != nil {
		return "", &job.CallError{Class: class, Msg: llm.PlainText(err)}
	}
	return text, nil
}

func (e *Env) printImprove(report *job.ImproveReport, prefix string) {
	if report == nil {
		return
	}
	for _, line := range report.Lines {
		e.echo("%s%s\n", prefix, line)
	}
	if report.Meta != nil {
		e.printImprove(report.Meta, "meta-convert: ")
	}
}

// printJobRun prints a job's run and leaves with its exit code: 0 succeeded or
// waiting, 1 failed, 2 rejected or never started.
func (e *Env) printJobRun(cmd, jobDir string, r *job.RunResult, asJSON bool) error {
	if r.Status == "invalid" || r.Status == "refused" {
		for _, line := range r.Problems {
			e.echo("%s\n", line)
		}
		if r.Err != nil {
			return e.fail(cmd, r.Err)
		}
		return exit(2)
	}
	if asJSON {
		var trace any
		if r.TraceID != "" {
			trace = r.TraceID
		}
		body := pyjson.NewObject().Set("date", r.Date).Set("dry_run", r.DryRun).Set("id", r.ID).Set("job", r.Job).
			Set("status", r.Status).Set("steps", r.Steps).Set("trace_id", trace)
		e.echo("%s\n", pyjson.DumpsIndent(sortedJSON(body), 1, true))
	} else {
		dry := ""
		if r.DryRun {
			dry = " (dry run)"
		}
		e.echo("Run %s of %s for %s%s: %s\n", r.ID, r.Job, r.Date, dry, r.Status)
		width := 0
		for _, s := range r.Steps {
			width = max(width, pystr.Len(jobText(s, "step")))
		}
		if len(r.Steps) == 0 {
			width = 4
		}
		for _, s := range r.Steps {
			o := s.(*pyjson.Object)
			line := fmt.Sprintf("  %s  %s  %s  %s ms", padRight(jobText(s, "step"), width), padRight(jobText(s, "kind"), 6),
				padRight(jobText(s, "status"), 8), pyNumber(o.Value("duration_ms")))
			why := jobText(s, "reason")
			if why == "" && jobText(s, "status") == "failed" {
				why = jobText(s, "validation")
			}
			if why != "" {
				line += "  (" + why + ")"
			}
			e.echo("%s\n", line)
			if redone, _ := o.Value("redone").(*pyjson.Object); redone != nil {
				on := ""
				var stems []string
				for _, v := range redone.Value("items").([]any) {
					stems = append(stems, fmt.Sprint(v))
				}
				if len(stems) > 0 {
					on = " for " + strings.Join(stems, ", ")
				}
				e.echo("  %s  after a redo of %s%s\n", padRight("", width), jobText(redone, "step"), on)
			}
		}
		if r.Status == "waiting" {
			for _, w := range job.Waiting(jobDir, r.ID) {
				e.echo("Waiting: %s: %s\n", jobText(w, "step"), pystr.Strip(jobText(w, "question")))
				e.echo("Answer: daisugi job answer %s %s --step %s --yes\n", jobDir, r.ID, jobText(w, "step"))
			}
		}
		e.printImprove(r.Improve, "")
	}
	if r.Err != nil {
		return e.fail(cmd, r.Err)
	}
	switch r.Status {
	case "failed":
		return exit(1)
	case "rejected":
		return exit(2)
	}
	return nil
}

func jobText(v any, key string) string {
	o, _ := v.(*pyjson.Object)
	if o == nil {
		return ""
	}
	s, _ := o.Value(key).(string)
	return s
}

// padRight is f"{s:<{n}}": s with spaces after it up to n characters.
func padRight(s string, n int) string {
	if k := pystr.Len(s); k < n {
		return s + strings.Repeat(" ", n-k)
	}
	return s
}

// pyNumber is str() of a JSON number.
func pyNumber(v any) string {
	switch x := v.(type) {
	case pyjson.Int:
		return x.Text
	case pyjson.Float:
		return pyjson.FloatRepr(float64(x))
	case float64:
		return pyjson.FloatRepr(x)
	case nil:
		return "None"
	}
	return fmt.Sprint(v)
}

// sortedJSON is v with every mapping's keys in order (sort_keys=True).
func sortedJSON(v any) any {
	text := pyjson.Canonical(v)
	out, err := pyjson.Loads(text)
	if err != nil {
		return v
	}
	return out
}

func (e *Env) jobValidate(args []string) error {
	const cmd = "job validate"
	_, dir, err := e.jobArgs(cmd, "JOB_DIR",
		"Check a job folder: the file, the graph, the inputs, the scripts, the prompts, the schemas and the envelope.",
		args, nil, 1)
	if err != nil {
		return helped(err)
	}
	problems := job.ValidateJob(dir, true)
	j, _ := job.LoadJob(dir)
	if j != nil && len(j.Steps) > 0 {
		counts := make([]string, len(job.Kinds))
		for i, k := range job.Kinds {
			n := 0
			for _, s := range j.Steps {
				if s.Kind == k {
					n++
				}
			}
			counts[i] = fmt.Sprintf("%d %s", n, k)
		}
		steps := "1 step"
		if len(j.Steps) != 1 {
			steps = fmt.Sprintf("%d steps", len(j.Steps))
		}
		name := j.Name
		if name == "" {
			if name = filepath.Base(dir); name == "." || name == "/" {
				name = ""
			}
		}
		e.echo("%s: %s (%s)\n", name, steps, strings.Join(counts, ", "))
		for n, step := range job.StepOrder(j) {
			e.echo("  %d. %s (%s)\n", n+1, step.ID, step.Kind)
		}
	}
	for _, line := range problems {
		e.echo("  PROBLEM %s\n", line)
	}
	if len(problems) == 1 {
		e.echo("1 problem\n")
		return exit(1)
	}
	if len(problems) > 0 {
		e.echo("%d problems\n", len(problems))
		return exit(1)
	}
	e.echo("OK\n")
	return nil
}

func (e *Env) jobRun(args []string) error {
	const cmd = "job run"
	opts := []opt{
		{names: []string{"--date"}, value: true, metavar: "TEXT",
			help: "The run's date, YYYY-MM-DD or YYYY-MM-DD-suffix. Default: today."},
		{names: []string{"--dry-run"}, help: "Run the scripts in their dry form and make no model call."},
		{names: []string{"--from"}, value: true, metavar: "TEXT", help: "Start at this step."},
		{names: []string{"--profile"}, value: true, metavar: "TEXT",
			help: "The agent profile an llm step that names no model or profiles runs on."},
		{names: []string{"--fallback-profiles"}, value: true, metavar: "TEXT",
			help: "Profiles to try in order, comma-separated, when the --profile call fails."},
		jobDataOpt, jobJSONOpt,
	}
	p, dir, err := e.jobArgs(cmd, "JOB_DIR", "Run a job's steps in graph order.", args, opts, 1)
	if err != nil {
		return helped(err)
	}
	var names []string
	if p.has("--profile") {
		names = append(names, p.str("--profile", ""))
	}
	if p.has("--fallback-profiles") {
		if !p.has("--profile") {
			e.echo("--fallback-profiles needs --profile\n")
			return exit(2)
		}
		for _, n := range strings.Split(p.str("--fallback-profiles", ""), ",") {
			names = append(names, pystr.Strip(n))
		}
	}
	if bad := job.ProfileList(names); bad != "" {
		e.echo("%s\n", bad)
		return exit(2)
	}
	o, err := e.jobOptions(cmd, p)
	if err != nil {
		return err
	}
	o.Profiles = names
	var date, from *string
	if p.has("--date") {
		v := p.str("--date", "")
		date = &v
	}
	if p.has("--from") {
		v := p.str("--from", "")
		from = &v
	}
	r := job.RunJobAt(dir, date, p.flag("--dry-run"), from, o)
	return e.printJobRun(cmd, dir, r, p.flag("--json"))
}

func (e *Env) jobAnswer(args []string) error {
	const cmd = "job answer"
	opts := []opt{
		{names: []string{"--step"}, value: true, metavar: "TEXT", help: "The waiting human step."},
		{names: []string{"--file"}, value: true, metavar: "PATH", help: "A file that holds the answer."},
		{names: []string{"--yes"}, help: "The answer is yes."},
		jobDataOpt, jobJSONOpt,
	}
	p, dir, err := e.jobArgs(cmd, "JOB_DIR RUN", "Answer a waiting human step and go on with the run.", args, opts, 2)
	if err != nil {
		return helped(err)
	}
	if !p.has("--step") {
		return e.usageArgs(cmd, "JOB_DIR RUN", &usageError{"Missing option '--step'."})
	}
	o, err := e.jobOptions(cmd, p)
	if err != nil {
		return err
	}
	file := ""
	if p.has("--file") {
		file = wardenroot.PathStr(p.str("--file", ""))
	}
	r := job.AnswerJob(dir, p.args[1], p.str("--step", ""), file, p.flag("--yes"), o)
	return e.printJobRun(cmd, dir, r, p.flag("--json"))
}

func (e *Env) jobRuns(args []string) error {
	const cmd = "job runs"
	opts := []opt{jobDataOpt, jobJSONOpt}
	p, dir, err := e.jobArgs(cmd, "JOB_DIR", "List a job's runs, numbers only.", args, opts, 1)
	if err != nil {
		return helped(err)
	}
	rows := job.ListRuns(dir)
	if p.flag("--json") {
		e.echo("%s\n", pyjson.DumpsIndent(sortedJSON(rows), 1, true))
		return nil
	}
	if len(rows) == 0 {
		e.echo("(no runs)\n")
	}
	for _, row := range rows {
		r := row.(*pyjson.Object)
		dry := ""
		if r.Value("dry_run") == true {
			dry = "  (dry run)"
		}
		e.echo("%s  %s  %s  %s steps, %s done, %s failed, %s waiting, %s ms%s\n", jobText(r, "id"), jobText(r, "date"),
			jobText(r, "status"), pyNumber(r.Value("steps")), pyNumber(r.Value("ok")), pyNumber(r.Value("failed")),
			pyNumber(r.Value("waiting")), pyNumber(r.Value("duration_ms")), dry)
	}
	return nil
}

func (e *Env) jobImprove(args []string) error {
	const cmd = "job improve"
	opts := []opt{
		{names: []string{"--meta"}, value: true, metavar: "PATH",
			help: "The meta-job's folder. Default: meta-convert beside the job."},
		jobDataOpt,
	}
	p, dir, err := e.jobArgs(cmd, "JOB_DIR",
		"Check a job's steps against its stored runs. Does nothing unless self_improve is on in config.yaml.",
		args, opts, 1)
	if err != nil {
		return helped(err)
	}
	o, err := e.jobOptions(cmd, p)
	if err != nil {
		return err
	}
	report := job.ImproveJob(dir, o)
	e.printImprove(report, "")
	if len(report.Lines) == 0 {
		e.echo("Nothing to do.\n")
	}
	return nil
}
