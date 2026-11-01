// Package distill is the oracle's distiller (opendaisugi/distiller.py):
// successful journal traces clustered by the active matcher, each cluster
// intersected or salvaged, verified, and stored in two halves (its public
// view as the row, its full body in the local table). No model names a
// cluster (security round 3).
//
// Every stored pathway is verified with the linked Z3 first and the
// distiller fails closed: a violation, a Z3 error or a Z3 check that did
// not finish drops the cluster.
package distill

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	"daisugi-verify/internal/capture"
	"daisugi-verify/internal/garden"
	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/tracejournal"
	"daisugi-verify/internal/verify"
)

// Store is what the distiller needs of the pathway store.
type Store interface {
	All() ([]pathways.Row, error)
	ReadAll(keep func(id string) bool) ([]*pathways.Pathway, error)
	UpdateEmbedding(id, embedding, model, version string) error
	PutPathway(p *pathways.Pathway) error
}

// DiskStore is a pathway store file as the distiller writes it.
type DiskStore struct{ *pathways.Store }

// PutLocal is LocalPathways.put on the local table beside the store.
func (s DiskStore) PutLocal(p *pathways.Pathway) error {
	l, err := pathways.OpenLocal(pathways.LocalPath(s.Path))
	if err != nil {
		return err
	}
	defer l.Close()
	return l.Put(p)
}

// PutPathway is PathwayStore.put.
func (s DiskStore) PutPathway(p *pathways.Pathway) error {
	row, err := p.PyRow()
	if err != nil {
		return err
	}
	return s.Put(row)
}

// MemStore is PathwayStore(":memory:"), the store of a dry run.
type MemStore struct{ ps []*pathways.Pathway }

// All has no stale rows: only this run's pathways are in it.
func (m *MemStore) All() ([]pathways.Row, error) { return nil, nil }

// ReadAll is list_all.
func (m *MemStore) ReadAll(func(string) bool) ([]*pathways.Pathway, error) { return m.ps, nil }

// UpdateEmbedding is never reached: nothing in a new store is stale.
func (m *MemStore) UpdateEmbedding(string, string, string, string) error { return nil }

// PutPathway is INSERT OR REPLACE by id.
func (m *MemStore) PutPathway(p *pathways.Pathway) error {
	for i, q := range m.ps {
		if q.ID() == p.ID() {
			m.ps = append(m.ps[:i], m.ps[i+1:]...)
			break
		}
	}
	m.ps = append(m.ps, p)
	return nil
}

// Options are the Distiller's settings.
type Options struct {
	Model           string
	MinTraces       int64
	LookbackDays    int64
	Threshold       float64
	ValidationSplit float64
	StructureWeight float64
	Now             func() float64
	// Identity is the active matcher's provenance stamp, which rows are
	// stamped with and checked against.
	Identity string
	// Z3TimeoutMs is verify()'s default.
	Z3TimeoutMs int
	// LocalModel is a Model that runs on this box (auto_tend._is_local);
	// otherwise the traces that hold the owner's prompts are left out.
	LocalModel bool
	// Home is $HOME: a local tend reads each pointer's prompt from the
	// transcripts under <Home>/.claude/projects, in memory.
	Home string
}

// Report is TendReport.
type Report struct {
	Created, Updated, Skipped int
	Pathways                  []string
	Warnings                  []string
}

// Distiller holds one tend run's inputs.
type Distiller struct {
	J   *tracejournal.Journal
	S   Store
	M   *pathways.Matcher
	LLM *llm.Client
	Opt Options
	// encodeTasks, when set, embeds the task texts in place of the
	// matcher (a test's stub, as Python's tests patch _embed_tasks).
	encodeTasks func(texts []string) ([][]float64, error)
	// encodeShapes, when set, embeds the plan-structure signatures (a
	// test's stub, as Python's tests patch _embed_plan_structures).
	encodeShapes func(sigs []string) ([][]float64, error)
	records      map[string]*tracejournal.Record
	loadErr      map[string]error
	refs         map[string][]*pyjson.Object
}

// ErrUnreadable wraps journal content the binary refuses to read.
var ErrUnreadable = tracejournal.ErrUnreadable

var preamble = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^[ \t]*Base directory for this skill:[^\n]*\n?`),
	regexp.MustCompile(`(?m)^[ \t]*###[ \t]+Skill:[^\n]*\n?`),
	regexp.MustCompile(`(?m)^[ \t]*Path:[ \t]+(?:plugin|bundled):[^\n]*\n?`),
	regexp.MustCompile(`<command-name>[^<]*</command-name>|<command-message>[^<]*</command-message>|<command-args>[^<]*</command-args>`),
}

// NormalizeTask is _normalize_task_for_embedding.
func NormalizeTask(task string) string {
	s := task
	for _, re := range preamble {
		s = re.ReplaceAllString(s, "")
	}
	s = pystr.Strip(s)
	if s == "" {
		return task
	}
	return s
}

