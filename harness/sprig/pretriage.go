package sprig

import (
	"fmt"
	"regexp"
	"strings"
)

// PreTriageTier represents the routing tier chosen by the CPU-ARC-inspired
// local pre-triage classifier.
type PreTriageTier string

const (
	// TierLocalFast targets fast Western open-weight edge models (Gemma 4 E2B)
	// for single-concern grep, lint, format, status, or single-test lookups.
	TierLocalFast PreTriageTier = "local_gemma4_e2b"
	// TierLocalBalanced targets balanced Western open-weight models (Gemma 4 E4B)
	// for moderate audits, single-feature edits, and multimodal image checks.
	TierLocalBalanced PreTriageTier = "local_gemma4_e4b"
	// TierFrontier escalates complex multi-file refactors, concurrency/race
	// debugging, architectural design, and multi-step regressions to a frontier model.
	TierFrontier PreTriageTier = "frontier"
)

// Default Western open-weight models for OriginGuard-compliant local pre-triage.
const (
	DefaultLocalFastModel     = "gemma-4-e2b-it"
	DefaultLocalBalancedModel = "gemma-4-e4b-it"
	DefaultLocalFallbackModel = "llama-4-scout"
	DefaultFrontierModel      = "claude-sonnet-4-5"
)

// PreTriageOptions configures model targets and OriginGuard validation.
type PreTriageOptions struct {
	FastModel       string
	BalancedModel   string
	FrontierModel   string
	AllowRestricted bool
	Getenv          func(string) string
}

// PreTriageDecision describes the deterministic local pre-triage classification.
type PreTriageDecision struct {
	Tier                PreTriageTier `json:"tier"`
	Model               string        `json:"model"`
	Escalate            bool          `json:"escalate"`
	Reason              string        `json:"reason"`
	OriginVerified      bool          `json:"origin_verified"`
	EstimatedCostFactor float64       `json:"estimated_cost_factor"`
}

// General structural complexity cues (zero repo-specific symbol hardcoding).
var (
	preTriageFrontierRe = regexp.MustCompile(
		`(?i)(` +
			`\b(?:architect|redesign|refactor|data\s+race|multi-step|multi-file|regression)\b` +
			`|\bdesign\b.*\b(?:architecture|adaptive|fix|pipeline)\b` +
			`|\b(?:across\s+\d+\s+\w+|both\s+failing|mismatched\s+\w+\s+signature)\b` +
			`|\b(?:extend|wire)\b.*\bacross\b` +
			`|\b(?:diagnose|pinpoint)\b.*\bfix\b` +
			`)`,
	)
	preTriageModerateRe = regexp.MustCompile(
		`(?i)(` +
			`\b(?:verify\s+that|audit|fuzz|cross-check|git\s+log\s+-p|cli\s+flag|add\s+--[a-z0-9-]+|confirm\s+\w+\s+replays)\b` +
			`)`,
	)
)

// ClassifyPreTriage evaluates task complexity deterministically on CPU and
// routes simple/moderate tasks to Western open-weight local models (Gemma 4 E2B
// or Gemma 4 E4B) while escalating complex tasks to frontier models. Every
// selected model is verified fail-closed through OriginGuard.
func ClassifyPreTriage(task string, hasMedia bool, opts PreTriageOptions) (PreTriageDecision, error) {
	fastModel := strings.TrimSpace(opts.FastModel)
	if fastModel == "" {
		fastModel = DefaultLocalFastModel
	}
	balancedModel := strings.TrimSpace(opts.BalancedModel)
	if balancedModel == "" {
		balancedModel = DefaultLocalBalancedModel
	}
	frontierModel := strings.TrimSpace(opts.FrontierModel)
	if frontierModel == "" {
		frontierModel = DefaultFrontierModel
	}

	var decision PreTriageDecision
	trimmed := strings.TrimSpace(task)
	switch {
	case preTriageFrontierRe.MatchString(trimmed):
		decision = PreTriageDecision{
			Tier:                TierFrontier,
			Model:               frontierModel,
			Escalate:            true,
			Reason:              "complex multi-file, concurrency, architectural, or diagnostic-fix intent",
			EstimatedCostFactor: 1.0,
		}
	case hasMedia || preTriageModerateRe.MatchString(trimmed):
		reason := "moderate verification, audit, or single-feature task"
		if hasMedia {
			reason = "multimodal visual inspection routed to local Gemma 4 E4B"
		}
		decision = PreTriageDecision{
			Tier:                TierLocalBalanced,
			Model:               balancedModel,
			Escalate:            false,
			Reason:              reason,
			EstimatedCostFactor: 0.015,
		}
	default:
		decision = PreTriageDecision{
			Tier:                TierLocalFast,
			Model:               fastModel,
			Escalate:            false,
			Reason:              "single-concern navigation, lint, format, or lookup routed to local Gemma 4 E2B",
			EstimatedCostFactor: 0.008,
		}
	}

	guard := OriginGuard{
		AllowRestricted: opts.AllowRestricted,
		Getenv:          opts.Getenv,
	}
	if err := guard.Check(decision.Model); err != nil {
		return PreTriageDecision{}, err
	}
	decision.OriginVerified = true
	return decision, nil
}

