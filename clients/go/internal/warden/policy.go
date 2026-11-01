package warden

import (
	_ "embed"
	"errors"
	"io"
	"os"
	"regexp"
	"strconv"
	"syscall"
	"unicode/utf8"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/pyyaml"
)

// warden_policy: the rules a person can read, change or drop, in layers.
// See the oracle's module text.

// shippedPolicy is install_assets/warden/default-policy.json. Python is the
// source; tests/test_warden_policy.py holds the two equal.
//
//go:embed assets/default-policy.json
var shippedPolicy string

// ShippedPolicy is the shipped default policy, for install.
func ShippedPolicy() string { return shippedPolicy }

const (
	policyDir        = "policy"
	policyDefault    = "default.json"
	policyUser       = "user.json"
	policyProject    = ".daisugi/warden-policy.json"
	policyLayersKey  = "warden_policy_layers"
	policyMaxBytes   = 256 * 1024
	policyMaxReason  = 500
	policySchemaWhy  = "it does not follow the policy schema"
	policyNotJSONWhy = "it is not JSON"
)

var (
	policyLayerNames = []string{"default", "user", "project"}
	policyID         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	policyTopKeys    = set("version", "name", "description", "rules", "drop")
	policyRuleKeys   = set("id", "match", "args", "decision", "reason")
)

type policyRule struct{ id, match, decision, reason, layer string }

type policy struct {
	rules  []policyRule
	layers []string
	strict []string
}

type policyError struct{ why string }

// policyMatchers are warden_policy.MATCHERS, in the same order.
var policyMatchers = map[string]bool{
	"private_chat": true, "floor_config": true, "shell_start_files": true, "search_root_above": true,
	"rank_vote": true, "task_label": true, "pack_verbs": true, "secret_path": true, "warden_folder_read": true,
}

// policyHit runs the named matcher.
func (r *runner) policyHit(match, cwd string, rec *record) bool {
	switch match {
	case "private_chat":
		return r.chatWireHit(rec)
	case "floor_config":
		return r.floorHit(cwd, rec, floorGuard)
	case "shell_start_files":
		return r.floorHit(cwd, rec, shellStartGuard)
	case "search_root_above":
		return r.searchAboveSecretHit(cwd, rec)
	case "rank_vote":
		return r.rankRecordHit(rec)
	case "task_label":
		return r.labelHit(rec)
	case "pack_verbs":
		return r.packHit(rec)
	case "secret_path":
		return r.secretFileHit(rec)
	case "warden_folder_read":
		return r.wardenReadHit(cwd, rec)
	}
	return true
}

// policyRefine is a matcher's hint on the reason a rule gives.
func (r *runner) policyRefine(match, reason, cwd string, rec *record) string {
	switch match {
	case "floor_config":
		return r.floorRefusalWith(reason, cwd, rec)
	case "search_root_above":
		return r.searchRefusalWith(reason, cwd, rec)
	}
	return reason
}

// policyFirstHit is warden_policy.first_hit.
func (r *runner) policyFirstHit(pol *policy, cwd string, rec *record) (policyRule, string, bool) {
	defer r.enter()()
	for _, rule := range pol.rules {
		if r.policyHit(rule.match, cwd, rec) {
			return rule, r.policyRefine(rule.match, rule.reason, cwd, rec), true
		}
	}
	return policyRule{}, "", false
}

// policyReadText is warden_policy._read_text: present is false for no file.
func policyReadText(path string) (text string, present bool, perr *policyError) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return "", false, nil
		}
		return "", false, &policyError{"it cannot be read"}
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, policyMaxBytes+1))
	if err != nil {
		return "", false, &policyError{"it cannot be read"}
	}
	if len(data) > policyMaxBytes {
		return "", false, &policyError{"it is larger than " + strconv.Itoa(policyMaxBytes) + " bytes"}
	}
	if !utf8.Valid(data) {
		return "", false, &policyError{policyNotJSONWhy}
	}
	return string(data), true, nil
}