// tokenHex is secrets.token_hex(4).
func tokenHex() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Prepare reads, before anything is written, every trace body and
// refinement record the run may need, so that one this binary cannot read
// refuses the run with nothing changed. Load errors Python meets are kept
// and reported where Python reports them.
func (d *Distiller) Prepare(traces []tracejournal.Distillable) error {
	d.records, d.loadErr, d.refs = map[string]*tracejournal.Record{}, map[string]error{}, map[string][]*pyjson.Object{}
	for _, t := range traces {
		rec, err := d.J.LoadTrace(t.TraceID)
		var le *tracejournal.LoadError
		switch {
		case err == nil:
			d.records[t.TraceID] = rec
		case errors.As(err, &le):
			d.loadErr[t.TraceID] = le
		default:
			return err
		}
		if run, ok := t.RunID.(string); ok && run != "" {
			if _, seen := d.refs[run]; !seen {
				recs, err := d.J.Refinements(run)
				if err != nil {
					return err
				}
				d.refs[run] = recs
			}
		}
	}
	return nil
}

// ErrNoEmbedder is a run that needs the embedder of a matcher this
// binary does not carry; the command checks for it before it writes.
var ErrNoEmbedder = errors.New("the matcher's embedder is not in this binary")

// embed is the matcher's encode over the normalized task texts.
func (d *Distiller) embed(texts []string, normalize bool) ([][]float64, error) {
	if d.M == nil {
		return nil, ErrNoEmbedder
	}
	emb, err := d.M.Embedder()
	if err != nil {
		return nil, err
	}
	out := make([][]float64, len(texts))
	for i, t := range texts {
		if normalize {
			t = NormalizeTask(t)
		}
		out[i] = emb.Encode(t)
	}
	return out, nil
}

// reembedStale is PathwayStore.reembed_stale with the distiller's
// embedder.
func (d *Distiller) reembedStale() (int, error) {
	rows, err := d.S.All()
	if err != nil {
		return 0, err
	}
	var stale []pathways.Row
	for _, r := range rows {
		if r["embedding_model"] != d.Opt.Identity || r["embedding_model_version"] != pathways.EmbeddingModelVersion {
			stale = append(stale, r)
		}
	}
	if len(stale) == 0 {
		return 0, nil
	}
	tasks := make([]string, len(stale))
	for i, r := range stale {
		s, ok := r["task_description"].(string)
		if !ok {
			return 0, fmt.Errorf("%w: a task_description is not text", pathways.ErrUnreadable)
		}
		tasks[i] = s
	}
	vecs, err := d.embed(tasks, true)
	if err != nil {
		// Logged on the opendaisugi logger, which prints nothing by
		// default.
		return 0, nil
	}
	for i, r := range stale {
		xs := make([]any, len(vecs[i]))
		for k, x := range vecs[i] {
			xs[k] = x
		}
		id, isText := r["id"].(string)
		if !isText {
			return 0, fmt.Errorf("%w: an id is not text", pathways.ErrUnreadable)
		}
		if err := d.S.UpdateEmbedding(id, pyjson.Dumps(xs, true), d.Opt.Identity, pathways.EmbeddingModelVersion); err != nil {
			return 0, err
		}
	}
	return len(stale), nil
}

type cluster struct {
	members  []int
	centroid []float64
}

func norm(v []float64) float64 {
	var s float64
	for _, x := range v {
		s += x * x
	}
	return math.Sqrt(s)
}

// meanRows is vecs[members].mean(axis=0): each column summed row by row,
// then divided by the count.
func meanRows(vecs [][]float64, members []int) []float64 {
	out := make([]float64, len(vecs[members[0]]))
	for _, m := range members {
		for j, x := range vecs[m] {
			out[j] += x
		}
	}
	n := float64(len(members))
	for j := range out {
		out[j] /= n
	}
	return out
}

// clusterWithCentroids is _cluster_with_centroids.
func clusterWithCentroids(vecs [][]float64, threshold float64) []cluster {
	var cs []cluster
	for i, v := range vecs {
		vn := norm(v)
		if vn == 0 {
			vn = 1e-9
		}
		best, bestSim := -1, -1.0
		for ci, c := range cs {
			cn := norm(c.centroid)
			if cn == 0 {
				cn = 1e-9
			}
			var dot float64
			for j := range v {
				dot += (v[j] / vn) * (c.centroid[j] / cn)
			}
			if dot > bestSim {
				bestSim, best = dot, ci
			}
		}
		if bestSim >= threshold {
			cs[best].members = append(cs[best].members, i)
			cs[best].centroid = meanRows(vecs, cs[best].members)
		} else {
			cs = append(cs, cluster{members: []int{i}, centroid: append([]float64{}, v...)})
		}
	}
	return cs
}

