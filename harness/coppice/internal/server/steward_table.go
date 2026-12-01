package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"daisugi-verify/pando"
	"github.com/opendaisugi/coppice/internal/config"
	"github.com/opendaisugi/coppice/internal/steward"
)

// StewardConfig is the [steward] table as the server uses it. The steward
// is a harness pane; chat mode was cut.
type StewardConfig struct {
	// LogDir, when set, is the steward's log dir: its worker table, its
	// work dir and its tool socket. Empty means the rule the coppice
	// steward command reads by: coppice's own data dir, X/steward, unless
	// it is the default one, which uses the data home's steward.
	LogDir string
	// Store names the Pando R2 store the branches of long-running agents
	// live in: <data home>/pando/<store>. Empty means work.
	Store string
	// StoreDir, when set, is the store's dir itself (a test sets it). Else
	// a set LogDir holds the store too; else the store is pando/<Store>
	// under the data home.
	StoreDir string
	// Dir is the steward's working dir from [steward] dir; empty means
	// StewardDir().
	Dir string
	// Harness is [steward] harness when set.
	Harness string
	// LeadHarness is [steward] lead_harness when set.
	LeadHarness string
	// Problem is why the [steward] table did not read, or "". The server
	// says so in a note and runs the steward as a pane.
	Problem string
}

// StewardConfigOf is the server's view of settings read from coppice.toml.
func StewardConfigOf(s config.StewardSettings) StewardConfig {
	return StewardConfig{Store: s.Store, Dir: s.Dir, Harness: s.Harness, LeadHarness: s.LeadHarness}
}

func (f *StewardConfig) fill() {
	if f.Store == "" {
		f.Store = pando.DefaultStore
	}
}

// stewardLogDir is the steward's log dir, by the rule the CLI reader uses.
func (s *Server) stewardLogDir() string {
	if s.cfg.Steward.LogDir != "" {
		return s.cfg.Steward.LogDir
	}
	return steward.LogDir(s.cfg.DataDir)
}

// stewardStoreDir is the dir of the steward's Pando R2 store (ADR-0023),
// where the branches live. The steward's own files (the worker table, the
// queue) stay in stewardLogDir.
func (s *Server) stewardStoreDir() string {
	if d := s.cfg.Steward.StoreDir; d != "" {
		return d
	}
	if s.cfg.Steward.LogDir != "" {
		return s.cfg.Steward.LogDir
	}
	d, err := pando.StoreDir(steward.StoreRoot(s.cfg.DataDir), s.cfg.Steward.Store)
	if err != nil {
		return filepath.Join(steward.StoreRoot(s.cfg.DataDir), "pando", pando.DefaultStore)
	}
	return d
}

// The binaries the server starts for the steward's workers. The
// environment names them for the tests; a test never lets them fall back
// to the real ones.
func envBin(env, def string) string {
	if b := os.Getenv(env); b != "" {
		return b
	}
	return def
}

// daisugiBin is the daisugi the server runs, by its absolute path
// (daisugiPath). One it cannot trust is a path that does not exist, so a
// command fails rather than runs something else.
func daisugiBin() string {
	p, err := daisugiPath()
	if err != nil {
		return "/nonexistent/daisugi (" + err.Error() + ")"
	}
	return p
}

// stewardTable is the pane steward's worker table and work dir. The
// standing socket's spawn, status and reply work on it.
type stewardTable struct {
	dir string
	// report, when set, takes a worker's report in place of the pane
	// steward. A test sets it.
	report func(text string)
}

// bundleEntry is one profile in `daisugi agent-profiles bundle`.
type bundleEntry struct {
	Wire    string  `json:"wire"`
	BaseURL *string `json:"base_url"`
	Model   *string `json:"model"`
	Key     *string `json:"key"`
}

// operatorBundle reads the operator's profile table. The bytes live in this
// call only.
func (s *Server) operatorBundle(ctx context.Context) (map[string]bundleEntry, error) {
	data, err := s.bundleBytes(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	var table map[string]bundleEntry
	if err := json.Unmarshal(data, &table); err != nil {
		return nil, errors.New("daisugi agent-profiles bundle wrote something that is not a profile table")
	}
	return table, nil
}

func firstLine(text string, err error) string {
	// The last line of a process's complaint is the one that names the
	// fault: a traceback, a refusal, a missing login.
	text = strings.TrimSpace(text)
	line := text
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		line = text[i+1:]
	}
	if line == "" && err != nil {
		return err.Error()
	}
	if len(line) > 200 {
		line = line[:200]
	}
	return line
}

// limitedBuffer keeps the first max bytes written to it and drops the rest.
type limitedBuffer struct {
	b   *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		l.b.Write(p[:room])
	}
	return len(p), nil
}

// neutralDir is the neutral dir the server runs a short daisugi command
// in: in the steward's dir, 0700. It keeps its old name, compactor, which
// the Rust twin uses too.
func (s *Server) neutralDir() string { return filepath.Join(s.stewardDir(), "compactor") }

// selfCmd is the command that runs `coppice steward`: self when set, else
// this executable.
func selfCmd(self []string) []string {
	if len(self) > 0 {
		return self
	}
	exe, err := os.Executable()
	// A binary that was replaced while the server runs reads as
	// "/path/coppice (deleted)". The path of the new file is the same
	// without that suffix.
	exe = trimDeleted(exe)
	if err != nil || exe == "" {
		exe = "coppice"
	}
	return []string{exe, "steward"}
}

// trimDeleted drops the " (deleted)" that Linux adds to the path of an
// executable that was replaced while it runs.
func trimDeleted(exe string) string { return strings.TrimSuffix(exe, " (deleted)") }

// shellQuote quotes one word for sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// mcpConfigJSON is the --mcp-config of the pane steward: one server, the
// relay to its standing socket.
func mcpConfigJSON(self []string, sock string) string {
	b, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"steward": map[string]any{
		"command": self[0], "args": append(append([]string{}, self[1:]...), "tools", "--sock", sock),
	}}})
	return string(b)
}
