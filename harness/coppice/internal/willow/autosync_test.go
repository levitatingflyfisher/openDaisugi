package willow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAutoSyncPeriodicAndPersistentClient(t *testing.T) {
	root := t.TempDir()
	rdir, err := InitRoom("sync-http", root, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom: %v", err)
	}
	if _, err := SaveRoomRemote(rdir, "http", "http://127.0.0.1:9999/rooms/sync-http", "", ""); err != nil {
		t.Fatalf("SaveRoomRemote: %v", err)
	}

	var mu sync.Mutex
	var clients []*http.Client
	var calls int

	as := NewAutoSync(AutoSyncConfig{
		HTTPInterval: 40 * time.Millisecond,
		TickInterval: 15 * time.Millisecond,
		SyncFunc: func(roomDir string, remote RemoteConfig, client *http.Client, _ time.Duration) (SyncResult, error) {
			mu.Lock()
			calls++
			clients = append(clients, client)
			mu.Unlock()
			return SyncResult{RoomID: "sync-http", Transport: remote.Transport}, nil
		},
	})
	defer as.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go as.Run(ctx, func() []string { return []string{root} })

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := calls
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()

	mu.Lock()
	defer mu.Unlock()
	if calls < 2 {
		t.Fatalf("expected at least 2 periodic HTTP auto-syncs, got %d", calls)
	}
	if clients[0] == nil {
		t.Fatalf("expected persistent *http.Client to be provided")
	}
	for i := 1; i < len(clients); i++ {
		if clients[i] != clients[0] {
			t.Fatalf("expected AutoSync to reuse one persistent *http.Client across syncs")
		}
	}

	st := as.Status(rdir)
	if !st.AutoSync || st.LastSyncAt <= 0 {
		t.Fatalf("expected AutoSync=true and LastSyncAt>0, got %+v", st)
	}
}

func TestAutoSyncGitBackoffAndDebouncedPush(t *testing.T) {
	root := t.TempDir()
	rdir, err := InitRoom("sync-git", root, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom: %v", err)
	}
	if _, err := SaveRoomRemote(rdir, "git", "https://github.com/example/willow-room.git", "main", ""); err != nil {
		t.Fatalf("SaveRoomRemote: %v", err)
	}

	baseNow := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	curNow := baseNow
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	}

	var failMode atomic.Bool
	failMode.Store(true)
	var syncCalls atomic.Int32

	as := NewAutoSync(AutoSyncConfig{
		GitInterval:  45 * time.Second,
		GitDebounce:  60 * time.Millisecond,
		MaxBackoff:   15 * time.Minute,
		TickInterval: 20 * time.Millisecond,
		Now:          nowFn,
		SyncFunc: func(roomDir string, remote RemoteConfig, _ *http.Client, _ time.Duration) (SyncResult, error) {
			syncCalls.Add(1)
			if failMode.Load() {
				return SyncResult{}, errors.New("auth failed: 401")
			}
			return SyncResult{RoomID: "sync-git", Transport: "git", PushedEvents: 1}, nil
		},
	})
	defer as.Close()

	remote, _ := ReadRoomRemote(rdir)
	// First failure: next due should be +45s (45s * 2^0).
	if _, err := as.SyncRoomNow(rdir, *remote); err == nil {
		t.Fatalf("expected error in failMode")
	}
	st1 := as.Status(rdir)
	if st1.LastSyncError == "" {
		t.Fatalf("expected last_sync_error recorded")
	}
	if got := st1.NextSyncAt - baseNow.UnixMilli(); got != int64((45 * time.Second).Milliseconds()) {
		t.Fatalf("first backoff = %dms, want 45000ms", got)
	}

	// Second failure: exponential backoff should double to +90s.
	if _, err := as.SyncRoomNow(rdir, *remote); err == nil {
		t.Fatalf("expected second error in failMode")
	}
	st2 := as.Status(rdir)
	if got := st2.NextSyncAt - baseNow.UnixMilli(); got != int64((90 * time.Second).Milliseconds()) {
		t.Fatalf("second backoff = %dms, want 90000ms", got)
	}

	// Recover and verify debounced push coalesces burst of local posts into 1 sync.
	failMode.Store(false)
	syncCalls.Store(0)
	ev1, err := PostEvent(rdir, PostEventOptions{Author: "owner", Text: "first post", Kind: "human", AutoHumanSummary: true})
	if err != nil {
		t.Fatalf("PostEvent 1: %v", err)
	}
	ev2, err := PostEvent(rdir, PostEventOptions{Author: "steward", Text: "reply", Kind: "bot_reply", Summary: "reply", HasSummary: true})
	if err != nil {
		t.Fatalf("PostEvent 2: %v", err)
	}
	as.NotifyLocalPost(rdir, ev1)
	time.Sleep(15 * time.Millisecond)
	as.NotifyLocalPost(rdir, ev2)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if syncCalls.Load() >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(120 * time.Millisecond)
	if got := syncCalls.Load(); got != 1 {
		t.Fatalf("expected debounced push to coalesce 2 rapid posts into 1 sync, got %d", got)
	}
	st3 := as.Status(rdir)
	if st3.LastSyncError != "" || st3.LastSyncAt <= 0 {
		t.Fatalf("expected error cleared and LastSyncAt set after recovery, got %+v", st3)
	}
}

