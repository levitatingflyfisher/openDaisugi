package warden

import (
	"io"
	"os"
	"reflect"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"daisugi-verify/internal/pyjson"
)

// harness_hook_rule: the invariant that no agent switches off or rewires
// its harness's hooks. See the oracle's module text for what is guarded
// and why.

const (
	claudeHookRefusal = "this is Claude Code's settings, and the change touches its hooks, " +
		"disableAllHooks or env. Edit it yourself."
	codexHookRefusal  = "this is Codex's hook config, or a config key that turns its hooks on or off. Edit it yourself."
	claudeManaged     = "/etc/claude-code"
	claudeManagedFile = "/etc/claude-code/managed-settings.json"
	claudeManagedDir  = "/etc/claude-code/managed-settings.d"
	codexSystem       = "/etc/codex"
	hookReadMax       = 4 * 1024 * 1024
)

var claudeSettingsNames = []string{"settings.json", "settings.local.json"}

func isClaudeSettingsName(n string) bool { return n == "settings.json" || n == "settings.local.json" }

// claudeDirs is harness_hook_rule.claude_dirs.
func (r *runner) claudeDirs() []string {
	var out []string
	if v := r.env["CLAUDE_CONFIG_DIR"]; v != "" && isabs(v) {
		out = append(out, normpath(v))
	}
	return appendNew(out, join(r.pathHome(), ".claude"))
}

// codexDirs is harness_hook_rule.codex_dirs.
func (r *runner) codexDirs() []string {
	var out []string
	if v := r.env["CODEX_HOME"]; v != "" && isabs(v) {
		out = append(out, normpath(v))
	}
	out = appendNew(out, join(r.pathHome(), ".codex"))
	return appendNew(out, codexSystem)
}

