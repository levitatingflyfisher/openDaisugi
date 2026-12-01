package job

import (
	"embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/pyyaml"
)

// Promotion and demotion: a job's llm step that repeats becomes a script.
//
// Nothing here happens unless the self_improve setting is on.
//
// The rule, per llm step:
//
//   - Candidate. The step has stored answers in nRuns runs, and in those
//     runs it never gave two different outputs for one input.
//   - Write. One model call, the meta-job's write-script step, is given
//     the step's prompt, its schema and the stored inputs and outputs.
//   - Replay. The script runs once per stored input, under the job's own
//     envelope, in a scratch folder that holds only that run's stored
//     inputs. Every output must equal the stored one.
//   - Swap. A new revision of job.yaml: the step's kind is script, its run
//     is the new script, and the llm settings are kept under
//     promoted_from. The revision is a commit when the job folder is in a
//     git work tree; otherwise the file before it is kept as job.yaml.<n>.
//   - Demote. A promoted script that fails in demoteAfter runs goes back to
//     its llm settings, with a note.
//
// Every promotion attempt and every demotion is a run of the meta-job
// (meta-convert, beside the job's folder), with its steps, and the
// meta-job's own llm step is checked by this same rule. A step that was
// tried and not promoted is tried again only after it has nRuns new runs,
// and the wait doubles with each failed try.
//
// Limits: one hand-built run teaches nothing. A step that uses tools is
// never promoted.

const (
	nRuns       = 5
	demoteAfter = 2
	metaName    = "meta-convert"
	writeStep   = "write-script"
	stateFile   = "improve.json"
	promotedDir = "scripts/promoted"
)

var llmKeys = []string{"prompt", "schema", "model", "profiles", "tools", "captured"}

//go:embed meta
var metaAssets embed.FS

var metaFiles = []string{"job.yaml", "envelope.yaml", "prompts/write-script.md", "schemas/script.schema.json"}

