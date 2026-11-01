package agentprof

import (
	"strings"
	"testing"

	"daisugi-verify/internal/config"
	"daisugi-verify/internal/pyjson"
)

func table(t *testing.T, text string) *config.Value {
	t.Helper()
	doc, err := config.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	v := doc.Vals["agent_profiles"]
	return &v
}

const yamlTable = `agent_profiles:
  oai: {wire: openai, base_url: "http://127.0.0.1:9/v1", key_env: OAI_KEY}
  local: {wire: anthropic, base_url: "http://127.0.0.1:8", model: "llama3.3:70b"}
  nokey: {wire: openai, key_env: NOT_SET_HERE}
  bad: {wire: grpc}
  cc1: {wire: claude-code, key_env: X}
  default: {wire: openai}
`

func TestResolveAndLookupTexts(t *testing.T) {
	env := func(k string) (string, bool) {
		if k == "OAI_KEY" {
			return "sk-1", true
		}
		return "", false
	}
	ps := Resolve(table(t, yamlTable), env)
	if strings.Join(ps.Names(), ",") != "default,local,nokey,oai" {
		t.Fatalf("names %v", ps.Names())
	}
	want := map[string]string{
		"bad":     "wire must be claude-code, anthropic, openai or agy",
		"cc1":     "the claude-code wire takes no key_env",
		"default": "default is built in",
	}
	for k, v := range want {
		if ps.Invalid[k] != v {
			t.Fatalf("%s: %q", k, ps.Invalid[k])
		}
	}
	zzz, nokey := "zzz", "nokey"
	if _, why := ps.Lookup(&zzz); why != "no agent profile named 'zzz'; the profiles are default, local, nokey, oai" {
		t.Fatal(why)
	}
	if _, why := ps.Lookup(&nokey); why != "agent profile 'nokey' names NOT_SET_HERE, which is not set" {
		t.Fatal(why)
	}
	if p, _ := ps.Lookup(nil); p.Wire != "claude-code" {
		t.Fatal(p)
	}
	if strings.Join(ps.KeyNames(), ",") != "NOT_SET_HERE,OAI_KEY" {
		t.Fatal(ps.KeyNames())
	}
	back := FromBundle(ps.Bundle())
	if k := back.Valid["oai"].Key; k == nil || *k != "sk-1" {
		t.Fatal("the bundle lost the key")
	}
	if !strings.HasPrefix(string(ps.Bundle()), `{"default":{"base_url":null,"key":null,"key_env":null,"model":null,"wire":"claude-code"},"local":`) {
		t.Fatalf("bundle %s", ps.Bundle())
	}
}

func TestConfigText(t *testing.T) {
	if got := ConfigText(*table(t, yamlTable)); got != "bad, cc1, default, local, nokey, oai" {
		t.Fatal(got)
	}
	if got := ConfigText(*table(t, "agent_profiles:\n")); got != "none" {
		t.Fatal(got)
	}
	if got := ConfigText(*table(t, "agent_profiles: [1]\n")); got != "not a mapping" {
		t.Fatal(got)
	}
}

const maxTokensTable = `agent_profiles:
  big: {wire: openai, max_tokens: 4096}
  none: {wire: anthropic, max_tokens: null}
  plain: {wire: openai}
  top: {wire: openai, max_tokens: 1000000}
  zero: {wire: openai, max_tokens: 0}
  neg: {wire: openai, max_tokens: -5}
  text: {wire: openai, max_tokens: "400"}
  flag: {wire: openai, max_tokens: true}
  half: {wire: openai, max_tokens: 1.5}
  huge: {wire: openai, max_tokens: 1000001}
  cc: {wire: claude-code, max_tokens: 400}
`

func TestMaxTokens(t *testing.T) {
	ps := Resolve(table(t, maxTokensTable), func(string) (string, bool) { return "", false })
	bad := "max_tokens must be a whole number from 1 to 1000000"
	for _, n := range []string{"zero", "neg", "text", "flag", "half", "huge"} {
		if ps.Invalid[n] != bad {
			t.Errorf("%s: %q", n, ps.Invalid[n])
		}
	}
	if ps.Invalid["cc"] != "the claude-code wire takes no max_tokens" {
		t.Errorf("cc: %q", ps.Invalid["cc"])
	}
	for n, want := range map[string]int{"big": 4096, "top": 1000000} {
		if p := ps.Valid[n]; p.MaxTokens == nil || *p.MaxTokens != want {
			t.Errorf("%s: %v", n, p.MaxTokens)
		}
	}
	for _, n := range []string{"none", "plain"} {
		if ps.Valid[n].MaxTokens != nil {
			t.Errorf("%s: want no max_tokens", n)
		}
	}
	// A child agent's bundle does not carry it.
	if strings.Contains(string(ps.Bundle()), "max_tokens") {
		t.Errorf("bundle: %s", ps.Bundle())
	}
}

