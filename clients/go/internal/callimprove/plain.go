package callimprove

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"daisugi-verify/allotment"
)

// Proposal and rule forms (ADR-0036, point 2).
const (
	// FormSmallerModel is ADR-0036 2(b): replay on the next smaller model.
	FormSmallerModel = "smaller-model"
	// FormParamScript is ADR-0036 2(a): CPU-ARC parameterized script with
	// embedding lookup key, typed parameter schema, and sandboxed execution.
	FormParamScript = "parameterized-script"
	// FormPlainScript is ADR-0036 2(c): deterministic plain script with
	// zero model extraction and zero GPU lease.
	FormPlainScript = "plain-script"
)

// ScriptBar is the verification and runtime pass bar for script rules:
// 100% on both stored calls and held-out mutated variants.
const ScriptBar = 1.0

// IsScriptForm reports whether form is a local script form (2(a) or 2(c)).
func IsScriptForm(form string) bool {
	return form == FormPlainScript || form == FormParamScript
}

// ScriptDir is where synthesized scripts are persisted:
// <data home>/improve/scripts.
func ScriptDir(dataHome string) string {
	return filepath.Join(dataHome, "improve", "scripts")
}

// ScriptPath is <data home>/improve/scripts/<group>.py.
func ScriptPath(dataHome, group string) string {
	return filepath.Join(ScriptDir(dataHome), group+".py")
}

// ScriptArtifact holds the verified metadata of a 2(a) or 2(c) script
// proposal. Source is never serialized into JSON reports or proposal
// metadata; WriteProposals writes it to ScriptPath with mode 0600 and
// records its SHA-256 digest here.
type ScriptArtifact struct {
	Form             string         `json:"form"`
	SHA256           string         `json:"sha256"`
	Params           []ParamSpec    `json:"params,omitempty"`
	Schema           map[string]any `json:"schema,omitempty"`
	Lookup           LookupKey      `json:"lookup"`
	BuilderProfile   string         `json:"builder_profile,omitempty"`
	BuilderModel     string         `json:"builder_model,omitempty"`
	ExtractorProfile string         `json:"extractor_profile,omitempty"`
	ExtractorModel   string         `json:"extractor_model,omitempty"`
	ExtractorBaseURL string         `json:"extractor_base_url,omitempty"`
	Source           string         `json:"-"`
}

// CheckDeterministic checks that no two stored calls in calls with the
// same (system, user) prompt text produced conflicting answers under
// compare(kind, ...).
func CheckDeterministic(kind string, calls []*line) (bool, string) {
	seen := map[string]allotment.Answer{}
	for _, l := range calls {
		sys, usr := allotment.PromptParts(l.Request)
		key := sys + "\x00" + usr
		ans := l.answer()
		if prev, ok := seen[key]; ok {
			if !compare(kind, prev, ans).Pass {
				return false, "identical stored inputs gave different answers"
			}
			continue
		}
		seen[key] = ans
	}
	return true, ""
}

// ExecuteScriptArtifact runs a verified 2(a) or 2(c) script artifact on
// one raw request body:
//  1. Verifies source against art.SHA256 (fail closed).
//  2. For 2(a) parameterized-script, checks LookupKey similarity; a score
//     below threshold returns PassThrough=true (no rule miss, no demotion).
//  3. Extracts and validates parameters (regex/JSONPath first, small model
//     fallback for 2(a); direct prompt input or deterministic regex for 2(c)).
//  4. Executes solve(params) inside the offline sandbox.
func ExecuteScriptArtifact(ctx context.Context, sb *Sandbox, emb Embedder, extractor ModelClient, art *ScriptArtifact, source string, body []byte) allotment.ScriptOutcome {
	if art == nil {
		return allotment.ScriptOutcome{Err: "missing script artifact"}
	}
	if err := VerifyScriptDigest(source, art.SHA256); err != nil {
		return allotment.ScriptOutcome{Err: err.Error()}
	}
	if art.Form == FormParamScript {
		matched, _, err := art.Lookup.Matches(ctx, body, emb)
		if err != nil {
			return allotment.ScriptOutcome{Err: "lookup check failed: " + err.Error()}
		}
		if !matched {
			return allotment.ScriptOutcome{PassThrough: true}
		}
	}
	sys, usr := allotment.PromptParts(body)
	var params map[string]any
	if len(art.Params) > 0 {
		var ext ModelClient
		if art.Form == FormParamScript {
			ext = extractor
		}
		vals, _, err := ExtractParams(ctx, usr, art.Params, art.Schema, ext)
		if err != nil {
			return allotment.ScriptOutcome{Err: err.Error()}
		}
		params = vals
	} else {
		params = map[string]any{"user": usr, "system": sys}
	}
	ans, err := sb.RunScript(ctx, source, art.SHA256, params)
	if err != nil {
		return allotment.ScriptOutcome{Err: err.Error()}
	}
	return allotment.ScriptOutcome{Answer: ans}
}

