package server

import (
	"maps"
	"regexp"
)

// plainLabel is a label a pane may learn as COPPICE_PANE_LABEL: 3 to 64
// letters, digits, dots, dashes and underscores.
var plainLabel = regexp.MustCompile(`^[A-Za-z0-9._-]{3,64}$`)

// withPaneLabel is env with COPPICE_PANE_LABEL set to the pane's label
// when it is a plain name, and to "" otherwise, which removes it, however
// the request or the server's own environment set it (pane.BuildEnv). It
// is a hint for capture (tend context), never
// an identity: the server knows a pane by its connection and its live
// record, not by this. env itself is not changed.
func withPaneLabel(env map[string]string, label string) map[string]string {
	out := maps.Clone(env)
	if out == nil {
		out = map[string]string{}
	}
	out["COPPICE_PANE_LABEL"] = ""
	if plainLabel.MatchString(label) {
		out["COPPICE_PANE_LABEL"] = label
	}
	return out
}
