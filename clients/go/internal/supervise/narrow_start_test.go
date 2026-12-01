package supervise

import (
	"slices"
	"strings"
	"testing"

	"daisugi-verify/internal/agentprof"
)

// A child of a narrowed parent is narrowed too: sprig --warden-narrow, as
// its own argv element; under the warden off there is nothing to keep it,
// so the start is refused.
func TestSprigStartHandsTheNarrowingToTheChild(t *testing.T) {
	prof := &agentprof.Profile{}
	argv, _, _ := sprigStart("/opt/daisugi", "haiku", "/r", "/d", "/r/sessions", "s-1", []string{"read"}, prof,
		false, agentprof.Profiles{}, nil, nil, nil, "", WardenEnforce, "/p/clerk dir/warden-envelope.json")
	i := slices.Index(argv, "--warden-narrow")
	if i < 0 || argv[i+1] != "/p/clerk dir/warden-envelope.json" {
		t.Fatalf("argv %q", argv)
	}
	argv, _, _ = sprigStart("/opt/daisugi", "haiku", "/r", "/d", "/r/sessions", "s-1", []string{"read"}, prof,
		false, agentprof.Profiles{}, nil, nil, nil, "", WardenEnforce, "")
	if strings.Contains(strings.Join(argv, " "), "narrow") {
		t.Fatalf("an unnarrowed child got a narrowing: %q", argv)
	}

	run, err := (&Starter{Self: "/opt/daisugi"}).RunNode("/d", "/r", NodeOpts{WardenMode: WardenOff, Narrow: "/p/e.json",
		Tools: []string{"Read"}})
	if err != nil || run.Status != "failed" || !strings.Contains(strings.Join(run.Reasons, " "), "persona envelope") {
		t.Fatalf("a narrowed child with the warden off: %+v %v", run, err)
	}
}
