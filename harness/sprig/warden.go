// Package sprig is a minimal, automatable coding-agent harness whose one
// non-negotiable edge is a runtime warden: every proposed tool call is verified
// against a policy BEFORE it runs, fail-closed. Rent the loop, own the boundary.
//
// This file is the boundary itself — the smallest thing that proves the thesis:
// the executor physically cannot run a tool call the warden did not allow.
package sprig

import (
	"sort"
	"sync"
	"time"
)

// ToolCall is a model's request to run one tool with some input. ID is a
// tool_use id: the API backend (path E) gets a real one from Anthropic;
// every other backend has the agent loop mint one (session_tree.go's
// newID()) before the call reaches Execute, so the session tree can join
// OnToolCall/OnVerdict/OnToolResult to the same call.
type ToolCall struct {
	ID    string
	Name  string
	Input map[string]any
}

// Verdict is a warden's ruling on a ToolCall. Allow=false means refuse; Reason
// explains why (surfaced to the model and the human).
type Verdict struct {
	Allow  bool
	Reason string
}

// Warden rules on a proposed call before it runs. Implementations must be
// fail-closed: when in doubt, refuse. The real warden delegates to openDaisugi's
// envelope verifier; AllowAll/DenyAll below are for wiring and tests.
type Warden interface {
	Check(ToolCall) Verdict
}

// AllowAll permits everything — the "warden off" / plain-pi mode. Switchable.
type AllowAll struct{}

func (AllowAll) Check(ToolCall) Verdict { return Verdict{Allow: true} }

// DenyAll refuses everything with a fixed reason.
type DenyAll struct{ Reason string }

func (d DenyAll) Check(ToolCall) Verdict { return Verdict{Allow: false, Reason: d.Reason} }

// Tool is one capability the agent can invoke (read/write/edit/bash).
type Tool interface {
	Name() string
	Run(input map[string]any) (string, error)
}

// PartsTool is an optional interface implemented by tools (such as MCP tools)
// that return multimodal ContentParts alongside text output.
type PartsTool interface {
	RunParts(input map[string]any) (string, []ContentPart, error)
}

// Result is the outcome of attempting a ToolCall through the warden.
type Result struct {
	ID      string // echoes the ToolCall's tool_use id
	Allowed bool
	Output  string
	Parts   []ContentPart
	Reason  string // why it was refused (when !Allowed)
	Err     error  // a tool that ran but errored
}

// Executor is the guarded loop step: it runs a tool ONLY if the tool is known
// and the warden allows the call. Every other path refuses without side effects.
type Executor struct {
	tools  map[string]Tool
	warden Warden

	// SessionObserver is a DISTINCT field from Agent.Observer (loop.go's
	// fleet-supervision OnState interface) - a different interface entirely,
	// SessionObserver, not Observer. Optional: nil means no session tree is
	// being written, checked before every call.
	SessionObserver SessionObserver

	// Hooks optionally runs deterministic pre_tool and post_tool hooks
	// (--hooks-config) in addition to the external Warden.
	Hooks *HooksRunner

	// WardenDenied records whether the warden (or a fail-closed pre_tool hook)
	// explicitly denied at least one tool call during this run (distinct from
	// unknown-tool rejections).
	WardenDenied     bool
	WardenDenyReason string
	WardenChecks     int
	WardenDenies     int
	HookReceipts     []HookReceipt

	mu sync.Mutex
}

func NewExecutor(tools map[string]Tool, warden Warden) *Executor {
	return &Executor{tools: tools, warden: warden}
}

// Execute is fail-closed by construction: an unknown tool is refused before the
// warden is even consulted, and a warden denial returns without touching the tool.
// Every path — unknown tool, warden denial, or a run — reports to SessionObserver
// (when set): OnToolCall first, then OnVerdict for the warden's ruling (an unknown
// tool never reaches the warden, so its "verdict" is Execute's own refusal), then
// OnToolResult for what the model ultimately sees.
func (e *Executor) Execute(call ToolCall) Result {
	t0 := time.Now()
	if e.SessionObserver != nil {
		e.SessionObserver.OnToolCall(call.ID, call.Name, call.Input)
	}
	tool, ok := e.tools[call.Name]
	if !ok {
		res := Result{ID: call.ID, Allowed: false, Reason: "unknown tool: " + call.Name}
		e.reportVerdictAndResult(call.ID, res, t0)
		return res
	}
	// A tool with no effect in the world (help) is not the warden's to
	// judge; it still reaches the session tree below.
	if u, free := tool.(interface{ Unwardened() bool }); !free || !u.Unwardened() {
		e.mu.Lock()
		e.WardenChecks++
		e.mu.Unlock()
		if v := e.warden.Check(call); !v.Allow {
			e.mu.Lock()
			e.WardenDenied = true
			e.WardenDenies++
			e.WardenDenyReason = v.Reason
			e.mu.Unlock()
			res := Result{ID: call.ID, Allowed: false, Reason: v.Reason}
			e.reportVerdictAndResult(call.ID, res, t0)
			return res
		}
	}
	if e.Hooks != nil {
		allow, hookReason, recs := e.Hooks.RunPreTool(call)
		if len(recs) > 0 {
			e.mu.Lock()
			e.HookReceipts = append(e.HookReceipts, recs...)
			e.mu.Unlock()
		}
		if !allow {
			e.mu.Lock()
			e.WardenDenied = true
			e.WardenDenies++
			e.WardenDenyReason = hookReason
			e.mu.Unlock()
			res := Result{ID: call.ID, Allowed: false, Reason: hookReason}
			e.reportVerdictAndResult(call.ID, res, t0)
			return res
		}
	}
	if e.SessionObserver != nil {
		e.SessionObserver.OnVerdict(call.ID, true, "", time.Since(t0))
	}
	var out string
	var parts []ContentPart
	var err error
	if pt, ok := tool.(PartsTool); ok {
		out, parts, err = pt.RunParts(call.Input)
	} else {
		out, err = tool.Run(call.Input)
	}
	res := Result{ID: call.ID, Allowed: true, Output: out, Parts: parts, Err: err}
	if e.Hooks != nil {
		if recs := e.Hooks.RunPostTool(call, res); len(recs) > 0 {
			e.mu.Lock()
			e.HookReceipts = append(e.HookReceipts, recs...)
			e.mu.Unlock()
		}
	}
	if e.SessionObserver != nil {
		e.SessionObserver.OnToolResult(call.ID, err == nil, resultText(res))
	}
	return res
}

// reportVerdictAndResult reports a refusal (unknown tool or warden deny) using
// resultText (loop.go) — the SAME rendering fed back to the model — so a
// session tree's tool_result reads exactly like what the model actually saw.
func (e *Executor) reportVerdictAndResult(id string, res Result, t0 time.Time) {
	if e.SessionObserver == nil {
		return
	}
	e.SessionObserver.OnVerdict(id, false, res.Reason, time.Since(t0))
	e.SessionObserver.OnToolResult(id, false, resultText(res))
}

// ToolNames returns the executor's tool names, sorted for a stable listing (used
// by the MCP server's tools/list so what it advertises can't drift from what
// Execute will actually accept).
func (e *Executor) ToolNames() []string {
	names := make([]string, 0, len(e.tools))
	for n := range e.tools {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Has reports whether the executor has a tool of that name.
func (e *Executor) Has(name string) bool {
	_, ok := e.tools[name]
	return ok
}
