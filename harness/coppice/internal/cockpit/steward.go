package cockpit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"daisugi-verify/pando"
)

// agyHeld is pando.AgyHeld; a test of the turn itself clears it. The
// cockpit's steward and the Willow responder answer with nobody at the
// keyboard, and a synced room carries words from remote peers.
var agyHeld = pando.AgyHeld

const (
	defaultStewardTimeout = 120 * time.Second
	maxStewardHistoryKeep = 50
	contextHistoryTurns   = 10
	maxStewardMessageLen  = 4000
	maxStewardReplyLen    = 24000
	maxStewardStdoutBytes = 512 * 1024
	maxStewardStderrBytes = 64 * 1024
)

var allowedStewardBackends = []string{"auto", "agy", "opencode", "local"}

// StewardRunRequest is passed to a StewardRunner implementation.
type StewardRunRequest struct {
	Message     string
	Backend     string // "auto" | "agy" | "opencode" | "local"
	Repo        string
	Context     string
	Attachments []string
}

// StewardRunResult holds the result of a live Steward turn.
type StewardRunResult struct {
	Reply       string
	BackendUsed string
	Model       string
	DurationMS  int64
}

// StewardRunner executes one bounded live Steward turn.
// onChunk may be called zero or more times with incremental UTF-8 text chunks.
type StewardRunner interface {
	Run(ctx context.Context, req StewardRunRequest, onChunk func(delta string)) (StewardRunResult, error)
}

// PandoLogger appends a sanitized turn summary to Pando memory (fail-open).
type PandoLogger func(ctx context.Context, line string) error

// StewardStore manages persisted steward-history.jsonl turns and bounded memory.
type StewardStore struct {
	mu       sync.RWMutex
	filePath string
	turns    []StewardTurn
	seq      int64
}

// NewStewardStore opens or initializes steward-history.jsonl under stateDir.
// If stateDir is empty, turns are kept in memory only.
func NewStewardStore(stateDir string) *StewardStore {
	st := &StewardStore{
		turns: make([]StewardTurn, 0, maxStewardHistoryKeep),
	}
	if strings.TrimSpace(stateDir) != "" {
		st.filePath = filepath.Join(stateDir, "steward-history.jsonl")
		st.loadLocked()
	}
	return st
}

func (st *StewardStore) loadLocked() {
	f, err := os.Open(st.filePath)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	byID := make(map[string]int)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var turn StewardTurn
		if err := json.Unmarshal([]byte(line), &turn); err != nil || turn.ID == "" {
			continue
		}
		if idx, exists := byID[turn.ID]; exists {
			st.turns[idx] = turn
		} else {
			byID[turn.ID] = len(st.turns)
			st.turns = append(st.turns, turn)
		}
		st.seq++
	}
	if len(st.turns) > maxStewardHistoryKeep {
		st.turns = st.turns[len(st.turns)-maxStewardHistoryKeep:]
	}
}

// NextID mints a unique turn identifier.
func (st *StewardStore) NextID() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.seq++
	return fmt.Sprintf("turn-%d-%d", time.Now().UTC().UnixMilli(), st.seq)
}

// Upsert saves or updates a turn in memory and appends completed turns to disk.
func (st *StewardStore) Upsert(turn StewardTurn, persist bool) {
	st.mu.Lock()
	defer st.mu.Unlock()

	replaced := false
	for i := range st.turns {
		if st.turns[i].ID == turn.ID {
			st.turns[i] = turn
			replaced = true
			break
		}
	}
	if !replaced {
		st.turns = append(st.turns, turn)
		if len(st.turns) > maxStewardHistoryKeep {
			st.turns = st.turns[len(st.turns)-maxStewardHistoryKeep:]
		}
	}

	if persist && st.filePath != "" {
		if err := os.MkdirAll(filepath.Dir(st.filePath), 0o700); err == nil {
			if raw, err := json.Marshal(turn); err == nil {
				if f, err := os.OpenFile(st.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
					_, _ = f.Write(append(raw, '\n'))
					_ = f.Close()
				}
			}
		}
	}
}

// History returns a copy of stored turns (oldest to newest).
func (st *StewardStore) History() []StewardTurn {
	st.mu.RLock()
	defer st.mu.RUnlock()
	out := make([]StewardTurn, len(st.turns))
	copy(out, st.turns)
	return out
}

// Count returns the number of stored turns.
func (st *StewardStore) Count() int {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return len(st.turns)
}

