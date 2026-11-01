package server

import (
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/proto"
)

// Claude Code's footer, under its input box, says how many background
// shells still run. A lead that ended its turn with a question, with an
// emulator in one of its shells, read idle for eight hours and nothing said
// the shell was there. The row carries the count, and idle stays idle.
func TestThePaneRowCountsBackgroundShells(t *testing.T) {
	s := readyServer(t)
	for _, tc := range []struct {
		name, harness, above, footer string
		want                         any
	}{
		{"one shell", "claude", "● done", "  ⏵⏵ auto mode on · 1 shell still running", float64(1)},
		{"several shells", "claude", "● done", "  3 shells still running", float64(3)},
		{"no shell", "claude", "● done", "  ⏵⏵ auto mode on", nil},
		{"only said in the transcript", "claude", "● I see 2 shells still running", "  ⏵⏵ auto mode on", nil},
		{"a pane with no harness", "", "● done", "  1 shell still running", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := startFake(t, s, tc.harness, `printf '`+tc.above+`\n`+promptBox+tc.footer+`\n'; sleep 10`)
			waitFor(t, 8*time.Second, func() bool {
				return strings.Contains(screenOf(t, s, id), strings.TrimSpace(tc.footer))
			})
			if tc.harness != "" {
				waitManifest(t, s, id, proto.StateIdle)
			}
			row := listRow(t, s, id)
			if row["shells"] != tc.want {
				t.Fatalf("shells = %v, want %v", row["shells"], tc.want)
			}
			if tc.harness != "" && row["state"] != proto.StateIdle {
				t.Fatalf("state = %v: a background shell must not change it", row["state"])
			}
		})
	}
}
