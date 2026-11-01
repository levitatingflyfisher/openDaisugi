package allotment

import (
	"path/filepath"
	"strings"
)

// FallbackGrantMB is the memory grant of a job that no rule below names.
// It is the cap the reference box has used by hand for every heavy job.
const FallbackGrantMB = 5 * 1024

// grantRule gives the grant of a kind of job. A rule holds when every one
// of its words is a word of the command, or the base name of one.
type grantRule struct {
	words []string
	mb    int
}

// grantRules are measured: the memory peak of each capped systemd scope
// that ended on the reference box from 2 to 10 November 2026 (the journal
// has each one), by kind of command. Each grant is the largest peak seen,
// rounded up with room to spare. The first rule that holds wins, so a
// narrower rule stands before a wider one.
//
// The table is fixed: no run changes it. If grants ever learn from runs,
// only a run that ended by itself may count. A run the floor or the kernel
// ended stopped early, so its peak says nothing of what the job needs, and
// counting it would shrink the next grant after every kill.
var grantRules = []grantRule{
	// 52 builds: median 5.1 G, largest 8.6 G. Three died under a 4 G cap.
	{[]string{"flutter", "build", "apk"}, 10 * 1024},
	{[]string{"flutter", "build", "appbundle"}, 10 * 1024},
	{[]string{"gradlew"}, 10 * 1024},
	{[]string{"gradle"}, 10 * 1024},
	// One run of 21 minutes, 6.0 G under a 6 G cap.
	{[]string{"emulator"}, 8 * 1024},
	// 11 web builds: largest 4.0 G. 150 test runs: largest 4.0 G.
	{[]string{"flutter", "build"}, 5 * 1024},
	{[]string{"flutter", "test"}, 5 * 1024},
	{[]string{"dart", "test"}, 5 * 1024},
	// 33 runs of analyze: largest 0.9 G. 50 other runs: largest 1.5 G.
	{[]string{"flutter"}, 2 * 1024},
	{[]string{"dart"}, 2 * 1024},
	// A run over the whole module links several test binaries at once. Two
	// runs of go test ./... died in the linker at a 2 G grant on 12 November.
	{[]string{"go", "./..."}, 4 * 1024},
	// 229 runs of go test, build and vet: largest 1.6 G.
	{[]string{"go"}, 2 * 1024},
	// 34 runs: largest 2.3 G.
	{[]string{"pytest"}, 3 * 1024},
}

// trainGrantMB is the grant of a training job: a command with a script
// whose name starts with "train", or that lies in a folder named train.
// 44 jobs (training, jobs on the card, packing data): largest 6.0 G, under
// a 6 G cap.
const trainGrantMB = 7 * 1024

// DefaultGrantMB is the memory grant, in MiB, of a job that asks for
// memory and names no size. With no command it is FallbackGrantMB.
func DefaultGrantMB(argv []string) int {
	have := map[string]bool{}
	train := false
	for _, a := range argv {
		for _, w := range strings.Fields(a) {
			have[w] = true
			base := filepath.Base(w)
			have[base] = true
			if strings.HasSuffix(base, ".py") &&
				(strings.HasPrefix(base, "train") || filepath.Base(filepath.Dir(w)) == "train") {
				train = true
			}
		}
	}
	if train {
		return trainGrantMB
	}
	for _, r := range grantRules {
		all := true
		for _, w := range r.words {
			all = all && have[w]
		}
		if all {
			return r.mb
		}
	}
	return FallbackGrantMB
}
