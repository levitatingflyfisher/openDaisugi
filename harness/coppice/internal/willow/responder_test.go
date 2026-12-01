package willow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExtractMentions(t *testing.T) {
	got := ExtractMentions("Hey @Steward and @bob, email alice@example.com about @steward and @bot-1!")
	want := []string{"steward", "bob", "bot-1"}
	if len(got) != len(want) {
		t.Fatalf("ExtractMentions = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ExtractMentions[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

// TestSimulatedRoom1HumanToStewardLoop runs Simulated Room 1 end-to-end:
// creates an isolated room, posts via both CLI-style PostEvent and HTTP
// POST /api/willow/rooms/{name}/post, triggers the steward responder,
// verifies bot_reply persistence with causal reply_to, and reads back both
// user messages and agent replies via GET /api/willow/rooms/{name}/view.
func TestSimulatedRoom1HumanToStewardLoop(t *testing.T) {
	roomsRoot := t.TempDir()
	rdir, err := InitRoom("sim-room-1", roomsRoot, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom: %v", err)
	}

	var replyCount atomic.Int32
	repliedCh := make(chan RoomEvent, 4)

	responder := NewResponder(ResponderConfig{
		Author:  "steward",
		Aliases: []string{"agent"},
		Policy:  PolicySmart,
		Timeout: 5 * time.Second,
		Reply: func(_ context.Context, req ReplyRequest) (ReplyResponse, error) {
			n := replyCount.Add(1)
			if !strings.Contains(req.ViewMarkdown, "sim-room-1") {
				return ReplyResponse{}, fmt.Errorf("expected room view markdown context, got %q", req.ViewMarkdown)
			}
			userText := eventTextString(req.Event)
			return ReplyResponse{
				Text:  fmt.Sprintf("Steward ack #%d for %s: %s\n<summary>Steward answered %s (#%d)</summary>", n, req.Event.Author, userText, req.Event.Author, n),
				Model: "sim-steward-v1",
			}, nil
		},
		OnReply: func(_ string, ev RoomEvent) {
			repliedCh <- ev
		},
	})
	defer responder.Close()

	// 1. CLI-style post (direct PostEvent to disk) + watcher/ScanRoom pickup.
	cliEv, err := PostEvent(rdir, PostEventOptions{
		Author:           "alice",
		Text:             "Hello steward, checking CLI room delivery.",
		Kind:             "human",
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent (CLI): %v", err)
	}

	nReplied, err := responder.ScanRoom(context.Background(), rdir)
	if err != nil {
		t.Fatalf("ScanRoom: %v", err)
	}
	if nReplied != 1 {
		t.Fatalf("ScanRoom replied = %d, want 1", nReplied)
	}
	select {
	case rep := <-repliedCh:
		if rep.Kind != "bot_reply" || rep.Author != "steward" {
			t.Fatalf("unexpected CLI reply event: %+v", rep)
		}
		if rep.Payload["reply_to"] != cliEv.EventID {
			t.Fatalf("CLI reply_to = %v, want %q", rep.Payload["reply_to"], cliEv.EventID)
		}
		if rep.Payload["summary"] != "Steward answered alice (#1)" {
			t.Fatalf("CLI reply summary = %v", rep.Payload["summary"])
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for CLI reply callback")
	}

	// 2. HTTP POST /api/willow/rooms/sim-room-1/post triggers immediate async reply.
	api := &API{
		RoomsRoot: roomsRoot,
		OnPost: func(_ string, roomDir string, ev RoomEvent) {
			responder.HandleEventAsync(roomDir, ev)
		},
	}
	mux := http.NewServeMux()
	api.Register(mux, nil, nil)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	postBody, _ := json.Marshal(map[string]any{
		"author": "operator",
		"text":   "Canopy check: confirm you received this HTTP post.",
	})
	resp, err := http.Post(ts.URL+"/api/willow/rooms/sim-room-1/post", "application/json", bytes.NewReader(postBody))
	if err != nil {
		t.Fatalf("HTTP POST /post: %v", err)
	}
	var postDoc map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&postDoc)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || postDoc["ok"] != true {
		t.Fatalf("HTTP POST /post = %d %v", resp.StatusCode, postDoc)
	}
	httpEvID, _ := postDoc["event_id"].(string)

	select {
	case rep := <-repliedCh:
		if rep.Kind != "bot_reply" || rep.Author != "steward" {
			t.Fatalf("unexpected HTTP reply event: %+v", rep)
		}
		if rep.Payload["reply_to"] != httpEvID {
			t.Fatalf("HTTP reply_to = %v, want %q", rep.Payload["reply_to"], httpEvID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for HTTP async reply")
	}
	responder.Wait()

	// 3. GET /api/willow/rooms/sim-room-1/view returns both human messages and both agent replies.
	viewResp, err := http.Get(ts.URL + "/api/willow/rooms/sim-room-1/view")
	if err != nil {
		t.Fatalf("GET /view: %v", err)
	}
	var viewDoc struct {
		OK          bool        `json:"ok"`
		TotalEvents int         `json:"total_events"`
		Events      []RoomEvent `json:"events"`
		Markdown    string      `json:"markdown"`
	}
	_ = json.NewDecoder(viewResp.Body).Decode(&viewDoc)
	viewResp.Body.Close()

	if viewResp.StatusCode != http.StatusOK || !viewDoc.OK {
		t.Fatalf("GET /view status=%d ok=%v", viewResp.StatusCode, viewDoc.OK)
	}
	if viewDoc.TotalEvents != 4 || len(viewDoc.Events) != 4 {
		t.Fatalf("view events = %d (total=%d), want 4 (2 human + 2 bot_reply)", len(viewDoc.Events), viewDoc.TotalEvents)
	}
	if viewDoc.Events[0].Kind != "human" || viewDoc.Events[1].Kind != "bot_reply" ||
		viewDoc.Events[2].Kind != "human" || viewDoc.Events[3].Kind != "bot_reply" {
		t.Fatalf("unexpected causal order: %v", []string{
			viewDoc.Events[0].Kind, viewDoc.Events[1].Kind, viewDoc.Events[2].Kind, viewDoc.Events[3].Kind,
		})
	}
	if !strings.Contains(viewDoc.Markdown, "Steward ack #2 for operator") {
		t.Fatalf("view markdown missing steward HTTP reply:\n%s", viewDoc.Markdown)
	}
}

// TestSimulatedRoom2MultiParticipantMentionsLoopGuardAndSync runs Simulated
// Room 2 end-to-end: two human peers (alice, bob) plus one agent (steward)
// across synced replicas, verifying @mention filtering, zero self-reply loops,
// restart-safe deduplication, and bitwise-identical CRDT digest convergence.
func TestSimulatedRoom2MultiParticipantMentionsLoopGuardAndSync(t *testing.T) {
	peerARoot := t.TempDir()
	peerBRoot := t.TempDir()
	sharedRemote := filepath.Join(t.TempDir(), "remote-sim-room-2")

	roomA, err := InitRoom("sim-room-2", peerARoot, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom peerA: %v", err)
	}
	roomB, err := InitRoom("sim-room-2", peerBRoot, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom peerB: %v", err)
	}

	var calls atomic.Int32
	newSteward := func() *Responder {
		return NewResponder(ResponderConfig{
			Author:  "steward",
			Aliases: []string{"bot"},
			Policy:  PolicySmart,
			Timeout: 5 * time.Second,
			Reply: func(_ context.Context, req ReplyRequest) (ReplyResponse, error) {
				calls.Add(1)
				return ReplyResponse{
					Text:    fmt.Sprintf("Build is green for %s (mentions=%v).", req.Event.Author, req.Mentions),
					Summary: "Build status confirmed green",
					Model:   "sim-steward-v2",
				}, nil
			},
		})
	}
	steward := newSteward()
	defer steward.Close()

	// 1. Alice addresses @bob exclusively -> steward MUST NOT butt in.
	aliceToBob, err := PostEvent(roomA, PostEventOptions{
		Author:           "alice",
		Text:             "Hey @bob, did you push the migration patch?",
		Kind:             "human",
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent alice->bob: %v", err)
	}
	if rep, ok, err := steward.HandleEventSync(context.Background(), roomA, aliceToBob); err != nil || ok || rep != nil {
		t.Fatalf("steward should ignore @bob-only message; got ok=%v rep=%v err=%v", ok, rep, err)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 steward calls for @bob-only message, got %d", calls.Load())
	}

	// Sync peerA -> sharedRemote -> peerB.
	if _, err := SyncDir(roomA, sharedRemote); err != nil {
		t.Fatalf("SyncDir A->remote: %v", err)
	}
	if _, err := SyncDir(roomB, sharedRemote); err != nil {
		t.Fatalf("SyncDir B<-remote: %v", err)
	}

	// 2. Bob explicitly mentions @steward on peerB -> steward MUST respond.
	bobToSteward, err := PostEvent(roomB, PostEventOptions{
		Author:           "bob",
		Text:             "@steward please check the build status after Alice's PR.",
		Kind:             "human",
		ReplyTo:          aliceToBob.EventID,
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent bob->steward: %v", err)
	}
	rep, ok, err := steward.HandleEventSync(context.Background(), roomB, bobToSteward)
	if err != nil || !ok || rep == nil {
		t.Fatalf("steward failed to respond to @steward: ok=%v rep=%v err=%v", ok, rep, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 steward call, got %d", calls.Load())
	}
	if rep.Payload["reply_to"] != bobToSteward.EventID {
		t.Fatalf("reply_to = %v, want %q", rep.Payload["reply_to"], bobToSteward.EventID)
	}

	// 3. Loop prevention: feeding steward's own bot_reply back MUST NOT trigger another reply.
	if selfRep, selfOK, selfErr := steward.HandleEventSync(context.Background(), roomB, *rep); selfErr != nil || selfOK || selfRep != nil {
		t.Fatalf("steward replied to its own bot_reply! ok=%v rep=%v err=%v", selfOK, selfRep, selfErr)
	}
	// Even a spoofed kind="human" message with author="steward" MUST NOT trigger self-reply.
	spoofSelf, err := PostEvent(roomB, PostEventOptions{
		Author:           "steward",
		Text:             "@steward echo test",
		Kind:             "human",
		AutoHumanSummary: true,
	})
	if err != nil {
		t.Fatalf("PostEvent spoofSelf: %v", err)
	}
	if selfRep, selfOK, selfErr := steward.HandleEventSync(context.Background(), roomB, spoofSelf); selfErr != nil || selfOK || selfRep != nil {
		t.Fatalf("steward replied to self-authored human event! ok=%v rep=%v err=%v", selfOK, selfRep, selfErr)
	}

	// 4. Restart-safe dedup: a brand-new Responder scanning roomB must NOT double-reply.
	freshSteward := newSteward()
	defer freshSteward.Close()
	nDup, err := freshSteward.ScanRoom(context.Background(), roomB)
	if err != nil {
		t.Fatalf("freshSteward.ScanRoom: %v", err)
	}
	if nDup != 0 || calls.Load() != 1 {
		t.Fatalf("fresh responder double-replied: nDup=%d totalCalls=%d (want 0, 1)", nDup, calls.Load())
	}

	// 5. Bidirectional sync peerB -> sharedRemote -> peerA converges bitwise-identically.
	resB, err := SyncDir(roomB, sharedRemote)
	if err != nil {
		t.Fatalf("SyncDir B->remote: %v", err)
	}
	resA, err := SyncDir(roomA, sharedRemote)
	if err != nil {
		t.Fatalf("SyncDir A<-remote: %v", err)
	}
	if resA.Digest != resB.Digest {
		t.Fatalf("digest mismatch after sync: peerA=%s peerB=%s", resA.Digest, resB.Digest)
	}

	loadedA, err := LoadRoom(roomA)
	if err != nil {
		t.Fatalf("LoadRoom peerA: %v", err)
	}
	if len(loadedA.Delivered) != 4 {
		t.Fatalf("peerA delivered = %d, want 4", len(loadedA.Delivered))
	}
	if _, hasReply := loadedA.Delivered[rep.EventID]; !hasReply {
		t.Fatalf("peerA missing steward reply %s after sync", rep.EventID)
	}
}
