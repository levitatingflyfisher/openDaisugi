package sprig

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/pando"
)

// CLI is sprig's automatable and interactive entry point, built to clig.dev:
// the answer goes to stdout, status and errors go to stderr; --json for
// machines; real exit codes (0 ok, 1 runtime error, 2 usage error, 3 warden
// denial); bare TTY opens interactive chat while piped stdin reads a task.
type CLI struct {
	Version    string
	NewModel   func(ModelOptions) (Model, error) // the pluggable backend; nil = an honest "not wired" error
	PandoLine  func(task, answer string, history []Message) string
	RouteProbe *RouteProbe // optional probe override for --route auto tests

	// StdinIsTTY and StderrIsTTY optionally override TTY detection for unit tests.
	StdinIsTTY  *bool
	StderrIsTTY *bool
}

// ModelOptions is what the command line sets on the backend.
type ModelOptions struct {
	// Model is --model: the model to ask. Empty keeps the backend's default.
	Model string
	// Tools is the wall from --tools, in sprig's order: the only tools the
	// backend offers the model.
	Tools []string
	// Key is the provider key read from --key-fd; KeySet says one was
	// read. With KeySet, the backend reads no key from the environment.
	Key    string
	KeySet bool
	// Wire is the model wire: claude-code, anthropic, openai, agy, or opencode.
	Wire string
	// BaseURL is --base-url: the server for the anthropic or openai wire.
	// Empty keeps the wire's default.
	BaseURL string
	// NoTools is --tools none: the backend offers the model no tool at
	// all. Tools is then empty.
	NoTools bool
	// System is the bytes of --system-file; SystemSet says a file was
	// read. With SystemSet they replace sprig's own system prompt.
	System    string
	SystemSet bool
	// Extra are the tools of the MCP servers sprig runs itself (the
	// anthropic and openai wires).
	Extra []MCPToolDef
	// MCPConfig is the --mcp-config JSON and MCPServers the server names,
	// for the claude-code wire, where claude runs the servers.
	MCPConfig  string
	MCPServers []string
	// AllowRestrictedOriginWeights explicitly unlocks restricted-origin models
	// under OriginGuard (--allow-restricted-origin-weights).
	AllowRestrictedOriginWeights bool
	// MediaGuard carries fail-closed media egress policy for API wires.
	MediaGuard *MediaGuard
	// ThinkingLevel is --thinking-level (low|medium|high|xhigh, default high on gemini).
	ThinkingLevel string
	// CachedContent is --cached-content: optional Gemini cachedContents/... handle.
	CachedContent string
	// Stream enables streaming wire responses (:streamGenerateContent?alt=sse on gemini).
	Stream bool
	// DryRun runs a deterministic in-process fake Gemini wire with zero API key / network.
	DryRun bool
}

// Wires are the model wires --wire takes, in the order the help names them.
var Wires = []string{"claude-code", "anthropic", "openai", "gemini", "agy", "opencode"}

// usageKeys are the --json usage keys, the names the Messages API and
// claude -p give the four token counts.
var usageKeys = []struct {
	key string
	get func(Usage) int
}{
	{"input_tokens", func(u Usage) int { return u.Fresh }},
	{"output_tokens", func(u Usage) int { return u.Out }},
	{"cache_read_input_tokens", func(u Usage) int { return u.CacheRead }},
	{"cache_creation_input_tokens", func(u Usage) int { return u.CacheWrite }},
	{"thought_tokens", func(u Usage) int { return u.Thoughts }},
}

// usageSum adds the token counts of every assistant turn. A count no turn
// reported (a zero sum) is left out.
func usageSum(history []Message) map[string]int {
	sum := map[string]int{}
	for _, k := range usageKeys {
		n := 0
		for _, m := range history {
			if m.Role == "assistant" {
				n = satAdd(n, k.get(m.Usage))
			}
		}
		if n != 0 {
			sum[k.key] = n
		}
	}
	return sum
}

// isCharDeviceFile checks whether r/w is an interactive terminal using stdlib
// FileInfo (zero external dependencies).
func isCharDeviceFile(v any) bool {
	f, ok := v.(*os.File)
	if !ok || f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func (c *CLI) stdinIsTTY(stdin io.Reader) bool {
	if c != nil && c.StdinIsTTY != nil {
		return *c.StdinIsTTY
	}
	return isCharDeviceFile(stdin)
}

func (c *CLI) stderrIsTTY(stderr io.Writer) bool {
	if c != nil && c.StderrIsTTY != nil {
		return *c.StderrIsTTY
	}
	return isCharDeviceFile(stderr)
}

func (c *CLI) isDefaultModelFunc() bool {
	if c == nil || c.NewModel == nil {
		return true
	}
	return reflect.ValueOf(c.NewModel).Pointer() == reflect.ValueOf(DefaultNewModel).Pointer()
}

// multiStringFlag collects repeatable flag values (also splitting commas).
type multiStringFlag struct {
	values []string
}

func (m *multiStringFlag) String() string { return strings.Join(m.values, ",") }
func (m *multiStringFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			m.values = append(m.values, part)
		}
	}
	return nil
}

// repeatStringFlag collects repeatable flag values without splitting commas.
type repeatStringFlag struct {
	values []string
}

func (r *repeatStringFlag) String() string { return strings.Join(r.values, ",") }
func (r *repeatStringFlag) Set(v string) error {
	trimmed := strings.TrimSpace(v)
	if trimmed != "" {
		r.values = append(r.values, trimmed)
	}
	return nil
}

// wardenFlag parses --warden, --warden=enforce|audit|off, --warden=true|false.
type wardenFlag struct {
	mode     string // enforce | audit | off
	raw      string // exact spelling given (for notice compatibility)
	explicit bool
}

func (w *wardenFlag) String() string {
	if w.mode == "" {
		return "enforce"
	}
	return w.mode
}

func (w *wardenFlag) IsBoolFlag() bool { return true }

func (w *wardenFlag) Set(v string) error {
	low := strings.ToLower(strings.TrimSpace(v))
	w.raw = low
	w.explicit = true
	switch low {
	case "", "true", "1", "enforce":
		w.mode = "enforce"
	case "audit":
		w.mode = "audit"
	case "false", "0", "off":
		w.mode = "off"
	default:
		return fmt.Errorf("invalid --warden value %q; expected enforce, audit, or off", v)
	}
	return nil
}

