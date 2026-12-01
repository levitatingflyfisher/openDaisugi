package sprig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAgentsMDHierarchyPrecedence(t *testing.T) {
	home := t.TempDir()
	globalDir := filepath.Join(home, ".opendaisugi")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalDir, "AGENTS.md"), []byte("Rule 1: Global baseline."), 0o644); err != nil {
		t.Fatal(err)
	}

	repoRoot := filepath.Join(t.TempDir(), "repo")
	subDir := filepath.Join(repoRoot, "services", "billing")
	if err := os.MkdirAll(filepath.Join(repoRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "AGENTS.md"), []byte("Rule 2: Repo standard."), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "services", "AGENTS.md"), []byte("Rule 3: Services layer."), 0o644); err != nil {
		t.Fatal(err)
	}
	// Same-dir override must replace AGENTS.md in billing.
	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte("Should be replaced by override."), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.override.md"), []byte("Rule 4: Billing local override."), 0o644); err != nil {
		t.Fatal(err)
	}

	files := LoadAgentsMD(AgentsMDOptions{
		Cwd:    subDir,
		Home:   home,
		Getenv: func(string) string { return "" },
	})
	if len(files) != 4 {
		t.Fatalf("expected 4 files in precedence order, got %d: %+v", len(files), files)
	}
	if files[0].Scope != "global" || files[1].Scope != "repo" || files[2].Label != "services/AGENTS.md" || files[3].Label != "services/billing/AGENTS.override.md" {
		t.Fatalf("unexpected file order/labels: %+v", files)
	}

	block := FormatAgentsMD(files)
	idx1 := strings.Index(block, "Rule 1: Global baseline.")
	idx2 := strings.Index(block, "Rule 2: Repo standard.")
	idx3 := strings.Index(block, "Rule 3: Services layer.")
	idx4 := strings.Index(block, "Rule 4: Billing local override.")
	if !(idx1 >= 0 && idx1 < idx2 && idx2 < idx3 && idx3 < idx4) {
		t.Fatalf("expected strict global -> repo -> parent -> cwd ordering:\n%s", block)
	}
	if strings.Contains(block, "Should be replaced by override.") {
		t.Fatalf("AGENTS.override.md must replace AGENTS.md in the same dir:\n%s", block)
	}

	// Deterministic cache-stable formatting.
	block2 := FormatAgentsMD(LoadAgentsMD(AgentsMDOptions{
		Cwd:    subDir,
		Home:   home,
		Getenv: func(string) string { return "" },
	}))
	if block != block2 {
		t.Fatal("FormatAgentsMD must be byte-for-byte deterministic")
	}
	if ComputePrefixHash("m", block, nil) != ComputePrefixHash("m", block2, nil) {
		t.Fatal("prefix hash must remain 100% cache-stable")
	}
}

func TestLoadAgentsMDDeduplicatesWhenGlobalEqualsRepoEqualsCwd(t *testing.T) {
	shared := t.TempDir()
	if err := os.MkdirAll(filepath.Join(shared, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "AGENTS.md"), []byte("Single shared instruction."), 0o644); err != nil {
		t.Fatal(err)
	}

	files := LoadAgentsMD(AgentsMDOptions{
		Cwd:  shared,
		Home: shared,
		Getenv: func(k string) string {
			if k == DataDirVar {
				return shared
			}
			return ""
		},
	})
	if len(files) != 1 {
		t.Fatalf("expected deduplication to 1 file when global == repo == cwd, got %d: %+v", len(files), files)
	}
}

func TestLoadAgentsMDBoundedByteBudget(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte(strings.Repeat("A", 500)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "AGENTS.md"), []byte(strings.Repeat("B", 500)), 0o644); err != nil {
		t.Fatal(err)
	}

	files := LoadAgentsMD(AgentsMDOptions{
		Cwd:             sub,
		Home:            t.TempDir(),
		Getenv:          func(string) string { return "" },
		PerFileMaxBytes: 120,
		TotalMaxBytes:   180,
	})
	if len(files) != 2 {
		t.Fatalf("expected 2 bounded files, got %d", len(files))
	}
	if len(files[0].Content) != 120 || !files[0].Truncated {
		t.Fatalf("first file should cap at 120 bytes, got len=%d trunc=%v", len(files[0].Content), files[0].Truncated)
	}
	if len(files[1].Content) != 60 || !files[1].Truncated {
		t.Fatalf("second file should cap at remaining 60 bytes, got len=%d trunc=%v", len(files[1].Content), files[1].Truncated)
	}
	block := FormatAgentsMD(files)
	if !strings.Contains(block, "[truncated]") {
		t.Fatalf("expected deterministic [truncated] marker in formatted block:\n%s", block)
	}
}

func TestCLIAgentsMDDefaultAndOptOutFlag(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("ALWAYS_USE_DETERMINISTIC_TESTS"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(DataDirVar, t.TempDir())

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	// Default run loads AGENTS.md into the static system prefix.
	var seenDefault ModelOptions
	cliDefault := &CLI{
		Version: "0",
		NewModel: func(o ModelOptions) (Model, error) {
			seenDefault = o
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "ok"}}}, nil
		},
	}
	var out1, err1 bytes.Buffer
	if code := cliDefault.Run([]string{"--warden=off", "--session-dir", "none", "hi"}, strings.NewReader(""), &out1, &err1); code != 0 {
		t.Fatalf("default run exit=%d stderr=%s", code, err1.String())
	}
	if !seenDefault.SystemSet || !strings.Contains(seenDefault.System, "ALWAYS_USE_DETERMINISTIC_TESTS") {
		t.Fatalf("expected AGENTS.md injected by default, got SystemSet=%v System=%q", seenDefault.SystemSet, seenDefault.System)
	}

	// --no-agents-md opts out cleanly.
	var seenOptOut ModelOptions
	cliOptOut := &CLI{
		Version: "0",
		NewModel: func(o ModelOptions) (Model, error) {
			seenOptOut = o
			return &scriptModel{turns: []Message{{Role: "assistant", Text: "ok"}}}, nil
		},
	}
	var out2, err2 bytes.Buffer
	if code := cliOptOut.Run([]string{"--warden=off", "--session-dir", "none", "--no-agents-md", "hi"}, strings.NewReader(""), &out2, &err2); code != 0 {
		t.Fatalf("opt-out run exit=%d stderr=%s", code, err2.String())
	}
	if strings.Contains(seenOptOut.System, "ALWAYS_USE_DETERMINISTIC_TESTS") {
		t.Fatalf("--no-agents-md must skip AGENTS.md injection, got %q", seenOptOut.System)
	}
}
