package allotment

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// A trace is a recorded run of the ledger: one line for each step, with
// the time, the event and the effects. Because Step is a function, a
// trace replays exactly. The golden traces under testdata/traces pin
// the effects of whole scenarios, and a failing property test can be
// kept as one.
//
// An event or an effect is written as an object with one key, its
// kind: {"claim": {...}}, {"grant": {...}}.

// TraceLine is one step of a trace.
type TraceLine struct {
	Now     time.Time         `json:"now"`
	Event   json.RawMessage   `json:"event"`
	Effects []json.RawMessage `json:"effects"`
}

// claimWire is a claim as a trace and the wire carry it: times are
// durations in seconds, never clock times, so the skew between two
// hosts changes nothing. An empty band is a claim that named none.
type claimWire struct {
	Owner     Owner   `json:"owner,omitempty"`
	Holder    string  `json:"holder,omitempty"`
	GPU       string  `json:"gpu,omitempty"`
	Model     string  `json:"model,omitempty"`
	Operator  bool    `json:"operator,omitempty"`
	Band      string  `json:"band,omitempty"`
	VRAMMB    int     `json:"vram_mb,omitempty"`
	EstimateS int     `json:"estimate_s,omitempty"`
	DueInS    float64 `json:"due_in_s,omitempty"`
	Yield     Yield   `json:"yield,omitempty"`
	Serves    string  `json:"serves,omitempty"`
	Reach     string  `json:"reach,omitempty"`
}

func claimToWire(c Claim) claimWire {
	w := claimWire{Owner: c.Owner, Holder: c.Holder, GPU: c.GPU, Model: c.Model, Operator: c.Operator,
		VRAMMB: c.VRAMMB, EstimateS: c.EstimateS, DueInS: c.DueIn.Seconds(), Yield: c.Yield,
		Serves: c.Serves, Reach: c.Reach.String()}
	if c.Band != BandUnset {
		w.Band = c.Band.String()
	}
	return w
}

func (w claimWire) claim() (Claim, error) {
	c := Claim{Owner: w.Owner, Holder: w.Holder, GPU: w.GPU, Model: w.Model, Operator: w.Operator,
		VRAMMB: w.VRAMMB, EstimateS: w.EstimateS, Yield: w.Yield, Serves: w.Serves,
		DueIn: time.Duration(w.DueInS * float64(time.Second))}
	if w.Band != "" {
		b, err := ParseBand(w.Band)
		if err != nil {
			return Claim{}, err
		}
		c.Band = b
	}
	if w.Reach != "" {
		r, err := ParseReach(w.Reach)
		if err != nil {
			return Claim{}, err
		}
		c.Reach = r
	}
	return c, nil
}

type renewWire struct {
	Token uint64  `json:"token"`
	LoadS float64 `json:"load_s,omitempty"`
}

type tokenWire struct {
	Token uint64 `json:"token"`
}

type releaseWire struct {
	Token uint64   `json:"token"`
	Run   *runWire `json:"run,omitempty"`
}

type runWire struct {
	Kind   string `json:"kind"`
	PeakMB int    `json:"peak_mb"`
	End    string `json:"end"`
}

type observeWire struct {
	GPU         string   `json:"gpu,omitempty"`
	Loaded      []Loaded `json:"loaded,omitempty"`
	LoadedKnown bool     `json:"loaded_known,omitempty"`
	RAMFreeMB   int      `json:"ram_free_mb,omitempty"`
	RAMKnown    bool     `json:"ram_known,omitempty"`
}

func oneKey(kind string, v any) ([]byte, error) {
	return json.Marshal(map[string]any{kind: v})
}

// EncodeEvent writes an event as an object with one key, its kind.
func EncodeEvent(e Event) ([]byte, error) {
	switch e := e.(type) {
	case EvClaim:
		return oneKey("claim", claimToWire(e.Claim))
	case EvRenew:
		return oneKey("renew", renewWire{Token: e.Token, LoadS: e.LoadS})
	case EvRelease:
		w := releaseWire{Token: e.Token}
		if e.Run != nil {
			w.Run = &runWire{Kind: e.Run.Kind, PeakMB: e.Run.PeakMB, End: string(e.Run.End)}
		}
		return oneKey("release", w)
	case EvTick:
		return oneKey("tick", struct{}{})
	case EvObserve:
		return oneKey("observe", observeWire{GPU: e.GPU, Loaded: e.Loaded, LoadedKnown: e.LoadedKnown,
			RAMFreeMB: e.RAMFreeMB, RAMKnown: e.RAMKnown})
	case EvArbiterStart:
		return oneKey("start", struct{}{})
	}
	return nil, fmt.Errorf("the trace does not know the event %T", e)
}

