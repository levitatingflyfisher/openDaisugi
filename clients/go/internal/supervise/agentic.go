package supervise

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"

	"daisugi-verify/internal/agentprof"
	"daisugi-verify/internal/install"
	"daisugi-verify/internal/llm"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/tree"
	"daisugi-verify/internal/wardenroot"
)

// agenticToolCapabilities is verify._AGENTIC_TOOL_CAPABILITIES: the
// permission a host tool needs.
var agenticToolCapabilities = map[string]string{
	"Bash":      "shell",
	"Read":      "file_read",
	"Glob":      "file_read",
	"Grep":      "file_read",
	"Write":     "file_write",
	"Edit":      "file_write",
	"MultiEdit": "file_write",
	"WebFetch":  "network",
	"WebSearch": "network",
	"Spawn":     "mcp_allowlist",
}

// edgeTimeoutMs is tree.DEFAULT_TIMEOUT_MS, the edge proof's Z3 budget.
const edgeTimeoutMs = 2000

// Agentic is agentic_executor.AgenticExecutor: an agentic step run as
// `claude -p` or sprig in its workspace, under the call-time warden in
// enforce mode. Every step runs as a delegation tree (tree mode): a fresh
// private directory holds warden/ (the warden root) and tree/ (the ledger);
// its root is the caller's envelope with the budget Tokens and Turns, and
// the sub-agent is the root's child under agentic-<step id>, proved,
// reserved, started and ended by the one starter.
type Agentic struct {
	// Envelope is the caller's envelope, the authorization ceiling.
	Envelope *pyjson.Object
	// Model is the sub-agent's model when neither the step nor its
	// profile names one ("haiku").
	Model string
	// Claude runs `claude -p`.
	Claude *llm.Client
	// Self is this binary: the warden hook runs `<Self> warden check`, and
	// sprig's spawn tool `<Self> tree run`.
	Self string
	// TempDir is where the tree directory is made ($TMPDIR, as mkdtemp
	// reads it).
	TempDir string
	// Runtime is the sub-agent harness: "claude" ("" defaults to it), "sprig",
	// "auto", "agy", "codex", "pi", "omp", "opencode", or "custom".
	Runtime string
	// HarnessArgv is the argv template used when Runtime == "custom" (no shell).
	HarnessArgv []string
	// WardenMode controls call-time warden enforcement: "off", "audit", or
	// "enforce". Empty defaults to "enforce" (fail-closed).
	WardenMode WardenMode
	// Sprig is the sprig binary (DAISUGI_SPRIG, else sprig on PATH).
	Sprig string
	// Environ is the children's environment; nil is this process's.
	Environ []string
	// LookPath finds Sprig as the run's PATH finds it; nil starts Sprig as
	// it is named.
	LookPath func(string) (string, error)
	// Profiles is the operator's agent profiles, each key read once.
	Profiles agentprof.Profiles
	// Tokens and Turns are the budget of each step's tree; nil is none.
	Tokens, Turns *big.Int
	// OnUse, when set, hears the tokens a claude -p node reports (nil when
	// it reports none). It adds nothing to the step's result, which stays
	// as the oracle's.
	OnUse func(tokens *big.Int)
	// SystemPrompt, when set, replaces claude -p's own system prompt
	// (--system-prompt). Sprig ignores it.
	SystemPrompt string
	// OnlyTools gives claude -p only the allowed tools (--tools), not its
	// default set.
	OnlyTools bool
	// NoMCP starts claude -p with no MCP server: --strict-mcp-config with
	// no --mcp-config. With MCPConfig set, the call loads that one config
	// (a JSON text) and nothing else.
	NoMCP     bool
	MCPConfig string
	// MCPTools are MCP tools the call may use (mcp__server__tool), added
	// to --allowedTools; --tools names built-in tools only.
	MCPTools []string
	// OnUsage, when set, hears the four token counts a claude -p node
	// reports: uncached input, cache writes, cache reads and output.
	OnUsage func(input, cacheWrite, cacheRead, output int64)
}

// sprigTools are the host tools sprig has a tool for, and its name for
// each. Any other requested tool is left out of sprig's wall.
var sprigTools = map[string]string{"Read": "read", "Write": "write", "Edit": "edit", "Bash": "bash",
	"Spawn": "spawn"}

