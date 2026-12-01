package sprig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ToolFoldEnv enables deterministic tool-output folding when set to a truthy
// value (1, true, yes, on).
const ToolFoldEnv = "SPRIG_TOOL_FOLD"

// ExpandRefToolName is the canonical tool name for lossless retrieval of
// folded tool-output spans stored in ScratchRefStore.
const ExpandRefToolName = "expand_ref"

// RefHandlePrefix marks a content-addressed folded output handle.
const RefHandlePrefix = "ref://sha256:"

const (
	defaultFoldMinLines    = 18
	defaultFoldHeadLines   = 3
	defaultFoldTailLines   = 3
	defaultLateTurn        = 3
	defaultLateMinLines    = 12
	defaultLateHeadLines   = 2
	defaultLateTailLines   = 2
	defaultHighCtxTokens   = 20000
	defaultMaxScratchItems = 128
	defaultExpandMaxLines  = 120
	defaultRepeatThreshold = 4
)

// ScratchEntry holds one full, uncompacted tool output indexed by SHA-256 ref.
type ScratchEntry struct {
	RefID    string
	ToolName string
	Lines    []string
	RawBytes int
}

// ScratchRefStore is a bounded, thread-safe content-addressed store for full
// tool outputs that were folded in active prompt history. Models recover exact
// line ranges on demand through ExpandRefTool. When persistDir is set, blobs
// are stored content-addressed on disk beside session_tree.jsonl so ref://
// handles survive --resume across processes.
type ScratchRefStore struct {
	mu         sync.RWMutex
	maxItems   int
	persistDir string
	order      []string
	entries    map[string]ScratchEntry
}

type persistedScratchEntry struct {
	RefID     string `json:"ref_id"`
	ToolName  string `json:"tool_name"`
	RawOutput string `json:"raw_output"`
}

// NewScratchRefStore creates a bounded ScratchRefStore (default capacity 128).
func NewScratchRefStore(maxItems int) *ScratchRefStore {
	if maxItems <= 0 {
		maxItems = defaultMaxScratchItems
	}
	return &ScratchRefStore{
		maxItems: maxItems,
		entries:  make(map[string]ScratchEntry, 16),
	}
}

// SetPersistDir attaches a content-addressed directory on disk so folded tool
// outputs survive --resume across sprig process invocations.
func (s *ScratchRefStore) SetPersistDir(dir string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.persistDir = strings.TrimSpace(dir)
	s.mu.Unlock()
}

func validScratchHex(refID string) (string, bool) {
	hexPart := strings.TrimPrefix(refID, RefHandlePrefix)
	if len(hexPart) < 6 || len(hexPart) > 64 {
		return "", false
	}
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", false
		}
	}
	return hexPart, true
}

func (s *ScratchRefStore) persistEntry(dir, refID, toolName, rawOutput string) {
	if dir == "" {
		return
	}
	hexPart, ok := validScratchHex(refID)
	if !ok {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	target := filepath.Join(dir, hexPart+".json")
	if _, err := os.Stat(target); err == nil {
		return
	}
	payload, err := json.Marshal(persistedScratchEntry{
		RefID:     refID,
		ToolName:  toolName,
		RawOutput: rawOutput,
	})
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".ref-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
	}
}

// Put stores rawOutput under its deterministic ref://sha256:<12hex> handle.
func (s *ScratchRefStore) Put(toolName, rawOutput string) string {
	sum := sha256.Sum256([]byte(rawOutput))
	refID := RefHandlePrefix + hex.EncodeToString(sum[:])[:12]
	if s == nil {
		return refID
	}
	lines := strings.Split(rawOutput, "\n")
	s.mu.Lock()
	dir := s.persistDir
	if _, exists := s.entries[refID]; !exists {
		if len(s.order) >= s.maxItems && len(s.order) > 0 {
			evict := s.order[0]
			s.order = s.order[1:]
			delete(s.entries, evict)
		}
		s.order = append(s.order, refID)
		s.entries[refID] = ScratchEntry{
			RefID:    refID,
			ToolName: toolName,
			Lines:    lines,
			RawBytes: len(rawOutput),
		}
	}
	s.mu.Unlock()
	if dir != "" {
		s.persistEntry(dir, refID, toolName, rawOutput)
	}
	return refID
}

