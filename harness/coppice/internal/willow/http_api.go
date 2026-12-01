package willow

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	defaultCreateBodyBytes = 64 * 1024
	defaultPostBodyBytes   = 2 * 1024 * 1024
	defaultSyncTimeout     = 15 * time.Second
)

// API serves the six Willow Shared Room HTTP endpoints over a local rooms root.
// Callers wrap the registered handlers with their own auth and CSRF/origin
// middleware via Register.
type API struct {
	// RoomsRoot overrides the rooms directory when non-empty. When empty,
	// DefaultRoomsRoot resolves <data_dir>/rooms on each request.
	RoomsRoot          string
	Getenv             func(string) string
	Home               string
	MaxCreateBodyBytes int64
	MaxPostBodyBytes   int64
	SyncTimeout        time.Duration
	// OnMutate is invoked after a room is created, joined, posted to, or synced.
	OnMutate func(roomName string)
	// OnPost is invoked after a new event is persisted via HandleRoomPost.
	OnPost func(roomName, roomDir string, ev RoomEvent)
	// OnRoomAdded is invoked after a room is created or joined via HandleCreateOrJoinRoom.
	OnRoomAdded func(roomName, roomDir string, joined bool)
	// AutoSync, when non-nil, serializes manual syncs with background auto-sync,
	// triggers debounced pushes on local posts, and attaches sync telemetry.
	AutoSync *AutoSync

	mu sync.Mutex
}

// Middleware wraps an http.HandlerFunc with server-specific auth/CSRF checks.
type Middleware func(http.HandlerFunc) http.HandlerFunc

// Register mounts all /api/willow/... routes onto mux. readGuard protects
// GET endpoints and writeGuard protects POST endpoints.
func (a *API) Register(mux *http.ServeMux, readGuard, writeGuard Middleware) {
	if readGuard == nil {
		readGuard = func(h http.HandlerFunc) http.HandlerFunc { return h }
	}
	if writeGuard == nil {
		writeGuard = func(h http.HandlerFunc) http.HandlerFunc { return h }
	}

	mux.HandleFunc("GET /api/willow/rooms", readGuard(a.HandleListRooms))
	mux.HandleFunc("POST /api/willow/rooms", writeGuard(a.HandleCreateOrJoinRoom))
	mux.HandleFunc("GET /api/willow/rooms/{name}/view", readGuard(a.HandleRoomView))
	mux.HandleFunc("POST /api/willow/rooms/{name}/post", writeGuard(a.HandleRoomPost))
	mux.HandleFunc("GET /api/willow/rooms/{name}/show/{event_id}", readGuard(a.HandleRoomShow))
	mux.HandleFunc("POST /api/willow/rooms/{name}/sync", writeGuard(a.HandleRoomSync))

	// Fail closed on traversal or malformed paths under /api/willow/rooms/.
	mux.HandleFunc("/api/willow/rooms/", func(w http.ResponseWriter, r *http.Request) {
		guard := readGuard
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			guard = writeGuard
		}
		guard(a.handleMalformedRoomPath)(w, r)
	})
}

func (a *API) roomsRoot() string {
	return DefaultRoomsRoot(a.RoomsRoot, a.getenv(), a.Home)
}

func (a *API) getenv() func(string) string {
	if a.Getenv != nil {
		return a.Getenv
	}
	return os.Getenv
}

func (a *API) createBodyCap() int64 {
	if a.MaxCreateBodyBytes > 0 {
		return a.MaxCreateBodyBytes
	}
	return defaultCreateBodyBytes
}

func (a *API) postBodyCap() int64 {
	if a.MaxPostBodyBytes > 0 {
		return a.MaxPostBodyBytes
	}
	return defaultPostBodyBytes
}

func (a *API) syncTimeout() time.Duration {
	if a.SyncTimeout > 0 {
		return a.SyncTimeout
	}
	return defaultSyncTimeout
}

func (a *API) notifyMutate(name string) {
	if a.OnMutate != nil {
		a.OnMutate(name)
	}
}

