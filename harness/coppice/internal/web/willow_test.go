package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/willow"
)

func TestWebWillowEndpointsLifecycleAndGuards(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	roomsRoot := t.TempDir()
	ts, _, tok := newTestServer(t, Options{
		Dial:            d,
		Warden:          AskChannel{Root: t.TempDir()},
		WillowRoomsRoot: roomsRoot,
	})

	doReq := func(method, path string, body any, token string, origin string) *http.Response {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Sandboxed view frame (Origin: null) is refused even with a valid token.
	resp := doReq(http.MethodGet, "/api/willow/rooms", nil, tok, "null")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Origin: null returned %d, want 403", resp.StatusCode)
	}

	// Traversal rejected.
	resp = doReq(http.MethodGet, "/api/willow/rooms/..%2Fsecret/view", nil, tok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("traversal returned %d, want 400", resp.StatusCode)
	}

	// Create room.
	resp = doReq(http.MethodPost, "/api/willow/rooms", map[string]any{"name": "floor-room"}, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create returned %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	// Post human message (auto-summary) with large blob > 1024B.
	blob := "HEADER\n" + strings.Repeat("payload-line\n", 120) + "TAIL"
	resp = doReq(http.MethodPost, "/api/willow/rooms/floor-room/post", map[string]any{
		"author": "alice",
		"text":   blob,
	}, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post human returned %d, want 200", resp.StatusCode)
	}
	var postRes map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&postRes)
	resp.Body.Close()
	eid, _ := postRes["event_id"].(string)
	if len(eid) != 24 {
		t.Fatalf("expected 24-hex event_id, got %q", eid)
	}

	// Bot reply missing summary fails closed.
	resp = doReq(http.MethodPost, "/api/willow/rooms/floor-room/post", map[string]any{
		"author": "bot-1",
		"text":   "no summary",
		"kind":   "bot_reply",
	}, tok, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bot_reply without summary returned %d, want 400", resp.StatusCode)
	}

	// View & prefix show.
	resp = doReq(http.MethodGet, "/api/willow/rooms/floor-room/view", nil, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("view returned %d, want 200", resp.StatusCode)
	}
	var viewRes map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&viewRes)
	resp.Body.Close()
	if md, _ := viewRes["markdown"].(string); !strings.Contains(md, "floor-room") {
		t.Fatalf("missing markdown in view: %v", viewRes)
	}

	resp = doReq(http.MethodGet, "/api/willow/rooms/floor-room/show/"+eid[:6], nil, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("show returned %d, want 200", resp.StatusCode)
	}
	var showRes map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&showRes)
	resp.Body.Close()
	if showRes["text"] != blob {
		t.Fatalf("show text mismatch")
	}

	// Sync with saved dir remote.
	remoteDir := filepath.Join(t.TempDir(), "remote-floor")
	if _, err := willow.SaveRoomRemote(filepath.Join(roomsRoot, "floor-room"), "dir", remoteDir, "", ""); err != nil {
		t.Fatalf("SaveRoomRemote: %v", err)
	}
	resp = doReq(http.MethodPost, "/api/willow/rooms/floor-room/sync", map[string]any{}, tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync returned %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestWebWillowMultiRootDiscoveryAndOperations(t *testing.T) {
	_, d := newFakeServer(t, echoOK)

	tmpHome := t.TempDir()
	xdgDir := filepath.Join(tmpHome, "xdg")
	odRooms := filepath.Join(xdgDir, "opendaisugi", "rooms")
	pandoData := filepath.Join(tmpHome, "pando-data")
	pandoRooms := filepath.Join(pandoData, "rooms")

	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_DATA_HOME", xdgDir)
	t.Setenv("PANDO_DATA_DIR", pandoData)
	t.Setenv("OPENDAISUGI_HOME", "")
	t.Setenv("DAISUGI_DATA_DIR", "")
	t.Setenv("COPPICE_DAISUGI_DATA_DIR", "")

	// Seed one room in opendaisugi/rooms and one room in pando/rooms, plus a
	// duplicate room name in both roots to verify first-match deduplication.
	odDir, err := willow.InitRoom("od-room", odRooms, nil, nil, tmpHome)
	if err != nil {
		t.Fatalf("InitRoom od-room: %v", err)
	}
	if _, err := willow.PostEvent(odDir, willow.PostEventOptions{
		Author:           "alice",
		Text:             "hello from opendaisugi",
		Kind:             "human",
		AutoHumanSummary: true,
	}); err != nil {
		t.Fatalf("PostEvent od-room: %v", err)
	}

	pandoDir, err := willow.InitRoom("pando-room", pandoRooms, nil, nil, tmpHome)
	if err != nil {
		t.Fatalf("InitRoom pando-room: %v", err)
	}
	pandoEv, err := willow.PostEvent(pandoDir, willow.PostEventOptions{
		Author:           "bob",
		Text:             "hello from standalone pando willow",
		Kind:             "human",
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent pando-room: %v", err)
	}

	dupOD, err := willow.InitRoom("shared-dup", odRooms, nil, nil, tmpHome)
	if err != nil {
		t.Fatalf("InitRoom shared-dup (od): %v", err)
	}
	if _, err := willow.PostEvent(dupOD, willow.PostEventOptions{
		Author:           "primary",
		Text:             "primary summary wins",
		Kind:             "human",
		AutoHumanSummary: true,
	}); err != nil {
		t.Fatalf("PostEvent shared-dup (od): %v", err)
	}
	dupPando, err := willow.InitRoom("shared-dup", pandoRooms, nil, nil, tmpHome)
	if err != nil {
		t.Fatalf("InitRoom shared-dup (pando): %v", err)
	}
	if _, err := willow.PostEvent(dupPando, willow.PostEventOptions{
		Author:           "secondary",
		Text:             "secondary summary should lose",
		Kind:             "human",
		AutoHumanSummary: true,
	}); err != nil {
		t.Fatalf("PostEvent shared-dup (pando): %v", err)
	}

	// Do NOT set WillowRoomsRoot so multi-root discovery runs.
	ts, _, tok := newTestServer(t, Options{
		Dial:   d,
		Warden: AskChannel{Root: t.TempDir()},
	})

	doReq := func(method, path string, body any) *http.Response {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. GET /api/state includes rooms from both opendaisugi/rooms and pando/rooms.
	resp := doReq(http.MethodGet, "/api/state", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/state returned %d, want 200", resp.StatusCode)
	}
	var st UnifiedState
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	byName := make(map[string]willow.RoomInfo, len(st.Rooms))
	for _, rm := range st.Rooms {
		byName[rm.Name] = rm
	}
	if len(st.Rooms) != 3 {
		t.Fatalf("expected 3 deduplicated rooms in /api/state, got %d: %+v", len(st.Rooms), st.Rooms)
	}
	if _, ok := byName["od-room"]; !ok {
		t.Fatalf("missing od-room in /api/state: %+v", st.Rooms)
	}
	if _, ok := byName["pando-room"]; !ok {
		t.Fatalf("missing pando-room in /api/state: %+v", st.Rooms)
	}
	if got := byName["shared-dup"].LatestSummary; !strings.Contains(got, "primary summary wins") {
		t.Fatalf("expected primary match for shared-dup, got %q", got)
	}

	// 2. GET /api/willow/rooms lists both roots too.
	resp = doReq(http.MethodGet, "/api/willow/rooms", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/willow/rooms returned %d, want 200", resp.StatusCode)
	}
	var listRes struct {
		OK    bool              `json:"ok"`
		Rooms []willow.RoomInfo `json:"rooms"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listRes); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !listRes.OK || len(listRes.Rooms) != 3 {
		t.Fatalf("GET /api/willow/rooms got %+v, want 3 rooms", listRes)
	}

	// 3. View, show, post, and sync work on pando-room living in pando/rooms.
	resp = doReq(http.MethodGet, "/api/willow/rooms/pando-room/view", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("view pando-room returned %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doReq(http.MethodGet, "/api/willow/rooms/pando-room/show/"+pandoEv.EventID[:8], nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("show pando-room returned %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doReq(http.MethodPost, "/api/willow/rooms/pando-room/post", map[string]any{
		"author": "alice",
		"text":   "reply routed to pando root",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post pando-room returned %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	remoteDir := filepath.Join(t.TempDir(), "pando-remote")
	if _, err := willow.SaveRoomRemote(pandoDir, "dir", remoteDir, "", ""); err != nil {
		t.Fatalf("SaveRoomRemote: %v", err)
	}
	resp = doReq(http.MethodPost, "/api/willow/rooms/pando-room/sync", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync pando-room returned %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestWebWillowDiscoversDotOpenDaisugiRoomsWhenXDGSet(t *testing.T) {
	_, d := newFakeServer(t, echoOK)

	tmpHome := t.TempDir()
	xdgDir := filepath.Join(tmpHome, "xdg")
	dotRooms := filepath.Join(tmpHome, ".opendaisugi", "rooms")

	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_DATA_HOME", xdgDir)
	t.Setenv("OPENDAISUGI_HOME", "")
	t.Setenv("DAISUGI_DATA_DIR", "")
	t.Setenv("COPPICE_DAISUGI_DATA_DIR", "")
	t.Setenv("PANDO_DATA_DIR", "")

	dotDir, err := willow.InitRoom("dot-home-room", dotRooms, nil, nil, tmpHome)
	if err != nil {
		t.Fatalf("InitRoom dot-home-room: %v", err)
	}
	if _, err := willow.PostEvent(dotDir, willow.PostEventOptions{
		Author:           "alice",
		Text:             "living in ~/.opendaisugi/rooms",
		Kind:             "human",
		AutoHumanSummary: true,
	}); err != nil {
		t.Fatalf("PostEvent: %v", err)
	}

	ts, _, tok := newTestServer(t, Options{
		Dial:   d,
		Warden: AskChannel{Root: t.TempDir()},
	})

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/willow/rooms", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var listRes struct {
		OK    bool              `json:"ok"`
		Rooms []willow.RoomInfo `json:"rooms"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !listRes.OK {
		t.Fatalf("GET /api/willow/rooms = %d %+v", resp.StatusCode, listRes)
	}
	found := false
	for _, rm := range listRes.Rooms {
		if rm.Name == "dot-home-room" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected ~/.opendaisugi/rooms/dot-home-room to be discovered when XDG_DATA_HOME is set, got %+v", listRes.Rooms)
	}
}

func TestWebWillowResponderRepliesOnHTTPPost(t *testing.T) {
	_, d := newFakeServer(t, echoOK)
	roomsRoot := t.TempDir()
	repliedCh := make(chan willow.RoomEvent, 2)

	responder := willow.NewResponder(willow.ResponderConfig{
		Author:  "steward",
		Aliases: []string{"agent"},
		Policy:  willow.PolicySmart,
		Timeout: 5 * time.Second,
		Reply: func(_ context.Context, req willow.ReplyRequest) (willow.ReplyResponse, error) {
			return willow.ReplyResponse{
				Text:    "Steward heard: " + strings.TrimSpace(req.Event.Payload["text"].(string)),
				Summary: "Steward acknowledged web post",
				Model:   "sim-steward",
			}, nil
		},
		OnReply: func(_ string, ev willow.RoomEvent) {
			repliedCh <- ev
		},
	})
	defer responder.Close()

	ts, _, tok := newTestServer(t, Options{
		Dial:            d,
		Warden:          AskChannel{Root: t.TempDir()},
		WillowRoomsRoot: roomsRoot,
		WillowResponder: responder,
	})

	doReq := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var doc map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&doc)
		return resp.StatusCode, doc
	}

	if st, doc := doReq(http.MethodPost, "/api/willow/rooms", map[string]any{"name": "live-web-room"}); st != http.StatusOK {
		t.Fatalf("create room = %d %v", st, doc)
	}
	st, postDoc := doReq(http.MethodPost, "/api/willow/rooms/live-web-room/post", map[string]any{
		"author": "operator",
		"text":   "Are you listening in this Willow room?",
	})
	if st != http.StatusOK || postDoc["ok"] != true {
		t.Fatalf("post room = %d %v", st, postDoc)
	}
	humanID, _ := postDoc["event_id"].(string)

	select {
	case rep := <-repliedCh:
		if rep.Kind != "bot_reply" || rep.Author != "steward" || rep.Payload["reply_to"] != humanID {
			t.Fatalf("unexpected bot_reply: %+v", rep)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for WillowResponder bot_reply after HTTP post")
	}

	st, viewDoc := doReq(http.MethodGet, "/api/willow/rooms/live-web-room/view", nil)
	if st != http.StatusOK || viewDoc["total_events"].(float64) != 2 {
		t.Fatalf("GET /view after reply = %d %v (want total_events=2)", st, viewDoc)
	}
}