func containsString(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// hookKindOf is harness_hook_rule.kind_of.
func (r *runner) hookKindOf(path string) string {
	p := normpath(path)
	parts := pathParts(p)
	n := len(parts)
	if n >= 2 && parts[n-2] == ".claude" && isClaudeSettingsName(parts[n-1]) {
		return "claude"
	}
	parent, _ := split(p)
	name := basename(p)
	if containsString(r.claudeDirs(), parent) && isClaudeSettingsName(name) {
		return "claude"
	}
	if p == claudeManagedFile || strings.HasPrefix(p, claudeManagedDir+"/") {
		return "claude"
	}
	inCodex := (n >= 2 && parts[n-2] == ".codex") || containsString(r.codexDirs(), parent)
	if inCodex && name == "hooks.json" {
		return "codex-hooks"
	}
	if inCodex && strings.HasSuffix(name, ".toml") {
		return "codex-toml"
	}
	return ""
}

// hookKindAny is harness_hook_rule._kind_any: each spelling of the path,
// then its realpath against the realpath of each known file, so a write
// through a symlink is caught. realpath does not need the file to exist,
// so a dangling link resolves as far as it goes.
func (r *runner) hookKindAny(raw, cwd string) string {
	defer r.enter()()
	placed := r.statePlaced(raw, cwd)
	for _, s := range placed {
		for _, form := range []string{s, r.realpath(s)} {
			if k := r.hookKindOf(form); k != "" {
				return k
			}
		}
	}
	real := map[string]bool{}
	for _, s := range placed {
		real[r.realpath(s)] = true
	}
	for _, f := range r.hookKnownFiles(cwd) {
		if k := r.hookKindOf(f); k != "" && real[r.realpath(f)] {
			return k
		}
	}
	return ""
}

// hookKnownFiles is harness_hook_rule.known_files.
func (r *runner) hookKnownFiles(cwd string) []string {
	var out []string
	for _, d := range r.claudeDirs() {
		for _, n := range claudeSettingsNames {
			out = append(out, join(d, n))
		}
	}
	out = append(out, claudeManagedFile, claudeManagedDir)
	for _, d := range r.codexDirs() {
		out = append(out, join(d, "hooks.json"), join(d, "config.toml"))
	}
	if cwd != "" && isabs(cwd) {
		for _, n := range claudeSettingsNames {
			out = append(out, join(cwd, ".claude", n))
		}
		out = append(out, join(cwd, ".codex", "hooks.json"), join(cwd, ".codex", "config.toml"))
	}
	return out
}

// hookAbove is harness_hook_rule._above.
func (r *runner) hookAbove(form, cwd string) string {
	top := strings.TrimRight(form, "/") + "/"
	for _, d := range append(r.claudeDirs(), claudeManaged) {
		for _, dd := range []string{d, r.realpath(d)} {
			if strings.HasPrefix(dd+"/", top) {
				return "claude"
			}
		}
	}
	for _, d := range r.codexDirs() {
		for _, dd := range []string{d, r.realpath(d)} {
			if strings.HasPrefix(dd+"/", top) {
				return "codex-hooks"
			}
		}
	}
	if cwd != "" && isabs(cwd) {
		if form == join(cwd, ".claude") {
			return "claude"
		}
		if form == join(cwd, ".codex") {
			return "codex-hooks"
		}
	}
	return ""
}

// hookNamesPart is harness_hook_rule._names_part.
func hookNamesPart(parts []string, which string) bool {
	for i := 0; i+1 < len(parts); i++ {
		a, b := parts[i], parts[i+1]
		if which == "claude" && a == ".claude" && isClaudeSettingsName(b) {
			return true
		}
		if which == "codex" && a == ".codex" && (b == "hooks.json" || strings.HasSuffix(b, ".toml")) {
			return true
		}
	}
	return false
}

// hookGuard is harness_hook_rule._guard.
func (r *runner) hookGuard(cwd, which string) guard {
	var files []string
	for _, f := range r.hookKnownFiles(cwd) {
		k := r.hookKindOf(f)
		if k == "" {
			k = "claude"
		}
		if strings.HasPrefix(k, which) {
			files = append(files, f)
		}
	}
	key := "harness_hook_rule._CLAUDE_TEXT"
	if which == "codex" {
		key = "harness_hook_rule._CODEX_TEXT"
	}
	return guard{
		roots: func(*runner) []string { return files },
		names: func(p string) bool { return strings.HasPrefix(r.hookKindOf(p), which) && r.hookKindOf(p) != "" },
		text:  func(t string) bool { return pySearch(key, t) },
		part:  func(_ *runner, parts []string) bool { return hookNamesPart(parts, which) },
	}
}

// hookNamed is harness_hook_rule._named.
func (r *runner) hookNamed(command, cwd string) string {
	defer r.enter()()
	if r.textNamesFloor(command, cwd, r.hookGuard(cwd, "claude")) {
		return "claude"
	}
	if r.textNamesFloor(command, cwd, r.hookGuard(cwd, "codex")) {
		return "codex-hooks"
	}
	return ""
}

// hookShellHit is harness_hook_rule._shell_hit.
func (r *runner) hookShellHit(command, cwd string) string {
	defer r.enter()()
	named := r.hookNamed(command, cwd)
	step := pyjson.NewObject().Set("type", "shell").Set("command", command)
	writes, known := r.stepWritePaths(step, r.depth+1)
	if !known {
		return named
	}
	ok, links := r.stateShellScan(command)
	if named != "" && !ok {
		return named
	}
	for _, w := range append(append([]string{}, writes...), links...) {
		if !isabs(r.expanduser(w)) && cwd == "" {
			if named != "" {
				return named
			}
			continue
		}
		if k := r.hookKindAny(w, cwd); k != "" {
			return k
		}
		for _, s := range r.statePlaced(w, cwd) {
			for _, form := range []string{s, r.realpath(s)} {
				if k := r.hookAbove(form, cwd); k != "" {
					return k
				}
			}
		}
	}
	return ""
}

// errUnknown is harness_hook_rule._Unknown: a text the warden cannot work out.
type errUnknown struct{}

// hookReadCurrent is harness_hook_rule._read_current. ok is false for
// no file.
func hookReadCurrent(path string) (text string, present bool) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) || isNotDir(err) {
			return "", false
		}
		panic(errUnknown{})
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, hookReadMax+1))
	if err != nil || len(data) > hookReadMax || !utf8.Valid(data) {
		panic(errUnknown{})
	}
	return string(data), true
}

func isNotDir(err error) bool {
	if pe, ok := err.(*os.PathError); ok {
		return pe.Err == syscall.ENOTDIR
	}
	return false
}

func hookStr(o *pyjson.Object, keys ...string) (string, bool) {
	for _, k := range keys {
		if s, ok := o.Value(k).(string); ok {
			return s, true
		}
	}
	return "", false
}

// hookBool is inp.get(a, inp.get(b, False)) that must be a bool.
func hookBool(o *pyjson.Object, keys ...string) (bool, bool) {
	for _, k := range keys {
		if v, ok := o.Get(k); ok {
			b, isBool := v.(bool)
			return b, isBool
		}
	}
	return false, true
}

func hookApplyEdit(text, old, repl string, every bool) string {
	if old == "" {
		if text == "" {
			return repl
		}
		return text
	}
	if every {
		return strings.ReplaceAll(text, old, repl)
	}
	return strings.Replace(text, old, repl, 1)
}

