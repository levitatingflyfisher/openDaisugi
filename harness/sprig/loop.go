package sprig

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// clarifyNudge is sent once when a reply is neither a clean tool call nor a
// plausible final answer, so a botched call is corrected instead of being
// silently accepted as the (wrong) answer.
const clarifyNudge = "Your last reply was not a valid tool call and not a final answer. " +
	"Reply with ONLY a ```sprig-tool block to call a tool, or your final answer as plain text."

// Message is one turn in the conversation. An assistant turn either finishes
// (Text, no Calls) or requests tools (Calls). A tool turn carries a result.
// Model and Usage are populated when the backend actually knows them: the API
// backend (path E, model_api.go's parseAPIResponse) fills both from the
// Messages API's own model and usage fields; the claude-code backend
// (model_claude.go) sets Model from its own config and Usage from the
// `claude -p --output-format json` envelope (see parseClaudeCLIEnvelope).
// The plain-text default carries no token counts, which is why sprig asks
// for the json format instead.
type Message struct {
	Role  string // "user" | "assistant" | "tool"
	Text  string
	Parts []ContentPart
	Calls []ToolCall
	Model string
	Usage Usage
}

// Model is the only thing sprig doesn't own — swap in claude-code, an API, or a
// local model. Given the history, it returns the next assistant turn.
type Model interface {
	Next(history []Message) (Message, error)
}

// Observer receives the agent's state transitions as they happen, so a fleet can
// fuse status across many agents without scraping. States: "running", "tool:<name>",
// "blocked" (a warden refusal), "done", "failed". Optional — nil means no reporting.
type Observer interface {
	OnState(state string)
}

// Agent is the whole harness: a model, a checked executor, a turn budget. The loop
// is deliberately tiny — "an LLM, a loop, and enough tokens."
type Agent struct {
	Model    Model
	Exec     *Executor
	MaxTurns int
	Observer Observer // optional: reports state transitions for fleet supervision
	History  []Message

	// SessionObserver is a DISTINCT field and type from Observer above — it
	// writes the session tree (session_tree.go: prompt/assistant/tool_call/
	// verdict/tool_result), Observer reports coarse fleet state ("running",
	// "blocked", "done"). Optional: nil means no session tree.
	SessionObserver SessionObserver

	// SeedHistory prefixes History for a resumed session (--session-dir
	// --resume): rebuilt from the session tree's head path by
	// HistoryFromEntries. Nil (the default) reproduces the old behavior —
	// Run starts from just the new task.
	SeedHistory []Message

	// MaxTokens caps the tokens the run may use, when CapTokens is set:
	// before each model call the loop stops once the four usage counts of
	// its turns, plus ExtraTokens, reach it. One turn may overshoot.
	MaxTokens int
	CapTokens bool
	// ExtraTokens is the tokens spent outside this loop's own turns (the
	// branches of the children it started). Nil is none.
	ExtraTokens func() int

	// NoTools is a run that offers the model no tool (--tools none): a
	// reply that calls one fails the run.
	NoTools bool

	// Help, when set, is the run's help tool. A valid call ends the run
	// after the calls of that turn: Run returns the text, and Help holds
	// the kind and the text.
	Help *HelpTool

	// ContextCeiling caps the single-turn context window size (fresh +
	// cacheRead + cacheWrite). Zero disables the check. When set, the loop
	// emits a warning at 80% and triggers handoff/refusal at 100% before
	// issuing another model call.
	ContextCeiling int
	// SoftCompactTokens is an optional advisory compaction threshold (0 = off).
	// When > 0 and ContextTokens reaches SoftCompactTokens, the loop emits a
	// non-blocking "soft_compact_advisory" ContextEvent without halting the run.
	SoftCompactTokens int
	// OnContextEvent receives structured context warning, advisory, and ceiling events.
	OnContextEvent func(ContextEvent)
	// OnContextHandoff runs when ContextCeiling is reached, e.g. to flush a
	// handoff summary into Pando before rotation.
	OnContextHandoff func(handoff string, tokens, ceiling int) error

	// FreeHand, when enabled, appends a compact per-turn resource meter at the
	// tail of tool results so KV prefix caches remain completely untouched.
	FreeHand *FreeHandMeter

	// MMFoldAfter enables MM-ContextFold (arXiv:2609.23121): visual turns older
	// than MMFoldAfter completed assistant turns are folded into compact
	// deterministic markers in the active prompt view while Agent.History keeps
	// the original media://sha256:... handles intact. Zero disables folding.
	MMFoldAfter int

	// ToolFold, when enabled, deterministically folds verbose tool outputs
	// using adaptive head+tail+critical-signal preservation while indexing the
	// verbatim output in ToolFold.Store for lossless expand_ref retrieval.
	ToolFold *ToolFoldOptions

	// PreTriage optionally carries the CPU-ARC-inspired local pre-triage
	// routing decision for session telemetry and cost estimation.
	PreTriage *PreTriageDecision

	clarified         bool // whether the current unclear reply has already been nudged
	contextWarned     bool // whether the 80% context warning has already been emitted
	softCompactSent   bool // whether the soft-compact advisory event has already been emitted
	contextCeilSent   bool // whether the 100% context ceiling event has already been emitted
	toolFoldStats     ToolFoldStats
	mmFoldParts       int
	mmFoldTokensSaved int
}

