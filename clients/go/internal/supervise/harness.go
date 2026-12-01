package supervise

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"daisugi-verify/pando"
)

// agyHeld is pando.AgyHeld; a test of the turn itself clears it. No harness
// run is watched by a person, so agy is off here under every name: "agy",
// "auto", and a custom argv that starts it.
var agyHeld = pando.AgyHeld

// heldHarness says why a harness binary may not start, or "".
func heldHarness(binary string) string {
	if agyHeld && filepath.Base(binary) == "agy" {
		return pando.AgyHeldReason
	}
	return ""
}

// WardenMode is the tri-state call-time warden policy for a harness turn.
type WardenMode string

const (
	// WardenOff skips envelope verification and warden hook injection.
	WardenOff WardenMode = "off"
	// WardenAudit attaches warden hooks in log-only audit mode when supported.
	WardenAudit WardenMode = "audit"
	// WardenEnforce requires an envelope, Z3 edge proof, and enforcing hooks.
	WardenEnforce WardenMode = "enforce"
)

// ParseWardenMode parses a tri-state warden mode string.
func ParseWardenMode(s string) (WardenMode, error) {
	switch WardenMode(s) {
	case WardenOff, WardenAudit, WardenEnforce:
		return WardenMode(s), nil
	default:
		return "", fmt.Errorf("invalid warden_mode %q; choose from off, audit, enforce", s)
	}
}

// Valid reports whether m is one of off, audit, or enforce.
func (m WardenMode) Valid() bool {
	return m == WardenOff || m == WardenAudit || m == WardenEnforce
}

// Rank orders the warden strictness hierarchy: off (0) < audit (1) < enforce (2).
func (m WardenMode) Rank() int {
	switch m {
	case WardenOff:
		return 0
	case WardenAudit:
		return 1
	case WardenEnforce:
		return 2
	default:
		return -1
	}
}

// Strictest returns the stricter of two valid warden modes (fail-closed lattice join).
func StrictestWardenMode(a, b WardenMode) WardenMode {
	if a.Rank() >= b.Rank() {
		return a
	}
	return b
}

// HarnessCapabilities declares which optional features a CLI harness supports.
type HarnessCapabilities struct {
	JSONOutput     bool // structured stdout with usage/error metadata
	SystemPrompt   bool // dedicated --system-prompt flag (else prepended to prompt)
	WardenSettings bool // accepts Claude/Agy-style --settings JSON hook payload
	MCPConfig      bool // accepts --mcp-config / --strict-mcp-config
	ToolAllowlist  bool // accepts --tools / --allowedTools
	MaxTurns       bool // accepts --max-turns
}

// HarnessRequest is one stateless turn dispatched to any adapter.
type HarnessRequest struct {
	Workspace        string
	SystemPrompt     string
	Prompt           string
	Model            string // optional; omitted on non-Claude harnesses when empty
	Tools            []string
	OnlyTools        bool // emit --tools even when Tools is empty
	NoSessionPersist bool // emit --no-session-persistence when supported
	NoMCP            bool // emit --strict-mcp-config when supported
	MCPTools         []string
	MCPConfig        string
	MaxTurns         int
	TimeoutS         int
	WardenMode       WardenMode // "off" | "audit" | "enforce"
	WardenHooks      string     // JSON settings payload when WardenMode != "off"
	Environ          []string
}

// HarnessResult normalizes stdout, optional token usage, and exit status.
type HarnessResult struct {
	Text      string
	Input     int64
	CacheW    int64
	CacheR    int64
	Output    int64
	NumTurns  int64
	HasUsage  bool
	GotJSON   bool
	IsError   bool
	Subtype   string
	ErrorsRaw string
	ExitCode  int
	TimedOut  bool
	RawStdout string
	RawStderr string
}

// HarnessAdapter executes one fresh stateless turn (argv-only, no shell).
type HarnessAdapter interface {
	Name() string
	Binary() string
	Capabilities() HarnessCapabilities
	BuildArgs(req HarnessRequest) (argv []string, stdin string)
	Run(ctx context.Context, req HarnessRequest) (HarnessResult, error)
}

// autoHarnessOrder is the probe precedence within each PATH directory when
// harness is "auto". agy is not in it: nothing may land on agy by default.
var autoHarnessOrder = []string{"claude", "codex", "pi", "omp", "opencode"}

