package sprig

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"daisugi-verify/pando"
)

// sprig carries Pando R2, the conversation memory, in process (the rule
// of ADR-0023: the view is the memory). A run with a store
// (--pando-store, else SPRIG_PANDO_STORE):
//
//   - puts the store's view in its system prompt, the same bytes on every
//     turn, so the wire's prompt cache keeps it (at most pando.ContextMax
//     bytes a view; a child of the tree carries its parent's view too);
//   - offers recall, zoom and date as its own tools, named as the pando
//     MCP server names them (mcp__pando__recall ...), so the warden judges
//     them as it judges that server's calls;
//   - logs its turn through the hook path the Claude Code hooks use: the
//     task when the run starts, the answer and a line for each tool call
//     when it ends.
//
// A run with no store, or a worker (DAISUGI_PANDO_SKIP), logs nowhere and
// says so once. No model call is made for the memory: tend builds the
// summaries apart.

// pandoSkip marks a process as no chat of the owner's.
const pandoSkip = pando.SkipVar + "=1"

// PandoToolPrefix is the name prefix of the memory's tools.
const PandoToolPrefix = "mcp__pando__"

// PandoTool is one read tool of the memory as a sprig tool.
type PandoTool struct {
	mem  *pando.Harness
	name string // recall, zoom or date
}

func (t PandoTool) Name() string { return PandoToolPrefix + t.name }
func (t PandoTool) Run(in map[string]any) (string, error) {
	return t.mem.Call(t.name, nonNilInput(in))
}

// pandoRun is the memory of one run.
type pandoRun struct {
	mem   *pando.Harness
	start time.Time
}

// DataDirVar overrides the openDaisugi data directory (holding pando/ and
// config.yaml) when set to a usable absolute path (leading "~" or "~/"
// expanded against home).
const DataDirVar = "DAISUGI_DATA_DIR"

func usableDataPath(v, home string) string {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return ""
	case v == "~":
		v = home
	case strings.HasPrefix(v, "~/"):
		v = home + v[1:]
	}
	if !strings.HasPrefix(v, "/") {
		return ""
	}
	return filepath.Clean(v)
}

// sprigDataHome resolves the openDaisugi data home for sprig using the
// canonical openDaisugi precedence (matching opendaisugi.datahome):
//  1. $OPENDAISUGI_HOME when usable;
//  2. else $DAISUGI_DATA_DIR (legacy alias) when usable;
//  3. else pando.DataHome ($XDG_DATA_HOME/opendaisugi when ~/.opendaisugi
//     does not exist, then ~/.opendaisugi).
func sprigDataHome(getenv func(string) string, home string) string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if d := usableDataPath(getenv("OPENDAISUGI_HOME"), home); d != "" {
		return d
	}
	if d := usableDataPath(getenv(DataDirVar), home); d != "" {
		return d
	}
	return pando.DataHome(getenv, home)
}

var pandoLineTagRe = regexp.MustCompile(`(?is)<pando-line>.*?</pando-line>`)

