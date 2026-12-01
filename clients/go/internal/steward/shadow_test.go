package steward

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A synthetic Claude Code transcript: Steward receives two lead messages
// (one line holds two blocks), the owner types once, and Steward answers
// each with tool calls in between. No real session log is read.
func syntheticTranscript(t *testing.T) string {
	t.Helper()
	line := func(v map[string]any) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	user := func(uuid string, content any) string {
		return line(map[string]any{"type": "user", "uuid": uuid, "timestamp": "2026-11-18T10:00:00Z",
			"message": map[string]any{"role": "user", "content": content}})
	}
	asst := func(uuid, msgID, text string, in, out int) string {
		return line(map[string]any{"type": "assistant", "uuid": uuid, "timestamp": "2026-11-18T10:00:05Z",
			"message": map[string]any{"id": msgID, "role": "assistant",
				"content": []any{map[string]any{"type": "text", "text": text}},
				"usage":   map[string]int{"input_tokens": in, "output_tokens": out, "cache_read_input_tokens": 1000}}})
	}
	lines := []string{
		user("u1", "<cross-session-message from=\"uds:/run/x.sock\" from-name=\"Worker (Trefoil)\">\nShipped 1a2b3c4, the epub fix.\n</cross-session-message>\n\nThis came from another Claude session"),
		asst("a1", "m1", "Checking the ledger.", 10, 5),
		user("u2", []any{map[string]any{"type": "tool_result", "content": "ok"}}),
		asst("a2", "m1", "Noted 1a2b3c4. Next: the audio.", 10, 5), // same message id: usage counted once
		user("u3", []any{map[string]any{"type": "text", "text": "<cross-session-message from=\"uds:/run/y.sock\">\nlarch here: may I claim the card at 03:00?\n</cross-session-message>\n<cross-session-message from-name=\"alder\">\nThe app build is green.\n</cross-session-message>"}}),
		asst("a3", "m2", "No: \"no --vram-mb claim from 02:00 to 06:00\".", 20, 7),
		user("u4", "owner: what is next?"),
		asst("a4", "m3", "The owner's answer.", 1, 1),
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// S32: each cross-session block in a user turn is one message, with the
// reply that followed it and that reply's tokens.
func TestParseTranscriptFindsCrossSessionMessages(t *testing.T) {
	f, err := os.Open(syntheticTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	msgs, err := ParseTranscript(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("%d messages: %+v", len(msgs), msgs)
	}
	m := msgs[0]
	if m.Sender != "worker-trefoil" || m.Body != "Shipped 1a2b3c4, the epub fix." || m.RequestID != "shadow:u1:0" ||
		m.Reply != "Checking the ledger.\nNoted 1a2b3c4. Next: the audio." || m.ReplyTokens != 1015 {
		t.Fatalf("message 0: %+v", m)
	}
	if msgs[1].Sender != "uds-run-y-sock" || msgs[1].RequestID != "shadow:u3:0" || msgs[2].Sender != "alder" ||
		msgs[2].RequestID != "shadow:u3:1" {
		t.Fatalf("messages 1, 2: %+v", msgs[1:])
	}
	// Two blocks in one turn share the reply; its tokens are counted on the first only.
	if msgs[1].ReplyTokens != 1027 || msgs[2].ReplyTokens != 0 || !strings.Contains(msgs[2].Reply, "02:00") {
		t.Fatalf("shared reply: %+v", msgs[1:])
	}
}

// L13 (S32): shadow never delivers and never writes to Pando; it still
// drafts one file per reply. --dry makes no call at all.
func TestL13ShadowSendsNothing(t *testing.T) {
	path := syntheticTranscript(t)
	dir := t.TempDir()
	mem := &fakeMemory{view: "v", recall: "r"}
	var out bytes.Buffer
	o := ShadowOptions{Transcript: path, Dir: dir, Dry: true, Memory: mem, Caps: DefaultCaps(), Rules: DefaultRules,
		RecallK: 8, Out: &out}
	m := &fakeModel{}
	o.Model = m
	rep, err := Shadow(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Stored != 3 || rep.Ran != 0 || m.calls() != 0 || !strings.Contains(out.String(), "turn") {
		t.Fatalf("dry: %+v, %d calls\n%s", rep, m.calls(), out.String())
	}
	// Again, for real, with a limit of 2: two calls, drafts, nothing sent or added.
	m.answers = []fakeAnswer{
		{text: block(`{"replies": [{"to": "worker-trefoil", "text": "Thanks."}, {"to": "owner", "text": "Epub shipped."}], "ledger": [], "notes": [], "summary": "epub"}`)},
		{text: block(`{"replies": [{"to": "uds-run-y-sock", "text": "No."}], "ledger": [], "notes": [], "summary": "card"}`)},
	}
	o.Dry, o.Limit = false, 2
	out.Reset()
	rep, err = Shadow(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Stored != 0 || rep.Ran != 2 || m.calls() != 2 || mem.nAdds != 0 {
		t.Fatalf("real: %+v, %d calls, %d adds\n%s", rep, m.calls(), mem.nAdds, out.String())
	}
	drafts, _ := filepath.Glob(filepath.Join(dir, "drafts", "*", "*.md"))
	if len(drafts) != 3 {
		t.Fatalf("drafts %v", drafts)
	}
	if !strings.Contains(out.String(), "session 1015 tokens") {
		t.Fatalf("out:\n%s", out.String())
	}
}

// A live shadow takes only the messages that came after it started, so its
// memory is never ahead of the message.
func TestShadowSinceTakesOnlyLaterMessages(t *testing.T) {
	path := syntheticTranscript(t) // every message is at 2026-11-18T10:00:00Z
	run := func(since string) (ShadowReport, error) {
		var out bytes.Buffer
		return Shadow(ctx, ShadowOptions{Transcript: path, Dir: t.TempDir(), Dry: true, Memory: &fakeMemory{},
			Caps: DefaultCaps(), Rules: DefaultRules, RecallK: 8, Out: &out, Since: since})
	}
	if rep, err := run("2026-11-18T10:00:01Z"); err != nil || rep.Stored != 0 || rep.Before != 3 {
		t.Fatalf("after them all: %+v %v", rep, err)
	}
	if rep, err := run("2026-11-18T10:00:00Z"); err != nil || rep.Stored != 3 || rep.Before != 0 {
		t.Fatalf("at their time: %+v %v", rep, err)
	}
	if _, err := run("not a time"); err == nil || !strings.Contains(err.Error(), "--since") {
		t.Fatalf("a bad --since: %v", err)
	}
}