// SprigSpaceText is the failed step when a word of sprig's warden command
// would hold whitespace: sprig splits --warden-cmd at whitespace.
const SprigSpaceText = "the sprig warden command has a word with a space in it, and sprig splits that " +
	"command at spaces. Use a TMPDIR path and a daisugi path with no spaces."

func strList(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			s, _ := x.(string)
			out = append(out, s)
		}
	}
	return out
}

func (a *Agentic) effectiveWardenMode() (WardenMode, error) {
	if a.WardenMode == "" {
		return WardenEnforce, nil
	}
	return ParseWardenMode(string(a.WardenMode))
}

func pathFromEnviron(environ []string) string {
	if environ == nil {
		return os.Getenv("PATH")
	}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "PATH" {
			return v
		}
	}
	return ""
}

// Run is AgenticExecutor.run. A sub-agent that fails is a failed step,
// never a swallowed one; the tree directory is kept when warden is active.
func (a *Agentic) Run(step *pyjson.Object, timeoutS, maxOutputBytes int) (ExecResult, error) {
	started := time.Now()
	fail := func(msg string) (ExecResult, error) {
		return ExecResult{RC: 1, Stdout: TruncateOutput(msg, maxOutputBytes), DurationMs: ms(started)}, nil
	}
	mode, merr := a.effectiveWardenMode()
	if merr != nil {
		return fail(merr.Error())
	}
	var profileName *string
	if s, ok := step.Value("profile").(string); ok {
		profileName = &s
	}
	profile, why := a.Profiles.Lookup(profileName)
	workspace := str(step, "workspace")
	if st, err := os.Stat(workspace); err != nil || !st.IsDir() {
		return fail(fmt.Sprintf("agentic workspace '%s' does not exist or is not a directory", workspace))
	}
	if profile == nil {
		return fail("agentic sub-agent failed: " + why)
	}
	runtimeName := a.Runtime
	if runtimeName == "" {
		runtimeName = "claude"
	}
	if runtimeName == "auto" {
		resolved, _, err := ResolveAutoHarness(pathFromEnviron(a.Environ), a.LookPath)
		if err != nil {
			return fail("agentic sub-agent failed: " + err.Error())
		}
		runtimeName = resolved
	}
	// A profile on another wire runs on sprig when runtime is claude or sprig.
	if profile.Wire != "claude-code" && (runtimeName == "claude" || runtimeName == "sprig") {
		runtimeName = "sprig"
	}
	model, _ := step.Value("preferred_model").(string)
	if model == "" && profile.Model != nil {
		model = *profile.Model
	}
	if model == "" && (runtimeName == "claude" || runtimeName == "sprig") {
		model = a.Model
	}
	if model == "" && runtimeName != "claude" && runtimeName != "sprig" && a.Model != "" {
		model = a.Model
	}

	var adapter HarnessAdapter
	if runtimeName != "claude" && runtimeName != "sprig" {
		var err error
		adapter, err = LookupHarness(runtimeName, a.HarnessArgv, pathFromEnviron(a.Environ), a.LookPath)
		if err != nil {
			return fail("agentic sub-agent failed: " + err.Error())
		}
		if mode == WardenEnforce && !adapter.Capabilities().WardenSettings {
			return fail(fmt.Sprintf("harness %q does not support call-time warden hooks under warden_mode=enforce; "+
				"use warden_mode=audit, warden_mode=off, daisugi fence, or sprig", adapter.Name()))
		}
	}

	// Evaluate envelope and allowed tools according to tri-state WardenMode.
	var proposed *pyjson.Object
	var allowed []string
	if mode == WardenOff {
		for _, name := range strList(step.Value("tools")) {
			if _, known := agenticToolCapabilities[name]; !known {
				continue
			}
			if _, ok := sprigTools[name]; runtimeName == "sprig" && !ok {
				continue
			}
			if runtimeName != "sprig" && name == "Spawn" {
				continue
			}
			allowed = append(allowed, name)
		}
	} else {
		proposed, _ = step.Value("child_envelope").(*pyjson.Object)
		if proposed == nil {
			proposed = a.Envelope
		}
		if mode == WardenEnforce {
			if a.Envelope == nil || proposed == nil {
				return fail("the child envelope is refused: warden_mode=enforce requires an envelope")
			}
			// The edge: the sub-agent's envelope must fit inside the caller's,
			// strict and fail closed, before anything starts.
			edge := tree.EdgeOK(a.Envelope, proposed, edgeTimeoutMs)
			if !edge.Holds || edge.Child == nil {
				return fail("the child envelope is refused: " + strings.Join(edge.Reasons, "; "))
			}
			perms, _ := edge.Child.Value("permissions").(*pyjson.Object)
			for _, name := range strList(step.Value("tools")) {
				if _, known := agenticToolCapabilities[name]; !known {
					continue
				}
				if _, ok := sprigTools[name]; runtimeName == "sprig" && !ok {
					continue // sprig has no tool for it: left out, never mapped
				}
				if runtimeName != "sprig" && name == "Spawn" {
					continue // a non-sprig node is a leaf: it starts no children
				}
				if toolGranted(name, perms) {
					allowed = append(allowed, name)
				}
			}
			if len(allowed) == 0 {
				return fail(fmt.Sprintf("no requested tool is backed by the envelope (requested %s); nothing to delegate",
					pmodel.Repr(step.Value("tools"))))
			}
		} else {
			// WardenAudit: envelope is optional; EdgeOK is advisory only.
			if a.Envelope != nil && proposed != nil {
				edge := tree.EdgeOK(a.Envelope, proposed, edgeTimeoutMs)
				if edge.Holds && edge.Child != nil {
					perms, _ := edge.Child.Value("permissions").(*pyjson.Object)
					for _, name := range strList(step.Value("tools")) {
						if _, known := agenticToolCapabilities[name]; !known {
							continue
						}
						if _, ok := sprigTools[name]; runtimeName == "sprig" && !ok {
							continue
						}
						if runtimeName != "sprig" && name == "Spawn" {
							continue
						}
						if toolGranted(name, perms) {
							allowed = append(allowed, name)
						}
					}
				}
			}
			if len(allowed) == 0 {
				for _, name := range strList(step.Value("tools")) {
					if _, known := agenticToolCapabilities[name]; !known {
						continue
					}
					if _, ok := sprigTools[name]; runtimeName == "sprig" && !ok {
						continue
					}
					if runtimeName != "sprig" && name == "Spawn" {
						continue
					}
					allowed = append(allowed, name)
				}
			}
		}
	}

	if runtimeName == "sprig" && mode != WardenOff {
		words := []string{a.Self, a.TempDir}
		for _, t := range allowed {
			if t == "Spawn" {
				words = append(words, a.Self)
			}
		}
		if hasSpace(words) {
			return fail(SprigSpaceText)
		}
	}

	session := "agentic-" + wardenroot.SafeSessionID(str(step, "id"))
	var dataDir, wardenRoot string
	if mode != WardenOff && a.Envelope != nil {
		// The tree lives outside the workspace: the sub-agent must not be able
		// to rewrite its hook settings, its envelope or the ledger
		// mid-session. warden/ and tree/ under one directory, so the warden guards
		// both, each private.
		var err error
		dataDir, err = os.MkdirTemp(a.TempDir, "daisugi-agentic-")
		if err != nil {
			return ExecResult{}, err
		}
		wardenRoot = wardenroot.Join(dataDir, "warden")
		for _, d := range []string{wardenRoot, wardenroot.Join(dataDir, "tree")} {
			if err := os.Mkdir(d, 0o700); err != nil {
				return ExecResult{}, err
			}
		}
		if _, err := tree.MakeRoot(dataDir, wardenRoot, a.Envelope, RootSession, a.Tokens, a.Turns); err != nil {
			return ExecResult{}, err
		}
		defer func() {
			tree.EndSubtree(dataDir, wardenRoot, session, true)
			_, _ = tree.End(dataDir, wardenRoot, RootSession, new(big.Int), new(big.Int))
		}()
	} else if runtimeName == "sprig" {
		var err error
		dataDir, err = os.MkdirTemp(a.TempDir, "daisugi-agentic-")
		if err != nil {
			return ExecResult{}, err
		}
	}

	if runtimeName == "sprig" {
		return a.runSprigNode(step, proposed, profileName, model, workspace, dataDir, wardenRoot, session,
			mode, timeoutS, maxOutputBytes, started)
	}
	if runtimeName == "claude" {
		return a.runClaudeNode(step, proposed, profileName, model, allowed, workspace, dataDir, wardenRoot, session,
			mode, timeoutS, maxOutputBytes, started)
	}
	return a.runHarnessNode(adapter, step, proposed, profileName, model, allowed, workspace, dataDir, wardenRoot, session,
		mode, timeoutS, maxOutputBytes, started)
}

