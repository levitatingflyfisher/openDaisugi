// Package job is the job unit (opendaisugi.job): a repeated piece of work
// as a graph of steps. A job is a folder with a job.yaml and an
// envelope.yaml. Each step is a script, one model call, or a question to a
// person. Steps pass data as files in the job's folder. Every run is
// recorded in runs/ and journaled as one trace.
//
// The file follows the oracle line for line: spec.go is spec.py, schema.go
// schema.py, run.go run.py and improve.go improve.py.
package job

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/pyyaml"
	"daisugi-verify/internal/supervise"
	"daisugi-verify/internal/verify"
)

const (
	JobFile      = "job.yaml"
	EnvelopeFile = "envelope.yaml"
)

var (
	Kinds  = []string{"script", "llm", "human"}
	Days   = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	Tools  = []string{"search"}
	dryRun = []string{"flag", "skip"}
	// The keys of a script step's on_fail.
	onFailKeys = []string{"redo", "from"}

	jobKeys    = []string{"name", "description", "given", "steps"}
	commonKeys = []string{"id", "kind", "depends_on", "inputs", "outputs", "foreach", "days", "when", "why", "note",
		"promoted_from", "on_fail"}
	kindKeys = map[string][]string{
		"script": {"run", "dry_run", "network"},
		"llm":    {"prompt", "schema", "model", "profiles", "tools", "captured"},
		"human":  {"question"},
	}

	// Python's `$` also matches before a last newline.
	idRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\n?\z`)
	dateRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(-[a-z0-9][a-z0-9-]*)?\n?\z`)
	placeRe = regexp.MustCompile(`\{([^{}]*)\}`)
)

// Step is one step of a job, as the file states it.
type Step struct {
	ID        string
	Kind      string
	DependsOn []string
	Inputs    []string
	Outputs   []string
	Foreach   string
	Days      []string
	When      string
	// script
	Run     string
	DryRun  string
	Network bool
	// on_fail: the llm step a non-zero exit sends back once, and the file
	// that names its items (empty: every item).
	Redo     string
	RedoFrom string
	// llm
	Prompt   string
	Schema   string
	Model    string
	Profiles []string
	Tools    []string
	Captured bool
	// human
	Question string
	// The llm settings a promoted script step came from, or nil.
	PromotedFrom *pyjson.Object
}

// Job is a job: its folder, its name, its steps in file order, and the
// file's own mapping and leading comment lines (kept so a new revision
// can be written).
type Job struct {
	Dir    string
	Name   string
	Steps  []*Step
	Raw    *pyjson.Object
	Header string
	Given  []string
}

