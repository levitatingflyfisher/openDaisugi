package sprig

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const defaultHookTimeoutMS = 5000

// HookSpec defines a single deterministic pre_tool or post_tool hook command.
// Compatible with skills/daisugi-swarm/hooks.json, skills/daisugi-kaggle/hooks.json,
// and flat top-level pre_tool/post_tool hook configs.
type HookSpec struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	MatchTools   []string        `json:"match_tools"`
	Tools        []string        `json:"tools"`
	CommandRaw   json.RawMessage `json:"command"`
	TimeoutMS    int             `json:"timeout_ms"`
	DenyExitCode int             `json:"deny_exit_code"`
	FailOpen     bool            `json:"fail_open"`

	argv []string
}

// HookReceipt records the deterministic outcome of one executed hook.
type HookReceipt struct {
	Phase     string  `json:"phase"` // "pre_tool" | "post_tool"
	HookID    string  `json:"hook_id"`
	ToolName  string  `json:"tool_name"`
	CallID    string  `json:"call_id,omitempty"`
	Allow     bool    `json:"allow"`
	ExitCode  int     `json:"exit_code"`
	Reason    string  `json:"reason,omitempty"`
	LatencyMS float64 `json:"latency_ms"`
}

// HooksRunner executes deterministic pre_tool and post_tool hooks in scrubbed,
// process-group-isolated subprocesses with fail-closed defaults.
type HooksRunner struct {
	Name       string
	FailClosed bool
	PreTool    []HookSpec
	PostTool   []HookSpec

	// dir is the folder a hook runs in: the hooks file's own, so that a
	// relative path in its command names the file shipped beside it. The
	// folder sprig works in may be a cloned repo, and a hook runs outside
	// the warden, so a file there must never be one. The call's folder is
	// "cwd" in the JSON on the hook's stdin.
	dir string
}

type hooksFilePayload struct {
	Version    int    `json:"version"`
	Name       string `json:"name"`
	FailClosed *bool  `json:"fail_closed"`
	Hooks      *struct {
		PreTool  []HookSpec `json:"pre_tool"`
		PostTool []HookSpec `json:"post_tool"`
	} `json:"hooks"`
	PreTool  []HookSpec `json:"pre_tool"`
	PostTool []HookSpec `json:"post_tool"`
}

// LoadHooksConfig loads a --hooks-config JSON file (or inline JSON object) and
// validates every hook command fail-closed. Its hooks run in the file's own
// folder; those of inline JSON run in /, so they need absolute paths.
func LoadHooksConfig(pathOrJSON string) (*HooksRunner, error) {
	trimmed := strings.TrimSpace(pathOrJSON)
	if trimmed == "" {
		return nil, errors.New("--hooks-config path is empty")
	}
	if strings.HasPrefix(trimmed, "{") {
		return ParseHooksConfig([]byte(trimmed), "/")
	}
	path, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("cannot read --hooks-config %q: %w", trimmed, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read --hooks-config %q: %w", trimmed, err)
	}
	return ParseHooksConfig(raw, filepath.Dir(path))
}

// ParseHooksConfig parses a hooks.json document into a validated HooksRunner
// whose hooks run in dir, an absolute folder.
func ParseHooksConfig(raw []byte, dir string) (*HooksRunner, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("the hooks folder %q is not absolute", dir)
	}
	var cfg hooksFilePayload
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("invalid hooks config JSON: %w", err)
	}
	failClosed := true
	if cfg.FailClosed != nil {
		failClosed = *cfg.FailClosed
	}
	var pre, post []HookSpec
	if cfg.Hooks != nil {
		pre = append(pre, cfg.Hooks.PreTool...)
		post = append(post, cfg.Hooks.PostTool...)
	}
	pre = append(pre, cfg.PreTool...)
	post = append(post, cfg.PostTool...)

	for i := range pre {
		if err := normalizeHookSpec(&pre[i], "pre_tool", i); err != nil {
			return nil, err
		}
	}
	for i := range post {
		if err := normalizeHookSpec(&post[i], "post_tool", i); err != nil {
			return nil, err
		}
	}
	return &HooksRunner{
		Name:       cfg.Name,
		FailClosed: failClosed,
		PreTool:    pre,
		PostTool:   post,
		dir:        dir,
	}, nil
}

