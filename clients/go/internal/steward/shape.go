package steward

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The shape run (S36) asks whether the steward knows the shape of the
// whole chat from the view, as the design promises: the frozen view gives
// the shape and, when the lookup is on, zoom and date fetch the detail.
// Every question of a run is an event in one store, on one frozen view,
// asked for a plain answer (no write-back block, no ledger, notes or
// recall); the answer is scored by containment of the expected strings,
// the lookup log by whether a zoom reached a source message, and the run
// is priced from its call rows.

// ShapeQuestion is one line of a shape set.
type ShapeQuestion struct {
	Q      string   `json:"q"`
	Expect []string `json:"expect"`
	// Kind groups the scores ("who-ruled", "what-shipped"); "" is "all".
	Kind string `json:"kind,omitempty"`
	// At, when set (RFC 3339), reads the memory as of that time. The
	// questions of one run share one time or none.
	At string `json:"at,omitempty"`
	// SourceIDs are the message ids that hold the answer; a zoom whose
	// range holds one is a look in the right place. None is n/a.
	SourceIDs []int64 `json:"source_ids,omitempty"`
	// Also holds ids that are right but not asked for: an answer that
	// names one is not marked down (S37).
	Also []string `json:"also,omitempty"`
}

// ReadShapeQuestions reads a shape set, JSON lines (a blank line is passed
// over). Every line is checked first: a line that is not such an object,
// an empty question, an empty or blank expected string, or a time that
// does not read refuses the whole set, each bad line named.
func ReadShapeQuestions(r io.Reader) ([]ShapeQuestion, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var out []ShapeQuestion
	var bad []string
	n := 0
	for sc.Scan() {
		n++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var q ShapeQuestion
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		why := ""
		switch err := dec.Decode(&q); {
		case err != nil:
			why = "not a question object: " + err.Error()
		case strings.TrimSpace(q.Q) == "":
			why = "no question"
		case len(q.Q) > 4<<10:
			why = "a question over 4 KiB"
		case len(q.Expect) == 0:
			why = "nothing expected"
		}
		for _, e := range q.Expect {
			if strings.TrimSpace(e) == "" {
				why = "a blank expected string"
			}
		}
		if q.At != "" {
			if _, err := time.Parse(time.RFC3339Nano, q.At); err != nil {
				why = "at is not an RFC 3339 time"
			}
		}
		for _, id := range q.SourceIDs {
			if id < 0 {
				why = "a source id below 0"
			}
		}
		if why != "" {
			bad = append(bad, fmt.Sprintf("line %d: %s", n, why))
			continue
		}
		out = append(out, q)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, errors.New(strings.Join(bad, "; "))
	}
	if len(out) == 0 {
		return nil, errors.New("the set holds no question")
	}
	return out, nil
}

// ShapeOptions is one shape run.
type ShapeOptions struct {
	Questions string
	// Dir is the run's folder; it must be new or empty. The run's one
	// store is Dir/steward.db.
	Dir       string
	Model     Model
	Memory    Memory
	Caps      Caps
	ViewBytes int
	Rules     string
	ModelName string
	// Roster is the lead names an answer may name (scored as names).
	Roster []string
	// Lookup says the call has Pando's zoom and date; ZoomLog is the file
	// the lookup server writes each call to (pando serve --lookup
	// --zoom-log), "" none.
	Lookup  bool
	ZoomLog string
	// Prices price the run's calls.
	Prices Prices
	// MaxDollars, when above 0, stops the run before the next question
	// once Spent and the run's own cost pass it. Spent is what earlier
	// sizes of the same exam cost. The cost is the one the report prints,
	// priced from each call's usage; a call with no usage adds nothing.
	MaxDollars float64
	Spent      float64
	// Dearest is the dearest question of earlier runs (sizes); the guard
	// takes the dearest question so far as the next one's cost.
	Dearest float64
	// InRecord, when set, is the record check of the score (S37a): an
	// extra id costs precision only when it is wrong.
	InRecord func(string) bool
	Out      io.Writer
}

