package willow

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRoomNameRejectsTraversal(t *testing.T) {
	bad := []string{"", ".", "..", "../etc", "a/b", `a\b`, "-dash", ".hidden", "foo..bar", "space name", strings.Repeat("a", 65)}
	for _, name := range bad {
		if _, err := ValidateRoomName(name); err == nil {
			t.Errorf("ValidateRoomName(%q) = nil, want error", name)
		}
	}
	good := []string{"demo", "team-launch", "room_01", "v1.2-beta"}
	for _, name := range good {
		if got, err := ValidateRoomName(name); err != nil || got != name {
			t.Errorf("ValidateRoomName(%q) = (%q, %v), want (%q, nil)", name, got, err, name)
		}
	}
}

func TestHumanAutoSummaryAndBotFailClosed(t *testing.T) {
	root := t.TempDir()
	rdir, err := InitRoom("alpha", root, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom: %v", err)
	}

	ev, err := PostEvent(rdir, PostEventOptions{
		Author:           "alice",
		Text:             "Line one\n\nLine two   with spacing",
		Kind:             "human",
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent human auto-summary: %v", err)
	}
	if got := ev.Payload["summary"]; got != "Line one Line two with spacing" {
		t.Fatalf("auto summary = %q, want %q", got, "Line one Line two with spacing")
	}

	// Long human message truncates auto-summary to <= 240 runes.
	longMsg := strings.Repeat("word ", 100)
	evLong, err := PostEvent(rdir, PostEventOptions{
		Author:           "alice",
		Text:             longMsg,
		Kind:             "human",
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent long human: %v", err)
	}
	if sum, _ := evLong.Payload["summary"].(string); len([]rune(sum)) > MaxSummaryChars || sum == "" {
		t.Fatalf("unexpected truncated summary len=%d (%q)", len([]rune(sum)), sum)
	}

	// bot_reply stays strictly fail-closed on missing summary even when AutoHumanSummary is true.
	_, err = PostEvent(rdir, PostEventOptions{
		Author:           "bot-claude",
		Text:             "Here is a bot reply without summary",
		Kind:             "bot_reply",
		AutoHumanSummary: true,
	})
	if err == nil {
		t.Fatal("expected bot_reply without summary to fail closed")
	}
	if code, _ := ErrorCodeAndHint(err); code != "missing_summary" {
		t.Fatalf("bot_reply error code = %q, want missing_summary", code)
	}

	// bot_reply with valid summary succeeds.
	botEv, err := PostEvent(rdir, PostEventOptions{
		Author:     "bot-claude",
		Text:       "Detailed analysis output",
		Summary:    "Completed analysis",
		HasSummary: true,
		Kind:       "bot_reply",
		Model:      "claude-sonnet",
		ReplyTo:    ev.EventID,
	})
	if err != nil {
		t.Fatalf("PostEvent bot_reply with summary: %v", err)
	}
	if botEv.Kind != "bot_reply" || botEv.Payload["model"] != "claude-sonnet" {
		t.Fatalf("unexpected bot event: %+v", botEv)
	}
}

func TestCompactedBlobViewAndPrefixShow(t *testing.T) {
	root := t.TempDir()
	rdir, err := InitRoom("blobs", root, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom: %v", err)
	}

	largeText := "BLOB_START\n" + strings.Repeat("0123456789abcdef\n", 140) + "BLOB_END"
	ev, err := PostEvent(rdir, PostEventOptions{
		Author:           "alice",
		Text:             largeText,
		Summary:          "Large build log",
		HasSummary:       true,
		Kind:             "human",
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent large blob: %v", err)
	}

	rm, err := LoadRoom(rdir)
	if err != nil {
		t.Fatalf("LoadRoom: %v", err)
	}
	view, err := rm.RenderView(DefaultMaxViewBytes)
	if err != nil {
		t.Fatalf("RenderView: %v", err)
	}
	if len(view.Events) != 1 {
		t.Fatalf("len(view.Events) = %d, want 1", len(view.Events))
	}
	if compacted, _ := view.Events[0].Payload["compacted"].(bool); !compacted {
		t.Fatalf("expected large event (>1024B) to be compacted in view, payload=%v", view.Events[0].Payload)
	}

	// Lookup by 4-char hex prefix returns exact verbatim blob.
	found, err := rm.GetEvent(ev.EventID[:4])
	if err != nil {
		t.Fatalf("GetEvent prefix: %v", err)
	}
	if found.Payload["text"] != largeText {
		t.Fatalf("GetEvent returned truncated or wrong text (len=%d, want %d)", len(eventTextString(found)), len(largeText))
	}
}

func TestTamperedEventRejectedOnLoad(t *testing.T) {
	root := t.TempDir()
	rdir, err := InitRoom("bft", root, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom: %v", err)
	}
	ev, err := PostEvent(rdir, PostEventOptions{
		Author:           "alice",
		Text:             "hello world",
		Kind:             "human",
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent: %v", err)
	}

	// Tamper event payload on disk without changing event_id.
	evPath := filepath.Join(rdir, "events", ev.EventID+".json")
	raw, err := os.ReadFile(evPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(raw, []byte("hello world"), []byte("evil tamper"), 1)
	if err := os.WriteFile(evPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}

	rm, err := LoadRoom(rdir)
	if err != nil {
		t.Fatalf("LoadRoom: %v", err)
	}
	if len(rm.Delivered) != 0 {
		t.Fatalf("expected tampered event to be rejected, delivered=%d", len(rm.Delivered))
	}
	if len(rm.Rejected) != 1 {
		t.Fatalf("expected 1 rejected event, got %d", len(rm.Rejected))
	}
}

func TestAPIJoinAndSyncDirAndHTTP(t *testing.T) {
	remoteDir := filepath.Join(t.TempDir(), "shared-remote")
	localRoot := t.TempDir()

	// Seed a room in remoteDir directly.
	seedRoot := filepath.Dir(remoteDir)
	seedDir, err := InitRoom("team-sync", seedRoot, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom seed: %v", err)
	}
	if _, err := PostEvent(seedDir, PostEventOptions{
		Author:           "bob",
		Text:             "Initial note from remote",
		Summary:          "Remote kickoff",
		HasSummary:       true,
		Kind:             "human",
		AutoHumanSummary: true,
	}); err != nil {
		t.Fatalf("PostEvent seed: %v", err)
	}

	invite, err := BuildInviteURI("team-sync", "dir", seedDir, "", "")
	if err != nil {
		t.Fatalf("BuildInviteURI: %v", err)
	}

	api := &API{RoomsRoot: localRoot}
	mux := http.NewServeMux()
	api.Register(mux, nil, nil)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Join via invite URI.
	joinBody, _ := json.Marshal(map[string]any{"invite_uri": invite})
	resp, err := http.Post(ts.URL+"/api/willow/rooms", "application/json", bytes.NewReader(joinBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST join status = %d, want 200", resp.StatusCode)
	}
	var joinDoc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&joinDoc); err != nil {
		t.Fatal(err)
	}
	if joinDoc["name"] != "team-sync" || joinDoc["event_count"].(float64) != 1 {
		t.Fatalf("unexpected join response: %v", joinDoc)
	}

	// Post locally then sync back to remote.
	postBody, _ := json.Marshal(map[string]any{"author": "alice", "text": "Reply from Canopy"})
	postResp, err := http.Post(ts.URL+"/api/willow/rooms/team-sync/post", "application/json", bytes.NewReader(postBody))
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST message status = %d, want 200", postResp.StatusCode)
	}

	syncResp, err := http.Post(ts.URL+"/api/willow/rooms/team-sync/sync", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	defer syncResp.Body.Close()
	if syncResp.StatusCode != http.StatusOK {
		t.Fatalf("POST sync status = %d, want 200", syncResp.StatusCode)
	}
	var syncDoc map[string]any
	if err := json.NewDecoder(syncResp.Body).Decode(&syncDoc); err != nil {
		t.Fatal(err)
	}
	if syncDoc["pushed_events"].(float64) != 1 || syncDoc["event_count"].(float64) != 2 {
		t.Fatalf("unexpected sync response: %v", syncDoc)
	}
}