// TokensUsed is the four usage counts of every assistant turn so far,
// plus ExtraTokens.
func (a *Agent) TokensUsed() int {
	n := 0
	for _, m := range a.History {
		if m.Role == "assistant" {
			for _, c := range []int{m.Usage.Fresh, m.Usage.Out, m.Usage.CacheRead, m.Usage.CacheWrite, m.Usage.Thoughts} {
				n = satAdd(n, c)
			}
		}
	}
	if a.ExtraTokens != nil {
		n = satAdd(n, a.ExtraTokens())
	}
	return n
}

// satAdd adds a count to a sum of counts: a negative count adds nothing,
// and the sum holds at the largest int instead of wrapping.
func satAdd(a, b int) int {
	if b <= 0 {
		return a
	}
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

// ModelTurns is the number of assistant turns in the history.
func (a *Agent) ModelTurns() int {
	n := 0
	for _, m := range a.History {
		if m.Role == "assistant" {
			n++
		}
	}
	return n
}

func (a *Agent) report(state string) {
	if a.Observer != nil {
		a.Observer.OnState(state)
	}
}

func (a *Agent) maybeSoftCompactAdvisory() {
	if a.SoftCompactTokens <= 0 || a.softCompactSent {
		return
	}
	ctx := a.ContextTokens()
	if ctx < a.SoftCompactTokens {
		return
	}
	a.softCompactSent = true
	pct := 0
	if a.ContextCeiling > 0 {
		pct = (ctx * 100) / a.ContextCeiling
	}
	if a.OnContextEvent != nil {
		a.OnContextEvent(ContextEvent{
			Event:       "soft_compact_advisory",
			Tokens:      ctx,
			Ceiling:     a.ContextCeiling,
			SoftCompact: a.SoftCompactTokens,
			Percent:     pct,
			Action:      "advisory",
		})
	}
	a.report("context:soft_compact")
}

func (a *Agent) maybeWarnContext() {
	a.maybeSoftCompactAdvisory()
	if a.ContextCeiling <= 0 || a.contextWarned {
		return
	}
	ctx := a.ContextTokens()
	if ctx < contextWarnThreshold(a.ContextCeiling) || ctx >= a.ContextCeiling {
		return
	}
	a.contextWarned = true
	pct := (ctx * 100) / a.ContextCeiling
	if a.OnContextEvent != nil {
		a.OnContextEvent(ContextEvent{
			Event:   "context_warning",
			Tokens:  ctx,
			Ceiling: a.ContextCeiling,
			Percent: pct,
			Action:  "warn",
		})
	}
	a.report("context:warn")
}

func (a *Agent) checkContextCeiling(allowFinish bool) error {
	if a.ContextCeiling <= 0 {
		return nil
	}
	ctx := a.ContextTokens()
	if ctx < a.ContextCeiling {
		a.maybeWarnContext()
		return nil
	}
	handoff := BuildContextHandoff(a.History)
	action := "refuse"
	if !a.contextCeilSent {
		a.contextCeilSent = true
		if a.OnContextHandoff != nil {
			if err := a.OnContextHandoff(handoff, ctx, a.ContextCeiling); err == nil {
				action = "handoff"
			}
		}
		if a.OnContextEvent != nil {
			a.OnContextEvent(ContextEvent{
				Event:   "context_ceiling",
				Tokens:  ctx,
				Ceiling: a.ContextCeiling,
				Percent: (ctx * 100) / a.ContextCeiling,
				Action:  action,
				Summary: handoff,
			})
		}
		a.report("context:ceiling")
	}
	if allowFinish {
		return nil
	}
	a.report("failed")
	return &ContextCeilingError{Tokens: ctx, Ceiling: a.ContextCeiling, Handoff: handoff}
}

// modelPreservesHistoryPrefix reports whether m maintains an incremental
// stateful session (such as AgyModel) whose prefix matching breaks if past
// turns in history are rewritten in place by FoldVisualHistory.
func modelPreservesHistoryPrefix(m Model) bool {
	type prefixPreserver interface{ PreservesHistoryPrefix() bool }
	for m != nil {
		if p, ok := m.(prefixPreserver); ok && p.PreservesHistoryPrefix() {
			return true
		}
		switch w := m.(type) {
		case redactingModel:
			m = w.Model
		case *PrivateFallbackModel:
			m = w.Primary
		default:
			return false
		}
	}
	return false
}

// Run drives the loop: ask the model, run any requested tools THROUGH THE WARDEN,
// feed results back, until the model finishes with plain text or the turn budget
// runs out. A denied call comes back as a tool result the model can see and adapt
// to — fail-closed, but not silent.
func (a *Agent) Run(task string) (string, error) {
	return a.RunWithParts(task, nil)
}

// RunWithParts runs the agent loop with optional multimodal ContentParts
// attached to the initial user turn while preserving Message.Text compatibility.
func (a *Agent) RunWithParts(task string, parts []ContentPart) (string, error) {
	a.History = append(append([]Message{}, a.SeedHistory...), Message{Role: "user", Text: task, Parts: parts})
	if a.FreeHand != nil && a.FreeHand.Enabled && a.FreeHand.StartTime.IsZero() {
		nowFn := a.FreeHand.Now
		if nowFn == nil {
			nowFn = time.Now
		}
		a.FreeHand.StartTime = nowFn()
	}
	a.report("running")
	if a.SessionObserver != nil {
		loggedTask := task
		if cites := formatAttachmentHandles(parts); cites != "" {
			if strings.TrimSpace(loggedTask) == "" {
				loggedTask = cites
			} else {
				loggedTask = loggedTask + "\n" + cites
			}
		}
		a.SessionObserver.OnPrompt(loggedTask)
	}
	for turn := 0; turn < a.MaxTurns; turn++ {
		if a.CapTokens {
			if used := a.TokensUsed(); used >= a.MaxTokens {
				a.report("failed")
				return "", fmt.Errorf("used %d tokens of the %d allowed", used, a.MaxTokens)
			}
		}
		if err := a.checkContextCeiling(false); err != nil {
			return "", err
		}
		activeHistory := a.History
		if a.MMFoldAfter > 0 && !modelPreservesHistoryPrefix(a.Model) {
			var mmStats ContextFoldStats
			activeHistory, mmStats = FoldVisualHistory(a.History, a.MMFoldAfter)
			if mmStats.FoldedParts > a.mmFoldParts {
				a.mmFoldParts = mmStats.FoldedParts
			}
			if saved := mmStats.EstimatedTokensBefore - mmStats.EstimatedTokensAfter; saved > a.mmFoldTokensSaved {
				a.mmFoldTokensSaved = saved
			}
		}
		msg, err := a.Model.Next(activeHistory)
		if err != nil {
			a.report("failed")
			return "", err
		}
		if u := msg.Usage; u.Fresh < 0 || u.Out < 0 || u.CacheRead < 0 || u.CacheWrite < 0 || u.Thoughts < 0 {
			a.report("failed")
			return "", errors.New("the model reported a negative token count")
		}
		// Mint a tool_use_id for any call that doesn't already have one (the
		// API backend gives a real one, model_api.go's parseAPIResponse;
		// every other backend leaves ID empty). Minted BEFORE History gets
		// the message and BEFORE Execute runs, so the same id threads
		// through the assistant entry's ToolUses, OnToolCall, OnVerdict, and
		// OnToolResult — one call, one id, everywhere in the session tree.
		for i := range msg.Calls {
			if msg.Calls[i].ID == "" {
				msg.Calls[i].ID = newID()
			}
		}
		a.History = append(a.History, msg)
		if a.SessionObserver != nil {
			toolUses := make([]ToolUse, 0, len(msg.Calls))
			for _, c := range msg.Calls {
				toolUses = append(toolUses, ToolUse{ID: c.ID, Name: c.Name})
			}
			a.SessionObserver.OnAssistant(msg.Model, msg.Text, msg.Usage, toolUses)
		}
		if len(msg.Calls) == 0 {
			// Neither a clean call nor a real answer? Nudge once, then accept — so a
			// botched call is corrected, but a stubborn model never hangs the loop.
			if !a.clarified && needsClarification(msg.Text) {
				a.clarified = true
				a.History = append(a.History, Message{Role: "user", Text: clarifyNudge})
				continue
			}
			_ = a.checkContextCeiling(true)
			a.report("done")
			return msg.Text, nil // finished
		}
		// Emit an 80% warning promptly on the turn that crosses it.
		a.maybeWarnContext()
		if a.NoTools {
			for _, c := range msg.Calls {
				if !a.Exec.Has(c.Name) {
					a.report("failed")
					if len(a.Exec.tools) == 0 {
						return "", fmt.Errorf("the model called the tool %q, and this run offers no tools", c.Name)
					}
					return "", fmt.Errorf("the model called the tool %q, which this run does not offer", c.Name)
				}
			}
		}
		a.clarified = false // a real call arrived; the next unclear reply earns a fresh nudge
		for i, call := range msg.Calls {
			a.report("tool:" + call.Name)
			res := a.Exec.Execute(call)
			if !res.Allowed {
				a.report("blocked")
			}
			outText := resultText(res)
			if a.ToolFold != nil && a.ToolFold.Enabled && call.Name != ExpandRefToolName && res.Allowed {
				folded, _, fStat := FoldToolOutput(call.Name, outText, turn+1, a.ContextTokens(), *a.ToolFold)
				outText = folded
				a.toolFoldStats.Add(fStat)
			}
			if a.FreeHand != nil && a.FreeHand.Enabled && i == len(msg.Calls)-1 {
				if meter := a.FreeHand.FormatTail(turn+1, a.MaxTurns, a.ContextTokens(), a.TokensUsed()); meter != "" {
					if outText == "" {
						outText = meter
					} else {
						outText = outText + "\n\n" + meter
					}
				}
			}
			a.History = append(a.History, Message{Role: "tool", Text: outText, Parts: res.Parts})
		}
		if a.Help != nil && a.Help.Called {
			a.report("done")
			return a.Help.Text, nil
		}
	}
	a.report("failed")
	return "", fmt.Errorf("sprig: gave up after %d turns without finishing", a.MaxTurns)
}

// attemptFences mark an intent to call a tool. If one survived into what would
// otherwise be a final answer, the model tried and botched the call — so nudge.
// ```json is excluded: a genuine answer may legitimately quote a JSON block.
var attemptFences = []string{"```sprig-tool", "```tool", "<tool_call", "<invoke:", "<invoke ", "<antml:invoke", "<function_calls>"}

// needsClarification reports whether a no-call reply is too unclear to accept as
// a final answer: empty, or a botched tool call that parsing could not recover.
func needsClarification(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return true
	}
	for _, f := range attemptFences {
		if strings.Contains(t, f) {
			return true
		}
	}
	return false
}

// resultText renders a tool Result for the model: the output on success, an
// explicit REFUSED line (with the reason) when the warden said no, or the error.
func resultText(r Result) string {
	switch {
	case !r.Allowed:
		return "REFUSED by the warden: " + r.Reason
	case r.Err != nil:
		return "error: " + r.Err.Error() + "\n" + r.Output
	default:
		return r.Output
	}
}
