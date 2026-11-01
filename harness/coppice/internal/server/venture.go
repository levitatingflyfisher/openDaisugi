package server

import (
	"os"
	"time"

	"github.com/opendaisugi/coppice/internal/config"
)

// venturesCache is the config the venture names came from, and the size
// and time of the file it was read from. A pane.list reads the file again
// only when it changed, so an edit to [floor.ventures] shows on the next
// list with no restart.
type venturesCache struct {
	read bool
	path string
	mod  time.Time
	size int64
	cfg  config.Config
}

// ventureOf is the venture of a pane in cwd: its display name and the
// folder that names it (config.Venture). A config that does not load names
// every pane by its folder.
func (s *Server) ventureOf(cwd string) (name, dir string) {
	return s.venturesConfig().Venture(cwd)
}

// venturesConfig is coppice.toml as read now, from the cache when the file
// has not changed.
func (s *Server) venturesConfig() config.Config {
	s.venturesMu.Lock()
	defer s.venturesMu.Unlock()
	path := config.Path()
	var mod time.Time
	var size int64 = -1
	if fi, err := os.Stat(path); err == nil {
		mod, size = fi.ModTime(), fi.Size()
	}
	c := &s.ventures
	if c.read && c.path == path && c.mod.Equal(mod) && c.size == size {
		return c.cfg
	}
	cfg, _, err := config.Load()
	if err != nil {
		cfg = config.Config{}
	}
	*c = venturesCache{read: true, path: path, mod: mod, size: size, cfg: cfg}
	return cfg
}
