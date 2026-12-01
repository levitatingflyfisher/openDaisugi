package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/callimprove"
	"daisugi-verify/internal/config"
	"daisugi-verify/internal/llm"
)

const improveUsage = `usage: daisugi improve calls [--since DURATION] [--min-calls N] [--max-groups N]
                             [--kind model|script|all] [--builder PROFILE] [--extractor PROFILE]
                             [--no-replay] [--propose] [--json]
       daisugi improve list [--json]
       daisugi improve apply GROUP
       daisugi improve revert GROUP

improve calls tends the call record (DATA_HOME/calls, ADR-0036). For each
caller, template and model with at least min_calls calls since DURATION
ago (default 7d), it verifies either:
  - model (default, 2(b)): the next smaller model of improve.ladder in
    config.yaml, replayed on stored calls and held-out variants;
  - script (2(a) and 2(c)): a pure-stdlib parameterized or plain Python
    script synthesized by the builder profile, checked in an offline
    sandbox against all stored calls and held-out variants at a 100% bar;
  - all: smaller models along the ladder, plus script synthesis below the
    smallest rung.

It prints counts, hashes and scores, never the text of a prompt or an answer.

It writes nothing unless --propose is given and self_improve is on in
config.yaml; then each group that passed gets a proposal in
DATA_HOME/improve/proposals/<group>.json (and for script proposals, the
verified script in DATA_HOME/improve/scripts/<group>.py). A proposal is
never applied here.

list shows each proposal and each applied rule: proposed, applied, demoted
(with the reason) or reverted, and the shadows each rule passed.

apply GROUP turns a proposal into a rule in DATA_HOME/improve/applied.json,
only with self_improve on. Every allotment door reads that file: a call of
the group's caller, template and model goes to the smaller model or runs the
verified local script with zero GPU lease and zero token cost, and the first
such call and every 20th after it also go to the original model in the
background, held against each other by the proposal's check. A rule whose
misses in its last 10 checks pass what that check allows is demoted, and the
door sends the group to the original model again. With self_improve off, no
door follows any rule.

revert GROUP takes the rule out; the group goes to the original model.

  --since DURATION     the window: 90m, 24h, 7d (default 7d)
  --min-calls N        the candidate bar (default improve.min_calls, else 20)
  --max-groups N       replay or synthesize at most N groups (default 5)
  --kind KIND          model (default), script, or all
  --builder PROFILE    agent profile for script synthesis (default improve.builder or top ladder rung)
  --extractor PROFILE  small agent profile for fallback parameter extraction (default improve.extractor or bottom ladder rung)
  --no-replay          list the candidates and their rungs, call no model
  --propose            write the proposals that passed (self_improve on)
  --json               print the report as JSON
`

// improveReplayTimeout bounds one replay. A local model call takes up to
// about 90 s on this kind of step; five minutes is Pando's local bound.
const improveReplayTimeout = 5 * time.Minute

// improveNow is the clock of `daisugi improve`; a test sets it.
var improveNow = time.Now

// improveSandbox overrides the script verification sandbox in tests when
// nil is replaced; nil uses callimprove.DefaultSandbox() (bwrap required).
var improveSandbox *callimprove.Sandbox

func (e *Env) improveCmd(args []string) error {
	if len(args) == 0 {
		return e.improveUsageErr("give a subcommand")
	}
	switch args[0] {
	case "calls":
		return e.improveCalls(args[1:])
	case "list":
		return e.improveList(args[1:])
	case "apply":
		return e.improveApply(args[1:])
	case "revert":
		return e.improveRevert(args[1:])
	case "-h", "--help":
		e.out("%s", improveUsage)
		return nil
	}
	return e.improveUsageErr("no such subcommand: " + args[0])
}

func (e *Env) improveUsageErr(msg string) error {
	e.errf("daisugi improve: %s\n%s", msg, improveUsage)
	return exit(2)
}

