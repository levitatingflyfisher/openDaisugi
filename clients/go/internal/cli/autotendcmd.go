package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"daisugi-verify/internal/capture"
	"daisugi-verify/internal/config"
	"daisugi-verify/internal/ctxparams"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/tracejournal"
	"daisugi-verify/internal/verify"
	"daisugi-verify/internal/wardenroot"
	"daisugi-verify/pando"
)

func (e *Env) hook(args []string) error {
	if len(args) == 0 || args[0] == "--help" {
		e.out("Usage: daisugi hook [OPTIONS] COMMAND [ARGS]...\n\n  Capture hooks. This binary carries record, report, list, to-trace and auto-tend.\n\n" +
			"Commands:\n  record     Read a hook payload from stdin, record it, return the host's continue contract.\n" +
			"  report     Read one PaneStateEvent JSON line from stdin and deliver it.\n" +
			"  list       List captured sessions with call counts.\n" +
			"  to-trace   Convert a captured session into a journal trace.\n" +
			"  auto-tend  Close the captures to traces to distillation loop in one call.\n")
		return nil
	}
	switch args[0] {
	case "auto-tend":
		return e.autoTend(args[1:])
	case "record":
		return e.hookRecord(args[1:])
	case "list":
		return e.hookList(args[1:])
	case "to-trace":
		return e.hookToTrace(args[1:])
	case "report":
		return e.hookReport(args[1:])
	}
	return e.notYet("daisugi hook " + args[0])
}

// conversion is one trace of captured calls, checked before anything is
// written.
type conversion struct {
	task   string
	env    *pyjson.Object
	plan   *pyjson.Object
	result *pyjson.Object
	// origin is the whole session's capture origin (capture.Origin): one
	// fenced call marks every trace of the session.
	origin *pyjson.Object
	// ctx is the session's recorded context with the part's own date, for
	// the trace's body; nil when the session recorded none.
	ctx *pyjson.Object
}

// sessionConversion is one session this run converts: a trace for each
// prompt it is cut at (hook.captures_to_traces), checked before anything
// is written.
type sessionConversion struct {
	session capture.Session
	parts   []*conversion
	// skip is why captures_to_traces raised a ValueError the command
	// prints and skips; the session is not converted.
	skip string
}

// prepareConversion is captures_to_traces up to the journal writes: the
// records read, cut at the prompts of the session's transcript (or one
// part under the placeholder task, or none when onlyCut), and each part's
// envelope inferred and plan built and verified. A session
// captures_to_traces raises ValueError on is skipped with its text, as
// auto-tend skips it; an exception of another kind, or a capture this
// binary does not read the Python way, is an error.
func prepareConversion(s capture.Session, root, home string, decompose, onlyCut bool) (*sessionConversion, error) {
	path := wardenroot.Join(wardenroot.PathStr(root), s.ID+".jsonl")
	sc := &sessionConversion{session: s}
	err := func() error {
		recs, err := readCapture(path)
		if err != nil {
			return err
		}
		type part struct {
			task string
			recs []*pyjson.Object
		}
		// A cut part's task is a pointer to its prompt, never the prompt
		// (security round 3).
		var parts []part
		for _, p := range capture.SessionTasks(recs, home, s.ID) {
			parts = append(parts, part{capture.PointerTask(s.ID, p.N), p.Records})
		}
		if len(parts) == 0 {
			if onlyCut {
				return nil
			}
			parts = []part{{capture.PlaceholderTask(s.ID), recs}}
		}
		for _, p := range parts {
			c, err := buildConversion(p.recs, s.ID, p.task, decompose)
			if err != nil {
				return err
			}
			c.origin = capture.Origin(recs)
			sc.parts = append(sc.parts, c)
		}
		// The session's recorded context, with each part's own date, goes
		// in its trace's body; a session with none gives traces with none.
		if sessionCtx := ctxparams.Read(path); sessionCtx != nil {
			for k, p := range parts {
				sc.parts[k].ctx = partContext(sessionCtx, p.recs)
			}
		}
		return nil
	}()
	var pe *capture.PyErr
	if errors.As(err, &pe) && (pe.Type == "ValueError" || pe.Type == "UnicodeDecodeError") {
		return &sessionConversion{session: s, skip: pe.Msg}, nil
	}
	var invalid *capture.InvalidPlan
	if errors.As(err, &invalid) {
		return &sessionConversion{session: s, skip: invalid.Text}, nil
	}
	if err != nil {
		return nil, err
	}
	return sc, nil
}

