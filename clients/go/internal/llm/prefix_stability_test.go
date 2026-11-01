package llm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStableNeutralDirIsByteIdenticalAcrossRuns(t *testing.T) {
	base := t.TempDir()
	d1, err := StableNeutralDir(base)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := StableNeutralDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 {
		t.Fatalf("neutral dir must be deterministic across calls: %q vs %q", d1, d2)
	}
	if !strings.HasPrefix(filepath.Base(d1), "opendaisugi-claude-neutral-") {
		t.Fatalf("expected deterministic neutral dir name, got %q", d1)
	}
	fi, err := os.Lstat(d1)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 dir, got fi=%v err=%v", fi, err)
	}
}

func TestOneShotClaudeStripsColdPrefixMCPAndToolsAndUsesStableCwd(t *testing.T) {
	d := t.TempDir()
	rec := filepath.Join(d, "rec")
	bin := filepath.Join(d, "claude")
	script := "#!/bin/sh\n" +
		"echo \"cwd=$(pwd)\" > " + rec + "\n" +
		"echo \"args=$*\" >> " + rec + "\n" +
		"echo \"skip=$DAISUGI_PANDO_SKIP\" >> " + rec + "\n" +
		"echo '{\"type\":\"result\",\"is_error\":false,\"result\":\"ok\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	tmpBase := t.TempDir()
	c1 := New(Env{
		Getenv:   func(string) (string, bool) { return "", false },
		Home:     d,
		LookPath: func(string) (string, error) { return bin, nil },
	})
	c1.TempDir = tmpBase
	if _, err := c1.Sync("hello", "haiku", 10); err != nil {
		t.Fatal(err)
	}
	run1, _ := os.ReadFile(rec)

	c2 := New(Env{
		Getenv:   func(string) (string, bool) { return "", false },
		Home:     d,
		LookPath: func(string) (string, error) { return bin, nil },
	})
	c2.TempDir = tmpBase
	if _, err := c2.Sync("hello", "haiku", 10); err != nil {
		t.Fatal(err)
	}
	run2, _ := os.ReadFile(rec)

	if string(run1) != string(run2) {
		t.Fatalf("two one-shot claude calls produced different cwd/args:\nrun1=%s\nrun2=%s", run1, run2)
	}
	text := string(run1)
	for _, want := range []string{
		"--no-session-persistence",
		"--strict-mcp-config",
		`--mcp-config={"mcpServers":{}}`,
		"skip=1",
		"opendaisugi-claude-neutral-",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("one-shot claude invocation missing %q:\n%s", want, text)
		}
	}
}
