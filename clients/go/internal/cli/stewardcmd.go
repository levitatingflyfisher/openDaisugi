package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"daisugi-verify/internal/install"
	"daisugi-verify/internal/pmodel"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/steward"
	"daisugi-verify/internal/supervise"
	"daisugi-verify/internal/verify"
	"daisugi-verify/pando"
)

// This file is `daisugi steward`, the pure Pando R2 steward: one fresh
// model call per event (internal/steward, its seed in seed/). Go only.

const stewardUsage = `usage: daisugi steward send --from NAME [--request-id R] [--source lead|timer|owner] (TEXT... | --file F)
       daisugi steward inbox [--all] [--json]
       daisugi steward ledger [--all] [--json]
       daisugi steward run-once [--harness H] [--warden-mode off|audit|enforce] [--branch NAME]
       daisugi steward serve [--harness H] [--warden-mode off|audit|enforce] [--branch NAME]
       daisugi steward shadow --transcript PATH [--limit N] [--dry] [--view-bytes N] [--dir DIR] [--max-dollars X] [--harness H] [--branch NAME]
       daisugi steward shape --questions FILE [--view-bytes N[,N...]] [--dir DIR] [--max-turns N] [--max-dollars X] [--recall] [--rescore FILE] [--json] [--harness H] [--branch NAME]
       daisugi steward cost [--json]
       daisugi steward note-open NAME
       daisugi steward notes import FILE
Every verb takes --state DIR (default: <data home>/steward).
--harness (alias --agent) selects auto|agy|claude|codex|pi|omp|opencode|sprig|custom.
--warden-mode selects off|audit|enforce (default: enforce).
--branch selects a Pando R2 branch (overrides config.json pando_branch).

send stores one message for the steward and prints "queued ID" once it is
on disk, or "duplicate ID" for a request id already stored. run-once runs
the oldest waiting event: one fresh call, its replies delivered, the ledger
and Pando written back. serve does that as events come. shadow replays the
cross-session messages of a Claude Code transcript into state/shadow and
drafts replies without sending anything; --dry builds the turns only;
--view-bytes sets the frozen view's budget for the run and --dir its folder.
shape asks each question of a JSON lines set ({"q": ..., "expect": [...],
"kind": ..., "source_ids": [...]}) in one store, on one frozen view, for a
plain answer, with Pando's read-only zoom and date (no recall, ledger or
notes), and reports by kind the answer P/R/F1, whether a zoom reached a
source id, the zoom calls a question and the priced cost; a failed call's
line says why. Several --view-bytes sizes run each in <dir>/<size>, with a
cost line for each and in total. --recall gives the call Pando's recall too.
--rescore FILE scores a saved run's answers again with the set's key, with no call.
--max-turns is the call's turn cap (30);
--max-dollars stops shape or shadow before the next question or event once
the priced cost passes it. cost prices every call's tokens per event and
in all.
note-open prints the memory file NAME.md of the config's memory_dir, at
most 8 KiB; it only reads. notes import adds each line of a JSON lines
file, {"text": ..., "source": "<memory file name>"}, as a note that keeps
its source; the whole file is checked first, and a note stored already is
not added again. --state <state>/shadow imports into the shadow store.
The guide is docs/how-to/pure-steward.md.
`

func (e *Env) stewardUsageErr() error {
	fmt.Fprint(e.Stderr, stewardUsage)
	return exit(2)
}

// stewardFlags is a verb's flag set with --state.
func (e *Env) stewardFlags(verb string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet("daisugi steward "+verb, flag.ContinueOnError)
	fs.SetOutput(e.Stderr)
	state := fs.String("state", filepath.Join(e.dataHome(), "steward"), "the steward's state folder")
	return fs, state
}

func (e *Env) stewardRefuse(err error) error {
	e.errf("daisugi steward: %v\n", err)
	return exit(2)
}

func (e *Env) stewardCmd(args []string) error {
	if len(args) == 0 {
		return e.stewardUsageErr()
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "send":
		return e.stewardSend(rest)
	case "inbox":
		return e.stewardInbox(rest)
	case "ledger":
		return e.stewardLedger(rest)
	case "run-once", "serve":
		return e.stewardRun(verb, rest)
	case "shadow":
		return e.stewardShadow(rest)
	case "shape":
		return e.stewardShape(rest)
	case "cost":
		return e.stewardCost(rest)
	case "note-open":
		return e.stewardNoteOpen(rest)
	case "notes":
		if len(rest) > 0 && rest[0] == "import" {
			return e.stewardNotesImport(rest[1:])
		}
		return e.stewardUsageErr()
	case "--help", "-h", "help":
		e.out("%s", stewardUsage)
		return nil
	}
	return e.stewardUsageErr()
}

func openStewardStore(state string) (*steward.Store, steward.Config, error) {
	cfg, err := steward.LoadConfig(state)
	if err != nil {
		return nil, cfg, err
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, cfg, err
	}
	s, err := steward.OpenStore(filepath.Join(state, "steward.db"))
	if err != nil {
		return nil, cfg, err
	}
	s.MaxBody = steward.MaxBody(cfg.Caps)
	return s, cfg, nil
}