// ListLocalRooms returns verified summaries of all rooms in the configured root.
func (a *API) ListLocalRooms() ([]RoomInfo, error) {
	return ListRooms(a.RoomsRoot, a.getenv(), a.Home)
}

func writeAPIJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeAPIError(w http.ResponseWriter, status int, code, msg, hint string) {
	if code == "" {
		code = "room_error"
	}
	doc := map[string]any{
		"ok":    false,
		"code":  code,
		"error": msg,
	}
	if hint != "" {
		doc["hint"] = hint
	}
	writeAPIJSON(w, status, doc)
}

func writeRoomErr(w http.ResponseWriter, err error) {
	code, hint := ErrorCodeAndHint(err)
	status := http.StatusBadRequest
	switch code {
	case "room_not_found", "event_not_found":
		status = http.StatusNotFound
	case "ambiguous_event_id":
		status = http.StatusConflict
	case "payload_too_large":
		status = http.StatusRequestEntityTooLarge
	}
	writeAPIError(w, status, code, err.Error(), hint)
}

func hasRawTraversal(r *http.Request) bool {
	raw := strings.ToLower(r.URL.EscapedPath())
	return strings.Contains(raw, "%2f") || strings.Contains(raw, "%5c") || strings.Contains(raw, "..")
}

func extractValidatedRoomName(w http.ResponseWriter, r *http.Request) (string, bool) {
	if hasRawTraversal(r) {
		writeAPIError(w, http.StatusBadRequest, "invalid_room_name", "invalid room name: path traversal is not allowed", "")
		return "", false
	}
	name := r.PathValue("name")
	valid, err := ValidateRoomName(name)
	if err != nil {
		writeRoomErr(w, err)
		return "", false
	}
	return valid, true
}

func (a *API) handleMalformedRoomPath(w http.ResponseWriter, r *http.Request) {
	if hasRawTraversal(r) {
		writeAPIError(w, http.StatusBadRequest, "invalid_room_name", "invalid room name: path traversal is not allowed", "")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/willow/rooms/")
	seg, _, _ := strings.Cut(rest, "/")
	if seg != "" {
		if decoded, err := url.PathUnescape(seg); err == nil {
			seg = decoded
		}
		if _, err := ValidateRoomName(seg); err != nil {
			writeRoomErr(w, err)
			return
		}
	}
	writeAPIError(w, http.StatusNotFound, "not_found", "unknown willow room route", "")
}

func readBoundedJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || !strings.EqualFold(mediaType, "application/json") {
			writeAPIError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json", "")
			return false
		}
	}
	if r.ContentLength > maxBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("request body exceeds %d byte limit", maxBytes), "")
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "could not read request body", "")
		return false
	}
	if int64(len(raw)) > maxBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("request body exceeds %d byte limit", maxBytes), "")
		return false
	}
	if !utf8.Valid(raw) {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "request body must be valid UTF-8", "")
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", fmt.Sprintf("invalid JSON payload: %v", err), "")
		return false
	}
	return true
}

// HandleListRooms serves GET /api/willow/rooms.
func (a *API) HandleListRooms(w http.ResponseWriter, _ *http.Request) {
	rooms, err := ListRooms(a.RoomsRoot, a.getenv(), a.Home)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	if a.AutoSync != nil {
		for i := range rooms {
			if !rooms[i].HasRemote {
				continue
			}
			if rdir, rerr := RoomDir(rooms[i].Name, a.RoomsRoot, a.getenv(), a.Home); rerr == nil {
				st := a.AutoSync.Status(rdir)
				rooms[i].AutoSync = st.AutoSync
				rooms[i].LastSyncAt = st.LastSyncAt
				rooms[i].LastSyncError = st.LastSyncError
			}
		}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"rooms": rooms,
	})
}

type createRoomRequest struct {
	Name      string `json:"name"`
	InviteURI string `json:"invite_uri"`
}

