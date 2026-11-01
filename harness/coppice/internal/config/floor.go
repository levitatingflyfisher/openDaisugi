package config

import (
	"path/filepath"
	"strings"
)

// Floor is the [floor] table: how the floor names things.
//
//	[floor.ventures]
//	"lead-acme" = "Acme"
//
// ventures maps a folder's base name to the name of the venture a pane in
// that folder works for. The floor shows a pane as its label and its
// venture, and a group of panes by the venture.
type Floor struct {
	Ventures map[string]string `toml:"ventures,omitempty"`
	// StatusPage is the path of the steward's status page, a Markdown file
	// the hourly roll rewrites. The floor's Status view shows it, read
	// only. Empty: no Status page.
	StatusPage string `toml:"status_page,omitempty"`
}

// LeadPrefix starts the base name of a lead's folder. A folder with no
// [floor.ventures] entry is named by its base name with LeadPrefix removed.
const LeadPrefix = "lead-"

// Venture is the venture a pane in cwd works for: name, its display name,
// and dir, the folder that names it. The nearest folder at or above cwd
// with a [floor.ventures] entry names it. With none, the nearest folder
// whose base name starts with LeadPrefix names it, with the prefix removed.
// With neither, cwd names itself by its base name. An empty cwd has no
// venture.
func (c Config) Venture(cwd string) (name, dir string) {
	if strings.TrimSpace(cwd) == "" {
		return "", ""
	}
	clean := filepath.Clean(cwd)
	for d := clean; ; d = filepath.Dir(d) {
		if v := strings.TrimSpace(c.Floor.Ventures[filepath.Base(d)]); v != "" {
			return v, d
		}
		if up := filepath.Dir(d); up == d {
			break
		}
	}
	for d := clean; ; d = filepath.Dir(d) {
		if b := filepath.Base(d); strings.HasPrefix(b, LeadPrefix) && len(b) > len(LeadPrefix) {
			return strings.TrimPrefix(b, LeadPrefix), d
		}
		if up := filepath.Dir(d); up == d {
			break
		}
	}
	return filepath.Base(clean), clean
}
