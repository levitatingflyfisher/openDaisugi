package capture

import (
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/tracejournal"
)

// Origin is hook.capture_origin: the trace origin of a captured session.
// It is fenced when any record's origin is fenced (a mixed session is
// fenced) or cannot be read (fail closed: any origin that does not say
// "fenced": false). The workspace is the first fenced record's, when it
// names one as text. nil when no record is fenced.
func Origin(records []*pyjson.Object) *pyjson.Object {
	for _, r := range records {
		o, has := r.Get("origin")
		if !has {
			continue
		}
		if o == nil || tracejournal.IsFencedOrigin(o) {
			if obj, ok := o.(*pyjson.Object); ok && obj.Value("fenced") == true {
				if ws, ok := obj.Value("workspace").(string); ok {
					return pyjson.NewObject().Set("fenced", true).Set("workspace", ws)
				}
			}
			return pyjson.NewObject().Set("fenced", true)
		}
	}
	return nil
}
