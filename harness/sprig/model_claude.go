package sprig

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const claudeBuiltInGuard = "Built-in Claude Code tools (such as Read, Write, Edit, Bash) are disabled in this session; never emit XML <invoke> or <function_calls> blocks. Always use a fenced " + _toolFence + " JSON block to call a tool."

// ClaudeCodeModel backs sprig with `claude -p` — the subscription path openDaisugi
// itself uses (no API key, so it respects the exposure freeze). The prompt rides
// on stdin (injection-safe, unbounded); the subprocess runs in a neutral CWD so
// the host's CLAUDE.md/.git never leaks in; `--allowedTools ""` makes claude a
// raw responder, not its own nested agent. `--output-format json` is the same
// flag src/opendaisugi/claude_code_llm.py's call_claude_p_metered uses. It
// makes the CLI print one JSON envelope (result text plus Claude Code's own
// usage accounting) instead of bare text, so this backend can report real
// token counts. The model speaks sprig's protocol inside that result text:
// one fenced ```sprig-tool JSON block to call a tool, or plain text to finish.
type ClaudeCodeModel struct {
	Binary  string
	Model   string
	Timeout time.Duration
	// Tools is the wall: the tools the prompt offers. Empty offers all four.
	Tools []string
	// NoTools starts claude with every built-in tool off and an empty
	// strict MCP config, and the prompt names no tool (--tools none).
	NoTools bool
	// System, when SystemSet, is the prompt's opening in place of sprig's.
	System    string
	SystemSet bool
	// MCPConfig is the JSON of --mcp-config, passed to claude, which
	// runs the servers; MCPServers are their names. Empty is none.
	MCPConfig  string
	MCPServers []string
	run        func(prompt string) (string, error) // overridable for tests (no live call)
}

// NewClaudeCodeModel returns a model wired to the real `claude -p` subprocess.
func NewClaudeCodeModel() *ClaudeCodeModel {
	m := &ClaudeCodeModel{Binary: "claude", Model: "haiku", Timeout: 120 * time.Second}
	m.run = m.callClaude
	return m
}

// ModelName is the model this backend asks for.
func (m *ClaudeCodeModel) ModelName() string { return m.Model }

func (m *ClaudeCodeModel) Next(history []Message) (Message, error) {
	runner := m.run
	if runner == nil {
		runner = m.callClaude
	}
	tools := m.Tools
	if len(tools) == 0 {
		tools = AllToolNames
	}
	var prompt string
	if m.NoTools {
		prompt = formatPromptWith(history, tools, true, m.System, m.SystemSet)
	} else {
		prompt = formatTextToolPrompt(history, tools, false, m.System, m.SystemSet, nil, claudeBuiltInGuard)
	}
	out, err := runner(prompt)
	if err != nil {
		return Message{}, err
	}
	text, usage, err := parseClaudeCLIEnvelope(out)
	if err != nil {
		return Message{}, err
	}
	msg := parseResponseFor(text, tools, m.NoTools, nil)
	// The model NAME is real: this backend's own configured value, not a
	// guess, same as before. Usage now comes from the CLI's own envelope
	// (see parseClaudeCLIEnvelope), not a hardcoded zero.
	msg.Model = m.Model
	msg.Usage = usage
	return msg, nil
}

// claudeArgs builds the `claude -p` argv, without the prompt (which rides on
// stdin, injection-safe and unbounded). Model can be operator- or
// plan-authored, so it is bound with the --model=<value> form: the value can
// never be reparsed as a separate flag.
func claudeArgs(binary, model string, noTools bool, mcpConfig string, mcpServers []string) []string {
	if binary == "" {
		binary = "claude"
	}
	allowed := ""
	for i, s := range mcpServers {
		if i > 0 {
			allowed += ","
		}
		allowed += "mcp__" + s
	}
	// --no-session-persistence: a sprig call is one shot and never resumes,
	// so it leaves no transcript in ~/.claude/projects. Without it the
	// steward's compactor calls would come back as "past chats" (FM-R-78).
	args := []string{binary, "-p", "--output-format", "json", "--no-session-persistence", "--allowedTools", allowed}
	switch {
	case noTools && mcpConfig == "":
		// Every built-in off, and no MCP server but none: the call is a
		// raw responder that cannot touch a file or a tool.
		args = append(args, "--tools", "", "--strict-mcp-config", "--mcp-config="+emptyMCPConfig)
	case noTools:
		args = append(args, "--tools", "", "--strict-mcp-config", "--mcp-config="+mcpConfig)
	case mcpConfig != "":
		args = append(args, "--tools", "", "--strict-mcp-config", "--mcp-config="+mcpConfig)
	default:
		// sprig's tools ride in the prompt as text, and sprig runs them
		// itself in the worker's folder. With Claude's built-ins left on,
		// the model reaches for its own Bash and Read in the neutral cwd,
		// is refused ("you haven't granted it yet"), and reports a
		// sandbox it never had. Also enforce an empty strict MCP config so
		// ambient user MCP servers never bloat the cold prompt prefix.
		args = append(args, "--tools", "", "--strict-mcp-config", "--mcp-config="+emptyMCPConfig)
	}
	if model != "" {
		args = append(args, "--model="+model)
	}
	return args
}

// callClaude is the proven `claude -p` invocation, mirrored from openDaisugi's
// claude_code_llm.py: prompt on stdin, neutral CWD, --output-format json so
// stdout is one parseable envelope (see parseClaudeCLIEnvelope) rather than
// bare text.
const maxCLIOutputBytes = 32 << 20

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:rem])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

