package server

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// COPPICE_PANE_LABEL (tend context): a pane
// learns its own label when it is a plain name, so capture can record a
// session's lead. It is a hint, not an identity: the server sets it, a
// request never does, and a label that is not a plain name leaves it unset.
func TestAPaneLearnsItsLabelOnlyWhenItIsAPlainName(t *testing.T) {
	long := strings.Repeat("k", 65)
	for _, c := range []struct {
		name, label string
		env         map[string]string
		want        string
	}{
		{"a plain name", "alpha", nil, "alpha"},
		{"dots, dashes and underscores", "lead-worker_2.b", nil, "lead-worker_2.b"},
		{"a space", "auth fix", nil, ""},
		{"a slash", "a/b", nil, ""},
		{"too short", "ab", nil, ""},
		// coppice cuts every label to 64 runes (cleanLabel) before the pane
		// starts, so the pane's label is the cut one.
		{"a long label, cut to 64", long, nil, long[:64]},
		{"a request cannot set it", "auth fix", map[string]string{"COPPICE_PANE_LABEL": "evil"}, ""},
		{"a request cannot change it", "alpha", map[string]string{"COPPICE_PANE_LABEL": "evil"}, "alpha"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newPaneServer(t)
			dir := t.TempDir()
			out := filepath.Join(dir, "label")
			req := map[string]any{"id": "1", "cmd": "pane.create", "cwd": dir, "kind": "pty", "label": c.label,
				"cmd_argv": []string{"sh", "-c", `printf '[%s]' "$COPPICE_PANE_LABEL" > ` + out + `; exec sleep 600`}}
			if c.env != nil {
				req["env"] = c.env
			}
			b, _ := json.Marshal(req)
			result(t, roundTrip(t, s, string(b))[0])
			if got := waitForFile(t, out); got != "["+c.want+"]" {
				t.Fatalf("the pane's COPPICE_PANE_LABEL is %s, want [%s]", got, c.want)
			}
		})
	}
}

func TestALabelOverSixtyFourIsNotExported(t *testing.T) {
	if got := withPaneLabel(nil, strings.Repeat("k", 65))["COPPICE_PANE_LABEL"]; got != "" {
		t.Fatalf("a 65-character label was exported: %q", got)
	}
	in := map[string]string{"K": "v"}
	if withPaneLabel(in, "alpha"); len(in) != 1 {
		t.Fatalf("withPaneLabel changed the map it was given: %v", in)
	}
}

func TestThePaneLabelIsPinnedForAFencedPane(t *testing.T) {
	if env := pinFencedEnv(map[string]string{"COPPICE_PANE_LABEL": "evil", "K": "v"}); env["COPPICE_PANE_LABEL"] != "" {
		t.Fatalf("a fenced pane's request set its label: %v", env)
	}
}