// ShapeResult is one question's answer and score.
type ShapeResult struct {
	Q         string   `json:"q"`
	Kind      string   `json:"kind"`
	Expect    []string `json:"expect"`
	SourceIDs []int64  `json:"source_ids,omitempty"`
	Status    string   `json:"status"`
	// Reason is why a failed question failed: what claude -p said.
	Reason    string    `json:"reason,omitempty"`
	Answer    string    `json:"answer"`
	Score     TurnScore `json:"score"`
	ZoomCalls int       `json:"zoom_calls"`
	DateCalls int       `json:"date_calls"`
	// ZoomHit is whether a zoom of the main store reached a source id;
	// nil is n/a (the question names none).
	ZoomHit *bool     `json:"zoom_hit"`
	Cost    ShapeCost `json:"cost"`
}

// ShapeCost is calls priced, each kind of token apart, in dollars.
type ShapeCost struct {
	Usage      Usage   `json:"usage"`
	Input      float64 `json:"input"`
	CacheWrite float64 `json:"cache_write"`
	CacheRead  float64 `json:"cache_read"`
	Output     float64 `json:"output"`
	Dollars    float64 `json:"dollars"`
	// Calls counts the calls; Unknown those that reported no usage (no
	// JSON from claude -p at all), so are not priced.
	Calls   int `json:"calls"`
	Unknown int `json:"unknown"`
}

func (c *ShapeCost) add(u *Usage, p Prices) {
	c.Calls++
	if u == nil {
		c.Unknown++
		return
	}
	c.Usage.Input += u.Input
	c.Usage.CacheWrite += u.CacheWrite
	c.Usage.CacheRead += u.CacheRead
	c.Usage.Output += u.Output
	c.price(p)
}

func (c *ShapeCost) price(p Prices) {
	c.Input = p.Dollars(Usage{Input: c.Usage.Input})
	c.CacheWrite = p.Dollars(Usage{CacheWrite: c.Usage.CacheWrite})
	c.CacheRead = p.Dollars(Usage{CacheRead: c.Usage.CacheRead})
	c.Output = p.Dollars(Usage{Output: c.Usage.Output})
	c.Dollars = p.Dollars(c.Usage)
}

// Merge adds cost b, priced at p.
func (c *ShapeCost) Merge(b ShapeCost, p Prices) {
	c.Calls += b.Calls
	c.Unknown += b.Unknown
	c.Usage.Input += b.Usage.Input
	c.Usage.CacheWrite += b.Usage.CacheWrite
	c.Usage.CacheRead += b.Usage.CacheRead
	c.Usage.Output += b.Usage.Output
	c.price(p)
}

// Line is the cost's report line: the dollars, the calls and how many of
// them were not priced.
func (c ShapeCost) Line(name string) string {
	return fmt.Sprintf("cost %s: $%.4f, %d calls, %d not priced\n", name, c.Dollars, c.Calls, c.Unknown)
}

// ShapePool is the scores of a kind, or of the run.
type ShapePool struct {
	Questions int       `json:"questions"`
	Score     TurnScore `json:"score"`
	// Located counts the questions with source ids; Hits those whose call
	// zoomed to one. HitRate is Hits over Located, nil when none is.
	Located          int       `json:"located"`
	Hits             int       `json:"hits"`
	HitRate          *float64  `json:"hit_rate"`
	ZoomCalls        int       `json:"zoom_calls"`
	DateCalls        int       `json:"date_calls"`
	ZoomsPerQuestion float64   `json:"zooms_per_question"`
	Cost             ShapeCost `json:"cost"`
}

func (p *ShapePool) add(r ShapeResult, prices Prices) {
	p.Questions++
	p.Score.Add(r.Score)
	if r.ZoomHit != nil {
		p.Located++
		if *r.ZoomHit {
			p.Hits++
		}
		rate := float64(p.Hits) / float64(p.Located)
		p.HitRate = &rate
	}
	p.ZoomCalls += r.ZoomCalls
	p.DateCalls += r.DateCalls
	p.ZoomsPerQuestion = float64(p.ZoomCalls) / float64(p.Questions)
	p.Cost.Merge(r.Cost, prices)
}

