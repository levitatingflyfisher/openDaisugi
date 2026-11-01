// Package config reads and writes the one coppice config file. The file
// names the harness Enter opens and the command each harness runs. It is
// TOML, so a person can edit it by hand. The package imports nothing from
// the rest of coppice, so every other package can read it.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Harness is one [harness.<name>] table: the command to run, its fixed
// arguments, how coppice learns its state, and how a pty pane of this
// harness resumes.
type Harness struct {
	Command string   `toml:"command"`
	Args    []string `toml:"args"`
	State   string   `toml:"state"`
	// ResumeArgs is appended after Args when pane.resume rebuilds a pty
	// pane's command line: command, then Args, then ResumeArgs. "{session}"
	// in any entry is replaced with the ended record's harness session id.
	// A pty pane resumes only when this is set and the record has a session
	// id; otherwise pane.resume starts it fresh. Example:
	// resume_args = ["--resume", "{session}"].
	ResumeArgs []string `toml:"resume_args"`
}

// Config is the whole file.
type Config struct {
	Default string             `toml:"default"`
	Harness map[string]Harness `toml:"harness"`
	// Plugins lists the plugin ids that run. A file with no plugins key
	// runs DefaultPlugins. plugins = [] runs none. It is a pointer so the
	// two stay apart through a Load and a Save.
	Plugins *[]string `toml:"plugins,omitempty"`
	Keys    Keys      `toml:"keys,omitempty"`
	// Plugin holds the operator's settings for each plugin, one
	// [plugin.<id>] table each. They lie over the manifest's config.
	Plugin map[string]map[string]any `toml:"plugin,omitempty"`
	// Projects is the operator's own list of pinned working directories,
	// each an absolute path. `coppice project add` and `project rm` are
	// what edit it. project.list shows these first, then the directories
	// panes have most recently started in.
	Projects []string `toml:"projects,omitempty"`
	// Router is the base URL of the daisugi token-saving router. The
	// floor compares a pane's ANTHROPIC_BASE_URL and OPENAI_BASE_URL with
	// it, and checks that it answers. With no router key the floor uses
	// DefaultRouter. router = "" says there is no router, and the floor
	// then shows no route at all. It is a pointer so the two stay apart.
	Router *string `toml:"router,omitempty"`
	// LayoutSaveSettle is how long the server waits after the last layout
	// change before it writes layout.json, as a duration such as "3s". A
	// burst of changes gives one write. "0s" writes at once. With no key
	// the wait is DefaultLayoutSaveSettle.
	LayoutSaveSettle *string `toml:"layout_save_settle,omitempty"`
	// BrokenKeep is how many "<name>.broken-<time>" copies of one name stay
	// after new state moves aside. 0 keeps all. With no key it is
	// DefaultBrokenKeep.
	BrokenKeep *int `toml:"broken_keep,omitempty"`
	// Fence says whether a harness starts under `daisugi fence`: "auto"
	// (the default, also when unset: ADR-0028) while the warden is on and
	// the kernel can fence, "on" always, "off" never. A pane can make it
	// stricter; only the operator turns one pane's fence off.
	Fence *string `toml:"fence,omitempty"`
	// Sandbox says whether a fenced pane also runs in a bubblewrap
	// sandbox (`daisugi fence --sandbox`): "auto" (the default) when a
	// probe at server start says one can start, "on" always (a pane that
	// cannot have one does not start), "off" never. The steward session is
	// never sandboxed.
	Sandbox *string `toml:"sandbox,omitempty"`
	// Voice is the [voice] table. See Voice.
	Voice Voice `toml:"voice,omitempty"`
	// Steward is the [steward] table. See Steward.
	Steward Steward `toml:"steward,omitempty"`
	// Memory is the [memory] table. See Memory.
	Memory Memory `toml:"memory,omitempty"`
	// Recover is the [recover] table. See Recover.
	Recover Recover `toml:"recover,omitempty"`
	// Floor is the [floor] table. See Floor.
	Floor Floor `toml:"floor,omitempty"`
	// ContextCeiling caps one pane's single-turn context window in tokens.
	// Unset defaults to DefaultContextCeiling (150,000); 0 disables the check.
	ContextCeiling *int `toml:"context_ceiling,omitempty"`
}

// DefaultRouter is where `daisugi router serve` listens when started with no
// --host or --port, and the base URL `daisugi install --router` points
// a harness at.
const DefaultRouter = "http://127.0.0.1:8787"

// RouterURL is the router base URL the floor compares with: the router
// key when the file has one, else DefaultRouter. It is empty when the
// file says router = "".
func (c Config) RouterURL() string {
	if c.Router == nil {
		return DefaultRouter
	}
	return *c.Router
}