// Step is the step with this id, or nil.
func (j *Job) Step(id string) *Step {
	for _, s := range j.Steps {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// ValidDate reports a run's date: YYYY-MM-DD, or that with a lower-case
// suffix (2026-11-16-dryrun), which keeps a trial's files apart.
func ValidDate(text string) bool {
	if !dateRe.MatchString(text) {
		return false
	}
	_, err := time.Parse("2006-01-02", text[:10])
	return err == nil
}

// ProfileList is profiles.profile_list: why a list of profile names is
// not one, or "".
func ProfileList(names []string) string {
	seen := map[string]bool{}
	for _, n := range names {
		if !agentprof.ValidName(n) {
			return fmt.Sprintf("profile name %s is not valid (use 1 to 64 of A-Z a-z 0-9 . _ -)", pystr.Repr(n))
		}
		if seen[n] {
			return fmt.Sprintf("profile %s is named twice", n)
		}
		seen[n] = true
	}
	return ""
}

// strList is _str_list: nil for a value that is no list of names.
func strList(v any) ([]string, bool) {
	if v == nil {
		return []string{}, true
	}
	list, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, ok := x.(string)
		if !ok || s == "" {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// pathProblem is why path is not a path inside the job folder, or "".
func pathProblem(path string, allowed ...string) string {
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, "~") || in(strings.Split(path, "/"), "..") {
		return fmt.Sprintf("the path %s must stay inside the job folder", path)
	}
	for _, m := range placeRe.FindAllStringSubmatch(path, -1) {
		if !in(allowed, m[1]) {
			return fmt.Sprintf("the path %s uses {%s}, which is not filled here", path, m[1])
		}
	}
	return ""
}

// readText is Path.read_text(encoding="utf-8"): the text with its line
// ends as "\n". ok is false for a file that cannot be read or is not
// UTF-8.
func readText(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(raw) {
		return "", false
	}
	return strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n"), true
}

// loadYAML is yaml.safe_load of a file: the value, or the problem's text
// after "<name> is not YAML: ".
func loadYAML(text string) (any, string) {
	v, exc, why := pyyaml.Load(text)
	if why != nil {
		return nil, "this binary does not read it (" + why.Why + ")"
	}
	if exc != nil {
		return nil, pyyaml.FirstLine(exc)
	}
	return v, ""
}

// ReadJobFile is the mapping in job.yaml and the comment lines above it.
func ReadJobFile(jobDir string) (*pyjson.Object, string, []string) {
	text, ok := readText(filepath.Join(jobDir, JobFile))
	if !ok {
		return nil, "", []string{JobFile + " is missing"}
	}
	v, bad := loadYAML(text)
	if bad != "" {
		return nil, "", []string{JobFile + " is not YAML: " + bad}
	}
	raw, ok := v.(*pyjson.Object)
	if !ok {
		return nil, "", []string{JobFile + " must be a mapping with `name` and `steps`"}
	}
	var head []string
	for _, line := range pystr.Splitlines(text) {
		if strings.HasPrefix(line, "#") || pystr.Strip(line) == "" {
			head = append(head, line)
		} else {
			break
		}
	}
	header := strings.TrimRight(strings.Join(head, "\n"), "\n")
	if pystr.Strip(header) == "" {
		return raw, "", nil
	}
	return raw, header + "\n\n", nil
}

// keyText is a mapping's key as Python prints it: a key that is not text
// is marked by the YAML reader.
func keyText(k string) string { return strings.TrimPrefix(k, "\x00") }

// LoadJob reads the job file and checks its shape and its graph. The
// files it names are checked by ValidateJob. The job is nil when the file
// cannot be read at all.
func LoadJob(jobDir string) (*Job, []string) {
	raw, header, problems := ReadJobFile(jobDir)
	if raw == nil {
		return nil, problems
	}
	for _, key := range raw.Keys() {
		if !in(jobKeys, key) {
			problems = append(problems, fmt.Sprintf("unknown key `%s`", keyText(key)))
		}
	}
	name, ok := raw.Value("name").(string)
	if !ok || !idRe.MatchString(name) {
		problems = append(problems, "`name` must be lower-case letters, digits and hyphens")
		name = ""
	}
	items, ok := raw.Value("steps").([]any)
	if !ok || len(items) == 0 {
		problems = append(problems, "`steps` must be a list with at least one step")
		items = nil
	}
	var steps []*Step
	seen := map[string]bool{}
	for n, item := range items {
		step, found := readStep(item, n+1, seen)
		problems = append(problems, found...)
		if step != nil {
			steps = append(steps, step)
		}
	}
	ids := map[string]bool{}
	for _, s := range steps {
		ids[s.ID] = true
	}
	unknown := false
	for _, s := range steps {
		for _, dep := range s.DependsOn {
			if !ids[dep] {
				problems = append(problems, fmt.Sprintf("%s: depends on unknown step %s", s.ID, pystr.Repr(dep)))
				unknown = true
			}
		}
	}
	given, ok := strList(raw.Value("given"))
	if !ok {
		problems = append(problems, "`given` must be a list of paths")
		given = nil
	}
	for _, path := range given {
		if bad := pathProblem(path, "date"); bad != "" {
			problems = append(problems, bad)
		}
	}
	job := &Job{Dir: jobDir, Name: name, Steps: steps, Raw: raw, Header: header, Given: given}
	if !unknown {
		if _, left := order(steps); len(left) > 0 {
			problems = append(problems, "cycle among: "+strings.Join(left, ", "))
		} else {
			problems = append(problems, onFailProblems(steps)...)
		}
	}
	return job, problems
}

func readStep(item any, n int, seen map[string]bool) (*Step, []string) {
	o, ok := item.(*pyjson.Object)
	if !ok {
		return nil, []string{fmt.Sprintf("step %d: must be a mapping", n)}
	}
	sid, ok := o.Value("id").(string)
	if !ok || !idRe.MatchString(sid) {
		return nil, []string{fmt.Sprintf("step %d: the id %s must be lower-case letters, digits and hyphens", n,
			pmodel.Repr(o.Value("id")))}
	}
	if seen[sid] {
		return nil, []string{fmt.Sprintf("step %d: the id %s is used twice", n, pystr.Repr(sid))}
	}
	seen[sid] = true
	kind, ok := o.Value("kind").(string)
	if !ok || !in(Kinds, kind) {
		return nil, []string{fmt.Sprintf("%s: unknown kind %s", sid, pmodel.Repr(o.Value("kind")))}
	}
	var out []string
	add := func(format string, a ...any) { out = append(out, sid+": "+fmt.Sprintf(format, a...)) }
	for _, key := range o.Keys() {
		if !in(commonKeys, key) && !in(kindKeys[kind], key) {
			add("unknown key `%s`", keyText(key))
		}
	}
	step := &Step{ID: sid, Kind: kind}
	for _, f := range []struct {
		key string
		dst *[]string
	}{{"depends_on", &step.DependsOn}, {"inputs", &step.Inputs}, {"outputs", &step.Outputs},
		{"days", &step.Days}, {"tools", &step.Tools}, {"profiles", &step.Profiles}} {
		v, has := o.Get(f.key)
		if !has {
			continue
		}
		if got, ok := strList(v); ok {
			*f.dst = got
		} else {
			add("`%s` must be a list of names", f.key)
		}
	}
	for _, f := range []struct {
		key string
		dst *string
	}{{"foreach", &step.Foreach}, {"when", &step.When}, {"run", &step.Run}, {"dry_run", &step.DryRun},
		{"prompt", &step.Prompt}, {"schema", &step.Schema}, {"model", &step.Model}, {"question", &step.Question}} {
		v, has := o.Get(f.key)
		if !has {
			continue
		}
		if s, ok := v.(string); ok && pystr.Strip(s) != "" {
			*f.dst = pystr.Strip(s)
		} else {
			add("`%s` must be text", f.key)
		}
	}
	for _, f := range []struct {
		key string
		dst *bool
	}{{"captured", &step.Captured}, {"network", &step.Network}} {
		v, has := o.Get(f.key)
		if !has {
			continue
		}
		if b, ok := v.(bool); ok {
			*f.dst = b
		} else {
			add("`%s` must be true or false", f.key)
		}
	}
	if v, has := o.Get("on_fail"); has {
		out = append(out, readOnFail(v, step, kind)...)
	}
	if v, has := o.Get("promoted_from"); has {
		if p, ok := v.(*pyjson.Object); ok && kind == "script" {
			step.PromotedFrom = p
		} else {
			add("`promoted_from` belongs to a promoted script step")
		}
	}
	for _, day := range step.Days {
		if !in(Days, day) {
			add("unknown day %s (use %s)", pystr.Repr(day), strings.Join(Days, ", "))
		}
	}
	for _, tool := range step.Tools {
		if !in(Tools, tool) {
			add("unknown tool %s", pystr.Repr(tool))
		}
	}
	if step.DryRun != "" && !in(dryRun, step.DryRun) {
		add("`dry_run` is `flag` or `skip`")
	}
	if kind == "script" && step.Run == "" {
		add("a script step needs `run`")
	}
	if kind == "llm" {
		if step.Prompt == "" {
			add("an llm step needs `prompt`")
		}
		if step.Schema == "" {
			add("an llm step needs `schema`")
		}
		if v, has := o.Get("profiles"); has && len(step.Profiles) == 0 {
			if _, ok := strList(v); ok {
				add("`profiles` names no profile")
			}
		}
		if step.Model != "" && len(step.Profiles) > 0 {
			add("name a `model` or `profiles`, not both")
		}
		if len(step.Profiles) > 0 {
			if bad := ProfileList(step.Profiles); bad != "" {
				add("%s", bad)
			}
		}
	}
	if kind == "human" && step.Question == "" {
		add("a human step needs `question`")
	}
	if kind != "script" && len(step.Outputs) != 1 {
		article := "a"
		if kind == "llm" {
			article = "an"
		}
		add("%s %s step has exactly one output", article, kind)
	}
	if kind == "human" && step.Foreach != "" {
		add("a human step has no `foreach`")
	}
	places := []string{"date"}
	if step.Foreach != "" {
		places = []string{"date", "stem"}
	}
	paths := append(append(append([]string{}, step.Inputs...), step.Outputs...), step.Prompt, step.Schema)
	for _, path := range paths {
		if path == "" {
			continue
		}
		if bad := pathProblem(path, places...); bad != "" {
			add("%s", bad)
		}
	}
	for _, path := range step.Outputs {
		if hasMagic(path) {
			add("the output %s must be one path, not a pattern", path)
		}
	}
	if step.When != "" {
		if bad := pathProblem(step.When, "date"); bad != "" {
			add("`when` %s", bad)
		}
	}
	if step.Foreach != "" {
		if bad := pathProblem(step.Foreach, "date"); bad != "" {
			add("%s", bad)
		}
		all := true
		for _, o := range step.Outputs {
			all = all && strings.Contains(o, "{stem}")
		}
		if len(step.Outputs) > 0 && !all {
			add("a foreach step's outputs need {stem}, or each file would overwrite the last")
		}
	}
	if step.Run != "" {
		words, err := verify.ShlexSplit(step.Run)
		if err != nil || len(words) == 0 {
			add("`run` does not read as a command")
		} else {
			if bad := pathProblem(words[0]); bad != "" {
				add("%s", bad)
			}
			runPlaces := []string{"date"}
			if step.Foreach != "" {
				runPlaces = []string{"date", "stem", "file"}
			}
			for _, word := range words[1:] {
				for _, m := range placeRe.FindAllStringSubmatch(word, -1) {
					if !in(runPlaces, m[1]) {
						add("`run` uses {%s}, which is not filled here", m[1])
					}
				}
			}
		}
	}
	return step, out
}

// readOnFail reads a step's on_fail into step.Redo and step.RedoFrom.
// Whether Redo names an llm step this one depends on is checked once the
// graph is read.
func readOnFail(v any, step *Step, kind string) []string {
	sid := step.ID
	shape := sid + ": `on_fail` must be a mapping with `redo` and an optional `from`"
	if kind != "script" {
		return []string{sid + ": `on_fail` belongs to a script step"}
	}
	o, ok := v.(*pyjson.Object)
	if !ok {
		return []string{shape}
	}
	redo, ok := o.Value("redo").(string)
	if !ok {
		return []string{shape}
	}
	var out []string
	for _, key := range o.Keys() {
		if !in(onFailKeys, key) {
			out = append(out, fmt.Sprintf("%s: `on_fail` has an unknown key `%s`", sid, keyText(key)))
		}
	}
	step.Redo = pystr.Strip(redo)
	if step.Redo == "" {
		out = append(out, shape)
	}
	if src, has := o.Get("from"); has {
		if t, ok := src.(string); ok && pystr.Strip(t) != "" {
			step.RedoFrom = pystr.Strip(t)
		} else {
			out = append(out, sid+": `on_fail.from` must be text")
		}
	}
	if step.Foreach != "" {
		out = append(out, sid+": a foreach step has no `on_fail`")
	}
	return out
}

// onFailProblems is the on_fail checks that need the whole graph: redo
// names an llm step this step depends on, directly or not, and from is
// one path this step writes.
func onFailProblems(steps []*Step) []string {
	byID := map[string]*Step{}
	for _, s := range steps {
		byID[s.ID] = s
	}
	var out []string
	for _, s := range steps {
		if s.Redo != "" {
			seen := map[string]bool{}
			todo := append([]string{}, s.DependsOn...)
			for len(todo) > 0 {
				dep := todo[len(todo)-1]
				todo = todo[:len(todo)-1]
				if d, ok := byID[dep]; ok && !seen[dep] {
					seen[dep] = true
					todo = append(todo, d.DependsOn...)
				}
			}
			target := byID[s.Redo]
			if !seen[s.Redo] || target == nil || target.Kind != "llm" {
				out = append(out, s.ID+": `on_fail.redo` must name an llm step this step depends on, directly or not")
			}
		}
		if src := s.RedoFrom; src != "" {
			made := false
			for _, o := range s.Outputs {
				made = made || makes(o, src)
			}
			if bad := pathProblem(src, "date"); bad != "" {
				out = append(out, fmt.Sprintf("%s: `on_fail.from` %s", s.ID, bad))
			} else if hasMagic(src) || strings.HasSuffix(src, "/") {
				out = append(out, fmt.Sprintf("%s: `on_fail.from` %s must be one path, not a pattern", s.ID, src))
			} else if !made {
				out = append(out, fmt.Sprintf("%s: `on_fail.from` %s must be a file this step writes", s.ID, src))
			}
		}
	}
	return out
}

// order is the steps in graph order: at each turn, the first step in file
// order whose dependencies are all placed. Also the ids left over (a
// cycle).
func order(steps []*Step) ([]*Step, []string) {
	var placed []*Step
	done := map[string]bool{}
	left := append([]*Step{}, steps...)
	for len(left) > 0 {
		ready := -1
		for i, s := range left {
			ok := true
			for _, d := range s.DependsOn {
				ok = ok && done[d]
			}
			if ok {
				ready = i
				break
			}
		}
		if ready < 0 {
			break
		}
		placed = append(placed, left[ready])
		done[left[ready].ID] = true
		left = append(left[:ready], left[ready+1:]...)
	}
	ids := make([]string, len(left))
	for i, s := range left {
		ids[i] = s.ID
	}
	return placed, ids
}

// StepOrder is the job's steps in the order a run takes them.
func StepOrder(job *Job) []*Step {
	placed, _ := order(job.Steps)
	return placed
}

// ancestors is every step `step` depends on, directly or through another.
func ancestors(job *Job, step *Step) []*Step {
	seen := map[string]bool{}
	var out []*Step
	todo := append([]string{}, step.DependsOn...)
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		dep := job.Step(id)
		if dep != nil && !seen[dep.ID] {
			seen[dep.ID] = true
			out = append(out, dep)
			todo = append(todo, dep.DependsOn...)
		}
	}
	return out
}

// makes reports whether a step that writes output makes the input wanted.
// Both are as written in the file, placeholders included.
func makes(output, wanted string) bool {
	if output == wanted || fnmatch(output, wanted) {
		return true
	}
	if strings.HasSuffix(wanted, "/") && fnmatch(output, wanted+"*") {
		return true
	}
	if strings.HasSuffix(output, "/") && strings.HasPrefix(wanted, output) {
		return true
	}
	return strings.Contains(output, "{stem}") && fnmatch(wanted, strings.ReplaceAll(output, "{stem}", "*"))
}

func present(jobDir, path string) bool {
	if strings.Contains(path, "{") {
		return false
	}
	return len(globRel(jobDir, path)) > 0
}

// within is job_dir / rel as pathlib joins it.
func within(jobDir, rel string) string {
	if strings.HasPrefix(rel, "/") {
		return rel
	}
	return filepath.Join(jobDir, rel)
}

// ScriptProgram is the program a script step runs: the first word of
// `run`, or "" for a line that does not read.
func ScriptProgram(step *Step) string {
	words, err := verify.ShlexSplit(step.Run)
	if err != nil || len(words) == 0 {
		return ""
	}
	return words[0]
}

// Fill is text with {date}, {stem} and {file} filled in.
func Fill(text, date, stem, file string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(text, "{date}", date), "{stem}", stem), "{file}", file)
}

