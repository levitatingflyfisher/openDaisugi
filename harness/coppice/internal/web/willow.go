package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/opendaisugi/coppice/internal/willow"
)

func expandUserPath(raw, home string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" && home != "" {
		return filepath.Clean(home)
	}
	if strings.HasPrefix(p, "~/") && home != "" {
		return filepath.Clean(filepath.Join(home, p[2:]))
	}
	return filepath.Clean(p)
}

// willowRoomsRoots returns the ordered, deduplicated list of local Willow room
// roots to scan. When Options.WillowRoomsRoot is set explicitly (such as in
// isolated unit tests), ONLY that root is returned.
func (s *Server) willowRoomsRoots() []string {
	if root := strings.TrimSpace(s.opts.WillowRoomsRoot); root != "" {
		return []string{filepath.Clean(root)}
	}

	home, _ := os.UserHomeDir()
	seen := make(map[string]struct{}, 8)
	roots := make([]string, 0, 8)
	addDir := func(dir string) {
		clean := expandUserPath(dir, home)
		if clean == "" || clean == "." {
			return
		}
		if _, exists := seen[clean]; exists {
			return
		}
		seen[clean] = struct{}{}
		roots = append(roots, clean)
	}
	addRoomsUnder := func(base string) {
		clean := expandUserPath(base, home)
		if clean == "" || clean == "." {
			return
		}
		addDir(filepath.Join(clean, "rooms"))
	}

	if dataDir := strings.TrimSpace(daisugiDataDir()); dataDir != "" {
		addRoomsUnder(dataDir)
	}
	if odHome := strings.TrimSpace(os.Getenv("OPENDAISUGI_HOME")); odHome != "" {
		addRoomsUnder(odHome)
	}
	if dsDir := strings.TrimSpace(os.Getenv("DAISUGI_DATA_DIR")); dsDir != "" {
		addRoomsUnder(dsDir)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		addDir(filepath.Join(expandUserPath(xdg, home), "opendaisugi", "rooms"))
	}
	if defRoot := strings.TrimSpace(willow.DefaultRoomsRoot("", os.Getenv, home)); defRoot != "" {
		addDir(defRoot)
	}
	if pandoDir := strings.TrimSpace(os.Getenv("PANDO_DATA_DIR")); pandoDir != "" {
		addRoomsUnder(pandoDir)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		addDir(filepath.Join(expandUserPath(xdg, home), "pando", "rooms"))
	}
	if home != "" {
		addDir(filepath.Join(home, ".opendaisugi", "rooms"))
		addDir(filepath.Join(home, ".local", "share", "pando", "rooms"))
		addDir(filepath.Join(home, ".local", "share", "opendaisugi", "rooms"))
	}
	return roots
}

func (s *Server) willowRoomsRoot() string {
	roots := s.willowRoomsRoots()
	if len(roots) > 0 {
		return roots[0]
	}
	return ""
}

// listWillowRooms scans all discovered Willow room roots and returns a
// deduplicated list sorted by most recent activity, then room name.
func (s *Server) listWillowRooms() ([]willow.RoomInfo, error) {
	roots := s.willowRoomsRoots()
	if len(roots) == 0 {
		return []willow.RoomInfo{}, nil
	}
	home, _ := os.UserHomeDir()
	seen := make(map[string]struct{})
	merged := make([]willow.RoomInfo, 0)
	for _, root := range roots {
		listed, err := willow.ListRooms(root, os.Getenv, home)
		if err != nil {
			continue
		}
		for _, info := range listed {
			if _, dup := seen[info.Name]; dup {
				continue
			}
			seen[info.Name] = struct{}{}
			if info.HasRemote && s.willowAutoSync != nil {
				if rdir, rerr := willow.RoomDir(info.Name, root, os.Getenv, home); rerr == nil {
					st := s.willowAutoSync.Status(rdir)
					info.AutoSync = st.AutoSync
					info.LastSyncAt = st.LastSyncAt
					info.LastSyncError = st.LastSyncError
				}
			}
			merged = append(merged, info)
		}
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].LastActivity != merged[j].LastActivity {
			return merged[i].LastActivity > merged[j].LastActivity
		}
		return merged[i].Name < merged[j].Name
	})
	return merged, nil
}

// resolveWillowRoomRoot returns the first configured root containing name/room.json,
// falling back to the primary root so missing rooms report standard 404 errors.
func (s *Server) resolveWillowRoomRoot(name string) string {
	valid, err := willow.ValidateRoomName(name)
	if err != nil {
		return s.willowRoomsRoot()
	}
	home, _ := os.UserHomeDir()
	for _, root := range s.willowRoomsRoots() {
		rdir, rerr := willow.RoomDir(valid, root, os.Getenv, home)
		if rerr != nil {
			continue
		}
		if st, serr := os.Stat(filepath.Join(rdir, "room.json")); serr == nil && !st.IsDir() {
			return root
		}
	}
	return s.willowRoomsRoot()
}