// DefaultLayoutSaveSettle is the wait after the last layout change.
const DefaultLayoutSaveSettle = 3 * time.Second

// DefaultBrokenKeep is how many broken copies of one name stay.
const DefaultBrokenKeep = 5

// DefaultContextCeiling is the default single-turn context window ceiling
// in tokens across coppice panes and workers.
const DefaultContextCeiling = 150_000

// ContextCeilingN returns the configured context ceiling: DefaultContextCeiling
// when unset, 0 when explicitly disabled, or the positive configured value.
func (c Config) ContextCeilingN() int {
	if c.ContextCeiling == nil {
		return DefaultContextCeiling
	}
	if *c.ContextCeiling <= 0 {
		return 0
	}
	return *c.ContextCeiling
}

// CheckContextCeiling rejects a negative context_ceiling in coppice.toml.
func (c Config) CheckContextCeiling() error {
	if c.ContextCeiling != nil && *c.ContextCeiling < 0 {
		return fmt.Errorf("context_ceiling must be 0 (off) or positive, not %d.", *c.ContextCeiling)
	}
	return nil
}

// LayoutSettle is the layout save wait: layout_save_settle when it parses
// as a duration, else DefaultLayoutSaveSettle. A negative value is zero.
func (c Config) LayoutSettle() time.Duration {
	if c.LayoutSaveSettle == nil {
		return DefaultLayoutSaveSettle
	}
	d, err := time.ParseDuration(*c.LayoutSaveSettle)
	if err != nil {
		return DefaultLayoutSaveSettle
	}
	return max(d, 0)
}

// FenceMode is the fence setting: "auto", "on" or "off". An unset value
// is "auto": agent work runs under the fence while the warden is on, and a
// plain shell pane stays bare (ADR-0028). Load refuses an unknown one.
func (c Config) FenceMode() string {
	if c.Fence != nil {
		switch *c.Fence {
		case "on", "off", "auto":
			return *c.Fence
		}
	}
	return "auto"
}

// SandboxMode is the sandbox setting: "auto", "on" or "off"; unset is
// "auto". Load refuses an unknown one.
func (c Config) SandboxMode() string {
	if c.Sandbox != nil {
		switch *c.Sandbox {
		case "on", "off", "auto":
			return *c.Sandbox
		}
	}
	return "auto"
}

// CheckSandbox is a config error for a sandbox value that is not on, off
// or auto: a typo never reads as a sandbox that is off.
func (c Config) CheckSandbox() error {
	if c.Sandbox == nil {
		return nil
	}
	switch *c.Sandbox {
	case "on", "off", "auto":
		return nil
	}
	return fmt.Errorf(`sandbox must be "on", "off" or "auto", not %q.`, *c.Sandbox)
}

// BrokenKeepN is the broken copies to keep: broken_keep, else
// DefaultBrokenKeep. 0 keeps all.
func (c Config) BrokenKeepN() int {
	if c.BrokenKeep == nil || *c.BrokenKeep < 0 {
		return DefaultBrokenKeep
	}
	return *c.BrokenKeep
}

// DefaultPlugins is the plugin list for a file with no plugins key: every
// shipped view, and notify-ntfy, which does nothing until its table names
// a topic. The other policies ship off, since each one acts on panes, and
// an operator turns one on by listing it.
func DefaultPlugins() []string {
	return []string{"tree", "cards", "minimap", "kanban", "colony", "shift-log", "herdr-grid", "inbox", "status", "pando", "notify-ntfy"}
}

// EnabledPlugins is the plugin ids that run: the plugins list when the
// file has one, else DefaultPlugins.
func (c Config) EnabledPlugins() []string {
	if c.Plugins == nil {
		return DefaultPlugins()
	}
	return append([]string{}, *c.Plugins...)
}

// header is the first line of every file Save writes.
const header = "# coppice config. Edit it and save. The next pane reads it.\n"

// Path is $XDG_CONFIG_HOME/coppice/coppice.toml, or
// ~/.config/coppice/coppice.toml when XDG_CONFIG_HOME is empty.
func Path() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "coppice", "coppice.toml")
}

