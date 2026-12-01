package cli

import (
	"bufio"
	"bytes"
	"context"
	"daisugi-verify/internal/pandoskip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/allotment"
	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/hermesdb"
	"daisugi-verify/internal/llm"
	"daisugi-verify/pando"
)

// pandoCmd is `daisugi pando`: Pando R2, the conversation memory, over the
// store under the data home (ADR-0023). The verbs live in package pando,
// which opens no socket; this file gives it the data home and the model
// behind tend.
func (e *Env) pandoCmd(args []string) error {
	env := pando.CLIEnv{
		Stdin: e.Stdin, Out: e.Stdout, Err: e.Stderr,
		DataHome: e.dataHome(), Home: e.env["HOME"],
		NewSummarizer:   e.pandoSummarizer,
		NewSummarizerIn: e.pandoSummarizerIn,
		Getenv:          func(k string) string { return e.env[k] },
		HermesSource: func(profile string) (pando.Source, error) {
			return &hermesdb.Source{Root: hermesdb.Root(e.env["HERMES_HOME"], e.env["HOME"]), Profile: profile}, nil
		},
	}
	if code := pando.Run(args, env); code != 0 {
		return exit(code)
	}
	return nil
}

// pandoSummarizer is the model behind `tend` and `import`. An empty profile
// uses default_profile from config.yaml when set, else the built-in default
// (claude -p, haiku). Any configured agent profile dispatches cleanly by wire:
// CLI wires (claude-code, agy, opencode) run their CLI in a private empty directory with
// tools disabled, and HTTP wires (openai, anthropic) call the model over HTTP.
func (e *Env) pandoSummarizer(profile string) (pando.Summarizer, error) {
	return e.pandoSummarizerIn(e.dataHome(), profile)
}

