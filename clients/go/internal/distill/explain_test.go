package distill

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"daisugi-verify/internal/capture"
	"daisugi-verify/internal/embed/potion"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/tracejournal"
)

// tests/test_tend_explain_clusters.py: ExplainClusters gives tend's
// clusters as numbers and project folder names only (a captured trace's
// project is the folder its transcript lives in under the projects root,
// shown for information). tend does not group by project.

func (f *tendFloor) projectTranscript(t *testing.T, project, sid, prompt string) {
	t.Helper()
	p := filepath.Join(f.home, ".claude", "projects", project, sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	row := fmt.Sprintf(`{"type":"user","timestamp":"2026-11-14T10:00:00Z","message":{"content":%q}}`, prompt)
	if err := os.WriteFile(p, []byte(row+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// twoProjects seeds three traces in each of two projects, identical
// prompts and plans, interleaved; beta's are the newer of each pair.
func (f *tendFloor) twoProjects(t *testing.T) {
	t.Helper()
	k := 0
	for i := 0; i < 3; i++ {
		for _, project := range []string{"-work-alpha", "-work-beta"} {
			sid := fmt.Sprintf("%s%d", project[6:], i)
			f.projectTranscript(t, project, sid, "tidy the notes zebra-quokka-7731")
			f.trace(t, k, "captured session "+sid+" prompt 0", "find /work/zebra-quokka-7731")
			k++
		}
	}
}

// distiller is a local one whose embedder gives every task one vector.
func (f *tendFloor) distiller(t *testing.T) (*Distiller, []tracejournal.Distillable) {
	t.Helper()
	m, err := pathways.SelectMatcher("lexical", potion.Env{})
	if err != nil {
		t.Fatal(err)
	}
	traces, err := f.j.ListSuccessful(nil)
	if err != nil {
		t.Fatal(err)
	}
	d := &Distiller{J: f.j, S: DiskStore{f.s}, M: m, Opt: Options{Model: "m", MinTraces: 3, LookbackDays: 30,
		ValidationSplit: 0.6, Threshold: 0.9, StructureWeight: 0.5, Now: func() float64 { return 1.0 },
		Identity: m.Identity, Z3TimeoutMs: 5000, LocalModel: true, Home: f.home}}
	d.encodeTasks = func(texts []string) ([][]float64, error) {
		out := make([][]float64, len(texts))
		for i := range out {
			out[i] = []float64{1, 1, 1, 1}
		}
		return out, nil
	}
	return d, traces
}

func TestAPointerResolvesWithItsProjectFolder(t *testing.T) {
	f := newTendFloor(t)
	f.projectTranscript(t, "-work-alpha", "s1", "tidy the notes")
	text, project, ok := capture.ResolvePointerProject(f.home, "captured session s1 prompt 0")
	if !ok || text != "tidy the notes" || project != "-work-alpha" {
		t.Fatalf("%q %q %v", text, project, ok)
	}
	if _, _, ok := capture.ResolvePointerProject(f.home, "captured session gone prompt 0"); ok {
		t.Fatal("a gone transcript resolved")
	}
	if _, _, ok := capture.ResolvePointerProject(f.home, "a plain task"); ok {
		t.Fatal("a plain task resolved")
	}
}

func TestTwoProjectsWithTheSameWorkStillGiveOneCluster(t *testing.T) {
	f := newTendFloor(t)
	f.twoProjects(t)
	d, traces := f.distiller(t)
	var rep Report
	groups, err := d.chooseGroups(traces, &rep)
	if err != nil || len(groups) != 1 || len(groups[0].traces) != 6 {
		t.Fatalf("%d groups %v", len(groups), err)
	}
	ex, err := d.ExplainClusters(traces)
	if err != nil || len(ex.Clusters) != 1 || !reflect.DeepEqual(ex.Clusters[0].Projects, []string{"-work-beta", "-work-alpha"}) {
		t.Fatalf("%+v %v", ex.Clusters, err)
	}
}

func TestATraceWithNoProjectJoinsAProjectCluster(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		sid := fmt.Sprintf("s%d", i)
		f.projectTranscript(t, "-work-alpha", sid, "tidy the notes")
		f.trace(t, i, "captured session "+sid+" prompt 0", "find /tmp")
	}
	f.trace(t, 3, "a plain task, no project", "find /tmp")
	d, traces := f.distiller(t)
	ex, err := d.ExplainClusters(traces)
	if err != nil || len(ex.Clusters) != 1 || ex.Clusters[0].Size != 4 ||
		!reflect.DeepEqual(ex.Clusters[0].Projects, []string{"", "-work-alpha"}) {
		t.Fatalf("%+v %v", ex.Clusters, err)
	}
}

func TestAPointerWhoseTranscriptIsGoneIsLeftOutStill(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		sid := fmt.Sprintf("s%d", i)
		f.projectTranscript(t, "-work-alpha", sid, "tidy the notes")
		f.trace(t, i, "captured session "+sid+" prompt 0", "find /tmp")
	}
	f.trace(t, 3, "captured session gone prompt 0", "find /tmp")
	d, traces := f.distiller(t)
	var rep Report
	groups, err := d.chooseGroups(traces, &rep)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(groups[0].traces) != 3 {
		t.Fatalf("%d groups", len(groups))
	}
	if !reflect.DeepEqual(rep.Warnings, []string{"tend: left out 1 trace(s) whose prompt its transcript no longer gives."}) {
		t.Fatalf("%q", rep.Warnings)
	}
}

func TestExplainGivesNumbersAndProjectNames(t *testing.T) {
	f := newTendFloor(t)
	f.twoProjects(t)
	d, traces := f.distiller(t)
	ex, err := d.ExplainClusters(traces)
	if err != nil {
		t.Fatal(err)
	}
	if len(ex.Clusters) != 1 || !reflect.DeepEqual(ex.Clusters[0].Projects, []string{"-work-beta", "-work-alpha"}) ||
		ex.Clusters[0].Size != 6 {
		t.Fatalf("%+v", ex.Clusters)
	}
	one := CosineRange{1, 1, 1}
	if ex.Clusters[0].Task != one || ex.Clusters[0].Shape == nil || *ex.Clusters[0].Shape != one {
		t.Fatalf("%+v", ex.Clusters[0])
	}
	want := Totals{Clusters: 1, Traces: 6, Projects: 2, Distillable: 1, MinTraces: 3}
	if ex.Totals == nil || *ex.Totals != want {
		t.Fatalf("%+v", ex.Totals)
	}
}

func TestExplainCosineRanges(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 4; i++ {
		f.trace(t, i, fmt.Sprintf("task %d", i), "find /tmp")
	}
	d, traces := f.distiller(t)
	d.Opt.Threshold = 0.5
	// tend lists the newest first: the vectors in listing order.
	tv := [][]float64{{1, 0}, {1, 0.2}, {1, 0.4}, {1, 0.1}}
	d.encodeTasks = func(texts []string) ([][]float64, error) { return tv, nil }
	d.encodeShapes = func(sigs []string) ([][]float64, error) {
		return [][]float64{{1, 0}, {1, 0}, {1, 0}, {1, 0}}, nil
	}
	ex, err := d.ExplainClusters(traces)
	if err != nil {
		t.Fatal(err)
	}
	if len(ex.Clusters) != 1 || !reflect.DeepEqual(ex.Clusters[0].Projects, []string{""}) || ex.Clusters[0].Size != 4 {
		t.Fatalf("%+v", ex.Clusters)
	}
	c := []float64{1, 0.175}
	cn := math.Hypot(c[0], c[1])
	var cos []float64
	for _, v := range tv {
		vn := math.Hypot(v[0], v[1])
		cos = append(cos, (v[0]/vn)*(c[0]/cn)+(v[1]/vn)*(c[1]/cn))
	}
	sort.Float64s(cos)
	got := ex.Clusters[0].Task
	if math.Abs(got.Min-cos[0]) > 1e-4 || math.Abs(got.Median-(cos[1]+cos[2])/2) > 1e-4 || math.Abs(got.Max-cos[3]) > 1e-4 {
		t.Fatalf("%+v %v", got, cos)
	}
	if s := ex.Clusters[0].Shape; s == nil || s.Min != 1 || s.Max != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestExplainWithNoShapeWeightHasNoShape(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		f.trace(t, i, fmt.Sprintf("task %d", i), "find /tmp")
	}
	d, traces := f.distiller(t)
	d.Opt.StructureWeight = 0
	ex, err := d.ExplainClusters(traces)
	if err != nil || len(ex.Clusters) != 1 || ex.Clusters[0].Shape != nil {
		t.Fatalf("%+v %v", ex, err)
	}
}

func TestExplainWithNoLocalModelStopsAtTheTraceCheck(t *testing.T) {
	f := newTendFloor(t)
	f.twoProjects(t)
	d, traces := f.distiller(t)
	d.Opt.LocalModel = false
	ex, err := d.ExplainClusters(traces)
	if err != nil || len(ex.Clusters) != 0 || ex.Totals != nil {
		t.Fatalf("%+v %v", ex, err)
	}
	if ex.Warnings[0] != "tend: left out all 6 trace(s); m is not a local model, and a trace's task may hold the owner's words." {
		t.Fatalf("%q", ex.Warnings)
	}
}

// tracePerms logs one successful run whose envelope reads fileRead.
func (f *tendFloor) tracePerms(t *testing.T, i int, task string, fileRead []string) {
	t.Helper()
	fr, _ := json.Marshal(fileRead)
	env := obj(t, pmodel.Envelope, fmt.Sprintf(`{"id":"env_%d","generated_by":"t","task":%q,`+
		`"permissions":{"shell":true,"shell_allowlist":["find"],"file_read":%s}}`, i, task, fr))
	plan := obj(t, pmodel.ActionPlan, fmt.Sprintf(`{"id":"plan_%d","source":"t","task":%q,`+
		`"steps":[{"id":"s1","type":"shell","command":"find /w"}]}`, i, task))
	res := pyjson.NewObject().Set("ok", true).Set("violations", []any{}).Set("warnings", []any{}).
		Set("envelope_id", fmt.Sprintf("env_%d", i)).Set("plan_id", fmt.Sprintf("plan_%d", i)).Set("duration_ms", 0.1)
	if err := f.j.Log(task, env, plan, res, fmt.Sprintf("trace_%d", i), fmt.Sprintf("2026-11-14T10:00:0%dZ", i)); err != nil {
		t.Fatal(err)
	}
}

func (f *tendFloor) explainPrepared(t *testing.T) Explanation {
	t.Helper()
	d, traces := f.distiller(t)
	if err := d.Prepare(traces); err != nil {
		t.Fatal(err)
	}
	ex, err := d.ExplainClusters(traces)
	if err != nil || len(ex.Clusters) != 1 {
		t.Fatalf("%+v %v", ex, err)
	}
	return ex
}

// tend intersects the train traces' envelopes (the first 60%, at least
// one); the count is the list entries that survive.
func TestExplainCountsThePermissionsTheIntersectionKeeps(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 5; i++ {
		f.tracePerms(t, i, fmt.Sprintf("task %d", i), []string{fmt.Sprintf("/w/%d", i), "/w/shared", "/w/also"})
	}
	p := f.explainPrepared(t).Clusters[0].Permissions
	if p.Kept == nil || *p.Kept != 3 || p.WithLifting == nil || *p.WithLifting != 3 {
		t.Fatalf("%+v", p)
	}
}

func TestExplainCountsOneTrainTraceWhole(t *testing.T) {
	f := newTendFloor(t)
	for i := 0; i < 3; i++ {
		f.tracePerms(t, i, fmt.Sprintf("task %d", i), []string{fmt.Sprintf("/w/%d", i), "/w/shared"})
	}
	if p := f.explainPrepared(t).Clusters[0].Permissions; p.Kept == nil || *p.Kept != 3 {
		t.Fatalf("%+v", p)
	}
}

// stubEncode gives one direction per distinct first word, as the oracle's
// test embedder does.
func stubEncode(texts []string) ([][]float64, error) {
	out := make([][]float64, len(texts))
	for i, s := range texts {
		v := make([]float64, 8)
		first := ""
		if w := strings.Fields(s); len(w) > 0 {
			first = w[0]
		}
		n := 0
		for _, r := range first {
			n += int(r)
		}
		v[n%8] = 1
		out[i] = v
	}
	return out, nil
}

func TestCompareMatchersGivesNumbersPerMatcher(t *testing.T) {
	f := newTendFloor(t)
	f.twoProjects(t)
	d, traces := f.distiller(t)
	lex, pot, i8 := 0.25, 0.59, 0.25
	got, err := d.CompareMatchers(traces, []MatcherCandidate{
		{Key: "lexical", Threshold: &lex, Encode: stubEncode},
		{Key: "potion", Threshold: &pot, Reason: "its model is not in the local cache"},
		{Key: "int8", Threshold: &i8, Encode: stubEncode},
	})
	if err != nil {
		t.Fatal(err)
	}
	one, six := 1.0, []int{6}
	n1 := 1
	want := []Comparison{
		{Matcher: "lexical", Today: true, Available: true, Threshold: &lex, Clusters: &n1, Sizes: six,
			TaskMedian: &one, ShapeMedian: &one, Distillable: &n1},
		{Matcher: "potion", Reason: "its model is not in the local cache", Threshold: &pot},
		{Matcher: "int8", Available: true, Threshold: &i8, Clusters: &n1, Sizes: six,
			TaskMedian: &one, ShapeMedian: &one, Distillable: &n1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}
