package callimprove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"daisugi-verify/allotment"
)

// CPU-ARC parameterized script synthesis (ADR-0036, points 2(a) and 2(c)).
//
// Given a candidate call group, SynthesizeScript asks any configured
// provider-agnostic builder ModelClient to turn a small sample of stored
// (input, output) pairs into a pure-stdlib Python function solve(params)
// plus typed parameter extraction specs (regex or JSONPath first, small
// model fallback when needed). It checks static purity, computes the
// irreversible lexical/embedding LookupKey over the masked template, and
// verifies the candidate inside the offline sandbox against BOTH the 10
// stored calls AND the 10 held-out masked/mutated variants at a 100% bar.

const synthSystemPrompt = `You synthesize minimal, pure-stdlib Python scripts that replace repeated LLM calls.

Return ONLY one JSON object (no prose, no markdown fences) with these fields:
{
  "form": "parameterized-script" or "plain-script",
  "params": [
    {
      "name": "param_name",
      "type": "string" | "integer" | "number" | "boolean",
      "pattern": "RE2 regex with 1 capturing group against the user text (optional)",
      "jsonpath": "$.field.path if user text is JSON (optional)",
      "min": 0,
      "max": 1000,
      "required": true
    }
  ],
  "script": "Python source defining def solve(params):"
}

Rules:
1. Prefer "parameterized-script" with RE2 regex or JSONPath patterns whenever the user prompt has changing values (ids, numbers, dates, quoted strings). Use "plain-script" with empty "params" only when solve(params) reads params["user"] directly without parameter extraction.
2. Allowed imports ONLY: json, re, math, decimal, fractions, datetime, collections, itertools, functools, operator, string, statistics, bisect, heapq, typing, enum, unicodedata, hashlib, base64, textwrap, calendar.
3. NO network, NO filesystem, NO os/sys/subprocess/socket/urllib/pathlib/open/eval/exec/compile/getattr/setattr/dunder attributes.
4. solve(params) must return either the exact output string, a JSON-serializable object/list, or {"output": "...", "tool_calls": [{"name": "...", "arguments": "..."}]}.
5. Generalize to unseen values of the parameters, not only the example values.`

type builderResponse struct {
	Form   string         `json:"form"`
	Params []ParamSpec    `json:"params"`
	Schema map[string]any `json:"schema"`
	Script string         `json:"script"`
}

// buildSynthesisUserPrompt formats up to 5 representative stored sample
// pairs for the builder model. Held-out calls are never included so the
// variant verification stays blind.
func buildSynthesisUserPrompt(kind string, sample []*line) string {
	n := min(5, len(sample))
	sys, _ := allotment.PromptParts(sample[0].Request)
	type ex struct {
		User      string               `json:"user"`
		Output    string               `json:"output"`
		ToolCalls []allotment.ToolCall `json:"tool_calls,omitempty"`
	}
	examples := make([]ex, 0, n)
	for i := 0; i < n; i++ {
		_, usr := allotment.PromptParts(sample[i].Request)
		examples = append(examples, ex{
			User:      usr,
			Output:    sample[i].Output,
			ToolCalls: sample[i].ToolCalls,
		})
	}
	payload, _ := json.MarshalIndent(map[string]any{
		"step_kind":     kind,
		"system_prompt": sys,
		"examples":      examples,
	}, "", "  ")
	return "Synthesize a pure-stdlib Python script and parameter extractor spec for these repeated model calls:\n" + string(payload)
}

func parseBuilderResponse(reply string) (*builderResponse, error) {
	cleaned := stripFence(reply)
	start := strings.IndexByte(cleaned, '{')
	end := strings.LastIndexByte(cleaned, '}')
	if start < 0 || end <= start {
		return nil, errors.New("builder model did not return a JSON object")
	}
	var br builderResponse
	if err := json.Unmarshal([]byte(cleaned[start:end+1]), &br); err != nil {
		return nil, fmt.Errorf("builder model returned invalid JSON: %v", err)
	}
	if strings.TrimSpace(br.Script) == "" {
		return nil, errors.New("builder model returned an empty script")
	}
	br.Form = strings.TrimSpace(br.Form)
	if br.Form == "" {
		if len(br.Params) > 0 {
			br.Form = FormParamScript
		} else {
			br.Form = FormPlainScript
		}
	}
	if !IsScriptForm(br.Form) {
		return nil, fmt.Errorf("builder model returned unsupported form %q", br.Form)
	}
	return &br, nil
}

// synthesizeAndVerify runs the full ADR-0036 2(a)/2(c) pipeline for one
// candidate group: determinism check, provider-agnostic builder call,
// purity check, lookup key construction, and offline sandboxed
// verification on both stored calls and held-out variants.
func synthesizeAndVerify(ctx context.Context, o Options, c *Candidate, calls []*line) error {
	sort.SliceStable(calls, func(i, j int) bool { return calls[i].at.After(calls[j].at) })
	sample := calls[:min(SampleSize, len(calls))]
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
	if det, why := CheckDeterministic(c.Kind, calls); !det {
		c.Skip = why
		return nil
	}
	if o.Builder == nil {
		c.Skip = "no builder model is configured for script synthesis"
		return nil
	}
	// A script is held against the group's own model's answers to its
	// variants. Without that model, no builder call is worth making.
	if _, err := OracleFor(o.Oracle, o.Ladder, o.Replayer, c.Model); err != nil {
		c.Skip = "the variants cannot be labelled: " + err.Error()
		return nil
	}
	reply, err := o.Builder.Complete(ctx, synthSystemPrompt, buildSynthesisUserPrompt(c.Kind, sample))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.Why = "script synthesis failed: " + err.Error()
		return nil
	}
	br, err := parseBuilderResponse(reply)
	if err != nil {
		c.Why = err.Error()
		return nil
	}
	if err := CheckScriptPurity(br.Script); err != nil {
		c.Why = "synthesized script rejected by purity check: " + err.Error()
		return nil
	}
	schema := br.Schema
	if len(schema) == 0 && len(br.Params) > 0 {
		schema = BuildParamSchema(br.Params)
	}
	lookup, err := BuildLookupKey(ctx, sample[0].Request, o.Embedder, DefaultLookupThreshold)
	if err != nil {
		c.Why = "could not build lookup key: " + err.Error()
		return nil
	}
	art := &ScriptArtifact{
		Form:   br.Form,
		SHA256: ScriptSHA256(br.Script),
		Params: br.Params,
		Schema: schema,
		Lookup: lookup,
		Source: br.Script,
	}
	if o.BuilderInfo != nil {
		art.BuilderProfile = o.BuilderInfo.Profile
		art.BuilderModel = o.BuilderInfo.Model
	}
	if o.ExtractorInfo != nil && br.Form == FormParamScript {
		art.ExtractorProfile = o.ExtractorInfo.Profile
		art.ExtractorModel = o.ExtractorInfo.Model
		art.ExtractorBaseURL = o.ExtractorBaseURL
	}
	return VerifyScript(ctx, o, c, calls, art)
}
