package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
)

// The status line of every pane: cache share of the
// last call, the session's cost so far, and context use. Claude Code runs
// the command on each update with its session JSON on stdin
// (code.claude.com/docs/en/statusline). The cost is Claude Code's own
// estimate at list price, a measure and not a bill. It reads numbers only.

type statusLineIn struct {
	Cost *struct {
		TotalCostUSD *float64 `json:"total_cost_usd"`
	} `json:"cost"`
	Context *struct {
		UsedPercentage *float64 `json:"used_percentage"`
		CurrentUsage   *struct {
			Input       float64 `json:"input_tokens"`
			CacheCreate float64 `json:"cache_creation_input_tokens"`
			CacheRead   float64 `json:"cache_read_input_tokens"`
		} `json:"current_usage"`
	} `json:"context_window"`
}

// statusLineText is the line for one session JSON. A field that is null
// or missing shows as a dash; the line never fails.
func statusLineText(raw []byte) string {
	var in statusLineIn
	_ = json.Unmarshal(raw, &in)
	cache, cost, ctx := "–", "$–", "ctx –"
	if in.Context != nil && in.Context.CurrentUsage != nil {
		u := in.Context.CurrentUsage
		if all := u.Input + u.CacheCreate + u.CacheRead; all > 0 {
			cache = fmt.Sprintf("%.1f%%", 100*u.CacheRead/all)
		}
	}
	if in.Cost != nil && in.Cost.TotalCostUSD != nil {
		cost = fmt.Sprintf("$%.2f", *in.Cost.TotalCostUSD)
	}
	if in.Context != nil && in.Context.UsedPercentage != nil {
		p := *in.Context.UsedPercentage
		ctx = fmt.Sprintf("ctx %d%%", int(math.Round(p)))
		switch {
		case p > 90:
			ctx = "\x1b[31m" + ctx + "\x1b[0m"
		case p > 70:
			ctx = "\x1b[33m" + ctx + "\x1b[0m"
		}
	}
	return "cache " + cache + " · " + cost + " · " + ctx + "\n"
}

func (e *Env) allotStatusLineCmd() error {
	raw, _ := io.ReadAll(io.LimitReader(e.Stdin, 1<<20))
	fmt.Fprint(e.Stdout, statusLineText(raw))
	return nil
}
