package cli

import (
	"os"
	"strconv"
	"strings"

	"github.com/opendaisugi/coppice/internal/config"
)

// contextCeilingSetting resolves the server's context ceiling from
// COPPICE_CONTEXT_CEILING, else coppice.toml's context_ceiling, else
// config.DefaultContextCeiling (150,000). A value of 0 disables enforcement
// (mapped to -1 on server.Config so zero stays the default).
func contextCeilingSetting() int {
	if raw, ok := os.LookupEnv("COPPICE_CONTEXT_CEILING"); ok && strings.TrimSpace(raw) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			if n <= 0 {
				return -1
			}
			return n
		}
	}
	if cfg, ok, err := config.Load(); err == nil && ok {
		if n := cfg.ContextCeilingN(); n <= 0 {
			return -1
		} else {
			return n
		}
	}
	return config.DefaultContextCeiling
}