// RecentContext formats the last N completed turns for Steward prompt context.
func (st *StewardStore) RecentContext(limit int) string {
	if limit <= 0 {
		limit = contextHistoryTurns
	}
	turns := st.History()
	if len(turns) == 0 {
		return "No previous Steward turns in this session."
	}
	if len(turns) > limit {
		turns = turns[len(turns)-limit:]
	}
	var b strings.Builder
	for _, t := range turns {
		if t.Status == "running" {
			continue
		}
		b.WriteString(fmt.Sprintf("- [%s] Owner: %s\n", t.Timestamp.UTC().Format("15:04"), truncateRunes(t.Message, 220)))
		if t.Reply != "" {
			b.WriteString(fmt.Sprintf("  Steward (%s): %s\n", t.BackendUsed, truncateRunes(t.Reply, 320)))
		}
	}
	return strings.TrimSpace(b.String())
}

// NormalizeStewardBackend validates and normalizes the requested backend name.
func NormalizeStewardBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return "auto"
	case "agy":
		return "agy"
	case "opencode":
		return "opencode"
	case "local", "inkling":
		return "local"
	default:
		return ""
	}
}

// BuildStewardContext creates a compact, high-signal workshop summary for the Steward model.
func BuildStewardContext(snap Snapshot, recentHistory string, repo string) string {
	var b strings.Builder
	b.WriteString("You are the live Floor Steward running inside coppice-cockpit.\n")
	b.WriteString("Answer concisely and practically for a phone screen. No filler, no em-dashes.\n\n")
	b.WriteString(fmt.Sprintf("Host: %s | Load %.2f | RAM %d%% (%d/%d MB) | Disk %.1f GB free\n",
		snap.Hostname, snap.Host.Load1, snap.Host.MemUsedPct, snap.Host.MemUsedMB, snap.Host.MemTotalMB, snap.Host.DiskFreeGB))

	if snap.SiteHealth != nil && snap.SiteHealth.Total > 0 {
		b.WriteString(fmt.Sprintf("Live Sites: %d/%d green (min TLS %.0fd, checked %s)\n",
			snap.SiteHealth.Green, snap.SiteHealth.Total, snap.SiteHealth.MinTLSDays, snap.SiteHealth.CheckedAt))
	}

	if snap.Pulse != nil {
		s := snap.Pulse.Summary
		b.WriteString(fmt.Sprintf("Workshop Pulse (%s): %d entities across %d pillars, %d%% avg progress, %d ready, %d owner calls, %d/%d repos touched today (%d dirty)\n",
			snap.Pulse.GeneratedAt, s.Entities, s.Pillars, s.AvgProgress, s.Ready, s.OwnerCalls, s.ReposTouchedToday, s.ReposScanned, s.ReposDirty))
		calls := 0
		for _, ent := range snap.Pulse.Entities {
			if strings.TrimSpace(ent.OwnerCall) != "" {
				b.WriteString(fmt.Sprintf("  - Owner Call [%s]: %s\n", ent.Name, truncateRunes(ent.OwnerCall, 140)))
				calls++
				if calls >= 6 {
					break
				}
			}
		}
	}

	if len(snap.RecentCommits) > 0 {
		b.WriteString("Recent Commits:\n")
		maxCommits := len(snap.RecentCommits)
		if maxCommits > 5 {
			maxCommits = 5
		}
		for _, c := range snap.RecentCommits[:maxCommits] {
			b.WriteString(fmt.Sprintf("  - %s (%s %s): %s\n", c.Repo, c.Branch, c.SHA, truncateRunes(c.Subject, 90)))
		}
	}

	if repo != "" {
		b.WriteString(fmt.Sprintf("Focused Repo: %s\n", repo))
	}

	if len(snap.Controls.PausedLanes) > 0 {
		b.WriteString("Paused Lanes: " + strings.Join(snap.Controls.PausedLanes, ", ") + "\n")
	}
	if len(snap.Controls.PinnedTasks) > 0 {
		b.WriteString("Pinned Tasks: " + strings.Join(snap.Controls.PinnedTasks, "; ") + "\n")
	}

	if recentHistory != "" {
		b.WriteString("\nRecent Steward Conversation:\n")
		b.WriteString(recentHistory)
		b.WriteString("\n")
	}
	return b.String()
}

// ExecStewardRunner executes real live Steward turns using agy, opencode, or a
// local OpenAI-compatible inkling endpoint. It never invokes the claude CLI.
type ExecStewardRunner struct {
	AgyBin      string
	AgyModel    string
	OpencodeBin string
	LocalURL    string
	LocalModel  string
	HTTPClient  *http.Client
}

