package cockpit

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

	"github.com/opendaisugi/coppice/internal/willow"
)

func TestWillowEndpointsAuthOriginAndFullLifecycle(t *testing.T) {
	roomsRoot := t.TempDir()
	srv := NewServer(ServerConfig{
		Token:           "secret-canopy-tok",
		PollInterval:    time.Hour,
		WillowRoomsRoot: roomsRoot,
		StateDir:        t.TempDir(),
	})
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doReq := func(method, path string, body any, auth string, origin string) *http.Response {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, ts.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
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

	// 1. Auth required on GET and POST.
	resp := doReq(http.MethodGet, "/api/willow/rooms", nil, "", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/willow/rooms = %d, want 401", resp.StatusCode)
	}

	// 2. Cross-origin POST rejected.
	resp = doReq(http.MethodPost, "/api/willow/rooms", map[string]any{"name": "cross"}, "secret-canopy-tok", "https://evil.example")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST /api/willow/rooms = %d, want 403", resp.StatusCode)
	}

	// 3. Traversal rejected on create and room routes.
	resp = doReq(http.MethodPost, "/api/willow/rooms", map[string]any{"name": "../escape"}, "secret-canopy-tok", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("traversal create = %d, want 400", resp.StatusCode)
	}
	resp = doReq(http.MethodGet, "/api/willow/rooms/..%2Fetc/view", nil, "secret-canopy-tok", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("traversal view = %d, want 400", resp.StatusCode)
	}

	// 4. Create room + verify GET /api/willow/rooms and Snapshot().WillowRooms.
	resp = doReq(http.MethodPost, "/api/willow/rooms", map[string]any{"name": "canopy-launch"}, "secret-canopy-tok", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create room = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doReq(http.MethodGet, "/api/willow/rooms", nil, "secret-canopy-tok", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list rooms = %d, want 200", resp.StatusCode)
	}
	var listDoc struct {
		OK    bool              `json:"ok"`
		Rooms []willow.RoomInfo `json:"rooms"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listDoc); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !listDoc.OK || len(listDoc.Rooms) != 1 || listDoc.Rooms[0].Name != "canopy-launch" {
		t.Fatalf("unexpected rooms list: %+v", listDoc)
	}

	snap := srv.Snapshot()
	if len(snap.WillowRooms) != 1 || snap.WillowRooms[0].Name != "canopy-launch" {
		t.Fatalf("expected Snapshot.WillowRooms to include canopy-launch, got %+v", snap.WillowRooms)
	}

	// 5. Post human message without summary -> auto-summarized.
	largeHuman := "Launch checklist:\n" + strings.Repeat("verify-step ", 150) + "DONE"
	resp = doReq(http.MethodPost, "/api/willow/rooms/canopy-launch/post", map[string]any{
		"author": "alice",
		"text":   largeHuman,
	}, "secret-canopy-tok", "")
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("human post = %d (%s), want 200", resp.StatusCode, raw)
	}
	var postDoc struct {
		OK      bool             `json:"ok"`
		EventID string           `json:"event_id"`
		Event   willow.RoomEvent `json:"event"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&postDoc); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if postDoc.EventID == "" || postDoc.Event.Payload["summary"] == "" {
		t.Fatalf("expected auto-generated summary on human post: %+v", postDoc)
	}

	// 6. Post bot_reply without summary -> fail-closed 400.
	resp = doReq(http.MethodPost, "/api/willow/rooms/canopy-launch/post", map[string]any{
		"author": "bot-sprig",
		"text":   "Bot reply missing summary",
		"kind":   "bot_reply",
	}, "secret-canopy-tok", "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bot_reply without summary = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	// 7. View returns compacted metadata + markdown; show returns full blob via 4-char prefix.
	resp = doReq(http.MethodGet, "/api/willow/rooms/canopy-launch/view", nil, "secret-canopy-tok", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("view = %d, want 200", resp.StatusCode)
	}
	var viewDoc struct {
		OK          bool                     `json:"ok"`
		TotalEvents int                      `json:"total_events"`
		Compacted   willow.CompactedMetadata `json:"compacted"`
		Markdown    string                   `json:"markdown"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&viewDoc); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !viewDoc.OK || viewDoc.TotalEvents != 1 || viewDoc.Compacted.Count != 1 || !strings.Contains(viewDoc.Markdown, "# Willow Room: canopy-launch") {
		t.Fatalf("unexpected view doc: %+v", viewDoc)
	}

	resp = doReq(http.MethodGet, "/api/willow/rooms/canopy-launch/show/"+postDoc.EventID[:4], nil, "secret-canopy-tok", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("show prefix = %d, want 200", resp.StatusCode)
	}
	var showDoc struct {
		OK   bool   `json:"ok"`
		Text string `json:"text"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&showDoc); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !showDoc.OK || showDoc.Text != largeHuman {
		t.Fatalf("show did not return complete verbatim blob (got len=%d, want %d)", len(showDoc.Text), len(largeHuman))
	}

	// 8. Sync with a saved dir remote succeeds.
	remoteDir := filepath.Join(t.TempDir(), "remote-canopy")
	localDir := filepath.Join(roomsRoot, "canopy-launch")
	if _, err := willow.SaveRoomRemote(localDir, "dir", remoteDir, "", ""); err != nil {
		t.Fatalf("SaveRoomRemote: %v", err)
	}
	resp = doReq(http.MethodPost, "/api/willow/rooms/canopy-launch/sync", map[string]any{}, "secret-canopy-tok", "")
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("sync = %d (%s), want 200", resp.StatusCode, raw)
	}
	resp.Body.Close()
}

func TestCanopyUIServesRoomsSkinAndUsesCanopyBranding(t *testing.T) {
	srv := NewServer(ServerConfig{
		PollInterval:    time.Hour,
		WillowRoomsRoot: t.TempDir(),
		StateDir:        t.TempDir(),
	})
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	html := string(body)
	if !strings.Contains(html, "Canopy") {
		t.Fatal("expected Canopy title/brand in index.html")
	}
	if strings.Contains(strings.ToLower(html), "cockpit") {
		t.Fatal("index.html must not contain the word 'cockpit'")
	}
	if !strings.Contains(html, "willow-drawer-backdrop") {
		t.Fatal("expected live shared room drawer container in index.html")
	}

	skinResp, err := http.Get(ts.URL + "/skins/rooms.js")
	if err != nil {
		t.Fatal(err)
	}
	skinBody, _ := io.ReadAll(skinResp.Body)
	skinResp.Body.Close()
	if skinResp.StatusCode != http.StatusOK || !strings.Contains(string(skinBody), "[Expand full blob]") {
		t.Fatalf("expected skins/rooms.js to serve with [Expand full blob], status=%d", skinResp.StatusCode)
	}
}

func TestCanopyUITactilePatternsServed(t *testing.T) {
	srv := NewServer(ServerConfig{
		PollInterval:    time.Hour,
		WillowRoomsRoot: t.TempDir(),
		StateDir:        t.TempDir(),
	})
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	fetchAsset := func(path string) string {
		t.Helper()
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, resp.StatusCode)
		}
		return string(raw)
	}

	roomsJS := fetchAsset("/skins/rooms.js")
	for _, want := range []string{
		"willow-msg",
		"willow-pending",
		"willow-settled",
		"sending...",
		"PARALLEL BRANCHES",
		"COYOTE_TIME_MS = 120",
		"wl-pav-hover-preview",
		"wl-error-banner",
		"wl-draft-guard",
		"formatRelativeTime",
		"renderParticipantPills",
	} {
		if !strings.Contains(roomsJS, want) {
			t.Fatalf("skins/rooms.js missing expected tactile craft token %q", want)
		}
	}

	shellJS := fetchAsset("/core/shell.js")
	for _, want := range []string{
		"COYOTE_TIME_MS",
		"requestCloseWillowDrawer",
		"_hasUnsentWillowDrawerDraft",
		"draftGuardActive",
	} {
		if !strings.Contains(shellJS, want) {
			t.Fatalf("core/shell.js missing expected drawer coyote/guard token %q", want)
		}
	}

	busJS := fetchAsset("/core/bus.js")
	for _, want := range []string{
		"willowPending",
		"willowDrafts",
		"willowErrors",
		"willowSettledIds",
		"triggerWillowImpact",
		"rollbackWithError",
	} {
		if !strings.Contains(busJS, want) {
			t.Fatalf("core/bus.js missing expected optimistic/impact token %q", want)
		}
	}

	stylesCSS := fetchAsset("/styles.css")
	for _, want := range []string{
		".willow-msg.willow-pending",
		"@keyframes willow-settle",
		"@keyframes willow-impact-merge",
		"@keyframes willow-impact-deny",
		"@media (prefers-reduced-motion: reduce)",
		"--willow-cedar",
		"--willow-seal",
		".wl-pav-hover-preview",
		".wl-draft-guard",
	} {
		if !strings.Contains(stylesCSS, want) {
			t.Fatalf("styles.css missing expected tactile craft rule %q", want)
		}
	}
}
