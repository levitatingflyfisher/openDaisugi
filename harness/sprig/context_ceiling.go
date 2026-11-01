package sprig

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// DefaultContextCeiling is the default single-turn context window ceiling in
// tokens. Sessions warn at 80% (120,000) and trigger handoff/rotation at 100%
// (150,000) before cache reads and input costs balloon.
const DefaultContextCeiling = 150_000

// ContextWarnPercent is the percentage of ContextCeiling at which a structured
// warning is emitted.
const ContextWarnPercent = 80

// ContextCeilingEnv overrides DefaultContextCeiling when --context-ceiling is
// not explicitly passed. Setting it to 0 disables the ceiling.
const ContextCeilingEnv = "SPRIG_CONTEXT_CEILING"

// ContextEvent is emitted when a run crosses the warning threshold (80%) or
// reaches the hard context ceiling (100%).
type ContextEvent struct {
	Event   string `json:"event"` // "context_warning" or "context_ceiling"
	Tokens  int    `json:"tokens"`
	Ceiling int    `json:"ceiling"`
	Percent int    `json:"percent"`
	Action  string `json:"action"` // "warn", "handoff", or "refuse"
	Summary string `json:"summary,omitempty"`
}

// ContextCeilingError is returned when the loop refuses to issue another model
// call because the session reached its configured context ceiling.
type ContextCeilingError struct {
	Tokens  int
	Ceiling int
	Handoff string
}

func (e *ContextCeilingError) Error() string {
	return fmt.Sprintf(
		"context ceiling reached (%d/%d tokens); rotate to a fresh session with handoff",
		e.Tokens, e.Ceiling,
	)
}

// TurnContextTokens returns the prompt context size of one assistant turn:
// fresh input plus cache reads plus cache writes.
func TurnContextTokens(u Usage) int {
	return satAdd(satAdd(u.Fresh, u.CacheRead), u.CacheWrite)
}

// ContextTokens returns the context window size reported by the most recent
// assistant turn in the history (including resumed SeedHistory), or 0 when no
// turn has reported input/cache tokens yet.
func (a *Agent) ContextTokens() int {
	for i := len(a.History) - 1; i >= 0; i-- {
		m := a.History[i]
		if m.Role != "assistant" {
			continue
		}
		if ctx := TurnContextTokens(m.Usage); ctx > 0 {
			return ctx
		}
	}
	return 0
}

// contextWarnThreshold returns the 80% warning threshold for ceiling (at least 1).
func contextWarnThreshold(ceiling int) int {
	if ceiling <= 0 {
		return 0
	}
	w := (ceiling * ContextWarnPercent) / 100
	if w < 1 {
		return 1
	}
	return w
}

// BuildContextHandoff produces a compact, deterministic handoff summary from
// history so a rotated session or Pando store keeps essential progress without
// replaying an oversized context window.
func BuildContextHandoff(history []Message) string {
	const maxHandoffBytes = 1500
	var task, lastAnswer string
	var tools []string
	seenTool := map[string]bool{}
	for _, m := range history {
		switch m.Role {
		case "user":
			if task == "" && strings.TrimSpace(m.Text) != "" {
				task = oneLineClip(m.Text, 300)
			}
		case "assistant":
			if strings.TrimSpace(m.Text) != "" {
				lastAnswer = oneLineClip(m.Text, 600)
			}
			for _, c := range m.Calls {
				if c.Name != "" && !seenTool[c.Name] {
					seenTool[c.Name] = true
					tools = append(tools, c.Name)
				}
			}
		}
	}
	var parts []string
	if task != "" {
		parts = append(parts, "task: "+task)
	}
	if len(tools) > 0 {
		parts = append(parts, "tools: "+strings.Join(tools, ", "))
	}
	if lastAnswer != "" {
		parts = append(parts, "last: "+lastAnswer)
	}
	out := strings.Join(parts, " | ")
	if out == "" {
		out = "context ceiling handoff"
	}
	if len(out) > maxHandoffBytes {
		out = truncateRunes(out, maxHandoffBytes)
	}
	return out
}

func oneLineClip(s string, maxRunes int) string {
	flat := strings.Join(strings.Fields(s), " ")
	return truncateRunes(flat, maxRunes)
}

// contextCeilingFromEnv reads $SPRIG_CONTEXT_CEILING or returns
// DefaultContextCeiling when unset or invalid. 0 disables the ceiling.
func contextCeilingFromEnv() int {
	raw, ok := os.LookupEnv(ContextCeilingEnv)
	if !ok || strings.TrimSpace(raw) == "" {
		return DefaultContextCeiling
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return DefaultContextCeiling
	}
	return n
}