// SupportedHarnesses lists every valid harness configuration name.
var SupportedHarnesses = []string{"auto", "agy", "claude", "codex", "pi", "omp", "opencode", "sprig", "custom"}

// ValidHarnessName reports whether name is a recognized harness identifier.
func ValidHarnessName(name string) bool {
	for _, h := range SupportedHarnesses {
		if h == name {
			return true
		}
	}
	return false
}

// ValidateCustomArgv checks a custom harness argv slice (no shell, no NUL bytes).
func ValidateCustomArgv(argv []string) error {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return errors.New("custom harness requires non-empty harness_argv with an executable at index 0")
	}
	for i, a := range argv {
		if strings.ContainsRune(a, 0) {
			return fmt.Errorf("harness_argv[%d] contains a NUL byte", i)
		}
	}
	return nil
}

// ResolveAutoHarness chooses the first available built-in harness on pathEnv.
// It inspects PATH directories in order, checking autoHarnessOrder inside each
// directory so user shims or test stubs earlier on PATH take priority over
// system installs later on PATH. When pathEnv is empty, it falls back to
// lookPath in autoHarnessOrder.
func ResolveAutoHarness(pathEnv string, lookPath func(string) (string, error)) (name, bin string, err error) {
	if pathEnv != "" {
		for _, dir := range filepath.SplitList(pathEnv) {
			if dir == "" {
				dir = "."
			}
			for _, candidate := range autoHarnessOrder {
				p := filepath.Join(dir, candidate)
				st, serr := os.Stat(p)
				if serr == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
					return candidate, p, nil
				}
			}
		}
	}
	if lookPath != nil {
		for _, candidate := range autoHarnessOrder {
			if p, lerr := lookPath(candidate); lerr == nil && p != "" {
				return candidate, p, nil
			}
		}
	}
	return "", "", fmt.Errorf("no supported harness found on PATH (checked: %s)", strings.Join(autoHarnessOrder, ", "))
}

