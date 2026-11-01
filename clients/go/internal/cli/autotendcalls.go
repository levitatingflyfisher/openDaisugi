package cli

import (
	"path/filepath"
	"strings"
	"time"

	"daisugi-verify/allotment"
)

// autoTendCalls is the night's step for the call record (ADR-0036): the
// month files older than allotment.calls.keep_months move to
// calls/aside-<date>. Nothing is deleted. It prints one line when it
// moved something or could not, nothing otherwise, and never fails the
// auto tend.
func (e *Env) autoTendCalls(dataDir string, now time.Time) {
	cfg, err := allotmentConfigIn(dataDir)
	if err != nil {
		e.out("calls: skipped: %v\n", err)
		return
	}
	moved, err := allotment.RetireCallFiles(filepath.Join(dataDir, "calls"), cfg.CallsKeepMonths, now)
	if len(moved) > 0 {
		s := ""
		if len(moved) > 1 {
			s = "s"
		}
		e.out("calls: moved %d month file%s aside to calls/aside-%s (%s)\n", len(moved), s,
			now.UTC().Format("2006-01-02"), strings.Join(moved, ", "))
	}
	if err != nil {
		e.out("calls: could not move old month files aside: %v\n", err)
	}
}