func (e *Env) pandoSummarizerIn(dataDir, profile string) (pando.Summarizer, error) {
	cfgHome := e.dataHome()
	if dataDir != "" {
		if _, err := os.Stat(dataDir + "/config.yaml"); err == nil {
			cfgHome = dataDir
		}
	}
	m := &pando.ModelSummarizer{Timeout: pando.CompactTimeout}
	if profile == "" || profile == agentprof.Default {
		if dp := agentprof.ConfiguredDefault(cfgHome); dp != "" && dp != agentprof.Default {
			profile = dp
		} else {
			m.Call = func(ctx context.Context, system, prompt string) (string, pando.CallUsage, error) {
				return e.claudeCall(ctx, "haiku", system, prompt, m.Timeout)
			}
			m.Setup = fmt.Sprintf("profile default: Claude Code (claude -p), model haiku, paid, wall time %s", m.Timeout)
			return m, nil
		}
	}
	profiles := agentprof.Resolve(agentprof.ConfiguredTable(cfgHome), e.lookup)
	p, why := profiles.Lookup(&profile)
	if p == nil {
		return nil, errors.New(why)
	}
	model, base, key := "", "", ""
	if p.Model != nil {
		model = *p.Model
	}
	if p.BaseURL != nil {
		base = *p.BaseURL
	}
	if p.Key != nil {
		key = *p.Key
	}
	if p.TimeoutS != nil {
		m.Timeout = time.Duration(*p.TimeoutS) * time.Second
	}
	switch p.Wire {
	case "claude-code":
		if model == "" {
			model = "haiku"
		}
		m.Setup = cliSummarySetup(profile, p.Wire, model, m.Timeout)
		m.Call = func(ctx context.Context, system, prompt string) (string, pando.CallUsage, error) {
			return e.claudeCall(ctx, model, system, prompt, m.Timeout)
		}
		return m, nil
	case "agy":
		m.Setup = cliSummarySetup(profile, p.Wire, model, m.Timeout)
		m.Call = func(ctx context.Context, system, prompt string) (string, pando.CallUsage, error) {
			return e.agyCall(ctx, model, system, prompt, m.Timeout)
		}
		return m, nil
	}
	wireModel := llm.QualifyModel(p.Wire, model)
	cfg, cfgErr := e.allotmentConfig()
	onCard := cfgErr == nil && cfg.Mode != allotment.ModeOff && allotment.SameEndpoint(base, cfg.Endpoint)
	// A local model is free (the owner's ruling): its call names no
	// max_tokens, so thinking is never cut off, and wall time bounds it
	// instead. A profile's own max_tokens still holds. A paid profile keeps
	// the cap and the HTTP client's own limit.
	local := onCard || loopbackLocal(wireModel, base) || isLocalModel(wireModel, base, e.dataHome())
	maxTokens := pando.DefaultMaxTokens
	if local {
		maxTokens = -1
	}
	if p.MaxTokens != nil {
		maxTokens = *p.MaxTokens
	}
	opts := llm.BodyOpts{MaxTokens: maxTokens}
	if p.Thinking != nil {
		opts = thinkingOpts(*p.Thinking, p.Wire, maxTokens)
	}
	// timeout_s caps the call; the HTTP client waits at least that long.
	httpTimeout := llm.Timeout(e.lookup)
	if local && p.TimeoutS == nil {
		m.Timeout = pando.LocalCallTimeout
	}
	if local {
		// The wall bound ends the call; the client waits a little longer so
		// the bound, not the client, is what stops it.
		httpTimeout = m.Timeout.Seconds() + 5
	} else if p.TimeoutS != nil {
		httpTimeout = max(httpTimeout, float64(*p.TimeoutS))
	}
	m.Setup = summarySetup(profile, p.Wire, base, model, local, opts.MaxTokens, p.Thinking, m.Timeout)
	client := e.llmClient()
	// A profile on this machine's model server is a scavenger on the
	// card. The holder names this process, and replaces the client's
	// lead lease: one call must not claim twice.
	if onCard {
		if w, werr := llm.ResolveWire(wireModel, base, key, e.lookup); werr == nil {
			l := allotment.NewLeaser(e.allotmentClient(cfg, "pando"), allotment.Scavenger, fmt.Sprintf("pando-%d", os.Getpid()))
			e.leasers = append(e.leasers, l)
			client.Leaser = l
			m.Gate = func(ctx context.Context) bool { return l.Gate(ctx, w.Model) }
			m.Wait = func(ctx context.Context) bool { return l.WaitGate(ctx, w.Model) }
			m.Release = func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				l.Close(ctx)
			}
		}
	}
	m.Call = func(ctx context.Context, system, prompt string) (string, pando.CallUsage, error) {
		msgs := []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: prompt}}
		reply, err := client.CompleteCtx(ctx, wireModel, base, key, msgs, opts, httpTimeout)
		if err != nil {
			var le *llm.Error
			if errors.As(err, &le) {
				return "", pando.CallUsage{}, &pando.CallError{Msg: le.Msg, Detail: le.Msg, Ran: true}
			}
			return "", pando.CallUsage{}, err
		}
		// A reply with no text that stopped for length spent all its tokens
		// on reasoning. It is a call that gave no line: the compactor counts
		// it as a fallback. A separate reasoning field is never read.
		u := pando.CallUsage{Stop: reply.Stop}
		if reply.InputTokens != nil {
			u.Input = int(*reply.InputTokens)
		}
		if reply.OutputTokens != nil {
			u.Output = int(*reply.OutputTokens)
		}
		if strings.TrimSpace(reply.Text) == "" && reply.Cut {
			u.Stop = "length"
			return "", u, nil
		}
		return reply.Text, u, nil
	}
	return m, nil
}

// cliSummarySetup is the resolved setup line for a CLI wire profile.
func cliSummarySetup(profile, wire, model string, wall time.Duration) string {
	if model == "" {
		model = "default"
	}
	return fmt.Sprintf("profile %s: wire %s, model %s, paid, wall time %s", profile, wire, model, wall)
}

// summarySetup is the one line that names a summary profile's resolved
// settings, with no key: what Pando will send.
func summarySetup(profile, wire, base, model string, local bool, maxTokens int, thinking *string, wall time.Duration) string {
	or := func(s, d string) string {
		if s == "" {
			return d
		}
		return s
	}
	if u, err := url.Parse(base); err == nil && u.User != nil {
		u.User = nil
		base = u.String()
	}
	where := "paid"
	if local {
		where = "local"
	}
	mt := "none sent"
	if maxTokens >= 0 {
		mt = strconv.Itoa(maxTokens)
	}
	th := "unset (the server's default)"
	if thinking != nil {
		th = *thinking
	}
	return fmt.Sprintf("profile %s: wire %s, base URL %s, model %s, %s, max_tokens %s, thinking %s, wall time %s",
		profile, or(wire, "-"), or(base, "-"), or(model, "-"), where, mt, th, wall)
}

