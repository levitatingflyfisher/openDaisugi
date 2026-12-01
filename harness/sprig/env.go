package sprig

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// KeyNames are the environment variables that can hold a provider key.
// No process sprig starts (a bash call, the claude backend, the warden)
// gets them, so a key in the operator's shell never reaches a tool, a
// session file or an answer.
var KeyNames = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY",
	"GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY",
	"SPRIG_API_KEY",
}

var (
	scrubMu    sync.Mutex
	scrubExtra []string
)

// SetScrubEnv adds names (from --scrub-env) to the variables no child
// process gets. Empty names are skipped.
func SetScrubEnv(names []string) {
	scrubMu.Lock()
	defer scrubMu.Unlock()
	scrubExtra = nil
	for _, n := range names {
		if n != "" {
			scrubExtra = append(scrubExtra, n)
		}
	}
}

// AddScrubEnv appends additional variable names (such as env vars referenced
// in MCP HTTP Authorization headers) to the child-process scrub list.
func AddScrubEnv(names []string) {
	scrubMu.Lock()
	defer scrubMu.Unlock()
	for _, n := range names {
		if n != "" {
			scrubExtra = append(scrubExtra, n)
		}
	}
}

// isSecretEnvName matches ambient credential environment variables that must
// never leak into child processes (matching and extending agentprof.IsKeyName).
func isSecretEnvName(name string) bool {
	if name == "OPENCODE_PURE" {
		return true
	}
	for _, suffix := range []string{
		"_API_KEY", "_TOKEN", "_SECRET", "_SECRET_KEY", "_PRIVATE_KEY", "_PASSWORD",
	} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func scrubbed(name string) bool {
	if isSecretEnvName(name) {
		return true
	}
	for _, n := range KeyNames {
		if n == name {
			return true
		}
	}
	scrubMu.Lock()
	defer scrubMu.Unlock()
	for _, n := range scrubExtra {
		if n == name {
			return true
		}
	}
	return false
}

// ChildEnv is the environment of every process sprig starts: its own
// less the key variables and the --scrub-env names, sorted by name. With
// dir set, PWD is that directory, as Go sets it for a command that runs
// there with the parent's environment.
func ChildEnv(dir string) []string {
	seen := map[string]int{}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if scrubbed(name) || (dir != "" && name == "PWD") {
			continue
		}
		if i, ok := seen[name]; ok {
			env[i] = kv // the last one wins, as exec does
			continue
		}
		seen[name] = len(env)
		env = append(env, kv)
	}
	if dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			env = append(env, "PWD="+abs)
		}
	}
	sort.SliceStable(env, func(i, j int) bool {
		a, _, _ := strings.Cut(env[i], "=")
		b, _, _ := strings.Cut(env[j], "=")
		return a < b
	})
	return env
}

// ReadKeyFd reads a key from file descriptor fd to its end, drops one
// trailing newline and closes the descriptor. The error is a line for
// stderr, without the "sprig: " prefix.
func ReadKeyFd(flag string, fd int) (string, error) {
	if fd >= 0 && fd <= 2 {
		return "", fmt.Errorf("%s %d is stdin, stdout or stderr; pass a descriptor of 3 or more", flag, fd)
	}
	f := os.NewFile(uintptr(fd), flag)
	if f == nil {
		return "", fmt.Errorf("%s %d cannot be read", flag, fd)
	}
	b, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return "", fmt.Errorf("%s %d cannot be read", flag, fd)
	}
	key := strings.TrimSuffix(string(b), "\n")
	return key, nil
}

// KeyHasControl reports whether a key holds a control byte (below 0x20,
// or DEL): such a key cannot go in a header, so sprig refuses it at once.
func KeyHasControl(key string) bool {
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] == 0x7f {
			return true
		}
	}
	return false
}

// CloseInheritedFds marks every descriptor above 2 close-on-exec, so no
// process sprig starts inherits one. Go opens its own descriptors that
// way; this covers the ones sprig's parent left open.
func CloseInheritedFds() {
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return
	}
	for _, e := range ents {
		fd, err := strconv.Atoi(e.Name())
		if err != nil || fd <= 2 {
			continue
		}
		syscall.CloseOnExec(fd)
	}
}

// keyForms are the shapes a provider can echo a key in: as it is, with its
// slashes escaped, and JSON-escaped with or without the escaped slashes.
func keyForms(key string) []string {
	js, _ := json.Marshal(key)
	jstr := string(js[1 : len(js)-1])
	forms := []string{key, strings.ReplaceAll(key, "/", `\/`), jstr, strings.ReplaceAll(jstr, "/", `\/`)}
	var out []string
	seen := map[string]bool{}
	for _, f := range forms {
		if f != "" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// Redact replaces the key in text with [key], in the shapes keyForms lists.
// A key split over lines or spaces cannot be cut out of the text, so then
// the whole text becomes [key]. An empty key changes nothing.
func Redact(text, key string) string {
	if key == "" {
		return text
	}
	forms := keyForms(key)
	for _, f := range forms {
		text = strings.ReplaceAll(text, f, "[key]")
	}
	squeezed := strings.Join(strings.Fields(text), "")
	for _, f := range forms {
		if strings.Contains(squeezed, f) {
			return "[key]"
		}
	}
	return text
}

// RedactKeys replaces every non-empty key in text with [key].
func RedactKeys(text string, keys []string) string {
	for _, k := range keys {
		text = Redact(text, k)
	}
	return text
}

// collectRedactKeys returns the held key plus any provider API keys present
// in the environment, so a custom base URL error echoing an env key never leaks.
func collectRedactKeys(held string) []string {
	candidates := []string{
		held,
		os.Getenv("ANTHROPIC_API_KEY"),
		os.Getenv("OPENAI_API_KEY"),
		os.Getenv("GEMINI_API_KEY"),
		os.Getenv("GOOGLE_API_KEY"),
	}
	var out []string
	seen := map[string]bool{}
	for _, k := range candidates {
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// redactingModel wraps a model so that held or environment keys never reach an
// error it returns: a provider can echo the request in its error body.
type redactingModel struct {
	Model
	key  string
	keys []string
}

func (r redactingModel) Next(history []Message) (Message, error) {
	msg, err := r.Model.Next(history)
	if err != nil {
		s := Redact(err.Error(), r.key)
		s = RedactKeys(s, r.keys)
		if s != err.Error() {
			err = fmt.Errorf("%s", s)
		}
	}
	return msg, err
}

func (r redactingModel) ModelName() string {
	if n, ok := r.Model.(interface{ ModelName() string }); ok {
		return n.ModelName()
	}
	return ""
}
