// Package callimprove is the improver of the call record (ADR-0036,
// point 2(b)): for a caller and template that repeat, it tries the same
// step on the next smaller model of the owner's ladder, holds the replays
// against the stored answers by the step's own check, and writes a
// proposal when they pass. It applies nothing.
//
// It reads the record the allotment doors write (<data home>/calls), and
// it never prints or writes the text of a prompt or an answer: counts,
// hashes and scores only.
package callimprove

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"daisugi-verify/allotment"
)

// Caller is the name the improver's own replays carry to a door, so that
// they are recorded apart and never tended as a step of their own.
const Caller = "improver"

// DefaultMinCalls is how many calls a group needs in the window to be a
// candidate. Twenty holds the replay sample (SampleSize) and a held-out
// set of the same size for the variants, and it is the bar of a step that
// repeats: a group with fewer calls a week saves less than its own
// verification costs (twenty replays).
const DefaultMinCalls = 20

// SampleSize is how many stored calls are replayed as they were sent: the
// newest that answered. VariantSize is how many of the older ones are held
// out, changed and replayed as variants.
const (
	SampleSize  = 10
	VariantSize = 10
)

// MinVariants is the fewest variants a proposal needs. A group whose
// calls give fewer (no number, id or quoted run in the user text) is not
// shown to hold on new data, so it gets no proposal.
const MinVariants = 5

// The pass bars of a group, for the stored replays and for the variants
// each. A structured step must match every call: a wrong field is a wrong
// answer for the caller, and today's exact promotion asks the same. A
// prose step must pass nine in ten: CPU-ARC passes 91–98% of its variants,
// so a smaller model that does worse than that on our own calls is no
// stand-in.
const (
	StructuredBar = 1.0
	ProseBar      = 0.9
)

// Rung is one step of the ladder: an agent profile and its model.
type Rung struct {
	Profile string `json:"profile"`
	Model   string `json:"model"`
	// Skip says why the rung cannot take a replay, or "".
	Skip string `json:"skip,omitempty"`
}

// Replayer sends one request to a rung's model server and reads the
// answer as a door would record it.
type Replayer interface {
	Replay(ctx context.Context, route string, body []byte) (allotment.Answer, int, error)
}

// Options are what Analyse needs.
type Options struct {
	// Dir is the record's folder: <data home>/calls.
	Dir   string
	Since time.Time
	// MinCalls is the candidate bar; 0 is DefaultMinCalls.
	MinCalls int
	// Ladder is the owner's ladder, largest model first.
	Ladder []Rung
	// Replay is false for a look at the candidates alone.
	Replay bool
	// MaxGroups caps the candidates replayed; 0 is no cap.
	MaxGroups int
	// Replayer makes the replayer of a rung.
	Replayer func(Rung) (Replayer, error)
	// Oracle makes the replayer of a group's own model, which labels the
	// held-out variants. nil looks for the model on the ladder.
	Oracle func(model string) (Replayer, error)
	// Clock is the seconds clock; a test sets it.
	Clock func() time.Time
	// Mode selects the promotion lane: "" or "model" for 2(b) smaller
	// models, "script" for 2(a)/2(c) CPU-ARC deterministic script
	// synthesis, or "all" for smaller models plus scripts below the
	// smallest rung.
	Mode string
	// Builder is the provider-agnostic model client used to synthesize
	// scripts in "script" or "all" mode.
	Builder     ModelClient
	BuilderInfo *Rung
	// Extractor is an optional small provider-agnostic model client for
	// fallback parameter extraction in 2(a) scripts.
	Extractor        ModelClient
	ExtractorInfo    *Rung
	ExtractorBaseURL string
	// Sandbox runs candidate scripts during verification; nil uses
	// DefaultSandbox().
	Sandbox *Sandbox
	// Embedder builds the lookup key for 2(a) scripts; nil uses
	// LexicalEmbedder{}.
	Embedder Embedder
}

// SetScore is how one set of replays went.
type SetScore struct {
	Calls  int `json:"calls"`
	Passed int `json:"passed"`
	// Failed is the replays that got no answer (an error or a status of
	// 400 and above). They count as not passed.
	Failed    int     `json:"failed"`
	Precision float64 `json:"precision"`
	Recall    float64 `json:"recall"`
	Want      int     `json:"want_items"`
	Got       int     `json:"got_items"`
	Kept      int     `json:"kept_items"`
}

