package sprig

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"daisugi-verify/pando"
)

const agyBuiltInGuard = "Built-in harness tools (such as read_file, write_file, edit_file and run_command) are disabled in this session; never call them."

// agyLockedSettings is passed to `agy --settings=...`: every action of agy's
// own tools is denied for the child session only (never saved to disk). The
// rules use the documented action(target) form, because agy 1.1 ignores a
// rule it cannot parse without a word: under a bare "*" it read a file and
// gave its text back (1 Dec 2026). It names no other key, since agy exits on
// a setting it does not know ("disableAllHooks" did that).
// https://antigravity.google/docs/permissions.md
const agyLockedSettings = `{"permissions":{"deny":["read_file(*)","write_file(*)","read_url(*)","execute_url(*)","command(*)","mcp(*)"]}}`

// maxAgyLineBytes bounds any single NDJSON stdout line from agy so an
// unbounded line cannot exhaust memory.
const maxAgyLineBytes = 16 << 20

// AgyModel drives Antigravity CLI (`agy`) over its persistent `--input-format
// stream-json --output-format stream-json` wire. One child process stays open
// for the whole sprig run so later tool turns send only the new tool results
// instead of resending the full Pando view and session history on every step.
//
// `agy` runs in a deterministic private 0700 neutral
// directory (stableNeutralDir) with locked-down session `--settings` so KV
// prompt caches stay warm across sessions. Any built-in tool stream event or
// non-empty `denied_actions` fails closed immediately; every real tool call
// rides as a `sprig-tool` block and executes in sprig behind the warden.
type AgyModel struct {
	Binary    string
	Model     string
	Timeout   time.Duration
	Tools     []string
	NoTools   bool
	System    string
	SystemSet bool
	Extra     []MCPToolDef

	mu       sync.Mutex
	sess     *agySession
	sentMsgs []Message
}

// NewAgyModel returns a model wired to `agy` over stream-json.
func NewAgyModel() *AgyModel {
	return &AgyModel{
		Binary:  "agy",
		Model:   os.Getenv("SPRIG_MODEL"),
		Timeout: 300 * time.Second,
	}
}

// ModelName returns the configured model id, or "agy" when using agy's own
// default model.
func (m *AgyModel) ModelName() string {
	if m.Model != "" {
		return m.Model
	}
	return "agy"
}

// Close shuts down the open agy child process, if any.
func (m *AgyModel) Close() error {
	m.mu.Lock()
	sess := m.sess
	m.sess = nil
	m.sentMsgs = nil
	m.mu.Unlock()
	if sess != nil {
		sess.closeGraceful()
	}
	return nil
}

// agyArgs builds the `agy` argv. When model is empty, --model is omitted so
// agy uses its configured default rather than rejecting an empty model string.
func agyArgs(binary, model string) []string {
	if binary == "" {
		binary = "agy"
	}
	args := []string{
		binary,
		"--disable-slash-commands",
		"--settings=" + agyLockedSettings,
		"--input-format", "stream-json",
		"--output-format", "stream-json",
	}
	if model != "" {
		args = append(args, "--model="+model)
	}
	return args
}

func (m *AgyModel) turnTimeout() time.Duration {
	timeout := m.Timeout
	if timeout == 0 {
		timeout = 300 * time.Second
	}
	for _, envName := range []string{"SPRIG_AGY_TIMEOUT_S", "SPRIG_CLAUDE_TIMEOUT_S"} {
		if v, ok := os.LookupEnv(envName); ok {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				return time.Duration(n) * time.Second
			}
		}
	}
	return timeout
}

func (m *AgyModel) activeWall() []string {
	wall := m.Tools
	if len(wall) == 0 && !m.NoTools {
		wall = AllToolNames
	}
	return wall
}

func (m *AgyModel) Next(history []Message) (Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var prompt string
	if m.sess != nil && len(history) > len(m.sentMsgs) && messagesMatchPrefix(history[:len(m.sentMsgs)], m.sentMsgs) {
		prompt = formatAgyFollowUp(history[len(m.sentMsgs):])
	} else {
		if m.sess != nil {
			m.sess.closeGraceful()
			m.sess = nil
			m.sentMsgs = nil
		}
		prompt = m.openingPrompt(history)
		// The opening request starts agy's conversation. It is listed for
		// Pando's agy source before agy can log it, so the conversation
		// (and every follow-up in it) never enters the owner's memory.
		if err := markAgyRequest(prompt); err != nil {
			return Message{}, err
		}
		sess, err := startAgySession(m.Binary, m.Model)
		if err != nil {
			return Message{}, err
		}
		m.sess = sess
	}

	res, err := m.sess.runTurn(prompt, m.turnTimeout())
	if err != nil {
		m.sess.closeKill()
		m.sess = nil
		m.sentMsgs = nil
		return Message{}, err
	}

	msg := parseResponseFor(res.Response, m.activeWall(), m.NoTools, m.Extra)
	msg.Model = m.ModelName()
	msg.Usage = agyToUsage(res.Usage)
	m.sentMsgs = append(cloneMessages(history), msg)
	return msg, nil
}