// ImproveReport is what one check did. Lines has one plain line per step
// that was looked at closely. Meta is the same check on the meta-job, when
// this check made a meta-job run.
type ImproveReport struct {
	Off      bool
	Lines    []string
	Promoted []string
	Demoted  []string
	Meta     *ImproveReport
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// resolve is Path.resolve(): the absolute path with its links followed
// where they exist.
func resolve(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

// metaDirFor is the meta-job's folder: the one the caller names, else
// meta-convert beside the job's folder.
func metaDirFor(jobDir string, opts *Options) string {
	if opts.MetaDir != "" {
		return opts.MetaDir
	}
	return filepath.Join(filepath.Dir(resolve(jobDir)), metaName)
}

// seedMetaJob writes the meta-job's own files into an empty place. A
// folder that already has a job.yaml is left as it is.
func seedMetaJob(metaDir string) {
	if _, err := os.Stat(filepath.Join(metaDir, JobFile)); err == nil {
		return
	}
	for _, rel := range metaFiles {
		raw, err := metaAssets.ReadFile("meta/" + rel)
		if err != nil {
			continue
		}
		target := filepath.Join(metaDir, rel)
		_ = os.MkdirAll(filepath.Dir(target), 0o777)
		_ = os.WriteFile(target, raw, 0o666)
	}
}

func loadState(jobDir string) *pyjson.Object {
	state := readRecord(filepath.Join(RunsDir(jobDir), stateFile))
	if state == nil {
		state = obj()
	}
	if _, ok := state.Value("steps").(*pyjson.Object); !ok {
		state.Set("steps", obj())
	}
	return state
}

// attempts is the list of tries the state keeps for a step, made when it
// is not there.
type attemptList struct {
	holder *pyjson.Object
}

func attemptsOf(state *pyjson.Object, stepID string) *attemptList {
	steps := state.Value("steps").(*pyjson.Object)
	holder, _ := steps.Value(stepID).(*pyjson.Object)
	if holder == nil {
		holder = obj().Set("attempts", []any{})
		steps.Set(stepID, holder)
	}
	return &attemptList{holder}
}

func (a *attemptList) items() []any { return list(a.holder.Value("attempts")) }

func (a *attemptList) add(entry *pyjson.Object) {
	a.holder.Set("attempts", append(a.items(), entry))
}

func entryOf(record *pyjson.Object, stepID string) *pyjson.Object {
	for _, e := range list(record.Value("steps")) {
		if o, _ := e.(*pyjson.Object); o != nil && o.Value("step") == stepID {
			return o
		}
	}
	return nil
}

// pair is one stored (inputs, output) of an llm step.
type pair struct {
	run, date, stem, file string
	inputs                []any
	output                *pyjson.Object
	inputHash, outputHash string
	promptSHA, schemaSHA  string
	fenced                bool
}

// pairsOf is the stored pairs one run has for an llm step.
func pairsOf(record *pyjson.Object, stepID string) []pair {
	entry := entryOf(record, stepID)
	if entry == nil || entry.Value("kind") != "llm" {
		return nil
	}
	items := []any{entry}
	if v, has := entry.Get("items"); has {
		items = list(v)
	}
	origin, _ := record.Value("origin").(*pyjson.Object)
	fenced := origin == nil || origin.Value("fenced") != false
	var out []pair
	for _, it := range items {
		item, _ := it.(*pyjson.Object)
		outputs := []any(nil)
		if item != nil {
			outputs = list(item.Value("outputs"))
		}
		if item == nil || item.Value("status") != "ok" || len(outputs) == 0 {
			continue
		}
		first, _ := outputs[0].(*pyjson.Object)
		if first == nil {
			continue
		}
		out = append(out, pair{run: text(record, "id"), date: text(record, "date"), stem: text(item, "item"),
			file: text(item, "file"), inputs: list(item.Value("inputs")), output: first,
			inputHash: text(item, "input_hash"), outputHash: text(item, "output_hash"),
			promptSHA: text(item, "prompt_sha256"), schemaSHA: text(item, "schema_sha256"), fenced: fenced})
	}
	return out
}

func runNumber(id string) int {
	n, _ := strconv.Atoi(id)
	return n
}

// ImproveJob checks one job: it demotes a promoted script that keeps
// failing, and tries to promote each llm step that has repeated. It does
// nothing, and says so, when opts.SelfImprove is false.
func ImproveJob(jobDir string, opts *Options) *ImproveReport {
	return improveJob(jobDir, opts, false)
}

func improveJob(jobDir string, opts *Options, inner bool) *ImproveReport {
	if opts == nil || !opts.SelfImprove {
		return &ImproveReport{Off: true, Lines: []string{"self_improve is off. Nothing was done."}}
	}
	report := &ImproveReport{}
	if problems := ValidateJob(jobDir, false); len(problems) > 0 {
		report.Lines = problems
		return report
	}
	job, _ := LoadJob(jobDir)
	var runs []*pyjson.Object
	for _, r := range LoadRuns(jobDir) {
		if !pyjson.Truthy(r.Value("dry_run")) {
			runs = append(runs, r)
		}
	}
	state := loadState(jobDir)
	lastRun := "0000"
	if len(runs) > 0 {
		lastRun = text(runs[len(runs)-1], "id")
	}
	madeMetaRun := false
	for _, step := range job.Steps {
		c := &check{job: job, step: step, runs: runs, state: state, lastRun: lastRun, opts: opts, report: report}
		if step.Kind == "script" && step.PromotedFrom != nil {
			madeMetaRun = c.demotion() || madeMetaRun
		} else if step.Kind == "llm" {
			madeMetaRun = c.promotion() || madeMetaRun
		}
		// A swap rewrote job.yaml: read it again for the next step.
		if again, _ := LoadJob(jobDir); again != nil {
			job = again
		}
	}
	if state.Value("steps").(*pyjson.Object).Len() > 0 {
		_ = writeJSON(filepath.Join(RunsDir(jobDir), stateFile), state)
	}
	metaDir := metaDirFor(jobDir, opts)
	if madeMetaRun && !inner && resolve(metaDir) != resolve(jobDir) {
		// The meta-job improves by the same rule.
		report.Meta = improveJob(metaDir, opts, true)
	}
	return report
}

// check is one step of one job being looked at.
type check struct {
	job     *Job
	step    *Step
	runs    []*pyjson.Object
	state   *pyjson.Object
	lastRun string
	opts    *Options
	report  *ImproveReport
}

func (c *check) line(format string, a ...any) {
	c.report.Lines = append(c.report.Lines, c.step.ID+": "+fmt.Sprintf(format, a...))
}

// unwritable is why this binary cannot write the job file again, or "".
func (c *check) unwritable() string {
	if _, why := pyyaml.SafeDumpWide(c.job.Raw, 100); why != nil {
		return "job.yaml holds what this binary does not write again (" + why.Why + ")"
	}
	return ""
}

// --- demotion --------------------------------------------------------------

func (c *check) demotion() bool {
	job, step := c.job, c.step
	since := runNumber(scalarText(step.PromotedFrom.Value("at_run")))
	var failed []string
	for _, r := range c.runs {
		if runNumber(text(r, "id")) > since && status(entryOf(r, step.ID)) == "failed" {
			failed = append(failed, text(r, "id"))
		}
	}
	if len(failed) == 0 {
		return false
	}
	if len(failed) < demoteAfter {
		c.line("the promoted script failed in %s; %d demote it", plural(len(failed), "run"), demoteAfter)
		return false
	}
	if why := c.unwritable(); why != "" {
		c.line("not demoted: %s", why)
		return false
	}
	program := ScriptProgram(step)
	note := fmt.Sprintf("demoted on %s: %s failed in runs %s and %s", time.Now().Format("2006-01-02"), program,
		failed[len(failed)-2], failed[len(failed)-1])
	raw := rawStep(job, step.ID)
	fresh := obj()
	for _, key := range raw.Keys() {
		if in([]string{"run", "dry_run", "promoted_from", "note"}, key) {
			continue
		}
		if key != "kind" {
			fresh.Set(key, raw.Value(key))
			continue
		}
		fresh.Set("kind", "llm")
		for _, k := range llmKeys {
			if v, has := step.PromotedFrom.Get(k); has {
				fresh.Set(k, v)
			}
		}
	}
	if old := raw.Value("note"); pyjson.Truthy(old) {
		fresh.Set("note", scalarText(old)+" "+note)
	} else {
		fresh.Set("note", note)
	}
	how := writeRevision(job, step.ID, fresh, nil,
		fmt.Sprintf("job %s: demote step %s back to llm (%s)", job.Name, step.ID, note))
	attemptsOf(c.state, step.ID).add(obj().Set("at_run", c.lastRun).Set("ok", false).Set("reason", "demoted"))
	c.report.Demoted = append(c.report.Demoted, step.ID)
	c.line("demoted back to llm: %s (%s)", note, how)
	meta, _ := c.openMeta("demotion")
	if meta == nil {
		return false
	}
	meta.put(builtin("swap", "ok").Set("output_hash", fileHash(filepath.Join(job.Dir, JobFile))))
	FinishRun(meta)
	return true
}

// scalarText is str(v) of a YAML scalar.
func scalarText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case pyjson.Int:
		return x.Text
	case nil:
		return "0"
	}
	return pyjson.Dumps(v, false)
}

