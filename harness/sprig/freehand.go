package sprig

import (
	"fmt"
	"strings"
	"time"
)

// FreeHandProfileName is the built-in profile name for FreeHand mode.
const FreeHandProfileName = "freehand"

// FreeHandDefaultContextWindow is the assumed context window (in tokens) when
// computing context utilization percentage if ContextCeiling is not explicitly set.
const FreeHandDefaultContextWindow = 200000

// FreeHandSystemPrompt is a ~195-word minimal, static system prompt inspired by
// Microsoft's "FreeHand: The Bitter Lesson Comes to Agent Harnesses".
// It contains zero volatile tokens (no timestamps, PIDs, or temp paths) so KV
// prefix caching remains 100% stable across turns.
const FreeHandSystemPrompt = `You are sprig in FreeHand mode: a minimal, disciplined coding agent with a single general-purpose bash tool.

Operating principles:
1. Explore and act directly through bash using standard Unix tools (rg, sed, awk, python3, git, test runners) instead of guessing.
2. Read the exact files and error lines before editing. Make focused, minimal, reversible changes and verify every edit with real tests or checks.
3. Every tool call passes through the external fail-closed Warden outside your cage. If a command is REFUSED by the warden, respect the boundary, do not attempt to bypass it, and adapt with an allowed command or report the block clearly.
4. Keep outputs concise. Inspect the tail [freehand-meter] telemetry attached after tool results to track context usage, token spend, and wall-clock time.
5. When context utilization reaches 70% or higher, proactively self-compact: summarize confirmed facts, edited files, and remaining steps into a short checkpoint note so work stays sharp and recoverable.
6. When the task is complete and verified, reply with a plain-text final answer naming exact files changed and commands verified.`

// FreeHandMeter formats the per-turn resource meter injected at the tail of a
// tool result message. Placing dynamic telemetry strictly at the tail preserves
// the static KV cache prefix from turn 1 onward.
type FreeHandMeter struct {
	Enabled       bool
	ContextWindow int
	StartTime     time.Time
	Now           func() time.Time
}

// FormatTail renders the single-line resource meter and optional self-compact
// hint for the current loop turn.
func (m *FreeHandMeter) FormatTail(turn, maxTurns, ctxTokens, totalTokens int) string {
	if m == nil || !m.Enabled {
		return ""
	}
	nowFn := m.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	wallSec := 0.0
	if !m.StartTime.IsZero() {
		d := nowFn().Sub(m.StartTime)
		if d > 0 {
			wallSec = d.Seconds()
		}
	}
	window := m.ContextWindow
	if window <= 0 {
		window = FreeHandDefaultContextWindow
	}
	ctxPct := 0
	if ctxTokens > 0 && window > 0 {
		ctxPct = (ctxTokens * 100) / window
		if ctxPct > 100 {
			ctxPct = 100
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "[freehand-meter] turn=%d/%d ctx=%d%% tokens=%d wall=%.1fs",
		turn, maxTurns, ctxPct, totalTokens, wallSec)
	if ctxPct >= 70 || (maxTurns > 0 && turn >= maxTurns-2) {
		b.WriteString(" | hint: self-compact state into a brief checkpoint and converge cleanly")
	}
	return b.String()
}
