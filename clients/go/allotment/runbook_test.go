package allotment

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// ADR-0035: memory grants learned from runs. A run that ended by itself
// tells the ledger its peak at release; --ram auto then claims what that
// kind of job really needs.

func natural(kind string, peakMB int) *RunReport {
	return &RunReport{Kind: kind, PeakMB: peakMB, End: EndSelf}
}

// releaseRun grants a memory lease of capMB and releases it with rep.
func (r *run) releaseRun(holder string, capMB int, rep *RunReport) {
	r.t.Helper()
	l := r.grant(ramClaim(holder, capMB))
	r.step(EvRelease{Token: l.Token, Run: rep})
}

func TestAReleaseRecordsTheRunOfAMemoryLease(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	r.releaseRun("1", 5120, natural("go test", 700))
	got := r.s.Runs
	want := []KindRuns{{Kind: "go test", Runs: []RunRecord{{PeakMB: 700, CapMB: 5120, End: EndSelf, At: t0}}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("runs %+v, want %+v", got, want)
	}
}

func TestOnlyALiveMemoryLeaseRecordsARun(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	// A lease on the graphics card.
	g := r.grant(Claim{Owner: "pane:w1:p1", Holder: "bench", Model: "m", VRAMMB: 1000})
	r.step(EvRelease{Token: g.Token, Run: natural("bench", 900)})
	// A token that names no lease: a late release after a revoke.
	r.step(EvRelease{Token: 999, Run: natural("go test", 900)})
	// A report with no kind, or no peak.
	r.releaseRun("2", 5120, &RunReport{PeakMB: 900, End: EndSelf})
	r.releaseRun("3", 5120, &RunReport{Kind: "go test", End: EndSelf})
	if len(r.s.Runs) != 0 {
		t.Fatalf("runs were recorded: %+v", r.s.Runs)
	}
}

func TestAKindKeepsItsLastTwentyRunsAndNoneOlderThanThirtyDays(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	r.releaseRun("old", 5120, natural("pytest", 9999))
	r.advance(31 * 24 * time.Hour)
	for i := 1; i <= 25; i++ {
		r.releaseRun("n", 5120, natural("pytest", i*10))
		r.advance(time.Minute)
	}
	runs := r.s.Runs[0].Runs
	if len(runs) != runBookPerKind {
		t.Fatalf("%d runs kept, want %d", len(runs), runBookPerKind)
	}
	if runs[0].PeakMB != 60 || runs[len(runs)-1].PeakMB != 250 {
		t.Fatalf("kept the wrong runs: first %d, last %d", runs[0].PeakMB, runs[len(runs)-1].PeakMB)
	}
}

func TestTheGrantOfAKindWithThreeNaturalRunsIsItsLargestPeakWithRoom(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	for _, peak := range []int{300, 1000, 600} {
		r.releaseRun("1", 5120, natural("go test", peak))
	}
	// 1000 * 1.25 + 256 = 1506, rounded up to 1536.
	if mb, n := r.s.LearnedGrantMB("go test", 5120); mb != 1536 || n != 3 {
		t.Fatalf("grant %d from %d runs, want 1536 from 3", mb, n)
	}
}

func TestAKindWithFewerThanThreeNaturalRunsGetsTheFallback(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	r.releaseRun("1", 5120, natural("go test", 300))
	r.releaseRun("2", 5120, natural("go test", 400))
	// A run stopped by a signal says nothing of what the job needs.
	r.releaseRun("3", 5120, &RunReport{Kind: "go test", PeakMB: 100, End: EndSignal})
	if mb, n := r.s.LearnedGrantMB("go test", 5120); mb != 5120 || n != 2 {
		t.Fatalf("grant %d from %d runs, want the fallback 5120 from 2", mb, n)
	}
	if mb, n := r.s.LearnedGrantMB("never ran", 2048); mb != 2048 || n != 0 {
		t.Fatalf("an unknown kind got %d from %d runs", mb, n)
	}
}

func TestAGrantIsAtLeastHalfAGigabyteAndAtMostTheCard(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(8000))
	for range 3 {
		r.releaseRun("s", 5120, natural("true", 5))
	}
	if mb, _ := r.s.LearnedGrantMB("true", 5120); mb != runGrantMinMB {
		t.Fatalf("a tiny job got %d, want %d", mb, runGrantMinMB)
	}
	for range 3 {
		r.releaseRun("b", 7000, natural("big", 7000))
	}
	if mb, _ := r.s.LearnedGrantMB("big", 5120); mb != 8000 {
		t.Fatalf("a big job got %d, more than the card", mb)
	}
}

func TestAKillAtTheCapDoublesTheGrantAndNeverLowersIt(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	// The table gave 2048, and the linker died there.
	r.releaseRun("1", 2048, &RunReport{Kind: "go ./...", PeakMB: 2048, End: EndCap})
	if mb, _ := r.s.LearnedGrantMB("go ./...", 2048); mb != 4096 {
		t.Fatalf("after a kill at 2048 the grant is %d, want 4096", mb)
	}
	// Three natural runs that peak low do not bring it back under the kill.
	for range 3 {
		r.releaseRun("2", 4096, natural("go ./...", 500))
	}
	if mb, _ := r.s.LearnedGrantMB("go ./...", 2048); mb != 4096 {
		t.Fatalf("natural runs lowered the grant under twice the kill: %d", mb)
	}
}