// VerifyScript verifies a synthesized script artifact inside the offline
// sandbox against BOTH the stored sample (up to 10 newest calls) AND the
// held-out masked/mutated variants (up to 10 older calls). It requires a
// 100% pass rate on both sets and at least MinVariants held-out variants.
func VerifyScript(ctx context.Context, o Options, c *Candidate, calls []*line, art *ScriptArtifact) error {
	sort.SliceStable(calls, func(i, j int) bool { return calls[i].at.After(calls[j].at) })
	sample := calls[:min(SampleSize, len(calls))]
	held := calls[len(sample):min(len(calls), SampleSize+VariantSize)]
	if len(sample) == 0 {
		c.Skip = "no stored call answered whole"
		return nil
	}
	c.Kind = Structured
	for _, l := range sample {
		if kindOf(l.answer()) == Prose {
			c.Kind = Prose
		}
	}
	c.Form = art.Form
	c.Script = art
	sb := o.Sandbox
	if sb == nil {
		sb = DefaultSandbox()
	}
	emb := o.Embedder
	if emb == nil {
		emb = LexicalEmbedder{}
	}
	var storedSec, replaySec float64
	var storedTok float64
	storedTokN, runs := 0, 0
	runOne := func(body []byte, want allotment.Answer, set *SetScore) error {
		start := o.Clock()
		out := ExecuteScriptArtifact(ctx, sb, emb, o.Extractor, art, art.Source, body)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		replaySec += o.Clock().Sub(start).Seconds()
		runs++
		failed := out.PassThrough || out.Err != ""
		mt := match{}
		if !failed {
			mt = compare(c.Kind, want, out.Answer)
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
		if err := runOne(l.Request, l.answer(), c.Sample); err != nil {
			return err
		}
	}
	c.Variants = &SetScore{}
	var why string
	if c.Sample.Rate() >= ScriptBar {
		// Only a script that passes the stored calls costs the group's own
		// model the labels of its variants.
		vs, w, err := labelVariants(ctx, o, c, calls, held)
		if err != nil {
			return err
		}
		why = w
		for _, v := range vs {
			if err := runOne(v.body, v.want, c.Variants); err != nil {
				return err
			}
		}
	}
	cost := &Cost{
		StoredSeconds: round3(storedSec / float64(len(sample))),
	}
	if runs > 0 {
		cost.ReplaySeconds = round3(replaySec / float64(runs))
	}
	cost.SecondsSaved = round3((cost.StoredSeconds - cost.ReplaySeconds) * float64(c.Calls))
	if storedTokN > 0 {
		s := round3(storedTok / float64(storedTokN))
		r := 0.0
		saved := round3((s - r) * float64(c.Calls))
		cost.StoredTokens, cost.ReplayTokens, cost.TokensSaved = &s, &r, &saved
	}
	c.Cost = cost
	switch {
	case c.Sample.Rate() < ScriptBar:
		c.Why = fmt.Sprintf("script on stored calls: %d of %d passed, under the 100%% script bar", c.Sample.Passed, c.Sample.Calls)
	case why != "":
		c.Why = why
	case c.Variants.Calls < MinVariants:
		c.Why = fmt.Sprintf("only %d variants could be made, under %d", c.Variants.Calls, MinVariants)
	case c.Variants.Rate() < ScriptBar:
		c.Why = fmt.Sprintf("script on variants: %d of %d passed, under the 100%% script bar", c.Variants.Passed, c.Variants.Calls)
	default:
		c.Passed = true
		c.Why = fmt.Sprintf("passed (%s): stored %d of %d, variants %d of %d, 100%% script bar",
			art.Form, c.Sample.Passed, c.Sample.Calls, c.Variants.Passed, c.Variants.Calls)
	}
	return nil
}

// writeScriptFile writes a verified script atomically with mode 0600.
func writeScriptFile(path, source string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".script-*")
	if err != nil {
		return err
	}
	_, werr := tmp.WriteString(source)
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
		_ = os.Remove(tmp.Name())
	}
	return werr
}

// LoadVerifiedScript reads ScriptPath(dataHome, group), checks its
// SHA-256 against wantSHA256, and re-runs CheckScriptPurity (fail closed).
func LoadVerifiedScript(dataHome, group, wantSHA256 string) (string, error) {
	if !validGroup(group) {
		return "", fmt.Errorf("invalid group id %q", group)
	}
	raw, err := os.ReadFile(ScriptPath(dataHome, group))
	if err != nil {
		return "", fmt.Errorf("script file unreadable: %w", err)
	}
	src := string(raw)
	if err := VerifyScriptDigest(src, wantSHA256); err != nil {
		return "", err
	}
	if err := CheckScriptPurity(src); err != nil {
		return "", err
	}
	return src, nil
}