// Tend is Distiller.tend.
func (d *Distiller) Tend(traces []tracejournal.Distillable) (Report, error) {
	rep := Report{Pathways: []string{}}
	n, err := d.reembedStale()
	if err != nil {
		return rep, err
	}
	if n > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("re-embedded %d pathways under the current embedder.", n))
	}
	groups, err := d.chooseGroups(traces, &rep)
	if err != nil || groups == nil {
		return rep, err
	}
	for _, g := range groups {
		p, err := d.distillCluster(g.traces, g.centroid, &rep.Warnings)
		if err != nil {
			return rep, err
		}
		if p == nil {
			rep.Skipped++
			continue
		}
		why, err := d.store(p)
		if err != nil {
			return rep, err
		}
		if why != "" {
			rep.Warnings = append(rep.Warnings, "pathway not stored: "+why)
			rep.Skipped++
			continue
		}
		rep.Pathways = append(rep.Pathways, p.ID())
		if g.existing == nil {
			rep.Created++
		} else {
			rep.Updated++
		}
	}
	return rep, nil
}

// CountCandidates is Distiller.count_candidates, the dry pass of
// How many groups Tend would distil now. It embeds and groups
// the traces as Tend does, and calls no model and stores nothing.
func (d *Distiller) CountCandidates(traces []tracejournal.Distillable) (int, error) {
	var rep Report
	groups, err := d.chooseGroups(traces, &rep)
	return len(groups), err
}

// group is one group Tend distils: its traces, their task centroid, and
// the pathway it would update (nil for a new one).
type group struct {
	traces   []tracejournal.Distillable
	centroid []float64
	existing *pathways.Pathway
}

// chooseGroups is Distiller._choose_groups: the groups to distil, with
// rep.Skipped counted. A nil slice and nil error end the run early, with
// rep saying why.
func (d *Distiller) chooseGroups(traces []tracejournal.Distillable, rep *Report) ([]group, error) {
	f, err := d.formClusters(traces, rep)
	if f == nil || err != nil {
		return nil, err
	}
	groups := []group{}
	for _, c := range f.clusters {
		if int64(len(c.members)) < d.Opt.MinTraces {
			rep.Skipped++
			continue
		}
		ct := make([]tracejournal.Distillable, len(c.members))
		for k, i := range c.members {
			ct[k] = f.traces[i]
		}
		existing, err := d.findExistingCovering(ct)
		if err != nil {
			return nil, err
		}
		if existing != nil && !hasNewTraces(existing, ct) {
			rep.Skipped++
			continue
		}
		groups = append(groups, group{ct, meanRows(f.taskVecs, c.members), existing})
	}
	return groups, nil
}

// formed is _Formed: the traces as tend clusters them, and the vectors it
// used. structVecs is nil when the structure weight is 0.
type formed struct {
	traces               []tracejournal.Distillable
	projects             []string
	taskVecs, structVecs [][]float64
	clusters             []cluster
}

// formClusters is Distiller._form_clusters: the traces embedded and
// clustered, with each trace's project for the explain pass. A nil result and nil error end the run
// early, with rep saying why.
func (d *Distiller) formClusters(traces []tracejournal.Distillable, rep *Report) (*formed, error) {
	traces = leaveOutPlaceholders(traces, &rep.Warnings)
	traces = leaveOutForRemote(traces, d.Opt.LocalModel, d.Opt.Model, &rep.Warnings)
	traces, texts, projects := resolvePointers(traces, d.Opt.Home, &rep.Warnings)
	if int64(len(traces)) < d.Opt.MinTraces {
		rep.Skipped = len(traces)
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("tend: only %d successful trace(s) in the last %d days, "+
			"below min_traces=%d; no pathways distilled.", len(traces), d.Opt.LookbackDays, d.Opt.MinTraces))
		return nil, nil
	}
	sigs := make([]string, len(traces))
	for i, t := range traces {
		if s, ok := t.Signature.(string); ok {
			sigs[i] = s
		}
	}
	var taskVecs [][]float64
	var err error
	if d.encodeTasks != nil {
		taskVecs, err = d.encodeTasks(texts)
	} else {
		taskVecs, err = d.embed(texts, true)
	}
	if err != nil {
		rep.Skipped = len(traces)
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("tend: %v Built the verified journal but distilled 0 pathways.", err))
		return nil, nil
	}
	vecs := taskVecs
	var structVecs [][]float64
	if d.Opt.StructureWeight > 0 {
		if d.encodeShapes != nil {
			structVecs, err = d.encodeShapes(sigs)
		} else {
			structVecs, err = d.embed(sigs, false)
		}
		if err != nil {
			return nil, err
		}
		tw := math.Pow(1-d.Opt.StructureWeight, 0.5)
		sw := math.Pow(d.Opt.StructureWeight, 0.5)
		vecs = make([][]float64, len(traces))
		for i := range traces {
			row := make([]float64, 0, len(taskVecs[i])+len(structVecs[i]))
			for _, x := range taskVecs[i] {
				row = append(row, x*tw)
			}
			for _, x := range structVecs[i] {
				row = append(row, x*sw)
			}
			vecs[i] = row
		}
	}
	return &formed{traces: traces, projects: projects, taskVecs: taskVecs, structVecs: structVecs,
		clusters: clusterWithCentroids(vecs, d.Opt.Threshold)}, nil
}

