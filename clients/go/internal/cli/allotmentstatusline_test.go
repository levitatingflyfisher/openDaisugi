package cli

import (
	"strings"
	"testing"
)

// Every pane shows "cache 98.7% · $4.12 · ctx 31%",
// from the JSON Claude Code hands a statusLine command on stdin
// (code.claude.com/docs/en/statusline). Context turns yellow above 70%
// and red above 90%, as in pi's footer.

func statusLine(t *testing.T, in string) string {
	t.Helper()
	var out, errb strings.Builder
	e := &Env{Stdin: strings.NewReader(in), Stdout: &out, Stderr: &errb, env: map[string]string{"HOME": t.TempDir()}}
	if err := e.allotmentCmd([]string{"statusline"}); err != nil {
		t.Fatalf("statusline: %v %s", err, errb.String())
	}
	return out.String()
}

const (
	yellow = "\x1b[33m"
	red    = "\x1b[31m"
	reset  = "\x1b[0m"
)

func TestTheStatusLineShowsCacheCostAndContext(t *testing.T) {
	got := statusLine(t, `{"cost":{"total_cost_usd":4.1234},"context_window":{"used_percentage":31,
		"current_usage":{"input_tokens":10,"output_tokens":500,"cache_creation_input_tokens":120,"cache_read_input_tokens":9870}}}`)
	if got != "cache 98.7% · $4.12 · ctx 31%\n" {
		t.Fatalf("%q", got)
	}
}

func TestTheContextTurnsYellowThenRed(t *testing.T) {
	for pct, want := range map[string]string{
		"70":   "ctx 70%",
		"70.5": yellow + "ctx 71%" + reset,
		"91":   red + "ctx 91%" + reset,
	} {
		got := statusLine(t, `{"cost":{"total_cost_usd":0},"context_window":{"used_percentage":`+pct+`,"current_usage":null}}`)
		if !strings.Contains(got, want) {
			t.Errorf("%s%%: %q, want %q in it", pct, got, want)
		}
	}
}

// Before the first call, and right after /compact, current_usage and the
// percentage are null: the line says so and never fails.
func TestTheStatusLineBeforeTheFirstCall(t *testing.T) {
	got := statusLine(t, `{"cost":{"total_cost_usd":0},"context_window":{"used_percentage":null,"current_usage":null}}`)
	if got != "cache – · $0.00 · ctx –\n" {
		t.Fatalf("%q", got)
	}
	if got := statusLine(t, `not json`); got != "cache – · $– · ctx –\n" {
		t.Fatalf("bad input: %q", got)
	}
}