func (e *Env) improveCalls(args []string) error {
	window, asJSON, propose, replay, maxGroups, minCalls := 7*24*time.Hour, false, false, true, 5, 0
	mode, builderName, extractorName := "model", "", ""
	num := func(i int, name string) (int, error) {
		if i+1 == len(args) {
			return 0, fmt.Errorf("%s needs a value", name)
		}
		n, err := strconv.Atoi(args[i+1])
		if err != nil || n < 1 {
			return 0, fmt.Errorf("%s takes a whole number above 0, not %q", name, args[i+1])
		}
		return n, nil
	}
	for _, a := range args {
		if a == "-h" || a == "--help" {
			e.out("%s", improveUsage)
			return nil
		}
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--propose":
			propose = true
		case "--no-replay":
			replay = false
		case "--kind":
			if i+1 == len(args) {
				return e.improveUsageErr("--kind needs a value")
			}
			v := args[i+1]
			if v != "model" && v != "script" && v != "all" {
				return e.improveUsageErr("--kind must be model, script, or all, not " + strconv.Quote(v))
			}
			mode = v
			i++
		case "--builder":
			if i+1 == len(args) {
				return e.improveUsageErr("--builder needs a profile name")
			}
			builderName = args[i+1]
			i++
		case "--extractor":
			if i+1 == len(args) {
				return e.improveUsageErr("--extractor needs a profile name")
			}
			extractorName = args[i+1]
			i++
		case "--since":
			if i+1 == len(args) {
				return e.improveUsageErr("--since needs a value")
			}
			d, err := parseSince(args[i+1])
			if err != nil {
				return e.improveUsageErr(err.Error())
			}
			window = d
			i++
		case "--max-groups", "--min-calls":
			n, err := num(i, args[i])
			if err != nil {
				return e.improveUsageErr(err.Error())
			}
			if args[i] == "--max-groups" {
				maxGroups = n
			} else if n < 2 {
				return e.improveUsageErr("--min-calls takes 2 or more")
			} else {
				minCalls = n
			}
			i++
		default:
			return e.improveUsageErr("no such option: " + args[i])
		}
	}
	home := e.dataHome()
	cfg, err := config.Load(filepath.Join(home, "config.yaml"))
	if err != nil {
		e.errf("daisugi improve: config.yaml cannot be read as the oracle reads it (%v)\n", err)
		return exit(1)
	}
	icfg, err := callimprove.ReadConfig(home)
	if err != nil {
		e.errf("daisugi improve: %v\n", err)
		return exit(1)
	}
	if minCalls == 0 {
		minCalls = icfg.MinCalls
	}
	profiles := agentprof.Resolve(agentprof.ConfiguredTable(home), e.lookup)
	var ladder []callimprove.Rung
	bases := map[string]*agentprof.Profile{}
	for _, name := range icfg.Ladder {
		r, p := rungOf(profiles, name)
		if p != nil {
			bases[name] = p
		}
		ladder = append(ladder, r)
	}
	opts := callimprove.Options{
		Dir: filepath.Join(home, "calls"), Since: improveNow().UTC().Add(-window), MinCalls: minCalls,
		Ladder: ladder, Replay: replay, MaxGroups: maxGroups, Mode: mode, Sandbox: improveSandbox,
		Replayer: func(r callimprove.Rung) (callimprove.Replayer, error) {
			return e.improveReplayer(bases[r.Profile], r.Model)
		},
		// The group's own model labels the held-out variants: its answer to
		// each is the expected answer.
		Oracle: func(model string) (callimprove.Replayer, error) {
			p := oracleProfile(profiles, icfg.Ladder, model)
			if p == nil {
				return nil, fmt.Errorf("no openai-wire agent profile names the model %q", model)
			}
			return e.improveReplayer(p, model)
		},
	}
	if mode == "script" || mode == "all" {
		if builderName == "" {
			builderName = icfg.Builder
		}
		if builderName == "" && len(icfg.Ladder) > 0 {
			builderName = icfg.Ladder[0]
		}
		if extractorName == "" {
			extractorName = icfg.Extractor
		}
		if extractorName == "" && len(icfg.Ladder) > 0 {
			extractorName = icfg.Ladder[len(icfg.Ladder)-1]
		}
		if builderName != "" {
			if p, why := profiles.Lookup(&builderName); p != nil {
				mc, cerr := e.improveModelClient(p)
				if cerr == nil {
					opts.Builder = mc
					opts.BuilderInfo = &callimprove.Rung{Profile: p.Name, Model: *p.Model}
				}
			} else if mode == "script" {
				e.errf("daisugi improve: builder profile: %s\n", why)
				return exit(1)
			}
		}
		if extractorName != "" {
			if p, _ := profiles.Lookup(&extractorName); p != nil {
				if mc, cerr := e.improveModelClient(p); cerr == nil {
					opts.Extractor = mc
					opts.ExtractorInfo = &callimprove.Rung{Profile: p.Name, Model: *p.Model}
					opts.ExtractorBaseURL = baseOf(p)
				}
			}
		}
	}
	rep, err := callimprove.Analyse(context.Background(), opts)
	if err != nil {
		e.errf("daisugi improve: %v\n", err)
		return exit(1)
	}
	var wrote []string
	note := ""
	switch {
	case !propose:
		note = "dry: nothing was written (--propose writes the proposals that passed, with self_improve on)"
	case !cfg.SelfImprove:
		note = "self_improve is off in config.yaml: no proposal was written"
	default:
		wrote, err = callimprove.WriteProposals(callimprove.ProposalDir(home), rep, improveNow())
		if err != nil {
			e.errf("daisugi improve: %v\n", err)
			return exit(1)
		}
		note = fmt.Sprintf("%d proposal(s) written to %s; none is applied (daisugi improve apply GROUP applies one)", len(wrote), callimprove.ProposalDir(home))
	}
	if asJSON {
		b, _ := json.Marshal(struct {
			callimprove.Report
			SelfImprove bool     `json:"self_improve"`
			Proposals   []string `json:"proposals"`
			Note        string   `json:"note"`
		}{rep, cfg.SelfImprove, append([]string{}, wrote...), note})
		e.out("%s\n", b)
		return nil
	}
	e.printCallImprove(rep)
	e.out("%s\n", note)
	return nil
}

