package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/cockpit"
	"github.com/opendaisugi/coppice/internal/willow"
)

// TestWillowAPIEndToEnd verifies all six /api/willow/... endpoints through the
// Canopy HTTP server: listing, create & invite join, bounded 32 KiB view,
// human auto-summary, bot_reply fail-closed summary, compacted blob show by
// >=4-char hex prefix, saved-remote sync, and strict traversal rejection.
func TestWillowAPIEndToEnd(t *testing.T) {
	roomsRoot := t.TempDir()
	srv := cockpit.NewServer(cockpit.ServerConfig{
		Token:           "tok-willow-e2e",
		PollInterval:    time.Hour,
		WillowRoomsRoot: roomsRoot,
		StateDir:        t.TempDir(),
	})
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	call := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var r io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			r = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, ts.URL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer tok-willow-e2e")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var doc map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		return resp.StatusCode, doc
	}

	// 1. Empty room list initially.
	code, listDoc := call(http.MethodGet, "/api/willow/rooms", nil)
	if code != http.StatusOK || listDoc["ok"] != true {
		t.Fatalf("GET /api/willow/rooms = %d %v", code, listDoc)
	}
	if rooms, _ := listDoc["rooms"].([]any); len(rooms) != 0 {
		t.Fatalf("expected 0 initial rooms, got %d", len(rooms))
	}

	// 2. Traversal rejection across create, view, post, show, sync.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/willow/rooms", map[string]any{"name": "../etc/passwd"}},
		{http.MethodGet, "/api/willow/rooms/..%2Fetc/view", nil},
		{http.MethodPost, "/api/willow/rooms/bad..name/post", map[string]any{"author": "a", "text": "hi"}},
		{http.MethodGet, "/api/willow/rooms/..%5Cwin/show/abcd", nil},
		{http.MethodPost, "/api/willow/rooms/bad..name/sync", map[string]any{}},
	} {
		st, doc := call(tc.method, tc.path, tc.body)
		if st != http.StatusBadRequest {
			t.Errorf("%s %s = %d (%v), want 400", tc.method, tc.path, st, doc)
		}
		if doc["code"] != "invalid_room_name" {
			t.Errorf("%s %s code = %v, want invalid_room_name", tc.method, tc.path, doc["code"])
		}
	}

	// 3. Create a room via POST /api/willow/rooms.
	code, created := call(http.MethodPost, "/api/willow/rooms", map[string]any{"name": "design-pavilion"})
	if code != http.StatusOK || created["name"] != "design-pavilion" {
		t.Fatalf("create room = %d %v", code, created)
	}

	// 4. Post a large human message without explicit summary -> auto-derived single-line summary.
	bigText := "Architecture notes:\n" + strings.Repeat("causal-graph-line\n", 110) + "END"
	code, postDoc := call(http.MethodPost, "/api/willow/rooms/design-pavilion/post", map[string]any{
		"author": "alice",
		"text":   bigText,
		"kind":   "human",
	})
	if code != http.StatusOK {
		t.Fatalf("human post = %d %v", code, postDoc)
	}
	evID, _ := postDoc["event_id"].(string)
	if len(evID) != 24 {
		t.Fatalf("expected 24-char event_id, got %q", evID)
	}
	evMap, _ := postDoc["event"].(map[string]any)
	payloadMap, _ := evMap["payload"].(map[string]any)
	autoSum, _ := payloadMap["summary"].(string)
	if autoSum == "" || strings.ContainsAny(autoSum, "\r\n") || len([]rune(autoSum)) > willow.MaxSummaryChars {
		t.Fatalf("invalid auto-derived summary: %q", autoSum)
	}

	// 5. Bot reply without summary fails closed (400 missing_summary).
	code, botErr := call(http.MethodPost, "/api/willow/rooms/design-pavilion/post", map[string]any{
		"author":   "bot-claude",
		"text":     "Model response lacking summary",
		"kind":     "bot_reply",
		"reply_to": evID,
	})
	if code != http.StatusBadRequest || botErr["code"] != "missing_summary" {
		t.Fatalf("bot_reply without summary = %d %v, want 400 missing_summary", code, botErr)
	}

	// 6. Bot reply with explicit summary succeeds and links reply_to causally.
	code, botOK := call(http.MethodPost, "/api/willow/rooms/design-pavilion/post", map[string]any{
		"author":   "bot-claude",
		"text":     "Reviewed architecture notes and confirmed invariants.",
		"kind":     "bot_reply",
		"summary":  "Confirmed causal invariants",
		"model":    "claude-sonnet",
		"reply_to": evID,
	})
	if code != http.StatusOK || botOK["event_count"].(float64) != 2 {
		t.Fatalf("bot_reply with summary = %d %v", code, botOK)
	}

	// 7. GET /api/willow/rooms/{name}/view returns bounded view + compacted metadata + markdown.
	code, viewDoc := call(http.MethodGet, "/api/willow/rooms/design-pavilion/view", nil)
	if code != http.StatusOK {
		t.Fatalf("view = %d %v", code, viewDoc)
	}
	if viewDoc["total_events"].(float64) != 2 {
		t.Fatalf("view total_events = %v, want 2", viewDoc["total_events"])
	}
	compacted, _ := viewDoc["compacted"].(map[string]any)
	if compacted["count"].(float64) != 1 {
		t.Fatalf("expected 1 compacted blob, got %v", compacted)
	}
	if md, _ := viewDoc["markdown"].(string); len(md) == 0 || len(md) > willow.DefaultMaxViewBytes {
		t.Fatalf("markdown length out of bounds: %d", len(md))
	}

	// 8. GET /api/willow/rooms/{name}/show/{event_id} with 4-char hex prefix returns verbatim blob.
	code, showDoc := call(http.MethodGet, "/api/willow/rooms/design-pavilion/show/"+evID[:4], nil)
	if code != http.StatusOK {
		t.Fatalf("show prefix = %d %v", code, showDoc)
	}
	if showDoc["text"] != bigText || showDoc["event_id"] != evID {
		t.Fatalf("show prefix did not return exact verbatim blob")
	}

	// 9. POST /api/willow/rooms/{name}/sync fails cleanly when no remote is saved.
	code, noRemoteDoc := call(http.MethodPost, "/api/willow/rooms/design-pavilion/sync", map[string]any{})
	if code != http.StatusBadRequest || noRemoteDoc["code"] != "no_remote" {
		t.Fatalf("sync without remote = %d %v, want 400 no_remote", code, noRemoteDoc)
	}

	// 10. Join via willow://dir invite URI + bidirectional sync via POST /api/willow/rooms/{name}/sync.
	remoteSeedRoot := t.TempDir()
	remoteSeedDir, err := willow.InitRoom("joined-room", remoteSeedRoot, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := willow.PostEvent(remoteSeedDir, willow.PostEventOptions{
		Author:           "carol",
		Text:             "Remote event ready for Canopy",
		Summary:          "Remote event",
		HasSummary:       true,
		Kind:             "human",
		AutoHumanSummary: true,
	}); err != nil {
		t.Fatal(err)
	}
	inviteURI, err := willow.BuildInviteURI("joined-room", "dir", remoteSeedDir, "", "")
	if err != nil {
		t.Fatal(err)
	}

	code, joinDoc := call(http.MethodPost, "/api/willow/rooms", map[string]any{"invite_uri": inviteURI})
	if code != http.StatusOK || joinDoc["name"] != "joined-room" || joinDoc["event_count"].(float64) != 1 || joinDoc["has_remote"] != true {
		t.Fatalf("join room = %d %v", code, joinDoc)
	}

	// Add a second event remotely and pull via POST /api/willow/rooms/joined-room/sync.
	if _, err := willow.PostEvent(remoteSeedDir, willow.PostEventOptions{
		Author:           "dave",
		Text:             "Second remote update",
		Summary:          "Second update",
		HasSummary:       true,
		Kind:             "human",
		AutoHumanSummary: true,
	}); err != nil {
		t.Fatal(err)
	}
	code, syncDoc := call(http.MethodPost, "/api/willow/rooms/joined-room/sync", map[string]any{})
	if code != http.StatusOK || syncDoc["pulled_events"].(float64) != 1 || syncDoc["event_count"].(float64) != 2 {
		t.Fatalf("sync joined-room = %d %v", code, syncDoc)
	}

	// 11. Room listing returns both rooms with accurate metadata.
	code, finalList := call(http.MethodGet, "/api/willow/rooms", nil)
	if code != http.StatusOK {
		t.Fatalf("final list = %d %v", code, finalList)
	}
	finalRooms, _ := finalList["rooms"].([]any)
	if len(finalRooms) != 2 {
		t.Fatalf("expected 2 listed rooms, got %d (%v)", len(finalRooms), finalRooms)
	}
	_ = filepath.Join(roomsRoot, "joined-room")
}
