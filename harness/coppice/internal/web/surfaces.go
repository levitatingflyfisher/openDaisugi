package web

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/opendaisugi/coppice/internal/willow"
)

// SurfaceRecord wraps a validated A2UI v1.0 ui_surface discovered from a Willow room.
type SurfaceRecord struct {
	SurfaceID string         `json:"surface_id"`
	Title     string         `json:"title"`
	RoomName  string         `json:"room_name"`
	EventID   string         `json:"event_id"`
	Author    string         `json:"author"`
	HLCMS     int64          `json:"hlc_ms"`
	Surface   map[string]any `json:"surface"`
}

func (s *Server) surfaceRoutes() {
	s.mux.HandleFunc("GET /api/surfaces", s.guard(s.handleSurfacesList))
	s.mux.HandleFunc("POST /api/surfaces/{id}/event", s.operator(s.handleSurfaceEvent))
}

func (s *Server) discoverWillowSurfaces() []SurfaceRecord {
	rooms, err := s.listWillowRooms()
	if err != nil || len(rooms) == 0 {
		return []SurfaceRecord{}
	}
	home, _ := os.UserHomeDir()
	records := make([]SurfaceRecord, 0)
	for _, info := range rooms {
		root := s.resolveWillowRoomRoot(info.Name)
		rdir, rerr := willow.RoomDir(info.Name, root, os.Getenv, home)
		if rerr != nil {
			continue
		}
		rm, lerr := willow.LoadRoom(rdir)
		if lerr != nil {
			continue
		}
		for _, ev := range rm.OrderedEvents() {
			rawSurf, ok := ev.Payload["ui_surface"].(map[string]any)
			if !ok || rawSurf == nil {
				continue
			}
			validSurf, verr := willow.ValidateUISurface(rawSurf)
			if verr != nil {
				continue
			}
			sid, _ := validSurf["surface_id"].(string)
			title, _ := validSurf["title"].(string)
			records = append(records, SurfaceRecord{
				SurfaceID: sid,
				Title:     title,
				RoomName:  info.Name,
				EventID:   ev.EventID,
				Author:    ev.Author,
				HLCMS:     ev.HLCMS,
				Surface:   validSurf,
			})
		}
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].HLCMS != records[j].HLCMS {
			return records[i].HLCMS > records[j].HLCMS
		}
		return records[i].SurfaceID < records[j].SurfaceID
	})
	return records
}

func (s *Server) handleSurfacesList(w http.ResponseWriter, r *http.Request) {
	roomFilter := strings.TrimSpace(r.URL.Query().Get("room"))
	all := s.discoverWillowSurfaces()
	if roomFilter != "" {
		filtered := make([]SurfaceRecord, 0, len(all))
		for _, rec := range all {
			if rec.RoomName == roomFilter {
				filtered = append(filtered, rec)
			}
		}
		all = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"surfaces": all,
	})
}

func (s *Server) handleSurfaceEvent(w http.ResponseWriter, r *http.Request) {
	surfaceID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		RoomName string         `json:"room_name"`
		Author   string         `json:"author"`
		Text     string         `json:"text"`
		UIEvent  map[string]any `json:"ui_event"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "Request body must be valid JSON.")
		return
	}
	if body.UIEvent == nil {
		writeErr(w, http.StatusBadRequest, "ui_event object is required.")
		return
	}
	if _, exists := body.UIEvent["surface_id"]; !exists && surfaceID != "" {
		body.UIEvent["surface_id"] = surfaceID
	}
	cleanEv, err := willow.ValidateUIEvent(body.UIEvent)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	roomName := strings.TrimSpace(body.RoomName)
	if roomName != "" {
		validRoom, verr := willow.ValidateRoomName(roomName)
		if verr != nil {
			writeErr(w, http.StatusBadRequest, verr.Error())
			return
		}
		home, _ := os.UserHomeDir()
		root := s.resolveWillowRoomRoot(validRoom)
		rdir, rerr := willow.RoomDir(validRoom, root, os.Getenv, home)
		if rerr != nil {
			writeErr(w, http.StatusNotFound, rerr.Error())
			return
		}
		author := strings.TrimSpace(body.Author)
		if author == "" {
			author = "operator"
		}
		ev, perr := willow.PostEvent(rdir, willow.PostEventOptions{
			Author:           author,
			Text:             strings.TrimSpace(body.Text),
			Kind:             "human",
			UIEvent:          cleanEv,
			AutoHumanSummary: true,
		})
		if perr != nil {
			writeErr(w, http.StatusBadRequest, perr.Error())
			return
		}
		if s.willowAutoSync != nil {
			s.willowAutoSync.NotifyLocalPost(rdir, ev)
		}
		if s.opts.WillowResponder != nil {
			s.opts.WillowResponder.HandleEventAsync(rdir, ev)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"room":     validRoom,
			"event_id": ev.EventID,
			"ui_event": cleanEv,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"ui_event": cleanEv,
	})
}
