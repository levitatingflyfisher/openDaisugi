package allotment

// Answer is a model's answer as the call record keeps it.
type Answer struct {
	Output    string
	ToolCalls []ToolCall
	Stop      string
	TokensIn  *int
	TokensOut *int
	// Error is the body of an answer with a status of 400 or above.
	Error string
}

// ReadAnswer reads a whole answer body the way a door records one: a
// stream joined, the tool calls, the stop reason and the token counts.
// The improver reads its replays with it, so a replay and the stored call
// it is held against are read alike.
func ReadAnswer(contentType string, status int, body []byte) Answer {
	a := newAssembler(contentType, status)
	a.Write(body)
	var ans Answer
	ans.Error = a.finish()
	ans.Output, _ = a.output()
	for _, t := range a.tools {
		ans.ToolCalls = append(ans.ToolCalls, *t)
	}
	ans.Stop, ans.TokensIn, ans.TokensOut = a.stop, a.in, a.out
	return ans
}