// bindPromptStdin attaches prompt as a finite stdin source for a headless
// child process so it never inherits an open parent stdin pipe waiting for EOF
// and never stalls on pipe buffer limits for large prompts. When prompt is
// empty, cmd.Stdin is nil (Go binds /dev/null). Otherwise it writes prompt to
// an unlinked temporary file rewound to offset 0, falling back to
// strings.NewReader(prompt) if temporary file creation fails.
func bindPromptStdin(cmd *exec.Cmd, prompt string) func() {
	if prompt == "" {
		cmd.Stdin = nil
		return func() {}
	}
	f, err := os.CreateTemp("", "sprig-stdin-*")
	if err != nil {
		cmd.Stdin = strings.NewReader(prompt)
		return func() {}
	}
	_ = os.Remove(f.Name())
	if _, err := io.WriteString(f, prompt); err != nil {
		_ = f.Close()
		cmd.Stdin = strings.NewReader(prompt)
		return func() {}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		cmd.Stdin = strings.NewReader(prompt)
		return func() {}
	}
	cmd.Stdin = f
	return func() { _ = f.Close() }
}

func (m *ClaudeCodeModel) callClaude(prompt string) (string, error) {
	timeout := m.Timeout
	if timeout == 0 {
		timeout = 120 * time.Second
	}
	// SPRIG_CLAUDE_TIMEOUT_S overrides the limit; 0 means no limit.
	if v, ok := os.LookupEnv("SPRIG_CLAUDE_TIMEOUT_S"); ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			timeout = time.Duration(n) * time.Second
		}
	}
	ctx, cancel := context.Background(), context.CancelFunc(func() {})
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	args := claudeArgs(m.Binary, m.Model, m.NoTools, m.MCPConfig, m.MCPServers)
	var (
		stdout = &limitedBuffer{limit: maxCLIOutputBytes}
		stderr = &limitedBuffer{limit: maxCLIOutputBytes}
		runErr error
		done   = make(chan struct{})
	)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		closeStdin := bindPromptStdin(cmd, prompt)
		cmd.Dir = stableNeutralDir() // deterministic empty neutral CWD for warm prefix caching
		// The call is sprig's own model call, never a chat of the owner's: the
		// owner's Pando hooks give it no view and log nothing of it.
		cmd.Env = withEnv(ChildEnv(cmd.Dir), pandoSkip)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setpgid:   true,
			Pdeathsig: syscall.SIGKILL,
		}
		cmd.Cancel = func() error {
			if cmd.Process != nil {
				return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			return nil
		}
		cmd.WaitDelay = 2 * time.Second
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Start(); err != nil {
			closeStdin()
			runErr = err
			return
		}
		closeStdin()
		pgid := cmd.Process.Pid
		toolGroups.Lock()
		toolGroups.ids = append(toolGroups.ids, pgid)
		toolGroups.Unlock()
		runErr = cmd.Wait()
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		forgetToolGroup(pgid)
	}()
	<-done
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("claude -p timed out after %s: %w", timeout, context.DeadlineExceeded)
		}
		return "", fmt.Errorf("claude -p failed (quota/auth/binary): %w", runErr)
	}
	if stdout.truncated {
		return "", fmt.Errorf("claude -p output exceeded %d bytes", maxCLIOutputBytes)
	}
	return strings.TrimSpace(stdout.buf.String()), nil
}

// claudeCLIEnvelope is the JSON object `claude -p --output-format json` prints
// on success: type "result", the turn's final text in Result, whether the
// turn itself ended in an error, and Claude Code's own token accounting. This
// is the same shape src/opendaisugi/claude_code_llm.py's call_claude_p_metered
// reads, and the same fields the "result" line of --output-format stream-json
// carries. See harness/coppice/internal/adapters/claude's wireLine.
type claudeCLIEnvelope struct {
	Type    string `json:"type"`
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	Usage   struct {
		InputTokens              int `json:"input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		OutputTokens             int `json:"output_tokens"`
	} `json:"usage"`
}

// parseClaudeCLIEnvelope reads the CLI's --output-format json stdout: the
// final text (to hand to parseResponse) and its usage, mapped onto sprig's
// four buckets. It requires type "result" so that stdout which is NOT this
// envelope (an old CLI still on plain text, a proxy that strips fields, a
// dropped flag, or any other JSON such as "{}") is caught here as an error,
// instead of silently decoding to empty text and zero usage. is_error is a
// real CLI-reported failure (max turns, a refused turn) that exits 0, so it
// surfaces as an error here rather than being handed to parseResponse as if
// it were a genuine final answer.
func parseClaudeCLIEnvelope(raw string) (string, Usage, error) {
	var env claudeCLIEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil || env.Type != "result" {
		return "", Usage{}, fmt.Errorf("claude -p --output-format json gave an unreadable envelope: %s", truncateRunes(raw, 200))
	}
	if env.IsError {
		return "", Usage{}, fmt.Errorf("claude -p reported is_error: %s", truncateRunes(env.Result, 200))
	}
	usage := Usage{
		Fresh:      env.Usage.InputTokens,
		CacheRead:  env.Usage.CacheReadInputTokens,
		CacheWrite: env.Usage.CacheCreationInputTokens,
		Out:        env.Usage.OutputTokens,
	}
	return strings.TrimSpace(env.Result), usage, nil
}

// emptyMCPConfig is the --mcp-config of a call with no tools.
const emptyMCPConfig = `{"mcpServers":{}}`