func shlexJoin(words []string) string {
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = verify.ShlexQuote(w)
	}
	return strings.Join(q, " ")
}

// ScriptCommand is the shell command of a script step: its `run` line
// with the placeholders filled, each word quoted, run from the job
// folder. The program keeps the path the file gives it, so the envelope
// can name the script itself. A dry run adds --dry-run when the step says
// the program takes it.
func ScriptCommand(step *Step, date, stem, file string, dry bool) string {
	words, _ := verify.ShlexSplit(step.Run)
	for i, w := range words {
		words[i] = Fill(w, date, stem, file)
	}
	if len(words) > 0 && !strings.Contains(words[0], "/") {
		words[0] = "./" + words[0]
	}
	if dry && step.DryRun == "flag" {
		words = append(words, "--dry-run")
	}
	return shlexJoin(words)
}

// Envelope is the job's envelope: its model dump, and the form the
// verifier reads.
type Envelope struct {
	Dump *pyjson.Object
	V    verify.Envelope
}

// perm is one field of the envelope's permissions.
func (e *Envelope) perm(key string) any {
	p, _ := e.Dump.Value("permissions").(*pyjson.Object)
	if p == nil {
		return nil
	}
	return p.Value(key)
}

// ReadEnvelope is the job's envelope, or a problem line.
func ReadEnvelope(jobDir string) (*Envelope, string) {
	text, ok := readText(filepath.Join(jobDir, EnvelopeFile))
	if !ok {
		return nil, EnvelopeFile + " is missing: a job runs only inside its envelope"
	}
	raw, bad := loadYAML(text)
	if bad != "" {
		return nil, EnvelopeFile + " is not YAML: " + bad
	}
	out, verr := pmodel.Validate("Envelope", pmodel.Envelope, raw, pmodel.Python)
	if verr != nil {
		if why := verr.Unreadable(); why != "" {
			return nil, EnvelopeFile + ": this binary does not read it (" + why + ")"
		}
		return nil, EnvelopeFile + " is not an envelope: " + strings.SplitN(verr.String(), "\n", 2)[0]
	}
	dump := out.(*pyjson.Object)
	venv, err := verify.ParseEnvelope(json.RawMessage(pathways.DumpJSON(dump)))
	if err != nil {
		return nil, EnvelopeFile + ": this binary does not read it (" + err.Error() + ")"
	}
	if why := verify.Stage2Refusal(venv); why != "" {
		return nil, EnvelopeFile + ": this binary does not read it (" + why + ")"
	}
	return &Envelope{Dump: dump, V: venv}, ""
}

