package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"daisugi-verify/allotment"
)

// tokenWindows are the windows the report sums over. The limit's own
// window is not known yet (ADR-0033); the hits against these sums are
// how it is found.
var tokenWindows = []struct {
	name string
	d    time.Duration
}{{"1h", time.Hour}, {"5h", 5 * time.Hour}, {"24h", 24 * time.Hour}, {"7d", 7 * 24 * time.Hour}}

// tokenCell is one sum as the report prints it: output, cache writes,
// cache reads, and replies.
func tokenCell(s allotment.TokenSum) string {
	return fmt.Sprintf("%s out, %s write, %s read, %d replies", tokenNum(s.Output), tokenNum(s.CacheWrite), tokenNum(s.CacheRead), s.Replies)
}

func tokenNum(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprintf("%d", n)
}

// allotTokensCmd prints what each model used in each window, and each
// limit hit with what the model of that limit had used before it.
func (e *Env) allotTokensCmd(args []string, now time.Time) error {
	dir := filepath.Join(e.env["HOME"], ".claude", "projects")
	switch {
	case len(args) == 2 && args[0] == "--dir":
		dir = args[1]
	case len(args) != 0:
		return e.allotmentUsage()
	}
	m := allotment.NewTokenMeter()
	since := now.Add(-8 * 24 * time.Hour)
	if err := m.ReadDirSince(dir, since); err != nil {
		return e.allotFail(err)
	}
	models := m.Models()
	if len(models) == 0 {
		e.out("No token use recorded under %s since %s.\n", dir, since.Format("2006-01-02"))
		return nil
	}
	for _, model := range models {
		if m.Sum(model, now.Add(-tokenWindows[len(tokenWindows)-1].d), now).Replies == 0 {
			continue
		}
		e.out("%s\n", model)
		for _, w := range tokenWindows {
			e.out("  last %-3s %s\n", w.name, tokenCell(m.Sum(model, now.Add(-w.d), now)))
		}
	}
	if n := m.Skipped(); n > 0 {
		e.out("%d lines over 4 MB were skipped: a tool result or a pasted file, never a reply's usage line.\n", n)
	}
	hits := m.Hits()
	if len(hits) == 0 {
		e.out("No limit was hit in the last 8 days.\n")
		return nil
	}
	e.out("Limit hits (the use of that limit's models before each):\n")
	for _, h := range hits {
		e.out("  %s  %s limit\n", h.At.Local().Format("2006-01-02 15:04"), h.Limit)
		for _, model := range models {
			if !strings.Contains(strings.ToLower(model), h.Limit) {
				continue
			}
			for _, w := range tokenWindows[1:] {
				e.out("    %s, %-3s before: %s\n", model, w.name, tokenCell(m.Sum(model, h.At.Add(-w.d), h.At)))
			}
		}
	}
	return nil
}
