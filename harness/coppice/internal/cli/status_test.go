package cli

import (
	"strings"
	"testing"
)

// JSON hands every number back as float64. A pid, a count or an uptime must
// still print as the integer it is, at every size a real value reaches: a
// seven-digit pid is ordinary on Linux, and %v would print it in exponent
// form.
func TestStatusPrintsAnIntegerPid(t *testing.T) {
	out := statusText(map[string]any{
		"pid": float64(1234567), "socket": "/x", "panes": float64(2), "panes_live": float64(1),
		"uptime_s": float64(1000000),
	})
	for _, want := range []string{"pid 1234567\n", "panes 2, 1 live\n", "up 1000000s\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status text %q is missing %q", out, want)
		}
	}
}

// server.status's resumable count prints when the reply carries one; a
// caller talking to an older server that never sent it gets no stray line.
func TestStatusPrintsResumableWhenPresent(t *testing.T) {
	out := statusText(map[string]any{
		"pid": float64(1), "socket": "/x", "panes": float64(2), "panes_live": float64(1),
		"uptime_s": float64(5), "resumable": float64(3),
	})
	if !strings.Contains(out, "3 resumable\n") {
		t.Fatalf("status text %q is missing the resumable count", out)
	}
}

func TestStatusOmitsResumableWhenAbsent(t *testing.T) {
	out := statusText(map[string]any{
		"pid": float64(1), "socket": "/x", "panes": float64(2), "panes_live": float64(1),
		"uptime_s": float64(5),
	})
	if strings.Contains(out, "resumable") {
		t.Fatalf("status text %q names resumable with no such key in the reply", out)
	}
}

// A value that is not a whole number keeps its fraction: the formatter
// prints integers as integers and nothing else changes.
func TestStatusKeepsAFractionWhenThereIsOne(t *testing.T) {
	if got := formatNumber(2.5); got != "2.5" {
		t.Fatalf("formatNumber(2.5) = %q, want 2.5", got)
	}
	if got := formatNumber("text"); got != "text" {
		t.Fatalf("formatNumber(\"text\") = %q, want text", got)
	}
}

func TestStatusTextSaysWhetherTheMemoryGuardIsOn(t *testing.T) {
	base := map[string]any{"pid": float64(1), "socket": "s", "panes": float64(0), "panes_live": float64(0),
		"uptime_s": float64(1), "restart_note": "n"}
	base["memory"] = map[string]any{"pane_scopes": false, "recover_auto": false, "timers": float64(0), "kept_prompts": float64(0)}
	off := statusText(base)
	if !strings.Contains(off, "one kill for memory takes every pane") || !strings.Contains(off, "recovery: off") {
		t.Fatalf("with the guard off the status says:\n%s", off)
	}
	base["memory"] = map[string]any{"pane_scopes": true, "pane_high": "4G", "pane_max": "6G", "pane_swap_max": "2G",
		"recover_auto": true, "pressure_held": true, "held_panes": []any{"Alder"}, "timers": float64(2), "kept_prompts": float64(3),
		"recovery": "2 of 12 panes back; waiting for 8000 MB free (recover.mem_floor_mb), 5200 MB now"}
	on := statusText(base)
	for _, want := range []string{"each pane in its own scope (high 4G, max 6G, swap 2G)", "come back by themselves",
		"recovery after the last restart: 2 of 12 panes back; waiting for 8000 MB free",
		"MEMORY PRESSURE", "held down after three kills for memory: Alder", "2 timers, 3 kept prompts"} {
		if !strings.Contains(on, want) {
			t.Errorf("no %q in:\n%s", want, on)
		}
	}
}