// HandleCreateOrJoinRoom serves POST /api/willow/rooms.
func (a *API) HandleCreateOrJoinRoom(w http.ResponseWriter, r *http.Request) {
	var req createRoomRequest
	if !readBoundedJSONBody(w, r, a.createBodyCap(), &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	inviteURI := strings.TrimSpace(req.InviteURI)
	if name == "" && inviteURI == "" {
		writeAPIError(w, http.StatusBadRequest, "missing_room_or_invite", "provide either 'name' or 'invite_uri'", "")
		return
	}
	if name != "" && inviteURI != "" {
		writeAPIError(w, http.StatusBadRequest, "ambiguous_request", "provide either 'name' or 'invite_uri', not both", "")
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if inviteURI != "" {
		rdir, syncRes, _, err := JoinRoom(inviteURI, a.RoomsRoot, a.syncTimeout(), a.getenv(), a.Home)
		if err != nil {
			writeRoomErr(w, err)
			return
		}
		info, err := SummarizeRoom(rdir)
		if err != nil {
			writeRoomErr(w, err)
			return
		}
		a.notifyMutate(info.Name)
		if a.OnRoomAdded != nil {
			a.OnRoomAdded(info.Name, rdir, true)
		}
		var syncSt SyncStatus
		if a.AutoSync != nil {
			syncSt = a.AutoSync.Status(rdir)
			info.AutoSync = syncSt.AutoSync
			info.LastSyncAt = syncSt.LastSyncAt
			info.LastSyncError = syncSt.LastSyncError
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"action":        "joined",
			"name":          info.Name,
			"room_id":       info.Name,
			"event_count":   info.EventCount,
			"summary_count": info.SummaryCount,
			"heads":         info.Heads,
			"digest":        info.Digest,
			"has_remote":    info.HasRemote,
			"auto_sync":     info.AutoSync,
			"last_sync_at":  info.LastSyncAt,
			"last_activity": info.LastActivity,
			"room":          info,
			"sync":          syncRes,
		})
		return
	}

	rdir, err := InitRoom(name, a.RoomsRoot, nil, a.getenv(), a.Home)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	info, err := SummarizeRoom(rdir)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	a.notifyMutate(info.Name)
	if a.OnRoomAdded != nil {
		a.OnRoomAdded(info.Name, rdir, false)
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"action":        "created",
		"name":          info.Name,
		"room_id":       info.Name,
		"event_count":   info.EventCount,
		"summary_count": info.SummaryCount,
		"heads":         info.Heads,
		"digest":        info.Digest,
		"has_remote":    info.HasRemote,
		"last_activity": info.LastActivity,
		"room":          info,
	})
}

// CompactedMetadata summarizes compacted blobs present in a bounded view response.
type CompactedMetadata struct {
	Count                int      `json:"count"`
	EventIDs             []string `json:"event_ids"`
	TotalBlobBytes       int      `json:"total_blob_bytes"`
	Truncated            bool     `json:"truncated"`
	InlineThresholdBytes int      `json:"inline_threshold_bytes"`
}