// NewExecStewardRunner returns a production runner with safe local defaults.
func NewExecStewardRunner() *ExecStewardRunner {
	localURL := strings.TrimSpace(os.Getenv("COPPICE_LOCAL_LLM_URL"))
	if localURL == "" {
		localURL = "http://127.0.0.1:8080/v1/chat/completions"
	}
	localModel := strings.TrimSpace(os.Getenv("COPPICE_LOCAL_LLM_MODEL"))
	if localModel == "" {
		localModel = "local"
	}
	agyModel := strings.TrimSpace(os.Getenv("COPPICE_AGY_MODEL"))
	if agyModel == "" {
		agyModel = "gemini-4-carbon-medium"
	}
	return &ExecStewardRunner{
		AgyBin:      "agy",
		AgyModel:    agyModel,
		OpencodeBin: "opencode",
		LocalURL:    localURL,
		LocalModel:  localModel,
		HTTPClient: &http.Client{
			Transport: &http.Transport{
				DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
			},
		},
	}
}

// Run dispatches the prompt to the selected backend or falls through in auto mode.
func (r *ExecStewardRunner) Run(ctx context.Context, req StewardRunRequest, onChunk func(delta string)) (StewardRunResult, error) {
	backend := NormalizeStewardBackend(req.Backend)
	if backend == "" {
		return StewardRunResult{}, fmt.Errorf("unsupported backend %q", req.Backend)
	}

	fullPrompt := strings.TrimSpace(req.Context) + "\n\nOwner message:\n" + strings.TrimSpace(req.Message)

	switch backend {
	case "agy":
		return r.runAgy(ctx, fullPrompt, onChunk)
	case "opencode":
		return r.runOpencode(ctx, fullPrompt, onChunk)
	case "local":
		return r.runLocal(ctx, req.Context, req.Message, onChunk)
	default: // "auto"
		// agy is not tried: nothing may land on agy by default.
		var errs []string
		if _, err := exec.LookPath(r.OpencodeBin); err == nil {
			res, err := r.runOpencode(ctx, fullPrompt, onChunk)
			if err == nil {
				return res, nil
			}
			if ctx.Err() != nil {
				return StewardRunResult{}, fmt.Errorf("opencode: %w", ctx.Err())
			}
			errs = append(errs, "opencode: "+err.Error())
		}
		res, err := r.runLocal(ctx, req.Context, req.Message, onChunk)
		if err == nil {
			return res, nil
		}
		errs = append(errs, "local: "+err.Error())
		return StewardRunResult{}, fmt.Errorf("all steward backends failed (%s)", strings.Join(errs, "; "))
	}
}

func configureStewardSubprocess(cmd *exec.Cmd) {
	cmd.Env = scrubStewardEnv(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
}

// scrubStewardEnv strips cockpit credentials and ambient provider secrets before
// spawning LLM CLI or Pando helper subprocesses.
func scrubStewardEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		up := strings.ToUpper(k)
		if up == "COPPICE_COCKPIT_TOKEN" || up == "OPENCODE_PURE" ||
			strings.HasSuffix(up, "_API_KEY") ||
			strings.HasSuffix(up, "_TOKEN") ||
			strings.HasSuffix(up, "_SECRET") ||
			strings.HasSuffix(up, "_SECRET_KEY") ||
			strings.HasSuffix(up, "_PRIVATE_KEY") ||
			strings.HasSuffix(up, "_PASSWORD") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

type cappedBuffer struct {
	b   bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if rem := c.max - c.b.Len(); rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = c.b.Write(p)
	}
	return n, nil
}

func (c *cappedBuffer) String() string { return c.b.String() }

func (r *ExecStewardRunner) runAgy(ctx context.Context, prompt string, onChunk func(delta string)) (StewardRunResult, error) {
	if agyHeld {
		return StewardRunResult{}, errors.New(pando.AgyHeldReason)
	}
	start := time.Now()
	args := []string{
		"--output-format", "json",
		"--disable-slash-commands",
		"--model", r.AgyModel,
		"-p=" + prompt,
	}
	cmd := exec.CommandContext(ctx, r.AgyBin, args...)
	configureStewardSubprocess(cmd)
	stdout := &cappedBuffer{max: maxStewardStdoutBytes}
	stderr := &cappedBuffer{max: maxStewardStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return StewardRunResult{}, fmt.Errorf("agy exited with error: %s", truncateRunes(msg, 240))
	}

	reply := extractModelReply(stdout.String())
	if reply == "" {
		return StewardRunResult{}, errors.New("agy returned empty reply")
	}
	reply = truncateRunes(reply, maxStewardReplyLen)
	if onChunk != nil {
		onChunk(reply)
	}
	return StewardRunResult{
		Reply:       reply,
		BackendUsed: "agy",
		Model:       r.AgyModel,
		DurationMS:  time.Since(start).Milliseconds(),
	}, nil
}