// --- promotion -------------------------------------------------------------

// promotion looks at one llm step. It returns whether a meta-job run was
// made.
func (c *check) promotion() bool {
	job, step := c.job, c.step
	type answered struct {
		run   *pyjson.Object
		pairs []pair
	}
	var withAnswers []answered
	for _, r := range c.runs {
		if p := pairsOf(r, step.ID); len(p) > 0 {
			withAnswers = append(withAnswers, answered{r, p})
		}
	}
	if len(withAnswers) == 0 {
		return false
	}
	attempts := attemptsOf(c.state, step.ID)
	if len(withAnswers) < nRuns {
		c.line("%d of the %d runs it needs", len(withAnswers), nRuns)
		return false
	}
	tried := attempts.items()
	fails := 0
	for i := len(tried) - 1; i >= 0; i-- {
		a, _ := tried[i].(*pyjson.Object)
		if a != nil && pyjson.Truthy(a.Value("ok")) {
			break
		}
		fails++
	}
	if fails > 0 {
		triedAt := scalarText(tried[len(tried)-1].(*pyjson.Object).Value("at_run"))
		fresh := 0
		for _, w := range withAnswers {
			if runNumber(text(w.run, "id")) > runNumber(triedAt) {
				fresh++
			}
		}
		need := nRuns << (fails - 1)
		if fresh < need {
			c.line("tried at run %s; waits for %s", triedAt, plural(need-fresh, "more run"))
			return false
		}
	}
	if len(step.Tools) > 0 {
		c.line("not promoted: a step that uses tools stays llm")
		return false
	}
	for _, s := range job.Steps {
		if s.Redo == step.ID {
			// A check sends it back on a fail: its answers are not a function
			// of its inputs alone, and a script cannot be asked again.
			c.line("not promoted: a check's on_fail redoes it")
			return false
		}
	}
	var pairs []pair
	for _, w := range withAnswers[len(withAnswers)-nRuns:] {
		pairs = append(pairs, w.pairs...)
	}
	seen := map[string]string{}
	anyFenced := false
	for _, p := range pairs {
		if out, has := seen[p.inputHash]; has && out != p.outputHash {
			c.line("gave different outputs for the same input")
			return false
		}
		if _, has := seen[p.inputHash]; !has {
			seen[p.inputHash] = p.outputHash
		}
		anyFenced = anyFenced || p.fenced
	}
	fencedCaller := c.opts.Origin != nil && c.opts.Executors != nil
	if anyFenced && !fencedCaller {
		c.line("not promoted: its runs came from a fenced caller")
		return false
	}
	stop := func(reason string, metaRun any) {
		attempts.add(obj().Set("at_run", c.lastRun).Set("ok", false).Set("reason", reason).Set("meta_run", metaRun))
		c.line("not promoted: %s", reason)
	}
	if why := c.unwritable(); why != "" {
		c.line("not promoted: %s", why)
		return false
	}
	// Unified dagcompile delegation: when DAGCompile is configured (especially
	// for near-repeat inputs where len(seen) > 1), promote through the single
	// 5-tier CPU-ARC / plain-script compiler with sandbox & variant verification.
	if c.opts.DAGCompile != nil && (len(seen) > 1 || c.opts.DAGCompile.Builder != nil) {
		return c.promoteViaDAGCompile(pairs, attempts)
	}
	if why := envelopeRefuses(job, step, promotedDir+"/"+step.ID+".py", pairs[len(pairs)-1]); why != "" {
		// Checked before the meta-job runs: a setup gap costs no model call
		// and is not counted as a try.
		c.line("not promoted: %s", why)
		return false
	}
	meta, why := c.openMeta("promotion")
	if meta == nil {
		// The meta-job cannot run, so nothing was tried: no attempt is
		// counted, and the next improve tries again once it is fixed.
		c.line("not promoted: %s", why)
		return false
	}
	metaID := text(meta.record, "id")
	program := promotedDir + "/" + step.ID + ".py"
	newRaw, runLine := promotedRaw(job, step, program, c.lastRun, metaID)
	source, reason := c.writeScript(pairs, runLine, meta)
	if reason != "" {
		meta.put(builtin("replay", "skipped"))
		meta.put(builtin("swap", "skipped"))
		FinishRun(meta)
		stop(reason, metaID)
		return true
	}
	started := time.Now()
	replayStep := &Step{ID: step.ID, Kind: "script", Run: runLine, Foreach: step.Foreach}
	reason = replay(job, c.opts, replayStep, program, source, pairs)
	took := since(started)
	sourceHash := sha256Bytes([]byte(source))
	if reason != "" {
		meta.put(builtin("replay", "failed").Set("input_hash", sourceHash).Set("duration_ms", took).Set("reason", reason))
		meta.put(builtin("swap", "skipped"))
		FinishRun(meta)
		stop(reason, metaID)
		return true
	}
	hashes := make([]string, len(pairs))
	for i, p := range pairs {
		hashes[i] = p.outputHash
	}
	sort.Strings(hashes)
	meta.put(builtin("replay", "ok").Set("input_hash", sourceHash).
		Set("output_hash", sha256Bytes([]byte(pyjson.Dumps(hashes, true)))).Set("duration_ms", took))
	target := filepath.Join(job.Dir, program)
	_ = os.MkdirAll(filepath.Dir(target), 0o777)
	_ = os.WriteFile(target, []byte(source), 0o666)
	_ = os.Chmod(target, 0o755)
	distinct := map[string]bool{}
	for _, p := range pairs {
		distinct[p.run] = true
	}
	n := len(distinct)
	how := writeRevision(job, step.ID, newRaw, []string{program},
		fmt.Sprintf("job %s: promote step %s to a script (replayed %s)", job.Name, step.ID, plural(n, "run")))
	meta.put(builtin("swap", "ok").Set("input_hash", sourceHash).Set("output_hash", fileHash(filepath.Join(job.Dir, JobFile))))
	FinishRun(meta)
	attempts.add(obj().Set("at_run", c.lastRun).Set("ok", true).Set("meta_run", metaID))
	c.report.Promoted = append(c.report.Promoted, step.ID)
	c.line("promoted to %s: replayed %s (%s)", program, plural(n, "run"), how)
	return true
}

