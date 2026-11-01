// Package agentprof is opendaisugi/agent_profiles.py: the operator's table
// of where a child agent runs.
//
// A profile names a wire (claude-code, anthropic, openai or agy), an optional
// base URL, an optional default model and an optional key_env: the name
// of the variable that holds the key. The table is config.yaml's
// agent_profiles; a step or a parent names a profile, never a URL or a
// key. The root starter reads each key_env once (Resolve); below it a key
// moves only through an inherited pipe: the child's key on descriptor 3,
// and for a child that may start children the resolved table (the
// bundle) on descriptor 4. No profile is limited by a model's origin.
package agentprof

import (
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"daisugi-verify/internal/config"
	"daisugi-verify/internal/pyjson"
)

// Default is the built-in profile's name.
const Default = "default"

// Wires are the wires a profile may name.
var Wires = []string{"claude-code", "anthropic", "openai", "agy", "opencode"}

// IsCLIWire reports whether wire invokes a local CLI rather than an HTTP API.
func IsCLIWire(wire string) bool {
	return wire == "claude-code" || wire == "agy" || wire == "opencode"
}

var fields = []string{"wire", "base_url", "model", "key_env", "max_tokens", "timeout_s", "thinking", "pando_store"}

// storeRe is a pando store name (PD-R-1). OwnerStores are the owner's two
// stores, which no profile may name: a coworker's runs keep a memory of
// their own.
var storeRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// OwnerStores are agent_profiles.OWNER_STORES.
var OwnerStores = []string{"work", "home"}

// ValidPandoStore is agent_profiles.valid_pando_store: a store name that
// is not all and not one of the owner's stores.
func ValidPandoStore(s string) bool {
	return storeRe.MatchString(s) && s != "all" && s != "work" && s != "home"
}

// MaxTokensLimit is agent_profiles.MAX_TOKENS_LIMIT.
const MaxTokensLimit = 1_000_000

// TimeoutLimit is agent_profiles.TIMEOUT_LIMIT: the most seconds a profile
// may let one pando summary call take.
const TimeoutLimit = 86_400

// DefaultBase is the server a wire talks to when the profile names none.
var DefaultBase = map[string]string{"anthropic": "https://api.anthropic.com", "openai": "https://api.openai.com/v1"}

// Ambient is the variables that can hold a provider key or point a key
// elsewhere. A profiled sprig child gets none of them.
var Ambient = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY",
	"GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY",
	"SPRIG_API_KEY", "ANTHROPIC_BASE_URL", "SPRIG_BACKEND", "SPRIG_MODEL",
	"SPRIG_AGY_TIMEOUT_S",
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
var varRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidName is agent_profiles.valid_name.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Profile is agent_profiles.Profile; nil fields are None.
type Profile struct {
	Name, Wire                  string
	BaseURL, Model, KeyEnv, Key *string
	// MaxTokens is the most tokens one pando summary call may produce; nil
	// for the summarizer's default. Only pando reads it, and the bundle does
	// not carry it.
	MaxTokens *int
	// TimeoutS is the most seconds one pando summary call may take; nil for
	// the summarizer's default (120). Only pando reads it, and the bundle
	// does not carry it.
	TimeoutS *int
	// Thinking is off, low, medium or high; nil leaves the server's
	// default. Only pando reads it, and the bundle does not carry it.
	Thinking *string
	// PandoStore is the pando store a run on this profile logs into and
	// reads; nil for none. It is never work or home. The bundle carries it
	// when it is set, so a child keeps it.
	PandoStore *string
}

// Thinking values, agent_profiles.THINKING.
var ThinkingValues = []string{"off", "low", "medium", "high"}

// thinking reads a thinking value: one of ThinkingValues, as text.
// YAML 1.1 reads a bare off as false, so a false counts as off.
func thinking(v config.Value) (string, bool) {
	if v.Kind == config.Bool && !v.B {
		return "off", true
	}
	if v.Kind != config.Str {
		return "", false
	}
	for _, x := range ThinkingValues {
		if v.Text == x {
			return x, true
		}
	}
	return "", false
}

// Builtin is the built-in profile.
var Builtin = Profile{Name: Default, Wire: "claude-code"}

