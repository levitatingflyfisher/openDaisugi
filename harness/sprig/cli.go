package sprig

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"daisugi-verify/pando"
)

// CLI is sprig's automatable entry point, built to clig.dev: the answer goes to
// stdout, everything else to stderr; --json for machines; real exit codes; the
// task comes from an argument or stdin. It is non-interactive by design — one
// task in, one answer out — so it drops straight into cron, CI, and pipes.
type CLI struct {
	Version    string
	NewModel   func(ModelOptions) (Model, error) // the pluggable backend; nil = an honest "not wired" error
	PandoLine  func(task, answer string, history []Message) string
	RouteProbe *RouteProbe // optional probe override for --route auto tests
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
	// Wire is the model wire: claude-code, anthropic or openai. The CLI
	// sets it from --wire, else from SPRIG_BACKEND.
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
}

// Wires are the model wires --wire takes, in the order the help names
// them.
var Wires = []string{"claude-code", "anthropic", "openai", "agy", "opencode"}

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

// Run executes one task and returns a process exit code (0 ok, non-zero fail).
func (c *CLI) Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Nothing a tool started outlives sprig, however it ends (MX-R-8).
	defer KillToolGroups()
	defer onSignalKillToolGroups()()
	fs := flag.NewFlagSet("sprig", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print the version and exit")
	jsonOut := fs.Bool("json", false, "emit the result as JSON (for scripts and jq)")
	wardenOn := fs.Bool("warden", true,
		"check each tool call with the warden (daisugi warden check); --warden=false turns it off: nothing is checked or recorded")
	maxTurns := fs.Int("max-turns", 20, "give up after this many model turns")
	maxTokens := fs.Int("max-tokens", -1,
		"stop before a model call once the run has used this many tokens (all four usage counts); -1 is no cap")
	contextCeiling := fs.Int("context-ceiling", contextCeilingFromEnv(),
		"hard single-turn context ceiling in tokens (warn at 80%, handoff/refuse at 100%); 0 disables (default: $"+ContextCeilingEnv+", else 150000)")
	mcpLean := fs.Bool("mcp-lean", mcpLeanFromEnv(),
		"strip verbose MCP tool descriptions and non-validating schema metadata to save tokens (default: $"+MCPLeanEnv+")")
	wardenCmd := fs.String("warden-cmd", DefaultWardenCmd(),
		"the warden command (default: daisugi warden check, in the installed mode)")
	sessionDir := fs.String("session-dir", "",
		"write the session tree (JSONL) here — the same shape daisugi's warden writes on path D. Empty = off.")
	sessionID := fs.String("session", "", "session id to write under --session-dir (default: a fresh one)")
	resume := fs.String("resume", "",
		"resume this session id from --session-dir: reopen its file, rebuild history from its head, and append")
	tools := fs.String("tools", strings.Join(AllToolNames, ","),
		"the tools the model may call, a comma list of read, write, edit, bash, spawn and help, or none")
	systemFile := fs.String("system-file", "",
		"use the bytes of this file as the system prompt, in place of sprig's own")
	modelName := fs.String("model", "",
		"the model to ask (default: haiku on claude -p; SPRIG_MODEL, else claude-haiku-4-5, on the API)")
	keyFd := fs.Int("key-fd", -1,
		"read the provider key from this file descriptor (3 or more) and use no key from the environment")
	wire := fs.String("wire", "",
		"the model wire: claude-code (claude -p), anthropic (the Messages API), openai (chat completions), agy (Antigravity CLI) or opencode (OpenCode CLI); default anthropic when SPRIG_BACKEND=api, agy when SPRIG_BACKEND=agy, opencode when SPRIG_BACKEND=opencode, else claude-code")
	routeFlag := fs.String("route", "",
		"multi-backend router selector: auto, agy, claude, opencode, or local (mutually exclusive with --wire)")
	profileFlag := fs.String("profile", "",
		"load wire, base URL, model, key_env and pando_store defaults from agent_profiles.<NAME> in config.yaml")
	baseURL := fs.String("base-url", "",
		"the server for the anthropic or openai wire (default: ANTHROPIC_BASE_URL, else https://api.anthropic.com; https://api.openai.com/v1 for openai)")
	treeCmd := fs.String("tree-cmd", "",
		"the command the spawn tool runs to start a child (daisugi tree run); spawn is offered only with it")
	spawnKeysFd := fs.Int("spawn-keys-fd", -1,
		"read the resolved agent profiles, with keys, from this file descriptor; the spawn tool passes them on")
	mcpConfig := fs.String("mcp-config", "",
		`the MCP servers whose tools the model may call, as a file or inline JSON {"mcpServers": {name: {command, args, env}}}; stdio servers only`)
	stepTimeout := fs.Int("step-timeout", stepCapFromEnv(),
		"kill a bash call that runs past this many seconds; the call fails with a line that names it. 0 is no cap (default: $"+StepCapEnv+", else 0)")
	scrubEnv := fs.String("scrub-env", "",
		"a comma list of more variables no tool, warden or backend process gets")
	pandoStore := fs.String("pando-store", "",
		"the Pando store this run logs into and reads: its view in every turn, recall, zoom and date as tools (default: $"+pando.StoreVar+"; none: the run logs nowhere)")
	pandoLine := fs.String("pando-line", "",
		"one-line self-summary for the Pando L=0 node (skips model compression when <= 200 bytes; 'ask' prompts the model for <pando-line>...</pando-line>)")
	readOnly := fs.Bool("readonly", false,
		"read the Pando store's view and tools without logging this run into the store")
	fs.Usage = func() {
		fmt.Fprintln(stderr, `usage: sprig [flags] "<task>"     (or:  echo "<task>" | sprig -)`)
		fmt.Fprintln(stderr, "a minimal coding-agent harness — the answer goes to stdout, logs to stderr.")
		fmt.Fprintln(stderr, "\nexamples:")
		fmt.Fprintln(stderr, `  sprig "add a test for parse_url"`)
		fmt.Fprintln(stderr, `  sprig --json "list the TODOs" | jq -r .answer`)
		fmt.Fprintln(stderr, "\nflags:")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, c.Version)
		return 0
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
	var prof *ProfileConfig
	if *profileFlag != "" {
		var err error
		prof, err = loadProfileConfig(*profileFlag, os.Getenv)
		if err != nil {
			fmt.Fprintln(stderr, "sprig: --profile:", err)
			return 2
		}
		if prof.KeyEnv != "" {
			scrubList = append(scrubList, prof.KeyEnv)
			if !keySet {
				v := os.Getenv(prof.KeyEnv)
				if v == "" {
					fmt.Fprintf(stderr, "sprig: --profile: agent profile %q names %s, which is not set\n", *profileFlag, prof.KeyEnv)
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
	noTools := *tools == "none"
	var wall []string
	if !noTools {
		var err error
		if wall, err = ParseToolWall(*tools); err != nil {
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
	}
	var mcpSpecs []MCPServerSpec
	mcpJSON := ""
	if *mcpConfig != "" {
		var err error
		if mcpSpecs, mcpJSON, err = ParseMCPConfig(*mcpConfig); err != nil {
			fmt.Fprintln(stderr, "sprig:", err)
			return 2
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
	w := *wire
	resolvedBase := *baseURL
	resolvedModel := *modelName
	if resolvedBase == "" && prof != nil {
		resolvedBase = prof.BaseURL
	}
	if resolvedModel == "" && prof != nil {
		resolvedModel = prof.Model
	}
	if *routeFlag != "" {
		var probe RouteProbe
		if c.RouteProbe != nil {
			probe = *c.RouteProbe
		}
		decision, err := ResolveRoute(*routeFlag, resolvedBase, resolvedModel, probe)
		if err != nil {
			fmt.Fprintln(stderr, "sprig: --route:", err)
			return 2
		}
		w = decision.Wire
		resolvedBase = decision.BaseURL
		resolvedModel = decision.Model
	}
	if w == "" && prof != nil {
		w = prof.Wire
	}
	if w == "" {
		switch os.Getenv("SPRIG_BACKEND") {
		case "api":
			w = "anthropic"
		case "agy":
			w = "agy"
		case "opencode":
			w = "opencode"
		default:
			w = "claude-code"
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
		fmt.Fprintln(stderr, "sprig: --base-url needs --wire anthropic or --wire openai")
		return 2
	}
	if *keyFd >= 0 && (w == "agy" || w == "opencode") {
		fmt.Fprintf(stderr, "sprig: --key-fd is not used with --wire %s\n", w)
		return 2
	}
	if resolvedModel == "" && prof != nil {
		resolvedModel = prof.Model
	}

	if *resume != "" && *sessionDir == "" {
		// Without this, --resume alone silently ran a normal fresh task —
		// the whole session-tree block below is checked on --session-dir, so
		// nothing named the mistake. A user who explicitly asked to resume
		// a session deserves a refusal, not a run that quietly forgot the ask.
		fmt.Fprintln(stderr, "sprig: --resume needs --session-dir too (which session store to resume from)")
		return 1
	}

	task := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if task == "" || task == "-" { // no arg, or explicit '-' → read the task from stdin
		b, _ := io.ReadAll(stdin)
		task = strings.TrimSpace(string(b))
	}
	if task == "" {
		fmt.Fprintln(stderr, "sprig: no task given — pass it as an argument or on stdin (sprig -).")
		fmt.Fprintln(stderr, "try: sprig --help")
		return 1
	}

	// The run's session: the session tree's, the warden's and the memory's.
	runSID := *sessionID
	if runSID == "" {
		runSID = *resume
	}
	if runSID == "" {
		runSID = defaultSessionID()
	}
	store := strings.TrimSpace(*pandoStore)
	explicitNone := strings.EqualFold(store, "none")
	if explicitNone {
		store = ""
	}
	if !explicitNone && store == "" && prof != nil {
		store = strings.TrimSpace(prof.PandoStore)
	}
	if !explicitNone && store == "" {
		store = strings.TrimSpace(os.Getenv(pando.StoreVar))
	}
	if strings.EqualFold(store, "none") {
		explicitNone = true
		store = ""
	}
	mem, notice, err := openPando(store, runSID, *readOnly)
	if err != nil {
		fmt.Fprintln(stderr, "sprig: --pando-store:", err)
		return 2
	}
	if notice != "" {
		fmt.Fprintln(stderr, "sprig: "+notice)
	}
	askPandoLine := strings.EqualFold(strings.TrimSpace(*pandoLine), "ask")

	newModel := c.NewModel
	if newModel == nil {
		newModel = func(ModelOptions) (Model, error) {
			return nil, fmt.Errorf("no model backend configured")
		}
	}
	opts := ModelOptions{Model: resolvedModel, Tools: wall, Key: key, KeySet: keySet,
		Wire: w, BaseURL: resolvedBase, NoTools: noTools, System: system, SystemSet: systemSet}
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
			// One decision: claude runs the servers, from the same JSON.
			opts.MCPConfig = mcpJSON
			for _, s := range mcpSpecs {
				opts.MCPServers = append(opts.MCPServers, s.Name)
			}
		} else {
			var err error
			if mcp, err = StartMCPWithOptions(mcpSpecs, stderr, *mcpLean); err != nil {
				fmt.Fprintln(stderr, "sprig:", Redact(err.Error(), key))
				return 1
			}
			defer mcp.Close()
			opts.Extra = mcp.Defs
		}
	}
	if !usesTextTools(w) {
		// Text-tool wires read the memory's tools from the prompt (mem.system).
		opts.Extra = append(opts.Extra, memDefs...)
	}
	model, err := newModel(opts)
	if err != nil {
		fmt.Fprintln(stderr, "sprig:", Redact(err.Error(), key))
		return 1
	}
	if closer, ok := model.(io.Closer); ok {
		defer closer.Close()
	}
	// The key the backend holds, from --key-fd or its environment, never
	// reaches an error line.
	if kh, ok := model.(interface{ HeldKey() string }); ok && key == "" {
		key = kh.HeldKey()
	}
	if key != "" {
		model = redactingModel{Model: model, key: key}
	}

	// The warden is on by default: an OUT-OF-PROCESS, fail-closed check on
	// every tool call (AgentSpec P1-P4), in the mode daisugi is installed in.
	// --warden=false is the only opt-out (plain-pi AllowAll), and it says so.
	// If the warden command is missing it fails closed (denies), never
	// silently allows.
	var warden Warden = AllowAll{}
	if *wardenOn {
		warden = DaisugiWarden{Command: strings.Fields(*wardenCmd), Timeout: 10 * time.Second}
	} else {
		fmt.Fprintln(stderr, WardenOffNotice("sprig"))
	}

	// --session-dir opts into the session tree (path E's counterpart to
	// daisugi's own _log_tree on path D): NoopSessionObserver{} — not a nil
	// SessionObserver — is the off default, so the loop and executor never
	// need a nil check of their own at every call site.
	var obs SessionObserver = NoopSessionObserver{}
	var seedHistory []Message
	if *sessionDir != "" {
		sid := *sessionID
		if *resume != "" {
			sid = *resume
		} else if sid == "" {
			sid = runSID
		}
		w, err := openOrNewSessionWriter(*sessionDir, sid, *resume != "")
		if err != nil {
			fmt.Fprintln(stderr, "sprig: session tree:", err)
			return 1
		}
		obs = w
		if *resume != "" {
			entries, err := HeadPath(w.Path())
			if err != nil {
				fmt.Fprintln(stderr, "sprig: session tree: rebuilding history:", err)
				return 1
			}
			seedHistory = HistoryFromEntries(entries)
		}
		wardenSID := sid
		if *resume != "" && *sessionID != "" {
			// A resume that names a new session: the history and the file
			// are the old session's, the warden's envelope is the new one's.
			wardenSID = *sessionID
		}
		if dg, ok := warden.(DaisugiWarden); ok {
			dg.SessionID = wardenSID
			warden = dg
		}
		fmt.Fprintf(stderr, "sprig: session %s at %s\n", sid, w.Path())
	}

	toolMap := ToolsWithStepCap(wall, time.Duration(max(*stepTimeout, 0))*time.Second)
	var spawn *SpawnTool
	if slices.Contains(wall, "spawn") {
		parent := *sessionID
		if *resume != "" && parent == "" {
			parent = *resume
		}
		spawn = &SpawnTool{Command: strings.Fields(*treeCmd), Session: parent, Keys: spawnKeys,
			DefaultTools: HostTools(wall)}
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
	exec := NewExecutor(toolMap, warden)
	exec.SessionObserver = obs
	handoffLogged := false
	agent := &Agent{
		Model: model, Exec: exec, MaxTurns: *maxTurns,
		SessionObserver: obs, SeedHistory: seedHistory,
		MaxTokens: *maxTokens, CapTokens: *maxTokens >= 0,
		ContextCeiling: max(*contextCeiling, 0),
		OnContextEvent: func(ev ContextEvent) {
			if b, jerr := json.Marshal(ev); jerr == nil {
				fmt.Fprintf(stderr, "sprig: %s\n", b)
			}
		},
		NoTools: noTools, Help: help,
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
	answer, err := agent.Run(task)
	if mem != nil && !handoffLogged {
		var runErr error
		if err != nil {
			runErr = errors.New(Redact(err.Error(), key))
		}
		summaryLine := ""
		if !askPandoLine && strings.TrimSpace(*pandoLine) != "" {
			summaryLine = strings.TrimSpace(*pandoLine)
		} else if c.PandoLine != nil && err == nil {
			summaryLine = strings.TrimSpace(c.PandoLine(task, answer, agent.History))
		} else if err == nil {
			summaryLine = pando.ReplyLine(answer)
		}
		if lerr := mem.logEnd(agent.History, answer, runErr, summaryLine); lerr != nil {
			fmt.Fprintln(stderr, "sprig:", lerr)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "sprig:", Redact(err.Error(), key))
		return 1
	}

	if *jsonOut {
		name := ""
		if n, ok := model.(interface{ ModelName() string }); ok {
			name = n.ModelName()
		}
		doc := map[string]any{"answer": answer, "turns": len(agent.History),
			"model_turns": agent.ModelTurns(), "model": name, "usage": usageSum(agent.History)}
		if help != nil && help.Called {
			doc["status"], doc["help_kind"], doc["help_text"] = "help", help.Kind, help.Text
		}
		_ = json.NewEncoder(stdout).Encode(doc)
	} else {
		fmt.Fprintln(stdout, answer)
	}
	return 0
}

// openOrNewSessionWriter opens an existing session file for --resume, or
// creates a fresh one otherwise. cwd is best-effort: an error reading it
// (unusual — a deleted working directory) degrades to "" rather than
// blocking the run over a detail the header only records for humans.
func openOrNewSessionWriter(dir, sessionID string, resume bool) (*SessionWriter, error) {
	if resume {
		return OpenSessionWriter(dir, sessionID)
	}
	cwd, _ := os.Getwd()
	return NewSessionWriter(dir, sessionID, cwd)
}

// defaultSessionID mints a fresh session id when --session is not given:
// two newID() draws (8 hex chars each, crypto/rand) for 64 bits of entropy —
// a session id is long-lived (unlike an entry id, minted once per line), so
// it gets a wider draw than the tree's own 8-hex entry ids.
func defaultSessionID() string { return newID() + newID() }

// stepCapFromEnv is $SPRIG_STEP_TIMEOUT_S as a whole number of seconds, or
// 0 when it is unset or not one.
func stepCapFromEnv() int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(StepCapEnv)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}