// LookupHarness resolves name into a HarnessAdapter. For "auto", pathEnv and
// lookPath are searched in order. For "custom", customArgv is validated and
// wrapped with zero shell involvement.
func LookupHarness(name string, customArgv []string, pathEnv string, lookPath func(string) (string, error)) (HarnessAdapter, error) {
	if name == "" {
		name = "auto"
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if name == "auto" {
		resolved, bin, err := ResolveAutoHarness(pathEnv, lookPath)
		if err != nil {
			return nil, err
		}
		return newBuiltinAdapter(resolved, bin)
	}
	if name == "custom" {
		if err := ValidateCustomArgv(customArgv); err != nil {
			return nil, err
		}
		bin := customArgv[0]
		if why := heldHarness(bin); why != "" {
			return nil, errors.New(why)
		}
		if !strings.Contains(bin, "/") {
			p, err := lookPath(bin)
			if err != nil {
				return nil, fmt.Errorf("custom harness binary %q not found on PATH: %w", bin, err)
			}
			bin = p
		}
		tpl := append([]string(nil), customArgv[1:]...)
		return &customAdapter{bin: bin, template: tpl}, nil
	}
	if name == "sprig" {
		return nil, errors.New("sprig uses the dedicated sprig runtime rather than HarnessAdapter")
	}
	if !ValidHarnessName(name) {
		return nil, fmt.Errorf("unknown harness %q; choose from %s", name, strings.Join(SupportedHarnesses, ", "))
	}
	if why := heldHarness(name); why != "" {
		return nil, errors.New(why)
	}
	bin, err := lookPath(name)
	if err != nil {
		return nil, fmt.Errorf("harness %q (%s) not found on PATH", name, name)
	}
	return newBuiltinAdapter(name, bin)
}

// NewHarnessAdapter constructs a built-in or custom adapter for a known binary
// path without probing PATH. Intended for direct wiring and unit tests.
func NewHarnessAdapter(name, bin string, customArgv []string) (HarnessAdapter, error) {
	if name == "custom" {
		if err := ValidateCustomArgv(customArgv); err != nil {
			return nil, err
		}
		b := bin
		if b == "" {
			b = customArgv[0]
		}
		return &customAdapter{bin: b, template: append([]string(nil), customArgv[1:]...)}, nil
	}
	return newBuiltinAdapter(name, bin)
}

func newBuiltinAdapter(name, bin string) (HarnessAdapter, error) {
	switch name {
	case "claude":
		return &claudeAdapter{bin: bin}, nil
	case "agy":
		return &agyAdapter{bin: bin}, nil
	case "codex":
		return &codexAdapter{bin: bin}, nil
	case "pi":
		return &piAdapter{name: "pi", bin: bin}, nil
	case "omp":
		return &piAdapter{name: "omp", bin: bin}, nil
	case "opencode":
		return &opencodeAdapter{bin: bin}, nil
	default:
		return nil, fmt.Errorf("unknown harness %q; choose from %s", name, strings.Join(SupportedHarnesses, ", "))
	}
}

func combinedPrompt(system, prompt string) string {
	system = strings.TrimSpace(system)
	if system == "" {
		return prompt
	}
	if strings.TrimSpace(prompt) == "" {
		return system
	}
	return system + "\n\n" + prompt
}

// runArgv executes binary with strict argv (no shell) and optional stdin.
func runArgv(ctx context.Context, binary string, argv []string, stdin string, req HarnessRequest) (stdout, stderr string, exitCode int, timedOut bool, runErr error) {
	if why := heldHarness(binary); why != "" {
		return "", "", -1, false, errors.New(why)
	}
	timeout := time.Duration(req.TimeoutS) * time.Second
	cctx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		cctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(cctx, binary, argv...)
	if req.Workspace != "" {
		cmd.Dir = req.Workspace
	}
	if req.Environ != nil {
		cmd.Env = req.Environ
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outb, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &outb, &errb
	err := cmd.Run()
	stdout, stderr = outb.String(), errb.String()
	if err == nil {
		return stdout, stderr, 0, false, nil
	}
	if cctx.Err() != nil {
		return stdout, stderr, -1, true, err
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return stdout, stderr, ee.ExitCode(), false, err
	}
	return stdout, stderr, -1, false, err
}

// decodeJSONEnvelope decodes Claude/Agy JSON output envelopes, extracting text,
// usage counts, turn count, and error fields when present.
func decodeJSONEnvelope(raw string, res *HarnessResult) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return
	}
	var env struct {
		Subtype  string          `json:"subtype"`
		Result   json.RawMessage `json:"result"`
		Text     string          `json:"text"`
		Response string          `json:"response"`
		IsError  bool            `json:"is_error"`
		NumTurns int64           `json:"num_turns"`
		Errors   json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return
	}
	res.GotJSON = true
	res.Subtype = env.Subtype
	res.IsError = env.IsError
	res.NumTurns = env.NumTurns
	if len(env.Errors) > 0 && string(env.Errors) != "null" && string(env.Errors) != "[]" {
		res.ErrorsRaw = string(env.Errors)
	}
	if len(env.Result) > 0 && string(env.Result) != "null" {
		var s string
		if err := json.Unmarshal(env.Result, &s); err == nil {
			res.Text = s
		} else {
			res.Text = string(env.Result)
		}
	} else if env.Text != "" {
		res.Text = env.Text
	} else if env.Response != "" {
		res.Text = env.Response
	}
	var usageWrap struct {
		Usage *struct {
			Input  int64 `json:"input_tokens"`
			CacheW int64 `json:"cache_creation_input_tokens"`
			CacheR int64 `json:"cache_read_input_tokens"`
			Output int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(trimmed), &usageWrap); err == nil && usageWrap.Usage != nil {
		res.HasUsage = true
		res.Input = usageWrap.Usage.Input
		res.CacheW = usageWrap.Usage.CacheW
		res.CacheR = usageWrap.Usage.CacheR
		res.Output = usageWrap.Usage.Output
	}
}

// claudeAdapter runs `claude -p --output-format json`.
type claudeAdapter struct {
	bin string
}

func (a *claudeAdapter) Name() string   { return "claude" }
func (a *claudeAdapter) Binary() string { return a.bin }
func (a *claudeAdapter) Capabilities() HarnessCapabilities {
	return HarnessCapabilities{
		JSONOutput:     true,
		SystemPrompt:   true,
		WardenSettings: true,
		MCPConfig:      true,
		ToolAllowlist:  true,
		MaxTurns:       true,
	}
}

func (a *claudeAdapter) BuildArgs(req HarnessRequest) ([]string, string) {
	argv := []string{"-p"}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	if req.OnlyTools {
		argv = append(argv, "--tools", strings.Join(req.Tools, ","))
	}
	if req.NoSessionPersist {
		argv = append(argv, "--no-session-persistence")
	}
	if req.NoMCP {
		argv = append(argv, "--strict-mcp-config")
	}
	if req.MCPConfig != "" {
		argv = append(argv, "--mcp-config", req.MCPConfig)
	}
	if req.WardenMode != WardenOff && req.WardenHooks != "" {
		argv = append(argv, "--settings", req.WardenHooks)
	}
	allowed := append(append([]string(nil), req.Tools...), req.MCPTools...)
	if len(allowed) > 0 {
		argv = append(argv, "--allowedTools", strings.Join(allowed, " "))
	}
	if req.MaxTurns > 0 {
		argv = append(argv, "--max-turns", strconv.Itoa(req.MaxTurns))
	}
	argv = append(argv, "--output-format", "json")
	if req.SystemPrompt != "" {
		argv = append(argv, "--system-prompt", req.SystemPrompt)
	}
	return argv, req.Prompt
}

func (a *claudeAdapter) Run(ctx context.Context, req HarnessRequest) (HarnessResult, error) {
	argv, stdin := a.BuildArgs(req)
	stdout, stderr, code, timedOut, err := runArgv(ctx, a.bin, argv, stdin, req)
	res := HarnessResult{ExitCode: code, TimedOut: timedOut, RawStdout: stdout, RawStderr: stderr}
	decodeJSONEnvelope(stdout, &res)
	if err != nil {
		return res, err
	}
	if !res.GotJSON {
		return res, errors.New("claude returned non-JSON stdout")
	}
	if res.IsError {
		return res, fmt.Errorf("claude reported is_error: %s", res.Text)
	}
	return res, nil
}

// agyAdapter runs `agy --mode auto --output-format json --print=<prompt>`.
type agyAdapter struct {
	bin string
}

func (a *agyAdapter) Name() string   { return "agy" }
func (a *agyAdapter) Binary() string { return a.bin }
func (a *agyAdapter) Capabilities() HarnessCapabilities {
	return HarnessCapabilities{
		JSONOutput:   true,
		SystemPrompt: false,
		// No live test has shown agy run a warden hook from --settings,
		// and agy exits on a settings key it does not know (the security review,
		// 1 Dec 2026). Until one does, enforce refuses agy, as it does
		// codex, pi and opencode, and no hooks are passed.
		WardenSettings: false,
		MCPConfig:      false,
		ToolAllowlist:  false,
		MaxTurns:       false,
	}
}

func (a *agyAdapter) BuildArgs(req HarnessRequest) ([]string, string) {
	argv := []string{"--mode", "auto", "--output-format", "json"}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	argv = append(argv, "--print="+combinedPrompt(req.SystemPrompt, req.Prompt))
	return argv, ""
}

func (a *agyAdapter) Run(ctx context.Context, req HarnessRequest) (HarnessResult, error) {
	argv, stdin := a.BuildArgs(req)
	stdout, stderr, code, timedOut, err := runArgv(ctx, a.bin, argv, stdin, req)
	res := HarnessResult{ExitCode: code, TimedOut: timedOut, RawStdout: stdout, RawStderr: stderr}
	decodeJSONEnvelope(stdout, &res)
	if !res.GotJSON {
		res.Text = strings.TrimSpace(stdout)
	}
	if err != nil {
		return res, err
	}
	if res.IsError {
		return res, fmt.Errorf("agy reported is_error: %s", res.Text)
	}
	return res, nil
}

// codexAdapter runs `codex exec`.
type codexAdapter struct {
	bin string
}

func (a *codexAdapter) Name() string   { return "codex" }
func (a *codexAdapter) Binary() string { return a.bin }
func (a *codexAdapter) Capabilities() HarnessCapabilities {
	return HarnessCapabilities{}
}

func (a *codexAdapter) BuildArgs(req HarnessRequest) ([]string, string) {
	argv := []string{"exec", "--skip-git-repo-check"}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	argv = append(argv, combinedPrompt(req.SystemPrompt, req.Prompt))
	return argv, ""
}

func (a *codexAdapter) Run(ctx context.Context, req HarnessRequest) (HarnessResult, error) {
	argv, stdin := a.BuildArgs(req)
	stdout, stderr, code, timedOut, err := runArgv(ctx, a.bin, argv, stdin, req)
	res := HarnessResult{Text: strings.TrimSpace(stdout), ExitCode: code, TimedOut: timedOut, RawStdout: stdout, RawStderr: stderr}
	if err != nil {
		return res, err
	}
	return res, nil
}

// piAdapter runs `pi -p` or `omp -p`.
type piAdapter struct {
	name string
	bin  string
}

func (a *piAdapter) Name() string   { return a.name }
func (a *piAdapter) Binary() string { return a.bin }
func (a *piAdapter) Capabilities() HarnessCapabilities {
	return HarnessCapabilities{SystemPrompt: true}
}

func (a *piAdapter) BuildArgs(req HarnessRequest) ([]string, string) {
	argv := []string{"-p"}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	if req.SystemPrompt != "" {
		argv = append(argv, "--system-prompt", req.SystemPrompt)
	}
	argv = append(argv, "--", req.Prompt)
	return argv, ""
}

func (a *piAdapter) Run(ctx context.Context, req HarnessRequest) (HarnessResult, error) {
	argv, stdin := a.BuildArgs(req)
	stdout, stderr, code, timedOut, err := runArgv(ctx, a.bin, argv, stdin, req)
	res := HarnessResult{Text: strings.TrimSpace(stdout), ExitCode: code, TimedOut: timedOut, RawStdout: stdout, RawStderr: stderr}
	if err != nil {
		return res, err
	}
	return res, nil
}

// opencodeAdapter runs `opencode run`.
type opencodeAdapter struct {
	bin string
}

func (a *opencodeAdapter) Name() string   { return "opencode" }
func (a *opencodeAdapter) Binary() string { return a.bin }
func (a *opencodeAdapter) Capabilities() HarnessCapabilities {
	return HarnessCapabilities{}
}

func (a *opencodeAdapter) BuildArgs(req HarnessRequest) ([]string, string) {
	argv := []string{"run"}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	argv = append(argv, combinedPrompt(req.SystemPrompt, req.Prompt))
	return argv, ""
}

func (a *opencodeAdapter) Run(ctx context.Context, req HarnessRequest) (HarnessResult, error) {
	argv, stdin := a.BuildArgs(req)
	stdout, stderr, code, timedOut, err := runArgv(ctx, a.bin, argv, stdin, req)
	res := HarnessResult{Text: strings.TrimSpace(stdout), ExitCode: code, TimedOut: timedOut, RawStdout: stdout, RawStderr: stderr}
	if err != nil {
		return res, err
	}
	return res, nil
}

// customAdapter runs an operator-supplied argv template directly with exec (no shell).
type customAdapter struct {
	bin      string
	template []string
}

func (a *customAdapter) Name() string   { return "custom" }
func (a *customAdapter) Binary() string { return a.bin }
func (a *customAdapter) Capabilities() HarnessCapabilities {
	return HarnessCapabilities{}
}

func (a *customAdapter) BuildArgs(req HarnessRequest) ([]string, string) {
	prompt := combinedPrompt(req.SystemPrompt, req.Prompt)
	argv := make([]string, 0, len(a.template)+1)
	replaced := false
	for _, arg := range a.template {
		if strings.Contains(arg, "{prompt}") {
			argv = append(argv, strings.ReplaceAll(arg, "{prompt}", prompt))
			replaced = true
		} else {
			argv = append(argv, arg)
		}
	}
	if !replaced {
		argv = append(argv, prompt)
	}
	return argv, ""
}

func (a *customAdapter) Run(ctx context.Context, req HarnessRequest) (HarnessResult, error) {
	argv, stdin := a.BuildArgs(req)
	stdout, stderr, code, timedOut, err := runArgv(ctx, a.bin, argv, stdin, req)
	res := HarnessResult{Text: strings.TrimSpace(stdout), ExitCode: code, TimedOut: timedOut, RawStdout: stdout, RawStderr: stderr}
	if err != nil {
		return res, err
	}
	return res, nil
}

func isFlagIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-'
}

