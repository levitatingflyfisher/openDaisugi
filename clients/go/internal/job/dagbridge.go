package job

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/dagcompile"
	"daisugi-verify/internal/pyjson"
)

// ToDAG converts a job folder (job.yaml + envelope.yaml + runs/) into a
// unified dagcompile.DAG ready for inspection, compilation, fusion, or
// dag.v1 JSON export.
func ToDAG(jobDir string) (*dagcompile.DAG, error) {
	j, problems := LoadJob(jobDir)
	if j == nil || len(problems) > 0 {
		return nil, fmt.Errorf("invalid job in %s: %s", jobDir, strings.Join(problems, "; "))
	}
	env, envErr := ReadEnvelope(jobDir)
	dag := dagcompile.NewDAG("job-"+j.Name, j.Name, "job")
	if env != nil && envErr == "" {
		vCopy := env.V
		dag.Envelope = &vCopy
		dag.EnvelopeID = env.V.ID
	}

	runs := LoadRuns(jobDir)
	stepHits := map[string]int{}
	stepMisses := map[string]int{}
	for _, r := range runs {
		if pyjson.Truthy(r.Value("dry_run")) {
			continue
		}
		for _, s := range j.Steps {
			entry := entryOf(r, s.ID)
			if entry == nil {
				continue
			}
			switch text(entry, "status") {
			case "ok", "answered":
				stepHits[s.ID]++
			case "failed", "rejected":
				stepMisses[s.ID]++
			}
		}
	}

	for _, s := range StepOrder(j) {
		node := stepToNode(j, s, dag.EnvelopeID)
		node.Stats.Hits = stepHits[s.ID]
		node.Stats.Misses = stepMisses[s.ID]
		dag.AddNode(node)
	}
	dag.RebuildEdges()
	dag.RefreshMetrics()
	return dag, nil
}

func stepToNode(j *Job, s *Step, envID string) *dagcompile.Node {
	var kind dagcompile.NodeKind
	var tier dagcompile.CompileTier
	switch s.Kind {
	case "llm":
		kind = dagcompile.KindLLM
		tier = dagcompile.TierFrontier
	case "script":
		kind = dagcompile.KindScript
		tier = dagcompile.TierPlainScript
		if s.PromotedFrom != nil {
			if ct, ok := s.PromotedFrom.Value("compile_tier").(string); ok && ct != "" {
				tier = dagcompile.CompileTier(ct)
			}
		}
	case "human":
		kind = dagcompile.KindHuman
		tier = dagcompile.TierHuman
	default:
		kind = dagcompile.KindScript
		tier = dagcompile.TierPlainScript
	}

	inputs := make([]dagcompile.Port, 0, len(s.Inputs))
	for i, p := range s.Inputs {
		inputs = append(inputs, dagcompile.Port{
			Name: fmt.Sprintf("in_%d", i),
			Path: p,
			Type: inferPortType(p),
		})
	}
	outputs := make([]dagcompile.Port, 0, len(s.Outputs))
	for i, p := range s.Outputs {
		outputs = append(outputs, dagcompile.Port{
			Name: fmt.Sprintf("out_%d", i),
			Path: p,
			Type: inferPortType(p),
		})
	}

	node := &dagcompile.Node{
		ID:         s.ID,
		Label:      s.ID,
		Kind:       kind,
		Tier:       tier,
		Model:      s.Model,
		Inputs:     inputs,
		Outputs:    outputs,
		DependsOn:  append([]string{}, s.DependsOn...),
		EnvelopeID: envID,
		Tools:      append([]string{}, s.Tools...),
		RedoTarget: s.Redo,
		Question:   s.Question,
	}
	if s.Prompt != "" {
		if raw, err := os.ReadFile(within(j.Dir, s.Prompt)); err == nil {
			node.Prompt = string(raw)
		}
	}
	if s.Schema != "" {
		if raw, err := os.ReadFile(within(j.Dir, s.Schema)); err == nil {
			var sch map[string]any
			if json.Unmarshal(raw, &sch) == nil {
				node.OutputSchema = sch
			}
		}
	}
	if s.Kind == "script" {
		prog := ScriptProgram(s)
		sc := &dagcompile.CompiledScript{
			Form:       callimprove.FormPlainScript,
			Program:    prog,
			RunCommand: s.Run,
		}
		if prog != "" {
			if raw, err := os.ReadFile(within(j.Dir, prog)); err == nil {
				sc.Source = string(raw)
				sc.SHA256 = callimprove.ScriptSHA256(sc.Source)
			}
		}
		if tier == dagcompile.TierCPUARC {
			sc.Form = callimprove.FormParamScript
		}
		node.Script = sc
	}
	node.SyncDerived()
	return node
}