// line is the pool's report line.
func (p ShapePool) line(name string) string {
	s := p.Score.All
	hit := "n/a"
	if p.HitRate != nil {
		hit = fmt.Sprintf("%d of %d", p.Hits, p.Located)
	}
	c := p.Cost
	unknown := ""
	if c.Unknown > 0 {
		unknown = fmt.Sprintf(", %d calls not priced", c.Unknown)
	}
	return fmt.Sprintf("%s: P %.3f R %.3f F1 %.3f (%d of %d expected found, %d questions); "+
		"zoomed to the right place %s; %d zoom calls (%.2f a question), %d date calls; "+
		"$%.4f (in $%.4f, cache write $%.4f, cache read $%.4f, out $%.4f%s)\n",
		name, s.Precision, s.Recall, s.F1, s.TP, s.Expected, p.Questions, hit, p.ZoomCalls, p.ZoomsPerQuestion,
		p.DateCalls, c.Dollars, c.Input, c.CacheWrite, c.CacheRead, c.Output, unknown)
}

// ShapeReport is a shape run's results, pooled by kind and in all.
type ShapeReport struct {
	Prices  Prices               `json:"prices"`
	Results []ShapeResult        `json:"results"`
	ByKind  map[string]ShapePool `json:"by_kind"`
	All     ShapePool            `json:"all"`
	// Stopped says why the run stopped before its last question
	// (MaxDollars); "" is a whole run.
	Stopped string `json:"stopped,omitempty"`
	// Dearest is the dearest question's cost so far, earlier sizes'
	// included: the guard's estimate of the next one.
	Dearest float64 `json:"dearest_question_dollars,omitempty"`
}

// shapeSender is who asks a shape question.
const shapeSender = Owner

// lookupLine is one line of the lookup server's zoom log (pando's
// LookupLogLine).
type lookupLine struct {
	Tool   string `json:"tool"`
	ID     *int64 `json:"id"`
	N      *int64 `json:"n"`
	Branch string `json:"branch"`
}

// Shape runs every question of the set, one after another, as events of
// one store on one frozen view, and scores the answers (S36). It writes to
// Pando nothing and delivers nothing.
func Shape(ctx context.Context, o ShapeOptions) (ShapeReport, error) {
	rep := ShapeReport{Prices: o.Prices, ByKind: map[string]ShapePool{}}
	f, err := os.Open(o.Questions)
	if err != nil {
		return rep, err
	}
	qs, err := ReadShapeQuestions(f)
	f.Close()
	if err != nil {
		return rep, fmt.Errorf("%s: %w", o.Questions, err)
	}
	at := qs[0].At
	for _, q := range qs {
		if q.At != at {
			return rep, errors.New("a run is one frozen view: its questions share one time or none")
		}
	}
	if ents, err := os.ReadDir(o.Dir); err == nil && len(ents) > 0 {
		return rep, fmt.Errorf("%s is not empty: a shape run starts from a fresh store", o.Dir)
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return rep, err
	}
	s, err := OpenStore(filepath.Join(o.Dir, "steward.db"))
	if err != nil {
		return rep, err
	}
	defer s.Close()
	s.MaxBody = MaxBody(o.Caps)
	var mem Memory
	if o.Memory != nil {
		mem = readOnly{o.Memory}
		if at != "" {
			b, ok := o.Memory.(Bounded)
			if !ok {
				return rep, errors.New("a question with a time needs a memory that can be cut off at it")
			}
			t, _ := time.Parse(time.RFC3339Nano, at)
			mem = readOnly{b.AsOf(t)}
		}
	}
	// No Memory: no summary line goes to Pando. MemoryFor is the view,
	// read only; recall is off. Plain: no block, so nothing is written
	// back and no answer reaches the next question's turn.
	r := &Runner{Store: s, Model: o.Model, MemoryFor: func(Event) (Memory, error) { return mem, nil },
		NoRecall: true, Plain: true, Lookup: o.Lookup, Caps: o.Caps, ViewBytes: o.ViewBytes, Rules: o.Rules,
		ModelName: o.ModelName, Known: o.Roster}
	var all ShapePool
	for i, q := range qs {
		// The guard stops before a question that could pass the cap: the
		// spend so far plus the dearest question so far, so the cap is never
		// passed by a whole question.
		if spent := o.Spent + all.Cost.Dollars; o.MaxDollars > 0 && spent+max(o.Dearest, rep.Dearest) > o.MaxDollars {
			rep.Stopped = fmt.Sprintf("stopped before question %d of %d: $%.4f spent, and the next could pass "+
				"--max-dollars $%.4f (the dearest question so far cost $%.4f)",
				i+1, len(qs), spent, o.MaxDollars, max(o.Dearest, rep.Dearest))
			fmt.Fprintln(o.Out, rep.Stopped)
			break
		}
		res, err := shapeOne(ctx, o, r, s, q)
		if err != nil {
			return rep, fmt.Errorf("question %d: %w", i+1, err)
		}
		rep.Results = append(rep.Results, res)
		rep.Dearest = max(rep.Dearest, o.Dearest, res.Cost.Dollars)
		pool := rep.ByKind[res.Kind]
		pool.add(res, o.Prices)
		rep.ByKind[res.Kind] = pool
		all.add(res, o.Prices)
		hit := "n/a"
		if res.ZoomHit != nil {
			hit = fmt.Sprint(*res.ZoomHit)
		}
		why := ""
		if res.Reason != "" {
			why = "; " + strings.Join(strings.Fields(res.Reason), " ")
		}
		fmt.Fprintf(o.Out, "q%d [%s] %s: P %.3f R %.3f F1 %.3f; zooms %d, right place %s%s\n", i+1, res.Kind, res.Status,
			res.Score.All.Precision, res.Score.All.Recall, res.Score.All.F1, res.ZoomCalls, hit, why)
	}
	rep.All = all
	kinds := make([]string, 0, len(rep.ByKind))
	for k := range rep.ByKind {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		fmt.Fprint(o.Out, rep.ByKind[k].line(k))
	}
	fmt.Fprint(o.Out, rep.All.line("all"))
	fmt.Fprint(o.Out, rep.All.Cost.Line(fmt.Sprintf("at view %d bytes", viewBytes(o.ViewBytes))))
	return rep, nil
}