// ReadSchema is a step's JSON Schema file and the problems in it.
func ReadSchema(jobDir, rel string) (any, []string) {
	raw, err := os.ReadFile(within(jobDir, rel))
	if err != nil {
		return nil, []string{"schema not found: " + rel}
	}
	if !utf8.Valid(raw) {
		return nil, []string{fmt.Sprintf("schema %s is not JSON", rel)}
	}
	schema, err := pyjson.Loads(string(raw))
	if err != nil {
		return nil, []string{fmt.Sprintf("schema %s is not JSON", rel)}
	}
	if found := CheckSchema(schema, "$"); len(found) > 0 {
		out := make([]string, len(found))
		for i, p := range found {
			out[i] = fmt.Sprintf("schema %s: %s", rel, p)
		}
		return nil, out
	}
	return schema, nil
}

// planned is ActionPlan(source="job", task="job <name>", steps=...) with
// one ShellStep per (id, command), as its model dump and as the verifier
// reads it; and the whole-plan verification's dump. why is set when the
// plan does not read, or holds what this binary does not word.
type planned struct {
	plan         *pyjson.Object
	verification *pyjson.Object
	result       verify.VerifyResultGo
}

// Command is one script step's shell step: its id and its command.
type Command struct{ ID, Command string }

// verifyPlan is the whole-plan verify; a test swaps it.
var verifyPlan = verify.Verify

