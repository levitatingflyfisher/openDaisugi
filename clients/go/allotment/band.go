// Package allotment shares each GPU among the callers of local models.
//
// The core is one pure function, Step. It takes a state, an event and
// the time, and returns the next state and the effects. It does no I/O,
// reads no clock and starts no goroutine. The coppice server drives it:
// it maps requests to events, runs Step, and performs the effects.
//
// The formal statement is docs/spec/allotment.md. The decision is
// ADR-0031. The package holds no cgo, so coppice can link it.
package allotment

import "fmt"

// Band is the importance of a claim. A band may preempt only the bands
// below it. The zero value is no band: a claim that names none is lead.
type Band int

const (
	// BandUnset is a claim that named no band.
	BandUnset Band = iota
	// Idle runs only when nothing else wants the card. It never evicts
	// and may wait for ever.
	Idle
	// Scavenger is background work with a bounded floor. It evicts only
	// idle.
	Scavenger
	// Lead is long-running work, and the default.
	Lead
	// Interactive is work a person is waiting on. Nothing preempts it.
	Interactive
)

var bandNames = map[Band]string{
	Idle: "idle", Scavenger: "scavenger", Lead: "lead", Interactive: "interactive",
}

// ParseBand reads one of the four band names. Any other text is an
// error: an unknown band is refused, never guessed.
func ParseBand(s string) (Band, error) {
	for b, name := range bandNames {
		if s == name {
			return b, nil
		}
	}
	return BandUnset, fmt.Errorf("%q is not a band. The bands are interactive, lead, scavenger and idle", s)
}

func (b Band) String() string {
	if name, ok := bandNames[b]; ok {
		return name
	}
	return "unset"
}

// MayPreempt reports whether a claim of band b may ask a lease of band
// victim to yield. There is no preemption inside a band.
func (b Band) MayPreempt(victim Band) bool {
	return b != BandUnset && victim != BandUnset && b > victim
}

// MarshalText writes the band's name, so JSON and YAML carry words.
func (b Band) MarshalText() ([]byte, error) {
	name, ok := bandNames[b]
	if !ok {
		return nil, fmt.Errorf("band %d has no name", int(b))
	}
	return []byte(name), nil
}

// UnmarshalText reads one of the four names.
func (b *Band) UnmarshalText(text []byte) error {
	got, err := ParseBand(string(text))
	if err != nil {
		return err
	}
	*b = got
	return nil
}
