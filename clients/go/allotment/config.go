package allotment

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"time"
)

// The modes of the allotment section.
const (
	// ModeAuto uses a ledger when this machine has one, and otherwise
	// leaves every hook idle.
	ModeAuto = "auto"
	// ModeOn expects a ledger: a missing one is an outage.
	ModeOn = "on"
	// ModeOff leaves every hook idle.
	ModeOff = "off"
)

// DefaultEndpoint is where the model server of this machine answers.
const DefaultEndpoint = "http://127.0.0.1:11435"

// Config is the allotment section of the config.
type Config struct {
	Mode     string
	Backend  string
	Endpoint string
	// Arbiter is a tailnet URL, or empty for this machine's coppice socket.
	Arbiter         string
	ArbiterTokenEnv string
	Peers           []string
	// PeerPlaces is the privacy class of a peer, by its URL. A peer not
	// listed is in the house.
	PeerPlaces map[string]Reach
	Models     []string
	// RouterWait is how long the router waits for a lease.
	RouterWait time.Duration
	Policy     Policy
	// CallsKeepMonths is how many months of the call record stay in
	// place (calls.keep_months); the nightly auto tend moves older month
	// files aside.
	CallsKeepMonths int
	// RecordDoors are the doors that record and claim nothing, by name
	// (record_doors).
	RecordDoors map[string]RecordDoorConfig
}

// DefaultCallsKeepMonths is calls.keep_months when it is not set. Three
// months see a monthly job three times, which is the fewest repeats the
// improver can judge a template on, and keep chat text no longer than
// that.
const DefaultCallsKeepMonths = 3

// RecordDoorConfig is one entry of record_doors.
type RecordDoorConfig struct {
	// Upstream is the base URL the door sends calls to: https, or http
	// on this machine.
	Upstream string `json:"upstream"`
	// Listen is the door's own address, on this machine.
	Listen string `json:"listen"`
}

// DefaultConfig is the section before anything is configured.
func DefaultConfig() Config {
	return Config{Mode: ModeAuto, Backend: "ollama", Endpoint: DefaultEndpoint,
		RouterWait: 20 * time.Second, Policy: DefaultPolicy(), CallsKeepMonths: DefaultCallsKeepMonths}
}

