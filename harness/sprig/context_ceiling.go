package sprig

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// DefaultContextCeiling is the fallback single-turn context window ceiling in
// tokens when neither wire nor model implies a larger native window.
const DefaultContextCeiling = 150_000

// DefaultGeminiContextCeiling is the default single-turn context ceiling for
// --wire gemini (gemini-4-neon has a native 1,048,576-token context window).
const DefaultGeminiContextCeiling = 1_000_000

// DefaultGeminiSoftCompactTokens is the recommended advisory Pando zoom
// rotation threshold for gemini-4-neon runs (stateless-zoom-compaction-2026-12.md).
const DefaultGeminiSoftCompactTokens = 160_000

// DefaultAnthropicContextCeiling is the default single-turn context ceiling
// for 200k-class Anthropic models (--wire anthropic).
const DefaultAnthropicContextCeiling = 180_000

// DefaultAnthropic1MContextCeiling is the default single-turn context ceiling
// for 1M-class Anthropic models (opus-4-6, opus-4-7, sonnet-5+, haiku-5+).
const DefaultAnthropic1MContextCeiling = 950_000

// DefaultOpenAIContextCeiling is the default single-turn context ceiling for
// frontier OpenAI / Codex models (--wire openai).
const DefaultOpenAIContextCeiling = 240_000

// ContextPolicy defines the wire- and model-aware stateless zoom-compaction
// defaults for a single Sprig run (see docs/research/stateless-zoom-compaction-2026-12.md).
type ContextPolicy struct {
	HardContextCeiling     int    // --max-context-tokens fail-closed ceiling (1M on gemini-4-neon)
	StatelessWorkingTarget int    // healthy steady-state budget for telemetry / FreeHandMeter
	PandoZoomFoldTrigger   int    // recommended --soft-compact-tokens advisory rotation threshold
	PandoViewMinBytes      int    // Pando sawtooth lower bound (bytes)
	PandoViewMaxBytes      int    // Pando sawtooth upper bound (bytes)
	ToolSpillMinLines      int    // ingestion-time ToolFold MinLines (normal turns)
	ToolSpillLateMinLines  int    // ingestion-time ToolFold MinLines (late turns / high ctx)
	ToolSpillMaxBytes      int    // byte cap fallback for single-line minified blobs
	MMFoldAfter            int    // MM-ContextFold turn age (0 disables mid-run visual rewrite)
	KVPrefixLock           string // "strict" | "advisory" | "subprocess-neutral"
}

func isClaude1MModel(m string) bool {
	if strings.Contains(m, "1m") {
		return true
	}
	for _, marker := range []string{"opus-4-6", "opus-4.6", "opus-4-7", "opus-4.7", "sonnet-5", "haiku-5"} {
		if strings.Contains(m, marker) {
			return true
		}
	}
	return false
}

