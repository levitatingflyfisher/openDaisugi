package sprig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const opencodeBuiltInGuard = "Built-in OpenCode tools are disabled for this turn; emit sprig-tool blocks only when calling sprig tools."

// OpenCodeModel drives the OpenCode CLI (`opencode run --format json`) with a
// scrubbed environment, deterministic neutral CWD (stableNeutralDir for warm
// KV prompt caches), and an explicit timeout. Tool calls ride as `sprig-tool`
// text blocks and execute in sprig behind the warden.
type OpenCodeModel struct {
	Binary    string
	Model     string
	Timeout   time.Duration
	Tools     []string
	NoTools   bool
	System    string
	SystemSet bool
	Extra     []MCPToolDef

	run func(prompt string) (string, error) // overridable for tests (no live call)
}

// NewOpenCodeModel returns a model wired to the `opencode` CLI subprocess.
func NewOpenCodeModel() *OpenCodeModel {
	m := &OpenCodeModel{
		Binary:  "opencode",
		Model:   os.Getenv("SPRIG_MODEL"),
		Timeout: 120 * time.Second,
	}
	m.run = m.callOpenCode
	return m
}

// ModelName returns the configured model id, or "opencode" when using the CLI's
// own default model.
func (m *OpenCodeModel) ModelName() string {
	if m.Model != "" {
		return m.Model
	}
	return "opencode"
}

func (m *OpenCodeModel) activeWall() []string {
	wall := m.Tools
	if len(wall) == 0 && !m.NoTools {
		wall = AllToolNames
	}
	return wall
}

// opencodeArgs builds the `opencode run` argv without the prompt (which rides
// on stdin so it is injection-safe and unbounded). Model is bound with `=` so
// user/plan values can never be reparsed as flags.
func opencodeArgs(binary, model string) []string {
	if binary == "" {
		binary = "opencode"
	}
	args := []string{binary, "run", "--format", "json"}
	if model != "" {
		args = append(args, "--model="+model)
	}
	return args
}

// opencodeLockedEnv builds a scrubbed subprocess environment for `opencode`
// that sets DAISUGI_PANDO_SKIP=1 and strips OPENCODE_PURE so external plugins
// (including any installed warden plugin) cannot be bypassed.
func opencodeLockedEnv(dir string) []string {
	base := withEnv(ChildEnv(dir), pandoSkip)
	out := make([]string, 0, len(base))
	for _, kv := range base {
		if strings.HasPrefix(kv, "OPENCODE_PURE=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (m *OpenCodeModel) turnTimeout() time.Duration {
	timeout := m.Timeout
	if timeout == 0 {
		timeout = 120 * time.Second
	}
	if v, ok := os.LookupEnv("SPRIG_OPENCODE_TIMEOUT_S"); ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return time.Duration(n) * time.Second
		}
	}
	return timeout
}

func (m *OpenCodeModel) Next(history []Message) (Message, error) {
	runner := m.run
	if runner == nil {
		runner = m.callOpenCode
	}
	wall := m.activeWall()
	prompt := formatTextToolPrompt(history, wall, m.NoTools, m.System, m.SystemSet, m.Extra, opencodeBuiltInGuard)
	out, err := runner(prompt)
	if err != nil {
		return Message{}, err
	}
	text, usage, err := parseOpenCodeOutput(out)
	if err != nil {
		return Message{}, err
	}
	msg := parseResponseFor(text, wall, m.NoTools, m.Extra)
	msg.Model = m.ModelName()
	msg.Usage = usage
	return msg, nil
}

