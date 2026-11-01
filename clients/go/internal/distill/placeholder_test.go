package distill

import (
	"reflect"
	"testing"

	"daisugi-verify/internal/tracejournal"
)

// A session converted whole has the placeholder task; tend leaves it out
// and says how many.
func TestTendLeavesOutPlaceholderTraces(t *testing.T) {
	ts := []tracejournal.Distillable{{TraceID: "a", Task: "tidy temp files"}, {TraceID: "b", Task: "captured session s1"},
		{TraceID: "c", Task: "captured session of the reader"}, {TraceID: "d", Task: "captured session s2"}}
	var warnings []string
	got := leaveOutPlaceholders(ts, &warnings)
	if ids := []string{got[0].TraceID, got[1].TraceID}; len(got) != 2 || !reflect.DeepEqual(ids, []string{"a", "c"}) {
		t.Fatalf("%+v", got)
	}
	if !reflect.DeepEqual(warnings, []string{"tend: left out 2 captured-session trace(s) with no task text."}) {
		t.Fatalf("%q", warnings)
	}
	warnings = nil
	if got := leaveOutPlaceholders(ts[:1], &warnings); len(got) != 1 || warnings != nil {
		t.Fatalf("%+v %q", got, warnings)
	}
}

// tend with a model that is not local sees no trace at all: any task may
// hold the owner's words, whoever wrote it (the security review).
func TestTendWithARemoteModelSeesNoTraces(t *testing.T) {
	ts := []tracejournal.Distillable{{TraceID: "cap1"}, {TraceID: "own1"}, {TraceID: "cap2"}}
	var warnings []string
	if got := leaveOutForRemote(ts, false, "anthropic/claude-x", &warnings); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	want := "tend: left out all 3 trace(s); anthropic/claude-x is not a local model, and a trace's task may hold the owner's words."
	if !reflect.DeepEqual(warnings, []string{want}) {
		t.Fatalf("%q", warnings)
	}
	warnings = nil
	if got := leaveOutForRemote(ts, true, "ollama/q", &warnings); len(got) != 3 || warnings != nil {
		t.Fatalf("%+v %q", got, warnings)
	}
	if got := leaveOutForRemote(nil, false, "m", &warnings); len(got) != 0 || warnings != nil {
		t.Fatalf("no traces: %q", warnings)
	}
}