func fileHash(path string) string {
	raw, _ := os.ReadFile(path)
	return sha256Bytes(raw)
}

// builtin is an entry for a step daisugi does itself in a meta-job run.
func builtin(stepID, status string) *pyjson.Object {
	return obj().Set("step", stepID).Set("kind", "script").Set("builtin", true).Set("status", status).
		Set("input_hash", nil).Set("output_hash", nil).Set("exit", nil).Set("validation", nil).Set("duration_ms", 0.0)
}

func rawStep(job *Job, stepID string) *pyjson.Object {
	for _, s := range list(job.Raw.Value("steps")) {
		if o, _ := s.(*pyjson.Object); o != nil && o.Value("id") == stepID {
			return o
		}
	}
	return obj()
}

func strs(items []string) []any {
	out := make([]any, len(items))
	for i, s := range items {
		out[i] = s
	}
	return out
}

// promotedArgs is the inputs a promoted script is given, after its
// output: the file (for a foreach step), then the inputs as the job file
// writes them.
func promotedArgs(step *Step) []string {
	var args []string
	if step.Foreach != "" {
		args = append(args, "{file}")
	}
	return append(args, step.Inputs...)
}

// promotedRaw is the step's mapping after a promotion, and its run line:
// the script, the output, then (for a foreach step) the file, then the
// inputs as the job file writes them.
// envelopeRefuses says why the job's envelope would refuse the promoted
// script, or "".
func envelopeRefuses(job *Job, step *Step, program string, p pair) string {
	env, bad := ReadEnvelope(job.Dir)
	if env == nil {
		return bad
	}
	_, runLine := promotedRaw(job, step, program, "", "")
	replayStep := &Step{ID: step.ID, Kind: "script", Run: runLine, Foreach: step.Foreach}
	if StepRefusal(job, replayStep, env, ScriptCommand(replayStep, p.date, p.stem, p.file, false)) == "" {
		return ""
	}
	return "the job's envelope does not allow " + program + "; add it to shell_allowlist"
}

