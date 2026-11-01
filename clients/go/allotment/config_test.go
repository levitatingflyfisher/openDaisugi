package allotment

import (
	"strings"
	"testing"
	"time"
)

func TestNilIsTheDefaults(t *testing.T) {
	for _, raw := range []string{"", "null", "{}"} {
		c, err := ParseConfig([]byte(raw))
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if c.Mode != ModeAuto || c.Backend != "ollama" || c.Endpoint != DefaultEndpoint || c.Arbiter != "" {
			t.Errorf("%q: %+v", raw, c)
		}
		if c.RouterWait != 20*time.Second || c.Policy.TTL != 60*time.Second || !c.Policy.Offered {
			t.Errorf("%q: %+v", raw, c)
		}
	}
}

func TestEveryKeyIsRead(t *testing.T) {
	c, err := ParseConfig([]byte(`{
	  "mode": "on", "backend": "ollama", "endpoint": "http://127.0.0.1:9", "arbiter": "https://box.ts.net:8443",
	  "arbiter_token_env": "BOX_TOKEN", "peers": ["https://laptop.ts.net:8443"], "models": ["gemma"], "router_wait_s": 7,
	  "offered": false, "remote_ceiling": "lead", "min_ram_free_mb": 2048,
	  "weight_fairshare": 2, "weight_age": 3, "ttl_s": 90, "notice_s": 4, "grace_lead_s": 61, "grace_scavenger_s": 31,
	  "grace_idle_s": 32, "min_run_s": 33, "age_full_s": 601, "usage_half_life_s": 7200, "switch_cost_s": 62,
	  "max_hold_s": 900, "max_declared_hold_s": 3600, "scavenger_floor_s": 1800, "scavenger_floor_window_s": 300,
	  "owners": {"local:phone": {"share": 2, "ceiling": "interactive"}, "pane": {"ceiling": "lead"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != ModeOn || c.Endpoint != "http://127.0.0.1:9" || c.Arbiter != "https://box.ts.net:8443" ||
		c.ArbiterTokenEnv != "BOX_TOKEN" || len(c.Peers) != 1 || len(c.Models) != 1 || c.RouterWait != 7*time.Second {
		t.Errorf("config = %+v", c)
	}
	p := c.Policy
	if p.Offered || p.RemoteCeiling != Lead || p.MinRAMFreeMB != 2048 || p.WeightFairshare != 2 || p.WeightAge != 3 ||
		p.TTL != 90*time.Second || p.Notice != 4*time.Second || p.GraceLead != 61*time.Second ||
		p.GraceScavenger != 31*time.Second || p.GraceIdle != 32*time.Second || p.MinRun != 33*time.Second ||
		p.AgeFull != 601*time.Second || p.UsageHalfLife != 2*time.Hour || p.SwitchCost != 62*time.Second ||
		p.MaxHold != 15*time.Minute || p.MaxDeclaredHold != time.Hour || p.ScavengerFloor != 30*time.Minute ||
		p.ScavengerFloorWindow != 5*time.Minute {
		t.Errorf("policy = %+v", p)
	}
	if r := p.Owners["local:phone"]; r.Share != 2 || !r.HasCeiling || r.Ceiling != Interactive {
		t.Errorf("owners = %+v", p.Owners)
	}
}

func TestABadConfigIsRefusedByName(t *testing.T) {
	for want, raw := range map[string]string{
		"max_call_s":    `{"max_call_s": 30}`,
		"boss":          `{"remote_ceiling": "boss"}`,
		"root:x":        `{"owners": {"root:x": {"share": 1}}}`,
		"ttl_s":         `{"ttl_s": -1}`,
		"router_wait_s": `{"router_wait_s": -1}`,
		"sometimes":     `{"mode": "sometimes"}`,
		"llama.cpp":     `{"backend": "llama.cpp"}`,
		"not a mapping": `[1, 2]`,
		"arbiter":       `{"arbiter": "box"}`,
		"peers":         `{"peers": ["box"]}`,
		"endpoint":      `{"endpoint": "ftp://x"}`,
		"arbiter_token": `{"arbiter_token_env": 3}`,
	} {
		_, err := ParseConfig([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want it to name %q", raw, err, want)
		}
	}
}

// YAML reads a bare on or off as a boolean.
func TestABareOnOrOffInYAMLIsAMode(t *testing.T) {
	for raw, want := range map[string]string{`{"mode": true}`: ModeOn, `{"mode": false}`: ModeOff, `{"mode": "auto"}`: ModeAuto} {
		c, err := ParseConfig([]byte(raw))
		if err != nil || c.Mode != want {
			t.Errorf("%s: mode %q, err %v", raw, c.Mode, err)
		}
	}
}

func TestAnOwnerRuleDefaultsToShareOne(t *testing.T) {
	c, err := ParseConfig([]byte(`{"owners": {"local:pando": {"ceiling": "scavenger"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if share, ceiling := c.Policy.rule("local:pando"); share != 1 || ceiling != Scavenger {
		t.Fatalf("rule = %v, %v", share, ceiling)
	}
}

func TestTheCallRecordKeysAreRead(t *testing.T) {
	c, err := ParseConfig(nil)
	if err != nil || c.CallsKeepMonths != DefaultCallsKeepMonths || DefaultCallsKeepMonths != 3 || len(c.RecordDoors) != 0 {
		t.Fatalf("defaults %+v %v", c, err)
	}
	c, err = ParseConfig([]byte(`{"calls": {"keep_months": 6}, "record_doors": {
	  "bifrost": {"upstream": "https://bifrost.example/openai", "listen": "127.0.0.1:11440"},
	  "inkling": {"upstream": "http://127.0.0.1:8092", "listen": "127.0.0.1:8091"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.CallsKeepMonths != 6 || c.RecordDoors["bifrost"] != (RecordDoorConfig{Upstream: "https://bifrost.example/openai", Listen: "127.0.0.1:11440"}) ||
		c.RecordDoors["inkling"].Listen != "127.0.0.1:8091" {
		t.Fatalf("config %+v", c)
	}
}

func TestABadCallRecordKeyIsRefusedByName(t *testing.T) {
	for want, raw := range map[string]string{
		"calls.keep_months":    `{"calls": {"keep_months": 0}}`,
		"calls.keep_month":     `{"calls": {"keep_month": 3}}`,
		"calls is":             `{"calls": 3}`,
		"Bad":                  `{"record_doors": {"Bad": {"upstream": "https://x.example", "listen": "127.0.0.1:1"}}}`,
		"clear text":           `{"record_doors": {"b": {"upstream": "http://x.example", "listen": "127.0.0.1:1"}}}`,
		"this machine":         `{"record_doors": {"b": {"upstream": "https://x.example", "listen": "0.0.0.0:1"}}}`,
		`unknown field "port"`: `{"record_doors": {"b": {"upstream": "https://x.example", "listen": "127.0.0.1:1", "port": 2}}}`,
		"needs both":           `{"record_doors": {"b": {"upstream": "https://x.example"}}}`,
		"both listen":          `{"record_doors": {"a": {"upstream": "https://x.example", "listen": "127.0.0.1:1"}, "b": {"upstream": "https://y.example", "listen": "127.0.0.1:1"}}}`,
		"callers know":         `{"record_doors": {"a": {"upstream": "https://x.example", "listen": "127.0.0.1:11435"}}}`,
	} {
		_, err := ParseConfig([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want it to name %q", raw, err, want)
		}
	}
}