func normalizeHookSpec(h *HookSpec, phase string, idx int) error {
	if strings.TrimSpace(h.ID) == "" {
		if strings.TrimSpace(h.Name) != "" {
			h.ID = strings.TrimSpace(h.Name)
		} else {
			h.ID = fmt.Sprintf("%s_%d", phase, idx+1)
		}
	}
	if len(h.MatchTools) == 0 && len(h.Tools) > 0 {
		h.MatchTools = h.Tools
	}
	if h.TimeoutMS <= 0 {
		h.TimeoutMS = defaultHookTimeoutMS
	}
	raw := bytes.TrimSpace(h.CommandRaw)
	if len(raw) == 0 {
		return fmt.Errorf("hook %q (%s) missing command", h.ID, phase)
	}
	switch raw[0] {
	case '[':
		var argv []string
		if err := json.Unmarshal(raw, &argv); err != nil {
			return fmt.Errorf("hook %q (%s) invalid command array: %w", h.ID, phase, err)
		}
		if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
			return fmt.Errorf("hook %q (%s) has empty command", h.ID, phase)
		}
		h.argv = argv
	case '"':
		var shellCmd string
		if err := json.Unmarshal(raw, &shellCmd); err != nil {
			return fmt.Errorf("hook %q (%s) invalid command string: %w", h.ID, phase, err)
		}
		if strings.TrimSpace(shellCmd) == "" {
			return fmt.Errorf("hook %q (%s) has empty command", h.ID, phase)
		}
		h.argv = []string{"sh", "-c", shellCmd}
	default:
		return fmt.Errorf("hook %q (%s) command must be an argv array or shell string", h.ID, phase)
	}
	return nil
}

func (h HookSpec) matchesTool(name string) bool {
	if len(h.MatchTools) == 0 {
		return true
	}
	mapped := wardenToolName(name)
	for _, pat := range h.MatchTools {
		p := strings.TrimSpace(pat)
		if p == "*" || strings.EqualFold(p, name) || strings.EqualFold(p, mapped) {
			return true
		}
	}
	return false
}

// RunPreTool runs every matching pre_tool hook in order. Any denial (non-zero
// exit, timeout, exec error, or JSON deny response) stops immediately and
// returns allow=false unless that hook explicitly sets fail_open:true.
func (r *HooksRunner) RunPreTool(call ToolCall) (allow bool, reason string, receipts []HookReceipt) {
	if r == nil || len(r.PreTool) == 0 {
		return true, "", nil
	}
	wd, _ := os.Getwd()
	payload, _ := json.Marshal(map[string]any{
		"hook_event":       "pre_tool",
		"call_id":          call.ID,
		"tool_name":        call.Name,
		"warden_tool_name": wardenToolName(call.Name),
		"tool_input":       nonNilInput(call.Input),
		"input":            nonNilInput(call.Input),
		"cwd":              wd,
	})
	for _, h := range r.PreTool {
		if !h.matchesTool(call.Name) {
			continue
		}
		rec := r.execHook("pre_tool", h, call, payload)
		receipts = append(receipts, rec)
		if !rec.Allow {
			if h.FailOpen && !r.FailClosed {
				continue
			}
			msg := rec.Reason
			if msg == "" {
				msg = fmt.Sprintf("pre_tool hook %q denied tool %q", h.ID, call.Name)
			}
			return false, msg, receipts
		}
	}
	return true, "", receipts
}

// RunPostTool runs every matching post_tool hook in order and returns their receipts.
func (r *HooksRunner) RunPostTool(call ToolCall, res Result) []HookReceipt {
	if r == nil || len(r.PostTool) == 0 {
		return nil
	}
	wd, _ := os.Getwd()
	payload, _ := json.Marshal(map[string]any{
		"hook_event":       "post_tool",
		"call_id":          call.ID,
		"tool_name":        call.Name,
		"warden_tool_name": wardenToolName(call.Name),
		"tool_input":       nonNilInput(call.Input),
		"input":            nonNilInput(call.Input),
		"allowed":          res.Allowed,
		"ok":               res.Allowed && res.Err == nil,
		"output":           res.Output,
		"reason":           res.Reason,
		"cwd":              wd,
	})
	var receipts []HookReceipt
	for _, h := range r.PostTool {
		if !h.matchesTool(call.Name) {
			continue
		}
		rec := r.execHook("post_tool", h, call, payload)
		receipts = append(receipts, rec)
	}
	return receipts
}

