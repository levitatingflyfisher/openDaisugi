package config

import (
	"daisugi-verify/pando"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Steward is the [steward] table. It sets how the floor's steward runs.
//
// The steward is a harness pane in its own directory. mode = "pane" says
// so and is the default; it is the only mode. Chat mode was cut,
// and a file that still asks for it does not load. The keys
// that only chat mode read (compactor_profile, compactor_model,
// turn_profile, turn_profiles, turn_model) are no longer read; a file that
// has them still loads.
type Steward struct {
	// Mode is "pane" or empty, which is pane.
	Mode string `toml:"mode,omitempty"`
	// Store names the Pando R2 store the branches of long-running agents
	// live in: <data home>/pando/<store>. work is the default; home is the
	// other named store. all is refused: no command reads two stores.
	Store string `toml:"store,omitempty"`
	// Dir is the steward's working dir. Empty means the default
	// ($XDG_STATE_HOME/coppice-steward). It must be an absolute path, or
	// start with ~/, and sit outside the coppice config, state and data
	// dirs, which the fence treats as secrets.
	Dir string `toml:"dir,omitempty"`
	// TrustedRoots are dirs whose projects get the default permission
	// (clients/go/envdefault) the first time the steward spawns into them,
	// with no card. Empty means DefaultTrustedRoots. The pinned projects
	// count as trusted roots too. Each must be an absolute path or start
	// with ~/, and may not be / or the home dir itself.
	TrustedRoots []string `toml:"trusted_roots,omitempty"`
	// WorkerMaxRunS caps the whole run of a worker the steward spawns, in
	// seconds (tree run --max-run-s). Zero means DefaultWorkerMaxRunS. A
	// lead has no cap: long work is a lead. A pointer, since the TOML
	// encoder counts an int field as set and would write an empty table.
	WorkerMaxRunS *int `toml:"worker_max_run_s,omitempty"`
	// Harness names the harness table for the floor's steward when
	// floor.steward does not pass one. Empty falls back to top-level
	// default, then the first configured harness in [harness.*].
	Harness string `toml:"harness,omitempty"`
	// LeadHarness names the harness table for long-running leads spawned by
	// the steward when spawn does not pass harness. Empty falls back to
	// [steward] harness, then top-level default, then the first configured
	// harness in [harness.*].
	LeadHarness string `toml:"lead_harness,omitempty"`
}

// preferredHarnesses is the deterministic fallback order when a config defines
// [harness.*] tables with commands but neither default nor [steward] harness.
var preferredHarnesses = []string{"sprig", "claude", "codex", "opencode", "gemini", "hermes", "pi"}

// FirstConfiguredHarness returns the first harness in c.Harness with a
// non-empty command, preferring preferredHarnesses in order and then any
// remaining configured harness names sorted alphabetically. It never returns
// agy, under any name: agy is switched off wherever nobody named it for the
// job (pando.AgyHeld). An explicit setting may still name it.
func (c Config) FirstConfiguredHarness() (string, bool) {
	for _, name := range preferredHarnesses {
		if h, ok := c.Harness[name]; ok && h.Command != "" && !isAgy(name, h) {
			return name, true
		}
	}
	var rest []string
	for name, h := range c.Harness {
		if h.Command != "" && !isAgy(name, h) {
			rest = append(rest, name)
		}
	}
	if len(rest) == 0 {
		return "", false
	}
	sort.Strings(rest)
	return rest[0], true
}

// isAgy says whether a harness table is agy, by its name or its command.
func isAgy(name string, h Harness) bool {
	return name == "agy" || filepath.Base(strings.TrimSpace(h.Command)) == "agy"
}

// StewardHarness resolves the harness for the floor's steward: explicit
// override, else [steward] harness, else top-level default, else the first
// configured harness in [harness.*].
func (c Config) StewardHarness(override string) (string, bool) {
	if h := strings.TrimSpace(override); h != "" {
		return h, true
	}
	if h := strings.TrimSpace(c.Steward.Harness); h != "" {
		return h, true
	}
	if h := strings.TrimSpace(c.Default); h != "" {
		return h, true
	}
	return c.FirstConfiguredHarness()
}

// LeadHarness resolves the harness for a long-running lead: explicit override,
// else [steward] lead_harness, else [steward] harness, else top-level default,
// else the first configured harness in [harness.*].
func (c Config) LeadHarness(override string) (string, bool) {
	if h := strings.TrimSpace(override); h != "" {
		return h, true
	}
	if h := strings.TrimSpace(c.Steward.LeadHarness); h != "" {
		return h, true
	}
	return c.StewardHarness("")
}

// DefaultWorkerMaxRunS is [steward] worker_max_run_s when the file sets none.
const DefaultWorkerMaxRunS = 1800

// WorkerMaxRunSOrDefault is [steward] worker_max_run_s, or its default.
func (c Config) WorkerMaxRunSOrDefault() int {
	if c.Steward.WorkerMaxRunS != nil && *c.Steward.WorkerMaxRunS > 0 {
		return *c.Steward.WorkerMaxRunS
	}
	return DefaultWorkerMaxRunS
}

// DefaultTrustedRoots is [steward] trusted_roots when the file sets none.
var DefaultTrustedRoots = []string{"~/code"}

// TrustedRoots are the dirs whose projects the steward grants the default
// permission without a card: [steward] trusted_roots (or
// DefaultTrustedRoots) with ~ expanded, then the pinned projects. A value
// that is not allowed is an error that names the key and the file.
func (c Config) TrustedRoots() ([]string, error) {
	home, herr := os.UserHomeDir()
	want := c.Steward.TrustedRoots
	if len(want) == 0 {
		want = DefaultTrustedRoots
	}
	var out []string
	for _, r := range want {
		d := r
		if d == "~" || strings.HasPrefix(d, "~/") {
			if herr != nil {
				return nil, fmt.Errorf("[steward] trusted_roots holds %q in %s, and the home dir is unknown: %w", r, Path(), herr)
			}
			d = filepath.Join(home, d[1:])
		}
		if !filepath.IsAbs(d) {
			return nil, fmt.Errorf("[steward] trusted_roots holds %q in %s. Use an absolute path, or one that starts with ~/", r, Path())
		}
		d = filepath.Clean(d)
		if d == "/" || (herr == nil && d == filepath.Clean(home)) {
			return nil, fmt.Errorf("[steward] trusted_roots holds %q in %s. A trusted root may not be / or the home dir: name the dir your projects sit in", r, Path())
		}
		out = append(out, d)
	}
	for _, p := range c.Projects {
		if filepath.IsAbs(p) {
			out = append(out, filepath.Clean(p))
		}
	}
	return out, nil
}

// StewardPane is the steward's one mode.
const StewardPane = "pane"

// StewardSettings is the [steward] table with its defaults filled in.
type StewardSettings struct {
	// Store is the Pando R2 store name; work when the file names none.
	Store string
	// Dir is the steward's working dir, ~ expanded; empty means the default.
	Dir string
	// Harness is [steward] harness when set; empty means top-level default.
	Harness string
	// LeadHarness is [steward] lead_harness when set; empty means [steward]
	// harness, then top-level default.
	LeadHarness string
}

// StewardSettings reads the [steward] table. A value that is not allowed is
// an error that names the key and the file.
func (c Config) StewardSettings() (StewardSettings, error) {
	f := c.Steward
	if err := c.CheckSteward(); err != nil {
		return StewardSettings{}, err
	}
	s := StewardSettings{Store: pando.DefaultStore}
	if f.Dir != "" {
		d := f.Dir
		if d == "~" || strings.HasPrefix(d, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return StewardSettings{}, fmt.Errorf("[steward] dir is %q in %s, and the home dir is unknown: %w", f.Dir, Path(), err)
			}
			d = filepath.Join(home, d[1:])
		}
		if !filepath.IsAbs(d) {
			return StewardSettings{}, fmt.Errorf("[steward] dir is %q in %s. Use an absolute path, or one that starts with ~/", f.Dir, Path())
		}
		s.Dir = filepath.Clean(d)
	}
	if f.Store != "" {
		if _, err := pando.StoreDir("", f.Store); err != nil {
			return StewardSettings{}, fmt.Errorf("[steward] store is %q in %s: %w", f.Store, Path(), err)
		}
		s.Store = f.Store
	}
	s.Harness = strings.TrimSpace(f.Harness)
	s.LeadHarness = strings.TrimSpace(f.LeadHarness)
	return s, nil
}

// Warnings is where the loader says what it changed on its own. Tests
// swap it.
var Warnings io.Writer = os.Stderr

var chatWarned sync.Once

// CheckSteward refuses a [steward] mode it does not know. Chat mode was
// cut, and an install must never stop the floor (the steward's
// ruling): a file that still says mode = "chat" runs the pane steward,
// and the loader says so once (fallBackFromChat).
func (c Config) CheckSteward() error {
	switch c.Steward.Mode {
	case "", StewardPane, "chat":
		return nil
	}
	return fmt.Errorf("[steward] mode is %q in %s. Use \"pane\"", c.Steward.Mode, Path())
}

// fallBackFromChat turns an old chat line into pane mode, with one warning
// for the life of the process.
func (c *Config) fallBackFromChat() {
	if c.Steward.Mode != "chat" {
		return
	}
	c.Steward.Mode = StewardPane
	chatWarned.Do(func() {
		fmt.Fprintf(Warnings, "coppice: [steward] mode is \"chat\" in %s: the steward's chat mode was removed; running mode = \"pane\". Change the line to mode = \"pane\" to quiet this.\n", Path())
	})
}