func (m *OpenCodeModel) callOpenCode(prompt string) (string, error) {
	timeout := m.turnTimeout()
	ctx, cancel := context.Background(), context.CancelFunc(func() {})
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	args := opencodeArgs(m.Binary, m.Model)
	var (
		stdout   = &limitedBuffer{limit: maxCLIOutputBytes}
		stderr   = &limitedBuffer{limit: maxCLIOutputBytes}
		runErr   error
		startErr error
		done     = make(chan struct{})
	)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		closeStdin := bindPromptStdin(cmd, prompt)
		cmd.Dir = stableNeutralDir()
		cmd.Env = opencodeLockedEnv(cmd.Dir)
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
			startErr = err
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
	if startErr != nil {
		return "", fmt.Errorf("opencode run failed to start: %w", startErr)
	}
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("opencode timed out after %s", timeout)
		}
		tail := strings.TrimSpace(stderr.buf.String())
		if tail != "" {
			return "", fmt.Errorf("opencode run failed: %s", truncateRunes(tail, 300))
		}
		return "", fmt.Errorf("opencode run failed: %w", runErr)
	}
	if stdout.truncated {
		return "", fmt.Errorf("opencode output exceeded %d bytes", maxCLIOutputBytes)
	}
	return strings.TrimSpace(stdout.buf.String()), nil
}

type opencodeEvent struct {
	Type    string          `json:"type"`
	IsError bool            `json:"is_error"`
	Result  string          `json:"result"`
	Error   json.RawMessage `json:"error"`
	Part    *struct {
		Text   string `json:"text"`
		Tokens *struct {
			Input  int `json:"input"`
			Output int `json:"output"`
			Cache  *struct {
				Read  int `json:"read"`
				Write int `json:"write"`
			} `json:"cache"`
		} `json:"tokens"`
	} `json:"part"`
	Usage *struct {
		InputTokens      int `json:"input_tokens"`
		OutputTokens     int `json:"output_tokens"`
		CacheReadTokens  int `json:"cache_read_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"usage"`
}

// parseOpenCodeOutput parses NDJSON events emitted by `opencode run --format json`
// (text parts + step_finish token usage) or a single JSON result envelope.
// Invalid JSON, error events, or empty text fail closed.
func parseOpenCodeOutput(raw string) (string, Usage, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", Usage{}, errors.New("opencode returned empty output")
	}
	var textParts []string
	var usage Usage
	parsed := 0
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev opencodeEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return "", Usage{}, fmt.Errorf("opencode gave invalid JSON: %s", truncateRunes(line, 200))
		}
		parsed++
		switch ev.Type {
		case "tool_use", "tool_call", "tool_result", "action":
			return "", Usage{}, fmt.Errorf("opencode attempted disallowed built-in tool event %q; failing closed", ev.Type)
		case "error":
			detail := strings.TrimSpace(string(ev.Error))
			if detail == "" {
				detail = ev.Result
			}
			return "", Usage{}, fmt.Errorf("opencode reported error: %s", truncateRunes(detail, 200))
		case "text":
			if ev.Part != nil && ev.Part.Text != "" {
				textParts = append(textParts, ev.Part.Text)
			}
		case "step_finish":
			if ev.Part != nil && ev.Part.Tokens != nil {
				t := ev.Part.Tokens
				usage.Fresh = satAdd(usage.Fresh, t.Input)
				usage.Out = satAdd(usage.Out, t.Output)
				if t.Cache != nil {
					usage.CacheRead = satAdd(usage.CacheRead, t.Cache.Read)
					usage.CacheWrite = satAdd(usage.CacheWrite, t.Cache.Write)
				}
			}
		case "result":
			if ev.IsError {
				return "", Usage{}, fmt.Errorf("opencode reported is_error: %s", truncateRunes(ev.Result, 200))
			}
			if strings.TrimSpace(ev.Result) != "" {
				textParts = append(textParts, ev.Result)
			}
			if ev.Usage != nil {
				usage.Fresh = satAdd(usage.Fresh, ev.Usage.InputTokens)
				usage.Out = satAdd(usage.Out, ev.Usage.OutputTokens)
				usage.CacheRead = satAdd(usage.CacheRead, ev.Usage.CacheReadTokens)
				usage.CacheWrite = satAdd(usage.CacheWrite, ev.Usage.CacheWriteTokens)
			}
		}
	}
	if parsed == 0 {
		return "", Usage{}, errors.New("opencode emitted no JSON events")
	}
	out := strings.TrimSpace(strings.Join(textParts, ""))
	if out == "" {
		return "", Usage{}, errors.New("opencode emitted no assistant text")
	}
	return out, usage, nil
}