func inferPortType(path string) string {
	switch {
	case strings.HasSuffix(path, ".json"):
		return "json"
	case strings.HasSuffix(path, ".yaml"), strings.HasSuffix(path, ".yml"):
		return "yaml"
	case strings.HasSuffix(path, ".md"), strings.HasSuffix(path, ".txt"):
		return "text"
	default:
		return "file"
	}
}

// StepHistories extracts historical ExecutionRecords for every llm step
// from a job's recorded non-dry runs so dagcompile can compile them.
func StepHistories(jobDir string) (map[string][]dagcompile.ExecutionRecord, error) {
	j, problems := LoadJob(jobDir)
	if j == nil || len(problems) > 0 {
		return nil, fmt.Errorf("invalid job in %s: %s", jobDir, strings.Join(problems, "; "))
	}
	out := map[string][]dagcompile.ExecutionRecord{}
	runs := LoadRuns(jobDir)
	for _, r := range runs {
		if pyjson.Truthy(r.Value("dry_run")) {
			continue
		}
		for _, s := range j.Steps {
			if s.Kind != "llm" {
				continue
			}
			pairs := pairsOf(r, s.ID)
			for idx, p := range pairs {
				out[s.ID] = append(out[s.ID], pairToRecord(j.Dir, s, p, idx))
			}
		}
	}
	return out, nil
}

func pairToRecord(jobDir string, step *Step, p pair, idx int) dagcompile.ExecutionRecord {
	var inParts []string
	for _, row := range p.inputs {
		if r, _ := row.(*pyjson.Object); r != nil {
			inParts = append(inParts, blobText(jobDir, text(r, "sha256")))
		}
	}
	userText := strings.Join(inParts, "\n")
	sysPrompt := blobText(jobDir, p.promptSHA)
	output := blobText(jobDir, text(p.output, "sha256"))
	ts := time.Unix(int64(runNumber(p.run)*60+idx), 0).UTC()
	return dagcompile.ExecutionRecord{
		RunID:        p.run,
		Timestamp:    ts,
		SystemPrompt: sysPrompt,
		UserInput:    userText,
		Output:       output,
		Model:        step.Model,
		Fenced:       p.fenced,
	}
}

// promoteViaDAGCompile delegates a near-repeat (or DAGCompile-enabled) llm
// step into the unified dagcompile.CompileNode pipeline, writing the
// verified pure-stdlib wrapper script and recording the revision cleanly.
func (c *check) promoteViaDAGCompile(pairs []pair, attempts *attemptList) bool {
	job, step := c.job, c.step
	program := promotedDir + "/" + step.ID + ".py"
	if why := envelopeRefuses(job, step, program, pairs[len(pairs)-1]); why != "" {
		c.line("not promoted: %s", why)
		return false
	}
	env, bad := ReadEnvelope(job.Dir)
	if env == nil {
		c.line("not promoted: %s", bad)
		return false
	}

	node := stepToNode(job, step, env.V.ID)
	records := make([]dagcompile.ExecutionRecord, 0, len(pairs))
	for i, p := range pairs {
		records = append(records, pairToRecord(job.Dir, step, p, i))
	}

	opts := *c.opts.DAGCompile
	if opts.Envelope == nil {
		vCopy := env.V
		opts.Envelope = &vCopy
	}
	if opts.MinRuns <= 0 {
		opts.MinRuns = len(records)
	}
	if opts.AllowFenced || (c.opts.Origin != nil && c.opts.Executors != nil) {
		opts.AllowFenced = true
	}

	res, err := dagcompile.CompileNode(context.Background(), node, records, opts)
	if err != nil {
		attempts.add(obj().Set("at_run", c.lastRun).Set("ok", false).Set("reason", err.Error()))
		c.line("not promoted: dagcompile error: %s", err.Error())
		return false
	}
	if !res.Promoted || node.Script == nil || strings.TrimSpace(node.Script.Source) == "" {
		attempts.add(obj().Set("at_run", c.lastRun).Set("ok", false).Set("reason", res.Reason))
		c.line("not promoted: %s", res.Reason)
		return false
	}

	wrapper, werr := buildJobScriptWrapper(node.Script)
	if werr != nil {
		attempts.add(obj().Set("at_run", c.lastRun).Set("ok", false).Set("reason", werr.Error()))
		c.line("not promoted: %s", werr.Error())
		return false
	}

	newRaw, _ := promotedRaw(job, step, program, c.lastRun, "dagcompile")
	if pf, ok := newRaw.Value("promoted_from").(*pyjson.Object); ok {
		pf.Set("compile_tier", string(node.Tier))
		pf.Set("script_sha256", node.Script.SHA256)
	}

	target := filepath.Join(job.Dir, program)
	_ = os.MkdirAll(filepath.Dir(target), 0o777)
	_ = os.WriteFile(target, []byte(wrapper), 0o666)
	_ = os.Chmod(target, 0o755)

	distinct := map[string]bool{}
	for _, p := range pairs {
		distinct[p.run] = true
	}
	n := len(distinct)
	how := writeRevision(job, step.ID, newRaw, []string{program},
		fmt.Sprintf("job %s: promote step %s via dagcompile (%s, %s)", job.Name, step.ID, node.Tier, plural(n, "run")))
	attempts.add(obj().Set("at_run", c.lastRun).Set("ok", true).Set("compile_tier", string(node.Tier)))
	c.report.Promoted = append(c.report.Promoted, step.ID)
	c.line("promoted via dagcompile (%s) to %s: verified %s (%s)", node.Tier, program, plural(n, "run"), how)
	return false
}