// Get retrieves a stored ScratchEntry by its ref://sha256:<short> handle,
// falling back to disk persistence when configured (surviving --resume).
func (s *ScratchRefStore) Get(refID string) (ScratchEntry, bool) {
	if s == nil {
		return ScratchEntry{}, false
	}
	key := strings.TrimSpace(refID)
	if !strings.HasPrefix(key, RefHandlePrefix) && len(key) >= 6 {
		key = RefHandlePrefix + key
	}
	s.mu.RLock()
	e, ok := s.entries[key]
	dir := s.persistDir
	s.mu.RUnlock()
	if ok {
		return e, true
	}
	if dir == "" {
		return ScratchEntry{}, false
	}
	hexPart, valid := validScratchHex(key)
	if !valid {
		return ScratchEntry{}, false
	}
	raw, err := os.ReadFile(filepath.Join(dir, hexPart+".json"))
	if err != nil {
		return ScratchEntry{}, false
	}
	var disk persistedScratchEntry
	if err := json.Unmarshal(raw, &disk); err != nil || disk.RefID != key {
		return ScratchEntry{}, false
	}
	loaded := ScratchEntry{
		RefID:    disk.RefID,
		ToolName: disk.ToolName,
		Lines:    strings.Split(disk.RawOutput, "\n"),
		RawBytes: len(disk.RawOutput),
	}
	s.mu.Lock()
	if _, exists := s.entries[key]; !exists {
		if len(s.order) >= s.maxItems && len(s.order) > 0 {
			evict := s.order[0]
			s.order = s.order[1:]
			delete(s.entries, evict)
		}
		s.order = append(s.order, key)
		s.entries[key] = loaded
	}
	s.mu.Unlock()
	return loaded, true
}

