package allotment

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A loaded model takes more of the card than its file: the runner's own
// buffers and the context come on top. Three readings on the reference
// box on 10 November 2026 gave 1.03 to 1.22 times the file, so a claim is
// the file and a quarter more. A claim too large only makes a job wait.
// A claim too small lets two models onto a card that cannot hold both.
const (
	runnerRoomNum = 5
	runnerRoomDen = 4
)

// The list of models took 18 s on the reference box under load, so it is
// read in the background and never on the way to a call. What is loaded
// is a quick read and is read more often.
const (
	sizesEvery      = 10 * time.Minute
	sizesRetryEvery = 30 * time.Second
	sizesTimeout    = 90 * time.Second
	observeEvery    = 30 * time.Second
	observeTimeout  = 5 * time.Second
)

// ModelSizes is what each model of a model server takes on the card: the
// largest size measured while it was loaded, or else an estimate from its
// file. A measurement includes the context the callers used, which the
// file does not.
type ModelSizes struct {
	endpoint string
	mu       sync.Mutex
	mb       map[string]int // estimates from the files
	measured map[string]int // the largest size seen on the card
}

// NewModelSizes makes an empty table for the Ollama server at endpoint.
func NewModelSizes(endpoint string) *ModelSizes {
	return &ModelSizes{endpoint: endpoint, mb: map[string]int{}, measured: map[string]int{}}
}

// withTag is a model's name as the server files it. A name with no tag
// means the tag "latest". A colon before the last slash is a port.
func withTag(name string) string {
	if i := strings.LastIndex(name, "/"); !strings.Contains(name[i+1:], ":") {
		return name + ":latest"
	}
	return name
}

// MB is the size to claim for a model, and 0 when it is not known. It
// never waits.
func (s *ModelSizes) MB(model string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mb, ok := s.measured[withTag(model)]; ok {
		return mb
	}
	return s.mb[withTag(model)]
}

// Observe reads what is loaded on the card now and keeps, for each model,
// the largest size seen. A model that spilled to the CPU counts its whole
// size: it took all the card it could get.
func (s *ModelSizes) Observe(ctx context.Context) error {
	target, err := ollamaURL(s.endpoint, "/api/ps")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := ollamaClient.Do(req)
	if err != nil {
		return fmt.Errorf("the model server did not say what is loaded: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the model server answered %d when asked what is loaded", resp.StatusCode)
	}
	var ps struct {
		Models []struct {
			Name     string `json:"name"`
			Size     int64  `json:"size"`
			SizeVRAM int64  `json:"size_vram"`
		} `json:"models"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOllamaReply))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &ps); err != nil {
		return fmt.Errorf("the list of loaded models is not JSON: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range ps.Models {
		mb := int(m.SizeVRAM / (1 << 20))
		if m.Size > m.SizeVRAM {
			mb = int(m.Size / (1 << 20))
		}
		if name := withTag(m.Name); m.Name != "" && mb > s.measured[name] {
			s.measured[name] = mb
		}
	}
	return nil
}

// Refresh reads the server's list of models. A failed read keeps the
// table it had.
func (s *ModelSizes) Refresh(ctx context.Context) error {
	target, err := ollamaURL(s.endpoint, "/api/tags")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := ollamaClient.Do(req)
	if err != nil {
		return fmt.Errorf("the model server did not list its models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the model server answered %d to the list of models", resp.StatusCode)
	}
	var list struct {
		Models []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"models"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOllamaReply))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("the list of models is not JSON: %w", err)
	}
	next := make(map[string]int, len(list.Models))
	for _, m := range list.Models {
		next[withTag(m.Name)] = int(m.Size / (1 << 20) * runnerRoomNum / runnerRoomDen)
	}
	s.mu.Lock()
	s.mb = next
	s.mu.Unlock()
	return nil
}

// Run keeps the table fresh until ctx ends. Until the first good read
// every claim is for the whole card, which is safe and only slower.
func (s *ModelSizes) Run(ctx context.Context, log func(string)) {
	go func() {
		for {
			read, cancel := context.WithTimeout(ctx, observeTimeout)
			s.Observe(read)
			cancel()
			select {
			case <-ctx.Done():
				return
			case <-time.After(observeEvery):
			}
		}
	}()
	for {
		read, cancel := context.WithTimeout(ctx, sizesTimeout)
		err := s.Refresh(read)
		cancel()
		wait := sizesEvery
		if err != nil {
			wait = sizesRetryEvery
			log("allotment door: " + err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