// claudeCall asks Claude Code for one answer: `claude -p` in an empty dir,
// no tools, no saved session.
func (e *Env) claudeCall(ctx context.Context, model, system, prompt string, timeout time.Duration) (string, pando.CallUsage, error) {
	bin, err := lookPath("claude", e.env["PATH"])
	if err != nil {
		return "", pando.CallUsage{}, errors.New("tend needs Claude Code (claude) on PATH, or --profile NAME of an agent profile")
	}
	dir, err := os.MkdirTemp("", "pando-tend-")
	if err != nil {
		return "", pando.CallUsage{}, err
	}
	defer os.RemoveAll(dir)
	if timeout <= 0 {
		timeout = pando.CompactTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, 2*timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "-p", "--model", model, "--tools", "", "--no-session-persistence",
		"--system-prompt", system)
	cmd.Dir = dir
	cmd.Env = pandoskip.Environ(e.Environ)
	cmd.Stdin = strings.NewReader(prompt)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return "", pando.CallUsage{}, &pando.CallError{Msg: fmt.Sprintf("claude -p failed after %s: %v", time.Since(start).Round(time.Second), err),
			Detail: msg, Stderr: msg, Ran: true}
	}
	return strings.TrimSpace(out.String()), pando.CallUsage{}, nil
}

const pandoAgySettings = `{"disableAllHooks":true,"permissions":{"deny":["*"]}}`

const pandoAgyMaxLineBytes = 16 << 20

// agyCall asks Antigravity CLI (`agy`) for one summary answer over its
// stream-json wire in a private empty directory with hooks and tools locked
// down. Any built-in tool event or denied action fails closed.
func (e *Env) agyCall(ctx context.Context, model, system, prompt string, timeout time.Duration) (string, pando.CallUsage, error) {
	bin, err := lookPath("agy", e.env["PATH"])
	if err != nil {
		return "", pando.CallUsage{}, errors.New("tend needs agy on PATH for wire agy")
	}
	dir, err := os.MkdirTemp("", "pando-tend-")
	if err != nil {
		return "", pando.CallUsage{}, err
	}
	defer os.RemoveAll(dir)
	if timeout <= 0 {
		timeout = pando.CompactTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, 2*timeout)
	defer cancel()
	args := []string{
		"--mode", "plan",
		"--disable-slash-commands",
		"--settings=" + pandoAgySettings,
		"--input-format", "stream-json",
		"--output-format", "stream-json",
	}
	if model != "" {
		args = append(args, "--model="+model)
	}
	content := prompt
	if strings.TrimSpace(system) != "" {
		content = system + "\n\n" + prompt
	}
	reqLine, err := json.Marshal(map[string]any{
		"event": "user",
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	})
	if err != nil {
		return "", pando.CallUsage{}, err
	}
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = pandoskip.Environ(e.Environ)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.Stdin = bytes.NewReader(append(reqLine, '\n'))
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", pando.CallUsage{}, err
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return "", pando.CallUsage{}, fmt.Errorf("cannot start agy: %w", err)
	}
	text, usage, parseErr := readPandoAgyStream(stdoutPipe)
	waitErr := cmd.Wait()
	if parseErr != nil {
		if cctx.Err() != nil {
			return "", pando.CallUsage{}, &pando.CallError{
				Msg: fmt.Sprintf("agy timed out after %s", time.Since(start).Round(time.Second)),
				Ran: false,
			}
		}
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return "", pando.CallUsage{}, &pando.CallError{
			Msg:    fmt.Sprintf("agy failed after %s: %v", time.Since(start).Round(time.Second), parseErr),
			Detail: msg,
			Stderr: msg,
			Ran:    true,
		}
	}
	if waitErr != nil && text == "" {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return "", pando.CallUsage{}, &pando.CallError{
			Msg:    fmt.Sprintf("agy failed after %s: %v", time.Since(start).Round(time.Second), waitErr),
			Detail: msg,
			Stderr: msg,
			Ran:    true,
		}
	}
	return text, usage, nil
}

