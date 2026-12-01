package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"daisugi-verify/internal/config"
	"daisugi-verify/pando"
)

// The oracle's tests/test_auto_tend_default.py: the
// background tend runs on a local model only, unless the person said yes
// to paid; it is staged; and a run that kept nothing stops the next.

func sp(s string) *string { return &s }

func TestAutoTendModelRule(t *testing.T) {
	dir := t.TempDir()
	on := true
	base := config.Config{AutoTend: &on}
	if got := autoTendModel(base, dir); got != nil {
		t.Fatalf("no local model and no paid yes: %+v", got)
	}
	host := base
	host.LLMBaseURL, host.LLMHostKind, host.LLMHostModel = sp("http://10.0.0.5:11434"), sp("ollama"), sp("qwen3:8b")
	// `tiers setup --remote` records the host in the data dir's config.
	hostCfg := "llm_base_url: http://10.0.0.5:11434\nllm_host_kind: ollama\nllm_host_model: qwen3:8b\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(hostCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := autoTendModel(host, dir); got == nil || *got != (tendModel{"ollama/qwen3:8b", "http://10.0.0.5:11434", true, "llm host"}) {
		t.Fatalf("ollama host: %+v", got)
	}
	if err := os.Remove(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatal(err)
	}
	anth := base
	anth.LLMBaseURL, anth.LLMHostKind, anth.LLMHostModel = sp("http://x"), sp("anthropic"), sp("m")
	if got := autoTendModel(anth, dir); got != nil {
		t.Fatalf("an anthropic host is not local: %+v", got)
	}
	named := base
	named.AutoTendModel = sp("openai/m")
	if got := autoTendModel(named, dir); got != nil {
		t.Fatalf("the openai wire with no host is paid: %+v", got)
	}
	named.LLMBaseURL = sp("http://127.0.0.1:8080/v1")
	if got := autoTendModel(named, dir); got != nil {
		t.Fatalf("a loopback URL alone is local: %+v", got)
	}
	recordTier1(t, dir, "http://127.0.0.1:8080/v1", "openai", "openai/m")
	if got := autoTendModel(named, dir); got == nil || *got != (tendModel{"openai/m", "http://127.0.0.1:8080/v1", true, "auto_tend_model"}) {
		t.Fatalf("named openai with a host: %+v", got)
	}
	if err := os.Remove(filepath.Join(dir, "local_tier1.json")); err != nil {
		t.Fatal(err)
	}
	paid := base
	paid.AutoTendPaid = true
	if got := autoTendModel(paid, dir); got == nil || *got != (tendModel{paidModel, "", false, "paid"}) {
		t.Fatalf("paid yes: %+v", got)
	}
}

func TestAutoTendModelReadsTheTiersSetupModel(t *testing.T) {
	dir := t.TempDir()
	on := true
	cfg := config.Config{AutoTend: &on}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "local_tier1.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"model": "ollama/qwen3:4b", "base_url": "http://127.0.0.1:11434", "host_kind": "ollama"}`)
	if got := autoTendModel(cfg, dir); got == nil || *got != (tendModel{"ollama/qwen3:4b", "http://127.0.0.1:11434", true, "tiers setup"}) {
		t.Fatalf("tier1: %+v", got)
	}
	cfg.AutoTendModel = sp("ollama/b")
	write(`{"model": "ollama/qwen3:4b", "base_url": "http://localhost:11434", "host_kind": "ollama"}`)
	if got := autoTendModel(cfg, dir); got == nil || got.Model != "ollama/b" || got.Source != "auto_tend_model" {
		t.Fatalf("the named model comes first: %+v", got)
	}
	cfg.AutoTendModel = nil
	write(`{"model": "anthropic/claude-haiku-4-5", "base_url": null, "host_kind": "anthropic"}`)
	if got := autoTendModel(cfg, dir); got != nil {
		t.Fatalf("a paid tier1 needs the yes: %+v", got)
	}
	cfg.AutoTendPaid = true
	if got := autoTendModel(cfg, dir); got == nil || got.Local {
		t.Fatalf("a paid tier1 with the yes: %+v", got)
	}
}

func TestModelEnvPinsALocalRun(t *testing.T) {
	if got := modelEnv(tendModel{"ollama/q", "http://h:11434", true, "x"}); !reflect.DeepEqual(got,
		map[string]string{"OPENDAISUGI_LLM_BACKEND": "api", "OLLAMA_API_BASE": "http://h:11434"}) {
		t.Fatalf("ollama: %v", got)
	}
	if got := modelEnv(tendModel{"openai/m", "http://h:8080/v1", true, "x"}); !reflect.DeepEqual(got,
		map[string]string{"OPENDAISUGI_LLM_BACKEND": "api", "OPENAI_API_BASE": "http://h:8080/v1", "OPENDAISUGI_OPENAI_BASE_FROM_CONFIG": "1"}) {
		t.Fatalf("openai: %v", got)
	}
	if got := modelEnv(tendModel{"anthropic/x", "", false, "paid"}); len(got) != 0 {
		t.Fatalf("paid: %v", got)
	}
}

