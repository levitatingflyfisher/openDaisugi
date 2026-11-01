package allotment

import "testing"

func TestDefaultGrantFollowsTheKindOfJob(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		gb   int
	}{
		{"an apk build is the largest job seen", []string{"/opt/flutter/bin/flutter", "build", "apk", "--release"}, 10},
		{"a web build", []string{"flutter", "build", "web", "--release"}, 5},
		{"a flutter test run", []string{"flutter", "test"}, 5},
		{"flutter analyze is small", []string{"flutter", "analyze"}, 2},
		{"the android emulator", []string{"/sdk/emulator/emulator", "-avd", "a36"}, 8},
		{"a training script by its name", []string{"/venv/bin/python", "/work/spotter/train.py", "main"}, 7},
		{"a script in a train folder", []string{"python", "train/pack.py", "9"}, 7},
		{"a training script inside sh -c", []string{"sh", "-c", "python /work/train/train.py main --config small"}, 7},
		{"pytest as a module", []string{"/venv/bin/python", "-m", "pytest", "-q"}, 3},
		{"go test", []string{"go", "test", "./..."}, 4},
		{"go behind env", []string{"env", "GOFLAGS=-p=2", "go", "build", "./..."}, 4},
		{"a command no rule names", []string{"make", "all"}, 5},
		{"no command", nil, 5},
	}
	for _, c := range cases {
		if got := DefaultGrantMB(c.argv); got != c.gb*1024 {
			t.Errorf("%s: DefaultGrantMB(%q) = %d MiB, want %d G", c.name, c.argv, got, c.gb)
		}
	}
}

func TestDefaultGrantReadsWordsAndNotPartsOfWords(t *testing.T) {
	// "cargo" holds the letters of "go", and "trainer.txt" is no script.
	for _, argv := range [][]string{{"cargo", "build"}, {"cat", "trainer.txt"}, {"python", "restrain.py"}} {
		if got := DefaultGrantMB(argv); got != FallbackGrantMB {
			t.Errorf("DefaultGrantMB(%q) = %d MiB, want the fallback %d", argv, got, FallbackGrantMB)
		}
	}
}

// On 12 November two runs of `go test ./... -count=1` under --ram auto
// were killed by the kernel at the 2 G grant, both in the linker: a run
// over the whole module links several test binaries at once.
func TestAWholeModuleGoRunGetsMoreThanOnePackage(t *testing.T) {
	if got := DefaultGrantMB([]string{"go", "test", "./...", "-count=1"}); got != 4*1024 {
		t.Errorf("go test ./... = %d MiB, want 4096", got)
	}
	if got := DefaultGrantMB([]string{"sh", "-c", "go vet ./... && go test ./..."}); got != 4*1024 {
		t.Errorf("sh -c go ./... = %d MiB, want 4096", got)
	}
	if got := DefaultGrantMB([]string{"go", "test", "./internal/cli"}); got != 2*1024 {
		t.Errorf("go test one package = %d MiB, want 2048", got)
	}
}