// ExtractLongFlags returns the deduplicated long flag names (e.g. "--model",
// "--print") emitted in argv prior to an optional "--" end-of-options marker.
// Attached values ("--print=<prompt>") are normalized to their flag name ("--print").
func ExtractLongFlags(argv []string) []string {
	seen := make(map[string]bool)
	var flags []string
	for _, tok := range argv {
		if tok == "--" {
			break
		}
		if !strings.HasPrefix(tok, "--") || len(tok) <= 2 {
			continue
		}
		name := tok
		if eq := strings.IndexByte(name, '='); eq > 0 {
			name = name[:eq]
		}
		if !seen[name] {
			seen[name] = true
			flags = append(flags, name)
		}
	}
	return flags
}

// HelpContainsFlag reports whether helpText documents flag as a whole flag token,
// preventing prefix false positives such as "--model" matching "--mode".
func HelpContainsFlag(helpText, flag string) bool {
	if flag == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(helpText[start:], flag)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(flag)
		beforeOK := pos == 0 || !isFlagIdentByte(helpText[pos-1])
		afterOK := end == len(helpText) || !isFlagIdentByte(helpText[end])
		if beforeOK && afterOK {
			return true
		}
		start = pos + 1
	}
}

// HelpProbeArgs returns the argument list to retrieve flag help from adapter's
// underlying binary (e.g. ["exec", "--help"] for codex, ["--help"] for agy).
func HelpProbeArgs(adapter HarnessAdapter) []string {
	argv, _ := adapter.BuildArgs(HarnessRequest{Prompt: "probe"})
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		return []string{argv[0], "--help"}
	}
	return []string{"--help"}
}