// normalizeCLIArgs rewrites space-separated `--warden audit` / `--warden enforce` /
// `--warden off` before flag.FlagSet.Parse so IsBoolFlag() accepts both
// `--warden=audit` and `--warden audit` as well as bare `--warden`.
func normalizeCLIArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		if (a == "--warden" || a == "-warden") && i+1 < len(args) {
			next := strings.ToLower(strings.TrimSpace(args[i+1]))
			switch next {
			case "enforce", "audit", "off", "true", "false":
				out = append(out, "--warden="+next)
				i++
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

// printPrimaryHelp writes the crisp 1-screen grouped help to w.
func printPrimaryHelp(w io.Writer) {
	fmt.Fprint(w, `sprig - run a coding agent on one task or conversation

Usage:
  sprig [flags] "<task>"          Run one task (answer on stdout, logs on stderr)
  sprig chat [name]               Start an interactive conversation
  sprig resume [id]               Continue the latest conversation here
  sprig room <name> [msg]         Watch or post to a shared room
  sprig list | doctor             Inspect sessions or check host setup

Examples:
  sprig "add a unit test for parse_url"
  git diff | sprig "review for edge cases"
  sprig chat --room release-qa
  sprig --json "list TODOs" | jq -r .answer

Run & Routing:
  --route MODE       Backend: auto, gemini, agy, claude, opencode, local (default: auto)
  -m, --model NAME   Model override (local defaults: gemma4:e4b, llama-3.2-vision, pixtral)
  --attach REF       Attach image/media file path or media://sha256:... handle (repeatable)
  --profile NAME     Load a built-in (default, freehand) or config.yaml profile
  --persona SLUG     Load a stateless SoulSpec persona (~/.opendaisugi/personas/<slug>)
  --max-turns N      Stop after N model turns (default: 20)

Safety & Context:
  --warden MODE      Tool guard: enforce, audit, off (default: enforce)
  --tools LIST       Allowed tools: read,write,edit,bash,help or none
  --pando MODE       Memory: off, read, write (default: env or off)
  --room NAME        Attach this conversation to a shared room

Output:
  --json             Emit structured JSON on stdout
  -s, --silent       Suppress stderr status lines
  --no-color         Disable ANSI color (also honors NO_COLOR)
  --version          Print version and exit

Run 'sprig help advanced' for plumbing flags (--wire, --warden-cmd, --key-fd,
--session-dir, --base-url, --mcp-config, --context-ceiling, --step-timeout).
`)
}

// printAdvancedHelp documents low-level plumbing flags kept out of the 1-screen primary help.
func printAdvancedHelp(w io.Writer) {
	fmt.Fprint(w, `sprig advanced - plumbing flags and environment variables

Routing & API:
  --wire NAME            Direct wire (claude-code, anthropic, openai, gemini, agy, opencode)
  --base-url URL         Override endpoint for anthropic, openai, or gemini wire
  --thinking-level LVL   Gemini reasoning depth: low, medium, high, xhigh (default: high)
  --cached-content REF   Optional Gemini cachedContents/... prefix handle
  --stream               Use streaming API endpoint (:streamGenerateContent?alt=sse)
  --dry-run              Run deterministic in-process fake Gemini wire (zero API key/network)
  --key-fd N             Read provider key from file descriptor N (>=3); ignores env keys
  --system-file PATH     Replace sprig's system prompt with file bytes
  --attach REF           Attach image/audio/video/PDF path or media://sha256:... handle (repeatable)
  --attach-b64 SPEC      Attach inline base64 payload as <mime>:<b64> or data URI (repeatable)
  --private-media        Mark attached media private (local-only; hard-blocked from cloud wires)
  --raw-video            Send raw video on video-capable wires instead of 3x3 storyboards
  --mm-fold-after N      Fold visual turns older than N turns (MM-ContextFold, default: 4, 0=off)
  --tool-fold            Fold verbose tool outputs with lossless expand_ref pointers (env: SPRIG_TOOL_FOLD)
  --pretriage            Run local Western pre-triage classifier (Gemma 4 E2B/E4B vs frontier)
  --telemetry            Include roofline harness_telemetry in --json output and session trace
  --allow-restricted-origin-weights
                         Explicitly unlock restricted-origin model weights blocked by OriginGuard
                         (also via DAISUGI_ALLOW_RESTRICTED_ORIGIN_MODELS=1)

Sessions & Memory:
  --session-dir DIR      Override session tree directory (default: $XDG_STATE_HOME/sprig/sessions)
  --session ID           Explicit session id for a new session
  --resume ID            Resume a specific session id
  --pando-store STORE    Explicit Pando store name (or 'none')
  --pando-line TEXT      One-line self-summary for Pando L=0 node ('ask' prompts model)
  --readonly             Read Pando memory without writing this run

Warden, MCP & Limits:
  --warden-cmd CMD       Override warden command (default: daisugi warden check)
  --warden-narrow PATH   A second envelope every call must also pass (set by a parent)
  --mcp-config JSON      MCP server config file or inline JSON (stdio or Streamable HTTP)
  --mcp-lean             Strip verbose MCP tool descriptions (env: SPRIG_MCP_LEAN)
  --skill-dir DIR        Skill directory to scan for SKILL.md frontmatter (alias: --skills-dir)
  --skills-dir DIR       Skill directory to scan for SKILL.md frontmatter (repeatable)
  --hooks-config PATH    Deterministic pre_tool/post_tool hook config JSON (fail-closed)
  --no-agents-md         Disable automatic hierarchical AGENTS.md loading
  --max-tokens N         Token budget across the run (-1 = unlimited)
  --max-context-tokens N Hard single-turn context ceiling (default: 1000000 gemini, 180000/950000 anthropic, 240000 openai)
  --context-ceiling N    Alias for --max-context-tokens (env: SPRIG_CONTEXT_CEILING)
  --soft-compact-tokens N Advisory Pando zoom rotation threshold (recommended: 160000 on gemini-4-neon; default: 0 = off)
  --step-timeout SEC     Kill a bash tool call past N seconds (env: SPRIG_STEP_TIMEOUT_S)
  --scrub-env LIST       Comma-separated extra env vars scrubbed from child processes
  --tree-cmd CMD         Command used by the spawn tool (daisugi tree run)
  --spawn-keys-fd N      File descriptor carrying resolved profile keys for spawn

Exit codes:
  0  Success
  1  Runtime or backend error
  2  Usage or flag error
  3  Warden or approval denial
`)
}

// parsePandoMode parses --pando=off|read|write or --pando=STORE:read|write.
func parsePandoMode(raw string) (store string, readOnly bool, explicitOff bool, err error) {
	v := strings.TrimSpace(raw)
	low := strings.ToLower(v)
	switch low {
	case "off", "none":
		return "", false, true, nil
	case "read":
		return "", true, false, nil
	case "write":
		return "", false, false, nil
	}
	if idx := strings.LastIndex(v, ":"); idx > 0 {
		st := strings.TrimSpace(v[:idx])
		mode := strings.ToLower(strings.TrimSpace(v[idx+1:]))
		switch mode {
		case "read":
			return st, true, false, nil
		case "write":
			return st, false, false, nil
		}
	}
	return "", false, false, fmt.Errorf("invalid --pando value %q; expected off, read, write, or STORE:read|write", raw)
}

// Run dispatches subcommands or executes one task and returns an exit code
// (0 ok, 1 runtime error, 2 usage/flag error, 3 warden/approval denial).
func (c *CLI) Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Nothing a tool started outlives sprig, however it ends (MX-R-8).
	defer KillToolGroups()
	defer onSignalKillToolGroups()()

	if len(args) > 0 {
		switch args[0] {
		case "-h", "--help":
			printPrimaryHelp(stdout)
			return 0
		case "help":
			if len(args) > 1 && strings.EqualFold(args[1], "advanced") {
				printAdvancedHelp(stdout)
				return 0
			}
			printPrimaryHelp(stdout)
			return 0
		case "chat":
			return c.runChatSubcommand("chat", args[1:], stdin, stdout, stderr)
		case "resume":
			return c.runChatSubcommand("resume", args[1:], stdin, stdout, stderr)
		case "list":
			return c.runListSubcommand(args[1:], stdout, stderr)
		case "room":
			return runRoomCLI(args[1:], stdin, stdout, stderr)
		case "doctor":
			var probe RouteProbe
			if c.RouteProbe != nil {
				probe = *c.RouteProbe
			}
			return runDoctor(args[1:], stdout, stderr, probe)
		}
	}

	return c.runOneShot(args, stdin, stdout, stderr, false)
}

func (c *CLI) runListSubcommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sprig list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "emit JSON")
	dirFlag := fs.String("session-dir", DefaultSessionDir(), "session directory")
	limit := fs.Int("limit", 20, "maximum sessions to display")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	sessions, err := ListSessions(*dirFlag)
	if err != nil {
		fmt.Fprintln(stderr, "sprig list:", err)
		return 1
	}
	if *limit > 0 && len(sessions) > *limit {
		sessions = sessions[:*limit]
	}
	if *jsonOut {
		if sessions == nil {
			sessions = []SessionMeta{}
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"sessions": sessions})
		return 0
	}
	if len(sessions) == 0 {
		fmt.Fprintln(stdout, "No saved sessions yet. Run 'sprig chat' or 'sprig \"<task>\"' to start one.")
		return 0
	}
	for _, s := range sessions {
		backend := s.Backend
		if backend == "" {
			backend = s.Wire
		}
		if backend == "" {
			backend = "-"
		}
		title := s.Title
		if title == "" && s.Cwd != "" {
			title = filepath.Base(s.Cwd)
		}
		fmt.Fprintf(stdout, "%-16s %-10s %3d turns  %s\n", s.ID, backend, s.Turns, title)
	}
	return 0
}