// policyParseLayer is warden_policy.parse_layer.
func policyParseLayer(text, layer string) ([]policyRule, []string, *policyError) {
	v, err := pyjson.Loads(text)
	if err != nil {
		return nil, nil, &policyError{policyNotJSONWhy}
	}
	doc, ok := v.(*pyjson.Object)
	if !ok {
		return nil, nil, &policyError{policySchemaWhy}
	}
	for _, k := range doc.Keys() {
		if !policyTopKeys[k] {
			return nil, nil, &policyError{policySchemaWhy}
		}
	}
	if ver, ok := doc.Value("version").(pyjson.Int); !ok || ver.Text != "1" {
		return nil, nil, &policyError{policySchemaWhy}
	}
	var rulesRaw, dropRaw []any
	if x, has := doc.Get("rules"); has {
		if rulesRaw, ok = x.([]any); !ok {
			return nil, nil, &policyError{policySchemaWhy}
		}
	}
	if x, has := doc.Get("drop"); has {
		if dropRaw, ok = x.([]any); !ok {
			return nil, nil, &policyError{policySchemaWhy}
		}
	}
	var drop []string
	for _, d := range dropRaw {
		s, ok := d.(string)
		if !ok {
			return nil, nil, &policyError{policySchemaWhy}
		}
		drop = append(drop, s)
	}
	if len(drop) > 0 && layer != "user" {
		return nil, nil, &policyError{"only the user layer may drop a rule"}
	}
	var rules []policyRule
	seen := map[string]bool{}
	for _, raw := range rulesRaw {
		o, ok := raw.(*pyjson.Object)
		if !ok {
			return nil, nil, &policyError{policySchemaWhy}
		}
		for _, k := range o.Keys() {
			if !policyRuleKeys[k] {
				return nil, nil, &policyError{policySchemaWhy}
			}
		}
		id, okID := o.Value("id").(string)
		if !okID || !policyID.MatchString(id) || seen[id] {
			return nil, nil, &policyError{policySchemaWhy}
		}
		match, okM := o.Value("match").(string)
		if !okM || !policyMatchers[match] {
			return nil, nil, &policyError{"it names a matcher the warden does not have"}
		}
		if a, has := o.Get("args"); has {
			ao, isObj := a.(*pyjson.Object)
			if !isObj || ao.Len() != 0 {
				return nil, nil, &policyError{"it gives a matcher arguments it does not take"}
			}
		}
		decision, _ := o.Value("decision").(string)
		if decision != "deny" && decision != "ask" {
			return nil, nil, &policyError{"a rule may only deny or ask"}
		}
		reason, okR := o.Value("reason").(string)
		if !okR || pystr.Strip(reason) == "" || pystr.Len(reason) > policyMaxReason {
			return nil, nil, &policyError{policySchemaWhy}
		}
		seen[id] = true
		rules = append(rules, policyRule{id, match, decision, reason, layer})
	}
	return rules, drop, nil
}

// policyLayerSetting is warden_policy._layer_setting: the layers that
// load, or a strict reason.
func (r *runner) policyLayerSetting() ([]string, string) {
	all := append([]string{}, policyLayerNames...)
	path := r.configPath()
	var named []string
	strict := ""
	failed := catch(func() {
		if !exists(path) {
			named = all
			return
		}
		v, exc, why := pyyaml.Load(readText(path))
		if why != nil || exc != nil {
			named = all
			return
		}
		raw, ok := v.(*pyjson.Object)
		if !ok {
			named = all
			return
		}
		value, has := raw.Get(policyLayersKey)
		if !has {
			named = all
			return
		}
		list, ok := value.([]any)
		seen := map[string]bool{}
		if ok {
			for _, x := range list {
				s, isStr := x.(string)
				if !isStr || !containsString(policyLayerNames, s) || seen[s] {
					ok = false
					break
				}
				seen[s] = true
			}
		}
		if !ok {
			strict = "config.yaml's " + policyLayersKey + " is not a list of default, user and project"
			return
		}
		for _, n := range policyLayerNames {
			if seen[n] {
				named = append(named, n)
			}
		}
		if named == nil {
			named = []string{}
		}
	})
	if failed != nil {
		return all, ""
	}
	return named, strict
}

func policyStrictReason(layer, path, why string) string {
	return "the warden cannot read its " + layer + " policy at " + path + " (" + why +
		"), so it denies every call until the operator fixes or removes it."
}