// Load reads the file at Path. ok is false and err is nil when the file
// does not exist. A file that does not parse is an error with ok false.
func Load() (Config, bool, error) {
	var c Config
	b, err := os.ReadFile(Path())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, false, nil
		}
		return Config{}, false, err
	}
	if err := staleNames(string(b)); err != nil {
		return Config{}, false, err
	}
	// The fence key is checked on the text first, so a bare word or a
	// boolean gives the fence error, not a parse error (FN-R-37).
	raw, hasFence := fenceRaw(string(b))
	if hasFence && !fenceStringOK(raw) {
		return Config{}, false, fenceError{raw: raw}
	}
	if err := toml.Unmarshal(b, &c); err != nil {
		if hasFence {
			return Config{}, false, fenceError{parse: firstLine(err.Error())}
		}
		return Config{}, false, err
	}
	if err := c.CheckFence(); err != nil {
		return Config{}, false, err
	}
	if err := c.CheckSandbox(); err != nil {
		return Config{}, false, err
	}
	if err := c.CheckMemory(); err != nil {
		return Config{}, false, err
	}
	if err := c.CheckRecover(); err != nil {
		return Config{}, false, err
	}
	if err := c.CheckSteward(); err != nil {
		return Config{}, false, err
	}
	if err := c.CheckContextCeiling(); err != nil {
		return Config{}, false, err
	}
	c.fallBackFromChat()
	return c, true, nil
}

// gatewayLine is a top-level key from before the rename; foremanTable is
// the table header from before it. The loader does not accept either: a
// key it does not know would be dropped, and the floor would run with a
// router or a steward the owner did not choose. The owner edits the file
// once.
var (
	gatewayLine  = regexp.MustCompile(`^[ \t]*gateway[ \t]*=`)          // names-ok: the old key
	foremanTable = regexp.MustCompile(`^[ \t]*\[[ \t]*foreman[ \t]*\]`) // names-ok: the old table
)

// staleNames names the first key or table that the rename moved.
func staleNames(text string) error {
	top := true
	for _, ln := range strings.Split(text, "\n") {
		ln = strings.TrimSuffix(ln, "\r")
		if foremanTable.MatchString(ln) {
			return errors.New("coppice.toml: [foreman] is now [steward]") // names-ok: the old table
		}
		if t := strings.TrimSpace(ln); strings.HasPrefix(t, "[") {
			top = false
		}
		if top && gatewayLine.MatchString(ln) {
			return errors.New("coppice.toml: gateway is now router") // names-ok: the old key
		}
	}
	return nil
}

// fenceLine is a top-level `fence = ...` line.
var fenceLine = regexp.MustCompile(`^[ \t]*fence[ \t]*=[ \t]*(.*)$`)

// fenceRaw is the raw text of the top-level fence value (before the first
// table header), with a trailing comment cut, and whether there is one.
func fenceRaw(text string) (string, bool) {
	for _, ln := range strings.Split(text, "\n") {
		ln = strings.TrimSuffix(ln, "\r")
		if t := strings.TrimSpace(ln); strings.HasPrefix(t, "[") {
			return "", false
		}
		m := fenceLine.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		v := strings.TrimSpace(m[1])
		if v != "" && (v[0] == '"' || v[0] == '\'') {
			if i := strings.IndexByte(v[1:], v[0]); i >= 0 {
				return v[:i+2], true
			}
			return v, true
		}
		if i := strings.IndexByte(v, '#'); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		return v, true
	}
	return "", false
}

// fenceStringOK says whether raw is the TOML string "on", "off" or "auto".
func fenceStringOK(raw string) bool {
	switch raw {
	case `"on"`, `"off"`, `"auto"`, `'on'`, `'off'`, `'auto'`:
		return true
	}
	return false
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// ErrBadFence is the error of a fence value coppice does not know.
var ErrBadFence = errors.New("bad fence value")

// fenceError is a fence value coppice does not know (raw, its TOML text)
// or a file that does not parse while it sets fence (parse, the first line
// of the parse error). Both are one line.
type fenceError struct{ raw, parse string }

func (e fenceError) Error() string {
	if e.parse != "" {
		return "the file does not parse, and it sets fence, so no server starts: " + e.parse
	}
	return fmt.Sprintf(`fence must be "on", "off" or "auto", not %s.`, firstLine(e.raw))
}

func (e fenceError) Is(target error) bool { return target == ErrBadFence }

// CheckFence is a config error for a fence value that is not on, off or
// auto: a typo never reads as a fence that is off (FN-R-33).
func (c Config) CheckFence() error {
	if c.Fence == nil {
		return nil
	}
	switch *c.Fence {
	case "on", "off", "auto":
		return nil
	}
	return fenceError{raw: fmt.Sprintf("%q", *c.Fence)}
}

// Save writes c to Path. The directory is 0700 and the file 0600. It
// writes a temp file in the same directory and renames it into place, so
// a reader never sees a half-written file.
func Save(c Config) error {
	path := Path()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var body bytes.Buffer
	body.WriteString(header)
	if err := toml.NewEncoder(&body).Encode(c); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "coppice.toml.*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := tmp.Write(body.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