// planDump is the plan's model dump, or why it does not read.
func planDump(job *Job, commands []Command) (*pyjson.Object, string) {
	steps := make([]any, len(commands))
	for i, c := range commands {
		steps[i] = pyjson.NewObject().Set("type", "shell").Set("id", c.ID).Set("command", c.Command)
	}
	out, verr := pmodel.Validate("ActionPlan", pmodel.ActionPlan,
		pyjson.NewObject().Set("source", "job").Set("task", "job "+job.Name).Set("steps", steps), pmodel.Python)
	if verr != nil {
		if why := verr.Unreadable(); why != "" {
			return nil, why
		}
		return nil, strings.SplitN(verr.String(), "\n", 2)[0]
	}
	return out.(*pyjson.Object), ""
}

func plan(job *Job, env *Envelope, commands []Command) (*planned, string) {
	dump, why := planDump(job, commands)
	if why != "" {
		return nil, why
	}
	vplan, err := verify.ParsePlan(json.RawMessage(pathways.DumpJSON(dump)))
	if err != nil {
		return nil, "the plan does not read: " + err.Error()
	}
	t0 := time.Now()
	r := verifyPlan(vplan, env.V, verify.VerifyOptions{Z3TimeoutMs: 500})
	d := float64(time.Since(t0).Nanoseconds()) / 1e6
	if len(r.Timeouts) > 0 {
		// A Z3 check that did not finish fails here, as `daisugi run`
		// rules it (K2-2).
		r.OK = false
		r.Violations = append(r.Violations, verify.V("z3", r.Timeouts[0]).With(pyjson.NewObject(), nil))
	}
	vd, why := supervise.VerificationDump(r, env.Dump.Value("id"), dump.Value("id"), d)
	// With a why, the result still stands: only its dump is not written.
	return &planned{plan: dump, verification: vd, result: r}, why
}

