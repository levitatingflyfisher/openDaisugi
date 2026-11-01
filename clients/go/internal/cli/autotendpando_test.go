package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"daisugi-verify/pando"
)

// nightFake is a summarizer for the night's Pando step: it counts its
// calls, and fails every call when fail is set.
type nightFake struct {
	mu    sync.Mutex
	calls int
	fail  error
	saw   string
}

func (f *nightFake) Compress(_ context.Context, m pando.Message, limit int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.fail != nil {
		return "", f.fail
	}
	return "a short line", nil
}

func (f *nightFake) Merge(_ context.Context, _ pando.NodeID, l, r string, limit int) (string, error) {
	return f.Compress(context.Background(), pando.Message{}, limit)
}

// nightStore makes the work store under dd with n messages that need the
// model, and sets the background profile when profile is not "".
func nightStore(t *testing.T, dd string, n int, profile string) string {
	t.Helper()
	dir, err := pando.StoreDir(dd, pando.DefaultStore)
	if err != nil {
		t.Fatal(err)
	}
	c, err := pando.Open(context.Background(), pando.Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, err := c.Append(context.Background(), pando.KindUser, "night words "+strings.Repeat("word ", 300)); err != nil {
			t.Fatal(err)
		}
	}
	c.Close()
	if profile != "" {
		if err := os.WriteFile(filepath.Join(dd, "pando", pando.ProfileFile), []byte(profile+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func fakeNight(t *testing.T, f *nightFake) {
	t.Helper()
	old := nightSummarizer
	nightSummarizer = func(e *Env, profile string) (pando.Summarizer, error) {
		f.saw = profile
		return f, nil
	}
	t.Cleanup(func() { nightSummarizer = old })
}

func pendingOf(t *testing.T, dir string) (pending, clipped int) {
	t.Helper()
	c, err := pando.OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c.Pending(), c.ClippedCount()
}

// The nightly auto tend builds Pando's pending summary nodes with the
// background profile.
func TestAutoTendBuildsPandoNodesWithTheBackgroundProfile(t *testing.T) {
	fakeStages(t, 0, 1)
	f := &nightFake{}
	fakeNight(t, f)
	home, dd := autoTendHome(t, localCfg)
	dir := nightStore(t, dd, 2, "inkling")
	code, out, errText := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if code != 0 || f.saw != "inkling" || f.calls == 0 {
		t.Fatalf("exit %d, %q, %q, profile %q calls %d", code, out, errText, f.saw, f.calls)
	}
	if p, _ := pendingOf(t, dir); p != 0 {
		t.Fatalf("%d nodes still pending: %q", p, out)
	}
	if !strings.Contains(out, "pando: built 3 nodes with inkling (2 model calls, 0 failed); 0 pending") {
		t.Fatalf("%q", out)
	}
}

// No profile: the step is skipped with one clear line, and no model is
// asked.
func TestAutoTendSkipsPandoWithNoProfile(t *testing.T) {
	fakeStages(t, 0, 1)
	f := &nightFake{}
	fakeNight(t, f)
	home, dd := autoTendHome(t, localCfg)
	nightStore(t, dd, 2, "")
	code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if code != 0 || f.calls != 0 || strings.Count(out, "pando:") != 1 ||
		!strings.Contains(out, "pando: skipped: no profile is set (daisugi pando profile NAME)") {
		t.Fatalf("exit %d, %q, calls %d", code, out, f.calls)
	}
}

// The night's cap holds; the rest waits for the next night.
func TestAutoTendPandoCapHolds(t *testing.T) {
	fakeStages(t, 0, 1)
	f := &nightFake{}
	fakeNight(t, f)
	home, dd := autoTendHome(t, localCfg+"pando:\n  night_max_calls: 1\n")
	dir := nightStore(t, dd, 3, "inkling")
	code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if p, _ := pendingOf(t, dir); code != 0 || f.calls != 1 || p == 0 ||
		!strings.Contains(out, "pando: stopped: the cap of 1 model calls; the rest waits for the next night") {
		t.Fatalf("exit %d, %q, calls %d, pending %d", code, out, f.calls, p)
	}
}

// A timeout delays the node; it is never clipped, and the auto tend ends
// well.
func TestAutoTendPandoTimeoutDelaysTheNode(t *testing.T) {
	fakeStages(t, 0, 1)
	f := &nightFake{fail: pando.ErrTimedOut}
	fakeNight(t, f)
	home, dd := autoTendHome(t, localCfg)
	dir := nightStore(t, dd, 2, "inkling")
	code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	p, clipped := pendingOf(t, dir)
	if code != 0 || p != 3 || clipped != 0 || !strings.Contains(out, "1 failed") {
		t.Fatalf("exit %d, %q, pending %d clipped %d", code, out, p, clipped)
	}
}

func TestPandoNightCapIsReadFromTheConfig(t *testing.T) {
	for _, tc := range []struct {
		cfg  string
		want int
		bad  bool
	}{
		{"", PandoNightMaxCalls, false},
		{"pando:\n  night_max_calls: 40\n", 40, false},
		{"pando: {}\n", PandoNightMaxCalls, false},
		{"pando:\n  night_max_calls: 0\n", 0, true},
		{"pando:\n  night_max_calls: lots\n", 0, true},
		{"pando: 3\n", 0, true},
	} {
		dd := t.TempDir()
		os.WriteFile(filepath.Join(dd, "config.yaml"), []byte(tc.cfg), 0o600)
		got, err := pandoNightCap(dd)
		if (err != nil) != tc.bad || (!tc.bad && got != tc.want) {
			t.Errorf("%q: %d %v", tc.cfg, got, err)
		}
	}
}