func (a *Agentic) runSprigNode(step, proposed *pyjson.Object, profileName *string, model, workspace, dataDir,
	wardenRoot, session string, mode WardenMode, timeoutS, maxOutputBytes int, started time.Time) (ExecResult, error) {
	fail := func(msg string) (ExecResult, error) {
		return ExecResult{RC: 1, Stdout: TruncateOutput(msg, maxOutputBytes), DurationMs: ms(started)}, nil
	}
	var maxTurns *big.Int
	if mt, ok := step.Value("max_turns").(pyjson.Int); ok {
		maxTurns, _ = new(big.Int).SetString(mt.Text, 10)
	}
	s := &Starter{Self: a.Self, TempDir: a.TempDir, Sprig: a.Sprig, Environ: a.Environ, LookPath: a.LookPath}
	sess := session
	node, err := s.RunNode(dataDir, wardenRoot, NodeOpts{Parent: RootSession, Session: &sess, Envelope: proposed,
		Profiles: a.Profiles, ProfileName: profileName, Model: model, Tokens: a.Tokens, Turns: a.Turns,
		Task: str(step, "prompt"), Tools: strList(step.Value("tools")), ToolsRepr: pmodel.Repr(step.Value("tools")),
		MaxTurns: maxTurns, Cwd: workspace, TimeoutS: timeoutS, DefaultModel: a.Model, TimeoutMs: tree.DefaultTimeoutMs,
		WardenMode: mode})
	if err != nil {
		return ExecResult{}, err
	}
	switch node.Status {
	case "refused", "asked":
		return fail("the child envelope is refused: " + strings.Join(node.Reasons, "; "))
	case "started":
		return ExecResult{RC: 0, Stdout: TruncateOutput(*node.Answer, maxOutputBytes), DurationMs: ms(started)}, nil
	}
	return fail(node.Reasons[0])
}