// stages replaces the dry pass and the tend with fakes that record each
// call, and what the backend was during the tend.
type stages struct {
	calls      []string
	backend    string
	candidates int
	kept       int
}

func fakeStages(t *testing.T, candidates, kept int) *stages {
	t.Helper()
	s := &stages{candidates: candidates, kept: kept}
	oldDry, oldFull := dryPass, fullPass
	dryPass = func(_ *Env, _ string, m tendModel) (int, error) {
		s.calls = append(s.calls, "dry "+m.Model)
		return s.candidates, nil
	}
	fullPass = func(e *Env, _ string, m tendModel) (*autoTendOutcome, error) {
		s.calls = append(s.calls, "tend "+m.Model)
		s.backend = e.env["OPENDAISUGI_LLM_BACKEND"]
		return &autoTendOutcome{s.kept, 0, 0}, nil
	}
	t.Cleanup(func() { dryPass, fullPass = oldDry, oldFull })
	return s
}

func autoTendHome(t *testing.T, cfg string) (home, dd string) {
	t.Helper()
	home = t.TempDir()
	// The transcript gate's home is the password database's; the test's
	// home stands in for it.
	t.Cleanup(pando.SwapGateHome(func() string { return home }))
	dd = filepath.Join(home, ".opendaisugi")
	if err := os.MkdirAll(dd, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dd, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg == localCfg {
		// What `daisugi tiers setup --endpoint ... --wire` records: only a
		// recorded endpoint is local (model_locality).
		recordTier1(t, dd, "http://localhost:11434", "ollama", "ollama/q")
	}
	return home, dd
}

const localCfg = "auto_tend: true\nauto_tend_model: ollama/q\n"

func TestAutoTendWithNoLocalModelConvertsAndWaits(t *testing.T) {
	s := fakeStages(t, 1, 1)
	home, dd := autoTendHome(t, "auto_tend: true\n")
	writeCap(t, filepath.Join(dd, "captures"), "s1", 2)
	code, out, errText := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if code != 0 || !strings.Contains(out, "converted 1 sessions") || !strings.Contains(out, "tend waits: no local model is set up") {
		t.Fatalf("exit %d, %q, %q", code, out, errText)
	}
	if len(s.calls) != 0 {
		t.Fatalf("calls %v", s.calls)
	}
}

func TestAutoTendIsADryPassThenATendPinnedToTheLocalModel(t *testing.T) {
	s := fakeStages(t, 1, 1)
	home, dd := autoTendHome(t, localCfg)
	writeCap(t, filepath.Join(dd, "captures"), "s1", 2)
	code, out, errText := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if code != 0 {
		t.Fatalf("exit %d, %q, %q", code, out, errText)
	}
	if !reflect.DeepEqual(s.calls, []string{"dry ollama/q", "tend ollama/q"}) || s.backend != "api" {
		t.Fatalf("calls %v backend %q", s.calls, s.backend)
	}
	for _, want := range []string{"dry run: 1 group(s) to distil; tending on ollama/q", "tend: created=1 updated=0 skipped=0"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in %q", want, out)
		}
	}
}

func TestAutoTendDryPassWithNothingCallsNoModel(t *testing.T) {
	s := fakeStages(t, 0, 1)
	home, dd := autoTendHome(t, localCfg)
	writeCap(t, filepath.Join(dd, "captures"), "s1", 2)
	code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	if code != 0 || !strings.Contains(out, "dry run: nothing to distil") || !reflect.DeepEqual(s.calls, []string{"dry ollama/q"}) {
		t.Fatalf("exit %d, %q, calls %v", code, out, s.calls)
	}
}

func TestAutoTendForceNeverSpendsPaidClaude(t *testing.T) {
	s := fakeStages(t, 1, 1)
	home, dd := autoTendHome(t, "")
	writeCap(t, filepath.Join(dd, "captures"), "s1", 2)
	code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd, "--force")
	if code != 0 || !strings.Contains(out, "tend waits: no local model is set up") || len(s.calls) != 0 {
		t.Fatalf("exit %d, %q, calls %v", code, out, s.calls)
	}
}

