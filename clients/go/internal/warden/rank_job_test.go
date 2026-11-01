package warden

import "testing"

// `job` is a command of its own: the words after it are the job's, so a
// step or a folder named like a guarded verb is not that verb.
func TestTheJobCommandOwnsItsWords(t *testing.T) {
	for want, args := range map[string][]string{
		"job answer": {"job", "answer", "nightly", "0001", "--step", "warden", "disarm"},
		"job run":    {"job", "run", "jobs/pack", "install"},
	} {
		if got := verbCandidates(args); len(got) != 1 || got[0] != want {
			t.Errorf("%v reads as %q", args, got)
		}
	}
}
