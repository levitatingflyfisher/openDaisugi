package tracejournal

import (
	"fmt"
	"os"
	"regexp"
	"strconv"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pyyaml"
)

var traceIDRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+\n?\z`)

// LogJob is Journal.log_job: the one trace of a job's run. run is the
// run's record: its id, date and status, and one entry per step with
// hashes, never text. The body carries job (the job's name), job_run and
// origin. A run that waited for an answer and went on is written again
// under the same trace id, so a run has one trace.
//
// The index row's run_status is "job": the distiller takes rows whose
// status is succeeded or empty, so it leaves a job's trace alone.
func (j *Journal) LogJob(job string, run, env, plan, result, origin *pyjson.Object, traceID, createdAt string) error {
	if !traceIDRe.MatchString(traceID) {
		return fmt.Errorf("Invalid trace_id %s: must contain only alphanumeric characters, hyphens, underscores, and dots",
			pyjson.Repr(traceID))
	}
	task := "job " + job
	payload := pyjson.NewObject().Set("id", traceID).Set("created_at", createdAt).Set("task", task).
		Set("envelope", JSONMode(env)).Set("plan", JSONMode(plan)).Set("result", JSONMode(result)).
		Set("job", job).Set("job_run", run).Set("origin", origin)
	text, why := pyyaml.SafeDump(payload)
	if why != nil {
		return fmt.Errorf("%w: %s", ErrUnreadable, why.Why)
	}
	steps := asList(run.Value("steps"))
	var failed any
	durations := make([]float64, 0, len(steps))
	for _, s := range steps {
		o, _ := s.(*pyjson.Object)
		if o == nil {
			continue
		}
		if failed == nil && o.Value("status") == "failed" {
			failed = o.Value("step")
		}
		durations = append(durations, jobFloat(o.Value("duration_ms")))
	}
	okInt := 0
	if st := run.Value("status"); result.Value("ok") == true && (st == "succeeded" || st == "waiting") {
		okInt = 1
	}
	violations := []any{}
	for _, v := range asList(result.Value("violations")) {
		violations = append(violations, JSONMode(v))
	}
	// YAML before SQLite, as Log writes them.
	if err := os.WriteFile(j.TracePath(traceID), []byte(text), 0o666); err != nil {
		return err
	}
	_, err := j.db.Exec("INSERT OR REPLACE INTO traces "+
		"(id, created_at, task, plan_id, envelope_id, ok, duration_ms, "+
		" violations_json, run_id, run_status, failed_step_id, total_duration_ms) "+
		"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		traceID, createdAt, task, plan.Value("id"), env.Value("id"), okInt,
		floatOf(result.Value("duration_ms")), pyjson.Dumps(violations, true),
		fmt.Sprintf("%s/%s", job, pyStr(run.Value("id"))), "job", failed, pyjson.SumFloats(durations))
	return err
}

func pyStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return "None"
	}
	return pyjson.Dumps(v, false)
}

// jobFloat is float(v or 0.0) for a step's duration.
func jobFloat(v any) float64 {
	if i, ok := v.(pyjson.Int); ok {
		f, _ := strconv.ParseFloat(i.Text, 64)
		return f
	}
	return floatOf(v)
}