func (m *AgyModel) openingPrompt(history []Message) string {
	return formatTextToolPrompt(history, m.activeWall(), m.NoTools, m.System, m.SystemSet, m.Extra, agyBuiltInGuard)
}

func formatAgyFollowUp(delta []Message) string {
	var b strings.Builder
	writeHistoryLines(&b, delta)
	b.WriteString("\nYour reply:")
	return b.String()
}

func cloneMessages(in []Message) []Message {
	out := make([]Message, len(in))
	for i, m := range in {
		c := m
		if len(m.Calls) > 0 {
			c.Calls = append([]ToolCall(nil), m.Calls...)
		}
		out[i] = c
	}
	return out
}

func messagesMatchPrefix(a, b []Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Role != b[i].Role || a[i].Text != b[i].Text || len(a[i].Calls) != len(b[i].Calls) {
			return false
		}
		for j := range a[i].Calls {
			if a[i].Calls[j].Name != b[i].Calls[j].Name {
				return false
			}
		}
	}
	return true
}

// tailBuf keeps at most max bytes of stderr so an early crash can report why
// without unbounded memory growth over a long session.
type tailBuf struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (tb *tailBuf) Write(p []byte) (int, error) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	tb.buf = append(tb.buf, p...)
	if len(tb.buf) > tb.max {
		tb.buf = append([]byte(nil), tb.buf[len(tb.buf)-tb.max:]...)
	}
	return len(p), nil
}

func (tb *tailBuf) String() string {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return strings.TrimSpace(string(tb.buf))
}

type agySession struct {
	cmd       *exec.Cmd
	workDir   string
	pgid      int
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	stderr    *tailBuf
	done      chan struct{}
	closeOnce sync.Once
}

func stripAgySessionEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "ANTIGRAVITY_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func startAgySession(binary, model string) (*agySession, error) {
	workDir := stableNeutralDir()
	args := agyArgs(binary, model)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = workDir
	cmd.Env = withEnv(stripAgySessionEnv(ChildEnv(cmd.Dir)), pandoSkip)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	errBuf := &tailBuf{max: 8 << 10}
	cmd.Stderr = errBuf
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}

	type startRes struct {
		pgid int
		err  error
	}
	started := make(chan startRes, 1)
	done := make(chan struct{})

	// Start and Wait on the SAME OS-locked goroutine so Linux's thread-scoped
	// Pdeathsig stays tied to the exact OS thread that forked the child, and
	// the caller goroutine is never left thread-locked.
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := cmd.Start(); err != nil {
			started <- startRes{err: err}
			return
		}
		pgid := cmd.Process.Pid
		toolGroups.Lock()
		toolGroups.ids = append(toolGroups.ids, pgid)
		toolGroups.Unlock()
		started <- startRes{pgid: pgid}
		_ = cmd.Wait()
		forgetToolGroup(pgid)
		close(done)
	}()

	res := <-started
	if res.err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("cannot start agy: %w", res.err)
	}

	return &agySession{
		cmd:     cmd,
		workDir: workDir,
		pgid:    res.pgid,
		stdin:   stdin,
		stdout:  bufio.NewReaderSize(stdoutPipe, 64<<10),
		stderr:  errBuf,
		done:    done,
	}, nil
}

func (s *agySession) closeGraceful() {
	s.closeOnce.Do(func() {
		_ = s.stdin.Close()
		select {
		case <-s.done:
		case <-time.After(300 * time.Millisecond):
			_ = syscall.Kill(-s.pgid, syscall.SIGKILL)
			<-s.done
		}
		forgetToolGroup(s.pgid)
	})
}

func (s *agySession) closeKill() {
	s.closeOnce.Do(func() {
		_ = s.stdin.Close()
		_ = syscall.Kill(-s.pgid, syscall.SIGKILL)
		<-s.done
		forgetToolGroup(s.pgid)
	})
}

type agyStreamEvent struct {
	Event string `json:"event"`
	// StepUpdate is where agy puts a step's type and tool (agy 1.1:
	// {"event":"step_update","step_update":{"step_type":"tool",...}}).
	StepUpdate *struct {
		StepType string `json:"step_type"`
		ToolName string `json:"tool_name"`
	} `json:"step_update"`
	Result *agyTurnResult  `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type agyTurnResult struct {
	ConversationID string    `json:"conversation_id"`
	Status         string    `json:"status"`
	Response       string    `json:"response"`
	Error          string    `json:"error"`
	FinishedReason string    `json:"finished_reason"`
	DeniedActions  []any     `json:"denied_actions"`
	Usage          *agyUsage `json:"usage"`
}

type agyUsage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	ThinkingTokens   int `json:"thinking_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func agyToUsage(u *agyUsage) Usage {
	if u == nil {
		return Usage{}
	}
	return Usage{
		Fresh:      u.InputTokens,
		CacheRead:  u.CacheReadTokens,
		CacheWrite: u.CacheWriteTokens,
		Out:        u.OutputTokens,
	}
}