// Rate is the share passed.
func (s SetScore) Rate() float64 {
	if s.Calls == 0 {
		return 0
	}
	return float64(s.Passed) / float64(s.Calls)
}

func (s *SetScore) add(m match, failed bool) {
	s.Calls++
	if failed {
		s.Failed++
	}
	if m.Pass && !failed {
		s.Passed++
	}
	s.Want += m.Want
	s.Got += m.Got
	s.Kept += m.Kept
	s.Recall, s.Precision = 1, 1
	if s.Want > 0 {
		s.Recall = round3(float64(s.Kept) / float64(s.Want))
	}
	if s.Got > 0 {
		s.Precision = round3(float64(s.Kept) / float64(s.Got))
	}
}

// Cost is the seconds and tokens of a group's calls, stored and replayed.
type Cost struct {
	StoredSeconds float64 `json:"stored_seconds_mean"`
	ReplaySeconds float64 `json:"replay_seconds_mean"`
	// SecondsSaved is (stored - replay) times the group's calls in the
	// window: what the window would have saved. Below zero is slower.
	SecondsSaved float64  `json:"seconds_saved_in_window"`
	StoredTokens *float64 `json:"stored_tokens_mean,omitempty"`
	ReplayTokens *float64 `json:"replay_tokens_mean,omitempty"`
	// TokensSaved is the same for tokens in and out, when both sides
	// reported them.
	TokensSaved *float64 `json:"tokens_saved_in_window,omitempty"`
}

// Candidate is one group that repeats.
type Candidate struct {
	ID       string `json:"id"`
	Caller   string `json:"caller"`
	Template string `json:"template"`
	Model    string `json:"model"`
	Route    string `json:"route"`
	Calls    int    `json:"calls"`
	// Form is "smaller-model", "parameterized-script", or "plain-script".
	Form string `json:"form,omitempty"`
	// To is the rung tried, when there is one.
	To     *Rung           `json:"to,omitempty"`
	Script *ScriptArtifact `json:"script,omitempty"`
	Kind   string          `json:"kind,omitempty"`
	// Skip says why the group was not replayed, or "".
	Skip     string    `json:"skip,omitempty"`
	Sample   *SetScore `json:"sample,omitempty"`
	Variants *SetScore `json:"variants,omitempty"`
	// VariantsUnbuilt is the held-out calls that gave no variant.
	VariantsUnbuilt int `json:"variants_unbuilt,omitempty"`
	// VariantsUnlabelled is the variants the group's own model gave no
	// answer to. Without its answer a variant has no expected answer.
	VariantsUnlabelled int   `json:"variants_unlabelled,omitempty"`
	Cost               *Cost `json:"cost,omitempty"`
	Passed             bool  `json:"passed"`
	// Why is the verdict in words: counts and bars, never text.
	Why string `json:"why,omitempty"`
}

// Report is what one analysis found.
type Report struct {
	Since      string `json:"since"`
	Calls      int    `json:"calls"`
	Groups     int    `json:"groups"`
	Unreadable int    `json:"unreadable"`
	MinCalls   int    `json:"min_calls"`
	Ladder     []Rung `json:"ladder"`
	Below      int    `json:"groups_below_min_calls"`
	// Applied is the calls an applied rule sent on, and its shadows: in
	// Calls, in no group.
	Applied    int         `json:"applied_calls"`
	Candidates []Candidate `json:"candidates"`
}

// groupKey is a caller, template and model.
type groupKey struct{ caller, template, model string }

// GroupID is the 16 hex digits that name a group's proposal file.
func GroupID(caller, template, model string) string {
	sum := sha256.Sum256([]byte(caller + "\x00" + template + "\x00" + model))
	return hex.EncodeToString(sum[:8])
}