func promotedRaw(job *Job, step *Step, program, atRun, metaRun string) (*pyjson.Object, string) {
	runLine := shlexJoin(append([]string{program, step.Outputs[0]}, promotedArgs(step)...))
	raw := rawStep(job, step.ID)
	kept := obj()
	for _, k := range llmKeys {
		if v, has := raw.Get(k); has {
			kept.Set(k, v)
		}
	}
	fresh := obj()
	for _, key := range raw.Keys() {
		if in(llmKeys, key) {
			continue
		}
		if key == "kind" {
			fresh.Set("kind", "script").Set("run", runLine)
		} else {
			fresh.Set(key, raw.Value(key))
		}
	}
	fresh.Set("promoted_from", kept.Set("at_run", atRun).Set("meta_run", metaRun))
	return fresh, runLine
}

// openMeta starts a run of the meta-job for the step. It returns the run,
// or a line that says why there is none.
func (c *check) openMeta(purpose string) (*run, string) {
	metaDir := metaDirFor(c.job.Dir, c.opts)
	seedMetaJob(metaDir)
	name := filepath.Base(metaDir)
	if len(ValidateJob(metaDir, false)) > 0 {
		return nil, fmt.Sprintf("the meta-job in %s has problems; run `daisugi job validate` on it", name)
	}
	metaJob, _ := LoadJob(metaDir)
	env, _ := ReadEnvelope(metaDir)
	write := metaJob.Step(writeStep)
	if write == nil || write.Kind != "llm" || len(write.Inputs) == 0 || write.Foreach != "" {
		if purpose == "promotion" {
			return nil, fmt.Sprintf("the meta-job in %s has no llm step `%s`", name, writeStep)
		}
	}
	date := fmt.Sprintf("%s-%s-%s-%s", time.Now().Format("2006-01-02"), c.job.Name, c.step.ID, c.lastRun)
	extra := obj().Set("purpose", purpose).Set("target", obj().Set("job", c.job.Name).Set("step", c.step.ID))
	r, err := startRun(metaJob, env, c.opts, date, false, extra)
	if err != nil {
		return nil, "the meta-job's run cannot be recorded: " + err.Error()
	}
	return r, ""
}