// logSize is the zoom log's size now; a log not there yet is empty.
func logSize(path string) (int64, error) {
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// logSince is the zoom log's lines after offset: the lines of the one
// question asked since (questions run one after another).
func logSince(path string, offset int64) ([]lookupLine, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	var out []lookupLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4<<10), 64<<10)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var l lookupLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("the zoom log: %w", err)
		}
		out = append(out, l)
	}
	return out, sc.Err()
}

// zoomHit is whether one zoom of the main store reached one of ids: its
// node range [id, id+n) holds it.
func zoomHit(lines []lookupLine, ids []int64) bool {
	for _, l := range lines {
		if l.Tool != "zoom" || l.Branch != "" || l.ID == nil || l.N == nil {
			continue
		}
		for _, id := range ids {
			if id >= *l.ID && id < *l.ID+*l.N {
				return true
			}
		}
	}
	return false
}

// shapeOne asks one question in the run's store.
func shapeOne(ctx context.Context, o ShapeOptions, r *Runner, s *Store, q ShapeQuestion) (ShapeResult, error) {
	res := ShapeResult{Q: q.Q, Kind: q.Kind, Expect: q.Expect, SourceIDs: q.SourceIDs}
	if res.Kind == "" {
		res.Kind = "all"
	}
	var offset int64
	if o.ZoomLog != "" {
		var err error
		if offset, err = logSize(o.ZoomLog); err != nil {
			return res, err
		}
	}
	if _, _, err := s.Send(SourceOwner, shapeSender, "", q.Q); err != nil {
		return res, err
	}
	out, err := r.RunOnce(ctx)
	if err != nil {
		return res, err
	}
	if out.Event == nil {
		return res, errors.New("the question was not run")
	}
	res.Status, res.Answer = out.Status, out.Answer
	if out.Status == StatusFailed {
		res.Reason = out.Reason
	}
	res.Score = ScoreAnswerIn(q.Q, res.Answer, q.Expect, q.Also, o.Roster, o.InRecord)
	calls, err := s.Calls(out.Event.ID)
	if err != nil {
		return res, err
	}
	for _, c := range calls {
		res.Cost.add(c.Usage, o.Prices)
	}
	if o.ZoomLog != "" {
		lines, err := logSince(o.ZoomLog, offset)
		if err != nil {
			return res, err
		}
		for _, l := range lines {
			switch l.Tool {
			case "zoom":
				res.ZoomCalls++
			case "date":
				res.DateCalls++
			}
		}
		if len(q.SourceIDs) > 0 {
			hit := zoomHit(lines, q.SourceIDs)
			res.ZoomHit = &hit
		}
	}
	return res, nil
}

// viewBytes is the frozen view's budget n names: 0 is DefaultViewBytes.
func viewBytes(n int) int {
	if n == 0 {
		return DefaultViewBytes
	}
	return n
}