func (e *Env) stewardSend(args []string) error {
	fs, state := e.stewardFlags("send")
	from := fs.String("from", "", "the sender: a lead's name")
	req := fs.String("request-id", "", "a client id; the same id is stored once")
	source := fs.String("source", steward.SourceLead, "lead, timer or owner")
	file := fs.String("file", "", "send this file's text")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	text := strings.Join(fs.Args(), " ")
	switch {
	case *from == "":
		return e.stewardRefuse(errors.New("send needs --from NAME"))
	case *source == steward.SourceSteward:
		return e.stewardRefuse(errors.New("the source steward is the runner's own; send lead, timer or owner"))
	case *file != "" && text != "":
		return e.stewardRefuse(errors.New("send takes TEXT or --file, not both"))
	case *file != "":
		b, err := os.ReadFile(*file)
		if err != nil {
			return e.stewardRefuse(err)
		}
		text = string(b)
	}
	if strings.TrimSpace(text) == "" {
		return e.stewardRefuse(errors.New("send needs TEXT or --file F"))
	}
	s, _, err := openStewardStore(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	defer s.Close()
	id, dup, err := s.Send(*source, *from, *req, text)
	if err != nil {
		return e.stewardRefuse(err)
	}
	if dup {
		e.out("duplicate %d\n", id)
	} else {
		e.out("queued %d\n", id)
	}
	return nil
}

func (e *Env) printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	e.out("%s\n", b)
}

func stewardLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	if r := []rune(s); len(r) > n {
		s = string(r[:n]) + "…"
	}
	return s
}