func blobText(jobDir, digest string) string {
	if digest == "" {
		return ""
	}
	raw, _ := readBlob(jobDir, digest)
	return pystr.DecodeReplace(raw)
}

// writeScript runs the meta-job's write-script step for the step. It
// returns the script's source, or a reason.
func (c *check) writeScript(pairs []pair, runLine string, meta *run) (string, string) {
	job, step := c.job, c.step
	write := meta.job.Step(writeStep)
	first := pairs[len(pairs)-1]
	stored := make([]any, len(pairs))
	for i, p := range pairs {
		inputs := obj()
		for _, row := range p.inputs {
			if r, _ := row.(*pyjson.Object); r != nil {
				inputs.Set(text(r, "path"), blobText(job.Dir, text(r, "sha256")))
			}
		}
		stored[i] = obj().Set("date", p.date).Set("item", p.stem).Set("inputs", inputs).
			Set("output", blobText(job.Dir, text(p.output, "sha256")))
	}
	request := obj().Set("job", job.Name).Set("step", step.ID).Set("prompt", blobText(job.Dir, first.promptSHA)).
		Set("schema", blobText(job.Dir, first.schemaSHA)).Set("run", runLine).
		Set("inputs", strs(promotedArgs(step))).Set("runs", stored)
	_ = writeJSON(filepath.Join(meta.job.Dir, Fill(write.Inputs[0], meta.date(), "", "")), request)
	started := time.Now()
	// The request carries the target step's inputs, so the target's
	// `captured` mark binds this call too.
	entry := runLLM(meta, write, "", "", step.Captured || write.Captured, "")
	entry.Set("duration_ms", since(started))
	meta.put(entry)
	if status(entry) != "ok" {
		validation := "None"
		if v, ok := entry.Value("validation").(string); ok {
			validation = v
		}
		return "", fmt.Sprintf("the meta-job's %s step failed (%s)", writeStep, validation)
	}
	out := readRecord(filepath.Join(meta.job.Dir, Fill(write.Outputs[0], meta.date(), "", "")))
	source := ""
	if out != nil {
		source, _ = out.Value("source").(string)
	}
	if pystr.Strip(source) == "" {
		return "", "the model wrote no script"
	}
	return source, ""
}

// replay runs the script once per stored pair, each in a scratch folder
// that holds only that run's stored inputs, under the job's envelope. It
// returns "" when every output equals the stored one, else the reason.
func replay(job *Job, opts *Options, step *Step, program, source string, pairs []pair) string {
	env, bad := ReadEnvelope(job.Dir)
	if env == nil {
		return bad
	}
	base := filepath.Join(RunsDir(job.Dir), "replay")
	if err := os.MkdirAll(base, 0o777); err != nil {
		return "the replay folder cannot be made"
	}
	scratch, err := os.MkdirTemp(base, "tmp")
	if err != nil {
		return "the replay folder cannot be made"
	}
	defer func() {
		_ = os.RemoveAll(scratch)
		_ = os.Remove(base)
	}()
	ctx := &run{job: job, env: env, opts: opts, record: obj(), dir: scratch}
	for n, p := range pairs {
		root := filepath.Join(scratch, fmt.Sprintf("%03d", n))
		target := filepath.Join(root, program)
		_ = os.MkdirAll(filepath.Dir(target), 0o777)
		_ = os.WriteFile(target, []byte(source), 0o666)
		_ = os.Chmod(target, 0o755)
		for _, row := range p.inputs {
			r, _ := row.(*pyjson.Object)
			if r == nil {
				continue
			}
			place := filepath.Join(root, text(r, "path"))
			raw, _ := readBlob(job.Dir, text(r, "sha256"))
			_ = os.MkdirAll(filepath.Dir(place), 0o777)
			_ = os.WriteFile(place, raw, 0o666)
		}
		outPath := filepath.Join(root, text(p.output, "path"))
		_ = os.MkdirAll(filepath.Dir(outPath), 0o777)
		command := ScriptCommand(step, p.date, p.stem, p.file, false)
		state, _, reason := runCommand(ctx, fmt.Sprintf("replay-%d", n), command, root, filepath.Join(root, "replay.log"))
		if state == "rejected" {
			return "outside the envelope: " + reason
		}
		if state != "ok" {
			return fmt.Sprintf("the script failed on the stored input of run %s (%s)", p.run, reason)
		}
		want, _ := readBlob(job.Dir, text(p.output, "sha256"))
		got, err := os.ReadFile(outPath)
		if err != nil {
			return fmt.Sprintf("the script wrote no output (run %s)", p.run)
		}
		if !sameOutput(got, want) {
			return fmt.Sprintf("the script's output differs from the stored one (run %s)", p.run)
		}
	}
	return ""
}

