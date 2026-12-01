package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"daisugi-verify/internal/config"
	"daisugi-verify/internal/distill"
	"daisugi-verify/internal/pathways"
	"daisugi-verify/internal/tracejournal"
	"daisugi-verify/pando"
)

// The tend after auto-tend's conversions, staged. The words
// and the order are the oracle's auto_tend module and _auto_tend_stages.

// paidModel is auto_tend.PAID_MODEL.
const paidModel = "anthropic/claude-sonnet-4-20250514"

// autoTendState is auto_tend.STATE_FILE.
const autoTendState = ".auto-tend-state.json"

// tendModel is auto_tend.TendModel: the model a background tend runs on.
type tendModel struct {
	Model   string
	BaseURL string
	Local   bool
	Source  string
}

// tier1Model is auto_tend._tier1: the model `daisugi tiers setup` wrote.
func tier1Model(dataDir string) (model, baseURL string, ok bool) {
	b, err := os.ReadFile(filepath.Join(dataDir, "local_tier1.json"))
	if err != nil {
		return "", "", false
	}
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil {
		return "", "", false
	}
	m, _ := raw["model"].(string)
	if strings.TrimSpace(m) == "" {
		return "", "", false
	}
	base, _ := raw["base_url"].(string)
	return strings.TrimSpace(m), base, true
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// autoTendModel is auto_tend.tend_model: the model the background tend
// may use, or nil, and then it waits.
func autoTendModel(cfg config.Config, dataDir string) *tendModel {
	type cand struct{ model, base, source string }
	var cands []cand
	if m := strings.TrimSpace(deref(cfg.AutoTendModel)); m != "" {
		cands = append(cands, cand{m, deref(cfg.LLMBaseURL), "auto_tend_model"})
	}
	if m, base, ok := tier1Model(dataDir); ok {
		cands = append(cands, cand{m, base, "tiers setup"})
	}
	if kind := deref(cfg.LLMHostKind); deref(cfg.LLMHostModel) != "" && (kind == "ollama" || kind == "openai") {
		cands = append(cands, cand{kind + "/" + deref(cfg.LLMHostModel), deref(cfg.LLMBaseURL), "llm host"})
	}
	for _, c := range cands {
		local := isLocalModel(c.model, c.base, dataDir)
		if local || cfg.AutoTendPaid {
			return &tendModel{c.model, c.base, local, c.source}
		}
	}
	if cfg.AutoTendPaid {
		return &tendModel{paidModel, "", false, "paid"}
	}
	return nil
}

// modelEnv is auto_tend.model_env: a local model pins the HTTP backend and
// its host, so nothing auto-detects Claude Code.
func modelEnv(m tendModel) map[string]string {
	if !m.Local {
		return map[string]string{}
	}
	env := map[string]string{"OPENDAISUGI_LLM_BACKEND": "api"}
	if m.BaseURL != "" {
		key := "OLLAMA_API_BASE"
		if strings.HasPrefix(m.Model, "openai/") {
			key = "OPENAI_API_BASE"
		}
		env[key] = m.BaseURL
		if key == "OPENAI_API_BASE" {
			// The address is the config's, so the environment's own key,
			// which nobody named for it, does not go along.
			env["OPENAI_API_KEY"] = ""
		}
	}
	return env
}

// pinned is auto_tend.pinned over this process's environment as the
// binary reads it: set for the call, then put back.
func (e *Env) pinned(env map[string]string, f func() error) error {
	before := map[string]*string{}
	for k, v := range env {
		if old, ok := e.env[k]; ok {
			o := old
			before[k] = &o
		} else {
			before[k] = nil
		}
		e.env[k] = v
	}
	defer func() {
		for k, v := range before {
			if v == nil {
				delete(e.env, k)
			} else {
				e.env[k] = *v
			}
		}
	}()
	return f()
}

// autoTendOutcome is auto_tend.Outcome.
type autoTendOutcome struct{ Created, Updated, Skipped int }

// successfulTraces is the journal's successful traces of the last thirty
// days, as Distiller.tend lists them; none when there is no journal.
func successfulTraces(dataDir string) ([]tracejournal.Distillable, error) {
	if _, err := os.Stat(filepath.Join(dataDir, "journal", "index.db")); err != nil {
		return nil, nil
	}
	j, err := tracejournal.OpenReadOnly(dataDir)
	if err != nil {
		return nil, err
	}
	defer j.Close()
	since := nowSeconds() - 30*86400
	return j.ListSuccessful(&since)
}

// dryPass is auto_tend.dry_pass: how many groups a tend would distil now.
// It calls no model and stores nothing. A test replaces it.
var dryPass = func(e *Env, dataDir string, m tendModel) (int, error) {
	cfg, err := config.Load(filepath.Join(dataDir, "config.yaml"))
	if err != nil {
		return 0, err
	}
	matcher, notCarried := pathways.SelectMatcher(cfg.MatcherModel, e.potionEnv())
	if notCarried != nil {
		return 0, notCarried
	}
	if matcher == nil {
		return 0, errors.New("matcher_model=" + cfg.MatcherModel + " is not a built embedder.")
	}
	traces, err := successfulTraces(dataDir)
	if err != nil {
		return 0, err
	}
	d := &distill.Distiller{M: matcher, Opt: distill.Options{Model: m.Model, MinTraces: 3, LookbackDays: 30,
		ValidationSplit: 0.6, StructureWeight: 0.5, Now: nowSeconds, Z3TimeoutMs: 500, LocalModel: e.modelIsLocal(m.Model, dataDir), Home: pando.GateHome(),
		Identity: identityOf(matcher, cfg.MatcherModel), Threshold: matcher.Threshold}}
	if _, err := os.Stat(filepath.Join(dataDir, "pathways.db")); err == nil {
		s, err := pathways.OpenReadOnly(filepath.Join(dataDir, "pathways.db"))
		if err != nil {
			return 0, err
		}
		defer s.Close()
		d.S = distill.DiskStore{Store: s}
	} else {
		d.S = &distill.MemStore{}
	}
	return d.CountCandidates(traces)
}

// fullPass is auto_tend.full_pass: the tend. The caller pins the model's
// environment. A test replaces it.
var fullPass = func(e *Env, dataDir string, m tendModel) (*autoTendOutcome, error) {
	rep, err := e.runTendQuiet(dataDir, m.Model)
	if err != nil || rep == nil {
		return nil, err
	}
	return &autoTendOutcome{rep.Created, rep.Updated, rep.Skipped}, nil
}

// keptNothingAt is auto_tend.kept_nothing_at.
func keptNothingAt(dataDir string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(dataDir, autoTendState))
	if err != nil {
		return 0, false
	}
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil {
		return 0, false
	}
	v, ok := raw["kept_nothing_at"].(float64)
	if !ok || v != float64(int(v)) {
		return 0, false
	}
	return int(v), true
}

