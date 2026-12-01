package pane

import "strings"

// MediaHandlePrefix starts every attachment a pane harness may be handed.
const MediaHandlePrefix = "media://sha256:"

// IsMediaHandle reports whether s is exactly media://sha256:<64 lower hex>.
// It is the only attachment form coppice passes to a harness: a file path
// would make the harness read that file itself, outside its warden.
func IsMediaHandle(s string) bool {
	hex, ok := strings.CutPrefix(s, MediaHandlePrefix)
	if !ok || len(hex) != 64 {
		return false
	}
	for i := 0; i < len(hex); i++ {
		c := hex[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
