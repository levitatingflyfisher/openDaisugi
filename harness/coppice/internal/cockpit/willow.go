package cockpit

import (
	"encoding/json"
	"net/http"

	"github.com/opendaisugi/coppice/internal/willow"
)

func (s *Server) registerWillowRoutes() {
	if s.willowAPI == nil {
		return
	}
	s.willowAPI.Register(s.mux, s.willowReadGuard, s.willowWriteGuard)
}

func (s *Server) willowReadGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthorized(r) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"code":  "unauthorized",
				"error": "unauthorized: valid Bearer token or session cookie required",
			})
			return
		}
		next(w, r)
	}
}

func (s *Server) willowWriteGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthorized(r) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"code":  "unauthorized",
				"error": "unauthorized: valid Bearer token or session cookie required",
			})
			return
		}
		if !s.sameOriginOK(r) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"code":  "forbidden",
				"error": "forbidden: cross-origin request rejected",
			})
			return
		}
		next(w, r)
	}
}

func (s *Server) listWillowRooms() []willow.RoomInfo {
	if s.willowAPI == nil {
		return []willow.RoomInfo{}
	}
	rooms, err := s.willowAPI.ListLocalRooms()
	if err != nil || rooms == nil {
		return []willow.RoomInfo{}
	}
	return rooms
}

func (s *Server) refreshWillowRooms() {
	rooms := s.listWillowRooms()
	s.mu.Lock()
	s.latest.WillowRooms = rooms
	snap := s.latest
	snap.AuthRequired = s.token != ""
	snap.Controls = s.actions.Controls()
	snap.Audit = s.actions.Audit()
	snap.Pairing = s.pairingInfoLocked()
	snap.StewardReady = s.steward != nil
	snap.StewardBackends = append([]string(nil), allowedStewardBackends...)
	snap.StewardTurnCount = s.stewardStore.Count()
	s.mu.Unlock()
	s.broadcastSnapshot(snap)
}