func optAny(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func (p Profile) entry() *pyjson.Object {
	o := pyjson.NewObject().Set("wire", p.Wire).Set("base_url", optAny(p.BaseURL)).
		Set("model", optAny(p.Model)).Set("key_env", optAny(p.KeyEnv)).Set("key", optAny(p.Key))
	if p.PandoStore != nil {
		o.Set("pando_store", *p.PandoStore)
	}
	return o
}

// Profiles is the resolved table: the valid profiles with their keys
// read, and why each other text-named entry is not a profile.
type Profiles struct {
	Valid          map[string]Profile
	Invalid        map[string]string
	DefaultProfile string
}

// Names is Profiles.names: the built-in and the valid names, sorted.
func (ps Profiles) Names() []string {
	out := []string{Default}
	for n := range ps.Valid {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// KeyNames is Profiles.key_names: every key_env the table names, sorted.
func (ps Profiles) KeyNames() []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range ps.Valid {
		if p.KeyEnv != nil && *p.KeyEnv != "" && !seen[*p.KeyEnv] {
			seen[*p.KeyEnv] = true
			out = append(out, *p.KeyEnv)
		}
	}
	sort.Strings(out)
	return out
}

// Lookup is Profiles.lookup: the profile a step names ("" is the
// built-in, or DefaultProfile when set), or why not.
func (ps Profiles) Lookup(name *string) (*Profile, string) {
	if name == nil || *name == Default {
		if ps.DefaultProfile != "" && ps.DefaultProfile != Default {
			dp := ps.DefaultProfile
			return ps.Lookup(&dp)
		}
		b := Builtin
		return &b, ""
	}
	n := *name
	if why, bad := ps.Invalid[n]; bad {
		return nil, "agent profile '" + n + "' is not valid: " + why
	}
	p, ok := ps.Valid[n]
	if !ok {
		return nil, "no agent profile named '" + n + "'; the profiles are " + strings.Join(ps.Names(), ", ")
	}
	if p.KeyEnv != nil && *p.KeyEnv != "" && p.Key == nil {
		return nil, "agent profile '" + n + "' names " + *p.KeyEnv + ", which is not set"
	}
	return &p, ""
}

// Bundle is Profiles.bundle: the table with its keys, as
// json.dumps(sort_keys=True, separators=(",", ":")).
func (ps Profiles) Bundle() []byte {
	doc := pyjson.NewObject().Set(Default, Builtin.entry())
	for n, p := range ps.Valid {
		doc.Set(n, p.entry())
	}
	return []byte(pyjson.CanonicalASCII(doc))
}

// OperatorBundle is agent_profiles.operator_bundle: the bundle an
// operator-side root starter hands to tree run, and one line for each
// profile left out of it (an invalid one, and one whose key_env is not
// set). The lines name the profile and the variable, never a key.
func OperatorBundle(ps Profiles) ([]byte, []string) {
	names := map[string]bool{}
	for n := range ps.Valid {
		names[n] = true
	}
	for n := range ps.Invalid {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	var notes []string
	doc := pyjson.NewObject().Set(Default, Builtin.entry())
	for _, n := range sorted {
		if why, bad := ps.Invalid[n]; bad {
			notes = append(notes, "agent profile '"+n+"' is left out: "+why)
			continue
		}
		p := ps.Valid[n]
		if p.KeyEnv != nil && *p.KeyEnv != "" && p.Key == nil {
			notes = append(notes, "agent profile '"+n+"' is left out: "+*p.KeyEnv+" is not set")
			continue
		}
		doc.Set(n, p.entry())
	}
	return []byte(pyjson.CanonicalASCII(doc)), notes
}

// ShownURL is agent_profiles.shown_url: scheme, host, port and path, with
// no userinfo, query or fragment.
func ShownURL(u *string) any {
	if u == nil {
		return nil
	}
	s, _, _ := strings.Cut(*u, "#")
	s, _, _ = strings.Cut(s, "?")
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		return s
	}
	authority, path, slash := strings.Cut(rest, "/")
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		authority = authority[i+1:]
	}
	if slash {
		path = "/" + path
	}
	return scheme + "://" + authority + path
}

// ListRows is agent_profiles.list_rows: one row for each valid profile, by
// name, with no key and no key variable name. key_set is false only when
// the profile names a key variable that is not set.
func ListRows(ps Profiles) []any {
	names := make([]string, 0, len(ps.Valid))
	for n := range ps.Valid {
		names = append(names, n)
	}
	sort.Strings(names)
	rows := []any{}
	for _, n := range names {
		p := ps.Valid[n]
		rows = append(rows, pyjson.NewObject().Set("name", n).Set("wire", p.Wire).
			Set("base_url", ShownURL(p.BaseURL)).Set("model", optAny(p.Model)).
			Set("key_set", p.KeyEnv == nil || p.Key != nil).
			Set("max_tokens", optInt(p.MaxTokens)).Set("thinking", optAny(p.Thinking)).
			Set("timeout_s", optInt(p.TimeoutS)).Set("pando_store", optAny(p.PandoStore)))
	}
	return rows
}

// optInt is an optional whole number as a JSON value: null when unset.
func optInt(p *int) any {
	if p == nil {
		return nil
	}
	return pyjson.Int{Text: strconv.Itoa(*p)}
}

// maxTokens reads a max_tokens value: a whole number from 1 to
// MaxTokensLimit. A bool, a float and text are not one.
func maxTokens(v config.Value) (int, bool) {
	if v.Kind != config.Int {
		return 0, false
	}
	n, err := strconv.Atoi(v.Text)
	if err != nil || n < 1 || n > MaxTokensLimit {
		return 0, false
	}
	return n, true
}

// timeoutS reads a timeout_s value: a whole number from 1 to TimeoutLimit.
func timeoutS(v config.Value) (int, bool) {
	if v.Kind != config.Int {
		return 0, false
	}
	n, err := strconv.Atoi(v.Text)
	if err != nil || n < 1 || n > TimeoutLimit {
		return 0, false
	}
	return n, true
}

func strVal(v config.Value) (*string, bool) {
	switch v.Kind {
	case config.Null:
		return nil, true
	case config.Str:
		s := v.Text
		return &s, true
	}
	return nil, false
}

// check is agent_profiles._check.
func check(name string, doc config.Value) string {
	if name == Default {
		return "default is built in"
	}
	if !ValidName(name) {
		return "its name is not 1 to 64 of A-Z a-z 0-9 . _ -"
	}
	if doc.Kind != config.Map {
		return "it is not a mapping"
	}
	var extra []string
	for _, k := range doc.Keys {
		known := false
		for _, f := range fields {
			known = known || k == f
		}
		if !known {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	if len(extra) > 0 {
		return "it has an unknown field " + extra[0]
	}
	w, has := doc.Map["wire"]
	isWire := false
	if has && w.Kind == config.Str {
		for _, x := range Wires {
			isWire = isWire || x == w.Text
		}
	}
	if !isWire {
		return "wire must be claude-code, anthropic, openai or agy"
	}
	for _, f := range []string{"base_url", "model", "key_env"} {
		if v, has := doc.Map[f]; has {
			if _, ok := strVal(v); !ok {
				return f + " must be text"
			}
		}
	}
	if v, has := doc.Map["key_env"]; has && v.Kind == config.Str && !varRe.MatchString(v.Text) {
		return "key_env must be a variable name"
	}
	mt, hasMT := doc.Map["max_tokens"]
	hasMT = hasMT && mt.Kind != config.Null
	if hasMT {
		if _, ok := maxTokens(mt); !ok {
			return "max_tokens must be a whole number from 1 to " + strconv.Itoa(MaxTokensLimit)
		}
	}
	if ts, has := doc.Map["timeout_s"]; has && ts.Kind != config.Null {
		if _, ok := timeoutS(ts); !ok {
			return "timeout_s must be a whole number from 1 to " + strconv.Itoa(TimeoutLimit)
		}
	}
	th, hasTh := doc.Map["thinking"]
	hasTh = hasTh && th.Kind != config.Null
	if hasTh {
		if _, ok := thinking(th); !ok {
			return "thinking must be off, low, medium or high"
		}
	}
	if ps, has := doc.Map["pando_store"]; has && ps.Kind != config.Null {
		if ps.Kind == config.Str && (ps.Text == "work" || ps.Text == "home") {
			return "pando_store may not be work or home: those are the owner's stores"
		}
		if ps.Kind != config.Str || !ValidPandoStore(ps.Text) {
			return "pando_store must be a store name: a-z, 0-9 and -, 1 to 32 letters, starting with a letter"
		}
	}
	if IsCLIWire(w.Text) {
		if hasTh {
			return "the " + w.Text + " wire takes no thinking"
		}
		if v, has := doc.Map["base_url"]; has && v.Kind != config.Null {
			return "the " + w.Text + " wire takes no base_url"
		}
		if v, has := doc.Map["key_env"]; has && v.Kind != config.Null {
			return "the " + w.Text + " wire takes no key_env"
		}
		if hasMT {
			return "the " + w.Text + " wire takes no max_tokens"
		}
	}
	return ""
}

// Resolve is agent_profiles.resolve: read the table raw (nil for none)
// and each key_env from lookup, once. An empty key counts as not set.
func Resolve(raw *config.Value, lookup func(string) (string, bool)) Profiles {
	ps := Profiles{Valid: map[string]Profile{}, Invalid: map[string]string{}}
	if raw == nil || raw.Kind != config.Map {
		return ps
	}
	for _, name := range raw.Keys {
		doc := raw.Map[name]
		if why := check(name, doc); why != "" {
			ps.Invalid[name] = why
			continue
		}
		p := Profile{Name: name, Wire: doc.Map["wire"].Text}
		p.BaseURL, _ = strVal(doc.Map["base_url"])
		p.Model, _ = strVal(doc.Map["model"])
		p.KeyEnv, _ = strVal(doc.Map["key_env"])
		if n, ok := maxTokens(doc.Map["max_tokens"]); ok {
			p.MaxTokens = &n
		}
		if n, ok := timeoutS(doc.Map["timeout_s"]); ok {
			p.TimeoutS = &n
		}
		if th, ok := thinking(doc.Map["thinking"]); ok {
			p.Thinking = &th
		}
		if v := doc.Map["pando_store"]; v.Kind == config.Str {
			store := v.Text
			p.PandoStore = &store
		}
		if p.KeyEnv != nil && *p.KeyEnv != "" {
			if k, ok := lookup(*p.KeyEnv); ok && k != "" {
				p.Key = &k
			}
		}
		ps.Valid[name] = p
	}
	return ps
}

// FromBundle is agent_profiles.from_bundle: the table a starter got on its
// keys descriptor. A bundle that does not read is an empty table.
func FromBundle(data []byte) Profiles {
	ps := Profiles{Valid: map[string]Profile{}, Invalid: map[string]string{}}
	if !utf8.Valid(data) {
		return ps
	}
	v, err := pyjson.LoadsPy(string(data), 900)
	if err != nil {
		return ps
	}
	doc, ok := v.(*pyjson.Object)
	if !ok {
		return ps
	}
	for _, name := range doc.Keys() {
		e, isObj := doc.Value(name).(*pyjson.Object)
		if name == Default || !isObj || !ValidName(name) {
			continue
		}
		wire, _ := e.Value("wire").(string)
		isWire := false
		for _, x := range Wires {
			isWire = isWire || x == wire
		}
		if !isWire {
			continue
		}
		str := func(k string) *string {
			if s, ok := e.Value(k).(string); ok {
				return &s
			}
			return nil
		}
		p := Profile{Name: name, Wire: wire, BaseURL: str("base_url"), Model: str("model"),
			KeyEnv: str("key_env"), Key: str("key")}
		if s := str("pando_store"); s != nil && ValidPandoStore(*s) {
			p.PandoStore = s
		}
		ps.Valid[name] = p
	}
	return ps
}

// ConfiguredTable is agent_profiles.configured_table: config.yaml's
// agent_profiles as written, or nil. A config that does not read has no
// table.
func ConfiguredTable(dataHome string) *config.Value {
	raw, err := os.ReadFile(dataHome + "/config.yaml")
	if err != nil {
		return nil
	}
	doc, err := config.Parse(string(raw))
	if err != nil || doc == nil {
		return nil
	}
	v, ok := doc.Vals["agent_profiles"]
	if !ok {
		return nil
	}
	return &v
}

// ConfiguredDefault is agent_profiles.configured_default_profile:
// config.yaml's default_profile when set to a non-empty string, else "".
func ConfiguredDefault(dataHome string) string {
	raw, err := os.ReadFile(dataHome + "/config.yaml")
	if err != nil {
		return ""
	}
	doc, err := config.Parse(string(raw))
	if err != nil || doc == nil {
		return ""
	}
	v, ok := doc.Vals["default_profile"]
	if !ok || v.Kind != config.Str {
		return ""
	}
	return v.Text
}

// ConfigText is agent_profiles.config_text: the names only.
func ConfigText(v config.Value) string {
	if v.Kind == config.Null || (v.Kind == config.Map && len(v.Keys) == 0 && v.NonStrKeys == 0) {
		return "none"
	}
	if v.Kind != config.Map {
		return "not a mapping"
	}
	names := append([]string{}, v.Keys...)
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// IsKeyName is agent_profiles.is_key_name: a variable name that may hold a
// credential, *_API_KEY or *_TOKEN. No child of the executor gets one.
func IsKeyName(name string) bool {
	return strings.HasSuffix(name, "_API_KEY") || strings.HasSuffix(name, "_TOKEN")
}