// buildJobScriptWrapper wraps a verified pure-stdlib solve(params) script
// into a CLI script matching job.yaml's `<script> <out_path> <in_paths...>`
// calling convention.
func buildJobScriptWrapper(sc *dagcompile.CompiledScript) (string, error) {
	paramsJSON, err := json.Marshal(sc.Params)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("#!/usr/bin/env python3\n")
	b.WriteString("# Synthesized and verified by openDaisugi dagcompile (")
	b.WriteString(sc.Form)
	b.WriteString(", sha256=")
	b.WriteString(sc.SHA256)
	b.WriteString(")\n")
	b.WriteString("import json, re, sys\n\n")
	b.WriteString(sc.Source)
	if !strings.HasSuffix(sc.Source, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("\n_SPECS = json.loads(" + fmt.Sprintf("%q", string(paramsJSON)) + ")\n")
	b.WriteString(`
def _lookup_jpath(root, path):
    p = path.strip()
    if p.startswith("$"):
        p = p[1:]
    if p.startswith("."):
        p = p[1:]
    cur = root
    for seg in p.split("."):
        if not seg:
            continue
        if isinstance(cur, dict) and seg in cur:
            cur = cur[seg]
        else:
            return False, None
    return True, cur

def _coerce(typ, raw):
    t = (typ or "string").lower()
    if t in ("int", "integer"):
        return int(str(raw).replace(",", "").strip())
    if t in ("float", "double", "number"):
        return float(str(raw).replace(",", "").strip())
    if t in ("bool", "boolean"):
        if isinstance(raw, bool):
            return raw
        return str(raw).strip().lower() in ("true", "1", "yes")
    return str(raw)

def _extract(text):
    if not _SPECS:
        return {"user": text}
    try:
        parsed = json.loads(text)
    except Exception:
        parsed = None
    out = {}
    for sp in _SPECS:
        found, raw = False, None
        jp = sp.get("jsonpath") or ""
        if jp and parsed is not None:
            found, raw = _lookup_jpath(parsed, jp)
        pat = sp.get("pattern") or ""
        if not found and pat:
            m = re.search(pat, text)
            if m:
                raw = m.group(1) if m.groups() else m.group(0)
                found = True
        if found:
            out[sp["name"]] = _coerce(sp.get("type"), raw)
        elif sp.get("required"):
            raise ValueError("missing required param: " + sp["name"])
    return out

if __name__ == "__main__":
    out_path = sys.argv[1]
    parts = [open(p, encoding="utf-8").read() for p in sys.argv[2:]]
    res = solve(_extract("\n".join(parts)))
    text = res if isinstance(res, str) else json.dumps(res)
    with open(out_path, "w", encoding="utf-8") as fh:
        fh.write(text)
`)
	return b.String(), nil
}