func TestTheRunBookSurvivesTheLedgerFile(t *testing.T) {
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	r.releaseRun("1", 5120, natural("go test", 700))
	r.releaseRun("2", 2048, &RunReport{Kind: "pytest", PeakMB: 2048, End: EndCap})
	b, err := r.s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	back, err := LoadState(b, DefaultPolicy(), []Card{boxCard(), ramCard(20000)})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Runs, r.s.Runs) {
		t.Fatalf("runs after the file %+v, want %+v", back.Runs, r.s.Runs)
	}
}

func TestATraceKeepsARunReport(t *testing.T) {
	e := EvRelease{Token: 7, Run: &RunReport{Kind: "go test", PeakMB: 812, End: EndCap}}
	b, err := EncodeEvent(e)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeEvent(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, e) {
		t.Fatalf("decoded %+v from %s", back, b)
	}
	// A release with no report reads as it always did.
	plain, _ := EncodeEvent(EvRelease{Token: 7})
	if string(plain) != `{"release":{"token":7}}` {
		t.Fatalf("a plain release is written %s", plain)
	}
	if _, err := DecodeEvent([]byte(`{"release":{"token":7,"run":{"kind":"x","peak_mb":1,"end":"lost"}}}`)); err == nil {
		t.Fatal("an end the ledger does not know was read")
	}
}

// baseKind is a kind without its target hash.
func baseKind(k string) string {
	if i := strings.Index(k, " #"); i >= 0 {
		return k[:i]
	}
	return k
}

func TestTheKindOfACommandIsItsProgramAndFirstWord(t *testing.T) {
	for argv, want := range map[string]string{
		"go test ./internal/server -run X":                 "go test",
		"go test -count=1 ./...":                           "go test",
		"env -u A GOCACHE=/x go vet ./...":                 "go vet",
		"timeout 1500 /usr/bin/python3 -m pytest -q tests": "pytest",
		"uv run --offline --no-sync python -m pytest -q":   "pytest",
		"/home/u/.venv/bin/python clients/warden_cases.py": "warden_cases.py",
		"uv run --script tools/x.py --since 2026":          "x.py",
		"pytest -q tests/test_a.py":                        "pytest",
		"make -j2 test":                                    "make",
		"flutter build apk --release":                      "flutter build",
		"/home/u/.cargo/bin/cargo build --release":         "cargo build",
		"nice -n 10 make -j2":                              "make",
		"bash -c 'cd x && go test ./...'":                  "bash",
		"ls":                                               "ls",
	} {
		if got := baseKind(KindOf(strings.Fields(argv), "")); got != want {
			t.Errorf("KindOf(%q) = %q, want %q", argv, got, want)
		}
	}
	if got := KindOf(nil, "repo"); got != "" {
		t.Errorf("no command has the kind %q", got)
	}
}

// The openDaisugi lead's review: one package and the whole module are not one kind.
// Three small runs of one target must not teach the grant of another, or
// --ram auto learns 1 GB and the full suite dies at the cap. The kind
// carries a short hash of the target words; the same target from another
// clone, at another absolute path, is the same kind.
func TestEachTargetOfACommandIsAKindOfItsOwn(t *testing.T) {
	kind := func(s string) string { return KindOf(strings.Fields(s), "openDaisugi") }
	one, all := kind("go test ./internal/allotment"), kind("go test ./...")
	if one == all {
		t.Fatalf("one package and the whole module share the kind %q", one)
	}
	if !strings.HasPrefix(one, "go test #") || len(one) != len("go test #")+6 {
		t.Fatalf("the kind %q is not the program, its word and a short hash", one)
	}
	if a, b := kind("pytest -q /home/a/clone1/tests/test_x.py"), kind("pytest -q /home/b/clone2/tests/test_x.py"); a != b {
		t.Fatalf("one test file from two clones is two kinds: %q, %q", a, b)
	}
	if a, b := kind("go test -count=1 ./..."), kind("go test ./... -count=1"); a != b {
		t.Fatalf("flags changed the kind: %q, %q", a, b)
	}
	r := newRun(t, DefaultPolicy(), boxCard(), ramCard(20000))
	for range 3 {
		r.releaseRun("1", 5120, natural(one, 60))
	}
	if mb, n := r.s.LearnedGrantMB(all, 4096); mb != 4096 || n != 0 {
		t.Fatalf("the full suite got %d from %d runs of one package; want the table's 4096", mb, n)
	}
	if mb, _ := r.s.LearnedGrantMB(one, 4096); mb != runGrantMinMB {
		t.Fatalf("the package itself got %d", mb)
	}
}

// The openDaisugi lead's second review: `pytest tests` in a big repo and in a small
// one are not one kind. The repo's name joins the hash, so two repos are
// two kinds, while every clone and worktree of one repo, which share it,
// are one. Outside a repo there is no repo part.
func TestTheSameCommandInTwoReposIsTwoKinds(t *testing.T) {
	argv := strings.Fields("pytest tests")
	big, small := KindOf(argv, "openDaisugi"), KindOf(argv, "benchX")
	if big == small {
		t.Fatalf("one kind in two repos: %q", big)
	}
	if again := KindOf(argv, "openDaisugi"); again != big {
		t.Fatalf("one repo gave two kinds: %q, %q", big, again)
	}
	if strings.Contains(big, "openDaisugi") {
		t.Fatalf("the repo's name is kept in the kind %q", big)
	}
	// A command with no target still differs by repo; outside one it is
	// its bare name.
	if KindOf([]string{"go", "vet"}, "a") == KindOf([]string{"go", "vet"}, "b") {
		t.Fatal("go vet in two repos is one kind")
	}
	if got := KindOf([]string{"go", "vet"}, ""); got != "go vet" {
		t.Fatalf("outside a repo go vet is %q", got)
	}
}