func writeWillowErrorJSON(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":    false,
		"code":  code,
		"error": msg,
	})
}

func hasRawRoomTraversal(r *http.Request) bool {
	raw := strings.ToLower(r.URL.EscapedPath())
	return strings.Contains(raw, "%2f") || strings.Contains(raw, "%5c") || strings.Contains(raw, "..")
}

func (s *Server) handleWillowMalformedPath(w http.ResponseWriter, r *http.Request) {
	if hasRawRoomTraversal(r) {
		writeWillowErrorJSON(w, http.StatusBadRequest, "invalid_room_name", "invalid room name: path traversal is not allowed")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/willow/rooms/")
	seg, _, _ := strings.Cut(rest, "/")
	if seg != "" {
		if decoded, err := url.PathUnescape(seg); err == nil {
			seg = decoded
		}
		if _, err := willow.ValidateRoomName(seg); err != nil {
			code, _ := willow.ErrorCodeAndHint(err)
			writeWillowErrorJSON(w, http.StatusBadRequest, code, err.Error())
			return
		}
	}
	writeWillowErrorJSON(w, http.StatusNotFound, "not_found", "unknown willow room route")
}

func (s *Server) willowRoutes() {
	var mu sync.Mutex
	apis := make(map[string]*willow.API)
	apiForRoot := func(root string) *willow.API {
		mu.Lock()
		defer mu.Unlock()
		if existing, ok := apis[root]; ok {
			return existing
		}
		created := &willow.API{
			RoomsRoot: root,
			AutoSync:  s.willowAutoSync,
		}
		if s.opts.WillowResponder != nil {
			resp := s.opts.WillowResponder
			created.OnPost = func(_ string, roomDir string, ev willow.RoomEvent) {
				resp.HandleEventAsync(roomDir, ev)
			}
			created.OnRoomAdded = func(_ string, roomDir string, joined bool) {
				if joined {
					// Immediately scan a newly joined room for any pulled human posts.
					go func() {
						_, _ = resp.ScanRoom(context.Background(), roomDir)
					}()
				}
				if s.willowAutoSync != nil {
					go s.willowAutoSync.ScanOnce(context.Background(), []string{root})
				}
			}
		} else if s.willowAutoSync != nil {
			created.OnRoomAdded = func(_ string, _ string, _ bool) {
				go s.willowAutoSync.ScanOnce(context.Background(), []string{root})
			}
		}
		apis[root] = created
		return created
	}

	s.mux.HandleFunc("GET /api/willow/rooms", s.guard(func(w http.ResponseWriter, _ *http.Request) {
		rooms, err := s.listWillowRooms()
		if err != nil {
			code, _ := willow.ErrorCodeAndHint(err)
			writeWillowErrorJSON(w, http.StatusBadRequest, code, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":    true,
			"rooms": rooms,
		})
	}))

	s.mux.HandleFunc("POST /api/willow/rooms", s.guard(func(w http.ResponseWriter, r *http.Request) {
		apiForRoot(s.willowRoomsRoot()).HandleCreateOrJoinRoom(w, r)
	}))

	s.mux.HandleFunc("GET /api/willow/rooms/{name}/view", s.guard(func(w http.ResponseWriter, r *http.Request) {
		apiForRoot(s.resolveWillowRoomRoot(r.PathValue("name"))).HandleRoomView(w, r)
	}))

	s.mux.HandleFunc("POST /api/willow/rooms/{name}/post", s.guard(func(w http.ResponseWriter, r *http.Request) {
		apiForRoot(s.resolveWillowRoomRoot(r.PathValue("name"))).HandleRoomPost(w, r)
	}))

	s.mux.HandleFunc("GET /api/willow/rooms/{name}/show/{event_id}", s.guard(func(w http.ResponseWriter, r *http.Request) {
		apiForRoot(s.resolveWillowRoomRoot(r.PathValue("name"))).HandleRoomShow(w, r)
	}))

	s.mux.HandleFunc("POST /api/willow/rooms/{name}/sync", s.guard(func(w http.ResponseWriter, r *http.Request) {
		apiForRoot(s.resolveWillowRoomRoot(r.PathValue("name"))).HandleRoomSync(w, r)
	}))

	s.mux.HandleFunc("/api/willow/rooms/", s.guard(s.handleWillowMalformedPath))
}
