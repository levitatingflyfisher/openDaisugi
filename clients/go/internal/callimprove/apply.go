package callimprove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/config"
)

// Applying a proposal (ADR-0036, points 2(b) and 4). `daisugi improve
// apply GROUP` turns a proposal into a rule in <data home>/improve/
// applied.json; the doors read that file and send the group's calls to
// the rule's smaller model. A door sends the first applied call of a rule
// and every ShadowEvery-th after it to the original model as well, in the
// background, and the rule book holds the two answers against each other
// with the proposal's own check. When the misses in the last Window
// shadows pass what the proposal's bar allows, the rule is demoted: it
// stays in the file, turned off with the reason, and the door sends the
// group to the original model again. `daisugi improve revert GROUP`
// takes a rule out. Nothing is applied unless self_improve is on, and a
// door follows no rule while it is off.

// DefaultShadowEvery is how often an applied call is also sent to the
// original model: the first, and one in twenty after it. One in twenty
// adds a twentieth of the original model's load as background work, the
// cost of the check. With a window of ten shadows a drift shows within
// 200 calls: on Pando's step, about 1,758 waiting summaries, that is
// some 88 checks over the whole backlog.
const DefaultShadowEvery = 20

// DefaultWindow is how many of the newest shadows the pass rate is read
// over. Ten is the improver's own sample size (SampleSize).
const DefaultWindow = 10

// Rule states.
const (
	StateOn      = "on"
	StateDemoted = "demoted"
)

// Rule is one applied proposal.
type Rule struct {
	Group    string `json:"group"`
	Caller   string `json:"caller"`
	Template string `json:"template"`
	// Model is the model the caller asks for; ToModel is the model the
	// door sends the call to (or "script" for a local script rule).
	Model string `json:"model"`
	Route string `json:"route"`
	// Form is "smaller-model", "parameterized-script", or "plain-script".
	// Empty on rules written before 2(a)/2(c) means "smaller-model".
	Form string `json:"form,omitempty"`
	// Kind and Bar are the proposal's check: structured or prose, and the
	// share of shadows that must pass.
	Kind    string  `json:"kind"`
	Bar     float64 `json:"bar"`
	Profile string  `json:"profile"`
	ToModel string  `json:"to_model"`
	// BaseURL is the profile's base URL at apply. The key is never
	// written here; a door reads it from the profile's key_env.
	BaseURL string `json:"base_url,omitempty"`
	// Script holds the verified metadata for 2(a)/2(c) script rules.
	Script      *ScriptArtifact `json:"script,omitempty"`
	ShadowEvery int             `json:"shadow_every"`
	Window      int             `json:"window"`
	// Applied is when the rule was applied. It also names this apply.
	Applied string `json:"applied"`
	State   string `json:"state"`
	// Demoted is why the rule was turned off, and when.
	Demoted   string `json:"demoted,omitempty"`
	DemotedAt string `json:"demoted_at,omitempty"`
	// Shadows and ShadowsPassed count every shadow judged; Recent is the
	// newest Window verdicts, the oldest first.
	Shadows       int `json:"shadows"`
	ShadowsPassed int `json:"shadows_passed"`
	// Fallbacks counts the applied calls the small model could not
	// answer, sent to the original model instead. Each is a miss in
	// Recent.
	Fallbacks int    `json:"fallbacks"`
	Recent    []bool `json:"recent"`
}

// Allowed is how many misses the newest Window shadows may hold: what
// the bar leaves over the window. A structured rule allows none: a wrong
// field is a wrong answer for the caller. A prose rule with the bar of
// 90% allows one in ten.
func (r Rule) Allowed() int {
	return int(math.Floor((1-r.Bar)*float64(r.Window) + 1e-9))
}

// Misses is the misses in Recent.
func (r Rule) Misses() int {
	n := 0
	for _, ok := range r.Recent {
		if !ok {
			n++
		}
	}
	return n
}

// Rules is the applied rules file.
type Rules struct {
	Rules []Rule `json:"rules"`
}