// HandleRoomView serves GET /api/willow/rooms/{name}/view.
func (a *API) HandleRoomView(w http.ResponseWriter, r *http.Request) {
	name, ok := extractValidatedRoomName(w, r)
	if !ok {
		return
	}
	maxBytes := DefaultMaxViewBytes
	if rawMax := strings.TrimSpace(r.URL.Query().Get("max_bytes")); rawMax != "" {
		parsed, err := strconv.Atoi(rawMax)
		if err != nil || parsed < MinViewBytes || parsed > DefaultMaxViewBytes {
			writeAPIError(
				w,
				http.StatusBadRequest,
				"invalid_max_bytes",
				fmt.Sprintf("max_bytes must be an integer between %d and %d", MinViewBytes, DefaultMaxViewBytes),
				"",
			)
			return
		}
		maxBytes = parsed
	}

	rdir, err := RoomDir(name, a.RoomsRoot, a.getenv(), a.Home)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	rm, err := LoadRoom(rdir)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	view, err := rm.RenderView(maxBytes)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	md, err := rm.RenderMarkdown(maxBytes)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	remote, _ := ReadRoomRemote(rdir)

	compactedIDs := make([]string, 0)
	totalBlobBytes := 0
	for _, ev := range view.Events {
		if c, isBool := ev.Payload["compacted"].(bool); isBool && c {
			compactedIDs = append(compactedIDs, ev.EventID)
			if bb, err := extractNonNegInt(ev.Payload["blob_bytes"], "blob_bytes"); err == nil {
				totalBlobBytes += int(bb)
			}
		}
	}
	compacted := CompactedMetadata{
		Count:                len(compactedIDs),
		EventIDs:             compactedIDs,
		TotalBlobBytes:       totalBlobBytes,
		Truncated:            view.Truncated,
		InlineThresholdBytes: BlobInlineThresholdBytes,
	}

	remoteTransport := ""
	if remote != nil {
		remoteTransport = remote.Transport
	}
	var syncSt SyncStatus
	if remote != nil && a.AutoSync != nil {
		syncSt = a.AutoSync.Status(rdir)
	}

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"name":             view.RoomID,
		"room_id":          view.RoomID,
		"events":           view.Events,
		"summaries":        view.Summaries,
		"heads":            view.Heads,
		"digest":           view.Digest,
		"total_events":     view.EventCount,
		"event_count":      view.EventCount,
		"summary_count":    view.SummaryCount,
		"truncated":        view.Truncated,
		"compacted":        compacted,
		"has_remote":       remote != nil,
		"remote_transport": remoteTransport,
		"auto_sync":        syncSt.AutoSync,
		"last_sync_at":     syncSt.LastSyncAt,
		"last_sync_error":  syncSt.LastSyncError,
		"participants":     rm.Participants(),
		"last_activity":    rm.MaxHLCMS(),
		"markdown":         md,
	})
}

type postRoomRequest struct {
	Author      string         `json:"author"`
	Text        string         `json:"text"`
	Kind        string         `json:"kind"`
	Summary     *string        `json:"summary"`
	ReplyTo     string         `json:"reply_to"`
	Model       string         `json:"model"`
	Attachments []string       `json:"attachments"`
	UISurface   map[string]any `json:"ui_surface"`
	UIEvent     map[string]any `json:"ui_event"`
}

// HandleRoomPost serves POST /api/willow/rooms/{name}/post.
func (a *API) HandleRoomPost(w http.ResponseWriter, r *http.Request) {
	name, ok := extractValidatedRoomName(w, r)
	if !ok {
		return
	}
	var req postRoomRequest
	if !readBoundedJSONBody(w, r, a.postBodyCap(), &req) {
		return
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = "human"
	}
	author := strings.TrimSpace(req.Author)
	if author == "" && kind == "human" {
		author = "human"
	}
	if strings.TrimSpace(req.Text) == "" && len(req.Attachments) == 0 && req.UISurface == nil && req.UIEvent == nil && (req.Summary == nil || strings.TrimSpace(*req.Summary) == "") {
		writeAPIError(w, http.StatusBadRequest, "empty_message", "message text, attachment, ui_surface, or ui_event is required", "")
		return
	}

	rdir, err := RoomDir(name, a.RoomsRoot, a.getenv(), a.Home)
	if err != nil {
		writeRoomErr(w, err)
		return
	}

	opts := PostEventOptions{
		Author:           author,
		Text:             req.Text,
		Kind:             kind,
		ReplyTo:          strings.TrimSpace(req.ReplyTo),
		Model:            strings.TrimSpace(req.Model),
		Attachments:      req.Attachments,
		UISurface:        req.UISurface,
		UIEvent:          req.UIEvent,
		AutoHumanSummary: kind == "human",
	}
	if req.Summary != nil && strings.TrimSpace(*req.Summary) != "" {
		opts.Summary = *req.Summary
		opts.HasSummary = true
	} else if req.Summary != nil && kind != "human" {
		// Explicit empty summary on non-human event stays fail-closed.
		opts.Summary = *req.Summary
		opts.HasSummary = true
	}

	a.mu.Lock()
	ev, err := PostEvent(rdir, opts)
	if err != nil {
		a.mu.Unlock()
		writeRoomErr(w, err)
		return
	}
	rm, loadErr := LoadRoom(rdir)
	a.mu.Unlock()
	if loadErr != nil {
		writeRoomErr(w, loadErr)
		return
	}

	a.notifyMutate(name)
	if a.AutoSync != nil {
		a.AutoSync.NotifyLocalPost(rdir, ev)
	}
	if a.OnPost != nil {
		a.OnPost(name, rdir, ev)
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"event":       ev,
		"event_id":    ev.EventID,
		"room_id":     ev.RoomID,
		"digest":      rm.Digest(),
		"heads":       rm.Heads(),
		"event_count": len(rm.Delivered),
	})
}