func (c *CLI) runOneShot(args []string, stdin io.Reader, stdout, stderr io.Writer, fromChat bool) int {
	normArgs := normalizeCLIArgs(args)
	fs := flag.NewFlagSet("sprig", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print the version and exit")
	jsonOut := fs.Bool("json", false, "emit the result as JSON")
	silent := fs.Bool("silent", false, "suppress stderr status lines")
	silentShort := fs.Bool("s", false, "suppress stderr status lines")
	noColor := fs.Bool("no-color", false, "disable ANSI color")
	wf := &wardenFlag{mode: "enforce"}
	fs.Var(wf, "warden", "tool guard: enforce, audit, off (default: enforce)")
	maxTurns := fs.Int("max-turns", 20, "stop after N model turns")
	maxTokens := fs.Int("max-tokens", -1, "token budget across the run (-1 = unlimited)")
	contextCeiling := fs.Int("context-ceiling", contextCeilingFromEnv(), "hard single-turn context ceiling")
	maxContextTokens := fs.Int("max-context-tokens", -1, "hard single-turn context ceiling (wire/model-aware default)")
	softCompactTokens := fs.Int("soft-compact-tokens", 0, "advisory soft compaction token threshold (0 = off)")
	mcpLean := fs.Bool("mcp-lean", mcpLeanFromEnv(), "strip verbose MCP tool descriptions")
	wardenCmd := fs.String("warden-cmd", DefaultWardenCmd(), "the warden command")
	sessionDir := fs.String("session-dir", "", "session tree directory")
	sessionID := fs.String("session", "", "session id")
	resume := fs.String("resume", "", "resume this session id")
	titleFlag := fs.String("title", "", "conversation title")
	tools := fs.String("tools", strings.Join(AllToolNames, ","), "allowed tools")
	systemFile := fs.String("system-file", "", "system prompt file")
	modelName := fs.String("model", "", "model override")
	modelShort := fs.String("m", "", "model override")
	keyFd := fs.Int("key-fd", -1, "read provider key from fd")
	wire := fs.String("wire", "", "model wire: gemini, anthropic, openai, claude-code, agy, opencode")
	routeFlag := fs.String("route", "", "backend router: auto, gemini, agy, claude, opencode, local")
	thinkingLevelFlag := fs.String("thinking-level", "", "Gemini thinking_level: low, medium, high, xhigh (default: high)")
	cachedContentFlag := fs.String("cached-content", "", "optional Gemini cachedContents/... handle")
	streamFlag := fs.Bool("stream", false, "stream responses over SSE (:streamGenerateContent?alt=sse)")
	dryRunFlag := fs.Bool("dry-run", false, "run deterministic in-process fake Gemini wire (zero API key/network)")
	hooksConfigFlag := fs.String("hooks-config", "", "deterministic pre_tool/post_tool hook config JSON file")
	profileFlag := fs.String("profile", "", "agent profile from config.yaml")
	personaFlag := fs.String("persona", "", "stateless SoulSpec persona slug")
	wardenNarrow := fs.String("warden-narrow", "", "a second envelope file every call must also pass")
	baseURL := fs.String("base-url", "", "API base URL")
	treeCmd := fs.String("tree-cmd", "", "spawn tool command")
	spawnKeysFd := fs.Int("spawn-keys-fd", -1, "profile keys fd for spawn")
	mcpConfig := fs.String("mcp-config", "", "MCP servers JSON or path")
	skillsDirs := &multiStringFlag{}
	fs.Var(skillsDirs, "skills-dir", "skill directory to scan for SKILL.md frontmatter (repeatable)")
	fs.Var(skillsDirs, "skill-dir", "skill directory to scan for SKILL.md frontmatter (repeatable)")
	attachRefs := &repeatStringFlag{}
	fs.Var(attachRefs, "attach", "attach file path or media://sha256:... handle (repeatable)")
	attachB64Refs := &repeatStringFlag{}
	fs.Var(attachB64Refs, "attach-b64", "attach inline base64 payload as <mime>:<b64> or data URI (repeatable)")
	privateMedia := fs.Bool("private-media", false, "tag attached media private (local-only; hard-blocked from cloud wires)")
	rawVideo := fs.Bool("raw-video", false, "pass raw video directly on video-capable wires instead of 3x3 storyboards")
	mmFoldAfter := fs.Int("mm-fold-after", DefaultMMFoldAfter, "fold visual turns older than N turns (MM-ContextFold; 0 disables)")
	toolFoldFlag := fs.Bool("tool-fold", toolFoldFromEnv(), "fold verbose tool outputs with expand_ref recovery pointers")
	preTriageFlag := fs.Bool("pretriage", false, "classify task complexity for Western local Gemma 4 pre-triage vs frontier escalation")
	telemetryFlag := fs.Bool("telemetry", false, "emit roofline harness_telemetry in --json output and session trace")
	allowRestrictedOrigin := fs.Bool("allow-restricted-origin-weights", false, "unlock restricted-origin model weights blocked by OriginGuard")
	noAgentsMD := fs.Bool("no-agents-md", false, "disable automatic hierarchical AGENTS.md loading")
	stepTimeout := fs.Int("step-timeout", stepCapFromEnv(), "bash call timeout in seconds")
	scrubEnv := fs.String("scrub-env", "", "extra env vars to scrub")
	pandoFlag := fs.String("pando", "", "memory mode: off, read, write, or STORE:read|write")
	pandoStore := fs.String("pando-store", "", "Pando store name")
	pandoLine := fs.String("pando-line", "", "Pando L=0 self-summary line")
	readOnly := fs.Bool("readonly", false, "read Pando memory without writing")
	roomFlag := fs.String("room", "", "attach this run to a Willow room")
	rpcMode := fs.Bool("rpc", false, "persistent NDJSON stdin/stdout RPC session mode")

	fs.Usage = func() { printPrimaryHelp(stderr) }
	if err := fs.Parse(normArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, c.Version)
		return 0
	}
	if *modelName == "" && *modelShort != "" {
		*modelName = *modelShort
	}
	isSilent := *silent || *silentShort
	useColor := !*noColor && os.Getenv("NO_COLOR") == "" && c.stderrIsTTY(stderr)
	showTTYStatus := c.stderrIsTTY(stderr) && !*jsonOut && !isSilent

	emitStatus := func(msg string) {
		if !showTTYStatus {
			return
		}
		if useColor {
			fmt.Fprintf(stderr, "\x1b[2m%s\x1b[0m\n", msg)
		} else {
			fmt.Fprintln(stderr, msg)
		}
	}

	// Bare `sprig` on an interactive TTY opens `sprig chat` instead of hanging
	// on io.ReadAll(stdin).
	rawPos := fs.Args()
	if !fromChat && !*rpcMode && len(rawPos) == 0 && c.stdinIsTTY(stdin) {
		return c.runChatSubcommand("chat", args, stdin, stdout, stderr)
	}

	key, keySet := "", false
	if *keyFd >= 0 {
		k, err := ReadKeyFd("--key-fd", *keyFd)
		if err != nil {
			fmt.Fprintln(stderr, "sprig:", err)
			return 2
		}
		if k == "" {
			fmt.Fprintf(stderr, "sprig: --key-fd %d held no key\n", *keyFd)
			return 2
		}
		if KeyHasControl(k) {
			fmt.Fprintf(stderr, "sprig: --key-fd %d held a key with a control character\n", *keyFd)
			return 2
		}
		key, keySet = k, true
	}
	var spawnKeys []byte
	if *spawnKeysFd >= 0 {
		k, err := ReadKeyFd("--spawn-keys-fd", *spawnKeysFd)
		if err != nil {
			fmt.Fprintln(stderr, "sprig:", err)
			return 2
		}
		spawnKeys = []byte(k)
	}
	// No process sprig starts inherits a descriptor above 2, and none
	// gets a key variable or a --scrub-env name.
	CloseInheritedFds()
	scrubList := strings.Split(*scrubEnv, ",")
	var persona *PersonaConfig
	if *personaFlag != "" {
		var err error
		persona, err = loadPersonaConfig(*personaFlag, os.Getenv)
		if err != nil {
			fmt.Fprintln(stderr, "sprig: --persona:", err)
			return 2
		}
	}
	// narrow is the envelope file every call must pass as well as the
	// warden's own: the persona's, or the one a parent hands its child.
	narrow := ""
	if persona != nil {
		narrow = persona.EnvelopePath
	}
	if *wardenNarrow != "" {
		if narrow != "" {
			fmt.Fprintln(stderr, "sprig: --warden-narrow: the persona already has a warden envelope; give one, not both")
			return 2
		}
		p, err := narrowFile(*wardenNarrow)
		if err != nil {
			fmt.Fprintln(stderr, "sprig: --warden-narrow:", err)
			return 2
		}
		narrow = p
	}
	if narrow != "" && wf.mode == "off" {
		// A narrowing envelope is only kept by the warden: with it off, the
		// promise in a persona's SOUL.md would be false.
		fmt.Fprintf(stderr, "sprig: %s is a warden envelope this run must keep; it cannot run with --warden=%s\n", narrow, wf.raw)
		return 2
	}
	effectiveProfile := *profileFlag
	if effectiveProfile == "" && persona != nil && persona.SprigProfile != "" && persona.SprigProfile != "default" {
		effectiveProfile = persona.SprigProfile
	}
	var prof *ProfileConfig
	if effectiveProfile != "" {
		var err error
		prof, err = loadProfileConfig(effectiveProfile, os.Getenv)
		if err != nil {
			fmt.Fprintln(stderr, "sprig: --profile:", err)
			return 2
		}
		if prof.KeyEnv != "" {
			scrubList = append(scrubList, prof.KeyEnv)
			if !keySet {
				v := os.Getenv(prof.KeyEnv)
				if v == "" {
					fmt.Fprintf(stderr, "sprig: --profile: agent profile %q names %s, which is not set\n", effectiveProfile, prof.KeyEnv)
					return 2
				}
				if KeyHasControl(v) {
					fmt.Fprintf(stderr, "sprig: --profile: %s held a key with a control character\n", prof.KeyEnv)
					return 2
				}
				key, keySet = v, true
			}
		}
	}
	SetScrubEnv(scrubList)

	toolsExplicit := false
	contextCeilingExplicit := false
	maxContextExplicit := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "tools":
			toolsExplicit = true
		case "context-ceiling":
			contextCeilingExplicit = true
		case "max-context-tokens":
			maxContextExplicit = true
		}
	})
	if maxContextExplicit && *maxContextTokens < 0 {
		fmt.Fprintln(stderr, "sprig: --max-context-tokens must be >= 0")
		return 2
	}
	if *softCompactTokens < 0 {
		fmt.Fprintln(stderr, "sprig: --soft-compact-tokens must be >= 0")
		return 2
	}
	effectiveThinkingLevel := ""
	if strings.TrimSpace(*thinkingLevelFlag) != "" {
		tl, terr := NormalizeThinkingLevel(*thinkingLevelFlag)
		if terr != nil {
			fmt.Fprintln(stderr, "sprig:", terr)
			return 2
		}
		effectiveThinkingLevel = tl
	}
	var hooksRunner *HooksRunner
	if strings.TrimSpace(*hooksConfigFlag) != "" {
		var herr error
		hooksRunner, herr = LoadHooksConfig(*hooksConfigFlag)
		if herr != nil {
			fmt.Fprintln(stderr, "sprig:", herr)
			return 2
		}
	}
	effectiveTools := *tools
	if !toolsExplicit && prof != nil && prof.Tools != "" {
		effectiveTools = prof.Tools
	}
	noTools := effectiveTools == "none"
	var wall []string
	if !noTools {
		var err error
		if wall, err = ParseToolWall(effectiveTools); err != nil {
			fmt.Fprintln(stderr, "sprig:", err)
			return 2
		}
	}
	system, systemSet := "", false
	if *systemFile != "" {
		b, err := os.ReadFile(*systemFile)
		if err != nil {
			fmt.Fprintf(stderr, "sprig: --system-file: cannot read %s: %v\n", *systemFile, err)
			return 2
		}
		system, systemSet = string(b), true
	} else if persona != nil && persona.SystemPrompt != "" {
		if prof != nil && prof.SystemPrompt != "" {
			system = persona.SystemPrompt + "\n\n" + prof.SystemPrompt
		} else {
			system = persona.SystemPrompt
		}
		systemSet = true
	} else if prof != nil && prof.SystemPrompt != "" {
		system, systemSet = prof.SystemPrompt, true
	}
	var mcpSpecs []MCPServerSpec
	mcpJSON := ""
	if *mcpConfig != "" {
		var err error
		if mcpSpecs, mcpJSON, err = ParseMCPConfig(*mcpConfig); err != nil {
			fmt.Fprintln(stderr, "sprig:", err)
			return 2
		}
		for _, spec := range mcpSpecs {
			if len(spec.HeaderEnvVars) > 0 {
				AddScrubEnv(spec.HeaderEnvVars)
			}
		}
	}
	if slices.Contains(wall, "spawn") {
		if len(strings.Fields(*treeCmd)) == 0 {
			fmt.Fprintln(stderr, "sprig: --tools: spawn needs --tree-cmd")
			return 2
		}
		if *sessionID == "" && *resume == "" {
			fmt.Fprintln(stderr, "sprig: --tools: spawn needs --session, the parent of each child")
			return 2
		}
	}
	if *routeFlag != "" && *wire != "" {
		fmt.Fprintln(stderr, "sprig: --route and --wire cannot be combined; pick one")
		return 2
	}
	if *roomFlag != "" {
		if _, err := ValidateRoomName(*roomFlag); err != nil {
			fmt.Fprintln(stderr, "sprig: --room:", err)
			return 2
		}
	}

	// Parse task & piped stdin BEFORE probing backends so empty usage fails fast with exit 2.
	task := ""
	if !*rpcMode {
		task = strings.TrimSpace(strings.Join(rawPos, " "))
		if task == "" || task == "-" {
			if stdin != nil && !c.stdinIsTTY(stdin) {
				b, _ := io.ReadAll(stdin)
				task = strings.TrimSpace(string(b))
			}
		} else if !fromChat && stdin != nil && !c.stdinIsTTY(stdin) {
			if piped := readPipedContextNonStalling(stdin); piped != "" {
				task = piped + "\n\n" + task
			}
		}
		if task == "" {
			fmt.Fprintln(stderr, "sprig: no task given. Pass a task argument, pipe stdin, or run 'sprig chat'.")
			fmt.Fprintln(stderr, "try: sprig --help")
			return 2
		}
	}

	// Determine effective session directory (default: XDG state dir) and inspect
	// any pinned backend on resume before resolving the route.
	explicitSessionDir := *sessionDir != ""
	effectiveSessionDir := *sessionDir
	if strings.EqualFold(effectiveSessionDir, "none") {
		effectiveSessionDir = ""
		explicitSessionDir = false
	} else if effectiveSessionDir == "" {
		effectiveSessionDir = DefaultSessionDir()
	}

	var resumedMeta SessionMeta
	if *resume != "" {
		if effectiveSessionDir == "" {
			fmt.Fprintln(stderr, "sprig: --resume needs a session store (--session-dir)")
			return 2
		}
		if err := ValidateSessionID(*resume); err != nil {
			fmt.Fprintln(stderr, "sprig: --resume:", err)
			return 2
		}
		metaPath := filepath.Join(effectiveSessionDir, *resume+".jsonl")
		meta, err := ReadSessionMeta(metaPath)
		if err != nil {
			fmt.Fprintf(stderr, "sprig: --resume: session %q not found in %s (%v)\n", *resume, effectiveSessionDir, err)
			return 1
		}
		resumedMeta = meta
	}

	// Immediate <100ms feedback on TTY stderr before probing or dialing backends.
	if *routeFlag == "" || strings.EqualFold(*routeFlag, "auto") {
		emitStatus("sprig: finding backend...")
	}

	// Routing precedence: flag > env > pinned session > profile > auto default.
	w := *wire
	resolvedBase := *baseURL
	resolvedModel := *modelName
	resolvedBackend := ""
	if w != "" && showTTYStatus {
		emitStatus("sprig: notice: --wire is deprecated; use --route instead")
	}
	if resolvedBase == "" && prof != nil {
		resolvedBase = prof.BaseURL
	}
	if resolvedModel == "" && prof != nil {
		resolvedModel = prof.Model
	}

	var probe RouteProbe
	if c.RouteProbe != nil {
		probe = *c.RouteProbe
	}

	switch {
	case *routeFlag != "":
		decision, err := ResolveRoute(*routeFlag, resolvedBase, resolvedModel, probe)
		if err != nil {
			fmt.Fprintln(stderr, "sprig: --route:", err)
			if strings.EqualFold(*routeFlag, "auto") {
				return 1
			}
			return 2
		}
		w = decision.Wire
		resolvedBackend = decision.Backend
		resolvedBase = decision.BaseURL
		resolvedModel = decision.Model
	case w != "":
		resolvedBackend = RouteForWire(w)
	case *dryRunFlag:
		w = "gemini"
		resolvedBackend = "gemini"
	case os.Getenv("SPRIG_BACKEND") != "":
		switch os.Getenv("SPRIG_BACKEND") {
		case "api":
			w = "anthropic"
		case "gemini":
			w = "gemini"
		case "agy":
			w = "agy"
		case "opencode":
			w = "opencode"
		case "local":
			decision, _ := ResolveRoute("local", resolvedBase, resolvedModel, probe)
			w = decision.Wire
			resolvedBase = decision.BaseURL
			resolvedModel = decision.Model
		default:
			w = "claude-code"
		}
		resolvedBackend = RouteForWire(w)
	case resumedMeta.Backend != "" || resumedMeta.Wire != "":
		if resumedMeta.Backend != "" && slices.Contains(Routes, resumedMeta.Backend) && resumedMeta.Backend != "auto" {
			decision, err := ResolvePinnedRoute("", resumedMeta.Backend, resolvedBase, resolvedModel, probe)
			if err == nil {
				w = decision.Wire
				resolvedBackend = decision.Backend
				if resolvedBase == "" {
					resolvedBase = decision.BaseURL
				}
				if resolvedModel == "" {
					resolvedModel = decision.Model
				}
			}
		}
		if w == "" && resumedMeta.Wire != "" {
			w = resumedMeta.Wire
			resolvedBackend = RouteForWire(w)
		}
		if resolvedBase == "" && resumedMeta.BaseURL != "" {
			resolvedBase = resumedMeta.BaseURL
		}
		if resolvedModel == "" && resumedMeta.Model != "" {
			resolvedModel = resumedMeta.Model
		}
	case prof != nil && prof.Wire != "":
		w = prof.Wire
		resolvedBackend = RouteForWire(w)
	case *keyFd >= 0:
		// --key-fd supplies an API provider key, which agy/opencode do not consume.
		w = "claude-code"
		resolvedBackend = "claude"
	default:
		// Default to --route auto.
		decision, err := ResolveRoute("auto", resolvedBase, resolvedModel, probe)
		if err == nil {
			w = decision.Wire
			resolvedBackend = decision.Backend
			resolvedBase = decision.BaseURL
			resolvedModel = decision.Model
		} else if c.RouteProbe == nil && !c.isDefaultModelFunc() {
			// In-process test stub without a real backend binary on PATH.
			w = "claude-code"
			resolvedBackend = "claude"
		} else {
			fmt.Fprintln(stderr, "sprig:", err)
			return 1
		}
	}

	if !slices.Contains(Wires, w) {
		fmt.Fprintf(stderr, "sprig: --wire: unknown wire %q; the wires are %s\n", w, strings.Join(Wires, ", "))
		return 2
	}
	if resolvedBase == "" && prof != nil {
		resolvedBase = prof.BaseURL
	}
	if resolvedBase != "" && usesTextTools(w) {
		fmt.Fprintln(stderr, "sprig: --base-url needs --wire anthropic, --wire openai, or --wire gemini")
		return 2
	}
	if *keyFd >= 0 && (w == "agy" || w == "opencode") {
		fmt.Fprintf(stderr, "sprig: --key-fd is not used with --wire %s\n", w)
		return 2
	}
	if resolvedModel == "" && prof != nil {
		resolvedModel = prof.Model
	}
	if w == "gemini" && resolvedModel == "" {
		resolvedModel = DefaultGeminiModel
	}
	if (w == "gemini" || *dryRunFlag) && effectiveThinkingLevel == "" {
		effectiveThinkingLevel = DefaultGeminiThinkingLevel
	}
	if err := CheckModelOrigin(resolvedModel, *allowRestrictedOrigin); err != nil {
		fmt.Fprintln(stderr, "sprig:", err)
		return 1
	}
	if resolvedBackend == "" {
		resolvedBackend = w
	}

	var attachedParts []ContentPart
	if len(attachRefs.values) > 0 || len(attachB64Refs.values) > 0 {
		mediaDir := DefaultMediaDir()
		for _, spec := range attachRefs.values {
			part, aerr := ResolveAttachment(mediaDir, spec)
			if aerr != nil {
				fmt.Fprintf(stderr, "sprig: --attach %q: %v\n", spec, aerr)
				return 2
			}
			if *privateMedia {
				part.Sensitivity = "private"
			}
			attachedParts = append(attachedParts, part)
		}
		for _, spec := range attachB64Refs.values {
			part, aerr := ResolveBase64Attachment(mediaDir, spec)
			if aerr != nil {
				fmt.Fprintf(stderr, "sprig: --attach-b64: %v\n", aerr)
				return 2
			}
			if *privateMedia {
				part.Sensitivity = "private"
			}
			attachedParts = append(attachedParts, part)
		}
		adapted, aerr := AdaptPartsForWire(w, resolvedModel, attachedParts, MediaAdaptOptions{
			MediaDir: mediaDir,
			RawVideo: *rawVideo,
		})
		if aerr != nil {
			fmt.Fprintf(stderr, "sprig: media adapt: %v\n", aerr)
			return 1
		}
		attachedParts = adapted
	}

	// The run's session id: used by the session tree, the warden, and memory.
	runSID := *sessionID
	if runSID == "" {
		runSID = *resume
	}
	if runSID == "" {
		runSID = defaultSessionID()
	}

	// Parse --pando=off|read|write (or STORE:read|write) and merge with legacy flags.
	store := strings.TrimSpace(*pandoStore)
	pandoReadOnly := *readOnly
	explicitNone := strings.EqualFold(store, "none")
	if explicitNone {
		store = ""
	}
	if *pandoFlag != "" {
		pStore, pRO, pOff, perr := parsePandoMode(*pandoFlag)
		if perr != nil {
			fmt.Fprintln(stderr, "sprig:", perr)
			return 2
		}
		if pOff {
			explicitNone = true
			store = ""
		} else {
			if pStore != "" {
				store = pStore
			}
			pandoReadOnly = pRO
		}
	}
	if !explicitNone && store == "" && prof != nil {
		store = strings.TrimSpace(prof.PandoStore)
	}
	if !explicitNone && store == "" {
		store = strings.TrimSpace(os.Getenv(pando.StoreVar))
	}
	if !explicitNone && store == "" && *pandoFlag != "" && persona != nil && persona.PandoStore != "" {
		store = strings.TrimSpace(persona.PandoStore)
	}
	if !explicitNone && store == "" && *pandoFlag != "" {
		store = "default"
	}
	if strings.EqualFold(store, "none") {
		explicitNone = true
		store = ""
	}
	mem, notice, err := openPando(store, runSID, pandoReadOnly)
	if err != nil {
		fmt.Fprintln(stderr, "sprig: --pando-store:", err)
		return 2
	}
	if notice != "" {
		fmt.Fprintln(stderr, "sprig: "+notice)
	}
	askPandoLine := strings.EqualFold(strings.TrimSpace(*pandoLine), "ask")

	// Attach room context if --room is set (or inherited from resumed session).
	activeRoom := *roomFlag
	if activeRoom == "" && resumedMeta.Room != "" {
		activeRoom = resumedMeta.Room
	}
	roomsRoot := DefaultRoomsDir()
	promptTask := task
	if activeRoom != "" {
		if ctx := readRoomContext(roomsRoot, activeRoom, 10); ctx != "" {
			promptTask = ctx + "\nTask:\n" + task
		}
	}

	// Assemble hierarchical AGENTS.md and lazy SKILL.md frontmatter catalog into
	// the static prefix before model construction (100% KV prefix-cache stable).
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	isFreeHand := prof != nil && prof.FreeHand
	agentsMDBlock := ""
	if !*noAgentsMD && *systemFile == "" && !isFreeHand {
		agentsFiles := LoadAgentsMD(AgentsMDOptions{Cwd: cwd, Home: home, Getenv: os.Getenv})
		agentsMDBlock = FormatAgentsMD(agentsFiles)
	}
	var skillCatalog *SkillCatalog
	skillCatalogBlock := ""
	if *systemFile == "" && !noTools && (!isFreeHand || len(skillsDirs.values) > 0) {
		dirs := DefaultSkillDirs(cwd, skillsDirs.values, os.Getenv, home)
		if cat, serr := ScanSkillDirs(dirs); serr == nil && cat != nil && len(cat.Entries) > 0 {
			skillCatalog = cat
			skillCatalogBlock = cat.CatalogBlock()
		}
	}
	if agentsMDBlock != "" || skillCatalogBlock != "" {
		base := system
		if !systemSet {
			base = systemFor(wall, noTools, "", false)
			if usesTextTools(w) && !noTools {
				base = strings.SplitN(formatPromptFor(nil, wall), "\n", 2)[0]
			}
		}
		var parts []string
		if strings.TrimSpace(base) != "" {
			parts = append(parts, base)
		}
		if agentsMDBlock != "" {
			parts = append(parts, agentsMDBlock)
		}
		if skillCatalogBlock != "" {
			parts = append(parts, skillCatalogBlock)
		}
		system, systemSet = strings.Join(parts, "\n\n"), true
	}

	newModel := c.NewModel
	if newModel == nil {
		newModel = func(ModelOptions) (Model, error) {
			return nil, fmt.Errorf("no model backend configured")
		}
	}
	mediaGuard := &MediaGuard{
		MediaDir:              DefaultMediaDir(),
		ForcePrivate:          *privateMedia,
		AllowRestrictedOrigin: *allowRestrictedOrigin,
	}
	opts := ModelOptions{Model: resolvedModel, Tools: wall, Key: key, KeySet: keySet,
		Wire: w, BaseURL: resolvedBase, NoTools: noTools, System: system, SystemSet: systemSet,
		AllowRestrictedOriginWeights: *allowRestrictedOrigin, MediaGuard: mediaGuard,
		ThinkingLevel: effectiveThinkingLevel, CachedContent: strings.TrimSpace(*cachedContentFlag),
		Stream: *streamFlag, DryRun: *dryRunFlag}
	var memDefs []MCPToolDef
	var memTools map[string]Tool
	if mem != nil {
		memDefs, memTools = mem.tools()
		if *mcpLean {
			memDefs = LeanMCPToolDefs(memDefs)
		}
		if err := mem.logTask(task); err != nil {
			fmt.Fprintln(stderr, "sprig:", err)
		}
		base := system
		if !systemSet {
			base = systemFor(wall, noTools, "", false)
			if usesTextTools(w) && !noTools {
				base = strings.SplitN(formatPromptFor(nil, wall), "\n", 2)[0]
			}
		}
		opts.System, opts.SystemSet = mem.system(base, w, memDefs, askPandoLine), true
	}
	var mcp *MCPSet
	if len(mcpSpecs) > 0 {
		if w == "claude-code" {
			opts.MCPConfig = mcpJSON
			for _, s := range mcpSpecs {
				opts.MCPServers = append(opts.MCPServers, s.Name)
			}
		} else {
			var err error
			if mcp, err = StartMCPWithOptions(mcpSpecs, stderr, *mcpLean); err != nil {
				fmt.Fprintln(stderr, "sprig:", RedactKeys(err.Error(), collectRedactKeys(key)))
				return 1
			}
			defer mcp.Close()
			opts.Extra = mcp.Defs
		}
	}
	if !usesTextTools(w) {
		opts.Extra = append(opts.Extra, memDefs...)
	}
	if skillCatalog != nil && len(skillCatalog.Entries) > 0 {
		opts.Extra = append(opts.Extra, ReadSkillToolDef())
	}
	var scratchStore *ScratchRefStore
	var toolFoldOpts *ToolFoldOptions
	if *toolFoldFlag {
		scratchStore = NewScratchRefStore(defaultMaxScratchItems)
		tf := DefaultToolFoldOptions(scratchStore)
		toolFoldOpts = &tf
		if !noTools {
			opts.Extra = append(opts.Extra, ExpandRefToolDef())
		}
	}
	if len(opts.Extra) > 1 {
		sort.SliceStable(opts.Extra, func(i, j int) bool { return opts.Extra[i].Name < opts.Extra[j].Name })
	}
	model, err := newModel(opts)
	if err != nil {
		fmt.Fprintln(stderr, "sprig:", RedactKeys(err.Error(), collectRedactKeys(key)))
		return 1
	}
	if closer, ok := model.(io.Closer); ok {
		defer closer.Close()
	}
	if kh, ok := model.(interface{ HeldKey() string }); ok && key == "" {
		key = kh.HeldKey()
	}
	redactKeys := collectRedactKeys(key)
	if _, _, configured, _ := mediaGuard.ResolveLocalVLMFallback(); configured {
		model = &PrivateFallbackModel{Primary: model, Guard: *mediaGuard}
	}
	if len(redactKeys) > 0 {
		model = redactingModel{Model: model, key: key, keys: redactKeys}
	}

	// The warden is on by default in enforce mode: an out-of-process, fail-closed
	// check on every tool call. --warden=audit runs in audit mode; --warden=off or
	// --warden=false turns it off with a warning on stderr.
	var warden Warden = AllowAll{}
	if wf.mode != "off" {
		dg := DaisugiWarden{Command: strings.Fields(*wardenCmd), Timeout: 10 * time.Second}
		if wf.explicit && (wf.mode == "audit" || wf.mode == "enforce") {
			dg.Mode = wf.mode
		}
		dg.Narrow = narrow
		warden = dg
	} else {
		fmt.Fprintln(stderr, WardenOffNoticeFor("sprig", wf.raw))
	}

	// Session tree: persisted to --session-dir or default XDG state dir.
	var obs SessionObserver = NoopSessionObserver{}
	var sessionWriter *SessionWriter
	var seedHistory []Message
	if effectiveSessionDir != "" {
		sid := *sessionID
		if *resume != "" {
			sid = *resume
		} else if sid == "" {
			sid = runSID
		}
		cwd, _ := os.Getwd()
		meta := SessionMeta{
			Title:   *titleFlag,
			Cwd:     cwd,
			Backend: resolvedBackend,
			Wire:    w,
			Model:   resolvedModel,
			BaseURL: resolvedBase,
			Room:    activeRoom,
		}
		sw, swErr := openOrNewSessionWriterMeta(effectiveSessionDir, sid, *resume != "", meta)
		if swErr != nil {
			if explicitSessionDir || *resume != "" {
				fmt.Fprintln(stderr, "sprig: session tree:", swErr)
				return 1
			}
			// Best-effort if default XDG dir is unwritable in a sandboxed test.
		} else {
			obs = sw
			sessionWriter = sw
			if scratchStore != nil {
				scratchStore.SetPersistDir(strings.TrimSuffix(sw.Path(), ".jsonl") + ".refs")
			}
			if *resume != "" {
				entries, err := HeadPath(sw.Path())
				if err != nil {
					fmt.Fprintln(stderr, "sprig: session tree: rebuilding history:", err)
					return 1
				}
				seedHistory = HistoryFromEntries(entries)
			}
			wardenSID := sid
			if *resume != "" && *sessionID != "" {
				wardenSID = *sessionID
			}
			if dg, ok := warden.(DaisugiWarden); ok {
				dg.SessionID = wardenSID
				warden = dg
			}
			if explicitSessionDir && !fromChat {
				fmt.Fprintf(stderr, "sprig: session %s at %s\n", sid, sw.Path())
			}
		}
	}

	// Emit concise TTY status line once route, warden, and session are resolved.
	statusLine := fmt.Sprintf("sprig: %s · warden %s · session %s", w, wf.mode, shortSessionID(runSID))
	if activeRoom != "" {
		statusLine += " · room " + activeRoom
	}
	if narrow != "" {
		statusLine += " · narrowed by " + filepath.Base(filepath.Dir(narrow))
	}
	emitStatus(statusLine)

	toolMap := ToolsWithStepCap(wall, time.Duration(max(*stepTimeout, 0))*time.Second)
	var spawn *SpawnTool
	if slices.Contains(wall, "spawn") {
		parent := *sessionID
		if *resume != "" && parent == "" {
			parent = *resume
		}
		spawn = &SpawnTool{Command: strings.Fields(*treeCmd), Session: parent, Keys: spawnKeys,
			DefaultTools: HostTools(wall), Narrow: narrow}
		if mem != nil {
			spawn.Env = mem.spawnEnv()
		}
		toolMap["spawn"] = spawn
	}
	var help *HelpTool
	if slices.Contains(wall, "help") {
		help = &HelpTool{}
		toolMap["help"] = help
	}
	if mcp != nil {
		for _, t := range mcp.Tools {
			toolMap[t.Name()] = t
		}
	}
	for name, t := range memTools {
		toolMap[name] = t
	}
	if skillCatalog != nil && len(skillCatalog.Entries) > 0 {
		toolMap[ReadSkillToolName] = ReadSkillTool{Catalog: skillCatalog}
	}
	if scratchStore != nil && !noTools {
		toolMap[ExpandRefToolName] = ExpandRefTool{Store: scratchStore}
	}
	var preTriageDecision *PreTriageDecision
	if *preTriageFlag {
		hasMedia := len(attachedParts) > 0
		pt, ptErr := ClassifyPreTriage(task, hasMedia, PreTriageOptions{
			AllowRestricted: *allowRestrictedOrigin,
			Getenv:          os.Getenv,
		})
		if ptErr != nil {
			fmt.Fprintln(stderr, "sprig: --pretriage:", ptErr)
			return 1
		}
		preTriageDecision = &pt
		emitStatus(fmt.Sprintf("sprig: pretriage %s (%s)", pt.Tier, pt.Model))
	}
	mediaGuard.OnAudit = func(a MediaGuardAudit) {
		reason := a.Reason
		if reason == "" {
			reason = fmt.Sprintf("media %s %s (%s)", a.EgressZone, a.Wire, a.MIME)
		}
		id := a.SHA256
		if len(id) > 8 {
			id = "mg-" + id[:8]
		} else if id == "" {
			id = "mg"
		}
		obs.OnVerdict(id, a.Allow, reason, 0)
	}
	exec := NewExecutor(toolMap, warden)
	exec.SessionObserver = obs
	exec.Hooks = hooksRunner
	effectiveContextCeiling := contextCeilingForEnv(w, resolvedModel)
	if maxContextExplicit {
		effectiveContextCeiling = max(*maxContextTokens, 0)
	} else if contextCeilingExplicit {
		effectiveContextCeiling = max(*contextCeiling, 0)
	}
	handoffLogged := false
	var fhMeter *FreeHandMeter
	if prof != nil && prof.FreeHand {
		ctxWindow := effectiveContextCeiling
		if ctxWindow == 0 {
			ctxWindow = FreeHandDefaultContextWindow
		}
		fhMeter = &FreeHandMeter{
			Enabled:       true,
			ContextWindow: ctxWindow,
		}
	}
	agent := &Agent{
		Model: model, Exec: exec, MaxTurns: *maxTurns,
		SessionObserver: obs, SeedHistory: seedHistory,
		MaxTokens: *maxTokens, CapTokens: *maxTokens >= 0,
		ContextCeiling:    effectiveContextCeiling,
		SoftCompactTokens: max(*softCompactTokens, 0),
		OnContextEvent: func(ev ContextEvent) {
			if b, jerr := json.Marshal(ev); jerr == nil {
				fmt.Fprintf(stderr, "sprig: %s\n", b)
			}
		},
		NoTools:     noTools,
		Help:        help,
		FreeHand:    fhMeter,
		MMFoldAfter: max(*mmFoldAfter, 0),
		ToolFold:    toolFoldOpts,
		PreTriage:   preTriageDecision,
	}
	if mem != nil {
		agent.OnContextHandoff = func(handoff string, tokens, ceiling int) error {
			handoffLogged = true
			note := fmt.Sprintf("Context ceiling handoff (%d/%d tokens): %s", tokens, ceiling, handoff)
			return mem.logEnd(agent.History, note, nil, oneLineClip(note, 180))
		}
	}
	if spawn != nil {
		agent.ExtraTokens = spawn.BranchTokens
		spawn.OwnUse = func() (int, int) {
			return agent.TokensUsed() - spawn.BranchTokens(), agent.ModelTurns()
		}
	}
	if *rpcMode {
		return runRPCLoop(agent, exec, runSID, stdin, stdout, redactKeys)
	}
	rawAnswer, err := agent.RunWithParts(promptTask, attachedParts)
	answer := rawAnswer
	if err == nil {
		answer = stripPandoLineTags(rawAnswer)
	}
	if mem != nil && !handoffLogged {
		var runErr error
		if err != nil {
			runErr = errors.New(RedactKeys(err.Error(), redactKeys))
		}
		summaryLine := ""
		if !askPandoLine && strings.TrimSpace(*pandoLine) != "" {
			summaryLine = strings.TrimSpace(*pandoLine)
		} else if c.PandoLine != nil && err == nil {
			summaryLine = strings.TrimSpace(c.PandoLine(task, answer, agent.History))
		} else if err == nil {
			summaryLine = pando.ReplyLine(rawAnswer)
		}
		if lerr := mem.logEnd(agent.History, answer, runErr, summaryLine); lerr != nil {
			fmt.Fprintln(stderr, "sprig:", lerr)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "sprig:", RedactKeys(err.Error(), redactKeys))
		if exec.WardenDenied {
			return 3
		}
		return 1
	}

	emitTelemetry := *telemetryFlag || *toolFoldFlag || *preTriageFlag || (prof != nil && prof.FreeHand)
	if sessionWriter != nil && emitTelemetry {
		sessionWriter.LogTelemetry(agent.HarnessStats())
	}

	if activeRoom != "" && answer != "" {
		modelTag := resolvedModel
		if modelTag == "" {
			modelTag = w
		}
		_, _ = PostLocalRoomEvent(roomsRoot, activeRoom, "sprig", "bot_reply", answer, modelTag)
	}

	if *jsonOut {
		name := ""
		if n, ok := model.(interface{ ModelName() string }); ok {
			name = n.ModelName()
		}
		usage := usageSum(agent.History)
		doc := map[string]any{"answer": answer, "turns": len(agent.History),
			"model_turns": agent.ModelTurns(), "model": name, "usage": usage}
		if w == "gemini" || *dryRunFlag {
			if name == "" {
				doc["model"] = resolvedModel
			}
			doc["wire"] = w
			doc["thinking_level"] = effectiveThinkingLevel
			doc["dry_run"] = *dryRunFlag
			usage["context_ceiling"] = effectiveContextCeiling
			if _, ok := usage["input_tokens"]; !ok {
				usage["input_tokens"] = 0
			}
			if _, ok := usage["output_tokens"]; !ok {
				usage["output_tokens"] = 0
			}
			if _, ok := usage["cache_read_input_tokens"]; !ok {
				usage["cache_read_input_tokens"] = 0
			}
			if _, ok := usage["thought_tokens"]; !ok {
				usage["thought_tokens"] = 0
			}
			if *softCompactTokens > 0 {
				usage["soft_compact_tokens"] = *softCompactTokens
			}
			verdict := "allow"
			if exec.WardenDenied {
				verdict = "deny"
			}
			doc["warden"] = map[string]any{
				"verdict": verdict,
				"checks":  exec.WardenChecks,
				"denies":  exec.WardenDenies,
			}
			doc["trace"] = buildJSONTrace(agent.History)
			if len(exec.HookReceipts) > 0 {
				doc["hook_receipts"] = exec.HookReceipts
			}
		}
		if emitTelemetry {
			doc["harness_telemetry"] = agent.HarnessStats()
		}
		if help != nil && help.Called {
			doc["status"], doc["help_kind"], doc["help_text"] = "help", help.Kind, help.Text
		}
		_ = json.NewEncoder(stdout).Encode(doc)
	} else {
		fmt.Fprintln(stdout, answer)
	}
	if exec.WardenDenied {
		return 3
	}
	return 0
}

