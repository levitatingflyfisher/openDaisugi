package sprig

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	// skillFrontmatterMaxBytes bounds frontmatter parsing so discovery never
	// reads full SKILL.md bodies into memory.
	skillFrontmatterMaxBytes = 8 * 1024
	// skillBodyMaxBytes bounds a single on-demand read_skill payload.
	skillBodyMaxBytes = 256 * 1024
	// skillDescMaxRunes keeps each catalog entry around ~15 tokens.
	skillDescMaxRunes = 140
)

// skillNameRe enforces safe, path-free skill identifiers.
var skillNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// SkillEntry holds only the lightweight frontmatter metadata needed for the
// static system prompt catalog plus the validated on-disk path for lazy loads.
type SkillEntry struct {
	Name        string
	Description string
	Path        string // cleaned resolved path to SKILL.md
	Root        string // cleaned resolved root directory containing the skill
}

// SkillCatalog is an immutable, lexicographically sorted index of discovered
// SKILL.md files. Discovery reads YAML frontmatter only; full bodies are read
// on demand via ReadSkillTool.
type SkillCatalog struct {
	Entries []SkillEntry
	byName  map[string]SkillEntry
}

// DefaultSkillDirs returns the ordered skill roots scanned by sprig:
//  1. global: <dataHome>/skills (~/.opendaisugi/skills)
//  2. repo: <gitRoot>/.daisugi/skills (when inside a git repository)
//  3. cwd: <cwd>/.daisugi/skills (when distinct from repo root)
//  4. explicit: any --skills-dir directories in user-specified order
//
// Later roots override earlier roots on duplicate skill names.
func DefaultSkillDirs(cwd string, extraDirs []string, getenv func(string) string, home string) []string {
	var raw []string
	if dataHome := sprigDataHome(getenv, home); dataHome != "" {
		raw = append(raw, filepath.Join(dataHome, "skills"))
	}
	if cwd != "" {
		if absCwd, err := filepath.Abs(cwd); err == nil {
			cwd = absCwd
		}
		if repoRoot := findGitRepoRoot(cwd); repoRoot != "" {
			raw = append(raw, filepath.Join(repoRoot, ".daisugi", "skills"))
		}
		raw = append(raw, filepath.Join(cwd, ".daisugi", "skills"))
	}
	for _, d := range extraDirs {
		for _, part := range strings.Split(d, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				raw = append(raw, expandTilde(part, home))
			}
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, d := range raw {
		clean := filepath.Clean(d)
		if abs, err := filepath.Abs(clean); err == nil {
			clean = abs
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

// ScanSkillDirs discovers SKILL.md files across dirs, parsing ONLY YAML
// frontmatter (name, description). Missing directories are skipped cleanly.
// Symlinks escaping their scanned root are rejected fail-closed.
func ScanSkillDirs(dirs []string) (*SkillCatalog, error) {
	byName := map[string]SkillEntry{}
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		resolvedRoot, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		resolvedRoot = filepath.Clean(resolvedRoot)

		// Collect candidate SKILL.md files in deterministic order:
		// immediate children <dir>/<slug>/SKILL.md and optional <dir>/SKILL.md.
		var candidates []string
		direct := filepath.Join(dir, "SKILL.md")
		if fi, serr := os.Stat(direct); serr == nil && !fi.IsDir() {
			candidates = append(candidates, direct)
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub := filepath.Join(dir, e.Name(), "SKILL.md")
			if fi, serr := os.Stat(sub); serr == nil && !fi.IsDir() {
				candidates = append(candidates, sub)
			}
		}
		sort.Strings(candidates)

		for _, cand := range candidates {
			resolvedPath, err := validatePathWithinRoot(resolvedRoot, cand)
			if err != nil {
				continue // fail-closed on symlink escape or path traversal
			}
			meta, err := parseSkillFrontmatterFile(resolvedPath)
			if err != nil {
				continue
			}
			if meta.DisableModelInvocation {
				continue
			}
			name := strings.TrimSpace(meta.Name)
			if name == "" {
				name = filepath.Base(filepath.Dir(resolvedPath))
			}
			if !IsValidSkillName(name) {
				continue
			}
			desc := compactSkillDescription(meta.Description)
			if desc == "" {
				desc = "Domain skill instructions."
			}
			byName[name] = SkillEntry{
				Name:        name,
				Description: desc,
				Path:        resolvedPath,
				Root:        resolvedRoot,
			}
		}
	}

	entries := make([]SkillEntry, 0, len(byName))
	for _, e := range byName {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
	return &SkillCatalog{Entries: entries, byName: byName}, nil
}

// IsValidSkillName validates that a skill identifier cannot carry path
// separators, traversal segments, control bytes, or oversized names.
func IsValidSkillName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\:`+"\x00") || strings.Contains(name, "..") {
		return false
	}
	return skillNameRe.MatchString(name)
}

// CatalogBlock renders a compact, lexicographically sorted, cache-stable text
// block for the static system prompt (~15-20 tokens per skill, zero timestamps).
func (c *SkillCatalog) CatalogBlock() string {
	if c == nil || len(c.Entries) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Available skills (call read_skill with {\"name\": \"<skill>\"} only when a task matches):\n")
	for _, e := range c.Entries {
		b.WriteString("- ")
		b.WriteString(e.Name)
		b.WriteString(": ")
		b.WriteString(e.Description)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// ReadBody validates name, re-verifies root containment against TOCTOU symlink
// swaps, and reads the full SKILL.md body on demand.
func (c *SkillCatalog) ReadBody(name string) (string, error) {
	if c == nil {
		return "", errors.New("read_skill: no skill catalog loaded")
	}
	trimmed := strings.TrimSpace(name)
	if !IsValidSkillName(trimmed) {
		return "", fmt.Errorf("read_skill: invalid skill name %q", name)
	}
	entry, ok := c.byName[trimmed]
	if !ok {
		return "", fmt.Errorf("read_skill: unknown skill %q", trimmed)
	}
	resolved, err := validatePathWithinRoot(entry.Root, entry.Path)
	if err != nil {
		return "", fmt.Errorf("read_skill: path rejected for %q: %v", trimmed, err)
	}
	f, err := os.Open(resolved)
	if err != nil {
		return "", fmt.Errorf("read_skill: cannot open %q: %v", trimmed, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, skillBodyMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("read_skill: cannot read %q: %v", trimmed, err)
	}
	if len(data) > skillBodyMaxBytes {
		return "", fmt.Errorf("read_skill: skill %q exceeds %d byte limit", trimmed, skillBodyMaxBytes)
	}
	return string(data), nil
}

// ReadSkillToolName is the canonical tool name exposed to the model.
const ReadSkillToolName = "read_skill"

// ReadSkillTool loads a cataloged skill's full SKILL.md on demand. Every call
// passes through Executor and the external fail-closed Warden before Run fires.
type ReadSkillTool struct {
	Catalog *SkillCatalog
}

func (t ReadSkillTool) Name() string { return ReadSkillToolName }

func (t ReadSkillTool) Run(in map[string]any) (string, error) {
	return t.Catalog.ReadBody(str(in["name"]))
}

// ReadSkillToolDef returns the minimal tool schema for read_skill.
func ReadSkillToolDef() MCPToolDef {
	return MCPToolDef{
		Name:        ReadSkillToolName,
		Description: "Load the full SKILL.md instructions for a named skill from the catalog.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{
					"type":        "string",
					"description": "Exact skill name from the Available skills catalog.",
				},
			},
			"required": []string{"name"},
		},
	}
}

type skillFrontmatter struct {
	Name                   string
	Description            string
	DisableModelInvocation bool
}

// parseSkillFrontmatterFile reads ONLY the leading YAML frontmatter block
// delimited by "---" lines, bounded by skillFrontmatterMaxBytes.
func parseSkillFrontmatterFile(path string) (skillFrontmatter, error) {
	f, err := os.Open(path)
	if err != nil {
		return skillFrontmatter{}, err
	}
	defer f.Close()
	return parseSkillFrontmatter(io.LimitReader(f, skillFrontmatterMaxBytes))
}

func parseSkillFrontmatter(r io.Reader) (skillFrontmatter, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), skillFrontmatterMaxBytes)

	if !sc.Scan() {
		return skillFrontmatter{}, errors.New("empty SKILL.md")
	}
	first := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\xef\xbb\xbf"))
	if first != "---" {
		return skillFrontmatter{}, nil
	}

	var fm skillFrontmatter
	var currentKey string
	var folded []string

	flushFolded := func() {
		if currentKey == "description" && len(folded) > 0 {
			fm.Description = strings.TrimSpace(strings.Join(folded, " "))
		}
		currentKey = ""
		folded = nil
	}

	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" || trimmed == "..." {
			flushFolded()
			return fm, nil
		}
		if currentKey != "" && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			if trimmed != "" {
				folded = append(folded, trimmed)
			}
			continue
		}
		flushFolded()
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		if val == "|" || val == ">" || val == "|-" || val == ">-" || val == "" {
			if key == "description" {
				currentKey = "description"
			}
			continue
		}
		val = unquoteYAMLValue(val)
		switch key {
		case "name":
			fm.Name = val
		case "description":
			fm.Description = val
		case "disable-model-invocation":
			fm.DisableModelInvocation = strings.EqualFold(val, "true")
		}
	}
	flushFolded()
	return fm, nil
}

func unquoteYAMLValue(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func compactSkillDescription(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > skillDescMaxRunes {
		return strings.TrimSpace(string(runes[:skillDescMaxRunes-3])) + "..."
	}
	return s
}

// validatePathWithinRoot resolves symlinks on target and confirms it stays
// strictly inside resolvedRoot (fail-closed against path traversal and escapes).
func validatePathWithinRoot(resolvedRoot, target string) (string, error) {
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	resolvedTarget = filepath.Clean(resolvedTarget)
	rel, err := filepath.Rel(resolvedRoot, resolvedTarget)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q escapes root %q", target, resolvedRoot)
	}
	return resolvedTarget, nil
}

func expandTilde(path, home string) string {
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}
