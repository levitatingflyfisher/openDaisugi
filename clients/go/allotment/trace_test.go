package allotment

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the expected effects of the golden traces")

func TestEventsRoundTripThroughATrace(t *testing.T) {
	for _, ev := range []Event{
		EvClaim{Claim: Claim{Owner: "local:pando", Holder: "follower", GPU: "0", Model: "gemma", Band: Scavenger,
			VRAMMB: 6870, EstimateS: 300, DueIn: 90 * time.Second, Yield: YieldHold, Operator: true}},
		EvClaim{Claim: Claim{Owner: "pane:w1:p3"}}, // no band, no figures
		EvRenew{Token: 7, LoadS: 43.5},
		EvRenew{Token: 7},
		EvRelease{Token: 9},
		EvTick{},
		EvObserve{GPU: "0", Loaded: []Loaded{{Model: "gemma", VRAMMB: 6870}}, LoadedKnown: true, RAMFreeMB: 21480, RAMKnown: true},
		EvObserve{},
		EvArbiterStart{},
	} {
		b, err := EncodeEvent(ev)
		if err != nil {
			t.Fatalf("%#v: %v", ev, err)
		}
		got, err := DecodeEvent(b)
		if err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		if !reflect.DeepEqual(got, ev) {
			t.Errorf("round trip of %s:\n got %#v\nwant %#v", b, got, ev)
		}
	}
}

func TestATraceRefusesWhatItDoesNotKnow(t *testing.T) {
	for name, line := range map[string]string{
		"unknown kind":    `{"evict": {"token": 1}}`,
		"two kinds":       `{"tick": {}, "start": {}}`,
		"no kind":         `{}`,
		"unknown key":     `{"renew": {"token": 1, "force": true}}`,
		"unknown band":    `{"claim": {"owner": "local", "band": "boss"}}`,
		"not json":        `tick`,
		"owner in a list": `{"claim": {"owner": ["local"]}}`,
	} {
		if ev, err := DecodeEvent([]byte(line)); err == nil {
			t.Errorf("%s: DecodeEvent took %s as %#v", name, line, ev)
		}
	}
}

func TestEveryEffectHasATraceForm(t *testing.T) {
	kinds := map[string]bool{}
	for _, f := range []Effect{
		FxGrant{Lease: Lease{Token: 1, Band: Lead, State: Held}}, FxQueue{Entry: Entry{Seq: 1, Band: Idle}, Position: 2},
		FxLower{Note: "band lowered to lead"}, FxRefuse{Code: CodeLowRAM, Message: "m"},
		FxRenewed{Lease: Lease{Token: 1, Band: Lead, State: Yielding}}, FxLeaseLost{Token: 3},
		FxYield{Token: 1, By: t0}, FxRevoke{Token: 1}, FxUnload{GPU: "0", Model: "gemma"},
		FxPersist{}, FxNotify{},
	} {
		b, err := EncodeEffect(f)
		if err != nil {
			t.Fatalf("%#v: %v", f, err)
		}
		var one map[string]json.RawMessage
		if err := json.Unmarshal(b, &one); err != nil || len(one) != 1 {
			t.Fatalf("%s is not an object with one key", b)
		}
		for k := range one {
			kinds[k] = true
		}
	}
	if len(kinds) != 11 {
		t.Fatalf("11 effects gave %d kinds: %v", len(kinds), kinds)
	}
}

func TestPolicyRoundTripsThroughJSON(t *testing.T) {
	p := propPolicy()
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var got Policy
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if !reflect.DeepEqual(got, p) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, p)
	}
	// A short document over the defaults is a whole policy.
	over := DefaultPolicy()
	if err := json.Unmarshal([]byte(`{"max_hold_s": 100, "owners": {"pane": {"ceiling": "scavenger"}}}`), &over); err != nil {
		t.Fatal(err)
	}
	if over.MaxHold != 100*time.Second || over.TTL != 60*time.Second || !over.Offered {
		t.Fatalf("policy over the defaults = %+v", over)
	}
	if r := over.Owners["pane"]; !r.HasCeiling || r.Ceiling != Scavenger {
		t.Fatalf("owners = %+v", over.Owners)
	}
	for name, doc := range map[string]string{
		"unknown key":      `{"max_call_s": 30}`,
		"negative time":    `{"ttl_s": -1}`,
		"negative weight":  `{"weight_age": -1}`,
		"bad band":         `{"remote_ceiling": "boss"}`,
		"bad owner key":    `{"owners": {"root:x": {"share": 1}}}`,
		"bad owner band":   `{"owners": {"pane": {"ceiling": "boss"}}}`,
		"negative share":   `{"owners": {"pane": {"share": -1}}}`,
		"unknown rule key": `{"owners": {"pane": {"floor": 1}}}`,
	} {
		bad := DefaultPolicy()
		if err := json.Unmarshal([]byte(doc), &bad); err == nil {
			t.Errorf("%s: took %s", name, doc)
		}
	}
}

// traceHeader is the first JSON line of a golden trace: the policy,
// written over the defaults, and the cards.
type traceHeader struct {
	Policy *Policy `json:"policy"`
	Cards  []Card  `json:"cards"`
}

// TestGoldenTraces replays each recorded trace from an empty ledger and
// compares the effects of every step. A line that starts with # is a
// comment. With -update the expected effects are written again; read
// the diff line by line before it is committed (testdata/traces/README.md).
func TestGoldenTraces(t *testing.T) {
	files, err := filepath.Glob("testdata/traces/*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 9 {
		t.Fatalf("%d golden traces, want at least 9", len(files))
	}
	for _, file := range files {
		t.Run(strings.TrimSuffix(filepath.Base(file), ".jsonl"), func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			var s State
			started := false
			for n, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
				if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
					out.WriteString(line + "\n")
					continue
				}
				if !started {
					def := DefaultPolicy()
					h := traceHeader{Policy: &def}
					if err := strict([]byte(line), &h); err != nil {
						t.Fatalf("line %d: header: %v", n+1, err)
					}
					if len(h.Cards) == 0 {
						h.Cards = []Card{boxCard()}
					}
					s, started = NewState(*h.Policy, h.Cards), true
					out.WriteString(line + "\n")
					continue
				}
				var want TraceLine
				if err := strict([]byte(line), &want); err != nil {
					t.Fatalf("line %d: %v", n+1, err)
				}
				ev, err := DecodeEvent(want.Event)
				if err != nil {
					t.Fatalf("line %d: %v", n+1, err)
				}
				if _, ok := ev.(EvArbiterStart); ok {
					if s, err = restart(s); err != nil {
						t.Fatalf("line %d: restart: %v", n+1, err)
					}
				}
				var fx []Effect
				s, fx = Step(s, ev, want.Now)
				got, err := EncodeTraceLine(want.Now, ev, fx)
				if err != nil {
					t.Fatalf("line %d: %v", n+1, err)
				}
				out.Write(got)
				out.WriteString("\n")
				var a, b any
				if json.Unmarshal(got, &a) != nil || json.Unmarshal([]byte(line), &b) != nil {
					t.Fatalf("line %d: not JSON", n+1)
				}
				if !*update && !reflect.DeepEqual(a, b) {
					t.Errorf("line %d: the effects changed.\n got %s\nwant %s", n+1, got, line)
				}
			}
			if !started {
				t.Fatal("the trace has no header line")
			}
			if *update {
				if err := os.WriteFile(file, out.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
