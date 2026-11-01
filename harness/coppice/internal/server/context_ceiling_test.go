//go:build unix

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/config"
	"github.com/opendaisugi/coppice/internal/proto"
)

type ceilingSyncBuf struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *ceilingSyncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *ceilingSyncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestCoppiceContextCeilingWarnsAt80PercentAndRefusesWithHandoffAt100Percent(t *testing.T) {
	s := newFactsServer(t)
	if got := s.contextCeiling(); got != 150_000 || config.DefaultContextCeiling != 150_000 {
		t.Fatalf("default context ceiling = %d, want 150000", got)
	}

	// Subscribe a client to context_ceiling events.
	var evBuf ceilingSyncBuf
	sub := newClient(&evBuf)
	defer sub.Drop()
	sub.mu.Lock()
	sub.Subs["context_ceiling"] = true
	sub.SubPanes["*"] = true
	sub.mu.Unlock()
	s.mu.Lock()
	s.clients[sub] = true
	s.mu.Unlock()

	paneID := "w1:p1"
	rec, ok := s.tree.Pane(paneID)
	if !ok {
		t.Fatalf("missing pane %s", paneID)
	}

	// Write a Claude transcript file at 80% of 150,000 (120,000 context tokens).
	trDir := filepath.Join(s.getenv("CLAUDE_CONFIG_DIR"), "projects", "test")
	if err := os.MkdirAll(trDir, 0o700); err != nil {
		t.Fatal(err)
	}
	trPath := filepath.Join(trDir, "sess1.jsonl")
	line1 := `{"type":"user","timestamp":"2026-11-23T18:00:00Z","cwd":` + quoteJSON(rec.Cwd) + `,"message":{"role":"user","content":"check status"}}` + "\n"
	line2 := `{"type":"assistant","timestamp":"2026-11-23T18:00:05Z","cwd":` + quoteJSON(rec.Cwd) + `,"message":{"id":"m1","model":"claude-sonnet-5-5","content":[{"type":"text","text":"checked"}],"usage":{"input_tokens":2000,"cache_read_input_tokens":117000,"cache_creation_input_tokens":1000,"output_tokens":300}}}` + "\n"
	if err := os.WriteFile(trPath, []byte(line1+line2), 0o600); err != nil {
		t.Fatal(err)
	}

	// Register the transcript on paneFacts directly (unit test of polling + ceiling).
	pf := s.factsFor(paneID, true)
	pf.mu.Lock()
	_ = pf.use(trPath, kindClaude, s.openTranscript)
	pf.mu.Unlock()

	v := s.viewFacts(rec)
	if v.contextTokens != 120_000 || v.contextStatus != "warn" {
		t.Fatalf("at 80%%: contextTokens=%d status=%q, want 120000 warn", v.contextTokens, v.contextStatus)
	}

	// Prompt at 80% is still allowed (not refused by ceiling).
	if why := s.contextCeilingRefusal(paneID, "continue working"); why != "" {
		t.Fatalf("80%% should warn, not refuse: %q", why)
	}

	// Append a turn that hits 100% (152,000 context tokens).
	line3 := `{"type":"assistant","timestamp":"2026-11-23T18:01:00Z","cwd":` + quoteJSON(rec.Cwd) + `,"message":{"id":"m2","model":"claude-sonnet-5-5","content":[{"type":"text","text":"done step 2"}],"usage":{"input_tokens":2000,"cache_read_input_tokens":149000,"cache_creation_input_tokens":1000,"output_tokens":400}}}` + "\n"
	f, err := os.OpenFile(trPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(line3)
	_ = f.Close()

	v2 := s.viewFacts(rec)
	if v2.contextTokens != 152_000 || v2.contextStatus != "exceeded" {
		t.Fatalf("at 100%%: contextTokens=%d status=%q, want 152000 exceeded", v2.contextTokens, v2.contextStatus)
	}
	if v2.handoffPath == "" {
		t.Fatal("expected handoff file to be written at 100% ceiling")
	}
	hb, err := os.ReadFile(v2.handoffPath)
	if err != nil || !strings.Contains(string(hb), "check status") {
		t.Fatalf("handoff file unreadable or missing brief: err=%v body=%q", err, string(hb))
	}

	// Verify pane.list surfaces context_tokens, context_ceiling, context_status, and context_handoff.
	row := listRow(t, s, paneID)
	if row["context_status"] != "exceeded" || row["context_handoff"] != v2.handoffPath {
		t.Fatalf("pane.list missing ceiling telemetry: %+v", row)
	}

	// Ordinary agent.prompt MUST be refused cleanly at 100%.
	resp := s.handleAgentPrompt(newClient(ioDiscard{}), request("p1", "agent.prompt", map[string]any{
		"pane": paneID, "text": "do one more big refactor",
	}))
	if resp.OK || resp.Error == nil || resp.Error.Code != proto.ErrBadRequest || !strings.Contains(resp.Error.Message, "context ceiling reached") {
		t.Fatalf("expected clean context ceiling refusal, got %+v", resp)
	}

	// /clear is allowed through and resets the ceiling latch.
	if why := s.contextCeilingRefusal(paneID, "/clear"); why != "" {
		t.Fatalf("/clear must be allowed past ceiling, got refusal %q", why)
	}

	// Verify both warning and ceiling notes were posted.
	s.notesMu.Lock()
	var noteTexts []string
	for _, n := range s.notes {
		noteTexts = append(noteTexts, n.Text)
	}
	s.notesMu.Unlock()
	allNotes := strings.Join(noteTexts, "\n")
	if !strings.Contains(allNotes, "Context warning:") || !strings.Contains(allNotes, "Context ceiling reached:") {
		t.Fatalf("expected warning + ceiling floor notes, got:\n%s", allNotes)
	}

	// Give client pump a moment to flush events and verify both structured events arrived.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(evBuf.String(), `"kind":"ceiling"`) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(evBuf.String(), `"kind":"warning"`) || !strings.Contains(evBuf.String(), `"kind":"ceiling"`) {
		t.Fatalf("missing structured context_ceiling events: %q", evBuf.String())
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }
