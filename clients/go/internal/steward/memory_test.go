package steward

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/pando"
)

// S16, S20: the real memory is a Pando R2 store: the summary line goes in
// with pando.Add, and the view and recall read it back.
func TestPandoMemoryAddsAndReadsBack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pando", "work")
	m := PandoMemory{Dir: dir}
	if v, err := m.View(); err != nil || !strings.Contains(v, "no message") {
		t.Fatalf("an empty store's view: %q %v", v, err)
	}
	if err := m.Add("steward:r-1", "told larch the allotment door ships with 1a2b3c4"); err != nil {
		t.Fatal(err)
	}
	if err := m.Add("steward:r-1", "told larch the allotment door ships with 1a2b3c4"); err != nil {
		t.Fatal(err)
	}
	v, err := m.View()
	if err != nil || strings.Count(v, "allotment door ships") != 1 {
		t.Fatalf("view %q %v", v, err)
	}
	r, err := m.Recall("allotment door 1a2b3c4", 8)
	if err != nil || !strings.Contains(r, "allotment door ships") {
		t.Fatalf("recall %q %v", r, err)
	}
}

type noopDeliver struct{}

func (noopDeliver) Deliver(int64, int, string, string) string { return "ok" }

type captureModel struct {
	gotPrompt string
	gotSystem string
	answer    string
}

func (m *captureModel) Call(_ context.Context, c Call) (Answer, error) {
	m.gotSystem = c.System
	m.gotPrompt = c.Prompt
	return Answer{Text: m.answer}, nil
}

// A steward state dir with "pando_branch": "buyer" reads and appends only to
// branches/buyer and never mutates root work or sibling branches.
func TestPandoBranchConfigAndRunnerIsolation(t *testing.T) {
	dataHome := t.TempDir()
	stateDir := t.TempDir()
	rootDir, err := pando.StoreDir(dataHome, "work")
	if err != nil {
		t.Fatal(err)
	}
	if err := pando.Add(ctx, rootDir, "root:1", "root-only-marker-777 baseline entry"); err != nil {
		t.Fatal(err)
	}
	siblingDir, err := pando.EnsureBranch(rootDir, "payments", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pando.Add(ctx, siblingDir, "payments:1", "payments-only-marker-888 sibling entry"); err != nil {
		t.Fatal(err)
	}

	// Reject invalid pando_branch values in config.json.
	for _, bad := range []string{"..", "a..b", "a/b", "../buyer", "BUYER", ".buyer", "-buyer", "buyer branch"} {
		body := `{"pando_branch": "` + bad + `"}`
		if err := os.WriteFile(filepath.Join(stateDir, ConfigName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(stateDir); err == nil {
			t.Fatalf("LoadConfig accepted invalid pando_branch %q", bad)
		}
	}

	// Valid config with pando_branch: "buyer".
	if err := os.WriteFile(filepath.Join(stateDir, ConfigName), []byte(`{"pando_branch": "buyer"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(stateDir)
	if err != nil {
		t.Fatalf("LoadConfig valid branch: %v", err)
	}
	if cfg.PandoBranch != "buyer" {
		t.Fatalf("PandoBranch = %q, want buyer", cfg.PandoBranch)
	}
	mem, err := OpenPandoMemory(dataHome, cfg.PandoStore, cfg.PandoBranch)
	if err != nil {
		t.Fatalf("OpenPandoMemory: %v", err)
	}

	// Pre-populate buyer branch with one message so View and Recall read it back.
	if err := mem.Add("buyer:0", "buyer-initial-marker-111 started sensor sync"); err != nil {
		t.Fatal(err)
	}
	v, err := mem.View()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v, "buyer-initial-marker-111") {
		t.Fatalf("branch view missing buyer message: %q", v)
	}
	if strings.Contains(v, "root-only-marker-777") || strings.Contains(v, "payments-only-marker-888") {
		t.Fatalf("branch view leaked outside branch: %q", v)
	}
	rec, err := mem.Recall("root-only-marker-777", 8)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec, "root-only-marker-777") {
		t.Fatalf("branch recall leaked root store: %q", rec)
	}
	if mem.Has("root-only-marker-777") || !mem.Has("buyer-initial-marker-111") {
		t.Fatalf("Has isolation failed: root=%v buyer=%v", mem.Has("root-only-marker-777"), mem.Has("buyer-initial-marker-111"))
	}

	// Run one full steward event and verify summary lands only in branches/buyer.
	st, err := OpenStore(filepath.Join(stateDir, "steward.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, _, err := st.Send(SourceLead, "buyer", "req-buyer-1", "Check root-only-marker-777 and buyer-initial-marker-111."); err != nil {
		t.Fatal(err)
	}
	cm := &captureModel{answer: "```json\n" + `{"replies": [], "ledger": [], "notes": [], "summary": "buyer-runner-summary-999 logged cleanly"}` + "\n```"}
	r := &Runner{Store: st, Model: cm, Deliver: noopDeliver{}, Memory: mem, Caps: cfg.Caps,
		ViewBytes: cfg.ViewBytes, Rules: cfg.RulesText, RecallK: cfg.RecallK}
	out, err := r.RunOnce(ctx)
	if err != nil || out.Status != StatusDone {
		t.Fatalf("RunOnce: %+v %v", out, err)
	}
	if strings.Contains(cm.gotSystem, "root-only-marker-777") || strings.Contains(cm.gotSystem, "payments-only-marker-888") {
		t.Fatalf("turn system prompt leaked root or sibling branch:\n%s", cm.gotSystem)
	}
	if !strings.Contains(cm.gotSystem, "buyer-initial-marker-111") {
		t.Fatalf("turn system prompt missing buyer branch view:\n%s", cm.gotSystem)
	}

	// Verify branches/buyer has both messages and valid branch.json.
	omiDir := filepath.Join(rootDir, pando.BranchesDir, "buyer")
	if !pando.IsBranch(omiDir) {
		t.Fatalf("expected valid branch.json in %s", omiDir)
	}
	omiChat, err := pando.OpenReadOnly(omiDir)
	if err != nil {
		t.Fatal(err)
	}
	defer omiChat.Close()
	if omiChat.Count() != 2 {
		t.Fatalf("buyer branch count = %d, want 2", omiChat.Count())
	}
	if m1, err := omiChat.Message(1); err != nil || !strings.Contains(m1.Line, "buyer-runner-summary-999") {
		t.Fatalf("buyer message 1 = %+v %v", m1, err)
	}

	// Verify root work store was NEVER mutated (still exactly 1 message).
	rootChat, err := pando.OpenReadOnly(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer rootChat.Close()
	if rootChat.Count() != 1 {
		t.Fatalf("root store was mutated: count = %d, want 1", rootChat.Count())
	}
	if m0, err := rootChat.Message(0); err != nil || !strings.Contains(m0.Line, "root-only-marker-777") {
		t.Fatalf("root message 0 = %+v %v", m0, err)
	}
}
