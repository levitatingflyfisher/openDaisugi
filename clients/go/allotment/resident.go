package allotment

import (
	"sort"
	"time"
)

// Where the resident record of a card came from.
const (
	// SourceObserved is what the backend said is loaded.
	SourceObserved = "observed"
	// SourceReported is what holders declared, used when the backend did
	// not answer. It can be stale after a stray load.
	SourceReported = "reported"
)

// The range a measured load time is held to. The cold loads measured on
// the reference box were 37 to 164 s.
const (
	minSwitchCost = time.Second
	maxSwitchCost = 10 * time.Minute
)

// CardState is what the ledger knows is loaded on one card.
type CardState struct {
	GPU string `json:"gpu"`
	// Loaded is the backend's own answer. It counts only while Observed.
	Loaded   []Loaded `json:"loaded,omitempty"`
	Observed bool     `json:"observed,omitempty"`
	// Reported is the models of the last holders, by their own word. A
	// model stays loaded after a release, so this outlives the lease.
	Reported []Loaded `json:"reported,omitempty"`
}

// ModelCost is the last load time a holder measured for a model.
type ModelCost struct {
	Model   string  `json:"model"`
	Seconds float64 `json:"seconds"`
}

// cardState returns the record of a card, making it when there is none.
// The list stays sorted by gpu.
func (s *State) cardState(gpu string) *CardState {
	i := sort.Search(len(s.CardStates), func(i int) bool { return s.CardStates[i].GPU >= gpu })
	if i < len(s.CardStates) && s.CardStates[i].GPU == gpu {
		return &s.CardStates[i]
	}
	s.CardStates = append(s.CardStates, CardState{})
	copy(s.CardStates[i+1:], s.CardStates[i:])
	s.CardStates[i] = CardState{GPU: gpu}
	return &s.CardStates[i]
}

// resident is what is loaded on a card and where the fact came from:
// the backend's answer when there is one, else the holders' reports. The
// memory card has nothing loaded: a job frees its memory by ending, and a
// model a ram lease named is not resident there (a report in an older
// ledger file is ignored).
func (s State) resident(gpu string) ([]Loaded, string) {
	if c, ok := s.card(gpu); ok && isRAM(c) {
		return nil, SourceReported
	}
	for _, cs := range s.CardStates {
		if cs.GPU != gpu {
			continue
		}
		if cs.Observed {
			return cs.Loaded, SourceObserved
		}
		return cs.Reported, SourceReported
	}
	return nil, SourceReported
}

// isLoaded reports whether a model is loaded on a card.
func (s State) isLoaded(gpu, model string) bool {
	loaded, _ := s.resident(gpu)
	for _, l := range loaded {
		if l.Model == model {
			return true
		}
	}
	return false
}

// unleased is the loaded models of a card that no lease accounts for: a
// stray load, or what a dead holder left. The next claimant unloads it.
func (s State) unleased(gpu string) []Loaded {
	loaded, _ := s.resident(gpu)
	var out []Loaded
	for _, m := range loaded {
		held := false
		for _, l := range s.Leases {
			held = held || (l.GPU == gpu && l.Model == m.Model)
		}
		if !held {
			out = append(out, m)
		}
	}
	return out
}

// report records the models of the live leases of a card as what its
// holders declared. The memory card keeps no report: it has no backend to
// observe, so a report there would outlive every lease (14 Nov).
func (s *State) report(gpu string) {
	if c, ok := s.card(gpu); ok && isRAM(c) {
		return
	}
	var models []Loaded
	for _, l := range s.Leases {
		if l.GPU != gpu || l.Model == "" {
			continue
		}
		seen := false
		for i := range models {
			if models[i].Model == l.Model {
				models[i].VRAMMB += l.VRAMMB
				seen = true
			}
		}
		if !seen {
			models = append(models, Loaded{Model: l.Model, VRAMMB: l.VRAMMB})
		}
	}
	if len(models) == 0 {
		return
	}
	sortLoaded(models)
	s.cardState(gpu).Reported = models
}

func sortLoaded(models []Loaded) {
	sort.Slice(models, func(i, j int) bool { return models[i].Model < models[j].Model })
}

func sameLoaded(a, b []Loaded) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// switchCost is the cost of loading a model: the last load time a
// holder measured for it, or the policy's figure before any.
func (s State) switchCost(model string) time.Duration {
	for _, c := range s.SwitchCosts {
		if c.Model == model {
			return time.Duration(c.Seconds * float64(time.Second))
		}
	}
	return s.Policy.SwitchCost
}

// setSwitchCost records a measured load time, held to a sane range. The
// list stays sorted by model.
func (s *State) setSwitchCost(model string, seconds float64) {
	if model == "" || seconds <= 0 {
		return
	}
	seconds = min(max(seconds, minSwitchCost.Seconds()), maxSwitchCost.Seconds())
	i := sort.Search(len(s.SwitchCosts), func(i int) bool { return s.SwitchCosts[i].Model >= model })
	if i < len(s.SwitchCosts) && s.SwitchCosts[i].Model == model {
		s.SwitchCosts[i].Seconds = seconds
		return
	}
	s.SwitchCosts = append(s.SwitchCosts, ModelCost{})
	copy(s.SwitchCosts[i+1:], s.SwitchCosts[i:])
	s.SwitchCosts[i] = ModelCost{Model: model, Seconds: seconds}
}

// affinity is 1 for a waiting claim whose model is loaded on its card,
// and for one that has waited longer than the cost of loading its
// model. So a waiter for the loaded model goes first in its band and
// bucket, and a waiter for another model is passed for at most the cost
// of the swap it asks for. After that its earlier arrival wins.
func (s State) affinity(e Entry, now time.Time) int {
	if e.Model == "" {
		return 0
	}
	if s.isLoaded(e.GPU, e.Model) || now.Sub(e.EnqueuedAt) > s.switchCost(e.Model) {
		return 1
	}
	return 0
}