// firstViolation is the first violation's message, or "not proven".
func (p *planned) firstViolation() string {
	if len(p.result.Violations) > 0 {
		return p.result.Violations[0].Message
	}
	return "not proven"
}

// StepRefusal is why the envelope does not allow a script step's command,
// or "".
func StepRefusal(job *Job, step *Step, env *Envelope, command string) string {
	if step.Network && env.perm("network") != true {
		return "the step uses the network and the envelope does not allow it"
	}
	p, why := plan(job, env, []Command{{step.ID, command}})
	if p == nil {
		return why
	}
	if !p.result.OK {
		return p.firstViolation()
	}
	return why
}

// envelopeProblems is one line per script step the envelope does not
// allow.
func envelopeProblems(job *Job, env *Envelope, date string) []string {
	var out []string
	for _, step := range job.Steps {
		if step.Kind != "script" {
			continue
		}
		command := ScriptCommand(step, date, "item", "item", false)
		if why := StepRefusal(job, step, env, command); why != "" {
			out = append(out, fmt.Sprintf("%s: outside the envelope: %s", step.ID, why))
		}
	}
	return out
}

// ValidateJob is every problem in a job folder: the file's shape, the
// graph, each input (made by an earlier step, or in the folder), the
// scripts, the prompts, the schemas and the envelope. An empty list means
// the job can run. A run passes envelopeCheck false and verifies the
// script steps itself, with the run's own date, so a refusal is recorded.
func ValidateJob(jobDir string, envelopeCheck bool) []string {
	job, problems := LoadJob(jobDir)
	if job == nil {
		return problems
	}
	var everyOutput []string
	for _, s := range job.Steps {
		everyOutput = append(everyOutput, s.Outputs...)
	}
	for _, step := range job.Steps {
		var earlier []string
		for _, s := range ancestors(job, step) {
			earlier = append(earlier, s.Outputs...)
		}
		wanted := append([]string{}, step.Inputs...)
		if step.Foreach != "" {
			wanted = append(wanted, step.Foreach)
		}
		for _, path := range wanted {
			// A pattern with no {date} reads what earlier runs left, so
			// any step of the job may be its maker.
			makers := earlier
			if strings.Contains(path, "*") && !strings.Contains(path, "{date}") {
				makers = everyOutput
			}
			made := false
			for _, o := range append(append([]string{}, makers...), job.Given...) {
				made = made || makes(o, path)
			}
			if made || present(jobDir, path) {
				continue
			}
			problems = append(problems, fmt.Sprintf(
				"%s: input %s is made by no earlier step and is not in the job folder", step.ID, path))
		}
		if step.Kind == "script" && step.Run != "" {
			program := ScriptProgram(step)
			if program == "" {
				continue
			}
			target := within(jobDir, program)
			if !isFile(target) {
				problems = append(problems, fmt.Sprintf("%s: script not found: %s", step.ID, program))
			} else if syscall.Access(target, 1) != nil {
				problems = append(problems, fmt.Sprintf("%s: script is not executable: %s", step.ID, program))
			}
		}
		if step.Kind == "llm" {
			if step.Prompt != "" && !isFile(within(jobDir, step.Prompt)) {
				problems = append(problems, fmt.Sprintf("%s: prompt not found: %s", step.ID, step.Prompt))
			}
			if step.Schema != "" {
				_, found := ReadSchema(jobDir, step.Schema)
				for _, p := range found {
					problems = append(problems, step.ID+": "+p)
				}
			}
		}
	}
	env, bad := ReadEnvelope(jobDir)
	if bad != "" {
		problems = append(problems, bad)
	} else if len(problems) == 0 && envelopeCheck {
		problems = append(problems, envelopeProblems(job, env, "2000-01-01")...)
	}
	return problems
}