func (r *HooksRunner) execHook(phase string, h HookSpec, call ToolCall, stdinPayload []byte) HookReceipt {
	t0 := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(h.TimeoutMS)*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(ctx, h.argv[0], h.argv[1:]...)
	cmd.Dir = r.dir
	cmd.Stdin = bytes.NewReader(stdinPayload)
	cmd.Env = ChildEnv("") // scrub GEMINI_API_KEY and all provider secrets
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}

	err := runInGroup(cmd)
	latMS := float64(time.Since(t0).Microseconds()) / 1000.0
	rec := HookReceipt{
		Phase:     phase,
		HookID:    h.ID,
		ToolName:  call.Name,
		CallID:    call.ID,
		Allow:     true,
		ExitCode:  0,
		LatencyMS: latMS,
	}

	if ctx.Err() == context.DeadlineExceeded {
		rec.Allow = false
		rec.ExitCode = -1
		rec.Reason = fmt.Sprintf("%s hook %q timed out after %dms (fail-closed)", phase, h.ID, h.TimeoutMS)
		return rec
	}
	if err != nil {
		rec.Allow = false
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			rec.ExitCode = exitErr.ExitCode()
		} else {
			rec.ExitCode = -1
		}
		detail := extractHookReason(out.Bytes(), errb.Bytes())
		if detail == "" {
			detail = err.Error()
		}
		rec.Reason = fmt.Sprintf("%s hook %q denied: %s", phase, h.ID, detail)
		return rec
	}

	// Exit 0: still inspect stdout JSON for explicit deny decisions.
	if denied, reason := parseHookJSONDeny(out.Bytes()); denied {
		rec.Allow = false
		if reason == "" {
			reason = "denied by hook JSON response"
		}
		rec.Reason = fmt.Sprintf("%s hook %q denied: %s", phase, h.ID, reason)
		return rec
	}
	return rec
}

func parseHookJSONDeny(stdout []byte) (bool, string) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false, ""
	}
	var doc struct {
		Allow              *bool  `json:"allow"`
		Verdict            string `json:"verdict"`
		Decision           string `json:"decision"`
		Reason             string `json:"reason"`
		Error              string `json:"error"`
		HookSpecificOutput *struct {
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal(trimmed, &doc) != nil {
		return false, ""
	}
	reason := strings.TrimSpace(doc.Reason)
	if reason == "" {
		reason = strings.TrimSpace(doc.Error)
	}
	if doc.Allow != nil && !*doc.Allow {
		return true, reason
	}
	if strings.EqualFold(doc.Verdict, "deny") || strings.EqualFold(doc.Decision, "deny") {
		return true, reason
	}
	if doc.HookSpecificOutput != nil && strings.EqualFold(doc.HookSpecificOutput.PermissionDecision, "deny") {
		if doc.HookSpecificOutput.PermissionDecisionReason != "" {
			reason = doc.HookSpecificOutput.PermissionDecisionReason
		}
		return true, reason
	}
	return false, ""
}

func extractHookReason(stdout, stderr []byte) string {
	if _, reason := parseHookJSONDeny(stdout); reason != "" {
		return reason
	}
	var doc struct {
		Reason string `json:"reason"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(bytes.TrimSpace(stdout), &doc) == nil {
		if s := strings.TrimSpace(doc.Reason); s != "" {
			return s
		}
		if s := strings.TrimSpace(doc.Error); s != "" {
			return s
		}
	}
	if s := strings.TrimSpace(string(stderr)); s != "" {
		return oneLineClip(s, 240)
	}
	if s := strings.TrimSpace(string(stdout)); s != "" {
		return oneLineClip(s, 240)
	}
	return ""
}