// line is the part of a record line the analysis reads.
type line struct {
	Time      string               `json:"time"`
	Caller    string               `json:"caller"`
	Route     string               `json:"route"`
	Model     string               `json:"model"`
	Template  string               `json:"template"`
	Request   json.RawMessage      `json:"request"`
	Output    string               `json:"output"`
	ToolCalls []allotment.ToolCall `json:"tool_calls"`
	Seconds   float64              `json:"seconds"`
	TokensIn  *int                 `json:"tokens_in"`
	TokensOut *int                 `json:"tokens_out"`
	Status    int                  `json:"status"`
	Truncated []string             `json:"truncated"`
	// Applied is set on a call an applied rule sent to a smaller model,
	// and on a shadow. Neither is a step of its own.
	Applied string `json:"applied"`
	at      time.Time
}

// usable says whether a stored call can be replayed and held against: it
// answered, nothing was cut, and its request is a JSON object.
func (l *line) usable() bool {
	if l.Status < 200 || l.Status >= 300 || len(l.Truncated) > 0 {
		return false
	}
	if strings.TrimSpace(l.Output) == "" && len(l.ToolCalls) == 0 {
		return false
	}
	_, ok := decode(l.Request)
	return ok
}

func (l *line) answer() allotment.Answer {
	return allotment.Answer{Output: l.Output, ToolCalls: l.ToolCalls, TokensIn: l.TokensIn, TokensOut: l.TokensOut}
}

// monthFiles is the record's month files that can hold calls since t.
func monthFiles(dir string, since time.Time) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	first := since.UTC().Format("2006-01")
	var out []string
	for _, f := range files {
		month := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		if _, err := time.Parse("2006-01", month); err != nil || month < first {
			continue
		}
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}

// eachLine calls f with each line of the record since a time. A line that
// does not read is counted in bad.
func eachLine(files []string, since time.Time, bad *int, f func(*line)) error {
	for _, path := range files {
		fh, err := os.Open(path)
		if err != nil {
			return err
		}
		rd := bufio.NewReader(fh)
		for {
			raw, rerr := rd.ReadBytes('\n')
			if len(strings.TrimSpace(string(raw))) > 0 {
				var l line
				if json.Unmarshal(raw, &l) != nil {
					*bad++
				} else if t, terr := time.Parse(time.RFC3339Nano, l.Time); terr != nil {
					*bad++
				} else if !t.Before(since) {
					l.at = t
					f(&l)
				}
			}
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				fh.Close()
				return rerr
			}
		}
		fh.Close()
	}
	return nil
}

// replayable are the routes a replay is sent on: the calls that answer
// with text. An embedding has no answer to hold against.
var replayable = map[string]bool{
	"/v1/chat/completions": true, "/v1/completions": true, "/v1/responses": true,
	"/v1/messages": true, "/api/chat": true, "/api/generate": true,
}

