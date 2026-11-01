package sprig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// ErrPrefixCacheDrift is returned when StrictPrefixAssert is enabled on a
// model backend and the canonical SHA-256 hash of the static request prefix
// (model + system prompt + tool schemas) changes mid-session.
var ErrPrefixCacheDrift = errors.New("sprig: static prompt prefix drifted across turns")

// PrefixCacheTelemetry tracks deterministic KV prefix-cache stability across
// turns of a session.
type PrefixCacheTelemetry struct {
	Turns             uint64
	PrefixCacheHits   uint64
	PrefixCacheDrifts uint64
	BaselineHash      [32]byte
	LastHash          [32]byte
}

// BaselineHex returns the lowercase hex SHA-256 of the turn-1 prefix, or "" if
// no turn has been observed yet.
func (t PrefixCacheTelemetry) BaselineHex() string {
	if t.Turns == 0 {
		return ""
	}
	return hex.EncodeToString(t.BaselineHash[:])
}

// LastHex returns the lowercase hex SHA-256 of the most recent turn prefix, or
// "" if no turn has been observed yet.
func (t PrefixCacheTelemetry) LastHex() string {
	if t.Turns == 0 {
		return ""
	}
	return hex.EncodeToString(t.LastHash[:])
}

type canonicalPrefix struct {
	Model  string `json:"model"`
	System any    `json:"system"`
	Tools  any    `json:"tools,omitempty"`
}

// ComputePrefixHash computes a canonical, map-order-independent SHA-256 digest
// over the static prefix of a model request (wire model name, system prompt or
// system blocks, and tool definitions). Go's encoding/json sorts all map keys
// lexicographically, so identical schemas always produce identical hashes.
func ComputePrefixHash(model string, system any, tools any) [32]byte {
	b, _ := json.Marshal(canonicalPrefix{
		Model:  model,
		System: system,
		Tools:  tools,
	})
	return sha256.Sum256(b)
}

type prefixGuard struct {
	mu   sync.Mutex
	stat PrefixCacheTelemetry
}

func (g *prefixGuard) observe(hash [32]byte, strict bool, onDrift func(turn uint64, baseline, current string)) error {
	g.mu.Lock()
	g.stat.Turns++
	turn := g.stat.Turns
	g.stat.LastHash = hash
	if turn == 1 {
		g.stat.BaselineHash = hash
		g.mu.Unlock()
		return nil
	}
	if hash == g.stat.BaselineHash {
		g.stat.PrefixCacheHits++
		g.mu.Unlock()
		return nil
	}
	g.stat.PrefixCacheDrifts++
	baseHex := hex.EncodeToString(g.stat.BaselineHash[:])
	curHex := hex.EncodeToString(hash[:])
	g.mu.Unlock()

	if onDrift != nil {
		onDrift(turn, baseHex, curHex)
	}
	if strict {
		return fmt.Errorf("%w on turn %d (baseline=%s current=%s)", ErrPrefixCacheDrift, turn, baseHex[:12], curHex[:12])
	}
	return nil
}

func (g *prefixGuard) snapshot() PrefixCacheTelemetry {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stat
}