func TestAutoSyncPerRoomMutexPreventsManualCollision(t *testing.T) {
	root := t.TempDir()
	rdir, err := InitRoom("mutex-room", root, nil, nil, "")
	if err != nil {
		t.Fatalf("InitRoom: %v", err)
	}
	if _, err := SaveRoomRemote(rdir, "http", "http://127.0.0.1:9999/rooms/mutex-room", "", ""); err != nil {
		t.Fatalf("SaveRoomRemote: %v", err)
	}

	var active atomic.Int32
	var maxActive atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})

	as := NewAutoSync(AutoSyncConfig{
		HTTPInterval: 10 * time.Millisecond,
		TickInterval: 10 * time.Millisecond,
		SyncFunc: func(roomDir string, remote RemoteConfig, _ *http.Client, _ time.Duration) (SyncResult, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			active.Add(-1)
			return SyncResult{RoomID: "mutex-room", Transport: "http"}, nil
		},
	})
	defer as.Close()

	remote, _ := ReadRoomRemote(rdir)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = as.SyncRoomNow(rdir, *remote)
	}()

	<-started
	// While manual sync holds the per-room mutex, background tryBackgroundSync must not collide.
	if ran := as.tryBackgroundSync(rdir, *remote); ran {
		t.Fatalf("expected tryBackgroundSync to skip while manual sync is in flight")
	}
	close(release)
	wg.Wait()

	if got := maxActive.Load(); got != 1 {
		t.Fatalf("expected max concurrent syncs per room == 1, got %d", got)
	}
}

func TestAutoSyncAndResponderAutomaticNewRoomPickup(t *testing.T) {
	root := t.TempDir()
	remoteDir := filepath.Join(t.TempDir(), "remote-room")

	var repliedRooms sync.Map
	resp := NewResponder(ResponderConfig{
		Author: "steward",
		Policy: PolicySmart,
		Reply: func(_ context.Context, req ReplyRequest) (ReplyResponse, error) {
			repliedRooms.Store(req.RoomID, true)
			return ReplyResponse{
				Text:    "Steward picked up new room " + req.RoomID + ".",
				Summary: "Auto-attached to " + req.RoomID,
			}, nil
		},
	})
	defer resp.Close()

	var pushedBotReply atomic.Int32
	as := NewAutoSync(AutoSyncConfig{
		GitInterval:  45 * time.Second,
		GitDebounce:  40 * time.Millisecond,
		TickInterval: 30 * time.Millisecond,
		SyncFunc: func(roomDir string, remote RemoteConfig, _ *http.Client, _ time.Duration) (SyncResult, error) {
			res, err := SyncDir(roomDir, remote.Target)
			if err == nil && res.PushedEvents > 0 {
				pushedBotReply.Add(int32(res.PushedEvents))
			}
			return res, err
		},
	})
	defer as.Close()

	resp.AttachOnReplyInDir(func(_ string, roomDir string, reply RoomEvent) {
		as.NotifyLocalPost(roomDir, reply)
	})

	// Start Responder.Watch BEFORE the room even exists!
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()
	go resp.Watch(watchCtx, func() []string { return []string{root} }, 25*time.Millisecond, true)

	api := &API{
		RoomsRoot: root,
		AutoSync:  as,
		OnPost: func(_ string, roomDir string, ev RoomEvent) {
			resp.HandleEventAsync(roomDir, ev)
		},
		OnRoomAdded: func(_ string, roomDir string, joined bool) {
			if joined {
				go func() {
					_, _ = resp.ScanRoom(context.Background(), roomDir)
				}()
			}
		},
	}

	mux := http.NewServeMux()
	api.Register(mux, nil, nil)

	// 1. Create a brand new room via HTTP API.
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/willow/rooms", bytes.NewBufferString(`{"name":"fresh-auto-room"}`))
	reqCreate.Header.Set("Content-Type", "application/json")
	recCreate := httptest.NewRecorder()
	mux.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("create room status=%d body=%s", recCreate.Code, recCreate.Body.String())
	}

	rdir := filepath.Join(root, "fresh-auto-room")
	if _, err := SaveRoomRemote(rdir, "dir", remoteDir, "", ""); err != nil {
		t.Fatalf("SaveRoomRemote: %v", err)
	}

	// 2. Post a human message via CLI/disk directly (not even HTTP) to prove
	// Responder.Watch automatically picks up the brand new room with zero manual attach!
	if _, err := PostEvent(rdir, PostEventOptions{
		Author:           "owner",
		Text:             "Hello Steward in this brand new room!",
		Kind:             "human",
		AutoHumanSummary: true,
	}); err != nil {
		t.Fatalf("PostEvent: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := repliedRooms.Load("fresh-auto-room"); ok && pushedBotReply.Load() >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if _, ok := repliedRooms.Load("fresh-auto-room"); !ok {
		t.Fatalf("expected Steward Responder to automatically pick up newly created room")
	}
	if pushedBotReply.Load() < 2 {
		t.Fatalf("expected AutoSync debounced push to sync human + bot_reply to remote dir, pushed=%d", pushedBotReply.Load())
	}

	// 3. Verify GET /api/willow/rooms/{name}/view exposes auto_sync=true and last_sync_at>0.
	reqView := httptest.NewRequest(http.MethodGet, "/api/willow/rooms/fresh-auto-room/view", nil)
	recView := httptest.NewRecorder()
	mux.ServeHTTP(recView, reqView)
	if recView.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", recView.Code, recView.Body.String())
	}
	var viewDoc struct {
		AutoSync   bool  `json:"auto_sync"`
		LastSyncAt int64 `json:"last_sync_at"`
	}
	if err := json.Unmarshal(recView.Body.Bytes(), &viewDoc); err != nil {
		t.Fatalf("decode view: %v", err)
	}
	if !viewDoc.AutoSync || viewDoc.LastSyncAt <= 0 {
		t.Fatalf("expected view auto_sync=true and last_sync_at>0, got %+v", viewDoc)
	}
}
