package job

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/dagcompile"
)

type nearRepeatBuilder func(ctx context.Context, system, user string) (string, error)

func (f nearRepeatBuilder) Complete(ctx context.Context, system, user string) (string, error) {
	return f(ctx, system, user)
}

func testJobSandbox(t *testing.T) *callimprove.Sandbox {
	t.Helper()
	sb := callimprove.DefaultSandbox()
	// Only a host that cannot make a user namespace falls back: a sandbox
	// of ours that fails must fail the test, not quietly unsandbox it.
	if !callimprove.HostCanSandbox() {
		sb.RequireBwrap = false
	}
	return sb
}

// Proves that upgrading job improve to delegate near-repeat LLM steps
// into dagcompile promotes steps with varying inputs across runs (where
// exact-hash replay could never generalize) into verified CPU-ARC $0
// scripts and executes day 6 with zero model calls.
func TestJobImproveDelegatesNearRepeatsToDAGCompile(t *testing.T) {
	tmp := t.TempDir()
	jobDir := readyJob(t, tmp, true)

	// Overwrite scripts/gather.sh so every run produces a DIFFERENT near-repeat
	// input (date-dependent ticket ID & varying numbers), not identical bytes!
	// script() prepends #!/bin/sh, so keep this strictly POSIX sh (dash-safe).
	gatherSrc := `set -eu
mkdir -p "data/$1"
day="${1##*-}"
day="${day#0}"
n=$((day))
printf "Ticket %08x has %d items\n" "$((0xa1b20000 + n))" "$n" > "data/$1/numbers.txt"
`
	script(t, jobDir, "scripts/gather.sh", gatherSrc)

	// LLM responds deterministically to the varying near-repeat inputs,
	// extracting the ticket's item count into {"total": <items>}.
	llmCalls := 0
	opts := options(tmp, &fakeModel{answer: func(prompt string) string {
		llmCalls++
		var tid string
		var n int
		for _, line := range strings.Split(prompt, "\n") {
			if strings.HasPrefix(line, "Ticket ") {
				_, _ = fmt.Sscanf(line, "Ticket %s has %d items", &tid, &n)
			}
		}
		return fmt.Sprintf(`{"total": %d}`, n)
	}})
	opts.SelfImprove = true
	opts.DAGCompile = &dagcompile.CompileOptions{
		Sandbox:     testJobSandbox(t),
		MinVariants: 3,
		// The step's own model labels the held-out variants: it reads the
		// ticket's item count, as the fake model above does.
		Oracle: func(string) (callimprove.Replayer, error) {
			return itemsOracle{}, nil
		},
		Builder: nearRepeatBuilder(func(_ context.Context, _, _ string) (string, error) {
			return `{
  "form": "parameterized-script",
  "params": [
    {"name": "id", "type": "string", "pattern": "Ticket ([0-9a-f]{8})", "required": true},
    {"name": "items", "type": "integer", "pattern": "has (\\d+) items", "min": 0, "required": true}
  ],
  "script": "def solve(params):\n    return {\"total\": int(params[\"items\"])}\n"
}`, nil
		}),
	}

	// Run 5 days with 5 distinct near-repeat inputs; day 5 triggers dagcompile CPU-ARC promotion!
	fifth := runDays(t, jobDir, opts, days(0, 5))
	if fifth.Improve == nil || !reflect.DeepEqual(fifth.Improve.Promoted, []string{"judge"}) {
		t.Fatalf("expected judge promoted via dagcompile, got %+v", fifth.Improve)
	}
	if !strings.Contains(strings.Join(fifth.Improve.Lines, "\n"), "promoted via dagcompile (cpu_arc)") {
		t.Fatalf("unexpected improve lines: %q", fifth.Improve.Lines)
	}
	step := stepOf(t, jobDir, "judge")
	if step.Kind != "script" || step.PromotedFrom == nil || step.PromotedFrom.Value("compile_tier") != "cpu_arc" {
		t.Fatalf("step not marked promoted at cpu_arc tier: %+v", step)
	}

	// Verify job.ToDAG reflects the promoted cpu_arc tier!
	dag, err := ToDAG(jobDir)
	if err != nil {
		t.Fatalf("ToDAG failed: %v", err)
	}
	if dag.Node("judge") == nil || dag.Node("judge").Tier != dagcompile.TierCPUARC {
		t.Fatalf("ToDAG did not reflect cpu_arc tier: %+v", dag.Node("judge"))
	}

	// Day 6 runs with a brand-new unseen ticket ID and count -> ZERO LLM calls!
	callsBefore := llmCalls
	sixth := runDays(t, jobDir, opts, days(5, 6))
	if sixth.Status != "succeeded" {
		t.Fatalf("day 6 failed: %+v", sixth)
	}
	if llmCalls != callsBefore {
		t.Fatalf("expected 0 LLM calls on day 6 after CPU-ARC promotion, got %d new calls", llmCalls-callsBefore)
	}
	rawOut, err := os.ReadFile(filepath.Join(jobDir, "data/2026-11-21/sum.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawOut), "21") {
		t.Fatalf("expected total 21 for day 21, got %s", string(rawOut))
	}
}

// itemsOracle answers the judge step as its model does: {"total": items}.
type itemsOracle struct{}

func (itemsOracle) Replay(_ context.Context, _ string, body []byte) (allotment.Answer, int, error) {
	_, usr := allotment.PromptParts(body)
	var tid string
	var n int
	for _, line := range strings.Split(usr, "\n") {
		if strings.HasPrefix(line, "Ticket ") {
			_, _ = fmt.Sscanf(line, "Ticket %s has %d items", &tid, &n)
		}
	}
	return allotment.Answer{Output: fmt.Sprintf(`{"total": %d}`, n)}, 200, nil
}