// openOrNewSessionWriterMeta opens an existing session file for --resume, or
// creates a fresh one with metadata otherwise.
func openOrNewSessionWriterMeta(dir, sessionID string, resume bool, meta SessionMeta) (*SessionWriter, error) {
	if resume {
		return OpenSessionWriter(dir, sessionID)
	}
	return NewSessionWriterWithMeta(dir, sessionID, meta)
}

// defaultSessionID mints a fresh session id when --session is not given:
// two newID() draws (8 hex chars each, crypto/rand) for 64 bits of entropy.
func defaultSessionID() string { return newID() + newID() }

// readPipedContextNonStalling reads piped stdin context when a prompt argument
// was already supplied. For an open idle pipe (e.g. a daemon's unclosed stdin),
// it polls briefly and returns "" instead of hanging indefinitely.
func readPipedContextNonStalling(r io.Reader) string {
	f, ok := r.(*os.File)
	if !ok {
		b, _ := io.ReadAll(r)
		return strings.TrimSpace(string(b))
	}
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	if fi.Mode().IsRegular() {
		b, _ := io.ReadAll(f)
		return strings.TrimSpace(string(b))
	}
	fd := int(f.Fd())
	if fd < 0 || fd >= 1024 {
		return ""
	}
	var rfds syscall.FdSet
	rfds.Bits[fd/64] |= 1 << (uint(fd) % 64)
	tv := syscall.Timeval{Usec: 20000} // 20ms readiness check
	n, err := syscall.Select(fd+1, &rfds, nil, nil, &tv)
	if err != nil || n <= 0 {
		return ""
	}
	b, _ := io.ReadAll(f)
	return strings.TrimSpace(string(b))
}

