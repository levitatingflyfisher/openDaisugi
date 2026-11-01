package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The nightly auto tend moves the call record's old month files aside,
// to a dated folder, and deletes nothing.
func TestAutoTendMovesOldCallMonthsAside(t *testing.T) {
	fakeStages(t, 0, 1)
	fakeNight(t, &nightFake{})
	home, dd := autoTendHome(t, localCfg)
	now := time.Now().UTC()
	this := now.Format("2006-01")
	old := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -3, 0).Format("2006-01")
	writeCallLines(t, filepath.Join(dd, "calls"), this+".jsonl", "{}")
	writeCallLines(t, filepath.Join(dd, "calls"), old+".jsonl", "{}")
	code, out, errText := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if code != 0 || !strings.Contains(out, "calls: moved 1 month file aside to calls/aside-"+now.Format("2006-01-02")) {
		t.Fatalf("exit %d, %q, %q", code, out, errText)
	}
	if _, err := os.Stat(filepath.Join(dd, "calls", "aside-"+now.Format("2006-01-02"), old+".jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dd, "calls", this+".jsonl")); err != nil {
		t.Fatal(err)
	}
}

// calls.keep_months in the allotment section sets how many months stay.
func TestAutoTendKeepsTheMonthsTheConfigSays(t *testing.T) {
	fakeStages(t, 0, 1)
	fakeNight(t, &nightFake{})
	home, dd := autoTendHome(t, localCfg+"allotment:\n  calls:\n    keep_months: 1\n")
	now := time.Now().UTC()
	last := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0).Format("2006-01")
	writeCallLines(t, filepath.Join(dd, "calls"), last+".jsonl", "{}")
	code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if code != 0 || !strings.Contains(out, "calls: moved 1 month file aside") {
		t.Fatalf("exit %d, %q", code, out)
	}
}

// With no record the step prints nothing.
func TestAutoTendWithNoCallRecordSaysNothingOfIt(t *testing.T) {
	fakeStages(t, 0, 1)
	fakeNight(t, &nightFake{})
	home, dd := autoTendHome(t, localCfg)
	code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if code != 0 || strings.Contains(out, "calls:") {
		t.Fatalf("exit %d, %q", code, out)
	}
}