// recordOutcome is auto_tend.record_outcome.
func recordOutcome(dataDir string, traces, kept int) error {
	body := "{}\n"
	if kept == 0 {
		// json.dumps's separators: ", " and ": ".
		body = fmt.Sprintf("{\"kept_nothing_at\": %d}\n", traces)
	}
	if err := os.MkdirAll(dataDir, 0o777); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dataDir, autoTendState), []byte(body), 0o666)
}

// autoTendStages is cli._auto_tend_stages: a local model only, unless the
// person said yes to paid; a dry pass that calls no model; and no tend
// again after a run that kept nothing, until new traces arrive. --force
// lifts the stop, never the paid rule.
func (e *Env) autoTendStages(dataDir string, choice *tendModel, force bool) error {
	if choice == nil {
		e.out("tend waits: no local model is set up, and paid Claude is off. Set one up " +
			"with `daisugi tiers setup`, or set auto_tend_model in config.yaml.\n")
		return nil
	}
	failed := func(err error) error {
		e.errf("tend failed: %s\n", tendFailure(err.Error()))
		return nil
	}
	traces, err := successfulTraces(dataDir)
	if err != nil {
		return failed(err)
	}
	n := len(traces)
	if at, ok := keptNothingAt(dataDir); !force && ok && at == n {
		e.out("tend skipped: no new traces since a run that kept nothing\n")
		return nil
	}
	groups, err := dryPass(e, dataDir, *choice)
	if err != nil {
		return failed(err)
	}
	if groups == 0 {
		e.out("dry run: nothing to distil\n")
		return recordOutcome(dataDir, n, 0)
	}
	e.out("dry run: %d group(s) to distil; tending on %s\n", groups, choice.Model)
	var out *autoTendOutcome
	err = e.pinned(modelEnv(*choice), func() error {
		var ferr error
		out, ferr = fullPass(e, dataDir, *choice)
		return ferr
	})
	if err != nil {
		return err
	}
	if out == nil {
		// runTendQuiet printed why the tend failed.
		return nil
	}
	e.out("tend: created=%d updated=%d skipped=%d\n", out.Created, out.Updated, out.Skipped)
	return recordOutcome(dataDir, n, out.Created+out.Updated)
}