// rungOf is a ladder rung of an agent profile, and the profile when a
// replay can go to it.
func rungOf(profiles agentprof.Profiles, name string) (callimprove.Rung, *agentprof.Profile) {
	r := callimprove.Rung{Profile: name}
	p, why := profiles.Lookup(&name)
	switch {
	case p == nil:
		r.Skip = why
	case name == agentprof.Default || p.Wire != "openai":
		r.Skip = fmt.Sprintf("agent profile %s: the %s wire is not replayed; a rung needs the openai wire", name, p.Wire)
	case p.Model == nil || *p.Model == "":
		r.Skip = fmt.Sprintf("agent profile %s names no model", name)
	default:
		r.Model = *p.Model
		return r, p
	}
	return r, nil
}

// oracleProfile is the agent profile that reaches a group's own model:
// the ladder rung that names it, else the first configured profile, by
// name, on the openai wire with that model. nil when none does.
func oracleProfile(profiles agentprof.Profiles, ladder []string, model string) *agentprof.Profile {
	if model == "" {
		return nil
	}
	names := append([]string{}, ladder...)
	names = append(names, profiles.Names()...)
	for _, name := range names {
		if name == agentprof.Default {
			continue
		}
		if r, p := rungOf(profiles, name); p != nil && r.Model == model {
			return p
		}
	}
	return nil
}

// baseOf is a profile's base URL, or its wire's default.
func baseOf(p *agentprof.Profile) string {
	if p.BaseURL != nil && *p.BaseURL != "" {
		return *p.BaseURL
	}
	return agentprof.DefaultBase["openai"]
}

// improveGroupArg is the one GROUP argument of apply and revert.
func (e *Env) improveGroupArg(sub string, args []string) (string, error) {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			e.out("%s", improveUsage)
			return "", nil
		}
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", e.improveUsageErr(sub + " takes one GROUP")
	}
	return args[0], nil
}

