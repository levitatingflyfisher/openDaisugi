package cockpit

import (
	"embed"
	"io/fs"
)

//go:embed all:ui
var embeddedUIRaw embed.FS

// EmbeddedUI returns the rooted filesystem for the 6-skin modular cockpit UI.
func EmbeddedUI() fs.FS {
	sub, err := fs.Sub(embeddedUIRaw, "ui")
	if err != nil {
		return nil
	}
	return sub
}