func readPandoAgyStream(r io.Reader) (string, pando.CallUsage, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, rerr := readBoundedLine(br, pandoAgyMaxLineBytes)
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var ev struct {
				Event    string `json:"event"`
				StepType string `json:"step_type"`
				// agy 1.1 nests a step's type and tool under step_update:
				// {"event":"step_update","step_update":{"step_type":"tool",...}}.
				StepUpdate *struct {
					StepType string `json:"step_type"`
					ToolName string `json:"tool_name"`
				} `json:"step_update"`
				Error  json.RawMessage `json:"error"`
				Result *struct {
					Status         string `json:"status"`
					Response       string `json:"response"`
					Error          string `json:"error"`
					FinishedReason string `json:"finished_reason"`
					DeniedActions  []any  `json:"denied_actions"`
					Usage          *struct {
						InputTokens  int `json:"input_tokens"`
						OutputTokens int `json:"output_tokens"`
					} `json:"usage"`
				} `json:"result"`
			}
			if err := json.Unmarshal(trimmed, &ev); err != nil {
				return "", pando.CallUsage{}, errors.New("agy stream-json gave invalid JSON")
			}
			switch ev.Event {
			case "error":
				return "", pando.CallUsage{}, fmt.Errorf("agy stream error: %s", strings.TrimSpace(string(ev.Error)))
			case "tool_call", "tool_use", "tool_result", "action", "denied_action":
				return "", pando.CallUsage{}, fmt.Errorf("agy emitted disallowed event %q", ev.Event)
			case "step_update":
				stepType := ev.StepType
				if ev.StepUpdate != nil {
					if ev.StepUpdate.ToolName != "" {
						return "", pando.CallUsage{}, fmt.Errorf("agy emitted a step with tool %q", ev.StepUpdate.ToolName)
					}
					if ev.StepUpdate.StepType != "" {
						stepType = ev.StepUpdate.StepType
					}
				}
				st := strings.ToLower(stepType)
				if strings.Contains(st, "tool") || strings.Contains(st, "command") || strings.Contains(st, "action") {
					return "", pando.CallUsage{}, fmt.Errorf("agy emitted disallowed step_type %q", stepType)
				}
			case "user", "assistant":
				// The prompt echoed back, and the reply's text: read as
				// nothing, as before.
			default:
				// Only the kinds above are known to carry no action. A new
				// kind may be a new tool event, so it fails the call closed.
				return "", pando.CallUsage{}, fmt.Errorf("agy emitted unknown event %q", ev.Event)
			case "result":
				if ev.Result == nil {
					return "", pando.CallUsage{}, errors.New("agy stream-json result event held no result")
				}
				if len(ev.Result.DeniedActions) > 0 {
					return "", pando.CallUsage{}, errors.New("agy attempted a disabled built-in tool")
				}
				if ev.Result.FinishedReason != "" {
					return "", pando.CallUsage{}, fmt.Errorf("agy ended early (%s)", ev.Result.FinishedReason)
				}
				if ev.Result.Status != "SUCCESS" {
					return "", pando.CallUsage{}, fmt.Errorf("agy reported %s: %s", ev.Result.Status, ev.Result.Error)
				}
				u := pando.CallUsage{Stop: "stop"}
				if ev.Result.Usage != nil {
					u.Input = ev.Result.Usage.InputTokens
					u.Output = ev.Result.Usage.OutputTokens
				}
				return strings.TrimSpace(ev.Result.Response), u, nil
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return "", pando.CallUsage{}, errors.New("agy exited before returning a result")
			}
			return "", pando.CallUsage{}, rerr
		}
	}
}

func readBoundedLine(br *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > limit {
			return nil, fmt.Errorf("agy output line exceeded %d bytes", limit)
		}
		buf = append(buf, frag...)
		if err == bufio.ErrBufferFull {
			continue
		}
		return buf, err
	}
}

// thinkingOpts is the request options for a profile's thinking value. On
// the openai wire it is reasoning_effort (off is "none"). On the anthropic
// wire off sends nothing and the others turn on extended thinking with a
// token budget; max_tokens grows by the budget so the summary keeps the
// tokens the profile gave it.
func thinkingOpts(level, wire string, maxTokens int) llm.BodyOpts {
	o := llm.BodyOpts{MaxTokens: maxTokens}
	if wire == "anthropic" {
		if b := ThinkingBudgets[level]; b > 0 {
			o.ThinkingBudget = b
			o.MaxTokens = maxTokens + b
		}
		return o
	}
	if level == "off" {
		level = "none"
	}
	o.ReasoningEffort = level
	return o
}

// ThinkingBudgets are the extended-thinking token budgets of the
// anthropic wire (the Messages API needs at least 1024).
var ThinkingBudgets = map[string]int{"low": 1024, "medium": 4096, "high": 16000}