// loadPolicy is warden_policy.load_policy.
func (r *runner) loadPolicy(projectBase string) *policy {
	pol := &policy{}
	setting, strict := r.policyLayerSetting()
	if strict != "" {
		pol.layers = append(pol.layers, "config:strict")
		pol.strict = append(pol.strict, strict+", so the warden denies every call until the operator fixes it.")
		return pol
	}
	dir := pathJoin(r.root, policyDir)
	if containsString(setting, "default") {
		path := pathJoin(dir, policyDefault)
		source := "default"
		text, present, perr := policyReadText(path)
		if perr == nil && !present {
			text, source = shippedPolicy, "default:shipped"
		}
		var rules []policyRule
		if perr == nil {
			rules, _, perr = policyParseLayer(text, "default")
		}
		if perr != nil {
			pol.layers = append(pol.layers, "default:strict")
			pol.strict = append(pol.strict, policyStrictReason("default", path, perr.why))
		} else {
			pol.rules = append(pol.rules, rules...)
			pol.layers = append(pol.layers, source)
		}
	}
	if containsString(setting, "user") {
		path := pathJoin(dir, policyUser)
		text, present, perr := policyReadText(path)
		if perr == nil && present {
			var rules []policyRule
			var drop []string
			rules, drop, perr = policyParseLayer(text, "user")
			if perr == nil {
				var kept []policyRule
				for _, rule := range pol.rules {
					if !containsString(drop, rule.id) {
						kept = append(kept, rule)
					}
				}
				pol.rules = kept
				index := map[string]int{}
				for i, rule := range pol.rules {
					index[rule.id] = i
				}
				for _, rule := range rules {
					if i, ok := index[rule.id]; ok {
						pol.rules[i] = rule
					} else {
						index[rule.id] = len(pol.rules)
						pol.rules = append(pol.rules, rule)
					}
				}
				pol.layers = append(pol.layers, "user")
			}
		}
		if perr != nil {
			pol.layers = append(pol.layers, "user:strict")
			pol.strict = append(pol.strict, policyStrictReason("user", path, perr.why))
		}
	}
	if containsString(setting, "project") && projectBase != "" {
		path := pathJoin(projectBase, policyProject)
		text, present, perr := policyReadText(path)
		if perr == nil && present {
			var rules []policyRule
			rules, _, perr = policyParseLayer(text, "project")
			if perr == nil {
				lower := map[string]bool{}
				for _, rule := range pol.rules {
					lower[rule.id] = true
				}
				for _, rule := range rules {
					if lower[rule.id] {
						perr = &policyError{"a project layer may only add rules, never change one"}
						break
					}
				}
			}
			if perr == nil {
				pol.rules = append(pol.rules, rules...)
				pol.layers = append(pol.layers, "project")
			}
		}
		if perr != nil {
			pol.layers = append(pol.layers, "project:strict")
			pol.strict = append(pol.strict, policyStrictReason("project", path, perr.why))
		}
	}
	return pol
}

// callPolicy is warden._call_policy: the policy this call was read with,
// or a fresh read.
func (r *runner) callPolicy(p *pyjson.Object) *policy {
	if r.policy != nil {
		return r.policy
	}
	return r.readPolicy(p, p != nil)
}

// readPolicy is warden._read_policy.
func (r *runner) readPolicy(p *pyjson.Object, isObj bool) (pol *policy) {
	base := ""
	if exc := catch(func() {
		if isObj {
			projectDir, set := r.env["CLAUDE_PROJECT_DIR"]
			if ws := r.workspaceRoot(p.Value("cwd"), projectDir, set); ws != nil {
				base = ws.Base
			}
		}
		pol = r.loadPolicy(base)
	}); exc != nil {
		return &policy{layers: []string{"policy:strict"},
			strict: []string{"the warden could not read its policy (" + exc.Msg + "), so it denies the call."}}
	}
	return pol
}

// policyLayers is the audit line's layers: the policy this call was read
// with, or none when the warden judged nothing (disarmed).
func (r *runner) policyLayers() []any {
	out := []any{}
	if r.policy != nil {
		for _, l := range r.policy.layers {
			out = append(out, l)
		}
	}
	return out
}