// next is the rung below a model on the ladder.
func next(ladder []Rung, model string) (*Rung, string) {
	for i, r := range ladder {
		if r.Model != model {
			continue
		}
		if i+1 == len(ladder) {
			return nil, "the model is the ladder's smallest"
		}
		n := ladder[i+1]
		return &n, ""
	}
	return nil, "the model is not on the ladder"
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

// Analyse reads the record, finds the groups that repeat and, with
// Replay, tries each on the next smaller rung.
func Analyse(ctx context.Context, o Options) (Report, error) {
	if o.MinCalls <= 0 {
		o.MinCalls = DefaultMinCalls
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	rep := Report{Since: o.Since.UTC().Format(time.RFC3339), MinCalls: o.MinCalls, Ladder: o.Ladder, Candidates: []Candidate{}}
	if rep.Ladder == nil {
		rep.Ladder = []Rung{}
	}
	files, err := monthFiles(o.Dir, o.Since)
	if err != nil {
		return rep, err
	}
	// The first pass counts; the second keeps the calls of the candidates
	// only, so a large record is never held whole.
	counts := map[groupKey]int{}
	routes := map[groupKey]string{}
	if err := eachLine(files, o.Since, &rep.Unreadable, func(l *line) {
		rep.Calls++
		if l.Applied != "" {
			// A call an applied rule sent to a smaller model is its rule's
			// to judge, by the shadows; it is no new step.
			rep.Applied++
			return
		}
		k := groupKey{l.Caller, l.Template, l.Model}
		counts[k]++
		routes[k] = l.Route
	}); err != nil {
		return rep, err
	}
	rep.Groups = len(counts)
	var keys []groupKey
	for k, n := range counts {
		switch {
		case k.caller == Caller:
			// The improver's own replays and shadows.
		case n >= o.MinCalls:
			keys = append(keys, k)
		default:
			rep.Below++
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if counts[a] != counts[b] {
			return counts[a] > counts[b]
		}
		return a.caller+"\x00"+a.template+"\x00"+a.model < b.caller+"\x00"+b.template+"\x00"+b.model
	})
	kept := map[groupKey][]*line{}
	for _, k := range keys {
		kept[k] = nil
	}
	unread := 0
	if len(keys) > 0 {
		if err := eachLine(files, o.Since, &unread, func(l *line) {
			k := groupKey{l.Caller, l.Template, l.Model}
			if _, want := kept[k]; want && l.Applied == "" && l.usable() {
				// Only the newest calls a verification uses are kept.
				ls := append(kept[k], l)
				if len(ls) > SampleSize+VariantSize {
					sort.SliceStable(ls, func(i, j int) bool { return ls[i].at.After(ls[j].at) })
					ls = ls[:SampleSize+VariantSize]
				}
				kept[k] = ls
			}
		}); err != nil {
			return rep, err
		}
	}
	replayed := 0
	for _, k := range keys {
		c := Candidate{ID: GroupID(k.caller, k.template, k.model), Caller: k.caller, Template: k.template,
			Model: k.model, Route: routes[k], Calls: counts[k]}
		switch o.Mode {
		case "script":
			switch {
			case !replayable[c.Route]:
				c.Skip = fmt.Sprintf("the route %s is not replayed", c.Route)
			case !o.Replay:
				c.Skip = "not replayed (--no-replay)"
			case o.MaxGroups > 0 && replayed >= o.MaxGroups:
				c.Skip = fmt.Sprintf("past --max-groups %d", o.MaxGroups)
			case o.Builder == nil:
				c.Skip = "no builder model is configured for script synthesis"
			}
			if c.Skip == "" {
				replayed++
				if err := synthesizeAndVerify(ctx, o, &c, kept[k]); err != nil {
					return rep, err
				}
			}
		case "all":
			to, why := next(o.Ladder, k.model)
			tryScript := to == nil && (why == "the model is the ladder's smallest" || len(o.Ladder) == 0)
			if tryScript {
				switch {
				case !replayable[c.Route]:
					c.Skip = fmt.Sprintf("the route %s is not replayed", c.Route)
				case !o.Replay:
					c.Skip = "not replayed (--no-replay)"
				case o.MaxGroups > 0 && replayed >= o.MaxGroups:
					c.Skip = fmt.Sprintf("past --max-groups %d", o.MaxGroups)
				case o.Builder == nil:
					c.Skip = "no builder model is configured for script synthesis"
				}
				if c.Skip == "" {
					replayed++
					if err := synthesizeAndVerify(ctx, o, &c, kept[k]); err != nil {
						return rep, err
					}
				}
			} else {
				c.To = to
				switch {
				case len(o.Ladder) == 0:
					c.Skip = "no ladder is set (improve.ladder in config.yaml)"
				case to == nil:
					c.Skip = why
				case to.Skip != "":
					c.Skip = to.Skip
				case !replayable[c.Route]:
					c.Skip = fmt.Sprintf("the route %s is not replayed", c.Route)
				case !o.Replay:
					c.Skip = "not replayed (--no-replay)"
				case o.MaxGroups > 0 && replayed >= o.MaxGroups:
					c.Skip = fmt.Sprintf("past --max-groups %d", o.MaxGroups)
				}
				if c.Skip == "" {
					replayed++
					c.Form = FormSmallerModel
					if err := verify(ctx, o, &c, kept[k]); err != nil {
						return rep, err
					}
				}
			}
		default:
			to, why := next(o.Ladder, k.model)
			c.To = to
			switch {
			case len(o.Ladder) == 0:
				c.Skip = "no ladder is set (improve.ladder in config.yaml)"
			case to == nil:
				c.Skip = why
			case to.Skip != "":
				c.Skip = to.Skip
			case !replayable[c.Route]:
				c.Skip = fmt.Sprintf("the route %s is not replayed", c.Route)
			case !o.Replay:
				c.Skip = "not replayed (--no-replay)"
			case o.MaxGroups > 0 && replayed >= o.MaxGroups:
				c.Skip = fmt.Sprintf("past --max-groups %d", o.MaxGroups)
			}
			if c.Skip == "" {
				replayed++
				if err := verify(ctx, o, &c, kept[k]); err != nil {
					return rep, err
				}
			}
		}
		kept[k] = nil
		rep.Candidates = append(rep.Candidates, c)
	}
	return rep, nil
}

// verify replays a candidate's sample and variants on its rung.
func verify(ctx context.Context, o Options, c *Candidate, calls []*line) error {
	// The newest first: the sample is what the step does now.
	sort.SliceStable(calls, func(i, j int) bool { return calls[i].at.After(calls[j].at) })
	sample := calls[:min(SampleSize, len(calls))]
	held := calls[len(sample):min(len(calls), SampleSize+VariantSize)]
	if len(sample) == 0 {
		c.Skip = "no stored call answered whole"
		return nil
	}
	rp, err := o.Replayer(*c.To)
	if err != nil {
		c.Skip = err.Error()
		return nil
	}
	c.Kind = Structured
	for _, l := range sample {
		if kindOf(l.answer()) == Prose {
			c.Kind = Prose
		}
	}
	cost := &Cost{}
	var storedSec, replaySec float64
	var storedTok, replayTok float64
	storedTokN, replayTokN, replays := 0, 0, 0
	one := func(route string, body []byte, model string, want allotment.Answer, set *SetScore) error {
		m, ok := decode(body)
		if !ok {
			return nil
		}
		m["model"] = model
		start := o.Clock()
		got, status, err := rp.Replay(ctx, route, encode(m))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		replaySec += o.Clock().Sub(start).Seconds()
		replays++
		failed := err != nil || status < 200 || status >= 300
		mt := match{}
		if !failed {
			mt = compare(c.Kind, want, got)
			if got.TokensIn != nil && got.TokensOut != nil {
				replayTok += float64(*got.TokensIn + *got.TokensOut)
				replayTokN++
			}
		}
		set.add(mt, failed)
		return nil
	}
	c.Sample = &SetScore{}
	for _, l := range sample {
		storedSec += l.Seconds
		if l.TokensIn != nil && l.TokensOut != nil {
			storedTok += float64(*l.TokensIn + *l.TokensOut)
			storedTokN++
		}
		if err := one(l.Route, l.Request, c.To.Model, l.answer(), c.Sample); err != nil {
			return err
		}
	}
	c.Variants = &SetScore{}
	bar := ProseBar
	if c.Kind == Structured {
		bar = StructuredBar
	}
	var why string
	if c.Sample.Rate() >= bar {
		// Only a step that passes its stored calls costs the group's own
		// model the labels of its variants.
		vs, w, err := labelVariants(ctx, o, c, calls, held)
		if err != nil {
			return err
		}
		why = w
		for _, v := range vs {
			if err := one(v.route, v.body, c.To.Model, v.want, c.Variants); err != nil {
				return err
			}
		}
	}
	cost.StoredSeconds = round3(storedSec / float64(len(sample)))
	if replays > 0 {
		cost.ReplaySeconds = round3(replaySec / float64(replays))
	}
	cost.SecondsSaved = round3((cost.StoredSeconds - cost.ReplaySeconds) * float64(c.Calls))
	if storedTokN > 0 && replayTokN > 0 {
		s, r := round3(storedTok/float64(storedTokN)), round3(replayTok/float64(replayTokN))
		saved := round3((s - r) * float64(c.Calls))
		cost.StoredTokens, cost.ReplayTokens, cost.TokensSaved = &s, &r, &saved
	}
	c.Cost = cost
	switch {
	case c.Sample.Rate() < bar:
		c.Why = fmt.Sprintf("the stored calls: %d of %d passed, under the %s bar of %.0f%%", c.Sample.Passed, c.Sample.Calls, c.Kind, bar*100)
	case why != "":
		c.Why = why
	case c.Variants.Calls < MinVariants:
		c.Why = fmt.Sprintf("only %d variants could be made, under %d", c.Variants.Calls, MinVariants)
	case c.Variants.Rate() < bar:
		c.Why = fmt.Sprintf("the variants: %d of %d passed, under the %s bar of %.0f%%", c.Variants.Passed, c.Variants.Calls, c.Kind, bar*100)
	default:
		c.Passed = true
		c.Why = fmt.Sprintf("passed: stored %d of %d, variants %d of %d, %s bar %.0f%%",
			c.Sample.Passed, c.Sample.Calls, c.Variants.Passed, c.Variants.Calls, c.Kind, bar*100)
	}
	return nil
}

// labelled is a held-out variant and its expected answer: the group's
// own model's answer to it.
type labelled struct {
	route string
	body  []byte
	want  allotment.Answer
}

// labelVariants builds the variants of the held-out calls and labels each
// by the group's own model. why is the reason, in words, when that model
// cannot be reached; then no variant is labelled and the group cannot pass.
func labelVariants(ctx context.Context, o Options, c *Candidate, calls, held []*line) (out []labelled, why string, err error) {
	oracle, oerr := OracleFor(o.Oracle, o.Ladder, o.Replayer, c.Model)
	if oerr != nil {
		return nil, "the variants cannot be labelled: " + oerr.Error(), nil
	}
	var bodies [][]byte
	for _, l := range calls {
		bodies = append(bodies, l.Request)
	}
	keep := sharedTokens(bodies)
	for _, l := range held {
		vb, want, ok, lerr := LabelVariant(ctx, oracle, l.Route, l.Request, keep)
		switch {
		case !ok:
			c.VariantsUnbuilt++
		case errors.Is(lerr, ErrNoLabel):
			c.VariantsUnlabelled++
		case lerr != nil:
			return nil, "", lerr
		default:
			out = append(out, labelled{route: l.Route, body: vb, want: want})
		}
	}
	return out, "", nil
}

// Proposal is what a proposal file holds: the group, the rung, the
// scores and the costs. It holds no prompt or answer text. It is applied
// only by `daisugi improve apply` with self_improve on, never here.
type Proposal struct {
	Form      string    `json:"form"`
	Made      string    `json:"made"`
	Since     string    `json:"since"`
	Candidate Candidate `json:"candidate"`
	Applied   bool      `json:"applied"`
	// AppliedAt is when it was applied; Reverted is when its rule was
	// taken out.
	AppliedAt string `json:"applied_at,omitempty"`
	Reverted  string `json:"reverted,omitempty"`
}

// ProposalDir is where proposals go: <data home>/improve/proposals.
func ProposalDir(dataHome string) string {
	return filepath.Join(dataHome, "improve", "proposals")
}

// WriteProposals writes a proposal for each candidate that passed, each
// to <dir>/<group id>.json, and answers the files written. For script
// proposals (2(a) and 2(c)), the verified Python source is written to
// <dir>/../scripts/<group id>.py (mode 0600) and referenced by SHA-256.
// A proposal there already is replaced: the newest verification stands.
func WriteProposals(dir string, rep Report, now time.Time) ([]string, error) {
	var wrote []string
	for _, c := range rep.Candidates {
		if !c.Passed {
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return wrote, err
		}
		form := c.Form
		if form == "" {
			form = FormSmallerModel
		}
		if IsScriptForm(form) {
			if c.Script == nil || c.Script.Source == "" {
				return wrote, fmt.Errorf("script proposal %s has no verified source", c.ID)
			}
			if err := VerifyScriptDigest(c.Script.Source, c.Script.SHA256); err != nil {
				return wrote, err
			}
			scriptPath := filepath.Join(filepath.Dir(dir), "scripts", c.ID+".py")
			if err := writeScriptFile(scriptPath, c.Script.Source); err != nil {
				return wrote, err
			}
		}
		p := Proposal{Form: form, Made: now.UTC().Format(time.RFC3339), Since: rep.Since, Candidate: c}
		b, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return wrote, err
		}
		path := filepath.Join(dir, c.ID+".json")
		tmp, err := os.CreateTemp(dir, ".proposal-*")
		if err != nil {
			return wrote, err
		}
		_, werr := tmp.Write(append(b, '\n'))
		if cerr := tmp.Close(); werr == nil {
			werr = cerr
		}
		if werr == nil {
			werr = os.Chmod(tmp.Name(), 0o600)
		}
		if werr == nil {
			werr = os.Rename(tmp.Name(), path)
		}
		if werr != nil {
			os.Remove(tmp.Name())
			return wrote, werr
		}
		wrote = append(wrote, path)
	}
	return wrote, nil
}