func (a *Agentic) runClaudeNode(step, proposed *pyjson.Object, profileName *string, model string, allowed []string,
	workspace, dataDir, wardenRoot, session string, mode WardenMode, timeoutS, maxOutputBytes int, started time.Time) (ExecResult, error) {
	fail := func(msg string) (ExecResult, error) {
		return ExecResult{RC: 1, Stdout: TruncateOutput(msg, maxOutputBytes), DurationMs: ms(started)}, nil
	}
	var profName *string
	if profiledName(profileName) {
		profName = profileName
	}
	m := model
	sess := session
	hasTree := mode != WardenOff && wardenRoot != "" && proposed != nil
	if hasTree {
		sp, err := tree.DoSpawnOpts(dataDir, wardenRoot, proposed, RootSession, &sess, a.Tokens, a.Turns,
			tree.DefaultTimeoutMs, tree.SpawnOpts{Profile: profName, Model: &m})
		if err != nil {
			return ExecResult{}, err
		}
		if sp.Status != "started" {
			if mode == WardenEnforce {
				return fail("the child envelope is refused: " + strings.Join(sp.Reasons, "; "))
			}
			hasTree = false
		}
	}
	extra := []string{"--output-format", "json"}
	if mode != WardenOff && wardenRoot != "" {
		settings := install.SettingsJSON(a.Self, install.HookOptions{Mode: string(mode), Root: wardenRoot,
			CapturesRoot: wardenroot.Join(wardenRoot, "captures"), Session: &sess})
		extra = append(extra, "--settings", settings)
	}
	allowedAll := append(append([]string(nil), allowed...), a.MCPTools...)
	if len(allowedAll) > 0 {
		extra = append(extra, "--allowedTools", strings.Join(allowedAll, " "))
	}
	if a.SystemPrompt != "" {
		extra = append(extra, "--system-prompt", a.SystemPrompt)
	}
	if a.OnlyTools {
		extra = append(extra, "--tools", strings.Join(allowed, ","))
	}
	if a.NoMCP {
		extra = append(extra, "--strict-mcp-config")
		if a.MCPConfig != "" {
			extra = append(extra, "--mcp-config", a.MCPConfig)
		}
	}
	var maxTurns *big.Int
	if mt, ok := step.Value("max_turns").(pyjson.Int); ok {
		maxTurns, _ = new(big.Int).SetString(mt.Text, 10)
	}
	if a.Turns != nil && (maxTurns == nil || a.Turns.Cmp(maxTurns) < 0) {
		maxTurns = a.Turns
	}
	if maxTurns != nil {
		extra = append(extra, "--max-turns", maxTurns.String())
	}
	env := childEnv(a.Environ, a.Profiles, false)
	raw, err := a.Claude.SyncInEnv(workspace, str(step, "prompt"), model, float64(timeoutS), env, extra...)
	if err != nil {
		return fail("agentic sub-agent failed: " + err.Error())
	}
	parsed, derr := pyjson.LoadsPy(raw, 900)
	if derr != nil {
		return fail("agentic sub-agent returned unparseable output: " + pystr.Repr(pystr.Slice(raw, 0, 300)))
	}
	obj, isObj := parsed.(*pyjson.Object)
	if !isObj {
		// obj.get raises AttributeError out of the executor.
		return ExecResult{}, fmt.Errorf("'%s' object has no attribute 'get'", pmodel.TypeName(parsed))
	}
	// The meter sums the token counts with int(); a count int() refuses
	// raises out of the executor.
	if usage, ok := obj.Value("usage").(*pyjson.Object); ok {
		for _, f := range []string{"input_tokens", "output_tokens", "cache_creation_input_tokens", "cache_read_input_tokens"} {
			if err := pyInt(usage.Value(f)); err != nil {
				return ExecResult{}, err
			}
		}
	}
	var result string
	if r := obj.Value("result"); pyjson.Truthy(r) {
		if s, isStr := r.(string); isStr {
			result = s
		} else {
			result = pmodel.Repr(r)
		}
	}
	if pyjson.Truthy(obj.Value("is_error")) {
		return fail("agentic sub-agent reported is_error: " + pystr.Slice(result, 0, 500))
	}
	own, _ := ownUse(obj)
	if a.OnUse != nil {
		a.OnUse(own)
	}
	if usage, ok := obj.Value("usage").(*pyjson.Object); ok && a.OnUsage != nil {
		n := func(f string) int64 {
			if v, ok := usage.Value(f).(pyjson.Int); ok {
				if b, okk := new(big.Int).SetString(v.Text, 10); okk && b.IsInt64() && b.Sign() >= 0 {
					return b.Int64()
				}
			}
			return 0
		}
		a.OnUsage(n("input_tokens"), n("cache_creation_input_tokens"), n("cache_read_input_tokens"), n("output_tokens"))
	}
	var turns *big.Int
	if n, ok := obj.Value("num_turns").(pyjson.Int); ok {
		if v, okk := new(big.Int).SetString(n.Text, 10); okk {
			turns = clampCount(v)
		}
	}
	if hasTree {
		if _, err := tree.End(dataDir, wardenRoot, session, own, turns); err != nil {
			return ExecResult{}, err
		}
	}
	return ExecResult{RC: 0, Stdout: TruncateOutput(result, maxOutputBytes), DurationMs: ms(started)}, nil
}