// ParseConfig reads the allotment section as JSON. The caller converts
// the YAML, since this package holds no cgo and the config reader does.
// Nothing, or null, is the defaults. A key it does not know, a band
// outside the four, a backend this binary does not know and a negative
// number are errors that name what is wrong.
func ParseConfig(raw []byte) (Config, error) {
	c := DefaultConfig()
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return c, nil
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return c, fmt.Errorf("the allotment section is not a mapping")
	}
	// YAML reads a bare on or off as a boolean, so `mode: on` arrives as
	// true.
	switch string(keys["mode"]) {
	case "true":
		keys["mode"] = json.RawMessage(`"on"`)
	case "false":
		keys["mode"] = json.RawMessage(`"off"`)
	}
	if err := parseCalls(&c, keys); err != nil {
		return c, err
	}
	var routerWait = int(c.RouterWait / time.Second)
	var peerPlaces map[string]string
	for _, f := range []struct {
		key string
		to  any
	}{
		{"mode", &c.Mode}, {"backend", &c.Backend}, {"endpoint", &c.Endpoint}, {"arbiter", &c.Arbiter},
		{"arbiter_token_env", &c.ArbiterTokenEnv}, {"peers", &c.Peers}, {"models", &c.Models},
		{"router_wait_s", &routerWait}, {"peer_places", &peerPlaces},
	} {
		v, ok := keys[f.key]
		if !ok {
			continue
		}
		delete(keys, f.key)
		if string(v) == "null" {
			continue
		}
		if err := json.Unmarshal(v, f.to); err != nil {
			return c, fmt.Errorf("allotment.%s has the wrong type", f.key)
		}
	}
	switch c.Mode {
	case ModeAuto, ModeOn, ModeOff:
	default:
		return c, fmt.Errorf("allotment.mode is %q; use auto, on or off", c.Mode)
	}
	if routerWait < 0 {
		return c, fmt.Errorf("allotment.router_wait_s cannot be negative")
	}
	c.RouterWait = time.Duration(routerWait) * time.Second
	if _, err := BackendFor(c.Backend); err != nil {
		return c, fmt.Errorf("allotment.backend: %w", err)
	}
	if !httpURL(c.Endpoint) {
		return c, fmt.Errorf("allotment.endpoint is %q, which is not an http URL", c.Endpoint)
	}
	if c.Arbiter != "" && !httpURL(c.Arbiter) {
		return c, fmt.Errorf("allotment.arbiter is %q, which is not an http URL", c.Arbiter)
	}
	for _, p := range c.Peers {
		if !httpURL(p) {
			return c, fmt.Errorf("allotment.peers has %q, which is not an http URL", p)
		}
	}
	listed := map[string]bool{}
	for _, p := range c.Peers {
		listed[p] = true
	}
	for url, word := range peerPlaces {
		if !listed[url] {
			return c, fmt.Errorf("allotment.peer_places names %q, which is not in allotment.peers", url)
		}
		place, err := ParseReach(word)
		if err != nil {
			return c, fmt.Errorf("allotment.peer_places: %w", err)
		}
		if place == Device {
			return c, fmt.Errorf("allotment.peer_places: a peer is never on this device")
		}
		if c.PeerPlaces == nil {
			c.PeerPlaces = map[string]Reach{}
		}
		c.PeerPlaces[url] = place
	}
	for name, d := range c.RecordDoors {
		if SameEndpoint("http://"+d.Listen, c.Endpoint) {
			return c, fmt.Errorf("allotment.record_doors.%s listens on %s, the port the callers know for the local door", name, d.Listen)
		}
	}
	// What is left is the policy, read over the defaults.
	rest, err := json.Marshal(keys)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(rest, &c.Policy); err != nil {
		return c, fmt.Errorf("the allotment section: %w", err)
	}
	return c, nil
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// parseCalls reads calls and record_doors out of keys.
func parseCalls(c *Config, keys map[string]json.RawMessage) error {
	if raw, ok := keys["calls"]; ok {
		delete(keys, "calls")
		var calls map[string]json.RawMessage
		if string(raw) != "null" {
			if err := json.Unmarshal(raw, &calls); err != nil {
				return fmt.Errorf("allotment.calls is not a mapping")
			}
		}
		for k, v := range calls {
			if k != "keep_months" {
				return fmt.Errorf("allotment.calls.%s is not a key; the key is keep_months", k)
			}
			if json.Unmarshal(v, &c.CallsKeepMonths) != nil || c.CallsKeepMonths < 1 {
				return fmt.Errorf("allotment.calls.keep_months must be a whole number above 0")
			}
		}
	}
	raw, ok := keys["record_doors"]
	if !ok {
		return nil
	}
	delete(keys, "record_doors")
	var doors map[string]json.RawMessage
	if string(raw) != "null" {
		if err := json.Unmarshal(raw, &doors); err != nil {
			return fmt.Errorf("allotment.record_doors is not a mapping of names")
		}
	}
	listens := map[string]string{}
	for name, v := range doors {
		var d RecordDoorConfig
		if err := strict(v, &d); err != nil {
			return fmt.Errorf("allotment.record_doors.%s: %w", name, err)
		}
		if d.Upstream == "" || d.Listen == "" {
			return fmt.Errorf("allotment.record_doors.%s needs both upstream and listen", name)
		}
		if _, err := NewRecordDoor(name, d.Upstream); err != nil {
			return fmt.Errorf("allotment.record_doors: %w", err)
		}
		host, _, err := net.SplitHostPort(d.Listen)
		if err != nil || !LoopbackHost(host) {
			return fmt.Errorf("allotment.record_doors.%s listens on %q: a record door listens on this machine only (127.0.0.1:PORT)", name, d.Listen)
		}
		if other, dup := listens[d.Listen]; dup {
			return fmt.Errorf("allotment.record_doors.%s and %s both listen on %s", other, name, d.Listen)
		}
		listens[d.Listen] = name
		if c.RecordDoors == nil {
			c.RecordDoors = map[string]RecordDoorConfig{}
		}
		c.RecordDoors[name] = d
	}
	return nil
}