func TestAutoTendSkipDistillConvertsOnly(t *testing.T) {
	s := fakeStages(t, 1, 1)
	home, dd := autoTendHome(t, localCfg)
	writeCap(t, filepath.Join(dd, "captures"), "s1", 2)
	if code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd, "--skip-distill"); code != 0 || len(s.calls) != 0 {
		t.Fatalf("exit %d, %q, calls %v", code, out, s.calls)
	}
}

// The stop counts the journal's successful traces; the fixture's
// captures convert to traces whose count the state file holds.
func TestAutoTendStopsAfterARunThatKeptNothing(t *testing.T) {
	s := fakeStages(t, 1, 0)
	home, dd := autoTendHome(t, localCfg)
	writeCap(t, filepath.Join(dd, "captures"), "s1", 2)
	if code, out, errText := run(t, home, "", "hook", "auto-tend", "--data-dir", dd); code != 0 || len(s.calls) != 2 {
		t.Fatalf("first: exit %d, %q, %q, calls %v", code, out, errText, s.calls)
	}
	n, ok := keptNothingAt(dd)
	if !ok {
		t.Fatal("no state recorded after a run that kept nothing")
	}
	s.calls = nil
	code, out, _ := run(t, home, "", "hook", "auto-tend", "--data-dir", dd, "--min-interval", "0")
	if code != 0 || len(s.calls) != 0 || !strings.Contains(out, "tend skipped: no new traces since a run that kept nothing") {
		t.Fatalf("second: exit %d, %q, calls %v", code, out, s.calls)
	}
	writeCap(t, filepath.Join(dd, "captures"), "s2", 2)
	run(t, home, "", "hook", "auto-tend", "--data-dir", dd, "--min-interval", "0")
	if len(s.calls) != 2 {
		t.Fatalf("after a new trace: calls %v", s.calls)
	}
	if m, _ := keptNothingAt(dd); m != n+1 {
		t.Fatalf("state %d after %d", m, n)
	}
}

func TestAutoTendAKeptRunDoesNotStopTheNext(t *testing.T) {
	s := fakeStages(t, 1, 1)
	home, dd := autoTendHome(t, localCfg)
	writeCap(t, filepath.Join(dd, "captures"), "s1", 2)
	run(t, home, "", "hook", "auto-tend", "--data-dir", dd)
	s.calls = nil
	run(t, home, "", "hook", "auto-tend", "--data-dir", dd, "--min-interval", "0")
	if len(s.calls) != 2 {
		t.Fatalf("calls %v", s.calls)
	}
}

// The real dry pass groups three like traces into one and calls no
// model: the env has no backend and no key, and no store is written. Each
// capture names a transcript with one prompt, its trace's task; a session
// with none would be a placeholder trace, which tend leaves out.
func TestAutoTendRealDryPassCallsNoModel(t *testing.T) {
	home, dd := autoTendHome(t, localCfg)
	for i, sid := range []string{"s0", "s1", "s2"} {
		tr := filepath.Join(home, ".claude", "projects", "p", sid+".jsonl") // read only there (O42)
		if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
			t.Fatal(err)
		}
		row := fmt.Sprintf(`{"type":"user","timestamp":"1970-01-01T00:00:00Z","message":{"content":"list the work folder %d"}}`, i)
		if err := os.WriteFile(tr, []byte(row+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeCapTranscript(t, filepath.Join(dd, "captures"), sid, 2, tr)
	}
	if code, out, errText := run(t, home, "", "hook", "auto-tend", "--data-dir", dd, "--skip-distill"); code != 0 {
		t.Fatalf("exit %d, %q, %q", code, out, errText)
	}
	e := &Env{env: map[string]string{"HOME": home}, home: home}
	n, err := dryPass(e, dd, tendModel{"ollama/q", "", true, "x"})
	if err != nil || n != 1 {
		t.Fatalf("groups %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dd, "pathways.db")); !os.IsNotExist(err) {
		t.Fatalf("the dry pass wrote a store: %v", err)
	}
}

// The state file is written as auto_tend.record_outcome writes it, with
// json.dumps's separators: the garden case "auto-tend paid model not
// local" found the binary writing it compact.
func TestRecordOutcomeWritesThePythonText(t *testing.T) {
	dir := t.TempDir()
	if err := recordOutcome(dir, 4, 0); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, autoTendState))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), "{\"kept_nothing_at\": 4}\n"; got != want {
		t.Fatalf("state %q, want %q", got, want)
	}
	if err := recordOutcome(dir, 4, 1); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(filepath.Join(dir, autoTendState)); string(b) != "{}\n" {
		t.Fatalf("state %q after a run that kept one", b)
	}
}
