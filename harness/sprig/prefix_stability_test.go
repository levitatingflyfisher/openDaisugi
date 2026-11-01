package sprig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeArgsStripsMCPOnDefaultWireToPreventColdPrefixThrash(t *testing.T) {
	args := claudeArgs("claude", "haiku", false, "", nil)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--no-session-persistence",
		"--strict-mcp-config",
		"--mcp-config=" + emptyMCPConfig,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("default claudeArgs missing %q: %v", want, args)
		}
	}
	if !hasPair(args, "--tools", "") {
		t.Fatalf("default claudeArgs missing --tools '': %v", args)
	}
}

func TestStableNeutralDirIsDeterministicAcrossCalls(t *testing.T) {
	base := t.TempDir()
	t.Setenv("TMPDIR", base)
	d1 := stableNeutralDir()
	d2 := stableNeutralDir()
	if d1 != d2 {
		t.Fatalf("neutral dir changed across calls: %q vs %q", d1, d2)
	}
	if strings.Contains(filepath.Base(d1), "opendaisugi-claude-") && !strings.HasPrefix(filepath.Base(d1), "opendaisugi-claude-neutral-") {
		t.Fatalf("expected deterministic neutral dir name, got %q", d1)
	}
	fi, err := os.Lstat(d1)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("neutral dir permissions invalid: fi=%v err=%v", fi, err)
	}
}

func TestStaticPrefixByteStableAcrossDifferentScratchDirsAndPIDs(t *testing.T) {
	// Run 1 and Run 2 simulate two runs with different ephemeral scratch dirs,
	// PIDs, and timestamps. Volatile metadata rides in the tail user turn,
	// leaving the cached static system prefix 100% byte-identical.
	var req1, req2 map[string]any
	m1 := &APIModel{
		Model:     "claude-haiku-4-5",
		Tools:     []string{"read", "bash"},
		System:    apiSystemPromptFor([]string{"read", "bash"}),
		SystemSet: true,
		httpDo:    capture(t, &req1, `{"content":[{"type":"text","text":"ok"}]}`),
	}
	m2 := &APIModel{
		Model:     "claude-haiku-4-5",
		Tools:     []string{"read", "bash"},
		System:    apiSystemPromptFor([]string{"read", "bash"}),
		SystemSet: true,
		httpDo:    capture(t, &req2, `{"content":[{"type":"text","text":"ok"}]}`),
	}

	task1 := AppendVolatileTail("check build", TurnMeta{
		ScratchDir: "/tmp/opendaisugi-claude-aaa111",
		PID:        10421,
		Timestamp:  "2026-11-23T18:00:01Z",
	})
	task2 := AppendVolatileTail("check build", TurnMeta{
		ScratchDir: "/tmp/opendaisugi-claude-zzz999",
		PID:        29876,
		Timestamp:  "2026-11-23T18:05:44Z",
	})

	if _, err := m1.Next([]Message{{Role: "user", Text: task1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Next([]Message{{Role: "user", Text: task2}}); err != nil {
		t.Fatal(err)
	}

	sys1, _ := json.Marshal(req1["system"])
	sys2, _ := json.Marshal(req2["system"])
	tools1, _ := json.Marshal(req1["tools"])
	tools2, _ := json.Marshal(req2["tools"])

	if string(sys1) != string(sys2) {
		t.Fatalf("system prefix drifted across runs:\nrun1=%s\nrun2=%s", sys1, sys2)
	}
	if string(tools1) != string(tools2) {
		t.Fatalf("tools prefix drifted across runs:\nrun1=%s\nrun2=%s", tools1, tools2)
	}
	if HasVolatilePrefix(string(sys1)) {
		t.Fatalf("static system prefix contains volatile path/pid: %s", sys1)
	}

	// Verify the volatile metadata landed in the tail user message.
	msgs1, _ := json.Marshal(req1["messages"])
	msgs2, _ := json.Marshal(req2["messages"])
	if !strings.Contains(string(msgs1), "pid=10421") || !strings.Contains(string(msgs2), "pid=29876") {
		t.Fatalf("volatile tail metadata missing from user turn: %s / %s", msgs1, msgs2)
	}

	// Also verify text-tool prompt prefix (before "Conversation so far:") is byte-identical.
	p1 := formatPromptFor([]Message{{Role: "user", Text: task1}}, []string{"read", "bash"})
	p2 := formatPromptFor([]Message{{Role: "user", Text: task2}}, []string{"read", "bash"})
	prefix1, _, ok1 := strings.Cut(p1, "Conversation so far:")
	prefix2, _, ok2 := strings.Cut(p2, "Conversation so far:")
	if !ok1 || !ok2 || prefix1 != prefix2 || HasVolatilePrefix(prefix1) {
		t.Fatalf("text-tool static prefix drifted or holds volatile data:\np1=%q\np2=%q", prefix1, prefix2)
	}
}