func (r *ExecStewardRunner) runOpencode(ctx context.Context, prompt string, onChunk func(delta string)) (StewardRunResult, error) {
	start := time.Now()
	cmd := exec.CommandContext(ctx, r.OpencodeBin, "run", prompt)
	configureStewardSubprocess(cmd)
	stdout := &cappedBuffer{max: maxStewardStdoutBytes}
	stderr := &cappedBuffer{max: maxStewardStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return StewardRunResult{}, fmt.Errorf("opencode exited with error: %s", truncateRunes(msg, 240))
	}

	reply := extractModelReply(stdout.String())
	if reply == "" {
		return StewardRunResult{}, errors.New("opencode returned empty reply")
	}
	reply = truncateRunes(reply, maxStewardReplyLen)
	if onChunk != nil {
		onChunk(reply)
	}
	return StewardRunResult{
		Reply:       reply,
		BackendUsed: "opencode",
		Model:       "opencode-default",
		DurationMS:  time.Since(start).Milliseconds(),
	}, nil
}

func (r *ExecStewardRunner) runLocal(ctx context.Context, sysCtx, userMsg string, onChunk func(delta string)) (StewardRunResult, error) {
	start := time.Now()
	payload := map[string]any{
		"model": r.LocalModel,
		"messages": []map[string]string{
			{"role": "system", "content": sysCtx},
			{"role": "user", "content": userMsg},
		},
		"temperature": 0.3,
		"stream":      false,
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return StewardRunResult{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, r.LocalURL, bytes.NewReader(rawBody))
	if err != nil {
		return StewardRunResult{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	client := r.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return StewardRunResult{}, fmt.Errorf("local endpoint unreachable: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return StewardRunResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return StewardRunResult{}, fmt.Errorf("local endpoint HTTP %d: %s", resp.StatusCode, truncateRunes(string(respBytes), 180))
	}

	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			Text string `json:"text"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return StewardRunResult{}, fmt.Errorf("invalid local JSON response: %w", err)
	}
	reply := ""
	if len(parsed.Choices) > 0 {
		reply = strings.TrimSpace(parsed.Choices[0].Message.Content)
		if reply == "" {
			reply = strings.TrimSpace(parsed.Choices[0].Text)
		}
	}
	if reply == "" {
		return StewardRunResult{}, errors.New("local endpoint returned empty content")
	}
	reply = truncateRunes(reply, maxStewardReplyLen)
	if onChunk != nil {
		onChunk(reply)
	}
	model := parsed.Model
	if model == "" {
		model = r.LocalModel
	}
	return StewardRunResult{
		Reply:       reply,
		BackendUsed: "local",
		Model:       model,
		DurationMS:  time.Since(start).Milliseconds(),
	}, nil
}

// extractModelReply extracts a clean answer from JSON or plain text CLI stdout.
func extractModelReply(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
		for _, key := range []string{"result", "response", "answer", "text", "content", "output"} {
			if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		if msg, ok := obj["message"].(map[string]any); ok {
			if s, ok := msg["content"].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return trimmed
}

// MockStewardRunner is a fast deterministic streaming runner for tests and visual QA.
type MockStewardRunner struct {
	Delay time.Duration
}

// Run streams a concise grounded reply without invoking external tools.
func (m MockStewardRunner) Run(ctx context.Context, req StewardRunRequest, onChunk func(delta string)) (StewardRunResult, error) {
	start := time.Now()
	backend := NormalizeStewardBackend(req.Backend)
	if backend == "" || backend == "auto" {
		backend = "agy"
	}
	repoNote := ""
	if req.Repo != "" {
		repoNote = fmt.Sprintf(" [repo: %s]", req.Repo)
	}
	chunks := []string{
		fmt.Sprintf("Steward copy (%s%s): ", backend, repoNote),
		fmt.Sprintf("received \"%s\". ", truncateRunes(strings.TrimSpace(req.Message), 120)),
		"Workshop telemetry is live and all pending approvals are tracked in the Triage Deck.",
	}
	var full strings.Builder
	for _, c := range chunks {
		if m.Delay > 0 {
			select {
			case <-ctx.Done():
				return StewardRunResult{}, ctx.Err()
			case <-time.After(m.Delay):
			}
		}
		full.WriteString(c)
		if onChunk != nil {
			onChunk(c)
		}
	}
	return StewardRunResult{
		Reply:       full.String(),
		BackendUsed: backend,
		Model:       "mock-steward-v1",
		DurationMS:  time.Since(start).Milliseconds(),
	}, nil
}

// DefaultPandoLogger appends one compact note line to Pando via `daisugi pando append`.
// It is strictly fail-open with a 5-second timeout.
func DefaultPandoLogger(ctx context.Context, line string) error {
	bin, err := exec.LookPath("daisugi")
	if err != nil {
		return err
	}
	clean := strings.TrimSpace(line)
	if clean == "" {
		return nil
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, bin, "pando", "append", "--store", "work", "--kind", "note", "-")
	configureStewardSubprocess(cmd)
	cmd.Stdin = strings.NewReader(clean + "\n")
	return cmd.Run()
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return string(r[:max-3]) + "..."
}