const timeoutTable = `agent_profiles:
  slow: {wire: openai, timeout_s: 240}
  none: {wire: anthropic, timeout_s: null}
  plain: {wire: openai}
  top: {wire: openai, timeout_s: 86400}
  zero: {wire: openai, timeout_s: 0}
  neg: {wire: openai, timeout_s: -5}
  text: {wire: openai, timeout_s: "400"}
  flag: {wire: openai, timeout_s: true}
  half: {wire: openai, timeout_s: 1.5}
  huge: {wire: openai, timeout_s: 86401}
  cc: {wire: claude-code, timeout_s: 300}
  cczero: {wire: claude-code, timeout_s: 0}
`

func TestTimeoutS(t *testing.T) {
	ps := Resolve(table(t, timeoutTable), func(string) (string, bool) { return "", false })
	bad := "timeout_s must be a whole number from 1 to 86400"
	for _, n := range []string{"zero", "neg", "text", "flag", "half", "huge", "cczero"} {
		if ps.Invalid[n] != bad {
			t.Errorf("%s: %q", n, ps.Invalid[n])
		}
	}
	for n, want := range map[string]int{"slow": 240, "top": 86400, "cc": 300} {
		if p := ps.Valid[n]; p.TimeoutS == nil || *p.TimeoutS != want {
			t.Errorf("%s: %v", n, p.TimeoutS)
		}
	}
	for _, n := range []string{"none", "plain"} {
		if ps.Valid[n].TimeoutS != nil {
			t.Errorf("%s: want no timeout_s", n)
		}
	}
	if strings.Contains(string(ps.Bundle()), "timeout_s") {
		t.Errorf("bundle: %s", ps.Bundle())
	}
}

func TestThinking(t *testing.T) {
	ps := Resolve(table(t, `agent_profiles:
  a: {wire: openai, thinking: off}
  b: {wire: anthropic, thinking: high}
  c: {wire: openai, thinking: null}
  d: {wire: openai}
  e: {wire: openai, thinking: none}
  f: {wire: openai, thinking: true}
  g: {wire: openai, thinking: 3}
  h: {wire: openai, thinking: High}
  cc: {wire: claude-code, thinking: off}
`), func(string) (string, bool) { return "", false })
	bad := "thinking must be off, low, medium or high"
	for _, n := range []string{"e", "f", "g", "h"} {
		if ps.Invalid[n] != bad {
			t.Errorf("%s: %q", n, ps.Invalid[n])
		}
	}
	if ps.Invalid["cc"] != "the claude-code wire takes no thinking" {
		t.Errorf("cc: %q", ps.Invalid["cc"])
	}
	for n, want := range map[string]string{"a": "off", "b": "high"} {
		if p := ps.Valid[n]; p.Thinking == nil || *p.Thinking != want {
			t.Errorf("%s: %v", n, p.Thinking)
		}
	}
	for _, n := range []string{"c", "d"} {
		if ps.Valid[n].Thinking != nil {
			t.Errorf("%s: want no thinking", n)
		}
	}
	if strings.Contains(string(ps.Bundle()), "thinking") {
		t.Errorf("bundle: %s", ps.Bundle())
	}
}

// A listed URL shows no userinfo, query or fragment.
func TestAListedURLShowsNoUserinfoQueryOrFragment(t *testing.T) {
	ps := Resolve(table(t, `agent_profiles:
  p: {wire: openai, base_url: "https://user:pass@desk.example:8443/v1/x?key=sk-1#frag"}
  q: {wire: openai, base_url: "http://tok@10.0.0.2/v1?api_key=abc"}
`), func(string) (string, bool) { return "", false })
	got := map[string]string{}
	all := ""
	for _, r := range ListRows(ps) {
		o := r.(*pyjson.Object)
		got[o.Value("name").(string)] = o.Value("base_url").(string)
		all += pyjson.CanonicalASCII(o)
	}
	if got["p"] != "https://desk.example:8443/v1/x" || got["q"] != "http://10.0.0.2/v1" {
		t.Fatalf("rows %v", got)
	}
	for _, leak := range []string{"user", "pass", "sk-1", "key=", "frag", "tok@", "abc"} {
		if strings.Contains(all, leak) {
			t.Errorf("%s shows", leak)
		}
	}
}