// CosineRange is distiller.CosineRange: the min, median and max of the
// members' cosines to their centroid.
type CosineRange struct{ Min, Median, Max float64 }

// ClusterStats is distiller.ClusterStats: numbers and project folder
// names only, never a prompt, a task text, a command or a path. Projects
// is for information: the projects the members' transcripts are in, in
// the order of their first trace, "" for a trace with no project.
// Clusters are not grouped by project (the owner, 15 Nov: pathways should
// generalise across leads). Shape is nil when the structure weight is 0.
type ClusterStats struct {
	Projects    []string
	Size        int
	Task        CosineRange
	Shape       *CosineRange
	Permissions PermissionCount
}

// PermissionCount is distiller.PermissionCount: how many permission list
// entries (shell allowlist, file reads, file writes, network hosts)
// survive the envelope intersection tend makes over the cluster's train
// traces, as recorded (Kept) and with each run's context values lifted
// (WithLifting). Both are nil when no train trace loads.
type PermissionCount struct {
	Kept, WithLifting *int
}

// Comparison is distiller.MatcherComparison: one matcher in
// --compare-matchers, numbers only; nil numbers when it is not available,
// with Reason saying why.
type Comparison struct {
	Matcher          string
	Today, Available bool
	Reason           string
	Threshold        *float64
	Clusters         *int
	Sizes            []int
	TaskMedian       *float64
	ShapeMedian      *float64
	Distillable      *int
}

// MatcherCandidate is a matcher for CompareMatchers: Encode when it runs here
// with no download, else Reason. Threshold is nil for a key nothing
// builds.
type MatcherCandidate struct {
	Key       string
	Threshold *float64
	Encode    func(texts []string) ([][]float64, error)
	Reason    string
}

// Totals is distiller.ClusterTotals.
type Totals struct {
	Clusters, Traces, Projects, Distillable int
	MinTraces                               int64
}

// Explanation is distiller.ClusterExplanation. Totals is nil when the run
// stopped early; Warnings says why.
type Explanation struct {
	Clusters []ClusterStats
	Totals   *Totals
	Warnings []string
}

// ExplainClusters is Distiller.explain_clusters, the dry run of `tend
// --explain-clusters`: the clusters exactly as Tend forms them, as
// numbers and project folder names. It calls no model and touches no
// store.
func (d *Distiller) ExplainClusters(traces []tracejournal.Distillable) (Explanation, error) {
	var rep Report
	f, err := d.formClusters(traces, &rep)
	if err != nil {
		return Explanation{}, err
	}
	if f == nil {
		return Explanation{Clusters: []ClusterStats{}, Warnings: rep.Warnings}, nil
	}
	out := Explanation{Clusters: []ClusterStats{}, Warnings: rep.Warnings}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	tot := Totals{Traces: len(f.traces), MinTraces: d.Opt.MinTraces}
	seen := map[string]bool{}
	for _, p := range f.projects {
		seen[p] = true
	}
	tot.Projects = len(seen)
	for _, c := range f.clusters {
		var names []string
		in := map[string]bool{}
		for _, i := range c.members {
			if p := f.projects[i]; !in[p] {
				in[p] = true
				names = append(names, p)
			}
		}
		ct := make([]tracejournal.Distillable, len(c.members))
		for k, i := range c.members {
			ct[k] = f.traces[i]
		}
		cs := ClusterStats{Projects: names, Size: len(c.members), Task: cosineRange(f.taskVecs, c.members),
			Permissions: d.keptPermissions(ct)}
		if f.structVecs != nil {
			r := cosineRange(f.structVecs, c.members)
			cs.Shape = &r
		}
		out.Clusters = append(out.Clusters, cs)
		if int64(len(c.members)) >= d.Opt.MinTraces {
			tot.Distillable++
		}
	}
	tot.Clusters = len(out.Clusters)
	out.Totals = &tot
	return out, nil
}

// keptPermissions is Distiller._kept_permissions: how many list entries
// survive the intersection tend makes over the cluster's train traces
// (distillCluster), as recorded and with their context values lifted. A trace that did not load is skipped with no warning:
// its error may quote the trace.
func (d *Distiller) keptPermissions(ct []tracejournal.Distillable) PermissionCount {
	split := int(float64(len(ct)) * d.Opt.ValidationSplit)
	if split < 1 {
		split = 1
	}
	if split > len(ct) {
		split = len(ct)
	}
	var recs []*tracejournal.Record
	for _, t := range ct[:split] {
		if r, ok := d.records[t.TraceID]; ok {
			recs = append(recs, r)
		}
	}
	if len(recs) == 0 {
		return PermissionCount{}
	}
	count := func(recs []*tracejournal.Record) *int {
		perms := make([]*pyjson.Object, len(recs))
		for i, r := range recs {
			perms[i] = r.Envelope.Value("permissions").(*pyjson.Object)
		}
		kept := garden.IntersectPermissions(perms)
		n := 0
		for _, f := range []string{"shell_allowlist", "file_read", "file_write", "network_hosts"} {
			xs, _ := kept.Value(f).([]any)
			n += len(xs)
		}
		return &n
	}
	return PermissionCount{Kept: count(recs), WithLifting: count(liftRecords(recs))}
}

