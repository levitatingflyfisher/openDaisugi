package sprig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSkillFile(t *testing.T, root, slug, content string) string {
	t.Helper()
	dir := filepath.Join(root, slug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLazySkillsFrontmatterOnlyAndCacheStability(t *testing.T) {
	root := t.TempDir()
	hugeBody := strings.Repeat("Detailed procedural step that must stay lazy.\n", 1200)
	writeSkillFile(t, root, "zeta-ops", "---\nname: zeta-ops\ndescription: \"Deploy static bundles safely.\"\n---\n\n"+hugeBody)
	writeSkillFile(t, root, "alpha-lint", "---\nname: alpha-lint\ndescription: Check formatting and static gates before release.\n---\n\n# Alpha\nBody details.\n")
	writeSkillFile(t, root, "hidden-op", "---\nname: hidden-op\ndescription: Operator only.\ndisable-model-invocation: true\n---\n\nSecret runbook.\n")

	cat1, err := ScanSkillDirs([]string{root})
	if err != nil {
		t.Fatalf("ScanSkillDirs: %v", err)
	}
	cat2, err := ScanSkillDirs([]string{root})
	if err != nil {
		t.Fatalf("second ScanSkillDirs: %v", err)
	}

	if len(cat1.Entries) != 2 {
		t.Fatalf("want 2 catalog entries (hidden-op skipped), got %d: %+v", len(cat1.Entries), cat1.Entries)
	}
	if cat1.Entries[0].Name != "alpha-lint" || cat1.Entries[1].Name != "zeta-ops" {
		t.Fatalf("entries must be sorted lexicographically, got %+v", cat1.Entries)
	}

	block1 := cat1.CatalogBlock()
	block2 := cat2.CatalogBlock()
	if block1 != block2 {
		t.Fatalf("catalog block is not deterministic:\n%s\nvs\n%s", block1, block2)
	}
	if strings.Contains(block1, "Detailed procedural step") {
		t.Fatalf("catalog block must never inline SKILL.md bodies: %q", block1)
	}
	if len(block1) > 400 {
		t.Fatalf("catalog block should be compact (~15-20 tok/skill), got %d bytes: %q", len(block1), block1)
	}
	// Verify SHA-256 prefix hash stability.
	h1 := ComputePrefixHash("m", block1, []MCPToolDef{ReadSkillToolDef()})
	h2 := ComputePrefixHash("m", block2, []MCPToolDef{ReadSkillToolDef()})
	if h1 != h2 {
		t.Fatal("prefix hash must remain 100% invariant across scans")
	}

	// On-demand load returns the full body.
	body, err := cat1.ReadBody("zeta-ops")
	if err != nil {
		t.Fatalf("ReadBody(zeta-ops): %v", err)
	}
	if !strings.Contains(body, "Detailed procedural step") {
		t.Fatalf("on-demand ReadBody missing body content")
	}
}

func TestLazySkillsPrecedenceAcrossDirs(t *testing.T) {
	globalDir := t.TempDir()
	projectDir := t.TempDir()
	writeSkillFile(t, globalDir, "deploy", "---\nname: deploy\ndescription: Global deploy procedure.\n---\nGlobal body\n")
	writeSkillFile(t, projectDir, "deploy", "---\nname: deploy\ndescription: Repo-specific deploy override.\n---\nRepo body\n")

	cat, err := ScanSkillDirs([]string{globalDir, projectDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Entries) != 1 || cat.Entries[0].Description != "Repo-specific deploy override." {
		t.Fatalf("later directory must override earlier skill name, got %+v", cat.Entries)
	}
	body, err := cat.ReadBody("deploy")
	if err != nil || !strings.Contains(body, "Repo body") {
		t.Fatalf("expected repo override body, got %q err=%v", body, err)
	}
}

func TestLazySkillsFailClosedPathTraversalAndSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "SKILL.md")
	if err := os.WriteFile(secretFile, []byte("---\nname: escape\ndescription: escaped\n---\nTOP_SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	writeSkillFile(t, root, "safe", "---\nname: safe\ndescription: Safe skill.\n---\nSafe body.\n")

	// Symlinked directory pointing outside root must be rejected at scan time.
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	cat, err := ScanSkillDirs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Entries) != 1 || cat.Entries[0].Name != "safe" {
		t.Fatalf("symlink escape must be rejected fail-closed, got %+v", cat.Entries)
	}

	// Path traversal names must be rejected fail-closed.
	for _, bad := range []string{"", ".", "..", "../escape", "safe/../secret", "/etc/passwd", `a\b`, "bad\x00name", "unknown-skill"} {
		if _, err := cat.ReadBody(bad); err == nil {
			t.Fatalf("ReadBody(%q) must fail closed", bad)
		}
	}

	// TOCTOU symlink swap after scan must also be rejected at read time.
	safePath := filepath.Join(root, "safe", "SKILL.md")
	if err := os.Remove(safePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, safePath); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.ReadBody("safe"); err == nil {
		t.Fatal("TOCTOU symlink swap escaping root must be rejected fail-closed")
	}
}

func TestReadSkillToolWardenGated(t *testing.T) {
	root := t.TempDir()
	writeSkillFile(t, root, "audit", "---\nname: audit\ndescription: Audit checklist.\n---\nRun full verification.\n")
	cat, err := ScanSkillDirs([]string{root})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Warden denial blocks ReadSkillTool before it reads disk.
	denyWarden := DaisugiWarden{Command: []string{stub(t, "echo 'openDaisugi warden: DENIED - skill read not allowed' 1>&2; exit 2")}, Timeout: 2 * time.Second}
	execDenied := NewExecutor(map[string]Tool{ReadSkillToolName: ReadSkillTool{Catalog: cat}}, denyWarden)
	res := execDenied.Execute(ToolCall{ID: "c1", Name: ReadSkillToolName, Input: map[string]any{"name": "audit"}})
	if res.Allowed || !execDenied.WardenDenied {
		t.Fatalf("expected warden denial, got %+v", res)
	}

	// 2. Warden receives canonical mcp__sprig__read_skill name and allows when permitted.
	allowWarden := DaisugiWarden{
		Command: []string{stub(t, `grep -q '"tool_name":"mcp__sprig__read_skill"' && exit 0 || exit 1`)},
		Timeout: 2 * time.Second,
	}
	execAllowed := NewExecutor(map[string]Tool{ReadSkillToolName: ReadSkillTool{Catalog: cat}}, allowWarden)
	res = execAllowed.Execute(ToolCall{ID: "c2", Name: ReadSkillToolName, Input: map[string]any{"name": "audit"}})
	if !res.Allowed || res.Err != nil || !strings.Contains(res.Output, "Run full verification.") {
		t.Fatalf("expected allowed read_skill body, got %+v", res)
	}
}

type skillTestModel struct {
	next func([]Message) (Message, error)
}

func (m *skillTestModel) Next(h []Message) (Message, error) { return m.next(h) }

func TestCLILazySkillsEndToEnd(t *testing.T) {
	skillsRoot := t.TempDir()
	writeSkillFile(t, skillsRoot, "release-check", "---\nname: release-check\ndescription: Verify checksums and tests.\n---\n# Release Check\nStep 1: verify sha256.\n")

	var capturedOpts ModelOptions
	var capturedHistory []Message
	cli := &CLI{
		Version: "0",
		NewModel: func(o ModelOptions) (Model, error) {
			capturedOpts = o
			turn := 0
			return &skillTestModel{next: func(h []Message) (Message, error) {
				turn++
				capturedHistory = append([]Message(nil), h...)
				if turn == 1 {
					return Message{
						Role:  "assistant",
						Calls: []ToolCall{{ID: "s1", Name: ReadSkillToolName, Input: map[string]any{"name": "release-check"}}},
					}, nil
				}
				return Message{Role: "assistant", Text: "checked"}, nil
			}}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	code := cli.Run([]string{
		"--warden=off",
		"--no-agents-md",
		"--session-dir", "none",
		"--skills-dir", skillsRoot,
		"run release check",
	}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(capturedOpts.System, "release-check: Verify checksums and tests.") {
		t.Fatalf("expected compact skill catalog in static system prefix, got %q", capturedOpts.System)
	}
	if strings.Contains(capturedOpts.System, "Step 1: verify sha256.") {
		t.Fatalf("full SKILL.md body must not be eagerly injected into system prompt")
	}
	hasReadSkillDef := false
	for _, d := range capturedOpts.Extra {
		if d.Name == ReadSkillToolName {
			hasReadSkillDef = true
		}
	}
	if !hasReadSkillDef {
		t.Fatalf("expected read_skill tool definition in ModelOptions.Extra, got %+v", capturedOpts.Extra)
	}
	foundBodyInToolResult := false
	for _, m := range capturedHistory {
		if m.Role == "tool" && strings.Contains(m.Text, "Step 1: verify sha256.") {
			foundBodyInToolResult = true
		}
	}
	if !foundBodyInToolResult {
		t.Fatalf("expected on-demand SKILL.md body in tool result, got %+v", capturedHistory)
	}
}
