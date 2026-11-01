package steward

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"daisugi-verify/internal/pandoskip"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/supervise"
)

// maxAnswerBytes is the most of a call's answer that is kept.
const maxAnswerBytes = 1 << 20

// StewardSystem leads the real call's system prompt, in place of Claude
// Code's own; the turn's shared part (the rules and the contract) follows
// it (S13a).
const StewardSystem = "You are the floor's steward, run as one fresh call per event. " +
	"Your rules, the write-back contract and Pando's view of the whole chat follow; the user turn holds the " +
	"view's newer lines, the ledger, the notes and the event. " +
	"Use a tool only when the event needs one."

// AgenticModel is the live steward call (S13): one stateless HarnessAdapter
// (claude, agy, codex, pi, omp, opencode, sprig, or custom) run through
// supervise.Agentic under the configured tri-state warden_mode
// (off, audit, or enforce). It supplies a short steward system prompt, only
// the configured tools, and no MCP server except Pando's lookup when MCPConfig
// names it (S13a).
type AgenticModel struct {
	Agentic   *supervise.Agentic
	Workspace string
	Tools     []string
	MaxTurns  int
	Model     string
	TimeoutS  int
	// MCPConfig is the one MCP config the call loads (LookupMCPConfig);
	// "" is none.
	MCPConfig string
}

// HarnessModel dispatches one stateless turn directly through a
// supervise.HarnessAdapter (used by harness-agnostic shadow/shape/direct
// runs without requiring an Agentic delegation tree).
type HarnessModel struct {
	Adapter          supervise.HarnessAdapter
	Workspace        string
	SystemLead       string
	Model            string
	Tools            []string
	OnlyTools        bool
	NoSessionPersist bool
	NoMCP            bool
	MCPConfig        string
	MCPTools         []string
	MaxTurns         int
	TimeoutS         int
	WardenMode       supervise.WardenMode
	WardenHooks      string
	Environ          []string
}

// Call runs one stateless turn via Adapter.
func (m *HarnessModel) Call(ctx context.Context, c Call) (Answer, error) {
	if m.Adapter == nil {
		return Answer{}, errors.New("harness model has no adapter")
	}
	sys := c.System
	if m.SystemLead != "" {
		sys = m.SystemLead + "\n\n" + c.System
	} else if sys != "" {
		sys = StewardSystem + "\n\n" + sys
	}
	mode := m.WardenMode
	if mode == "" {
		mode = supervise.WardenOff
	}
	res, err := m.Adapter.Run(ctx, supervise.HarnessRequest{
		Workspace:        m.Workspace,
		SystemPrompt:     sys,
		Prompt:           c.Prompt,
		Model:            m.Model,
		Tools:            m.Tools,
		OnlyTools:        m.OnlyTools,
		NoSessionPersist: m.NoSessionPersist,
		NoMCP:            m.NoMCP,
		MCPConfig:        m.MCPConfig,
		MCPTools:         m.MCPTools,
		MaxTurns:         m.MaxTurns,
		TimeoutS:         m.TimeoutS,
		WardenMode:       mode,
		WardenHooks:      m.WardenHooks,
		Environ:          m.Environ,
	})
	ans := Answer{Text: res.Text, Model: m.Model}
	if res.HasUsage {
		ans.Usage = &Usage{Input: res.Input, CacheWrite: res.CacheW, CacheRead: res.CacheR, Output: res.Output}
	}
	if err != nil {
		return ans, err
	}
	return ans, nil
}

// LookupTools are the Pando tools the live call may use.
var LookupTools = []string{"mcp__pando__zoom", "mcp__pando__date"}

// LookupToolsFor is LookupTools, plus recall when recall is on (a shape
// run that measures the steward with recall as a tool).
func LookupToolsFor(recall bool) []string {
	if !recall {
		return LookupTools
	}
	return append(append([]string(nil), LookupTools...), "mcp__pando__recall")
}

// LookupMCPConfig is the --mcp-config of the live call: one server, pando,
// the store's zoom and date (`daisugi pando serve --lookup`). The call's
// process carries the Pando skip marker so its turn is never logged as a
// chat; the server's own process is the steward's reader of the store,
// so the marker is off for it.
// zoomLog, when set, is the file the server logs each call to (the shape
// run's).
func LookupMCPConfig(self, store, dataHome, zoomLog string) string {
	return LookupMCPConfigRecall(self, store, dataHome, zoomLog, false)
}

// LookupMCPConfigRecall is LookupMCPConfig, with recall on the server too
// when recall is set (serve --lookup --lookup-recall).
func LookupMCPConfigRecall(self, store, dataHome, zoomLog string, recall bool) string {
	return LookupMCPConfigBranch(self, store, "", dataHome, zoomLog, recall)
}

// LookupMCPConfigBranch is LookupMCPConfigRecall scoped to a Pando R2 branch
// when branch is non-empty (`daisugi pando --store S --data-dir D --branch B serve --lookup`).
func LookupMCPConfigBranch(self, store, branch, dataHome, zoomLog string, recall bool) string {
	args := []string{"pando", "--store", store, "--data-dir", dataHome}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, "serve", "--lookup")
	if zoomLog != "" {
		args = append(args, "--zoom-log", zoomLog)
	}
	if recall {
		args = append(args, "--lookup-recall")
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"pando": map[string]any{
		"type": "stdio", "command": self,
		"args": args,
		"env":  map[string]string{pandoskip.Var: "0", pandoskip.BranchVar: ""}}}})
	return string(b)
}

// Call makes one call. A sub-agent that fails, or an envelope that
// refuses the step, is an error.
func (m *AgenticModel) Call(_ context.Context, c Call) (Answer, error) {
	var usage *Usage
	m.Agentic.OnUsage = func(in, cw, cr, out int64) {
		usage = &Usage{Input: in, CacheWrite: cw, CacheRead: cr, Output: out}
	}
	m.Agentic.SystemPrompt = StewardSystem + "\n\n" + c.System
	m.Agentic.OnlyTools, m.Agentic.NoMCP = true, true
	if m.MCPConfig != "" {
		m.Agentic.MCPConfig, m.Agentic.MCPTools = m.MCPConfig, LookupTools
	}
	defer func() {
		m.Agentic.OnUsage = nil
		m.Agentic.SystemPrompt, m.Agentic.OnlyTools, m.Agentic.NoMCP = "", false, false
		m.Agentic.MCPConfig, m.Agentic.MCPTools = "", nil
	}()
	tools := make([]any, 0, len(m.Tools))
	for _, t := range m.Tools {
		tools = append(tools, t)
	}
	step := pyjson.NewObject().Set("id", fmt.Sprintf("steward-%d-%d", c.EventID, c.Attempt)).Set("depends_on", []any{}).
		Set("type", "agentic").Set("prompt", c.Prompt).Set("workspace", m.Workspace).Set("tools", tools).
		Set("max_turns", pyjson.Int{Text: strconv.Itoa(m.MaxTurns)}).Set("preferred_model", m.Model)
	r, err := m.Agentic.Run(step, m.TimeoutS, maxAnswerBytes)
	if err != nil {
		return Answer{}, err
	}
	if r.RC != 0 {
		return Answer{}, errors.New(r.Stdout)
	}
	return Answer{Text: r.Stdout, Usage: usage, Model: m.Model}, nil
}