func (e *Env) improveApply(args []string) error {
	group, err := e.improveGroupArg("apply", args)
	if err != nil || group == "" {
		return err
	}
	home := e.dataHome()
	cfg, err := config.Load(filepath.Join(home, "config.yaml"))
	if err != nil {
		e.errf("daisugi improve: config.yaml cannot be read as the oracle reads it (%v)\n", err)
		return exit(1)
	}
	if !cfg.SelfImprove {
		e.errf("daisugi improve: self_improve is off in config.yaml, so no proposal is applied. Set self_improve: true to apply one.\n")
		return exit(1)
	}
	p, err := callimprove.ReadProposal(home, group)
	if err != nil {
		e.errf("daisugi improve: %v\n", err)
		return exit(1)
	}
	if callimprove.IsScriptForm(p.Form) {
		rule, err := callimprove.Apply(home, group, callimprove.Target{}, improveNow())
		if err != nil {
			e.errf("daisugi improve: %v\n", err)
			return exit(1)
		}
		e.out("applied %s (%s): caller %s, template %s, %s -> script. The doors read it at their next call.\n",
			rule.Group, rule.Form, rule.Caller, rule.Template, rule.Model)
		e.out("shadows: the first call and every %dth after it also go to %s; %s check, demoted past %d miss(es) in the last %d.\n",
			rule.ShadowEvery, rule.Model, rule.Kind, rule.Allowed(), rule.Window)
		return nil
	}
	if p.Candidate.To == nil {
		e.errf("daisugi improve: proposal %s names no rung\n", group)
		return exit(1)
	}
	profiles := agentprof.Resolve(agentprof.ConfiguredTable(home), e.lookup)
	rung, prof := rungOf(profiles, p.Candidate.To.Profile)
	if prof == nil {
		e.errf("daisugi improve: %s\n", rung.Skip)
		return exit(1)
	}
	base := baseOf(prof)
	if u, err := url.Parse(base); err == nil && u.Scheme == "http" && !allotment.LoopbackHost(u.Hostname()) && prof.Key != nil {
		e.errf("daisugi improve: the profile %s would send its key in clear text to %s; use https\n", rung.Profile, u.Host)
		return exit(1)
	}
	rule, err := callimprove.Apply(home, group, callimprove.Target{Profile: rung.Profile, Model: rung.Model, BaseURL: base}, improveNow())
	if err != nil {
		e.errf("daisugi improve: %v\n", err)
		return exit(1)
	}
	e.out("applied %s: caller %s, template %s, %s -> %s (profile %s). The doors read it at their next call.\n",
		rule.Group, rule.Caller, rule.Template, rule.Model, rule.ToModel, rule.Profile)
	e.out("shadows: the first call and every %dth after it also go to %s; %s check, demoted past %d miss(es) in the last %d.\n",
		rule.ShadowEvery, rule.Model, rule.Kind, rule.Allowed(), rule.Window)
	return nil
}

func (e *Env) improveRevert(args []string) error {
	group, err := e.improveGroupArg("revert", args)
	if err != nil || group == "" {
		return err
	}
	rule, err := callimprove.Revert(e.dataHome(), group, improveNow())
	if err != nil {
		e.errf("daisugi improve: %v\n", err)
		return exit(1)
	}
	e.out("reverted %s: caller %s goes to %s again.\n", rule.Group, rule.Caller, rule.Model)
	return nil
}

// improveListRow is one proposal in the list.
type improveListRow struct {
	Group    string `json:"group"`
	Caller   string `json:"caller"`
	Template string `json:"template"`
	Model    string `json:"model"`
	Form     string `json:"form,omitempty"`
	ToModel  string `json:"to_model"`
	Profile  string `json:"profile"`
	Kind     string `json:"kind"`
	// State is proposed, applied, demoted or reverted.
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
}

