package distill

import (
	"daisugi-verify/internal/ctxparams"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/tracejournal"
)

// The fields lifting touches (context_params): the envelope's file lists
// and each step's command and path. Everything else is left as it is.
var (
	liftedLists = []string{"file_read", "file_write"}
	liftedSteps = []string{"command", "path"}
)

// liftRecord is context_params.lift_record: a copy of rec whose envelope
// paths and plan paths and commands carry context parameters; rec itself
// when it has no context.
func liftRecord(rec *tracejournal.Record) *tracejournal.Record {
	if len(rec.Context) == 0 {
		return rec
	}
	out := *rec
	out.Envelope = copyObject(rec.Envelope)
	if perms, ok := out.Envelope.Value("permissions").(*pyjson.Object); ok {
		for _, f := range liftedLists {
			if xs, ok := perms.Value(f).([]any); ok {
				lifted := make([]any, len(xs))
				for i, x := range xs {
					if s, isStr := x.(string); isStr {
						lifted[i] = ctxparams.LiftText(s, rec.Context)
					} else {
						lifted[i] = x
					}
				}
				perms.Set(f, lifted)
			}
		}
	}
	out.Plan = copyObject(rec.Plan)
	if steps, ok := out.Plan.Value("steps").([]any); ok {
		for _, st := range steps {
			so, ok := st.(*pyjson.Object)
			if !ok {
				continue
			}
			for _, f := range liftedSteps {
				if s, isStr := so.Value(f).(string); isStr {
					so.Set(f, ctxparams.LiftText(s, rec.Context))
				}
			}
		}
	}
	return &out
}

func liftRecords(recs []*tracejournal.Record) []*tracejournal.Record {
	out := make([]*tracejournal.Record, len(recs))
	for i, r := range recs {
		out[i] = liftRecord(r)
	}
	return out
}

func copyObject(o *pyjson.Object) *pyjson.Object { return copyValue(o).(*pyjson.Object) }

func copyValue(v any) any {
	switch x := v.(type) {
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, k := range x.Keys() {
			out.Set(k, copyValue(x.Value(k)))
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = copyValue(e)
		}
		return out
	}
	return v
}