// AppliedPath is <data home>/improve/applied.json.
func AppliedPath(dataHome string) string {
	return filepath.Join(dataHome, "improve", "applied.json")
}

func lockPath(dataHome string) string {
	return filepath.Join(dataHome, "improve", "applied.lock")
}

// ReadRules reads the applied rules: none when the file is not there.
func ReadRules(dataHome string) (Rules, error) {
	var rs Rules
	b, err := os.ReadFile(AppliedPath(dataHome))
	if errors.Is(err, os.ErrNotExist) {
		return rs, nil
	}
	if err != nil {
		return rs, err
	}
	if err := json.Unmarshal(b, &rs); err != nil {
		return rs, fmt.Errorf("%s does not read as applied rules: %v", AppliedPath(dataHome), err)
	}
	return rs, nil
}

// writeJSON writes a file whole, mode 0600, by a rename.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		return err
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
	}
	return werr
}

// locked runs f under the lock of the applied rules: the command and
// every door write the file, each a read, a change and a write.
func locked(dataHome string, f func() error) error {
	if err := os.MkdirAll(filepath.Dir(lockPath(dataHome)), 0o700); err != nil {
		return err
	}
	fh, err := os.OpenFile(lockPath(dataHome), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	if err := syscall.Flock(int(fh.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(fh.Fd()), syscall.LOCK_UN)
	return f()
}

// changeRules reads the rules, lets f change them, and writes them back.
func changeRules(dataHome string, f func(*Rules) error) error {
	return locked(dataHome, func() error {
		rs, err := ReadRules(dataHome)
		if err != nil {
			return err
		}
		if err := f(&rs); err != nil {
			return err
		}
		return writeJSON(AppliedPath(dataHome), rs)
	})
}

// ReadProposal reads one proposal by its group id.
func ReadProposal(dataHome, group string) (Proposal, error) {
	var p Proposal
	if !validGroup(group) {
		return p, fmt.Errorf("a group is 16 hex digits, not %q", group)
	}
	b, err := os.ReadFile(filepath.Join(ProposalDir(dataHome), group+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return p, fmt.Errorf("no proposal %s (daisugi improve list shows them)", group)
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("proposal %s does not read: %v", group, err)
	}
	return p, nil
}

func validGroup(g string) bool {
	if len(g) != 16 {
		return false
	}
	for _, c := range g {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ReadProposals reads every proposal, by group id.
func ReadProposals(dataHome string) ([]Proposal, error) {
	files, err := filepath.Glob(filepath.Join(ProposalDir(dataHome), "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []Proposal
	for _, f := range files {
		var p Proposal
		b, err := os.ReadFile(f)
		if err != nil {
			return out, err
		}
		if json.Unmarshal(b, &p) != nil {
			return out, fmt.Errorf("%s does not read as a proposal", filepath.Base(f))
		}
		out = append(out, p)
	}
	return out, nil
}

// Target is where an applied rule sends the calls: the rung's profile,
// its model and its base URL as the profile names them now.
type Target struct {
	Profile, Model, BaseURL string
}

// Apply turns a proposal into a rule and marks the proposal applied. It
// applies only a proposal that passed: for a smaller-model proposal, to
// the rung it was verified on; for a plain-script or parameterized-script
// proposal, only after re-verifying the script file's SHA-256 and static
// purity. A rule there already for the group is replaced: the newest
// apply stands, with a fresh window.
func Apply(dataHome, group string, to Target, now time.Time) (Rule, error) {
	var rule Rule
	err := locked(dataHome, func() error {
		p, err := ReadProposal(dataHome, group)
		if err != nil {
			return err
		}
		c := p.Candidate
		form := p.Form
		if form == "" {
			form = FormSmallerModel
		}
		if c.ID != group || GroupID(c.Caller, c.Template, c.Model) != group {
			return fmt.Errorf("proposal %s names another group", group)
		}
		if c.Kind != Structured && c.Kind != Prose {
			return fmt.Errorf("proposal %s has no check kind", group)
		}
		at := now.UTC().Format(time.RFC3339Nano)
		switch {
		case form == FormSmallerModel:
			switch {
			case !c.Passed || c.To == nil:
				return fmt.Errorf("proposal %s did not pass its check", group)
			case to.Profile != c.To.Profile:
				return fmt.Errorf("proposal %s was verified on the profile %s, not %s", group, c.To.Profile, to.Profile)
			case to.Model != c.To.Model:
				return fmt.Errorf("the profile %s now names the model %s, not %s as when proposal %s was verified; run daisugi improve calls --propose again", to.Profile, to.Model, c.To.Model, group)
			}
			bar := ProseBar
			if c.Kind == Structured {
				bar = StructuredBar
			}
			rule = Rule{Group: group, Caller: c.Caller, Template: c.Template, Model: c.Model, Route: c.Route,
				Form: FormSmallerModel, Kind: c.Kind, Bar: bar, Profile: to.Profile, ToModel: to.Model, BaseURL: to.BaseURL,
				ShadowEvery: DefaultShadowEvery, Window: DefaultWindow, Applied: at, State: StateOn, Recent: []bool{}}
		case IsScriptForm(form):
			if !c.Passed || c.Script == nil {
				return fmt.Errorf("proposal %s did not pass its script check", group)
			}
			if _, err := LoadVerifiedScript(dataHome, group, c.Script.SHA256); err != nil {
				return fmt.Errorf("proposal %s script failed verification: %w", group, err)
			}
			rule = Rule{Group: group, Caller: c.Caller, Template: c.Template, Model: c.Model, Route: c.Route,
				Form: form, Kind: c.Kind, Bar: ScriptBar, Profile: "script", ToModel: "script", Script: c.Script,
				ShadowEvery: DefaultShadowEvery, Window: DefaultWindow, Applied: at, State: StateOn, Recent: []bool{}}
		default:
			return fmt.Errorf("proposal %s has unsupported form %q", group, p.Form)
		}
		rs, err := ReadRules(dataHome)
		if err != nil {
			return err
		}
		var kept []Rule
		for _, r := range rs.Rules {
			if r.Group != group {
				kept = append(kept, r)
			}
		}
		rs.Rules = append(kept, rule)
		if err := writeJSON(AppliedPath(dataHome), rs); err != nil {
			return err
		}
		p.Applied, p.AppliedAt, p.Reverted = true, at, ""
		return writeJSON(filepath.Join(ProposalDir(dataHome), group+".json"), p)
	})
	return rule, err
}

// Revert takes a rule out and marks its proposal reverted. It answers the
// rule as it stood.
func Revert(dataHome, group string, now time.Time) (Rule, error) {
	var rule Rule
	if !validGroup(group) {
		return rule, fmt.Errorf("a group is 16 hex digits, not %q", group)
	}
	err := locked(dataHome, func() error {
		rs, err := ReadRules(dataHome)
		if err != nil {
			return err
		}
		found := false
		var kept []Rule
		for _, r := range rs.Rules {
			if r.Group == group {
				rule, found = r, true
				continue
			}
			kept = append(kept, r)
		}
		if !found {
			return fmt.Errorf("no rule %s is applied", group)
		}
		rs.Rules = kept
		if err := writeJSON(AppliedPath(dataHome), rs); err != nil {
			return err
		}
		p, err := ReadProposal(dataHome, group)
		if err != nil {
			// The rule is out; a proposal gone since is nothing to mark.
			return nil
		}
		p.Applied, p.Reverted = false, now.UTC().Format(time.RFC3339Nano)
		return writeJSON(filepath.Join(ProposalDir(dataHome), group+".json"), p)
	})
	return rule, err
}

// Book is the applied rules as a door reads them: it reads the file again
// when the file or config.yaml changes, follows no rule while
// self_improve is off, and keeps each rule's shadows.
type Book struct {
	home string
	// keyOf is the key of an agent profile, or "".
	keyOf            func(profile string) string
	now              func() time.Time
	log              func(string)
	sandbox          *Sandbox
	embedder         Embedder
	extractorFactory func(profile string) (ModelClient, error)

	mu          sync.Mutex
	rulesStamp  fileStamp
	cfgStamp    fileStamp
	loaded      bool
	selfImprove bool
	rules       []Rule
	keys        map[string]string
}

// SetSandbox configures the sandbox used to execute verified script rules.
func (b *Book) SetSandbox(sb *Sandbox) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sandbox = sb
}

// SetEmbedder configures the embedder used for 2(a) lookup key matching.
func (b *Book) SetEmbedder(emb Embedder) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.embedder = emb
}

// SetExtractorFactory configures the provider-agnostic fallback extractor
// builder for 2(a) parameterized script rules.
func (b *Book) SetExtractorFactory(fn func(profile string) (ModelClient, error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.extractorFactory = fn
}

type fileStamp struct {
	ok    bool
	mtime time.Time
	size  int64
	ino   uint64
}

func stampOf(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	s := fileStamp{ok: true, mtime: fi.ModTime(), size: fi.Size()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		s.ino = st.Ino
	}
	return s
}

// NewBook is the rule book of the data home. keyOf answers a profile's
// key; log gets a line when the file does not read.
func NewBook(dataHome string, keyOf func(string) string, log func(string)) *Book {
	if keyOf == nil {
		keyOf = func(string) string { return "" }
	}
	if log == nil {
		log = func(string) {}
	}
	return &Book{home: dataHome, keyOf: keyOf, now: time.Now, log: log}
}

// reload reads the rules and self_improve again when either file changed.
// The caller holds mu.
func (b *Book) reload() {
	rs, cs := stampOf(AppliedPath(b.home)), stampOf(filepath.Join(b.home, "config.yaml"))
	if b.loaded && rs == b.rulesStamp && cs == b.cfgStamp {
		return
	}
	b.loaded, b.rulesStamp, b.cfgStamp = true, rs, cs
	cfg, err := config.Load(filepath.Join(b.home, "config.yaml"))
	b.selfImprove = err == nil && cfg.SelfImprove
	got, err := ReadRules(b.home)
	if err != nil {
		// Closed: a file that does not read applies no rule.
		b.log("improve: " + err.Error() + "; no rule is applied")
		got = Rules{}
	}
	b.rules = got.Rules
	b.keys = map[string]string{}
	for _, r := range b.rules {
		if _, ok := b.keys[r.Profile]; !ok {
			b.keys[r.Profile] = b.keyOf(r.Profile)
		}
	}
}

// Route answers the smaller-model rule that is on for a caller, template
// and model.
func (b *Book) Route(caller, template, model string) (allotment.DoorRoute, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reload()
	if !b.selfImprove {
		return allotment.DoorRoute{}, false
	}
	for _, r := range b.rules {
		if r.State == StateOn && !IsScriptForm(r.Form) && r.Caller == caller && r.Template == template && allotment.SameModel(r.Model, model) {
			return allotment.DoorRoute{Group: r.Group, Stamp: r.Applied, BaseURL: r.BaseURL, Model: r.ToModel,
				Key: b.keys[r.Profile], ShadowEvery: r.ShadowEvery}, true
		}
	}
	return allotment.DoorRoute{}, false
}

// ScriptRoute implements allotment.DoorScriptRules: it answers a
// verified local script rule (ADR-0036 2(a) or 2(c)) that is on for a
// caller, template and model. Before every execution the script file's
// SHA-256 and static purity are re-verified fail-closed.
func (b *Book) ScriptRoute(caller, template, model string) (allotment.DoorScriptRoute, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reload()
	if !b.selfImprove {
		return allotment.DoorScriptRoute{}, false
	}
	sb := b.sandbox
	if sb == nil {
		sb = DefaultSandbox()
	}
	emb := b.embedder
	if emb == nil {
		emb = LexicalEmbedder{}
	}
	extFactory := b.extractorFactory
	for _, r := range b.rules {
		if r.State == StateOn && IsScriptForm(r.Form) && r.Script != nil && r.Caller == caller && r.Template == template && allotment.SameModel(r.Model, model) {
			ruleCopy := r
			scriptCopy := *r.Script
			home := b.home
			return allotment.DoorScriptRoute{
				Group:       ruleCopy.Group,
				Stamp:       ruleCopy.Applied,
				Form:        ruleCopy.Form,
				ShadowEvery: ruleCopy.ShadowEvery,
				Run: func(ctx context.Context, body []byte) allotment.ScriptOutcome {
					src, err := LoadVerifiedScript(home, ruleCopy.Group, scriptCopy.SHA256)
					if err != nil {
						return allotment.ScriptOutcome{Err: err.Error()}
					}
					var ext ModelClient
					if ruleCopy.Form == FormParamScript && scriptCopy.ExtractorProfile != "" && extFactory != nil {
						ext = &lazyModelClient{profile: scriptCopy.ExtractorProfile, make: extFactory}
					}
					return ExecuteScriptArtifact(ctx, sb, emb, ext, &scriptCopy, src, body)
				},
			}, true
		}
	}
	return allotment.DoorScriptRoute{}, false
}

type lazyModelClient struct {
	profile string
	make    func(string) (ModelClient, error)
}

func (l *lazyModelClient) Complete(ctx context.Context, system, user string) (string, error) {
	c, err := l.make(l.profile)
	if err != nil {
		return "", err
	}
	return c.Complete(ctx, system, user)
}

// Judge holds a shadow: the small model's answer against the original's,
// by the rule's check. A miss that takes the newest Window checks (shadows
// and fallbacks) past what the bar allows demotes the rule.
func (b *Book) Judge(rt allotment.DoorRoute, small allotment.Answer, smallStatus int, orig allotment.Answer, origStatus int) allotment.ShadowResult {
	if origStatus < 200 || origStatus >= 300 {
		return allotment.ShadowResult{Verdict: fmt.Sprintf("none: the original model answered %d", origStatus)}
	}
	return b.count(rt, func(r *Rule) bool {
		pass := smallStatus >= 200 && smallStatus < 300 && compare(r.Kind, orig, small).Pass
		r.Shadows++
		if pass {
			r.ShadowsPassed++
		}
		return pass
	})
}

// count adds one check to a rule that is on: judge counts it and answers
// whether it passed. A miss that takes the newest Window checks past what
// the bar allows demotes the rule.
func (b *Book) count(rt allotment.DoorRoute, judge func(*Rule) bool) allotment.ShadowResult {
	res := allotment.ShadowResult{Verdict: "none: the rule is no longer applied"}
	err := changeRules(b.home, func(rs *Rules) error {
		for i := range rs.Rules {
			r := &rs.Rules[i]
			if r.Group != rt.Group || r.Applied != rt.Stamp {
				continue
			}
			if r.State != StateOn {
				res.Verdict = "none: the rule is " + r.State
				return nil
			}
			pass := judge(r)
			res.Verdict = "miss"
			if pass {
				res.Verdict = "pass"
			}
			r.Recent = append(r.Recent, pass)
			if w := max(r.Window, 1); len(r.Recent) > w {
				r.Recent = r.Recent[len(r.Recent)-w:]
			}
			if m := r.Misses(); m > r.Allowed() {
				r.State = StateDemoted
				r.Demoted = fmt.Sprintf("%d miss(es) in the last %d check(s); the %s bar of %.0f%% allows %d in %d",
					m, len(r.Recent), r.Kind, r.Bar*100, r.Allowed(), r.Window)
				r.DemotedAt = b.now().UTC().Format(time.RFC3339Nano)
				res.Demoted = r.Demoted
			}
			return nil
		}
		return nil
	})
	if err != nil {
		b.log("improve: a check of rule " + rt.Group + " was not kept: " + err.Error())
		return allotment.ShadowResult{Verdict: "none: the rules file could not be written"}
	}
	return res
}

// Fallback counts an applied call the small model could not answer (it
// could not be reached, did not answer in time, or answered 5xx) as a
// miss of its rule: a small model that keeps failing is demoted.
func (b *Book) Fallback(rt allotment.DoorRoute, reason string) allotment.ShadowResult {
	return b.count(rt, func(r *Rule) bool {
		r.Fallbacks++
		return false
	})
}