func isDisallowedAgyStepType(stepType string) bool {
	s := strings.ToLower(strings.TrimSpace(stepType))
	if s == "" || s == "thinking" || s == "text" || s == "message" || s == "response" {
		return false
	}
	return strings.Contains(s, "tool") || strings.Contains(s, "command") || strings.Contains(s, "action")
}

func readAgyLine(br *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > limit {
			return nil, fmt.Errorf("agy stdout line exceeded %d bytes", limit)
		}
		buf = append(buf, frag...)
		if err == bufio.ErrBufferFull {
			continue
		}
		return buf, err
	}
}

func (s *agySession) runTurn(prompt string, timeout time.Duration) (*agyTurnResult, error) {
	req := map[string]any{
		"event": "user",
		"message": map[string]any{
			"role":    "user",
			"content": prompt,
		},
	}
	line, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var timedOut atomic.Bool
	var timer *time.Timer
	if timeout > 0 {
		timer = time.AfterFunc(timeout, func() {
			timedOut.Store(true)
			s.closeKill()
		})
		defer func() {
			if timer.Stop() {
				timedOut.Store(false)
			}
		}()
	}

	if _, err := s.stdin.Write(append(line, '\n')); err != nil {
		if timedOut.Load() {
			return nil, fmt.Errorf("agy timed out after %s", timeout)
		}
		return nil, s.wrapIOErr("cannot write to agy stdin", err)
	}

	for {
		raw, rerr := readAgyLine(s.stdout, maxAgyLineBytes)
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 {
			var ev agyStreamEvent
			if err := json.Unmarshal(trimmed, &ev); err != nil {
				return nil, fmt.Errorf("agy stream-json gave invalid JSON: %s", truncateRunes(string(trimmed), 200))
			}
			switch ev.Event {
			case "error":
				return nil, fmt.Errorf("agy stream error: %s", truncateRunes(strings.TrimSpace(string(ev.Error)), 200))
			case "tool_call", "tool_use", "tool_result", "action", "denied_action":
				return nil, fmt.Errorf("agy emitted disallowed built-in tool event %q", ev.Event)
			case "step_update":
				if su := ev.StepUpdate; su != nil && (su.ToolName != "" || isDisallowedAgyStepType(su.StepType)) {
					return nil, fmt.Errorf("agy emitted disallowed built-in tool step %q (%s)", su.StepType, su.ToolName)
				}
			case "result":
				if ev.Result == nil {
					return nil, errors.New("agy stream-json result event held no result")
				}
				if len(ev.Result.DeniedActions) > 0 {
					return nil, errors.New("agy called a disabled built-in tool instead of emitting a sprig-tool block")
				}
				if ev.Result.FinishedReason != "" {
					detail := ev.Result.Error
					if detail == "" {
						detail = s.stderr.String()
					}
					if detail != "" {
						return nil, fmt.Errorf("agy ended early (%s): %s", ev.Result.FinishedReason, truncateRunes(detail, 200))
					}
					return nil, fmt.Errorf("agy ended early (%s)", ev.Result.FinishedReason)
				}
				if ev.Result.Status != "SUCCESS" {
					detail := ev.Result.Error
					if detail == "" {
						detail = s.stderr.String()
					}
					return nil, fmt.Errorf("agy reported %s: %s", ev.Result.Status, truncateRunes(detail, 200))
				}
				return ev.Result, nil
			}
		}
		if rerr != nil {
			if timedOut.Load() {
				return nil, fmt.Errorf("agy timed out after %s", timeout)
			}
			return nil, s.wrapIOErr("agy exited before returning a result", rerr)
		}
	}
}

func (s *agySession) wrapIOErr(prefix string, err error) error {
	if tail := s.stderr.String(); tail != "" {
		return fmt.Errorf("%s: %s", prefix, truncateRunes(tail, 300))
	}
	if errors.Is(err, io.EOF) {
		return errors.New(prefix)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

// markAgyRequest lists one request in the agy brain's skip file
// (pando.AgyMarkFile): its key only, never its words.
func markAgyRequest(request string) error {
	home, _ := os.UserHomeDir()
	brain := pando.AgyBrainDir(home, os.Getenv)
	if brain == "" {
		return errors.New("agy: no home directory for the agy brain's skip file")
	}
	if err := os.MkdirAll(brain, 0o700); err != nil {
		return fmt.Errorf("agy: cannot make the agy brain directory: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(brain, pando.AgyMarkFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("agy: cannot list the request for Pando: %w", err)
	}
	if _, err := f.WriteString(pando.AgyRequestKey(request) + "\n"); err != nil {
		_ = f.Close()
		return fmt.Errorf("agy: cannot list the request for Pando: %w", err)
	}
	return f.Close()
}