func (e *Env) improveList(args []string) error {
	asJSON := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "-h", "--help":
			e.out("%s", improveUsage)
			return nil
		default:
			return e.improveUsageErr("no such option: " + a)
		}
	}
	home := e.dataHome()
	rs, err := callimprove.ReadRules(home)
	if err != nil {
		e.errf("daisugi improve: %v\n", err)
		return exit(1)
	}
	ps, err := callimprove.ReadProposals(home)
	if err != nil {
		e.errf("daisugi improve: %v\n", err)
		return exit(1)
	}
	cfg, _ := config.Load(filepath.Join(home, "config.yaml"))
	rules := map[string]callimprove.Rule{}
	for _, r := range rs.Rules {
		rules[r.Group] = r
	}
	rows := []improveListRow{}
	seen := map[string]bool{}
	for _, p := range ps {
		c := p.Candidate
		form := p.Form
		if form == "" {
			form = callimprove.FormSmallerModel
		}
		row := improveListRow{Group: c.ID, Caller: c.Caller, Template: c.Template, Model: c.Model, Form: form, Kind: c.Kind, State: "proposed"}
		if c.To != nil {
			row.ToModel, row.Profile = c.To.Model, c.To.Profile
		} else if callimprove.IsScriptForm(form) {
			row.ToModel, row.Profile = "script", form
		}
		if p.Reverted != "" {
			row.State = "reverted"
		}
		if r, ok := rules[c.ID]; ok {
			row.State, row.ToModel, row.Profile = "applied", r.ToModel, r.Profile
			if r.Form != "" {
				row.Form = r.Form
			}
			if r.State == callimprove.StateDemoted {
				row.State, row.Why = "demoted", r.Demoted
			}
		}
		seen[c.ID] = true
		rows = append(rows, row)
	}
	for _, r := range rs.Rules {
		if seen[r.Group] {
			continue
		}
		// A rule whose proposal is gone still runs.
		row := improveListRow{Group: r.Group, Caller: r.Caller, Template: r.Template, Model: r.Model, Form: r.Form, ToModel: r.ToModel,
			Profile: r.Profile, Kind: r.Kind, State: "applied"}
		if r.State == callimprove.StateDemoted {
			row.State, row.Why = "demoted", r.Demoted
		}
		rows = append(rows, row)
	}
	if asJSON {
		b, _ := json.Marshal(struct {
			SelfImprove bool               `json:"self_improve"`
			Proposals   []improveListRow   `json:"proposals"`
			Rules       []callimprove.Rule `json:"rules"`
		}{cfg.SelfImprove, rows, append([]callimprove.Rule{}, rs.Rules...)})
		e.out("%s\n", b)
		return nil
	}
	if len(rows) == 0 {
		e.out("no proposal and no applied rule (daisugi improve calls --propose writes proposals)\n")
	}
	for _, row := range rows {
		state := row.State
		if row.Why != "" {
			state += ": " + row.Why
		}
		e.out("%s  %s\n  caller %s  template %s  %s -> %s (profile %s), %s\n",
			row.Group, state, row.Caller, row.Template, row.Model, row.ToModel, row.Profile, row.Kind)
		if r, ok := rules[row.Group]; ok {
			e.out("  shadows %d of %d passed, last %d: %d miss(es), %d allowed; one in %d calls\n",
				r.ShadowsPassed, r.Shadows, len(r.Recent), r.Misses(), r.Allowed(), r.ShadowEvery)
		}
	}
	if !cfg.SelfImprove && len(rs.Rules) > 0 {
		e.out("self_improve is off in config.yaml: no door follows these rules\n")
	}
	return nil
}

func (e *Env) printCallImprove(rep callimprove.Report) {
	var rungs []string
	for _, r := range rep.Ladder {
		rungs = append(rungs, r.Profile)
	}
	ladder := "none set"
	if len(rungs) > 0 {
		ladder = strings.Join(rungs, " > ")
	}
	e.out("calls since %s: %d in %d groups, %d line(s) unreadable; %d candidate(s) with %d or more calls, %d group(s) below; ladder: %s\n",
		rep.Since, rep.Calls, rep.Groups, rep.Unreadable, len(rep.Candidates), rep.MinCalls, rep.Below, ladder)
	for _, r := range rep.Ladder {
		if r.Skip != "" {
			e.out("  rung %s: %s\n", r.Profile, r.Skip)
		}
	}
	for _, c := range rep.Candidates {
		e.out("%s  caller %s  template %s  model %s  calls %d\n", c.ID, c.Caller, c.Template, c.Model, c.Calls)
		if c.To != nil && c.To.Skip == "" {
			e.out("  to %s (%s)", c.To.Profile, c.To.Model)
			if c.Kind != "" {
				e.out(", %s", c.Kind)
			}
			e.out("\n")
		} else if callimprove.IsScriptForm(c.Form) {
			e.out("  to script (%s)", c.Form)
			if c.Kind != "" {
				e.out(", %s", c.Kind)
			}
			e.out("\n")
		}
		if c.Skip != "" {
			e.out("  skipped: %s\n", c.Skip)
			continue
		}
		if c.Sample == nil || c.Variants == nil || c.Cost == nil {
			e.out("  %s\n", c.Why)
			continue
		}
		set := func(name string, s *callimprove.SetScore) {
			e.out("  %s: %d of %d passed, %d failed, precision %.3f, recall %.3f\n", name, s.Passed, s.Calls, s.Failed, s.Precision, s.Recall)
		}
		set("stored", c.Sample)
		set("variants", c.Variants)
		if c.VariantsUnbuilt > 0 {
			e.out("  variants not made: %d\n", c.VariantsUnbuilt)
		}
		k := c.Cost
		e.out("  seconds mean %.3f -> %.3f, saved in the window %.1f", k.StoredSeconds, k.ReplaySeconds, k.SecondsSaved)
		if k.TokensSaved != nil {
			e.out("; tokens mean %.1f -> %.1f, saved in the window %.0f", *k.StoredTokens, *k.ReplayTokens, *k.TokensSaved)
		}
		e.out("\n  %s\n", c.Why)
	}
}