// CompareMatchers is Distiller.compare_matchers, --compare-matchers: the
// same traces clustered with each candidate (today's first) that runs
// here with no download, as numbers only. One that cannot is listed with
// its reason.
func (d *Distiller) CompareMatchers(traces []tracejournal.Distillable, cands []MatcherCandidate) ([]Comparison, error) {
	out := []Comparison{}
	for _, c := range cands {
		cmp := Comparison{Matcher: c.Key, Today: len(out) == 0, Threshold: c.Threshold}
		if c.Encode == nil {
			cmp.Reason = c.Reason
			out = append(out, cmp)
			continue
		}
		other := *d
		other.Opt.Threshold = *c.Threshold
		enc := c.Encode
		other.encodeTasks = func(texts []string) ([][]float64, error) {
			norm := make([]string, len(texts))
			for i, t := range texts {
				norm[i] = NormalizeTask(t)
			}
			return enc(norm)
		}
		other.encodeShapes = enc
		var rep Report
		f, err := other.formClusters(traces, &rep)
		if err != nil {
			return nil, err
		}
		var taskCos, shapeCos []float64
		sizes := []int{}
		distillable := 0
		if f != nil {
			for _, cl := range f.clusters {
				sizes = append(sizes, len(cl.members))
				if int64(len(cl.members)) >= d.Opt.MinTraces {
					distillable++
				}
				taskCos = append(taskCos, cosines(f.taskVecs, cl.members)...)
				if f.structVecs != nil {
					shapeCos = append(shapeCos, cosines(f.structVecs, cl.members)...)
				}
			}
		}
		n := len(sizes)
		cmp.Available, cmp.Clusters, cmp.Sizes, cmp.Distillable = true, &n, sizes, &distillable
		if len(taskCos) > 0 {
			m := pyjson.Round(median(taskCos), 4)
			cmp.TaskMedian = &m
		}
		if len(shapeCos) > 0 {
			m := pyjson.Round(median(shapeCos), 4)
			cmp.ShapeMedian = &m
		}
		out = append(out, cmp)
	}
	return out, nil
}

