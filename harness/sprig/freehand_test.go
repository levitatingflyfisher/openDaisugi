package sprig

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFreeHandSystemPromptIsMinimalAndPrefixStable(t *testing.T) {
	words := strings.Fields(FreeHandSystemPrompt)
	if len(words) < 100 || len(words) > 260 {
		t.Fatalf("expected FreeHandSystemPrompt around ~200 words, got %d words", len(words))
	}
	if HasVolatilePrefix(FreeHandSystemPrompt) {
		t.Fatalf("FreeHandSystemPrompt must not contain volatile prefix tokens")
	}
}

func TestFreeHandProfilePrefixStabilityAndWardenEnforcement(t *testing.T) {
	var seenOpts []ModelOptions
	var seenHistories [][]Message

	step := 0
	cli := &CLI{
		Version: "test",
		NewModel: func(opts ModelOptions) (Model, error) {
			seenOpts = append(seenOpts, opts)
			return modelFunc(func(history []Message) (Message, error) {
				cp := append([]Message(nil), history...)
				seenHistories = append(seenHistories, cp)
				step++
				switch step {
				case 1:
					// Attempt a command that the external Warden will deny.
					return Message{
						Role:  "assistant",
						Calls: []ToolCall{{Name: "bash", Input: map[string]any{"cmd": "rm -rf /"}}},
						Usage: Usage{Fresh: 1200, CacheRead: 110000, Out: 45},
					}, nil
				case 2:
					// Adapt with an allowed command after seeing REFUSED + freehand meter.
					return Message{
						Role:  "assistant",
						Calls: []ToolCall{{Name: "bash", Input: map[string]any{"cmd": "echo ok"}}},
						Usage: Usage{Fresh: 400, CacheRead: 111200, Out: 30},
					}, nil
				default:
					return Message{
						Role:  "assistant",
						Text:  "Verified safely after respecting warden denial.",
						Usage: Usage{Fresh: 200, CacheRead: 112000, Out: 20},
					}, nil
				}
			}), nil
		},
	}

	// Build a fail-closed stub warden script that denies "rm -rf" and allows "echo ok".
	wardenScript := stub(t, `
input=$(cat)
case "$input" in
  *"rm -rf"*) echo "destructive delete blocked by warden" 1>&2; exit 2 ;;
  *) exit 0 ;;
esac
`)

	var stdout, stderr bytes.Buffer
	code := cli.Run([]string{
		"--profile", "freehand",
		"--session-dir", "none",
		"--warden-cmd", wardenScript,
		"--context-ceiling", "150000",
		"check repo health",
	}, strings.NewReader(""), &stdout, &stderr)

	// Warden denied turn 1, so sprig exits with code 3 while still returning the adapted answer.
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (warden denial recorded); stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Verified safely") {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}

	if len(seenOpts) != 1 {
		t.Fatalf("expected 1 NewModel call, got %d", len(seenOpts))
	}
	opts := seenOpts[0]
	if !opts.SystemSet || opts.System != FreeHandSystemPrompt {
		t.Fatalf("expected FreeHandSystemPrompt on ModelOptions")
	}
	if len(opts.Tools) != 1 || opts.Tools[0] != "bash" {
		t.Fatalf("expected bash-only tool wall for freehand profile, got %v", opts.Tools)
	}

	// Verify KV-cache prefix stability: turn 1, turn 2, and turn 3 share exact prefix messages.
	if len(seenHistories) != 3 {
		t.Fatalf("expected 3 model turns, got %d", len(seenHistories))
	}
	if seenHistories[0][0].Text != "check repo health" || seenHistories[1][0].Text != "check repo health" || seenHistories[2][0].Text != "check repo health" {
		t.Fatalf("initial user prompt prefix mutated across turns")
	}

	// Verify Warden refusal + tail-injected resource meter + self-compact hint (>70% ctx).
	turn2ToolMsg := seenHistories[1][len(seenHistories[1])-1]
	if turn2ToolMsg.Role != "tool" {
		t.Fatalf("expected tool message at tail of turn 2, got %q", turn2ToolMsg.Role)
	}
	if !strings.Contains(turn2ToolMsg.Text, "REFUSED by the warden:") {
		t.Fatalf("expected warden refusal in tool output, got %q", turn2ToolMsg.Text)
	}
	if !strings.Contains(turn2ToolMsg.Text, "[freehand-meter]") || !strings.Contains(turn2ToolMsg.Text, "ctx=74%") {
		t.Fatalf("expected tail-injected freehand resource meter with ctx=74%%, got %q", turn2ToolMsg.Text)
	}
	if !strings.Contains(turn2ToolMsg.Text, "self-compact") {
		t.Fatalf("expected self-compact hint above 70%% context, got %q", turn2ToolMsg.Text)
	}

	// Verify turn 2's prefix (messages 0..2) is byte-identical in turn 3.
	for i := 0; i < len(seenHistories[1]); i++ {
		if seenHistories[2][i].Text != seenHistories[1][i].Text || seenHistories[2][i].Role != seenHistories[1][i].Role {
			t.Fatalf("KV prefix mutated at message %d between turn 2 and turn 3", i)
		}
	}
}

func TestFreeHandMeterFormatting(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	m := &FreeHandMeter{
		Enabled:       true,
		ContextWindow: 100000,
		StartTime:     t0,
		Now:           func() time.Time { return t0.Add(12500 * time.Millisecond) },
	}
	low := m.FormatTail(1, 20, 25000, 26000)
	if !strings.Contains(low, "turn=1/20 ctx=25% tokens=26000 wall=12.5s") {
		t.Fatalf("unexpected low meter: %q", low)
	}
	if strings.Contains(low, "self-compact") {
		t.Fatalf("did not expect self-compact hint at 25%% ctx: %q", low)
	}

	high := m.FormatTail(5, 20, 75000, 90000)
	if !strings.Contains(high, "ctx=75%") || !strings.Contains(high, "self-compact") {
		t.Fatalf("expected self-compact hint at 75%% ctx: %q", high)
	}
}

type modelFunc func([]Message) (Message, error)

func (f modelFunc) Next(history []Message) (Message, error) { return f(history) }
