package sprig

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultAgentsMDPerFileMaxBytes caps a single AGENTS.md file at 16 KiB.
	DefaultAgentsMDPerFileMaxBytes = 16 * 1024
	// DefaultAgentsMDTotalMaxBytes caps aggregate AGENTS.md content at 32 KiB.
	DefaultAgentsMDTotalMaxBytes = 32 * 1024
)

// AgentsMDFile is one loaded instruction file in precedence order.
type AgentsMDFile struct {
	Scope     string // "global", "repo", or "dir"
	Label     string // cache-stable display label (no volatile paths)
	Path      string // canonical resolved path on disk
	Content   string
	Truncated bool
}

// AgentsMDOptions tunes discovery and bounded loading for tests and CLI runs.
type AgentsMDOptions struct {
	Cwd             string
	Home            string
	Getenv          func(string) string
	PerFileMaxBytes int
	TotalMaxBytes   int
}

// LoadAgentsMD walks instruction files in deterministic precedence order:
//  1. global: <dataHome>/AGENTS.md (or AGENTS.override.md)
//  2. git repository root AGENTS.md (or AGENTS.override.md)
//  3. intermediate parent directories from repo root down to cwd
//  4. current working directory AGENTS.md (or AGENTS.override.md)
//
// Duplicate resolved realpaths (for example when global == repo root == cwd)
// are included once. File sizes and aggregate bytes are strictly bounded.
func LoadAgentsMD(opts AgentsMDOptions) []AgentsMDFile {
	cwd := opts.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if cwd != "" {
		if abs, err := filepath.Abs(cwd); err == nil {
			cwd = abs
		}
	}
	home := opts.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	perFileMax := opts.PerFileMaxBytes
	if perFileMax <= 0 {
		perFileMax = DefaultAgentsMDPerFileMaxBytes
	}
	totalMax := opts.TotalMaxBytes
	if totalMax <= 0 {
		totalMax = DefaultAgentsMDTotalMaxBytes
	}

	type candidate struct {
		scope string
		label string
		dir   string
	}
	var dirs []candidate

	if dataHome := sprigDataHome(getenv, home); dataHome != "" {
		dirs = append(dirs, candidate{scope: "global", label: "AGENTS.md", dir: dataHome})
	}

	if cwd != "" {
		repoRoot := findGitRepoRoot(cwd)
		if repoRoot != "" {
			chain := dirsFromRootToLeaf(repoRoot, cwd)
			for i, d := range chain {
				if i == 0 {
					dirs = append(dirs, candidate{scope: "repo", label: "AGENTS.md", dir: d})
				} else {
					rel, err := filepath.Rel(repoRoot, d)
					if err != nil || rel == "." {
						rel = filepath.Base(d)
					}
					dirs = append(dirs, candidate{scope: "dir", label: filepath.ToSlash(rel), dir: d})
				}
			}
		} else {
			dirs = append(dirs, candidate{scope: "dir", label: filepath.Base(cwd), dir: cwd})
		}
	}

	seenPath := map[string]bool{}
	var loaded []AgentsMDFile
	remaining := totalMax

	for _, c := range dirs {
		if remaining <= 0 {
			break
		}
		filePath, filename := pickAgentsMDInDir(c.dir)
		if filePath == "" {
			continue
		}
		canonical := canonicalFilePath(filePath)
		if seenPath[canonical] {
			continue
		}
		seenPath[canonical] = true

		limit := perFileMax
		if remaining < limit {
			limit = remaining
		}
		body, truncated, err := readBoundedUTF8(canonical, limit)
		if err != nil {
			continue
		}
		body = strings.TrimSpace(body)
		if body == "" {
			continue
		}
		label := filename
		if c.scope == "dir" && c.label != "" && c.label != "." {
			label = c.label + "/" + filename
		}
		loaded = append(loaded, AgentsMDFile{
			Scope:     c.scope,
			Label:     label,
			Path:      canonical,
			Content:   body,
			Truncated: truncated,
		})
		remaining -= len(body)
	}
	return loaded
}

// FormatAgentsMD formats loaded AGENTS.md files into a deterministic,
// cache-stable static prefix block (zero timestamps or volatile metadata).
func FormatAgentsMD(files []AgentsMDFile) string {
	if len(files) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Workspace instructions (precedence: global -> repo -> subdirectories -> cwd; later sections override earlier ones):\n")
	for _, f := range files {
		fmt.Fprintf(&b, "\n--- [%s] %s ---\n", f.Scope, f.Label)
		b.WriteString(f.Content)
		if f.Truncated {
			b.WriteString("\n[truncated]")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// findGitRepoRoot walks up from dir looking for a .git directory or file
// (supporting standard clones and git worktrees). Returns "" if none is found.
func findGitRepoRoot(dir string) string {
	cur := filepath.Clean(dir)
	for {
		gitPath := filepath.Join(cur, ".git")
		if _, err := os.Stat(gitPath); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// dirsFromRootToLeaf returns [root, ..., leaf] in top-down order.
func dirsFromRootToLeaf(root, leaf string) []string {
	rootClean := filepath.Clean(root)
	leafClean := filepath.Clean(leaf)
	if rootClean == leafClean {
		return []string{rootClean}
	}
	rel, err := filepath.Rel(rootClean, leafClean)
	if err != nil || strings.HasPrefix(rel, "..") {
		return []string{rootClean, leafClean}
	}
	parts := strings.Split(rel, string(filepath.Separator))
	out := make([]string, 0, len(parts)+1)
	cur := rootClean
	out = append(out, cur)
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		cur = filepath.Join(cur, p)
		out = append(out, cur)
	}
	return out
}

// pickAgentsMDInDir checks AGENTS.override.md first (same-directory override),
// then AGENTS.md. Returns ("", "") if neither exists as a regular file.
func pickAgentsMDInDir(dir string) (string, string) {
	for _, name := range []string{"AGENTS.override.md", "AGENTS.md"} {
		p := filepath.Join(dir, name)
		fi, err := os.Stat(p)
		if err == nil && !fi.IsDir() {
			return p, name
		}
	}
	return "", ""
}

func canonicalFilePath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func readBoundedUTF8(path string, maxBytes int) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return "", false, err
	}
	truncated := false
	if len(buf) > maxBytes {
		buf = buf[:maxBytes]
		truncated = true
		for len(buf) > 0 && !utf8.Valid(buf) {
			buf = buf[:len(buf)-1]
		}
	}
	return string(buf), truncated, nil
}