// pando_store is a coworker's own conversation memory: never one of the
// owner's stores. The bundle carries it, only when set.
func TestPandoStore(t *testing.T) {
	ps := Resolve(table(t, `agent_profiles:
  ana: {wire: openai, pando_store: ana}
  plain: {wire: openai}
  nul: {wire: openai, pando_store: null}
  w: {wire: openai, pando_store: work}
  h: {wire: openai, pando_store: home}
  up: {wire: openai, pando_store: Ana}
  all: {wire: openai, pando_store: all}
  num: {wire: openai, pando_store: 3}
  empty: {wire: openai, pando_store: ""}
`), func(string) (string, bool) { return "", false })
	owner := "pando_store may not be work or home: those are the owner's stores"
	bad := "pando_store must be a store name: a-z, 0-9 and -, 1 to 32 letters, starting with a letter"
	for n, want := range map[string]string{"w": owner, "h": owner, "up": bad, "all": bad, "num": bad, "empty": bad} {
		if ps.Invalid[n] != want {
			t.Errorf("%s: %q", n, ps.Invalid[n])
		}
	}
	if p := ps.Valid["ana"]; p.PandoStore == nil || *p.PandoStore != "ana" {
		t.Fatalf("ana: %v", p.PandoStore)
	}
	for _, n := range []string{"plain", "nul"} {
		if ps.Valid[n].PandoStore != nil {
			t.Errorf("%s: want no pando_store", n)
		}
	}
	back := FromBundle(ps.Bundle())
	if p := back.Valid["ana"]; p.PandoStore == nil || *p.PandoStore != "ana" {
		t.Fatalf("bundle lost it: %s", ps.Bundle())
	}
	plain := Resolve(table(t, "agent_profiles:\n  plain: {wire: openai}\n"), func(string) (string, bool) { return "", false })
	if strings.Contains(string(plain.Bundle()), "pando_store") {
		t.Errorf("bundle: %s", plain.Bundle())
	}
	got := FromBundle([]byte(`{"x":{"wire":"openai","pando_store":"work"},"y":{"wire":"openai","pando_store":"Y"}}`))
	if got.Valid["x"].PandoStore != nil || got.Valid["y"].PandoStore != nil {
		t.Fatal("a bundle named an owner's store or no store")
	}
	rows := ListRows(ps)
	for _, r := range rows {
		o := r.(*pyjson.Object)
		if o.Value("name") == "ana" && o.Value("pando_store") != "ana" {
			t.Errorf("row %v", o)
		}
	}
}

func TestAgyWirePeerAndDefaultProfile(t *testing.T) {
	ps := Resolve(table(t, `agent_profiles:
  ag: {wire: agy, model: "gemini-2.5-flash", timeout_s: 120, pando_store: ag}
  ag_base: {wire: agy, base_url: "http://127.0.0.1:9"}
  ag_key: {wire: agy, key_env: GEMINI_API_KEY}
  ag_mt: {wire: agy, max_tokens: 500}
  ag_th: {wire: agy, thinking: low}
`), func(string) (string, bool) { return "", false })
	wantInvalid := map[string]string{
		"ag_base": "the agy wire takes no base_url",
		"ag_key":  "the agy wire takes no key_env",
		"ag_mt":   "the agy wire takes no max_tokens",
		"ag_th":   "the agy wire takes no thinking",
	}
	for k, w := range wantInvalid {
		if ps.Invalid[k] != w {
			t.Errorf("%s: got %q want %q", k, ps.Invalid[k], w)
		}
	}
	ag, ok := ps.Valid["ag"]
	if !ok || ag.Wire != "agy" || ag.Model == nil || *ag.Model != "gemini-2.5-flash" || ag.TimeoutS == nil || *ag.TimeoutS != 120 {
		t.Fatalf("ag profile: %+v", ag)
	}
	// Ambient scrubbing includes provider keys and agy timeout override.
	amb := strings.Join(Ambient, ",")
	for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY", "SPRIG_AGY_TIMEOUT_S"} {
		if !strings.Contains(amb, k) {
			t.Errorf("Ambient missing %s", k)
		}
	}
	// DefaultProfile redirects nil / "default" lookups cleanly.
	ps.DefaultProfile = "ag"
	if p, why := ps.Lookup(nil); why != "" || p == nil || p.Name != "ag" || p.Wire != "agy" {
		t.Fatalf("DefaultProfile lookup(nil): %+v %q", p, why)
	}
	def := Default
	if p, why := ps.Lookup(&def); why != "" || p == nil || p.Name != "ag" {
		t.Fatalf("DefaultProfile lookup(default): %+v %q", p, why)
	}
	// Bundle round-trip preserves agy profile.
	back := FromBundle(ps.Bundle())
	if back.Valid["ag"].Wire != "agy" {
		t.Fatalf("bundle lost agy wire: %s", ps.Bundle())
	}
}
