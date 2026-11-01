package sprig

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daisugi-verify/allotment"
)

// sprig's anthropic wire through a record door: the base URL is the
// door (from --base-url or ANTHROPIC_BASE_URL, as a profile sets it),
// the door passes the turn to the upstream with its key, and the turn
// is in the call record without the key.
func TestSprigsAnthropicTurnThroughARecordDoorIsRecorded(t *testing.T) {
	const key = "sk-ant-api03-fake-0123456789abcdefSPRIG"
	var gotKey, gotPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotPath = r.Header.Get("x-api-key"), r.URL.Path
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-4-5",`+
			`"content":[{"type":"text","text":"Making it."},{"type":"tool_use","id":"t1","name":"write","input":{"path":"a","content":"b"}}],`+
			`"stop_reason":"tool_use","usage":{"input_tokens":40,"output_tokens":12}}`)
	}))
	defer up.Close()
	door, err := allotment.NewRecordDoor("anthropic", up.URL)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "calls")
	door.Recorder = allotment.NewRecorder(dir, nil)
	srv := httptest.NewServer(door)

	m, err := NewAPIModelFor(key, true, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := m.Next([]Message{{Role: "user", Text: "make a file"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Calls) != 1 || msg.Calls[0].Name != "write" {
		t.Fatalf("the turn came back as %+v", msg)
	}
	if gotKey != key || gotPath != "/v1/messages" {
		t.Fatalf("the upstream got key %q on %s", gotKey, gotPath)
	}
	srv.Close()
	door.Recorder.Close()

	raw, err := os.ReadFile(allotment.CallsFile(dir, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), key) {
		t.Fatalf("the record holds the key:\n%s", raw)
	}
	var rec allotment.CallRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("one line of record, got %s: %v", raw, err)
	}
	if rec.Door != "anthropic" || rec.Route != "/v1/messages" || rec.Model != m.Model || rec.Status != 200 ||
		rec.Output != "Making it." || rec.Stop != "tool_use" || *rec.TokensIn != 40 || *rec.TokensOut != 12 {
		t.Fatalf("the record is %+v", rec)
	}
	if len(rec.ToolCalls) != 1 || rec.ToolCalls[0].Name != "write" || !strings.Contains(string(rec.Request), "make a file") {
		t.Fatalf("the record is %+v", rec)
	}
}