// partContext is {**session_ctx, "date": run_date(recs)}: the session's
// keys in their file's (sorted) order, then the part's date when it has one.
func partContext(sessionCtx map[string]string, recs []*pyjson.Object) *pyjson.Object {
	keys := make([]string, 0, len(sessionCtx))
	for k := range sessionCtx {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	o := pyjson.NewObject()
	for _, k := range keys {
		o.Set(k, sessionCtx[k])
	}
	if d, ok := ctxparams.RunDate(recs); ok {
		o.Set("date", d)
	}
	return o
}

func readCapture(path string) ([]*pyjson.Object, error) {
	recs, err := capture.Records(path)
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 {
		return nil, &capture.PyErr{Type: "ValueError", Msg: "no records in " + path}
	}
	return recs, nil
}

// convertCapture is captures_to_trace up to the journal write. An
// exception Python raises is a *capture.PyErr (a plan that does not
// validate is a *capture.InvalidPlan); input this binary does not read
// the Python way is ErrUnreadable.
func convertCapture(path, id, task string, decompose bool) (*conversion, error) {
	recs, err := readCapture(path)
	if err != nil {
		return nil, err
	}
	c, err := buildConversion(recs, id, task, decompose)
	if err != nil {
		return nil, err
	}
	c.origin = capture.Origin(recs)
	return c, nil
}

// buildConversion is one trace of captured calls under a task, up to the
// journal write.
func buildConversion(recs []*pyjson.Object, id, task string, decompose bool) (*conversion, error) {
	env, err := capture.InferEnvelope(recs, task, decompose)
	if err != nil {
		return nil, err
	}
	plan, err := capture.Plan(recs, task)
	if err != nil {
		return nil, err
	}
	p, err := verify.ParsePlan([]byte(pathways.DumpJSON(plan)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", capture.ErrUnreadable, err)
	}
	en, err := verify.ParseEnvelope([]byte(pathways.DumpJSON(env)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", capture.ErrUnreadable, err)
	}
	result, _, _, err := journalResult(p, en, env, plan, task, "session "+id)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", capture.ErrUnreadable, err)
	}
	return &conversion{task: task, env: env, plan: plan, result: result}, nil
}

func (e *Env) autoTend(args []string) error {
	const cmd = "hook auto-tend"
	opts := []opt{
		capturesRootOpt,
		{names: []string{"--data-dir"}, value: true, metavar: "PATH"},
		{names: []string{"--min-interval"}, value: true, metavar: "INTEGER", help: "Skip if last auto-tend was newer than this many seconds."},
		{names: []string{"--force"}, help: "Ignore the min-interval warden."},
		{names: []string{"--skip-distill"}, help: "Convert captures-to-traces but don't run tend afterwards."},
		{names: []string{"--allow-shell-decomposition"}, neg: "--no-allow-shell-decomposition",
			help: "Let the envelope admit compound shell (ADR-0010)."},
	}
	p, err := parseArgs(args, opts, 0)
	if err != nil {
		return e.usage(cmd, err)
	}
	if p.help {
		return e.cmdHelp(cmd, "", "Close the captures->traces->distillation loop in one cron-friendly call.", opts)
	}
	minInterval, err := clickInt(p, "--min-interval", 3600)
	if err != nil {
		return e.usage(cmd, err)
	}
	dataDir := p.str("--data-dir", e.dataHome())
	roots := e.captureRoots(p, dataDir)
	force := p.flag("--force")
	cfg, err := config.Load(filepath.Join(dataDir, "config.yaml"))
	if errors.Is(err, config.ErrInvalid) {
		e.errf("daisugi %s: pydantic_core._pydantic_core.ValidationError: the config file does not validate\n", cmd)
		return exit(1)
	}
	if err != nil {
		return e.refuse(cmd, fmt.Errorf("the config file is not one this binary reads: %w", err))
	}
	if !force && (cfg.AutoTend == nil || !*cfg.AutoTend) {
		e.out("skipped: background distillation is off. Run `daisugi install` to opt in, or pass --force to tend once anyway.\n")
		return nil
	}
	stamp := filepath.Join(dataDir, ".hook-auto-tend-last-run")
	now := nowSeconds()
	last, err := readStamp(stamp)
	if err != nil {
		return e.failPy(cmd, err)
	}
	if !force && now-last < float64(minInterval) {
		e.out("skipped: last run %ds ago (< --min-interval=%d); use --force to override\n", int64(now-last), minInterval)
		return nil
	}
	decompose := cfg.ShellAllowDecomposition
	if p.flagSet("--allow-shell-decomposition") {
		decompose = p.flag("--allow-shell-decomposition")
	}
	// Everything this run would convert is read and checked first, so a
	// capture this binary cannot convert changes nothing.
	sessions, err := capture.ListSessionsIn(roots)
	if err != nil {
		return e.autoTendErr(cmd, err)
	}
	// Read only: the journal is made or migrated after every refusal.
	var jr *tracejournal.Journal
	if _, err := os.Stat(filepath.Join(dataDir, "journal", "index.db")); err == nil {
		if jr, err = tracejournal.OpenReadOnly(dataDir); err != nil {
			return e.failPy(cmd, err)
		}
		defer jr.Close()
	}
	var todo []*sessionConversion
	for _, s := range sessions {
		// A session converted whole, with the placeholder task, is
		// converted again once its transcript gives the prompts to cut it
		// at.
		redo := false
		if jr != nil {
			task, done, err := jr.ConvertedTask(s.ID)
			if err != nil {
				return e.failPy(cmd, err)
			}
			if !done {
				// Converted to a trace that is gone counts as converted.
				if done, err = jr.IsConverted(s.ID); err != nil {
					return e.failPy(cmd, err)
				}
				if done {
					continue
				}
			} else if !capture.IsPlaceholderTask(task) {
				continue
			} else {
				redo = true
			}
		}
		c, err := prepareConversion(s, s.Root, pando.WardenHome(), decompose, redo)
		if err != nil {
			return e.autoTendErr(cmd, err)
		}
		if redo && (c.skip != "" || len(c.parts) == 0) {
			continue
		}
		todo = append(todo, c)
	}
	nconv := 0
	for _, c := range todo {
		if c.skip == "" {
			nconv += len(c.parts)
		}
	}
	// The model the tend may use; nil means it waits.
	choice := autoTendModel(cfg, dataDir)
	if choice != nil && !p.flag("--skip-distill") {
		// The tend that follows the conversions must not refuse after
		// they are written: its checks run now, with the conversions
		// counted in.
		if _, err := e.tendCheck(dataDir, choice.Model, 3, 30, false, nconv, nowSeconds()); err != nil {
			// Daisugi() raises only after the conversions, in Python; that
			// one is reported when tend runs.
			var raised *raisedError
			if !errors.As(err, &raised) {
				return err
			}
		}
	}
	// The trace ids are drawn before the first write, so a failed draw
	// changes nothing.
	ids := map[string][]string{}
	for _, c := range todo {
		if c.skip != "" {
			continue
		}
		for range c.parts {
			h, err := randHex8()
			if err != nil {
				return e.failPy(cmd, err)
			}
			ids[c.session.ID] = append(ids[c.session.ID], h)
		}
	}
	if jr != nil {
		jr.Close()
	}
	j, err := tracejournal.Open(dataDir)
	if err != nil {
		return e.failPy(cmd, err)
	}
	defer j.Close()
	var converted []string
	for _, s := range sessions {
		c := findConversion(todo, s.ID)
		if c == nil {
			continue
		}
		if c.skip != "" {
			e.errf("  skipped %s: %s\n", s.ID, c.skip)
			continue
		}
		var traceIDs []string
		for k, part := range c.parts {
			created := time.Now().UTC().Format("2006-01-02T15:04:05Z")
			traceID := created[:10] + "-" + ids[s.ID][k]
			if err := j.LogTrace(part.task, part.env, part.plan, part.result, traceID, created, part.origin, part.ctx); err != nil {
				return e.autoTendErr(cmd, err)
			}
			traceIDs = append(traceIDs, traceID)
		}
		last := traceIDs[len(traceIDs)-1]
		if err := j.MarkConverted(s.ID, last, nowSeconds()); err != nil {
			return e.failPy(cmd, err)
		}
		converted = append(converted, last)
		e.out("  converted %s → %s\n", s.ID, strings.Join(traceIDs, ", "))
	}
	e.out("converted %d sessions\n", len(converted))
	if !p.flag("--skip-distill") {
		if err := e.autoTendStages(dataDir, choice, force); err != nil {
			return err
		}
		// The distill stage's lease would linger on the card through its
		// TTL, and the night's Pando claim would queue behind it.
		e.closeLeasers()
		e.autoTendPando(dataDir)
	}
	e.autoTendCalls(dataDir, time.Now())
	if err := os.MkdirAll(dataDir, 0o777); err != nil {
		return e.failPy(cmd, err)
	}
	if err := os.WriteFile(stamp, []byte(pyjson.FloatRepr(now)), 0o666); err != nil {
		return e.failPy(cmd, err)
	}
	return nil
}

// runTendQuiet is Daisugi(data_dir=..., model=...).tend() as auto-tend
// runs it: the defaults, and a failure reported as "tend failed" rather
// than raised.
func (e *Env) runTendQuiet(dataDir, model string) (*tendReport, error) {
	e.tendFailed = true
	defer func() { e.tendFailed = false }()
	rep, err := e.runTend(dataDir, model, 3, 30, false, nil)
	if err != nil {
		if e.raised {
			return nil, err
		}
		var x *exitError
		if errors.As(err, &x) && x.code == 1 {
			// runTend printed its reason as the command's error; auto-tend
			// catches the exception and goes on.
			return nil, nil
		}
		return nil, err
	}
	return &rep, nil
}

func findConversion(todo []*sessionConversion, id string) *sessionConversion {
	for _, c := range todo {
		if c.session.ID == id {
			return c
		}
	}
	return nil
}

// randRead is crypto/rand.Read; a test replaces it.
var randRead = rand.Read

// randHex8 is secrets.token_hex(4). A failed read is an error, never a
// fixed id.
func randHex8() (string, error) {
	b := make([]byte, 4)
	if _, err := randRead(b); err != nil {
		return "", fmt.Errorf("no random trace id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func (e *Env) autoTendErr(cmd string, err error) error {
	if errors.Is(err, capture.ErrUnreadable) || errors.Is(err, tracejournal.ErrUnreadable) {
		return e.refuse(cmd, err)
	}
	return e.failPy(cmd, err)
}

// tendFailure is how auto-tend reports a tend that raised: "tend failed:
// <exception class name>: <message>".
func tendFailure(msg string) string {
	head, rest, found := strings.Cut(msg, ": ")
	if found && !strings.Contains(head, " ") {
		if i := strings.LastIndex(head, "."); i >= 0 {
			head = head[i+1:]
		}
		return "tend failed: " + head + ": " + rest
	}
	return "tend failed: " + msg
}

var _ = pystr.Repr