// improveModelClient builds a provider-agnostic callimprove.ModelClient
// backed by openDaisugi's llm.Client over an HTTP-wire agent profile.
func (e *Env) improveModelClient(p *agentprof.Profile) (callimprove.ModelClient, error) {
	c := llm.New(llm.Env{Getenv: e.lookup, Environ: e.Environ, Home: e.home, Stdout: e.Stdout, Stderr: e.Stderr})
	c.Pin("api")
	if cfg, err := e.allotmentConfig(); err == nil && cfg.Mode != allotment.ModeOff {
		base := baseOf(p)
		if allotment.SameEndpoint(base, cfg.Endpoint) {
			l := allotment.NewLeaser(e.allotmentClient(cfg, callimprove.Caller), allotment.Scavenger, fmt.Sprintf("%s-%d", callimprove.Caller, os.Getpid()))
			e.leasers = append(e.leasers, l)
			c.Leaser = l
		}
	}
	return callimprove.NewProfileModelClient(c, p, improveReplayTimeout.Seconds(), true)
}

// improveReplayer sends replays to an openai-wire profile's server, named
// as the improver so that a door records them apart. On this machine's
// model server it takes a scavenger lease for each call, as Pando's night
// does: a replay never takes the card from a lead.
func (e *Env) improveReplayer(p *agentprof.Profile, model string) (callimprove.Replayer, error) {
	if p == nil {
		return nil, fmt.Errorf("no profile")
	}
	base := agentprof.DefaultBase["openai"]
	if p.BaseURL != nil && *p.BaseURL != "" {
		base = *p.BaseURL
	}
	r := &httpReplayer{base: strings.TrimSuffix(strings.TrimRight(base, "/"), "/v1"), model: model,
		client: &http.Client{Timeout: improveReplayTimeout}}
	if p.Key != nil {
		r.key = *p.Key
	}
	if cfg, err := e.allotmentConfig(); err == nil && cfg.Mode != allotment.ModeOff && allotment.SameEndpoint(base, cfg.Endpoint) {
		l := allotment.NewLeaser(e.allotmentClient(cfg, callimprove.Caller), allotment.Scavenger, fmt.Sprintf("%s-%d", callimprove.Caller, os.Getpid()))
		e.leasers = append(e.leasers, l)
		r.leaser = l
	}
	return r, nil
}

type httpReplayer struct {
	base, model, key string
	client           *http.Client
	leaser           *allotment.Leaser
}

// replayAnswerCap is the most bytes of an answer a replay reads.
const replayAnswerCap = 8 << 20

func (r *httpReplayer) Replay(ctx context.Context, route string, body []byte) (allotment.Answer, int, error) {
	url := r.base + route
	if r.leaser != nil {
		lctx, done, err := r.leaser.Before(url, r.model)
		if err != nil {
			return allotment.Answer{}, 0, err
		}
		defer done()
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(lctx, cancel)
		defer stop()
		ctx = cctx
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return allotment.Answer{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(allotment.DoorHolderHeader, callimprove.Caller)
	if r.key != "" {
		req.Header.Set("Authorization", "Bearer "+r.key)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return allotment.Answer{}, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, replayAnswerCap))
	if err != nil {
		return allotment.Answer{}, resp.StatusCode, err
	}
	return allotment.ReadAnswer(resp.Header.Get("Content-Type"), resp.StatusCode, b), resp.StatusCode, nil
}