// verifyAgyArgvStructure enforces the structural anti-hijack contract for agy:
// "--mode auto" must precede an attached "--print=<prompt>" token, and bare
// "--print" is forbidden so it can never swallow "--mode".
func verifyAgyArgvStructure(argv []string) error {
	modeIdx := -1
	printIdx := -1
	for i, tok := range argv {
		if tok == "--print" {
			return fmt.Errorf("agy argv contains detached --print token at index %d (risk of swallowing subsequent flags): %q", i, argv)
		}
		if tok == "--mode" && i+1 < len(argv) && argv[i+1] == "auto" {
			modeIdx = i
		}
		if strings.HasPrefix(tok, "--print=") {
			if printIdx >= 0 {
				return fmt.Errorf("agy argv contains duplicate attached --print= tokens: %q", argv)
			}
			printIdx = i
		}
	}
	if modeIdx < 0 {
		return fmt.Errorf("agy argv missing required --mode auto pair: %q", argv)
	}
	if printIdx < 0 {
		return fmt.Errorf("agy argv missing required attached --print=<prompt> token: %q", argv)
	}
	if printIdx <= modeIdx+1 {
		return fmt.Errorf("agy argv emits --print=<prompt> at index %d before --mode auto at index %d: %q", printIdx, modeIdx, argv)
	}
	return nil
}