// ReadBatchAdvice summarizes sequential single-call read-only tool turns that
// could be coalesced into parallel batches to cut round-trip prefill overhead.
type ReadBatchAdvice struct {
	CanBatch        bool     `json:"can_batch"`
	BatchableTurns  int      `json:"batchable_turns"`
	RoundTripsSaved int      `json:"round_trips_saved"`
	Targets         []string `json:"targets,omitempty"`
	Hint            string   `json:"hint,omitempty"`
}

// readOnlyBashCommands are standard read-only inspection binaries safe to batch
// in parallel when invoked without shell mutation or chaining metacharacters.
var readOnlyBashCommands = map[string]bool{
	"rg":        true,
	"grep":      true,
	"find":      true,
	"ls":        true,
	"cat":       true,
	"head":      true,
	"tail":      true,
	"wc":        true,
	"file":      true,
	"sha256sum": true,
	"gofmt":     true,
}

var shellUnsafeChars = []string{";", "&&", "||", "|", ">", "<", "$(", "`", "\n"}

// IsReadOnlyToolCall reports whether call is a pure read/inspection call safe
// to execute concurrently in a parallel batch.
func IsReadOnlyToolCall(call ToolCall) bool {
	switch call.Name {
	case "read", ReadSkillToolName, ExpandRefToolName:
		return true
	case "bash":
		cmd := strings.TrimSpace(str(call.Input["cmd"]))
		if cmd == "" {
			return false
		}
		for _, bad := range shellUnsafeChars {
			if strings.Contains(cmd, bad) {
				return false
			}
		}
		fields := strings.Fields(cmd)
		if len(fields) == 0 {
			return false
		}
		bin := fields[0]
		if readOnlyBashCommands[bin] {
			// gofmt -w writes files; only -l / -d / plain check is read-only.
			if bin == "gofmt" {
				for _, f := range fields[1:] {
					if f == "-w" {
						return false
					}
				}
			}
			return true
		}
		if bin == "git" && len(fields) >= 2 {
			switch fields[1] {
			case "status", "diff", "log", "show", "rev-parse", "ls-files":
				return true
			}
		}
		return false
	default:
		return false
	}
}

func readCallTarget(call ToolCall) string {
	switch call.Name {
	case "read":
		return str(call.Input["path"])
	case ReadSkillToolName:
		return "skill:" + str(call.Input["name"])
	case ExpandRefToolName:
		return str(call.Input["ref"])
	case "bash":
		return oneLineCmd(str(call.Input["cmd"]))
	default:
		return call.Name
	}
}

// AnalyzeSequentialReadBatches scans an agent history for consecutive single-call
// read-only assistant turns that could be issued together in parallel batches.
func AnalyzeSequentialReadBatches(history []Message) ReadBatchAdvice {
	var advice ReadBatchAdvice
	runLen := 0
	var runTargets []string

	flush := func() {
		if runLen >= 2 {
			advice.CanBatch = true
			advice.BatchableTurns += runLen
			advice.RoundTripsSaved += runLen - 1
			advice.Targets = append(advice.Targets, runTargets...)
		}
		runLen = 0
		runTargets = nil
	}

	for _, m := range history {
		if m.Role != "assistant" {
			continue
		}
		if len(m.Calls) == 1 && IsReadOnlyToolCall(m.Calls[0]) {
			runLen++
			if tgt := readCallTarget(m.Calls[0]); tgt != "" {
				runTargets = append(runTargets, tgt)
			}
		} else {
			flush()
		}
	}
	flush()

	if advice.CanBatch {
		advice.Hint = fmt.Sprintf(
			"batch independent read/grep calls in parallel (%d sequential read turns could save %d round trips)",
			advice.BatchableTurns, advice.RoundTripsSaved,
		)
	}
	return advice
}