// stepCapFromEnv is $SPRIG_STEP_TIMEOUT_S as a whole number of seconds, or
// 0 when it is unset or not one.
func stepCapFromEnv() int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(StepCapEnv)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// buildJSONTrace converts Agent.History into a compact, deterministic JSON trace
// emitted on --wire gemini --json and --dry-run --json without leaking raw media bytes.
func buildJSONTrace(history []Message) []map[string]any {
	trace := make([]map[string]any, 0, len(history))
	for idx, m := range history {
		entry := map[string]any{
			"turn": idx + 1,
			"role": m.Role,
		}
		if m.Text != "" {
			entry["text"] = truncateRunes(m.Text, 300)
		}
		if m.Model != "" {
			entry["model"] = m.Model
		}
		if len(m.Parts) > 0 {
			atts := make([]map[string]any, 0, len(m.Parts))
			for _, p := range m.Parts {
				atts = append(atts, map[string]any{
					"type":         p.Type,
					"mime":         p.MIME,
					"bytes":        p.Bytes,
					"media_handle": p.MediaHandle,
				})
			}
			entry["attachments"] = atts
		}
		if len(m.Calls) > 0 {
			calls := make([]map[string]any, 0, len(m.Calls))
			for _, c := range m.Calls {
				calls = append(calls, map[string]any{
					"id":   c.ID,
					"name": c.Name,
				})
			}
			entry["calls"] = calls
		}
		if m.Role == "assistant" && (m.Usage != (Usage{})) {
			entry["usage"] = map[string]int{
				"input_tokens":            m.Usage.Fresh,
				"output_tokens":           m.Usage.Out,
				"cache_read_input_tokens": m.Usage.CacheRead,
				"thought_tokens":          m.Usage.Thoughts,
			}
		}
		trace = append(trace, entry)
	}
	return trace
}