// sameOutput is equal as JSON values; the layout of the file does not
// count.
func sameOutput(got, want []byte) bool {
	a, err1 := pyjson.Loads(string(got))
	b, err2 := pyjson.Loads(string(want))
	if err1 != nil || err2 != nil {
		return string(got) == string(want)
	}
	return pyEq(a, b)
}

// --- the job file's revisions ------------------------------------------------

func git(dir string, args ...string) (string, bool) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return string(out), err == nil
}

func inGit(jobDir string) bool {
	out, ok := git(jobDir, "rev-parse", "--is-inside-work-tree")
	return ok && strings.TrimSpace(out) == "true"
}

// The project's git identity, for a repo that has none of its own.
const (
	gitName  = "OpenDaisugi Contributors"
	gitEmail = "opendaisugi@users.noreply.github.com"
)

// identityArgs gives the project's identity as -c options when the repo
// has no name or email of its own. A repo's own identity always wins.
func identityArgs(dir string) []string {
	name, okName := git(dir, "config", "user.name")
	email, okEmail := git(dir, "config", "user.email")
	if okName && okEmail && strings.TrimSpace(name) != "" && strings.TrimSpace(email) != "" {
		return nil
	}
	return []string{"-c", "user.name=" + gitName, "-c", "user.email=" + gitEmail}
}

// DumpJob is the text of a job file for job.Raw: the comment lines the
// file began with, then the mapping in its own key order.
func DumpJob(job *Job) (string, bool) {
	body, why := pyyaml.SafeDumpWide(job.Raw, 100)
	return job.Header + body, why == nil
}

// writeRevision writes job.yaml with one step replaced. In a git work
// tree the change is one commit of job.yaml and paths; otherwise, or when
// the commit does not go through, the file before the change is kept as
// job.yaml.<n>. It returns a few words that say which.
func writeRevision(job *Job, stepID string, newRaw *pyjson.Object, paths []string, message string) string {
	path := filepath.Join(job.Dir, JobFile)
	before, _ := os.ReadFile(path)
	steps := list(job.Raw.Value("steps"))
	for i, raw := range steps {
		if o, _ := raw.(*pyjson.Object); o != nil && o.Value("id") == stepID {
			steps[i] = newRaw
		}
	}
	if body, ok := DumpJob(job); ok {
		_ = os.WriteFile(path, []byte(body), 0o666)
	}
	if inGit(job.Dir) {
		names := append([]string{JobFile}, paths...)
		if _, ok := git(job.Dir, append([]string{"add", "--"}, names...)...); ok {
			commit := append(identityArgs(job.Dir), "commit", "-q", "-m", message, "--")
			if _, ok := git(job.Dir, append(commit, names...)...); ok {
				return "committed"
			}
		}
	}
	n := 1
	for {
		if _, err := os.Lstat(fmt.Sprintf("%s.%d", path, n)); err != nil {
			break
		}
		n++
	}
	_ = os.WriteFile(fmt.Sprintf("%s.%d", path, n), before, 0o666)
	return fmt.Sprintf("the file before it is %s.%d", JobFile, n)
}
