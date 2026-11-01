package callimprove

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/embed/lexical"
)

// Entry-point lookup index for CPU-ARC parameterized scripts (ADR-0036 2(a)).
//
// Each script carries a LookupKey computed over the masked template text
// of the group (never raw user text). The default embedder uses
// internal/embed/lexical (zero-model BLAKE2b signed feature hashing),
// producing a compact sparse unit vector containing zero prompt words.
// Any external /v1/embeddings endpoint or potion embedder can also plug
// in through the provider-agnostic Embedder interface.

// DefaultLookupThreshold is the default cosine similarity threshold for
// matching an incoming call against a parameterized script's lookup key.
const DefaultLookupThreshold = 0.70

// Embedder turns text into a unit-normalized embedding vector.
type Embedder interface {
	Identity() string
	Encode(ctx context.Context, text string) ([]float64, error)
}

// LexicalEmbedder wraps internal/embed/lexical (zero-model, zero-network).
type LexicalEmbedder struct{}

func (LexicalEmbedder) Identity() string { return lexical.Identity }

func (LexicalEmbedder) Encode(_ context.Context, text string) ([]float64, error) {
	return lexical.Encode(text), nil
}

// HTTPEmbedder calls any OpenAI-compatible /v1/embeddings endpoint.
type HTTPEmbedder struct {
	BaseURL string
	Model   string
	APIKey  string
	Client  *http.Client
}

func (h *HTTPEmbedder) Identity() string { return "http-embed:" + h.Model }

func (h *HTTPEmbedder) Encode(ctx context.Context, text string) ([]float64, error) {
	cl := h.Client
	if cl == nil {
		cl = &http.Client{Timeout: 15 * time.Second}
	}
	u := strings.TrimRight(h.BaseURL, "/")
	if !strings.HasSuffix(u, "/embeddings") {
		if !strings.HasSuffix(u, "/v1") {
			u += "/v1"
		}
		u += "/embeddings"
	}
	reqBody, _ := json.Marshal(map[string]any{"model": h.Model, "input": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+h.APIKey)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("embeddings endpoint returned HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Data) == 0 || len(parsed.Data[0].Embedding) == 0 {
		return nil, fmt.Errorf("embeddings endpoint returned no vector")
	}
	return normalizeVec(parsed.Data[0].Embedding), nil
}

// SparseWeight is one non-zero entry of a sparse unit vector.
type SparseWeight struct {
	Index int     `json:"i"`
	Value float64 `json:"v"`
}

// LookupKey is the irreversible embedding key stored in a proposal and
// rule. Because it stores only hashed sparse weights, it holds no prompt
// or answer text.
type LookupKey struct {
	Identity  string         `json:"identity"`
	Dim       int            `json:"dim"`
	Threshold float64        `json:"threshold"`
	Vector    []SparseWeight `json:"vector"`
}

// BuildLookupKey builds a LookupKey for a request body's masked template
// text using emb (defaults to LexicalEmbedder when nil).
func BuildLookupKey(ctx context.Context, body []byte, emb Embedder, threshold float64) (LookupKey, error) {
	if emb == nil {
		emb = LexicalEmbedder{}
	}
	if threshold <= 0 {
		threshold = DefaultLookupThreshold
	}
	text := allotment.TemplateText(body)
	vec, err := emb.Encode(ctx, text)
	if err != nil {
		return LookupKey{}, err
	}
	vec = normalizeVec(vec)
	var sparse []SparseWeight
	for i, v := range vec {
		if math.Abs(v) > 1e-9 {
			sparse = append(sparse, SparseWeight{Index: i, Value: math.Round(v*1e6) / 1e6})
		}
	}
	return LookupKey{
		Identity:  emb.Identity(),
		Dim:       len(vec),
		Threshold: threshold,
		Vector:    sparse,
	}, nil
}

// Score computes the cosine similarity between k and a request body's
// masked template text.
func (k LookupKey) Score(ctx context.Context, body []byte, emb Embedder) (float64, error) {
	if len(k.Vector) == 0 {
		return 1.0, nil
	}
	if emb == nil {
		emb = LexicalEmbedder{}
	}
	vec, err := emb.Encode(ctx, allotment.TemplateText(body))
	if err != nil {
		return 0, err
	}
	return cosineSparseDense(k.Vector, normalizeVec(vec)), nil
}

// Matches reports whether body's masked template similarity meets or
// exceeds k.Threshold.
func (k LookupKey) Matches(ctx context.Context, body []byte, emb Embedder) (bool, float64, error) {
	score, err := k.Score(ctx, body, emb)
	if err != nil {
		return false, 0, err
	}
	thr := k.Threshold
	if thr <= 0 {
		thr = DefaultLookupThreshold
	}
	return score >= thr, score, nil
}

func normalizeVec(v []float64) []float64 {
	var ss float64
	for _, x := range v {
		ss += x * x
	}
	n := math.Sqrt(ss)
	if n < 1e-12 {
		return v
	}
	out := make([]float64, len(v))
	for i, x := range v {
		out[i] = x / n
	}
	return out
}

func cosineSparseDense(sparse []SparseWeight, dense []float64) float64 {
	var dot, snorm float64
	for _, e := range sparse {
		snorm += e.Value * e.Value
		if e.Index >= 0 && e.Index < len(dense) {
			dot += e.Value * dense[e.Index]
		}
	}
	if snorm < 1e-12 {
		return 0
	}
	return dot / math.Sqrt(snorm)
}

// IndexEntry is one cached script registered in a ScriptIndex.
type IndexEntry struct {
	Group string
	Key   LookupKey
}

// ScriptIndex searches cached scripts by embedding similarity and returns
// the highest-scoring entry above its threshold.
type ScriptIndex struct {
	Entries  []IndexEntry
	Embedder Embedder
}

// Match returns the best-matching entry above its threshold, if any.
func (idx *ScriptIndex) Match(ctx context.Context, body []byte) (IndexEntry, float64, bool, error) {
	if idx == nil || len(idx.Entries) == 0 {
		return IndexEntry{}, 0, false, nil
	}
	type scored struct {
		entry IndexEntry
		score float64
	}
	var hits []scored
	for _, e := range idx.Entries {
		ok, s, err := e.Key.Matches(ctx, body, idx.Embedder)
		if err != nil {
			return IndexEntry{}, 0, false, err
		}
		if ok {
			hits = append(hits, scored{entry: e, score: s})
		}
	}
	if len(hits) == 0 {
		return IndexEntry{}, 0, false, nil
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].entry.Group < hits[j].entry.Group
	})
	return hits[0].entry, hits[0].score, true, nil
}
