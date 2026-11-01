package sprig

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// stableNeutralDir returns a deterministic, empty, user-owned 0700 directory
// for neutral subprocess invocations (such as `claude -p`). Unlike random
// per-run /tmp/opendaisugi-claude-* directories, a stable path keeps the
// subprocess working directory identical across runs so prompt caches stay
// warm and no throwaway project folders accumulate.
func stableNeutralDir() string {
	base := os.TempDir()
	dir := filepath.Join(base, fmt.Sprintf("opendaisugi-claude-neutral-%d", os.Getuid()))
	if ok := ensurePrivateDir(dir); ok {
		return dir
	}
	return base
}

// ensurePrivateDir creates dir with 0700 if absent and verifies it is a real
// directory (never a symlink) owned by the current uid.
func ensurePrivateDir(dir string) bool {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Getuid() {
		return false
	}
	_ = os.Chmod(dir, 0o700)
	return true
}

// volatilePrefixPatterns detect ephemeral per-run tokens that must live in the
// tail turn context rather than the static cached prefix.
var volatilePrefixPatterns = []*regexp.Regexp{
	regexp.MustCompile(`/tmp/opendaisugi-claude-[A-Za-z0-9._-]+`),
	regexp.MustCompile(`/tmp/sprig-agy-[A-Za-z0-9._-]+`),
	regexp.MustCompile(`/tmp/daisugi-agentic-[A-Za-z0-9._-]+`),
	regexp.MustCompile(`\bpid=[0-9]+\b`),
}

// HasVolatilePrefix reports whether a static system prefix contains ephemeral
// per-run scratch paths or PID markers that would bust prompt caching.
func HasVolatilePrefix(prefix string) bool {
	for _, pat := range volatilePrefixPatterns {
		if pat.MatchString(prefix) {
			return true
		}
	}
	return false
}

// TurnMeta carries per-run volatile context (scratch dir, PID, timestamp) that
// must be appended to the user turn tail rather than the cached system prefix.
type TurnMeta struct {
	ScratchDir string
	PID        int
	Timestamp  string
}

// AppendVolatileTail appends any non-empty per-run metadata to the tail of a
// user turn text while leaving the static system prefix untouched.
func AppendVolatileTail(task string, meta TurnMeta) string {
	var parts []string
	if meta.ScratchDir != "" {
		parts = append(parts, "scratch_dir="+meta.ScratchDir)
	}
	if meta.PID > 0 {
		parts = append(parts, fmt.Sprintf("pid=%d", meta.PID))
	}
	if meta.Timestamp != "" {
		parts = append(parts, "at="+meta.Timestamp)
	}
	if len(parts) == 0 {
		return task
	}
	if task == "" {
		return "[run-context] " + strings.Join(parts, " ")
	}
	return task + "\n\n[run-context] " + strings.Join(parts, " ")
}