// ExpandRange returns 1-based inclusive lines [startLine..endLine] (or matching
// query lines when query is non-empty) from a folded output reference.
func (s *ScratchRefStore) ExpandRange(refID string, startLine, endLine int, query string) (string, error) {
	entry, ok := s.Get(refID)
	if !ok {
		return "", fmt.Errorf("expand_ref: unknown reference %q", refID)
	}
	total := len(entry.Lines)
	if total == 0 {
		return "", nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q != "" {
		var matched []string
		for idx, ln := range entry.Lines {
			if strings.Contains(strings.ToLower(ln), q) {
				matched = append(matched, fmt.Sprintf("%d: %s", idx+1, ln))
				if len(matched) >= defaultExpandMaxLines {
					break
				}
			}
		}
		if len(matched) == 0 {
			return fmt.Sprintf("[%s (%s): 0 lines matched %q]", entry.RefID, entry.ToolName, query), nil
		}
		return fmt.Sprintf("[%s (%s): %d lines matched %q]\n%s",
			entry.RefID, entry.ToolName, len(matched), query, strings.Join(matched, "\n")), nil
	}
	if startLine <= 0 {
		startLine = 1
	}
	if endLine <= 0 || endLine < startLine {
		endLine = startLine + defaultExpandMaxLines - 1
	}
	if startLine > total {
		return "", fmt.Errorf("expand_ref: start_line %d exceeds total lines %d", startLine, total)
	}
	if endLine > total {
		endLine = total
	}
	if endLine-startLine+1 > defaultExpandMaxLines {
		endLine = startLine + defaultExpandMaxLines - 1
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[%s (%s) L%d-L%d of %d]\n", entry.RefID, entry.ToolName, startLine, endLine, total)
	for i := startLine; i <= endLine; i++ {
		fmt.Fprintf(&b, "%d: %s\n", i, entry.Lines[i-1])
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// ExpandRefTool exposes ScratchRefStore lookups to the model as a standard Tool
// checked by Executor and the external fail-closed Warden.
type ExpandRefTool struct {
	Store *ScratchRefStore
}

func (t ExpandRefTool) Name() string { return ExpandRefToolName }

func (t ExpandRefTool) Run(in map[string]any) (string, error) {
	if t.Store == nil {
		return "", errors.New("expand_ref: no scratch store configured")
	}
	ref := str(in["ref"])
	if strings.TrimSpace(ref) == "" {
		return "", errors.New("expand_ref: ref is required")
	}
	startLine := intArg(in["start_line"])
	endLine := intArg(in["end_line"])
	query := str(in["query"])
	return t.Store.ExpandRange(ref, startLine, endLine, query)
}

func intArg(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}

// ExpandRefToolDef returns the compact tool definition for expand_ref.
func ExpandRefToolDef() MCPToolDef {
	return MCPToolDef{
		Name:        ExpandRefToolName,
		Description: "Retrieve exact line ranges or search matches from a folded ref://sha256:... tool output.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ref":        map[string]any{"type": "string"},
				"start_line": map[string]any{"type": "integer"},
				"end_line":   map[string]any{"type": "integer"},
				"query":      map[string]any{"type": "string"},
			},
			"required": []string{"ref"},
		},
	}
}

// ToolFoldOptions configures adaptive deterministic tool-output folding.
type ToolFoldOptions struct {
	Enabled           bool
	MinLines          int
	HeadLines         int
	TailLines         int
	LateTurn          int
	LateMinLines      int
	LateHeadLines     int
	LateTailLines     int
	HighContextTokens int
	Store             *ScratchRefStore
}

// DefaultToolFoldOptions returns the recommended roofline folding configuration.
func DefaultToolFoldOptions(store *ScratchRefStore) ToolFoldOptions {
	if store == nil {
		store = NewScratchRefStore(defaultMaxScratchItems)
	}
	return ToolFoldOptions{
		Enabled:           true,
		MinLines:          defaultFoldMinLines,
		HeadLines:         defaultFoldHeadLines,
		TailLines:         defaultFoldTailLines,
		LateTurn:          defaultLateTurn,
		LateMinLines:      defaultLateMinLines,
		LateHeadLines:     defaultLateHeadLines,
		LateTailLines:     defaultLateTailLines,
		HighContextTokens: defaultHighCtxTokens,
		Store:             store,
	}
}

// toolFoldFromEnv reports whether SPRIG_TOOL_FOLD is set to a truthy value.
func toolFoldFromEnv() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(ToolFoldEnv)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// ToolFoldStats captures deterministic compaction metrics for one or more calls.
type ToolFoldStats struct {
	FoldedCalls           int
	RawLines              int
	KeptLines             int
	RawBytes              int
	FoldedBytes           int
	EstimatedTokensBefore int
	EstimatedTokensAfter  int
	RefsCreated           int
}

// Add merges delta into s.
func (s *ToolFoldStats) Add(delta ToolFoldStats) {
	s.FoldedCalls += delta.FoldedCalls
	s.RawLines += delta.RawLines
	s.KeptLines += delta.KeptLines
	s.RawBytes += delta.RawBytes
	s.FoldedBytes += delta.FoldedBytes
	s.EstimatedTokensBefore += delta.EstimatedTokensBefore
	s.EstimatedTokensAfter += delta.EstimatedTokensAfter
	s.RefsCreated += delta.RefsCreated
}

// TokensSaved returns estimated tokens removed by tool folding (never negative).
func (s ToolFoldStats) TokensSaved() int {
	if s.EstimatedTokensBefore <= s.EstimatedTokensAfter {
		return 0
	}
	return s.EstimatedTokensBefore - s.EstimatedTokensAfter
}

var (
	// General diagnostic, test, diff-header, and runtime failure grammar.
	foldDiagnosticRe = regexp.MustCompile(
		`(?i)(` +
			`\b(?:error|err_[a-z0-9_]+|fail(?:ed)?|panic|warning|data race|assertionerror|traceback|` +
			`undefined|too many arguments|overflow|overlap|mismatch|exit status|build failed|fatal|exception|short)\b` +
			`|^(?:diff --git|---\s+a/|\+\+\+\s+b/|@@\s+-\d+)` +
			`|^---\s+(?:FAIL|PASS):` +
			`|^===\s+\d+\s+(?:failed|passed)` +
			`|\bPASS:\s` +
			`)`,
	)
	foldHardErrorRe = regexp.MustCompile(
		`(?i)(\b(?:error|err_[a-z0-9_]+|fail(?:ed)?|panic|data race|assertionerror|traceback|undefined|too many arguments|fatal|exception|exit status|build failed)\b|^---\s+FAIL:|^(?:diff --git|---\s+a/|\+\+\+\s+b/|@@\s+-\d+))`,
	)
	foldHexRe = regexp.MustCompile(`\b0x[0-9a-fA-F]+\b`)
	foldNumRe = regexp.MustCompile(`\d+`)
)

func estimateTextTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	tok := (len(s) + 3) / 4
	if tok < 1 {
		return 1
	}
	return tok
}

func lineSkeleton(line string) string {
	s := foldHexRe.ReplaceAllString(strings.TrimSpace(line), "0xH")
	return foldNumRe.ReplaceAllString(s, "#")
}

// FoldToolOutput deterministically folds verbose tool output using adaptive
// head + tail + critical-signal + structural-outlier preservation while storing
// the complete verbatim output in opts.Store under a content-addressed ref ID.
// Distinct hard diagnostic lines (errors, failures, panics, diff headers) are
// always retained; repetitive boilerplate lines sharing a frequent skeleton are
// collapsed with explicit 1-based expand_ref line-range hints.
func FoldToolOutput(toolName, rawOutput string, turn, activeTokens int, opts ToolFoldOptions) (string, string, ToolFoldStats) {
	rawTok := estimateTextTokens(rawOutput)
	stat := ToolFoldStats{
		RawBytes:              len(rawOutput),
		FoldedBytes:           len(rawOutput),
		EstimatedTokensBefore: rawTok,
		EstimatedTokensAfter:  rawTok,
	}
	if !opts.Enabled || rawOutput == "" {
		return rawOutput, "", stat
	}
	lines := strings.Split(rawOutput, "\n")
	stat.RawLines = len(lines)
	stat.KeptLines = len(lines)

	minLines := opts.MinLines
	if minLines <= 0 {
		minLines = defaultFoldMinLines
	}
	headN := opts.HeadLines
	if headN <= 0 {
		headN = defaultFoldHeadLines
	}
	tailN := opts.TailLines
	if tailN <= 0 {
		tailN = defaultFoldTailLines
	}
	lateTurn := opts.LateTurn
	if lateTurn <= 0 {
		lateTurn = defaultLateTurn
	}
	highCtx := opts.HighContextTokens
	if highCtx <= 0 {
		highCtx = defaultHighCtxTokens
	}
	if turn >= lateTurn || activeTokens >= highCtx {
		if opts.LateMinLines > 0 {
			minLines = opts.LateMinLines
		} else {
			minLines = defaultLateMinLines
		}
		if opts.LateHeadLines > 0 {
			headN = opts.LateHeadLines
		} else {
			headN = defaultLateHeadLines
		}
		if opts.LateTailLines > 0 {
			tailN = opts.LateTailLines
		} else {
			tailN = defaultLateTailLines
		}
	}

	if len(lines) <= minLines {
		return rawOutput, "", stat
	}

	refID := opts.Store.Put(toolName, rawOutput)
	keep := make(map[int]bool, headN+tailN+16)
	for i := 0; i < headN && i < len(lines); i++ {
		keep[i] = true
	}
	for i := len(lines) - tailN; i < len(lines); i++ {
		if i >= 0 {
			keep[i] = true
		}
	}

	// Pass 1: compute structural line skeletons and exact-line counts.
	skels := make([]string, len(lines))
	skelFreq := make(map[string]int, len(lines)/2+1)
	exactSeen := make(map[string]int, 32)
	for i, ln := range lines {
		sk := lineSkeleton(ln)
		skels[i] = sk
		skelFreq[sk]++
	}

	// Pass 2: retain all distinct hard error/diff lines, non-boilerplate diagnostics,
	// and structurally rare outlier lines (frequency <= 2).
	for i, ln := range lines {
		if keep[i] {
			continue
		}
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			continue
		}
		count := skelFreq[skels[i]]
		if foldHardErrorRe.MatchString(ln) {
			// Retain every distinct hard diagnostic line; suppress only exact duplicates past 2.
			exactSeen[trimmed]++
			if exactSeen[trimmed] <= 2 {
				keep[i] = true
			}
			continue
		}
		if foldDiagnosticRe.MatchString(ln) {
			if count < defaultRepeatThreshold {
				keep[i] = true
			}
			continue
		}
		if count <= 2 {
			keep[i] = true
		}
	}

	indices := make([]int, 0, len(keep))
	for idx := range keep {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	// If folding didn't actually save lines, return raw output cleanly.
	if len(indices) >= len(lines)-2 {
		return rawOutput, "", stat
	}

	var b strings.Builder
	fmt.Fprintf(&b, "[folded %s: %d->%d lines | %s]\n", toolName, len(lines), len(indices), refID)
	prev := -1
	for _, idx := range indices {
		if prev >= 0 && idx > prev+1 {
			skipped := idx - prev - 1
			fmt.Fprintf(&b, "... [%d lines folded; expand_ref(%s, L%d-L%d)] ...\n",
				skipped, refID, prev+2, idx)
		}
		b.WriteString(lines[idx])
		b.WriteByte('\n')
		prev = idx
	}
	folded := strings.TrimRight(b.String(), "\n")
	foldedTok := estimateTextTokens(folded)
	if foldedTok >= rawTok {
		return rawOutput, "", stat
	}

	stat.FoldedCalls = 1
	stat.KeptLines = len(indices)
	stat.FoldedBytes = len(folded)
	stat.EstimatedTokensAfter = foldedTok
	stat.RefsCreated = 1
	return folded, refID, stat
}