// strict decodes JSON and refuses a key the struct does not have.
func strict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// DecodeEvent reads an event written by EncodeEvent. A kind or a key it
// does not know is an error.
func DecodeEvent(b []byte) (Event, error) {
	var kinds map[string]json.RawMessage
	if err := json.Unmarshal(b, &kinds); err != nil {
		return nil, err
	}
	if len(kinds) != 1 {
		return nil, fmt.Errorf("an event has one key, its kind; this one has %d", len(kinds))
	}
	for kind, body := range kinds {
		switch kind {
		case "claim":
			var w claimWire
			if err := strict(body, &w); err != nil {
				return nil, err
			}
			c, err := w.claim()
			if err != nil {
				return nil, err
			}
			return EvClaim{Claim: c}, nil
		case "renew":
			var w renewWire
			if err := strict(body, &w); err != nil {
				return nil, err
			}
			return EvRenew{Token: w.Token, LoadS: w.LoadS}, nil
		case "release":
			var w releaseWire
			if err := strict(body, &w); err != nil {
				return nil, err
			}
			e := EvRelease{Token: w.Token}
			if w.Run != nil {
				end, err := ParseRunEnd(w.Run.End)
				if err != nil {
					return nil, err
				}
				e.Run = &RunReport{Kind: w.Run.Kind, PeakMB: w.Run.PeakMB, End: end}
			}
			return e, nil
		case "tick":
			return EvTick{}, nil
		case "observe":
			var w observeWire
			if err := strict(body, &w); err != nil {
				return nil, err
			}
			return EvObserve{GPU: w.GPU, Loaded: w.Loaded, LoadedKnown: w.LoadedKnown,
				RAMFreeMB: w.RAMFreeMB, RAMKnown: w.RAMKnown}, nil
		case "start":
			return EvArbiterStart{}, nil
		default:
			return nil, fmt.Errorf("%q is not a kind of event", kind)
		}
	}
	return nil, nil
}

// EncodeEffect writes an effect as an object with one key, its kind.
func EncodeEffect(f Effect) ([]byte, error) {
	switch f := f.(type) {
	case FxGrant:
		return oneKey("grant", f.Lease)
	case FxQueue:
		return oneKey("queue", struct {
			Entry
			Position int `json:"position"`
		}{f.Entry, f.Position})
	case FxLower:
		return oneKey("lower", struct {
			Note string `json:"note"`
		}{f.Note})
	case FxRefuse:
		return oneKey("refuse", struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{f.Code, f.Message})
	case FxRenewed:
		return oneKey("renewed", f.Lease)
	case FxLeaseLost:
		return oneKey("lease_lost", tokenWire{Token: f.Token})
	case FxYield:
		return oneKey("yield", struct {
			Token uint64    `json:"token"`
			By    time.Time `json:"by"`
		}{f.Token, f.By})
	case FxRevoke:
		return oneKey("revoke", tokenWire{Token: f.Token})
	case FxUnload:
		return oneKey("unload", struct {
			GPU   string `json:"gpu"`
			Model string `json:"model"`
		}{f.GPU, f.Model})
	case FxPersist:
		return oneKey("persist", struct{}{})
	case FxNotify:
		return oneKey("notify", struct{}{})
	}
	return nil, fmt.Errorf("the trace does not know the effect %T", f)
}

// EncodeTraceLine writes one step of a trace as one line of JSON.
func EncodeTraceLine(now time.Time, e Event, fx []Effect) ([]byte, error) {
	ev, err := EncodeEvent(e)
	if err != nil {
		return nil, err
	}
	line := TraceLine{Now: now, Event: ev, Effects: []json.RawMessage{}}
	for _, f := range fx {
		b, err := EncodeEffect(f)
		if err != nil {
			return nil, err
		}
		line.Effects = append(line.Effects, b)
	}
	return json.Marshal(line)
}

// jsonMarshal is json.Marshal that leaves <, > and & as they are, so a
// file a person reads holds no \u escapes.
func jsonMarshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
