package allotment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Ollama is the Ollama backend. It uses Ollama's native API only, and
// never the OpenAI-compatible /v1 path: whether /v1 honours keep_alive
// was not verified, so nothing here depends on it.
type Ollama struct{}

// ollamaClient talks to a model server on this machine or on the
// tailnet, so it uses no proxy. Every call is bounded by its context.
var ollamaClient = &http.Client{Transport: &http.Transport{Proxy: nil}}

// maxOllamaReply bounds what is read of a reply.
const maxOllamaReply = 1 << 20

func (Ollama) Name() string { return "ollama" }

// ollamaURL is the native URL for a path. The endpoint may be written
// as an OpenAI-style base URL, as agent profiles do; a trailing /v1 is
// dropped.
func ollamaURL(endpoint, path string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%q is not the URL of a model server", endpoint)
	}
	base := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")
	u.Path = strings.TrimRight(base, "/") + path
	u.RawQuery, u.Fragment = "", ""
	return u.String(), nil
}

// Release unloads a model the way `ollama stop` does: a generate call
// with no prompt and keep_alive 0. Ollama unloads the model once the
// calls in flight on it have finished.
func (Ollama) Release(ctx context.Context, endpoint, model string) error {
	if model == "" {
		return fmt.Errorf("a release needs the name of the model")
	}
	target, err := ollamaURL(endpoint, "/api/generate")
	if err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Model     string `json:"model"`
		KeepAlive int    `json:"keep_alive"`
	}{model, 0})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := ollamaClient.Do(req)
	if err != nil {
		return fmt.Errorf("ollama did not take the unload of %s: %w", model, err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, maxOllamaReply))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama answered %d to the unload of %s", resp.StatusCode, model)
	}
	return nil
}

// Resident reads GET /api/ps: the loaded models and their VRAM. A reply
// it cannot read is an error and never an empty list, since an empty
// list would say that nothing is loaded.
func (Ollama) Resident(ctx context.Context, endpoint string) ([]Loaded, error) {
	target, err := ollamaURL(endpoint, "/api/ps")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := ollamaClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama did not say what is loaded: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOllamaReply))
	if err != nil {
		return nil, fmt.Errorf("ollama did not say what is loaded: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama answered %d when asked what is loaded", resp.StatusCode)
	}
	var reply struct {
		Models *[]struct {
			Name     string `json:"name"`
			Model    string `json:"model"`
			SizeVRAM int64  `json:"size_vram"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil || reply.Models == nil {
		return nil, fmt.Errorf("the reply to /api/ps is not Ollama's list of loaded models")
	}
	loaded := []Loaded{}
	for _, m := range *reply.Models {
		name := m.Name
		if name == "" {
			name = m.Model
		}
		if name == "" {
			continue
		}
		loaded = append(loaded, Loaded{Model: name, VRAMMB: int(m.SizeVRAM / (1 << 20))})
	}
	sortLoaded(loaded)
	return loaded, nil
}