// stripPandoLineAsk removes pando.LineAsk lines from a rendered view so sprig
// controls explicitly (via --pando-line ask) whether the model is asked for
// <pando-line> tags.
func stripPandoLineAsk(view string) string {
	if !strings.Contains(view, pando.LineAsk) {
		return view
	}
	lines := strings.Split(view, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if strings.TrimSpace(l) == pando.LineAsk {
			continue
		}
		out = append(out, l)
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

// stripPandoLineTags strips <pando-line>...</pando-line> control tags from
// model output before emitting user-facing answers. If the reply held only a
// tag, its inner text is returned without tags.
func stripPandoLineTags(text string) string {
	if !pandoLineTagRe.MatchString(text) {
		return text
	}
	fallback := pando.ReplyLine(text)
	cleaned := pandoLineTagRe.ReplaceAllString(text, "")
	lines := strings.Split(cleaned, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	cleaned = strings.TrimSpace(strings.Join(lines, "\n"))
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

// openPando opens the run's memory. It returns nil and the one line to
// print when the run has none.
func openPando(store, session string, readOnly bool) (*pandoRun, string, error) {
	cwd, _ := os.Getwd()
	home := os.Getenv("HOME")
	mem, notice, err := pando.OpenHarness(pando.HarnessConfig{
		DataHome: sprigDataHome(os.Getenv, home), Store: store, Harness: "sprig",
		Session: session, Cwd: cwd, Home: home, Getenv: os.Getenv, ReadOnly: readOnly})
	if err != nil || mem == nil {
		return nil, notice, err
	}
	return &pandoRun{mem: mem, start: time.Now()}, "", nil
}

// tools are the memory's tools, by their sprig names.
func (p *pandoRun) tools() ([]MCPToolDef, map[string]Tool) {
	var defs []MCPToolDef
	tools := map[string]Tool{}
	for _, d := range p.mem.Tools() {
		t := PandoTool{mem: p.mem, name: d.Name}
		defs = append(defs, MCPToolDef{Name: t.Name(), Description: d.Description, Schema: d.Schema})
		tools[t.Name()] = t
	}
	return defs, tools
}

// system is the system prompt with the memory before it: the view, then
// how to call the tools on this wire. base is the prompt the run would
// have had. When askLine is true, it also asks the model for a <pando-line>
// self-summary so the reply skips level-0 model compression.
func (p *pandoRun) system(base, wire string, defs []MCPToolDef, askLine bool) string {
	var b strings.Builder
	if v := p.mem.ContextData(); v != "" {
		b.WriteString(strings.TrimRight(v, "\n"))
		b.WriteString("\n\n")
	} else {
		b.WriteString("Pando memory: it holds no message yet.\n\n")
	}
	names := make([]string, len(defs))
	for i, d := range defs {
		names[i] = d.Name
	}
	b.WriteString("Your memory tools are " + strings.Join(names, ", ") +
		". The view above is the whole view: there is no view tool. The memory is read only.\n")
	if usesTextTools(wire) {
		b.WriteString("Call a memory tool as any tool, alone in a sprig-tool block:\n")
		for _, d := range defs {
			b.WriteString("  " + d.Name + " " + schemaFields(d.Schema) + "\n")
		}
		b.WriteString(_toolFence + "\n{\"tool\":\"" + PandoToolPrefix + "recall\",\"input\":{\"query\":\"sqlite index\"}}\n```\n")
	}
	if askLine {
		b.WriteString("\n" + pando.LineAsk + "\n")
	}
	b.WriteString("\n")
	b.WriteString(base)
	return b.String()
}

// schemaFields is a tool's fields as the claude-code prompt lists them:
// {"id","n"}.
func schemaFields(schema map[string]any) string {
	props, _ := schema["properties"].(map[string]any)
	req, _ := schema["required"].([]string)
	var names []string
	names = append(names, req...)
	for _, k := range sortedKeys(props) {
		seen := false
		for _, r := range req {
			seen = seen || r == k
		}
		if !seen {
			names = append(names, k+"?")
		}
	}
	return "{\"" + strings.Join(names, "\",\"") + "\"}"
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// logTask logs the run's task as the user's message.
func (p *pandoRun) logTask(task string) error {
	return p.mem.LogTurn(context.Background(), pando.TurnMsg{Role: "user", Text: task, AtMs: p.start.UnixMilli()})
}

// logEnd logs the run's answer, or why it failed, with one line for each
// tool call of the run, as the importer writes a Claude Code call. line,
// when non-empty, passes through to Pando's Message.Line so level-0 build
// skips model compression natively.
func (p *pandoRun) logEnd(history []Message, answer string, runErr error, line string) error {
	text := answer
	if runErr != nil {
		text = "the run failed: " + runErr.Error()
	}
	var calls []string
	for _, m := range history {
		if m.Role != "assistant" {
			continue
		}
		for _, c := range m.Calls {
			in := map[string]any{}
			for k, v := range c.Input {
				in[k] = v
			}
			if cmd, ok := in["cmd"]; ok { // bash names its line cmd
				in["command"] = cmd
			}
			calls = append(calls, "- "+pando.CallSummary(c.Name, in))
		}
	}
	if len(calls) > 0 {
		text = strings.TrimRight(text, "\n") + "\n\nTools used:\n" + strings.Join(calls, "\n")
	}
	at := time.Now().UnixMilli()
	if at <= p.start.UnixMilli() {
		at = p.start.UnixMilli() + 1
	}
	return p.mem.LogTurn(context.Background(), pando.TurnMsg{Role: "assistant", Text: text, AtMs: at, Line: strings.TrimSpace(line)})
}

// spawnEnv is what the spawn tool tells the tree command: the store, and
// the parent's scope (the store's root, or its branch), so tree run gives
// the child its branch.
func (p *pandoRun) spawnEnv() []string {
	parent := p.mem.Branch()
	if parent == "" {
		parent = pando.ParentStore
	}
	return []string{pando.StoreVar + "=" + p.mem.Store(), pando.ParentVar + "=" + parent}
}

// withEnv is env with each NAME=VALUE of set in place of its name.
func withEnv(env []string, set ...string) []string {
	if len(set) == 0 {
		return env
	}
	out := make([]string, 0, len(env)+len(set))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		keep := true
		for _, s := range set {
			if n, _, _ := strings.Cut(s, "="); n == name {
				keep = false
			}
		}
		if keep {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}
