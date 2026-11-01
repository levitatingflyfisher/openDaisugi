package callimprove

import "daisugi-verify/allotment"

// AnswerMatch is the exported verdict of holding one replay or script
// output against an expected answer.
type AnswerMatch struct {
	Pass bool
	Want int
	Got  int
	Kept int
}

// AnswerKind classifies a stored answer as Structured (JSON or tool calls)
// or Prose.
func AnswerKind(a allotment.Answer) string {
	return kindOf(a)
}

// CompareAnswers holds got against want using ADR-0036 point 3's check
// (exact structured equality for Structured; kept-fact recall/precision
// and length ratio for Prose).
func CompareAnswers(kind string, want, got allotment.Answer) AnswerMatch {
	m := compare(kind, want, got)
	return AnswerMatch{Pass: m.Pass, Want: m.Want, Got: m.Got, Kept: m.Kept}
}

// SharedPromptTokens returns the data-like tokens present in every
// request body so variant mutation preserves prompt constants.
func SharedPromptTokens(bodies [][]byte) map[string]bool {
	return sharedTokens(bodies)
}

// BuildVariant mutates changing tokens (numbers, UUIDs, hex IDs, quoted
// strings) in body while preserving its template hash, and maps those
// same token changes through want.
func BuildVariant(body []byte, want allotment.Answer, keep map[string]bool) ([]byte, allotment.Answer, bool) {
	return makeVariant(body, want, keep)
}

// BuilderScript is the parsed output of a provider-agnostic script
// synthesis builder model.
type BuilderScript struct {
	Form   string
	Params []ParamSpec
	Schema map[string]any
	Script string
}

// ScriptSynthSystemPrompt returns the canonical CPU-ARC pure-stdlib
// Python synthesis system prompt.
func ScriptSynthSystemPrompt() string {
	return synthSystemPrompt
}

// ParseBuilderScript parses and validates the JSON object returned by a
// builder model during CPU-ARC or plain script synthesis.
func ParseBuilderScript(reply string) (*BuilderScript, error) {
	br, err := parseBuilderResponse(reply)
	if err != nil {
		return nil, err
	}
	return &BuilderScript{
		Form:   br.Form,
		Params: br.Params,
		Schema: br.Schema,
		Script: br.Script,
	}, nil
}
