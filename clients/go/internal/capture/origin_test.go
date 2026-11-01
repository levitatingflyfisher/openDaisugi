package capture

import (
	"testing"

	"daisugi-verify/internal/pyjson"
)

// hook.capture_origin (tests/test_capture_origin.py): a session is fenced
// when any record's origin is fenced or cannot be read; a mixed session is
// fenced; the workspace is the first fenced record's, when it is text.
func TestTheSessionOrigin(t *testing.T) {
	ws := "/work/proj"
	fenced := func() any { return pyjson.NewObject().Set("fenced", true).Set("workspace", ws) }
	for _, c := range []struct {
		name    string
		origins []any // nil: no origin key
		want    string
	}{
		{"none", []any{nil, nil}, "null"},
		{"fenced", []any{fenced()}, `{"fenced": true, "workspace": "/work/proj"}`},
		{"mixed", []any{nil, fenced()}, `{"fenced": true, "workspace": "/work/proj"}`},
		{"unreadable", []any{"odd"}, `{"fenced": true}`},
		{"workspace not text", []any{pyjson.NewObject().Set("workspace", pyjson.Int{Text: "5"})}, `{"fenced": true}`},
		{"unfenced", []any{pyjson.NewObject().Set("fenced", false)}, "null"},
	} {
		var recs []*pyjson.Object
		for _, o := range c.origins {
			r := pyjson.NewObject().Set("step_type", "shell").Set("command", "ls")
			if o != nil {
				r.Set("origin", o)
			}
			recs = append(recs, r)
		}
		got := "null"
		if o := Origin(recs); o != nil {
			got = pyjson.Dumps(o, false)
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