func (e *Env) stewardInbox(args []string) error {
	fs, state := e.stewardFlags("inbox")
	all := fs.Bool("all", false, "every event, with its status")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	s, _, err := openStewardStore(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	defer s.Close()
	evs, err := s.Events(*all)
	if err != nil {
		return e.fail("steward inbox", err)
	}
	if *asJSON {
		if evs == nil {
			evs = []steward.Event{}
		}
		e.printJSON(evs)
		return nil
	}
	if len(evs) == 0 {
		e.out("(the inbox is empty)\n")
	}
	for _, ev := range evs {
		line := fmt.Sprintf("%d  %-8s %-6s %s  attempts=%d  %s  %s", ev.ID, ev.Status, ev.Source, ev.Sender, ev.Attempts,
			ev.CreatedAt, stewardLine(ev.Body, 80))
		if ev.Reason != "" {
			line += "  (" + stewardLine(ev.Reason, 120) + ")"
		}
		e.out("%s\n", line)
	}
	return nil
}

func (e *Env) stewardLedger(args []string) error {
	fs, state := e.stewardFlags("ledger")
	all := fs.Bool("all", false, "closed threads too")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	s, _, err := openStewardStore(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	defer s.Close()
	threads, err := s.Threads(*all)
	if err != nil {
		return e.fail("steward ledger", err)
	}
	if *asJSON {
		if threads == nil {
			threads = []steward.Thread{}
		}
		e.printJSON(threads)
		return nil
	}
	if len(threads) == 0 {
		e.out("(no open threads)\n")
	}
	for _, t := range threads {
		line := fmt.Sprintf("%s [%s] lead=%s updated=%s | %s", t.Name(), t.State, t.Lead, t.UpdatedAt, t.Title)
		if t.Next != "" {
			line += " | next: " + t.Next
		}
		if len(t.Refs) > 0 {
			line += " | refs: " + strings.Join(t.Refs, ", ")
		}
		e.out("%s\n", line)
	}
	return nil
}

// applyStewardOverrides applies CLI --harness / --agent, --warden-mode, and
// --branch flags onto a loaded steward.Config.
func applyStewardOverrides(cfg *steward.Config, harnessFlag, agentFlag, wardenModeFlag, branchFlag string) error {
	h := harnessFlag
	if agentFlag != "" {
		if h != "" && h != agentFlag {
			return fmt.Errorf("--harness %q and --agent %q disagree", h, agentFlag)
		}
		h = agentFlag
	}
	if h != "" {
		if !supervise.ValidHarnessName(h) {
			return fmt.Errorf("invalid --harness %q; choose from %s", h, strings.Join(supervise.SupportedHarnesses, ", "))
		}
		cfg.Harness = h
		if !cfg.ModelExplicit && h != "claude" && h != "auto" && h != "sprig" {
			cfg.Model = ""
		}
	}
	if wardenModeFlag != "" {
		if _, err := supervise.ParseWardenMode(wardenModeFlag); err != nil {
			return err
		}
		cfg.WardenMode = wardenModeFlag
	}
	if branchFlag != "" {
		if !steward.ValidPandoBranch(branchFlag) {
			return fmt.Errorf("invalid --branch %q: must be a valid Pando branch name", branchFlag)
		}
		cfg.PandoBranch = branchFlag
	}
	return nil
}

func (e *Env) stewardLookPath(name string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	return lookPath(name, e.env["PATH"])
}

func (e *Env) effectiveStewardHarness(cfg steward.Config) string {
	if cfg.Harness != "" {
		return cfg.Harness
	}
	if v, ok := e.lookup("OPENDAISUGI_STEWARD_LEGACY"); ok && v == "1" {
		return "claude"
	}
	return cfg.EffectiveHarness()
}

func (e *Env) resolveStewardAdapter(cfg steward.Config) (supervise.HarnessAdapter, string, error) {
	name := e.effectiveStewardHarness(cfg)
	ad, err := supervise.LookupHarness(name, cfg.HarnessArgv, e.env["PATH"], e.stewardLookPath)
	if err != nil {
		return nil, "", err
	}
	model := cfg.Model
	if ad.Name() != "claude" && !cfg.ModelExplicit {
		model = ""
	}
	return ad, model, nil
}

// stewardModel is the real call of the config (S13): it dispatches through the
// configured HarnessAdapter and tri-state warden_mode (off, audit, enforce).
// Under enforce (default), workspace and envelope are mandatory. Under off,
// neither an envelope nor warden hook injection is required. The call's process
// carries the Pando skip marker so the turn is never logged as a chat.
func (e *Env) stewardModel(cfg steward.Config, stateDir string) (*steward.AgenticModel, error) {
	mode := cfg.EffectiveWardenMode()
	ws := cfg.Workspace
	if mode == supervise.WardenEnforce {
		if ws == "" || cfg.Envelope == "" {
			return nil, errors.New("config.json names no workspace or no envelope; a real call needs both (docs/how-to/pure-steward.md)")
		}
	} else if ws == "" {
		ws = stateDir
	}
	if st, err := os.Stat(ws); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("the workspace %s is not a folder", ws)
	}
	var env *pyjson.Object
	if cfg.Envelope != "" {
		var perr, refusal string
		env, perr, refusal = loadModelYAML(cfg.Envelope, "Envelope", pmodel.Envelope)
		if refusal != "" {
			return nil, errors.New(refusal)
		}
		if perr != "" {
			return nil, fmt.Errorf("the envelope %s does not parse: %s", cfg.Envelope, perr)
		}
	}
	if mode == supervise.WardenEnforce {
		if cfg.MemoryDir != "" {
			if err := noteOpenAllowed(cfg, env); err != nil {
				return nil, err
			}
		}
		if err := lookupAllowed(env); err != nil {
			return nil, err
		}
	}
	harnessName := e.effectiveStewardHarness(cfg)
	if harnessName == "auto" {
		resolved, _, err := supervise.ResolveAutoHarness(e.env["PATH"], e.stewardLookPath)
		if err != nil {
			return nil, err
		}
		harnessName = resolved
	}
	modelName := cfg.Model
	if harnessName != "claude" && harnessName != "sprig" && !cfg.ModelExplicit {
		modelName = ""
	}
	a, err := e.agentic(env, agentRun{Name: harnessName, HarnessArgv: cfg.HarnessArgv, WardenMode: mode})
	if err != nil {
		return nil, err
	}
	a.Environ = pando.SkipEnvironWithList(e.Environ, e.dataHome())
	mcpCfg := ""
	if harnessName == "claude" {
		if cfg.PandoBranch != "" {
			if storeDir, err := pando.StoreDir(e.dataHome(), cfg.PandoStore); err == nil {
				_, _ = pando.EnsureBranch(storeDir, cfg.PandoBranch, nil)
			}
		}
		mcpCfg = steward.LookupMCPConfigBranch(a.Self, cfg.PandoStore, cfg.PandoBranch, e.dataHome(), "", false)
	}
	return &steward.AgenticModel{Agentic: a, Workspace: ws, Tools: cfg.Tools, MaxTurns: cfg.MaxTurns,
		Model: modelName, TimeoutS: cfg.TimeoutS, MCPConfig: mcpCfg}, nil
}

// lookupAllowed says whether the envelope grants the live call Pando's
// zoom and date (S13a): mcp_allowlist names pando/zoom and pando/date (a
// glob may). The warden would refuse an ungranted tool mid-call; the turn
// must not offer one.
func lookupAllowed(env *pyjson.Object) error {
	perms, _ := env.Value("permissions").(*pyjson.Object)
	var allow []string
	if perms != nil {
		if l, ok := perms.Value("mcp_allowlist").([]any); ok {
			for _, x := range l {
				if s, ok := x.(string); ok {
					allow = append(allow, s)
				}
			}
		}
	}
	for _, tool := range []string{"pando/zoom", "pando/date"} {
		if !verify.HeadAllowed(tool, allow) {
			return fmt.Errorf("the live call opens view lines with Pando's zoom and date; the envelope's mcp_allowlist must grant %s "+
				"(add  mcp_allowlist: [pando/zoom, pando/date]  under permissions; docs/how-to/pure-steward.md)", tool)
		}
	}
	return nil
}

// noteOpenAllowed says whether the live call can run note-open (S35): it
// has the Bash tool, and its envelope allows shell with daisugi in the
// shell_allowlist. A turn must not name a command its warden refuses.
// The guide's envelope also pins the whole command with an invariant, so
// Bash runs note-open and nothing else.
func noteOpenAllowed(cfg steward.Config, env *pyjson.Object) error {
	bash := false
	for _, t := range cfg.Tools {
		bash = bash || t == "Bash"
	}
	if !bash {
		return errors.New("memory_dir is set, so the call runs note-open with the Bash tool; add \"Bash\" to tools")
	}
	perms, _ := env.Value("permissions").(*pyjson.Object)
	ok := false
	if perms != nil && perms.Value("shell") == true {
		if l, isList := perms.Value("shell_allowlist").([]any); isList {
			for _, h := range l {
				ok = ok || h == "daisugi"
			}
		}
	}
	if !ok {
		return errors.New("memory_dir is set, so the envelope must allow shell with daisugi in shell_allowlist " +
			"(docs/how-to/pure-steward.md has the narrow envelope)")
	}
	return nil
}

// draftSystem replaces Claude Code's system prompt for a shadow draft.
const draftSystem = "You are the floor's steward. Your rules and Pando's view of the whole chat follow; the user " +
	"turn holds the view's newer lines, the ledger, the notes and the event. " +
	"You have no tools: answer with your reply and the write-back block the rules ask for."

// shapeSystem replaces Claude Code's system prompt for a shape question.
const shapeSystem = "You are the floor's steward. Your rules and Pando's view of the whole chat follow; the user " +
	"turn holds the view's newer lines and a question. Answer it in a few plain sentences, with no JSON block. " +
	"Your only tools are Pando's zoom and date, which only read."

// shapeRecallSystem is shapeSystem for a shape --recall run.
const shapeRecallSystem = "You are the floor's steward. Your rules and Pando's view of the whole chat follow; the user " +
	"turn holds the view's newer lines and a question. Answer it in a few plain sentences, with no JSON block. " +
	"Your only tools are Pando's zoom, date and recall, which only read: recall finds where a word, an id, a name " +
	"or a number was said. Name only the ids the question asks for: no board numbers, commit ids or " +
	"message ids beyond those."

// shapeMaxTurns is a shape call's default turn cap (--max-turns): a
// safety cap only, high enough that a call zooms as far as it needs.
const shapeMaxTurns = 30

// failTail is the most of a failed call's stderr, and of its JSON's
// result and errors, kept in the call's reason.
const failTail = 400

// draftModel is the no-tools call of shadow and shape runs, dispatched through
// any supervise.HarnessAdapter in an empty temp folder with no saved session
// and a short steward system prompt. When mcpConfig is set (shape), it attaches
// Pando's read-only lookup MCP server on adapters that support MCPConfig.
type draftModel struct {
	adapter  supervise.HarnessAdapter
	model    string
	timeoutS int
	environ  []string
	// system leads the system prompt; "" is draftSystem.
	system    string
	mcpConfig string
	maxTurns  int
	// recall lets the call use Pando's recall too (shape --recall).
	recall bool
}

func (m *draftModel) Call(ctx context.Context, c steward.Call) (steward.Answer, error) {
	dir, err := os.MkdirTemp("", "steward-draft-")
	if err != nil {
		return steward.Answer{}, err
	}
	defer os.RemoveAll(dir)
	timeoutS := m.timeoutS
	if timeoutS <= 0 {
		timeoutS = 15 * 60
	}
	system := m.system
	if system == "" {
		system = draftSystem
	}
	req := supervise.HarnessRequest{
		Workspace:        dir,
		SystemPrompt:     system + "\n\n" + c.System,
		Prompt:           c.Prompt,
		Model:            m.model,
		OnlyTools:        true,
		NoSessionPersist: true,
		NoMCP:            true,
		TimeoutS:         timeoutS,
		WardenMode:       supervise.WardenOff,
		Environ:          m.environ,
	}
	if m.mcpConfig != "" {
		req.MCPConfig = m.mcpConfig
		req.MCPTools = steward.LookupToolsFor(m.recall)
		req.MaxTurns = m.maxTurns
	}
	res, runErr := m.adapter.Run(ctx, req)
	ans := steward.Answer{Model: m.model}
	if res.HasUsage {
		ans.Usage = &steward.Usage{Input: res.Input, CacheWrite: res.CacheW, CacheRead: res.CacheR, Output: res.Output}
	}
	if runErr == nil && !res.IsError {
		ans.Text = res.Text
		return ans, nil
	}
	// Preserve structured diagnostic tail for shape/shadow reporting (S36a).
	label := m.adapter.Name()
	if label == "claude" {
		label = "claude -p"
	}
	var why []string
	switch {
	case res.TimedOut:
		why = append(why, fmt.Sprintf("%s timed out after %s", label, time.Duration(timeoutS)*time.Second))
	case res.ExitCode > 0:
		why = append(why, fmt.Sprintf("%s exited %d", label, res.ExitCode))
	case runErr != nil && !res.IsError:
		why = append(why, label+" failed: "+runErr.Error())
	default:
		why = append(why, label+" reported an error")
	}
	if res.GotJSON {
		if res.Subtype != "" {
			why = append(why, "subtype "+res.Subtype)
		}
		if res.Text != "" {
			why = append(why, "result: "+tailBytes(res.Text, failTail))
		}
		if res.ErrorsRaw != "" {
			why = append(why, "errors: "+tailBytes(res.ErrorsRaw, failTail))
		}
	} else if m.adapter.Capabilities().JSONOutput {
		why = append(why, "no JSON on stdout")
	}
	if msg := strings.TrimSpace(res.RawStderr); msg != "" {
		why = append(why, "stderr: "+tailBytes(msg, failTail))
	}
	return ans, errors.New(strings.Join(why, "; "))
}

// tailBytes is the last n bytes of s, cut at a whole character.
func tailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

// stewardCoppice is the coppice binary as this command's PATH finds it;
// a name it cannot find stays a name, and its delivery fails into the
// outbox.
func (e *Env) stewardCoppice(name string) string {
	if strings.Contains(name, "/") {
		return name
	}
	if p, err := lookPath(name, e.env["PATH"]); err == nil {
		return p
	}
	return name
}

func (e *Env) stewardMemory(cfg steward.Config) (steward.Memory, error) {
	return steward.OpenPandoMemory(e.dataHome(), cfg.PandoStore, cfg.PandoBranch)
}

func (e *Env) stewardRun(verb string, args []string) error {
	fs, state := e.stewardFlags(verb)
	harnessFlag := fs.String("harness", "", "harness adapter: auto, agy, claude, codex, pi, omp, opencode, sprig, or custom")
	agentFlag := fs.String("agent", "", "alias for --harness")
	wardenModeFlag := fs.String("warden-mode", "", "tri-state warden mode: off, audit, or enforce")
	branchFlag := fs.String("branch", "", "Pando R2 branch name (overrides config.json pando_branch)")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	s, cfg, err := openStewardStore(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	defer s.Close()
	if err := applyStewardOverrides(&cfg, *harnessFlag, *agentFlag, *wardenModeFlag, *branchFlag); err != nil {
		return e.stewardRefuse(err)
	}
	model, err := e.stewardModel(cfg, *state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	mem, err := e.stewardMemory(cfg)
	if err != nil {
		return e.stewardRefuse(err)
	}
	unlock, err := steward.Lock(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	defer unlock()
	r := &steward.Runner{Store: s, Model: model, Memory: mem, Caps: cfg.Caps, ViewBytes: cfg.ViewBytes, Lookup: model.MCPConfig != "",
		Rules:   cfg.RulesText,
		RecallK: cfg.RecallK, ModelName: model.Model, Known: paneNames(cfg.Panes), MaxEventTokens: int64(cfg.MaxEventTokens),
		Deliver: &steward.Outbox{Dir: filepath.Join(*state, "outbox"), Coppice: e.stewardCoppice(cfg.Coppice),
			Panes: cfg.Panes, Environ: e.Environ}}
	if cfg.MemoryDir != "" {
		st, err := filepath.Abs(*state)
		if err != nil {
			return e.stewardRefuse(err)
		}
		r.NoteOpen = "daisugi steward note-open NAME --state " + verify.ShlexQuote(st)
	}
	if verb == "serve" {
		r.Log = e.Stdout
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		e.out("steward: serving %s, looking every %d s\n", *state, cfg.PollS)
		if err := r.Serve(ctx, time.Duration(cfg.PollS)*time.Second); err != nil {
			return e.fail("steward serve", err)
		}
		return nil
	}
	out, err := r.RunOnce(context.Background())
	if err != nil {
		return e.fail("steward run-once", err)
	}
	if out.Event == nil {
		e.out("the inbox is empty\n")
		return nil
	}
	line := fmt.Sprintf("event %d from %s: %s", out.Event.ID, out.Event.Sender, out.Status)
	if out.Reason != "" {
		line += ": " + out.Reason
	}
	e.out("%s\n", line)
	if out.Status == steward.StatusFailed {
		return exit(1)
	}
	return nil
}

func (e *Env) stewardShadow(args []string) error {
	fs, state := e.stewardFlags("shadow")
	tr := fs.String("transcript", "", "a Claude Code transcript (JSONL)")
	limit := fs.Int("limit", 0, "take the first N messages, run at most N")
	dry := fs.Bool("dry", false, "build the turns only; no model call")
	since := fs.String("since", "", "take only messages at or after this RFC 3339 time (a live shadow)")
	viewBytes := fs.Int("view-bytes", 0, "the frozen view's budget for this run (default: the config's view_bytes)")
	dir := fs.String("dir", "", "the shadow folder (default: <state>/shadow)")
	maxDollars := fs.Float64("max-dollars", 0, "stop before the next event once the priced cost passes this (0: no cap)")
	harnessFlag := fs.String("harness", "", "harness adapter: auto, agy, claude, codex, pi, omp, opencode, or custom")
	agentFlag := fs.String("agent", "", "alias for --harness")
	wardenModeFlag := fs.String("warden-mode", "", "tri-state warden mode: off, audit, or enforce")
	branchFlag := fs.String("branch", "", "Pando R2 branch name (overrides config.json pando_branch)")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	if err := checkMaxDollars(*maxDollars); err != nil {
		return e.stewardRefuse(err)
	}
	if *tr == "" {
		return e.stewardRefuse(errors.New("shadow needs --transcript PATH"))
	}
	if *limit < 0 {
		return e.stewardRefuse(errors.New("--limit is 0 or more"))
	}
	cfg, err := steward.LoadConfig(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	if err := applyStewardOverrides(&cfg, *harnessFlag, *agentFlag, *wardenModeFlag, *branchFlag); err != nil {
		return e.stewardRefuse(err)
	}
	mem, err := e.stewardMemory(cfg)
	if err != nil {
		return e.stewardRefuse(err)
	}
	if *viewBytes != 0 {
		cfg.ViewBytes = *viewBytes
	}
	if cfg.ViewBytes < steward.MinViewBytes || cfg.ViewBytes > steward.MaxViewBytes {
		return e.stewardRefuse(fmt.Errorf("--view-bytes is from %d to %d", steward.MinViewBytes, steward.MaxViewBytes))
	}
	if *dir == "" {
		*dir = filepath.Join(*state, "shadow")
	}
	o := steward.ShadowOptions{Transcript: *tr, Dir: *dir, Limit: *limit, Dry: *dry, Since: *since,
		Memory: mem, Caps: cfg.Caps, ViewBytes: cfg.ViewBytes, Rules: cfg.RulesText, RecallK: cfg.RecallK, ModelName: cfg.Model, Out: e.Stdout,
		MaxEventTokens: int64(cfg.MaxEventTokens), Prices: cfg.Prices, MaxDollars: *maxDollars}
	if !*dry {
		// A draft replays real messages, so it may never act on them: no
		// tools at all, and so no workspace or envelope (drafts only).
		ad, modelName, err := e.resolveStewardAdapter(cfg)
		if err != nil {
			return e.stewardRefuse(fmt.Errorf("shadow needs a supported harness on PATH: %w", err))
		}
		o.ModelName = modelName
		o.Model = e.draftModel(ad, modelName, cfg)
	}
	rep, err := steward.Shadow(context.Background(), o)
	if err != nil {
		return e.fail("steward shadow", err)
	}
	if rep.Before > 0 {
		e.out("shadow: %d messages before --since left out\n", rep.Before)
	}
	e.out("shadow: %d stored, %d already there, %d skipped, %d run; drafts in %s\n", rep.Stored, rep.Duplicates,
		rep.Skipped, rep.Ran, filepath.Join(o.Dir, "drafts"))
	return nil
}

// stewardRescore scores a saved exam's answers again (S37): each size's
// report from the --json output of shape, against the set's key. It makes
// no call.
func (e *Env) stewardRescore(state, setPath, savedPath, branchFlag string, asJSON bool) error {
	cfg, err := steward.LoadConfig(state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	if err := applyStewardOverrides(&cfg, "", "", "", branchFlag); err != nil {
		return e.stewardRefuse(err)
	}
	mem, err := e.stewardMemory(cfg)
	if err != nil {
		return e.stewardRefuse(err)
	}
	f, err := os.Open(setPath)
	if err != nil {
		return e.stewardRefuse(err)
	}
	qs, err := steward.ReadShapeQuestions(f)
	f.Close()
	if err != nil {
		return e.stewardRefuse(err)
	}
	raw, err := os.ReadFile(savedPath)
	if err != nil {
		return e.stewardRefuse(err)
	}
	var exam struct {
		Sizes []struct {
			ViewBytes int                 `json:"view_bytes"`
			Dir       string              `json:"dir"`
			Report    steward.ShapeReport `json:"report"`
		} `json:"sizes"`
	}
	if err := json.Unmarshal(raw, &exam); err != nil {
		return e.stewardRefuse(fmt.Errorf("%s is not a shape --json report: %v", savedPath, err))
	}
	if len(exam.Sizes) == 0 {
		// An older run's --json: one bare report.
		var rep steward.ShapeReport
		if err := json.Unmarshal(raw, &rep); err != nil || len(rep.Results) == 0 {
			return e.stewardRefuse(fmt.Errorf("%s holds no shape results", savedPath))
		}
		exam.Sizes = append(exam.Sizes, struct {
			ViewBytes int                 `json:"view_bytes"`
			Dir       string              `json:"dir"`
			Report    steward.ShapeReport `json:"report"`
		}{Report: rep})
	}
	for i := range exam.Sizes {
		rep, err := steward.Rescore(exam.Sizes[i].Report, qs, nil, inRecordOf(mem))
		if err != nil {
			return e.stewardRefuse(err)
		}
		exam.Sizes[i].Report = rep
		if !asJSON {
			if len(exam.Sizes) > 1 {
				fmt.Fprintf(e.Stdout, "view %d bytes\n", exam.Sizes[i].ViewBytes)
			}
			rep.Print(e.Stdout)
		}
	}
	if asJSON {
		b, _ := json.MarshalIndent(exam, "", "  ")
		fmt.Fprintln(e.Stdout, string(b))
	}
	return nil
}

// inRecordOf is the score's record check (S37a): the memory's Has, through
// Pando's own recall and zoom; nil when the memory cannot say.
func inRecordOf(mem steward.Memory) func(string) bool {
	if pm, ok := mem.(steward.PandoMemory); ok {
		return pm.Has
	}
	return nil
}

// draftModel is the no-tools call of the shadow and the shape runs.
func (e *Env) draftModel(adapter supervise.HarnessAdapter, model string, cfg steward.Config) *draftModel {
	return &draftModel{adapter: adapter, model: model, timeoutS: cfg.TimeoutS,
		environ: pando.SkipEnvironWithList(e.Environ, e.dataHome())}
}

// stewardShape runs a shape set (S36): plain answers in one store, on one
// frozen view, with Pando's read-only zoom and date. Each run gets a
// folder of its own, by default <state>/shape/<UTC time>; the lookup
// server logs where each call looked to zoom.jsonl in it. --view-bytes
// may name several sizes: each runs in <dir>/<size>, one after another,
// with a cost line for each and one in total. --max-dollars stops the
// exam before the next question once the priced cost passes it.
func (e *Env) stewardShape(args []string) error {
	fs, state := e.stewardFlags("shape")
	set := fs.String("questions", "", "the question set (JSON lines)")
	sizesFlag := fs.String("view-bytes", "", "the frozen view's budget, or several sizes split by commas (default: the config's view_bytes)")
	dir := fs.String("dir", "", "the run's folder, new or empty (default: <state>/shape/<UTC time>)")
	maxTurns := fs.Int("max-turns", shapeMaxTurns, "each call's turn cap, a safety cap only")
	recall := fs.Bool("recall", false, "give the call Pando's recall beside zoom and date")
	maxDollars := fs.Float64("max-dollars", 0, "stop before the next question once the priced cost passes this (0: no cap)")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	rescore := fs.String("rescore", "", "score a saved exam's answers (its --json output) again with the set's key; no call")
	harnessFlag := fs.String("harness", "", "harness adapter: auto, agy, claude, codex, pi, omp, opencode, or custom")
	agentFlag := fs.String("agent", "", "alias for --harness")
	wardenModeFlag := fs.String("warden-mode", "", "tri-state warden mode: off, audit, or enforce")
	branchFlag := fs.String("branch", "", "Pando R2 branch name (overrides config.json pando_branch)")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	if *set == "" {
		return e.stewardRefuse(errors.New("shape needs --questions FILE"))
	}
	if *rescore != "" {
		return e.stewardRescore(*state, *set, *rescore, *branchFlag, *asJSON)
	}
	if *maxTurns < 1 || *maxTurns > 1000 {
		return e.stewardRefuse(errors.New("--max-turns is from 1 to 1000"))
	}
	if err := checkMaxDollars(*maxDollars); err != nil {
		return e.stewardRefuse(err)
	}
	cfg, err := steward.LoadConfig(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	if err := applyStewardOverrides(&cfg, *harnessFlag, *agentFlag, *wardenModeFlag, *branchFlag); err != nil {
		return e.stewardRefuse(err)
	}
	sizes := []int{cfg.ViewBytes}
	if *sizesFlag != "" {
		sizes = nil
		for _, f := range strings.Split(*sizesFlag, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil {
				return e.stewardRefuse(fmt.Errorf("--view-bytes: %q is not a whole number", f))
			}
			sizes = append(sizes, n)
		}
	}
	for _, n := range sizes {
		if n < steward.MinViewBytes || n > steward.MaxViewBytes {
			return e.stewardRefuse(fmt.Errorf("--view-bytes is from %d to %d", steward.MinViewBytes, steward.MaxViewBytes))
		}
	}
	if *dir == "" {
		*dir = filepath.Join(*state, "shape", time.Now().UTC().Format("20060102T150405Z"))
	}
	mem, err := e.stewardMemory(cfg)
	if err != nil {
		return e.stewardRefuse(err)
	}
	adapter, modelName, err := e.resolveStewardAdapter(cfg)
	if err != nil {
		return e.stewardRefuse(fmt.Errorf("shape needs a supported harness on PATH: %w", err))
	}
	self, err := install.Self()
	if err != nil {
		return e.stewardRefuse(err)
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return e.stewardRefuse(err)
	}
	out := e.Stdout
	if *asJSON {
		out = io.Discard
	}
	type sizeRun struct {
		ViewBytes int                 `json:"view_bytes"`
		Dir       string              `json:"dir"`
		Report    steward.ShapeReport `json:"report"`
	}
	exam := struct {
		Sizes   []sizeRun         `json:"sizes"`
		Cost    steward.ShapeCost `json:"cost"`
		Dollars float64           `json:"dollars"`
		Priced  int               `json:"priced"`
		Not     int               `json:"not_priced"`
		Stopped string            `json:"stopped,omitempty"`
	}{Sizes: []sizeRun{}}
	dearest := 0.0
	for _, size := range sizes {
		runDir := abs
		if len(sizes) > 1 {
			runDir = filepath.Join(abs, strconv.Itoa(size))
		}
		zoomLog := filepath.Join(runDir, "zoom.jsonl")
		model := e.draftModel(adapter, modelName, cfg)
		model.system, model.maxTurns, model.recall = shapeSystem, *maxTurns, *recall
		if *recall {
			model.system = shapeRecallSystem
		}
		if adapter.Capabilities().MCPConfig {
			model.mcpConfig = steward.LookupMCPConfigBranch(self, cfg.PandoStore, cfg.PandoBranch, e.dataHome(), zoomLog, *recall)
		}
		if len(sizes) > 1 {
			fmt.Fprintf(out, "view %d bytes, in %s\n", size, runDir)
		}
		rep, err := steward.Shape(context.Background(), steward.ShapeOptions{Questions: *set, Dir: runDir,
			Model: model, Memory: mem, Caps: cfg.Caps, ViewBytes: size, Rules: cfg.RulesText,
			ModelName: modelName, Roster: paneNames(cfg.Panes), Lookup: adapter.Capabilities().MCPConfig, ZoomLog: zoomLog, Prices: cfg.Prices,
			MaxDollars: *maxDollars, Spent: exam.Cost.Dollars, Dearest: dearest, InRecord: inRecordOf(mem), Out: out})
		if err != nil {
			return e.fail("steward shape", err)
		}
		exam.Sizes = append(exam.Sizes, sizeRun{ViewBytes: size, Dir: runDir, Report: rep})
		dearest = max(dearest, rep.Dearest)
		exam.Cost.Merge(rep.All.Cost, cfg.Prices)
		if rep.Stopped != "" {
			exam.Stopped = rep.Stopped
			break
		}
	}
	exam.Dollars, exam.Not, exam.Priced = exam.Cost.Dollars, exam.Cost.Unknown, exam.Cost.Calls-exam.Cost.Unknown
	fmt.Fprint(out, exam.Cost.Line("in total"))
	if *asJSON {
		e.printJSON(exam)
	} else {
		e.out("answers and drafts in %s\n", *dir)
	}
	return nil
}

// checkMaxDollars refuses a --max-dollars that is not 0 or more.
func checkMaxDollars(v float64) error {
	if !(v >= 0) || math.IsInf(v, 0) {
		return errors.New("--max-dollars is 0 (no cap) or more")
	}
	return nil
}

// stewardCost prints each event's tokens and dollars, and the total, at
// the config's prices (S17b).
func (e *Env) stewardCost(args []string) error {
	fs, state := e.stewardFlags("cost")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	s, cfg, err := openStewardStore(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	defer s.Close()
	rep, err := s.Cost(cfg.Prices)
	if err != nil {
		return e.fail("steward cost", err)
	}
	if *asJSON {
		e.printJSON(rep)
		return nil
	}
	plural := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	counts := func(u steward.Usage) string {
		return fmt.Sprintf("in %d, cache write %d, cache read %d, out %d", u.Input, u.CacheWrite, u.CacheRead, u.Output)
	}
	unknown := func(n int) string {
		if n == 0 {
			return ""
		}
		return fmt.Sprintf(" (%s with no usage, not priced)", plural(n, "call"))
	}
	for _, ev := range rep.Events {
		e.out("event %d from %s (%s): %s, %s: $%.4f%s\n", ev.EventID, ev.Sender, ev.Status, plural(ev.Calls, "call"),
			counts(ev.Usage), ev.Dollars, unknown(ev.Unknown))
	}
	p := rep.Prices
	e.out("total: %s, %s: $%.4f%s\nprices per million tokens: in $%g, cache write $%g, cache read $%g, out $%g\n",
		plural(len(rep.Events), "event"), counts(rep.Usage), rep.Dollars, unknown(rep.Unknown), p.Input, p.CacheWrite,
		p.CacheRead, p.Output)
	return nil
}

// stewardNoteOpen prints one memory file (S35). It reads config.json and
// the file, and writes, makes and locks nothing (L20): it never opens
// the store, which would make the state folder.
func (e *Env) stewardNoteOpen(args []string) error {
	fs, state := e.stewardFlags("note-open")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	// NAME may come before or after --state.
	if fs.NArg() < 1 {
		return e.stewardRefuse(errors.New("note-open needs one NAME"))
	}
	name := fs.Arg(0)
	if err := fs.Parse(fs.Args()[1:]); err != nil {
		return exit(2)
	}
	if fs.NArg() != 0 {
		return e.stewardRefuse(errors.New("note-open takes one NAME"))
	}
	if !steward.ValidNoteName(name) {
		return e.stewardRefuse(steward.ErrNoteName)
	}
	cfg, err := steward.LoadConfig(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	if cfg.MemoryDir == "" {
		return e.stewardRefuse(errors.New("config.json names no memory_dir, so there is no memory file to open"))
	}
	text, err := steward.NoteOpen(cfg.MemoryDir, name)
	if err != nil {
		return e.fail("steward note-open", err)
	}
	e.out("%s", text)
	return nil
}

// stewardNotesImport adds a file of notes, each with the memory file it
// came from (S12a). The whole file is checked before the store is opened,
// so a refused file writes nothing, not even the store.
func (e *Env) stewardNotesImport(args []string) error {
	fs, state := e.stewardFlags("notes import")
	if err := fs.Parse(args); err != nil {
		return exit(2)
	}
	if fs.NArg() < 1 {
		return e.stewardRefuse(errors.New("notes import needs one FILE"))
	}
	path := fs.Arg(0)
	if err := fs.Parse(fs.Args()[1:]); err != nil {
		return exit(2)
	}
	if fs.NArg() != 0 {
		return e.stewardRefuse(errors.New("notes import takes one FILE"))
	}
	f, err := os.Open(path)
	if err != nil {
		return e.stewardRefuse(err)
	}
	ns, problems := steward.ParseNoteImport(f)
	f.Close()
	if len(problems) > 0 {
		return e.stewardRefuse(fmt.Errorf("%s is refused, nothing was added:\n%s", path, strings.Join(problems, "\n")))
	}
	s, _, err := openStewardStore(*state)
	if err != nil {
		return e.stewardRefuse(err)
	}
	defer s.Close()
	added, dup, err := s.ImportNotes(ns)
	if err != nil {
		return e.fail("steward notes import", err)
	}
	e.out("imported %d notes, %d already there\n", added, dup)
	return nil
}

// paneNames is every lead the config maps to a pane, in a fixed order.
func paneNames(panes map[string]string) []string {
	out := make([]string, 0, len(panes))
	for k := range panes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
