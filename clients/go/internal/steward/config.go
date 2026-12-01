package steward

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"daisugi-verify/internal/supervise"
	"daisugi-verify/pando"
)

// Config is config.json in the state folder (S2).
type Config struct {
	// Harness selects the agent CLI adapter: auto, agy, claude, codex, pi,
	// omp, opencode, sprig, or custom. Empty defaults to auto (or claude when
	// OPENDAISUGI_STEWARD_LEGACY=1).
	Harness string `json:"harness"`
	// HarnessArgv is the direct argv template used when Harness is "custom"
	// (no shell interpretation).
	HarnessArgv []string `json:"harness_argv"`
	// WardenMode selects off, audit, or enforce. Empty defaults to enforce.
	WardenMode  string            `json:"warden_mode"`
	Model       string            `json:"model"`
	MaxTurns    int               `json:"max_turns"`
	TimeoutS    int               `json:"timeout_s"`
	Tools       []string          `json:"tools"`
	Workspace   string            `json:"workspace"`
	Envelope    string            `json:"envelope"`
	Rules       string            `json:"rules"`
	PandoStore  string            `json:"pando_store"`
	PandoBranch string            `json:"pando_branch,omitempty"`
	Coppice     string            `json:"coppice"`
	Panes       map[string]string `json:"panes"`
	RecallK     int               `json:"recall_k"`
	PollS       int               `json:"poll_s"`
	Caps        Caps              `json:"caps"`
	// ViewBytes is the frozen view's budget in the system prompt (S20c).
	ViewBytes int `json:"view_bytes"`
	// Prices are the dollars per million tokens of the cost report (S17b).
	Prices Prices `json:"prices"`
	// MaxEventTokens is the most tokens an event's calls may report
	// before the event is marked over budget and the owner told (S17a).
	MaxEventTokens int `json:"max_event_tokens"`
	// MemoryDir is the folder of memory files note-open reads (S35);
	// empty is none.
	MemoryDir string `json:"memory_dir"`
	// RulesText is the rules file's text, or DefaultRules.
	RulesText string `json:"-"`
	// ModelExplicit reports whether config.json explicitly supplied "model".
	ModelExplicit bool `json:"-"`
}

// EffectiveHarness returns the configured harness name, applying legacy env
// fallback when Harness is omitted.
func (c Config) EffectiveHarness() string {
	if c.Harness != "" {
		return c.Harness
	}
	if os.Getenv("OPENDAISUGI_STEWARD_LEGACY") == "1" {
		return "claude"
	}
	return "auto"
}

// EffectiveWardenMode returns the tri-state warden mode, defaulting to enforce
// when unset so existing configs with an envelope stay fail-closed.
func (c Config) EffectiveWardenMode() supervise.WardenMode {
	if c.WardenMode == "" {
		return supervise.WardenEnforce
	}
	return supervise.WardenMode(c.WardenMode)
}

// DefaultConfig is the config with no file.
func DefaultConfig() Config {
	return Config{Model: "sonnet", MaxTurns: 4, MaxEventTokens: 25000, TimeoutS: 900, Tools: []string{"Bash", "Read", "Glob", "Grep", "Edit", "Write"},
		PandoStore: "work", Coppice: "coppice", Panes: map[string]string{}, RecallK: 8, PollS: 5, Caps: DefaultCaps(),
		ViewBytes: DefaultViewBytes, Prices: DefaultPrices(), RulesText: DefaultRules}
}

// ConfigName is the config file in the state folder.
const ConfigName = "config.json"