// median is _median: the middle of the sorted values, or the mean of the
// two middle ones.
func median(xs []float64) float64 {
	s := append([]float64{}, xs...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// cosineRange is _cosine_range: each member's cosine to the members' mean
// vector, as the clustering measures it, rounded to 4 places.
func cosineRange(vecs [][]float64, members []int) CosineRange {
	cos := cosines(vecs, members)
	sort.Float64s(cos)
	return CosineRange{pyjson.Round(cos[0], 4), pyjson.Round(median(cos), 4), pyjson.Round(cos[len(cos)-1], 4)}
}

// cosines is _cosines: each member's cosine to the members' mean vector,
// in member order.
func cosines(vecs [][]float64, members []int) []float64 {
	c := meanRows(vecs, members)
	cn := norm(c)
	if cn == 0 {
		cn = 1e-9
	}
	cos := make([]float64, 0, len(members))
	for _, i := range members {
		v := vecs[i]
		vn := norm(v)
		if vn == 0 {
			vn = 1e-9
		}
		var dot float64
		for j := range v {
			dot += (v[j] / vn) * (c[j] / cn)
		}
		cos = append(cos, dot)
	}
	return cos
}

// leaveOutPlaceholders drops the traces of sessions converted whole: their
// task names the session, not the work, and would cluster by the id.
func leaveOutPlaceholders(traces []tracejournal.Distillable, warnings *[]string) []tracejournal.Distillable {
	named := make([]tracejournal.Distillable, 0, len(traces))
	for _, t := range traces {
		if !capture.IsPlaceholderTask(t.Task) {
			named = append(named, t)
		}
	}
	if n := len(traces) - len(named); n > 0 {
		*warnings = append(*warnings, fmt.Sprintf("tend: left out %d captured-session trace(s) with no task text.", n))
	}
	return named
}

// leaveOutForRemote drops every trace for a model that is not local
// (Distiller._choose_groups): any task may hold the owner's words, whoever
// wrote it, so a model whose requests leave the machine sees none.
func leaveOutForRemote(traces []tracejournal.Distillable, local bool, model string,
	warnings *[]string) []tracejournal.Distillable {
	if local || len(traces) == 0 {
		return traces
	}
	*warnings = append(*warnings, fmt.Sprintf("tend: left out all %d trace(s); %s is not a local model, "+
		"and a trace's task may hold the owner's words.", len(traces), model))
	return nil
}

// resolvePointers is the local tend's reading of the prompts (security
// round 3): a trace whose task is a pointer gets its prompt from the
// transcript, in memory, and its project (the folder the transcript is
// in); another keeps its task, with no project (""). A pointer that no longer
// resolves leaves its trace out. Only a local tend reaches it: for any
// other, leaveOutForRemote has left no trace.
func resolvePointers(traces []tracejournal.Distillable, home string,
	warnings *[]string) ([]tracejournal.Distillable, []string, []string) {
	kept := make([]tracejournal.Distillable, 0, len(traces))
	texts := make([]string, 0, len(traces))
	projects := make([]string, 0, len(traces))
	for _, t := range traces {
		text, project := t.Task, ""
		if _, _, ok := capture.ParsePointer(t.Task); ok {
			var resolved bool
			if text, project, resolved = capture.ResolvePointerProject(home, t.Task); !resolved {
				continue
			}
		}
		kept, texts, projects = append(kept, t), append(texts, text), append(projects, project)
	}
	if n := len(traces) - len(kept); n > 0 {
		*warnings = append(*warnings, fmt.Sprintf("tend: left out %d trace(s) whose prompt its transcript "+
			"no longer gives.", n))
	}
	return kept, texts, projects
}

// store is store_pathway: p's public view as the store's row, its full
// body in the local table beside it (a store with no file, a dry run's,
// has none). why is the refusal's text when the public view refuses p;
// nothing is stored then.
func (d *Distiller) store(p *pathways.Pathway) (why string, err error) {
	public, full, err := pathways.Halves(p)
	var np *pathways.NotPublicError
	if errors.As(err, &np) {
		return np.Error(), nil
	}
	if err != nil {
		return "", err
	}
	if ls, ok := d.S.(interface{ PutLocal(*pathways.Pathway) error }); ok {
		if err := ls.PutLocal(full); err != nil {
			return "", err
		}
	}
	return "", d.S.PutPathway(public)
}

func sources(p *pathways.Pathway) []any { return p.Obj.Value("source_trace_ids").([]any) }

func (d *Distiller) findExistingCovering(ct []tracejournal.Distillable) (*pathways.Pathway, error) {
	all, err := d.S.ReadAll(func(string) bool { return false })
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, t := range ct {
		ids[t.TraceID] = true
	}
	for _, p := range all {
		for _, s := range sources(p) {
			if ids[s.(string)] {
				return p, nil
			}
		}
	}
	return nil, nil
}

func hasNewTraces(p *pathways.Pathway, ct []tracejournal.Distillable) bool {
	known := map[string]bool{}
	for _, s := range sources(p) {
		known[s.(string)] = true
	}
	for _, t := range ct {
		if !known[t.TraceID] {
			return true
		}
	}
	return false
}

func (d *Distiller) loadRecords(ts []tracejournal.Distillable, warnings *[]string) []*tracejournal.Record {
	var out []*tracejournal.Record
	for _, t := range ts {
		if r, ok := d.records[t.TraceID]; ok {
			out = append(out, r)
			continue
		}
		*warnings = append(*warnings, fmt.Sprintf("load_trace(%s) failed: %v", t.TraceID, d.loadErr[t.TraceID]))
	}
	return out
}

// verified is one verify() as the distiller reads it: ok, the reason it
// is not (the first violation, or a Z3 check that did not finish).
func (d *Distiller) verified(plan, env *pyjson.Object) (bool, string, error) {
	p, err := verify.ParsePlan([]byte(pathways.DumpJSON(plan)))
	if err != nil {
		return false, "", fmt.Errorf("%w: %v", pathways.ErrUnreadable, err)
	}
	e, err := verify.ParseEnvelope([]byte(pathways.DumpJSON(env)))
	if err != nil {
		return false, "", fmt.Errorf("%w: %v", pathways.ErrUnreadable, err)
	}
	res := verify.Verify(p, e, verify.VerifyOptions{Z3TimeoutMs: d.Opt.Z3TimeoutMs})
	if len(res.Timeouts) > 0 {
		return false, "verifier timed out; raise the Z3 timeout", nil
	}
	if res.OK {
		return true, "", nil
	}
	why := "unknown"
	if len(res.Violations) > 0 {
		why = res.Violations[0].Message
	}
	return false, why, nil
}

func (d *Distiller) validateEnvelope(env *pyjson.Object, plans []*pyjson.Object) (float64, []*pyjson.Object, error) {
	if len(plans) == 0 {
		return 0, nil, nil
	}
	var failing []*pyjson.Object
	passed := 0
	for _, p := range plans {
		ok, _, err := d.verified(p, env)
		if err != nil {
			return 0, nil, err
		}
		if ok {
			passed++
		} else {
			failing = append(failing, p)
		}
	}
	return float64(passed) / float64(len(plans)), failing, nil
}

// GeneralizedTemplate is distiller.GeneralizedTemplate.
var GeneralizedTemplate = &pmodel.Model{Name: "GeneralizedTemplate", Fields: []pmodel.Field{
	{Name: "task_description", Schema: pmodel.Str{}, Required: true},
	{Name: "plan_template", Schema: pmodel.ActionPlanReply, Required: true},
}}

// planBrief is distiller._plan_brief (kept for the oracle's prompt-size
// test; no model is asked to name a cluster now): one line per step, its type and its
// main field (a command, a path, a URL, or server/tool), cut at 200
// characters.
func planBrief(plan *pyjson.Object) string {
	steps, _ := plan.Value("steps").([]any)
	var lines []string
	for _, st := range steps {
		so, ok := st.(*pyjson.Object)
		if !ok {
			continue
		}
		kind, _ := so.Value("type").(string)
		main := ""
		for _, f := range []string{"command", "path", "url"} {
			if v, ok := so.Value(f).(string); ok && v != "" {
				main = v
				break
			}
		}
		if main == "" {
			server, ok1 := so.Value("server").(string)
			tool, ok2 := so.Value("tool").(string)
			if ok1 && ok2 {
				main = server + "/" + tool
			}
		}
		if r := []rune(main); len(r) > 200 {
			main = string(r[:200])
		}
		if main != "" {
			lines = append(lines, "- "+kind+": "+main)
		} else {
			lines = append(lines, "- "+kind)
		}
	}
	if len(lines) == 0 {
		return "(no steps)"
	}
	return strings.Join(lines, "\n")
}

const improveSystem = "You are tightening an envelope that was too restrictive for some valid plans.\n" +
	"Widen ONLY the specific permissions that blocked the failing plans.\n" +
	"Do not loosen anything else. Return a revised Envelope."

func (d *Distiller) distillCluster(ct []tracejournal.Distillable, centroid []float64, warnings *[]string) (*pathways.Pathway, error) {
	split := int(float64(len(ct)) * d.Opt.ValidationSplit)
	if split < 1 {
		split = 1
	}
	if split > len(ct) {
		split = len(ct)
	}
	train, test := ct[:split], ct[split:]
	trainRecs := d.loadRecords(train, warnings)
	var testRecs []*tracejournal.Record
	if len(test) > 0 {
		testRecs = d.loadRecords(test, warnings)
	}
	if len(trainRecs) == 0 {
		*warnings = append(*warnings, "cluster skipped: no loadable train traces after errors")
		return nil, nil
	}
	// The fenced-origin mark (security condition 3): one trace a fenced pane
	// caused is enough. A trace whose body did not load has an origin
	// nobody can read, so it counts as fenced (fail closed).
	fenced := len(trainRecs)+len(testRecs) < len(ct)
	for _, r := range append(append([]*tracejournal.Record{}, trainRecs...), testRecs...) {
		fenced = fenced || tracejournal.IsFencedOrigin(r.Origin)
	}
	// Each run's own context values in its paths become context
	// parameters before the intersection (context params, step 2); a trace
	// with no recorded context stays as it is.
	trainRecs, testRecs = liftRecords(trainRecs), liftRecords(testRecs)
	perms := make([]*pyjson.Object, len(trainRecs))
	for i, r := range trainRecs {
		perms[i] = r.Envelope.Value("permissions").(*pyjson.Object)
	}
	rep, env, err := d.representative(trainRecs, garden.IntersectPermissions(perms))
	if err != nil {
		return nil, err
	}

	var allPlans []*pyjson.Object
	for _, r := range append(append([]*tracejournal.Record{}, trainRecs...), testRecs...) {
		allPlans = append(allPlans, r.Plan)
	}
	divergent, salvageParams, derr := PlanDivergence(allPlans)
	if derr != nil {
		*warnings = append(*warnings, "divergence analysis failed (continuing frozen): "+derr.Error())
		divergent, salvageParams = nil, []any{}
	}
	workspace, hasWorkspace := "", false
	if len(divergent) > 0 {
		workspace, hasWorkspace = SalvageWorkspace(stringList(env.Value("permissions").(*pyjson.Object).Value("file_read")))
		if !hasWorkspace {
			*warnings = append(*warnings, "delegated salvage skipped: no file_read glob gives the leaf a workspace; "+
				"falling back to frozen generalization")
		}
	}
	if hasWorkspace {
		salvaged, err := BuildDelegatedTemplate(rep.Plan, divergent, allPlans, workspace)
		if err != nil {
			return nil, err
		}
		ok, why, err := d.verified(salvaged, env)
		if err != nil {
			return nil, err
		}
		if ok {
			var sig any
			if s, ok := tracejournal.StructureSignature(salvaged); ok {
				sig = s
			}
			return d.pathway(pathways.PublicDescription(salvaged), centroid, env, salvaged, ct, sig, salvageParams, fenced), nil
		}
		*warnings = append(*warnings, "delegated salvage template failed verification ("+why+
			") — falling back to frozen generalization")
	}
	// No model names the cluster (security round 3): a model's free text
	// cannot be checked for the owner's words, so none is stored. The
	// description is written from the step types, and the embedding comes
	// from the prompts, in memory.
	description := pathways.PublicDescription(rep.Plan)
	var testPlans []*pyjson.Object
	for _, r := range testRecs {
		testPlans = append(testPlans, r.Plan)
	}
	score, failing, err := d.validateEnvelope(env, testPlans)
	if err != nil {
		return nil, err
	}
	// The improvement pass shows the model the failing plans, the commands
	// as captured: a local model only (the one allow-list, modelIsLocal).
	if score < 0.5 && len(failing) > 0 && d.Opt.LocalModel {
		blocks := make([]string, len(failing))
		for i, p := range failing {
			blocks[i] = "Plan " + p.Value("id").(string) + ":\n" + pathways.DumpJSONIndent(p, 2)
		}
		iu := "Current envelope (too tight):\n" + pathways.DumpJSONIndent(env, 2) + "\n\n" +
			"Plans that should have passed but were rejected:\n" + strings.Join(blocks, "\n\n") + "\n\n" +
			"Return a revised envelope that passes these plans while keeping\nall other permissions tight."
		improved, err := d.LLM.Structured(llm.Call{Model: d.Opt.Model, System: improveSystem, User: iu,
			Response: llm.Schema{Name: "Envelope", Model: pmodel.Envelope}, MaxRetries: 2})
		if err != nil {
			var le *llm.Error
			if !errors.As(err, &le) {
				return nil, err
			}
			*warnings = append(*warnings, "cluster improvement pass failed: "+le.Msg)
		} else {
			newScore, _, err := d.validateEnvelope(improved, testPlans)
			if err != nil {
				return nil, err
			}
			if newScore > score {
				env, score = improved, newScore
			} else {
				*warnings = append(*warnings, fmt.Sprintf("cluster improvement pass did not increase score (%s → %s)",
					garden.FormatF(score, 2), garden.FormatF(newScore, 2)))
			}
		}
	}
	template := rep.Plan
	ok, why, err := d.verified(template, env)
	if err != nil {
		return nil, err
	}
	if !ok {
		*warnings = append(*warnings, "distilled plan_template does not verify against its envelope ("+why+"); dropping cluster")
		return nil, nil
	}
	var sig any
	if s, ok := tracejournal.StructureSignature(template); ok {
		sig = s
	}
	params, perr := DiffPlansForParameters(allPlans)
	if perr == nil {
		params, perr = RekeyToTemplate(params, template)
	}
	if perr != nil {
		*warnings = append(*warnings, "parameter diff failed (kept frozen): "+perr.Error())
		params = []any{}
	}
	return d.pathway(description, centroid, env, template, ct, sig, params, fenced), nil
}

// representative is the cluster's template run and its envelope: the last
// train run whose plan fits the permissions every train run shares, else
// the last train run. The shared permissions can leave out what one run
// used (a captured session's envelope admits exactly its own calls); that
// run's plan would then fail its own pathway's envelope, and the cluster
// would be dropped although another run fits. The envelope is never
// widened to fit.
func (d *Distiller) representative(recs []*tracejournal.Record, shared *pyjson.Object) (*tracejournal.Record, *pyjson.Object, error) {
	envOf := func(r *tracejournal.Record) *pyjson.Object {
		env := copyObj(r.Envelope)
		env.Set("permissions", shared)
		env.Set("generated_by", "distilled")
		return env
	}
	for i := len(recs) - 1; i >= 0; i-- {
		env := envOf(recs[i])
		ok, _, err := d.verified(recs[i].Plan, env)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			return recs[i], env, nil
		}
	}
	last := recs[len(recs)-1]
	return last, envOf(last), nil
}

func copyObj(o *pyjson.Object) *pyjson.Object {
	c := pyjson.NewObject()
	for _, k := range o.Keys() {
		c.Set(k, o.Value(k))
	}
	return c
}

func (d *Distiller) pathway(task string, centroid []float64, env, plan *pyjson.Object,
	ct []tracejournal.Distillable, sig any, params []any, fenced bool) *pathways.Pathway {
	emb := make([]any, len(centroid))
	for i, x := range centroid {
		emb[i] = x
	}
	srcs := make([]any, len(ct))
	for i, t := range ct {
		srcs[i] = t.TraceID
	}
	o := pyjson.NewObject().Set("id", "pathway_"+tokenHex()).Set("task_description", task).
		Set("task_embedding", emb).Set("embedding_model", d.Opt.Identity).
		Set("embedding_model_version", pathways.EmbeddingModelVersion).
		Set("envelope", env).Set("plan_template", plan).Set("source_trace_ids", srcs).
		Set("version", pyjson.Int{Text: "1"}).Set("hit_count", pyjson.Int{Text: "0"}).
		Set("distilled_at", d.Opt.Now()).Set("last_activation_at", 0.0).
		Set("failure_count", pyjson.Int{Text: "0"}).Set("activation_count", pyjson.Int{Text: "0"}).
		Set("structure_signature", sig).Set("parameters", params)
	if fenced {
		o.Set("fenced_only", true)
	}
	return &pathways.Pathway{Obj: o}
}