// HandleRoomShow serves GET /api/willow/rooms/{name}/show/{event_id}.
func (a *API) HandleRoomShow(w http.ResponseWriter, r *http.Request) {
	name, ok := extractValidatedRoomName(w, r)
	if !ok {
		return
	}
	eventID := strings.TrimSpace(r.PathValue("event_id"))
	if eventID == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_event_id", "event_id is required", "")
		return
	}

	rdir, err := RoomDir(name, a.RoomsRoot, a.getenv(), a.Home)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	rm, err := LoadRoom(rdir)
	if err != nil {
		writeRoomErr(w, err)
		return
	}
	ev, err := rm.GetEvent(eventID)
	if err != nil {
		writeRoomErr(w, err)
		return
	}

	rawText := eventTextString(ev)
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"room_id":  ev.RoomID,
		"event_id": ev.EventID,
		"author":   ev.Author,
		"kind":     ev.Kind,
		"hlc_ms":   ev.HLCMS,
		"parents":  ev.Parents,
		"payload":  ev.Payload,
		"text":     rawText,
		"summary":  eventSummaryString(ev),
		"bytes":    len(rawText),
		"event":    ev,
	})
}

// HandleRoomSync serves POST /api/willow/rooms/{name}/sync.
func (a *API) HandleRoomSync(w http.ResponseWriter, r *http.Request) {
	name, ok := extractValidatedRoomName(w, r)
	if !ok {
		return
	}
	rdir, err := RoomDir(name, a.RoomsRoot, a.getenv(), a.Home)
	if err != nil {
		writeRoomErr(w, err)
		return
	}

	a.mu.Lock()
	remote, err := ReadRoomRemote(rdir)
	if err != nil {
		a.mu.Unlock()
		writeRoomErr(w, err)
		return
	}
	if remote == nil {
		a.mu.Unlock()
		writeAPIError(w, http.StatusBadRequest, "no_remote", "room has no saved remote configured in room.json", "Join via a willow:// invite URI or save a remote first.")
		return
	}
	var syncRes SyncResult
	if a.AutoSync != nil {
		syncRes, err = a.AutoSync.SyncRoomNow(rdir, *remote)
	} else {
		syncRes, err = SyncWithRemote(rdir, *remote, a.syncTimeout())
	}
	if err != nil {
		a.mu.Unlock()
		writeRoomErr(w, err)
		return
	}
	rm, loadErr := LoadRoom(rdir)
	a.mu.Unlock()
	if loadErr != nil {
		writeRoomErr(w, loadErr)
		return
	}

	var syncSt SyncStatus
	if a.AutoSync != nil {
		syncSt = a.AutoSync.Status(rdir)
	}

	a.notifyMutate(name)
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"room_id":            syncRes.RoomID,
		"transport":          syncRes.Transport,
		"pulled_events":      syncRes.PulledEvents,
		"pushed_events":      syncRes.PushedEvents,
		"pulled_summaries":   syncRes.PulledSummaries,
		"pushed_summaries":   syncRes.PushedSummaries,
		"rejected_events":    syncRes.RejectedEvents,
		"rejected_summaries": syncRes.RejectedSummaries,
		"quarantined_events": syncRes.QuarantinedEvents,
		"digest":             syncRes.Digest,
		"heads":              syncRes.Heads,
		"event_count":        len(rm.Delivered),
		"summary_count":      len(rm.Summaries),
		"auto_sync":          syncSt.AutoSync,
		"last_sync_at":       syncSt.LastSyncAt,
		"sync":               syncRes,
	})
}