func (a *Agentic) runHarnessNode(adapter HarnessAdapter, step, proposed *pyjson.Object, profileName *string, model string,
	allowed []string, workspace, dataDir, wardenRoot, session string, mode WardenMode,
	timeoutS, maxOutputBytes int, started time.Time) (ExecResult, error) {
	fail := func(msg string) (ExecResult, error) {
		return ExecResult{RC: 1, Stdout: TruncateOutput(msg, maxOutputBytes), DurationMs: ms(started)}, nil
	}
	var profName *string
	if profiledName(profileName) {
		profName = profileName
	}
	m := model
	sess := session
	hasTree := mode != WardenOff && wardenRoot != "" && proposed != nil
	if hasTree {
		sp, err := tree.DoSpawnOpts(dataDir, wardenRoot, proposed, RootSession, &sess, a.Tokens, a.Turns,
			tree.DefaultTimeoutMs, tree.SpawnOpts{Profile: profName, Model: &m})
		if err != nil {
			return ExecResult{}, err
		}
		if sp.Status != "started" {
			if mode == WardenEnforce {
				return fail("the child envelope is refused: " + strings.Join(sp.Reasons, "; "))
			}
			hasTree = false
		}
	}
	var hooks string
	if mode != WardenOff && wardenRoot != "" && adapter.Capabilities().WardenSettings {
		hooks = install.SettingsJSON(a.Self, install.HookOptions{Mode: string(mode), Root: wardenRoot,
			CapturesRoot: wardenroot.Join(wardenRoot, "captures"), Session: &sess})
	}
	maxTurns := 0
	if mt, ok := step.Value("max_turns").(pyjson.Int); ok {
		if v, okk := new(big.Int).SetString(mt.Text, 10); okk && v.IsInt64() {
			maxTurns = int(v.Int64())
		}
	}
	if a.Turns != nil && a.Turns.IsInt64() && (maxTurns == 0 || int(a.Turns.Int64()) < maxTurns) {
		maxTurns = int(a.Turns.Int64())
	}
	req := HarnessRequest{
		Workspace:    workspace,
		SystemPrompt: a.SystemPrompt,
		Prompt:       str(step, "prompt"),
		Model:        model,
		Tools:        allowed,
		OnlyTools:    a.OnlyTools,
		NoMCP:        a.NoMCP,
		MCPTools:     a.MCPTools,
		MCPConfig:    a.MCPConfig,
		MaxTurns:     maxTurns,
		TimeoutS:     timeoutS,
		WardenMode:   mode,
		WardenHooks:  hooks,
		Environ:      childEnv(a.Environ, a.Profiles, false),
	}
	res, err := adapter.Run(context.Background(), req)
	if err != nil {
		msg := err.Error()
		if s := strings.TrimSpace(res.RawStderr); s != "" {
			msg += "; stderr: " + pystr.Slice(s, 0, 400)
		}
		return fail("agentic sub-agent failed: " + msg)
	}
	var own *big.Int
	if res.HasUsage {
		total := res.Input + res.CacheW + res.CacheR + res.Output
		if total >= 0 {
			own = big.NewInt(total)
		}
		if a.OnUsage != nil {
			a.OnUsage(res.Input, res.CacheW, res.CacheR, res.Output)
		}
	}
	if a.OnUse != nil {
		a.OnUse(own)
	}
	var turns *big.Int
	if res.NumTurns > 0 {
		turns = big.NewInt(res.NumTurns)
	}
	if hasTree {
		if _, err := tree.End(dataDir, wardenRoot, session, own, turns); err != nil {
			return ExecResult{}, err
		}
	}
	return ExecResult{RC: 0, Stdout: TruncateOutput(res.Text, maxOutputBytes), DurationMs: ms(started)}, nil
}

// pyInt is int(v) on a decoded JSON value, for its error only: nil when
// int() takes it, or when it is None (left out of the sum).
func pyInt(v any) error {
	switch x := v.(type) {
	case nil, bool, pyjson.Int, float64, pyjson.Float:
		return nil
	case string:
		t := strings.ReplaceAll(strings.TrimSpace(x), "_", "")
		t = strings.TrimPrefix(strings.TrimPrefix(t, "+"), "-")
		if t != "" && strings.Trim(t, "0123456789") == "" {
			return nil
		}
		return fmt.Errorf("invalid literal for int() with base 10: %s", pystr.Repr(x))
	}
	return fmt.Errorf("int() argument must be a string, a bytes-like object or a real number, not '%s'",
		pmodel.TypeName(v))
}