var (
	modelPat  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,63}$`)
	storePat  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	branchPat = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	toolSet   = map[string]bool{"Bash": true, "Read": true, "Glob": true, "Grep": true, "Edit": true, "Write": true,
		"MultiEdit": true, "WebFetch": true, "WebSearch": true}
)

// ValidPandoBranch reports whether name is a valid Pando branch label:
// lowercase letters, digits, dot, underscore or dash, 1 to 64 bytes, starting
// with a letter or digit, with no "/" and no "..".
func ValidPandoBranch(name string) bool {
	if !branchPat.MatchString(name) || strings.Contains(name, "..") || strings.Contains(name, "/") {
		return false
	}
	_, err := pando.ParseBranch(name)
	return err == nil
}

// LoadConfig reads config.json in stateDir; a missing file is the
// defaults. An unknown key, a bad value or a rules file over its cap is
// refused (S2, L7).
func LoadConfig(stateDir string) (Config, error) {
	c := DefaultConfig()
	raw, err := os.ReadFile(filepath.Join(stateDir, ConfigName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return c, fmt.Errorf("%s: %w", ConfigName, err)
		}
		var keys map[string]json.RawMessage
		if json.Unmarshal(raw, &keys) == nil {
			_, c.ModelExplicit = keys["model"]
		}
	}
	bad := func(format string, a ...any) (Config, error) {
		return c, fmt.Errorf("%s: "+format, append([]any{ConfigName}, a...)...)
	}
	if c.Harness != "" && !supervise.ValidHarnessName(c.Harness) {
		return bad("harness %q is not a supported harness", c.Harness)
	}
	if c.Harness == "custom" {
		if err := supervise.ValidateCustomArgv(c.HarnessArgv); err != nil {
			return bad("%v", err)
		}
	} else if len(c.HarnessArgv) > 0 {
		return bad("harness_argv is only used when harness is \"custom\"")
	}
	if c.WardenMode != "" {
		if _, err := supervise.ParseWardenMode(c.WardenMode); err != nil {
			return bad("%v", err)
		}
	}
	// Do not pass Claude's default "sonnet" alias to non-Claude harnesses
	// unless the operator explicitly configured "model".
	if !c.ModelExplicit && c.Harness != "" && c.Harness != "claude" && c.Harness != "auto" && c.Harness != "sprig" {
		c.Model = ""
	}
	if c.Model != "" {
		if !modelPat.MatchString(c.Model) {
			return bad("model %q is not a model name", c.Model)
		}
	} else if c.Harness == "claude" {
		return bad("model %q is not a model name", c.Model)
	}
	if c.MaxTurns < 1 || c.MaxTurns > 200 {
		return bad("max_turns is from 1 to 200")
	}
	if c.MaxEventTokens < 1000 || c.MaxEventTokens > 10_000_000 {
		return bad("max_event_tokens is from 1000 to 10000000")
	}
	if c.TimeoutS < 10 || c.TimeoutS > 7200 {
		return bad("timeout_s is from 10 to 7200")
	}
	if len(c.Tools) == 0 {
		return bad("tools names no tool")
	}
	for _, t := range c.Tools {
		if !toolSet[t] {
			return bad("tool %q is not one the call can have", t)
		}
	}
	if !storePat.MatchString(c.PandoStore) {
		return bad("pando_store %q is not a store name", c.PandoStore)
	}
	if c.PandoBranch != "" && !ValidPandoBranch(c.PandoBranch) {
		return bad("pando_branch %q is not a valid branch name", c.PandoBranch)
	}
	for lead, pane := range c.Panes {
		if !ValidName(lead) || pane == "" {
			return bad("panes: %q -> %q is not a lead name and a pane", lead, pane)
		}
	}
	if c.RecallK < 1 || c.RecallK > 64 {
		return bad("recall_k is from 1 to 64")
	}
	if c.PollS < 1 || c.PollS > 3600 {
		return bad("poll_s is from 1 to 3600")
	}
	if err := c.Caps.check(); err != nil {
		return bad("%v", err)
	}
	if c.ViewBytes < MinViewBytes || c.ViewBytes > MaxViewBytes {
		return bad("view_bytes is from %d to %d", MinViewBytes, MaxViewBytes)
	}
	if err := c.Prices.check(); err != nil {
		return bad("prices: %v", err)
	}
	if c.Caps.Frame < 3<<10 {
		return bad("the frame cap is at least %d bytes", 3<<10)
	}
	if c.MemoryDir != "" && !filepath.IsAbs(c.MemoryDir) {
		return bad("memory_dir %q is not an absolute path", c.MemoryDir)
	}
	if c.Rules != "" {
		text, err := os.ReadFile(c.Rules)
		if err != nil {
			return bad("rules: %v", err)
		}
		if len(text) > MaxRules(c.Caps) {
			return bad("the rules file is %d bytes, over its cap of %d; the rules are never cut", len(text), MaxRules(c.Caps))
		}
		c.RulesText = string(text)
	}
	return c, nil
}