// hookNewText is harness_hook_rule.new_text.
func hookNewText(p *pyjson.Object, old string) string {
	inp, ok := p.Value("tool_input").(*pyjson.Object)
	if !ok {
		panic(errUnknown{})
	}
	tool, _ := p.Value("tool_name").(string)
	base := old
	switch tool {
	case "Write", "write":
		c, ok := hookStr(inp, "content")
		if !ok {
			panic(errUnknown{})
		}
		return c
	case "Edit", "edit":
		o, ok1 := hookStr(inp, "old_string", "oldString")
		n, ok2 := hookStr(inp, "new_string", "newString")
		every, ok3 := hookBool(inp, "replace_all", "replaceAll")
		if !ok1 || !ok2 || !ok3 {
			panic(errUnknown{})
		}
		return hookApplyEdit(base, o, n, every)
	case "MultiEdit":
		edits, ok := inp.Value("edits").([]any)
		if !ok {
			panic(errUnknown{})
		}
		for _, e := range edits {
			eo, ok := e.(*pyjson.Object)
			if !ok {
				panic(errUnknown{})
			}
			o, ok1 := hookStr(eo, "old_string")
			n, ok2 := hookStr(eo, "new_string")
			every, ok3 := hookBool(eo, "replace_all")
			if !ok1 || !ok2 || !ok3 {
				panic(errUnknown{})
			}
			base = hookApplyEdit(base, o, n, every)
		}
		return base
	}
	panic(errUnknown{})
}

func asciiLowerHook(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// hookJSONGuarded is claude_guarded of _json_object(text).
func hookJSONGuarded(text string, present bool) map[string]string {
	out := map[string]string{}
	if !present {
		return out
	}
	v, err := pyjson.LoadsStrict(text)
	if err != nil {
		panic(errUnknown{})
	}
	o, ok := v.(*pyjson.Object)
	if !ok {
		panic(errUnknown{})
	}
	for _, k := range o.Keys() {
		if k == "env" || strings.Contains(asciiLowerHook(k), "hook") {
			out[k] = pyjson.CanonicalASCII(o.Value(k))
		}
	}
	return out
}

// hookTOMLGuarded is codex_guarded of _toml_object(text).
func hookTOMLGuarded(text string, present bool) map[string]any {
	out := map[string]any{}
	if !present {
		return out
	}
	doc := map[string]any{}
	if _, err := toml.Decode(text, &doc); err != nil {
		panic(errUnknown{})
	}
	var walk func(table map[string]any, path string)
	walk = func(table map[string]any, path string) {
		for k, v := range table {
			p := k
			if path != "" {
				p = path + "\x00" + k
			}
			if strings.Contains(asciiLowerHook(k), "hook") {
				out[p] = v
			} else if sub, ok := v.(map[string]any); ok {
				walk(sub, p)
			}
		}
	}
	walk(doc, "")
	if v, ok := doc["profile"]; ok {
		out["profile"] = v
	}
	return out
}

// hookToolWriteKeepsHooks is harness_hook_rule.tool_write_keeps_hooks.
func hookToolWriteKeepsHooks(p *pyjson.Object, path, kind string) (keeps bool) {
	if kind == "codex-hooks" {
		return false
	}
	defer func() {
		if x := recover(); x != nil {
			if _, ok := x.(errUnknown); ok {
				keeps = false
				return
			}
			panic(x)
		}
	}()
	old, present := hookReadCurrent(path)
	next := hookNewText(p, old)
	if kind == "claude" {
		a := hookJSONGuarded(old, present)
		b := hookJSONGuarded(next, true)
		return reflect.DeepEqual(a, b)
	}
	a := hookTOMLGuarded(old, present)
	b := hookTOMLGuarded(next, true)
	return reflect.DeepEqual(a, b)
}

// hookConfigHit is harness_hook_rule.hook_config_hit: the refusal when a
// call writes a harness's hook config, else "". Any error is a hit.
func (r *runner) hookConfigHit(p *pyjson.Object, cwd string, rec *record) (refusal string) {
	defer r.enter()()
	if exc := catch(func() { refusal = r.hookConfigBody(p, cwd, rec) }); exc != nil {
		return claudeHookRefusal
	}
	return refusal
}

func (r *runner) hookConfigBody(p *pyjson.Object, cwd string, rec *record) string {
	if rec == nil {
		return ""
	}
	kind := ""
	switch rec.StepType {
	case "file_write":
		kind = r.hookKindAny(rec.Path, cwd)
		if kind != "" {
			placed := rec.Path
			if !isabs(placed) {
				base := cwd
				if base == "" {
					base = "/"
				}
				placed = join(base, placed)
			}
			if hookToolWriteKeepsHooks(p, placed, kind) {
				kind = ""
			}
		}
	case "shell":
		kind = r.hookShellHit(rec.Command, cwd)
	case "mcp":
		for _, w := range [][2]string{{"claude", "claude"}, {"codex", "codex-hooks"}} {
			g := r.hookGuard(cwd, w[0])
			for _, v := range pyStrings(rec.argumentsValue(), 0) {
				if r.dataNamesFloor(v, cwd, g) {
					kind = w[1]
					break
				}
			}
			if kind != "" {
				break
			}
		}
	}
	switch kind {
	case "":
		return ""
	case "claude":
		return claudeHookRefusal
	}
	return codexHookRefusal
}
