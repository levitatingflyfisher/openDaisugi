package steward

import (
	"errors"
	"math"
)

// Usage is what a call reports of its tokens, each kind apart (S17b):
// uncached input, input written to the prompt cache, input read from it,
// and output.
type Usage struct {
	Input      int64 `json:"input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	Output     int64 `json:"output_tokens"`
}

// Counted is the tokens the event budget counts (S17a): uncached input,
// cache writes and output. A cache read is not counted: it is the frozen
// view and the rules, served from the cache at a tenth of the price.
func (u Usage) Counted() int64 { return u.Input + u.CacheWrite + u.Output }

// Prices are dollars per million tokens of each kind (config prices).
type Prices struct {
	Input      float64 `json:"input"`
	CacheWrite float64 `json:"cache_write"`
	CacheRead  float64 `json:"cache_read"`
	Output     float64 `json:"output"`
}

// DefaultPrices are Sonnet's: $3 input, $3.75 a cache write, $0.30 a
// cache read and $15 output, per million tokens.
func DefaultPrices() Prices { return Prices{Input: 3, CacheWrite: 3.75, CacheRead: 0.30, Output: 15} }

func (p Prices) check() error {
	for _, v := range []float64{p.Input, p.CacheWrite, p.CacheRead, p.Output} {
		if v < 0 || v > 1000 || math.IsNaN(v) {
			return errors.New("each price is from 0 to 1000 dollars per million tokens")
		}
	}
	return nil
}

// Dollars is what u costs at p.
func (p Prices) Dollars(u Usage) float64 {
	return (float64(u.Input)*p.Input + float64(u.CacheWrite)*p.CacheWrite + float64(u.CacheRead)*p.CacheRead +
		float64(u.Output)*p.Output) / 1e6
}

// EventCost is one event's calls, priced (S17b).
type EventCost struct {
	EventID int64   `json:"event_id"`
	Sender  string  `json:"sender"`
	Status  string  `json:"status"`
	Calls   int     `json:"calls"`
	Usage   Usage   `json:"usage"`
	Dollars float64 `json:"dollars"`
	// Unknown counts the calls that reported no usage: their cost is not
	// in Dollars.
	Unknown int `json:"unknown"`
}

// CostReport is every event's cost and the total (S17b).
type CostReport struct {
	Prices  Prices      `json:"prices"`
	Events  []EventCost `json:"events"`
	Usage   Usage       `json:"usage"`
	Dollars float64     `json:"dollars"`
	Unknown int         `json:"unknown"`
}

// Cost prices every call in the store at p, per event and in all.
func (s *Store) Cost(p Prices) (CostReport, error) {
	rep := CostReport{Prices: p, Events: []EventCost{}}
	evs, err := s.Events(true)
	if err != nil {
		return rep, err
	}
	calls, err := s.calls("")
	if err != nil {
		return rep, err
	}
	byEvent := map[int64][]CallRow{}
	for _, c := range calls {
		byEvent[c.EventID] = append(byEvent[c.EventID], c)
	}
	for _, ev := range evs {
		cs := byEvent[ev.ID]
		if len(cs) == 0 {
			continue
		}
		ec := EventCost{EventID: ev.ID, Sender: ev.Sender, Status: ev.Status, Calls: len(cs)}
		for _, c := range cs {
			if c.Usage == nil {
				ec.Unknown++
				continue
			}
			ec.Usage.Input += c.Usage.Input
			ec.Usage.CacheWrite += c.Usage.CacheWrite
			ec.Usage.CacheRead += c.Usage.CacheRead
			ec.Usage.Output += c.Usage.Output
		}
		ec.Dollars = p.Dollars(ec.Usage)
		rep.Events = append(rep.Events, ec)
		rep.Usage.Input += ec.Usage.Input
		rep.Usage.CacheWrite += ec.Usage.CacheWrite
		rep.Usage.CacheRead += ec.Usage.CacheRead
		rep.Usage.Output += ec.Usage.Output
		rep.Unknown += ec.Unknown
	}
	rep.Dollars = p.Dollars(rep.Usage)
	return rep, nil
}