// VerifyHarnessFlagsForRequest verifies that every long flag emitted by
// adapter.BuildArgs(req) appears in helpText and satisfies adapter-specific
// structural flag-ordering invariants.
func VerifyHarnessFlagsForRequest(adapter HarnessAdapter, req HarnessRequest, helpText string) error {
	if adapter == nil {
		return errors.New("nil harness adapter")
	}
	argv, _ := adapter.BuildArgs(req)
	var missing []string
	for _, flag := range ExtractLongFlags(argv) {
		if !HelpContainsFlag(helpText, flag) {
			missing = append(missing, flag)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("harness %q emitted long flag(s) absent from binary --help: %s (argv=%q)",
			adapter.Name(), strings.Join(missing, ", "), argv)
	}
	if adapter.Name() == "agy" {
		if err := verifyAgyArgvStructure(argv); err != nil {
			return err
		}
	}
	return nil
}

// VerifyHarnessFlags verifies adapter against real binary --help text using a
// representative request that exercises all documented optional flags.
func VerifyHarnessFlags(adapter HarnessAdapter, helpText string) error {
	req := HarnessRequest{
		SystemPrompt:     "system-contract-probe",
		Prompt:           "--mode plan contract-probe-prompt",
		Model:            "probe-model",
		Tools:            []string{"Read"},
		OnlyTools:        true,
		NoSessionPersist: true,
		NoMCP:            true,
		MCPConfig:        "/tmp/probe-mcp.json",
		WardenMode:       WardenEnforce,
		WardenHooks:      `{"hooks":{}}`,
	}
	return VerifyHarnessFlagsForRequest(adapter, req, helpText)
}
