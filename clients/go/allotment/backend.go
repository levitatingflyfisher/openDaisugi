package allotment

import (
	"context"
	"fmt"
)

// Backend is a kind of model server. The ledger itself knows no model
// server: it never loads, unloads or prompts a model. A backend is how
// a holder frees a card, and how the arbiter reads what is loaded.
//
// The name and the endpoint come from the resource ad of the card, so
// a holder on one machine frees a card on another with that card's own
// backend.
type Backend interface {
	// Name is the word the config and the ads use.
	Name() string
	// Release unloads a model, so its VRAM is free for the next holder.
	// Calls in flight on the model finish first; a holder cancels its own
	// call before it releases.
	Release(ctx context.Context, endpoint, model string) error
	// Resident reports what is loaded. It is a status read. It loads and
	// unloads nothing.
	Resident(ctx context.Context, endpoint string) ([]Loaded, error)
}

// backends is the registry. Ollama is the only backend built. The next
// ones are llama.cpp (POST /models/unload), llama-swap, vLLM (sleep
// mode) and MLX; see ADR-0031.
var backends = map[string]Backend{"ollama": Ollama{}}

// BackendFor finds a backend by its name. A name the registry does not
// know is an error: a caller never claims a card it could not release.
func BackendFor(name string) (Backend, error) {
	if b, ok := backends[name]; ok {
		return b, nil
	}
	return nil, fmt.Errorf("%q is not a model server this binary knows. It knows ollama", name)
}