// ContextPolicyFor resolves the default stateless zoom-compaction policy for
// (wire, model). Explicit CLI flags (--max-context-tokens, --soft-compact-tokens,
// --mm-fold-after) and env vars (SPRIG_CONTEXT_CEILING) always override fields here.
func ContextPolicyFor(wire, model string) ContextPolicy {
	w := strings.ToLower(strings.TrimSpace(wire))
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case w == "gemini" || strings.Contains(m, "gemini"):
		if strings.Contains(m, "flash") {
			return ContextPolicy{
				HardContextCeiling:     DefaultGeminiContextCeiling,
				StatelessWorkingTarget: 32_000,
				PandoZoomFoldTrigger:   120_000,
				PandoViewMinBytes:      48 << 10,
				PandoViewMaxBytes:      96 << 10,
				ToolSpillMinLines:      24,
				ToolSpillLateMinLines:  14,
				ToolSpillMaxBytes:      6 << 10,
				MMFoldAfter:            6,
				KVPrefixLock:           "strict",
			}
		}
		return ContextPolicy{
			HardContextCeiling:     DefaultGeminiContextCeiling,
			StatelessWorkingTarget: 48_000,
			PandoZoomFoldTrigger:   DefaultGeminiSoftCompactTokens,
			PandoViewMinBytes:      64 << 10,
			PandoViewMaxBytes:      128 << 10,
			ToolSpillMinLines:      36,
			ToolSpillLateMinLines:  18,
			ToolSpillMaxBytes:      8 << 10,
			MMFoldAfter:            12,
			KVPrefixLock:           "strict",
		}
	case w == "anthropic" || (w != "claude-code" && strings.Contains(m, "claude")):
		if isClaude1MModel(m) {
			return ContextPolicy{
				HardContextCeiling:     DefaultAnthropic1MContextCeiling,
				StatelessWorkingTarget: 48_000,
				PandoZoomFoldTrigger:   180_000,
				PandoViewMinBytes:      64 << 10,
				PandoViewMaxBytes:      128 << 10,
				ToolSpillMinLines:      32,
				ToolSpillLateMinLines:  16,
				ToolSpillMaxBytes:      8 << 10,
				MMFoldAfter:            8,
				KVPrefixLock:           "strict",
			}
		}
		return ContextPolicy{
			HardContextCeiling:     DefaultAnthropicContextCeiling,
			StatelessWorkingTarget: 36_000,
			PandoZoomFoldTrigger:   110_000,
			PandoViewMinBytes:      48 << 10,
			PandoViewMaxBytes:      96 << 10,
			ToolSpillMinLines:      20,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      5 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "strict",
		}
	case w == "openai":
		return ContextPolicy{
			HardContextCeiling:     DefaultOpenAIContextCeiling,
			StatelessWorkingTarget: 36_000,
			PandoZoomFoldTrigger:   120_000,
			PandoViewMinBytes:      48 << 10,
			PandoViewMaxBytes:      96 << 10,
			ToolSpillMinLines:      20,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      6 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "strict",
		}
	case w == "agy":
		return ContextPolicy{
			HardContextCeiling:     DefaultGeminiContextCeiling,
			StatelessWorkingTarget: 48_000,
			PandoZoomFoldTrigger:   140_000,
			PandoViewMinBytes:      64 << 10,
			PandoViewMaxBytes:      128 << 10,
			ToolSpillMinLines:      30,
			ToolSpillLateMinLines:  16,
			ToolSpillMaxBytes:      8 << 10,
			MMFoldAfter:            8,
			KVPrefixLock:           "subprocess-neutral",
		}
	case w == "claude-code":
		return ContextPolicy{
			HardContextCeiling:     DefaultAnthropicContextCeiling,
			StatelessWorkingTarget: 32_000,
			PandoZoomFoldTrigger:   100_000,
			PandoViewMinBytes:      48 << 10,
			PandoViewMaxBytes:      96 << 10,
			ToolSpillMinLines:      18,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      4 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "subprocess-neutral",
		}
	case w == "opencode":
		return ContextPolicy{
			HardContextCeiling:     DefaultContextCeiling,
			StatelessWorkingTarget: 28_000,
			PandoZoomFoldTrigger:   90_000,
			PandoViewMinBytes:      32 << 10,
			PandoViewMaxBytes:      64 << 10,
			ToolSpillMinLines:      18,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      4 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "subprocess-neutral",
		}
	default:
		return ContextPolicy{
			HardContextCeiling:     DefaultContextCeiling,
			StatelessWorkingTarget: 28_000,
			PandoZoomFoldTrigger:   90_000,
			PandoViewMinBytes:      32 << 10,
			PandoViewMaxBytes:      64 << 10,
			ToolSpillMinLines:      18,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      4 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "advisory",
		}
	}
}

// DefaultContextCeilingFor returns the wire/model-aware default hard context
// ceiling in tokens when neither --max-context-tokens/--context-ceiling nor
// SPRIG_CONTEXT_CEILING was explicitly configured.
func DefaultContextCeilingFor(wire, model string) int {
	return ContextPolicyFor(wire, model).HardContextCeiling
}

// DefaultSoftCompactFor returns the recommended advisory --soft-compact-tokens
// Pando zoom rotation threshold for (wire, model) (e.g. 160,000 for gemini-4-neon).
func DefaultSoftCompactFor(wire, model string) int {
	return ContextPolicyFor(wire, model).PandoZoomFoldTrigger
}

// contextCeilingForEnv resolves the effective default ceiling for (wire, model),
// honoring SPRIG_CONTEXT_CEILING when explicitly set in the environment.
func contextCeilingForEnv(wire, model string) int {
	raw, ok := os.LookupEnv(ContextCeilingEnv)
	if ok && strings.TrimSpace(raw) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 {
			return n
		}
	}
	return DefaultContextCeilingFor(wire, model)
}

// ContextWarnPercent is the percentage of ContextCeiling at which a structured
// warning is emitted.
const ContextWarnPercent = 80

// ContextCeilingEnv overrides DefaultContextCeiling when --context-ceiling is
// not explicitly passed. Setting it to 0 disables the ceiling.
const ContextCeilingEnv = "SPRIG_CONTEXT_CEILING"

// ContextEvent is emitted when a run crosses the warning threshold (80%),
// reaches the optional soft-compact advisory threshold, or hits the hard
// context ceiling (100%).
type ContextEvent struct {
	Event       string `json:"event"` // "context_warning", "soft_compact_advisory", or "context_ceiling"
	Tokens      int    `json:"tokens"`
	Ceiling     int    `json:"ceiling"`
	SoftCompact int    `json:"soft_compact_tokens,omitempty"`
	Percent     int    `json:"percent"`
	Action      string `json:"action"` // "warn", "advisory", "handoff", or "refuse"
	Summary     string `json:"summary,omitempty"`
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
