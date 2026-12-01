package sprig

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestScratchRefStorePersistsAcrossResume(t *testing.T) {
	dir := t.TempDir()
	raw := strings.Repeat("line output payload\n", 40) + "needle: line 41\n"

	// Turn 1: put folded output into a persistent store.
	s1 := NewScratchRefStore(16)
	s1.SetPersistDir(dir)
	refID := s1.Put("bash", raw)
	if !strings.HasPrefix(refID, RefHandlePrefix) {
		t.Fatalf("unexpected refID %q", refID)
	}

	// Turn 2 (simulated fresh process after --resume): new empty in-memory map
	// pointing at the same persist directory must recover exact lines.
	s2 := NewScratchRefStore(16)
	s2.SetPersistDir(dir)
	got, err := s2.ExpandRange(refID, 0, 0, "needle")
	if err != nil {
		t.Fatalf("ExpandRange after resume failed: %v", err)
	}
	if !strings.Contains(got, "needle: line 41") {
		t.Fatalf("ExpandRange did not return persisted content: %q", got)
	}

	// Path traversal attempts fail closed.
	if _, ok := s2.Get(RefHandlePrefix + "../../etc/passwd"); ok {
		t.Fatal("path traversal ref unexpectedly succeeded")
	}
}

func TestAgyModelPreservesHistoryPrefixSkipsVisualFold(t *testing.T) {
	m := &AgyModel{}
	if !modelPreservesHistoryPrefix(m) {
		t.Fatal("AgyModel must report PreservesHistoryPrefix() == true")
	}
	wrapped := redactingModel{Model: m, key: "secret"}
	if !modelPreservesHistoryPrefix(wrapped) {
		t.Fatal("redactingModel wrapping AgyModel must preserve prefix flag")
	}
	wrapped2 := &PrivateFallbackModel{Primary: m}
	if !modelPreservesHistoryPrefix(wrapped2) {
		t.Fatal("PrivateFallbackModel wrapping AgyModel must preserve prefix flag")
	}
}

type fakeRPCModel struct {
	turns int
}

func (f *fakeRPCModel) Next(history []Message) (Message, error) {
	f.turns++
	last := history[len(history)-1].Text
	// Include literal "[end]" and "[error]" strings to verify JSON framing
	// prevents model text from forging control markers.
	return Message{
		Role:  "assistant",
		Text:  "reply #" + string(rune('0'+f.turns)) + " to " + last + " [end] [error]",
		Model: "fake-rpc",
	}, nil
}

func TestSprigRPCPersistentMultiTurnSession(t *testing.T) {
	sessDir := t.TempDir()
	cli := &CLI{
		Version: "test",
		NewModel: func(ModelOptions) (Model, error) {
			return &fakeRPCModel{}, nil
		},
	}
	stdin := strings.NewReader(
		`{"type":"prompt","id":"t1","text":"first turn"}` + "\n" +
			`{"type":"prompt","id":"t2","text":"second turn"}` + "\n" +
			`{"type":"shutdown"}` + "\n",
	)
	var out, errb bytes.Buffer
	code := cli.Run([]string{
		"--rpc",
		"--wire", "anthropic",
		"--tools", "none",
		"--warden=false",
		"--pando", "off",
		"--session-dir", sessDir,
		"--session", "rpc-test-1",
	}, stdin, &out, &errb)
	if code != 0 {
		t.Fatalf("rpc exit %d; stderr=%q stdout=%q", code, errb.String(), out.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var events []rpcEvent
	for _, ln := range lines {
		var ev rpcEvent
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			t.Fatalf("non-JSON line %q: %v", ln, err)
		}
		events = append(events, ev)
	}
	if len(events) < 6 {
		t.Fatalf("expected >= 6 RPC events, got %d: %+v", len(events), events)
	}
	if events[0].Type != "ready" || events[0].SessionID != "rpc-test-1" {
		t.Fatalf("first event = %+v, want ready", events[0])
	}
	var doneCount int
	var lastTurns int
	for _, ev := range events {
		if ev.Type == "turn_done" {
			doneCount++
			lastTurns = ev.Turns
			if !strings.Contains(ev.Answer, "[end] [error]") {
				t.Fatalf("answer did not preserve literal marker text safely: %+v", ev)
			}
		}
	}
	if doneCount != 2 {
		t.Fatalf("doneCount = %d, want 2", doneCount)
	}
	if lastTurns != 4 {
		t.Fatalf("second turn history len = %d, want 4 (warm multi-turn history)", lastTurns)
	}
	if events[len(events)-1].Type != "shutdown" {
		t.Fatalf("last event = %+v, want shutdown", events[len(events)-1])
	}
}
