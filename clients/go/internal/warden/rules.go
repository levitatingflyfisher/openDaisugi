package warden

import (
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"daisugi-verify/internal/datahome"
	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/shell"
	"daisugi-verify/internal/verify"
)

// This file ports the warden's hard-deny rules: pane_rule.py (no agent
// answers an ask or reads a secret) and floor_config.py (no agent edits
// the floor's config or OpenCode's). Every regex runs the oracle's own
// pattern with Python's re semantics (see pyregex.go).

const (
	paneRefusal       = "a pane can propose. It cannot allow."
	floorRefusal      = "this is the floor's own config. Edit it yourself."
	opencodeRefusal   = "this is OpenCode's config or warden plugin. Edit it yourself."
	shellStartRefusal = "this is a shell's start file, which every shell reads first. Edit it yourself."
	daisugiRefusal    = "this is daisugi's own config. Edit it yourself."
	// homeOpaqueRefusal is floor_config.HOME_OPAQUE_REFUSAL.
	homeOpaqueRefusal = "this line may set HOME where the warden cannot follow it, and uses ~ or $HOME " +
		"after that, so the warden cannot tell which paths it touches. Write the paths out."
	// chatRefusal is pane_rule.CHAT_REFUSAL: the chat verbs read, they do
	// not allow.
	chatRefusal = "the chat and an agent's messages are the operator's to read."
)

// jsonUnescaped is pane_rule.json_unescaped: JSON string escapes decoded
// once. A \uXXXX that is not a surrogate becomes its character, and a
// backslash before any other character drops.
func jsonUnescaped(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		c := text[i]
		if c == '\\' && i+1 < len(text) {
			if text[i+1] == 'u' && i+6 <= len(text) {
				if v, err := strconv.ParseUint(text[i+2:i+6], 16, 32); err == nil && isHex4(text[i+2:i+6]) &&
					(v < 0xD800 || v > 0xDFFF) {
					b.WriteRune(rune(v))
					i += 6
					continue
				}
			}
			b.WriteByte(text[i+1])
			i += 2
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

// isHex4 reports whether s is four hex digits, with no sign.
func isHex4(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// chatWireHit is pane_rule.chat_wire_hit: a shell line that sends
// floor.chat or pane.messages on the coppice wire, as typed or with its
// JSON escapes decoded.
func (r *runner) chatWireHit(rec *record) bool {
	defer r.enter()()
	if rec == nil || rec.StepType != "shell" {
		return false
	}
	if !pySearch("pane_rule._CHAT_WIRE_TEXT", rec.Command) &&
		!pySearch("pane_rule._CHAT_WIRE_TEXT", jsonUnescaped(rec.Command)) {
		return false
	}
	// A chat verb is read only when it is sent: the line must open a way
	// to a server or run outside the pane's tree, where any server reads it
	// as the operator's.
	return pySearch("pane_rule._CHAT_TRANSPORT", rec.Command) || pySearch("pane_rule._OTHER_SERVER", rec.Command) ||
		pySearch("pane_rule._WRAPPER_HEAD", rec.Command) || pySearch("pane_rule._WRAPPER_ANYWHERE", rec.Command)
}

// shellDeniesFromOutside is pane_rule.shell_denies_from_outside.
func shellDeniesFromOutside(command string) bool {
	if !pySearch("pane_rule._DENY_TEXT", command) {
		return false
	}
	return pySearch("pane_rule._OTHER_SERVER", command) || pySearch("pane_rule._WRAPPER_HEAD", command) ||
		pySearch("pane_rule._WRAPPER_ANYWHERE", command)
}

func secretFileSearch(s string) bool { return pySearch("pane_rule._SECRET_FILE", s) }

const webAnswerRoute = "/api/ask/answer"

var valueOptions = set("--socket", "--remote", "--data-dir")

// homeSpellings is pane_rule._home_spellings.
func (r *runner) homeSpellings(text string) string {
	home := r.pathHome()
	text = strings.ReplaceAll(text, "${HOME}", home)
	text = strings.ReplaceAll(text, "$HOME", home)
	return pySub("pane_rule._home_spellings#0", text, func(g []string) string { return g[1] + home })
}

func isAllowWords(words []string) bool {
	for i, w := range words {
		if basename(w) != "coppice" {
			continue
		}
		j := i + 1
		for j < len(words) && strings.HasPrefix(words[j], "--") {
			if valueOptions[words[j]] {
				j += 2
			} else {
				j++
			}
		}
		if j+1 < len(words) && words[j] == "agent" && words[j+1] == "allow" {
			return true
		}
	}
	return false
}

var daisugiModules = set("opendaisugi.cli", "opendaisugi.cli_entry")

// daisugiArgStarts is pane_rule._daisugi_arg_starts: the index after each
// word that names the daisugi program, or python -m opendaisugi.cli.
func daisugiArgStarts(words []string) []int {
	var starts []int
	for i, w := range words {
		if basename(w) == "daisugi" {
			starts = append(starts, i+1)
		} else if w == "-m" && i >= 1 && strings.HasPrefix(basename(words[i-1]), "python") &&
			i+1 < len(words) && daisugiModules[words[i+1]] {
			starts = append(starts, i+2)
		}
	}
	return starts
}

// pandoRefusal is pane_rule.PANDO_REFUSAL.
const pandoRefusal = "this writes the owner's conversation memory (Pando). Run it yourself, or " +
	"allow it at the prompt."

// pandoWriteWords is pane_rule._pando_write_words: a word list runs
// daisugi [options] pando in a use that writes, as the command table says.
func pandoWriteWords(words []string, dataDirs []string, cwd string) bool {
	for _, j := range daisugiArgStarts(words) {
		for j < len(words) && strings.HasPrefix(words[j], "-") {
			if valueOptions[words[j]] {
				j += 2
			} else {
				j++
			}
		}
		if j < len(words) && words[j] == "pando" {
			if !verbIsRead(words[j:], dataDirs, true, cwd) {
				return true
			}
		}
	}
	return false
}

// pandoWriteHit is pane_rule.pando_write_hit. Any error is a hit.
func (r *runner) pandoWriteHit(cwd string, rec *record) (hit bool) {
	defer r.enter()()
	if exc := catch(func() {
		if rec == nil || rec.StepType != "shell" {
			return
		}
		c, ok := rec.CommandRaw.(string)
		if !ok {
			return
		}
		dirs := r.guardedDataDirs()
		for _, cmd := range r.commands(c) {
			words, err := verify.ShlexSplit(cmd)
			if err != nil {
				words = pySplit(cmd)
			}
			if pandoWriteWords(words, dirs, cwd) {
				hit = true
				return
			}
		}
	}); exc != nil {
		return true
	}
	return hit
}

func webDoor(text string) bool {
	return pySearch("pane_rule._WEB_TOKEN_CMD", text) || secretFileSearch(text) ||
		pySearch("pane_rule._PRIVATE_DIR_TEXT", text) || pySearch("pane_rule._STEWARD_DIR_TEXT", text) ||
		strings.Contains(text, webAnswerRoute)
}

// shellAllows is pane_rule.shell_allows.
func (r *runner) shellAllows(command string) bool {
	defer r.enter()()
	if webDoor(command) || webDoor(r.expandHome(command)) {
		return true
	}
	for _, c := range r.commands(command) {
		words, err := verify.ShlexSplit(c)
		if err != nil {
			words = pySplit(c)
		}
		if isAllowWords(words) {
			return true
		}
	}
	return pySearch("pane_rule._ALLOW_TEXT", command) || pySearch("pane_rule._WIRE_TEXT", command) ||
		pySearch("pane_rule._WIRE_TEXT", jsonUnescaped(command))
}

// commands is pane_rule._commands: the simple commands of a shell line,
// or the whole line when it does not decompose or the parser raises.
func (r *runner) commands(command string) []string {
	defer r.enter()()
	var cmds []string
	if exc := catch(func() {
		d, err := r.decompose(command)
		if err != nil {
			panic(err)
		}
		if d.OK && len(d.Commands) > 0 {
			cmds = d.Commands
		}
	}); exc != nil || cmds == nil {
		return []string{command}
	}
	return cmds
}

// wardenRoots is pane_rule._roots: the warden root in force and the default,
// each as written and resolved.
func (r *runner) wardenRoots() []string {
	defer r.enter()()
	var out []string
	add := func(p string) {
		for _, x := range out {
			if x == p {
				return
			}
		}
		out = append(out, p)
	}
	for _, g := range []string{r.root, r.defaultRoot} {
		e := pathStr(r.expanduser(g))
		add(e)
		add(r.resolve(e))
	}
	return out
}

func underAskDirs(p string, roots []string) bool {
	for _, root := range roots {
		for _, sub := range []string{"asks", "answers"} {
			if pathUnderOrEqual(p, pathJoin(root, sub)) {
				return true
			}
		}
	}
	return false
}

// pathTouchesAsks is pane_rule.path_touches_asks.
func (r *runner) pathTouchesAsks(raw, cwd string) bool {
	defer r.enter()()
	if raw == "" {
		return false
	}
	p := r.placed(raw, cwd)
	roots := r.wardenRoots()
	n, res := pathStr(normpath(p)), r.resolve(p)
	return underAskDirs(n, roots) || underAskDirs(res, roots)
}

// placed is the pane rule's Path(_home_spellings(raw)).expanduser(), made
// absolute from cwd (or the process cwd).
func (r *runner) placed(raw, cwd string) string {
	p := r.pathExpanduser(pathStr(r.homeSpellings(raw)))
	if !isabs(p) {
		base := cwd
		if base == "" {
			base = r.getwd()
		}
		p = pathJoin(base, p)
	}
	return p
}

// pathNamesSecret is pane_rule.path_names_secret: a file path, as typed
// and as the OS resolves it from cwd, checked against secretFile. Both
// spellings go through the same normalize-then-resolve pass
// pathTouchesAsks runs for the warden's own ask files, so a doubled slash,
// a bare `.` segment, or a bogus segment a `..` undoes cannot spell a
// secret's path past webDoor's plain text match.
func (r *runner) pathNamesSecret(raw, cwd string) bool {
	defer r.enter()()
	if raw == "" {
		return false
	}
	if secretFileSearch(raw) {
		return true
	}
	p := r.placed(raw, cwd)
	normalized, resolved := normpath(p), r.resolve(p)
	return secretFileSearch(normalized) || secretFileSearch(resolved)
}

// secretSubdirs are pane_rule._SECRET_DIRS: each directory, under a
// coppice data directory, that holds a secret file.
var secretSubdirs = []string{"", "web", "web/ca", "web/tls", "voice", "chat", "journal"}

// coppiceSecretNames are pane_rule._SECRET_NAMES: each secret file,
// relative to its coppice data directory.
var coppiceSecretNames = []string{"web/token", "web/ca/ca.key", "web/ca/leaf.key", "web/tls/tailscale.key", "voice/token"}

// namesOnlyTools print file names, never contents (pane_rule._NAMES_ONLY).
var namesOnlyTools = set("Glob")

// oneFileTools open only the one file their path names (pane_rule._ONE_FILE).
var oneFileTools = set("Read", "read")

// customDataDirs is floor_config.custom_data_dirs: an absolute
// COPPICE_DATA_DIR, normalized, and on a resident call the absolute data
// directory the caller's request named. A relative one names nothing.
func (r *runner) customDataDirs() []string {
	defer r.enter()()
	var out []string
	for _, v := range []*string{strPtr(r.env["COPPICE_DATA_DIR"]), r.caller.DataDir} {
		if v == nil || *v == "" || !isabs(*v) {
			continue
		}
		p := pathStr(normpath(*v))
		dup := false
		for _, o := range out {
			dup = dup || o == p
		}
		if !dup {
			out = append(out, p)
		}
	}
	return out
}

func strPtr(s string) *string { return &s }

// coppiceDataDirs is floor_config.coppice_data_dirs.
func (r *runner) coppiceDataDirs() []string {
	defer r.enter()()
	return r.spellings(append(r.guardedUnder("coppice"), r.customDataDirs()...))
}

// secretDirs is pane_rule._secret_dirs.
func (r *runner) secretDirs() []string {
	defer r.enter()()
	var out []string
	add := func(p string) {
		for _, x := range out {
			if x == p {
				return
			}
		}
		out = append(out, p)
	}
	for _, d := range r.coppiceDataDirs() {
		for _, sub := range secretSubdirs {
			p := d
			if sub != "" {
				p = pathJoin(d, sub)
			}
			add(p)
			add(r.resolve(p))
		}
	}
	return out
}

// The steward's log dir keeps its name on disk until ADR-0023 moves the
// store (floor_config.LOG_DIR_NAME). The turn dir is coppice/steward under
// the state home; the old name stays guarded too, since it may hold files.
const stewardLogDirName = "foreman" // names-ok: the on-disk name until ADR-0023

var stewardTurnDirNames = []string{"steward", "foreman"} // names-ok: the old turn dir name may hold files

// pandoDirName is floor_config.PANDO_DIR_NAME: ADR-0023 moved the
// conversation memory to <data home>/pando, every store and child under it.
const pandoDirName = "pando"

// stewardLogDirs is floor_config.steward_log_dirs: the steward's log dir
// and the Pando dir beside the coppice data dir under each data home and
// under each COPPICE_DATA_DIR.
func (r *runner) stewardLogDirs() []string {
	defer r.enter()()
	logs := r.guardedUnder(stewardLogDirName)
	pando := r.guardedUnder(pandoDirName)
	var out []string
	for i := range logs {
		out = append(out, logs[i], pando[i])
	}
	for _, d := range r.customDataDirs() {
		out = append(out, pathJoin(d, stewardLogDirName), pathJoin(d, pandoDirName))
	}
	return r.spellings(out)
}

// stewardDirs is floor_config.steward_dirs: the log dirs and the turn dir
// under the state home.
func (r *runner) stewardDirs() []string {
	defer r.enter()()
	out := r.stewardLogDirs()
	home := r.pathHome()
	for _, base := range []string{r.env["XDG_STATE_HOME"], home + "/.local/state"} {
		if base != "" {
			for _, name := range stewardTurnDirNames {
				out = append(out, pathJoin(pathJoin(base, "coppice"), name))
			}
		}
	}
	return r.spellings(out)
}

// pathInSteward is pane_rule.path_in_steward: a path, as typed, normalized
// and resolved from cwd, is a steward directory or lies under one.
func (r *runner) pathInSteward(raw, cwd string) bool {
	defer r.enter()()
	if raw == "" {
		return false
	}
	p := r.placed(raw, cwd)
	cands := []string{normpath(p), r.resolve(p)}
	for _, d := range r.stewardDirs() {
		for _, c := range cands {
			if c == d || strings.HasPrefix(c, d+"/") {
				return true
			}
		}
	}
	return false
}

// pathHoldsSecret is pane_rule.path_holds_secret.
func (r *runner) pathHoldsSecret(raw, cwd string) bool {
	defer r.enter()()
	if raw == "" {
		return false
	}
	p := r.placed(raw, cwd)
	dirs := r.secretDirs()
	in := func(s string) bool {
		for _, d := range dirs {
			if d == s {
				return true
			}
		}
		return false
	}
	// `normpath in dirs or resolve in dirs`: the resolve only runs when
	// the first test fails.
	return in(normpath(p)) || in(r.resolve(p))
}

// shellTouchesAsks is pane_rule.shell_touches_asks.
func (r *runner) shellTouchesAsks(command, cwd string) bool {
	defer r.enter()()
	text := r.homeSpellings(command)
	if pySearch("pane_rule._ASK_PATH_TEXT", text) {
		return true
	}
	roots := r.wardenRoots()
	names := pySearch("pane_rule.shell_touches_asks#0", text)
	for _, root := range roots {
		for _, sub := range []string{"asks", "answers"} {
			if strings.Contains(text, root+"/"+sub) {
				return true
			}
		}
		if names && strings.Contains(text, root) {
			return true
		}
	}
	if names && cwd != "" {
		here := pathStr(normpath(r.pathExpanduser(pathStr(cwd))))
		for _, root := range roots {
			if pathUnderOrEqual(here, root) {
				return true
			}
		}
	}
	return false
}

// paneRuleHit is pane_rule.pane_rule_hit.
func (r *runner) paneRuleHit(cwd string, rec *record) (hit bool) {
	defer r.enter()()
	// Any error counts as a hit, so a broken check denies.
	if exc := catch(func() { hit = r.paneRuleBody(cwd, rec) }); exc != nil {
		return true
	}
	return hit
}

func (r *runner) paneRuleBody(cwd string, rec *record) bool {
	if rec == nil {
		return false
	}
	switch rec.StepType {
	case "shell":
		return r.shellAllows(rec.Command) || shellDeniesFromOutside(rec.Command) ||
			(r.shellGlobsSecret(rec.Command, cwd) && !r.searchRefuses(rec.Command, cwd)) ||
			r.shellTouchesAsks(rec.Command, cwd)
	case "file_write":
		return r.pathTouchesAsks(rec.Path, cwd)
	case "file_read":
		if webDoor(rec.Path) || r.pathNamesSecret(rec.Path, cwd) || r.pathInSteward(rec.Path, cwd) {
			return true
		}
		if namesOnlyTools[rec.ToolName] {
			return r.pathInSteward(cwd, cwd)
		}
		if r.pathHoldsSecret(rec.Path, cwd) {
			return true
		}
		if !oneFileTools[rec.ToolName] {
			if rec.BadPath {
				return true
			}
			// any(path_holds_secret(p, cwd) for p in paths): a generator frame.
			if r.genexpr(func() bool {
				for _, p := range rec.SearchPaths {
					if r.pathHoldsSecret(p, cwd) || r.pathInSteward(p, cwd) {
						return true
					}
				}
				return false
			}) {
				return true
			}
		}
		return !oneFileTools[rec.ToolName] && (r.pathHoldsSecret(cwd, cwd) || r.pathInSteward(cwd, cwd))
	case "mcp":
		for _, v := range pyStrings(rec.argumentsValue(), 0) {
			// any(... for v in ...): each test runs in the generator's frame.
			hit := func() bool {
				defer r.enter()()
				return webDoor(v) || r.pathNamesSecret(v, cwd) || r.pathTouchesAsks(v, cwd) || r.shellTouchesAsks(v, cwd)
			}()
			if hit {
				return true
			}
		}
	}
	return false
}

// --- floor_config ---------------------------------------------------------

type guard struct {
	roots func(r *runner) []string
	names func(p string) bool
	text  func(t string) bool
	// part is the relative-word rule after a cd the warden cannot follow:
	// true when a word's parts name a guarded path. nil: any root's last
	// part.
	part func(r *runner, parts []string) bool
}

func (r *runner) spellings(in []string) []string {
	defer r.enter()()
	var out []string
	add := func(p string) {
		for _, x := range out {
			if x == p {
				return
			}
		}
		out = append(out, p)
	}
	for _, p := range in {
		e := r.pathExpanduser(pathStr(p))
		add(e)
		add(r.resolve(e))
	}
	return out
}

func (r *runner) floorRoots() []string {
	defer r.enter()()
	home := r.pathHome()
	var out []string
	for _, base := range []string{r.env["XDG_CONFIG_HOME"], home + "/.config"} {
		if base != "" {
			out = append(out, pathJoin(base, "coppice"))
		}
	}
	for _, base := range []string{r.env["XDG_DATA_HOME"], home + "/.local/share"} {
		if base != "" {
			out = append(out, pathJoin(base, "coppice"))
		}
	}
	out = append(out, r.guardedUnder("coppice")...)
	out = append(out, r.customDataDirs()...)
	out = append(out, r.stewardLogDirs()...)
	return r.spellings(out)
}

func (r *runner) opencodeRoots() []string {
	defer r.enter()()
	home := r.pathHome()
	var out []string
	for _, base := range []string{r.env["XDG_CONFIG_HOME"], home + "/.config"} {
		if base != "" {
			out = append(out, pathJoin(base, "opencode"))
		}
	}
	return r.spellings(out)
}

// sourcedRe is floor_config._SOURCED: a line that sources a file, at the
// start of a command, the path maybe quoted.
var sourcedRe = regexp.MustCompile(`(?m)(?:^|[;&|{(]|\bthen\b|\bdo\b|\belse\b)\s*(?:\.|source)\s+("[^"]*"|'[^']*'|[^\s;&|)]+)`)

// sourcedPaths is floor_config._sourced_paths: the files one start file
// sources by a path the warden can read.
func sourcedPaths(path, home string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	text := strings.ToValidUTF8(string(b), "\uFFFD")
	var out []string
	for _, m := range sourcedRe.FindAllStringSubmatch(text, -1) {
		word, quoted := m[1], byte(0)
		if len(word) >= 2 && word[0] == word[len(word)-1] && (word[0] == '"' || word[0] == '\'') {
			quoted, word = word[0], word[1:len(word)-1]
		}
		if quoted != '\'' {
			word = strings.ReplaceAll(strings.ReplaceAll(word, "${HOME}", home), "$HOME", home)
			if word == "~" || strings.HasPrefix(word, "~/") {
				word = home + word[1:]
			}
		}
		if strings.ContainsAny(word, "$`") || !isabs(word) {
			continue
		}
		out = append(out, pathStr(word))
	}
	return out
}

func containsStr(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// shellStartRoots is floor_config.shell_start_roots (O31): every start
// file of the user's shells, fish's config folder, the files $BASH_ENV and
// $ENV name, and the shell snapshots, each as written and as resolved.
func (r *runner) shellStartRoots() []string {
	defer r.enter()()
	home := r.pathHome()
	var out []string
	for _, n := range []string{".bashrc", ".bash_profile", ".bash_login", ".profile", ".zshrc", ".zshenv", ".zprofile", ".zlogin"} {
		out = append(out, pathJoin(home, n))
	}
	if zdot := r.env["ZDOTDIR"]; zdot != "" && isabs(zdot) {
		for _, n := range []string{".zshrc", ".zshenv", ".zprofile", ".zlogin"} {
			out = append(out, pathJoin(zdot, n))
		}
	}
	for _, v := range []string{"BASH_ENV", "ENV"} {
		if p := r.env[v]; p != "" && isabs(p) {
			out = append(out, pathStr(p))
		}
	}
	// A start file sources others, which set CDPATH just as well (security review, on
	// O31): ~/.cargo/env, and whatever the files name, three levels deep.
	out = append(out, pathJoin(pathJoin(home, ".cargo"), "env"))
	level := append([]string{}, out...)
	added := 0
	for depth := 0; depth < 3; depth++ {
		var found []string
		for _, f := range level {
			for _, p := range sourcedPaths(f, home) {
				if !containsStr(out, p) && added < 32 {
					out = append(out, p)
					found = append(found, p)
					added++
				}
			}
		}
		level = found
	}
	for _, base := range []string{r.env["XDG_CONFIG_HOME"], home + "/.config"} {
		if base != "" && isabs(base) {
			out = append(out, pathJoin(base, "fish"))
		}
	}
	for _, base := range []string{r.env["CLAUDE_CONFIG_DIR"], home + "/.claude"} {
		if base != "" && isabs(base) {
			out = append(out, pathJoin(base, "shell-snapshots"))
		}
	}
	return r.spellings(out)
}

// daisugiConfigRoots is floor_config.daisugi_config_roots: config.yaml
// beside the warden root in force and the default one, each as written and
// as resolved.
func (r *runner) daisugiConfigRoots() []string {
	defer r.enter()()
	defer r.enter()()
	return r.spellings(append([]string{r.configPath()}, r.guardedUnder("config.yaml")...))
}

// namesStartFile is floor_config._names_start_file: after a cd the warden
// cannot follow, a word names a shell-start root by its name when that is a
// dot-name, and by its folder and name together otherwise, so the env
// command is no start file.
func (r *runner) namesStartFile(parts []string) bool {
	defer r.enter()()
	pairs := map[[2]string]bool{}
	for i := 0; i+1 < len(parts); i++ {
		pairs[[2]string{parts[i], parts[i+1]}] = true
	}
	for _, root := range r.shellStartRoots() {
		name := basename(pathStr(root))
		if strings.HasPrefix(name, ".") {
			for _, p := range parts {
				if p == name {
					return true
				}
			}
		} else if pairs[[2]string{basename(pathParent(pathStr(root))), name}] {
			return true
		}
	}
	return false
}

// namesConfig is floor_config._names_config: a relative word whose parts
// hold a config file's directory name followed by config.yaml.
func (r *runner) namesConfig(parts []string) bool {
	dirs := map[string]bool{}
	for _, root := range r.daisugiConfigRoots() {
		dirs[basename(pathParent(pathStr(root)))] = true
	}
	for i := 0; i+1 < len(parts); i++ {
		if dirs[parts[i]] && parts[i+1] == "config.yaml" {
			return true
		}
	}
	return false
}

func opencodePath(p string) bool {
	parts := pathParts(p)
	if len(parts) == 0 {
		return false
	}
	last := parts[len(parts)-1]
	if last == "opencode.json" || last == "opencode.jsonc" || last == ".opencode" {
		return true
	}
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == ".opencode" {
			switch parts[i+1] {
			case "plugin", "plugins", "tool", "tools":
				return true
			}
		}
	}
	return false
}

func opencodeText(t string) bool {
	return pySearch("floor_config._OPENCODE_TEXT", t)
}

func never(string) bool { return false }

var (
	floorGuard      = guard{roots: (*runner).floorRoots, names: never, text: never}
	opencodeGuard   = guard{roots: (*runner).opencodeRoots, names: opencodePath, text: opencodeText}
	daisugiGuard    = guard{roots: (*runner).daisugiConfigRoots, names: never, text: never, part: (*runner).namesConfig}
	shellStartGuard = guard{roots: (*runner).shellStartRoots, names: never, text: never, part: (*runner).namesStartFile}
)

// expandHome is floor_config._expand_home.
func (r *runner) expandHome(text string) string {
	if !strings.ContainsAny(text, "$~") {
		return text
	}
	home := r.pathHome()
	text = pySub("floor_config._VARS", text, func(g []string) string {
		name := g[1]
		if name == "" {
			name = g[2]
		}
		if name == "HOME" {
			return home
		}
		// On a resident call the caller's own data dir is its pane's
		// COPPICE_DATA_DIR.
		if name == "COPPICE_DATA_DIR" && r.caller.DataDir != nil && *r.caller.DataDir != "" {
			return *r.caller.DataDir
		}
		return r.env[name]
	})
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '~' && (i == 0 || strings.IndexByte(" \t'\"=:(", text[i-1]) >= 0) &&
			(i+1 == len(text) || text[i+1] == '/') {
			b.WriteString(home)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func (r *runner) inRoots(p string, g guard) bool {
	defer r.enter()()
	for _, root := range g.roots(r) {
		if p == root || strings.HasPrefix(p, strings.TrimRight(root, "/")+"/") {
			return true
		}
	}
	return g.names(p)
}

// pathInFloor is floor_config.path_in_floor.
// floorChecks counts pathInFloor calls, so a test can bound the work a
// line costs by a count, not by the time a runner takes.
var floorChecks atomic.Int64

func (r *runner) pathInFloor(raw, cwd string, g guard) bool {
	defer r.enter()()
	floorChecks.Add(1)
	if raw == "" {
		return false
	}
	word := r.expandHome(raw)
	typed := normpath(r.expanduser(word))
	if isabs(typed) && r.inRoots(typed, g) {
		return true
	}
	base := cwd
	if base == "" {
		base = r.getwd()
	}
	if resolved, ok := r.resolvePath(word, &base); ok && r.inRoots(resolved, g) {
		return true
	}
	return r.inRoots(normpath(join(base, r.expanduser(word))), g)
}

var gitGlobalValue = set("-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env")
var gitMessageVerbs = set("commit", "tag", "merge", "notes")

// gitMessageValues is floor_config._git_message_values.
func gitMessageValues(tokens []string) []string {
	if len(tokens) == 0 || tokens[0] != "git" {
		return nil
	}
	i := 1
	for i < len(tokens) && strings.HasPrefix(tokens[i], "-") {
		if gitGlobalValue[tokens[i]] {
			i += 2
		} else {
			i++
		}
	}
	if i >= len(tokens) {
		return nil
	}
	verb := tokens[i]
	i++
	if verb == "stash" {
		if i >= len(tokens) || (tokens[i] != "push" && tokens[i] != "save") {
			return nil
		}
		i++
	} else if !gitMessageVerbs[verb] {
		return nil
	}
	var out []string
	for i < len(tokens) {
		t := tokens[i]
		if t == "--" {
			break
		}
		if t == "-m" || t == "--message" ||
			(strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.HasSuffix(t, "m") && len(t) > 2) {
			if i+1 < len(tokens) {
				out = append(out, tokens[i+1])
			}
			i += 2
			continue
		}
		if strings.HasPrefix(t, "--message=") {
			_, v, _ := strings.Cut(t, "=")
			out = append(out, v)
		} else if strings.HasPrefix(t, "-m") && len(t) > 2 {
			out = append(out, t[2:])
		}
		i++
	}
	return out
}

func withoutMessages(text string, messages []string) string {
	for _, m := range messages {
		if m != "" {
			text = strings.Replace(text, m, " ", 1)
		}
	}
	return text
}

func removeFirst(ss []string, s string) ([]string, bool) {
	for i, x := range ss {
		if x == s {
			return append(append([]string{}, ss[:i]...), ss[i+1:]...), true
		}
	}
	return ss, false
}

// namesRootPart is floor_config._names_root_part: a relative word that
// names a guarded directory by its last part. With the cwd unknown, such
// a word could land in the guarded directory.
func (r *runner) namesRootPart(word string, g guard) bool {
	parts := pathParts(normpath(word))
	if g.part != nil {
		return g.part(r, parts)
	}
	// A relative word lands in a guarded directory from some cwd only when
	// its first parts, after any leading .., are that directory's last parts.
	rest := parts
	for len(rest) > 0 && rest[0] == ".." {
		rest = rest[1:]
	}
	for _, root := range g.roots(r) {
		rp := pathParts(pathStr(root))
		for k := 1; k <= len(rest) && k <= len(rp); k++ {
			same := true
			for i := 0; i < k; i++ {
				if rp[len(rp)-k+i] != rest[i] {
					same = false
					break
				}
			}
			if same {
				return true
			}
		}
	}
	return false
}

// namesRootEntry is floor_config._names_root_entry: a relative word whose
// first part is an entry of a guarded directory, so that from a cwd inside
// it the word lands in it.
func (r *runner) namesRootEntry(word string, g guard) bool {
	defer r.enter()()
	parts := pathParts(normpath(word))
	if len(parts) == 0 || parts[0] == "." || parts[0] == ".." {
		return false
	}
	for _, root := range g.roots(r) {
		if lexists(join(pathStr(root), parts[0])) {
			return true
		}
	}
	return false
}

// maxCwds is effects._MAX_CWDS: the most working directories one shell
// line is followed through.
const maxCwds = 32

// fixedGuard is floor_config._fixed: the guard with its roots worked out
// once, for one check.
func (r *runner) fixedGuard(g guard) guard {
	defer r.enter()()
	roots := g.roots(r)
	return guard{roots: func(*runner) []string { return roots }, names: g.names, text: g.text, part: g.part}
}

// containsCwd is Python's `here in cwds` over optional strings.
func containsCwd(cwds []*string, here *string) bool {
	for _, c := range cwds {
		if (c == nil) == (here == nil) && (c == nil || *c == *here) {
			return true
		}
	}
	return false
}

// placeKey is one placed word and the cwd it was placed from; known is
// false for an unknown cwd.
type placeKey struct {
	word, here string
	known      bool
}

// placedHit is floor_config._placed_hit: whether a word lands in a guarded
// path from any of the cwds. An absolute word is placed once, from /.
func (r *runner) placedHit(word string, heres []*string, g guard, seen map[placeKey]bool) bool {
	defer r.enter()()
	if r.placedPlain(word, heres, g, seen) {
		return true
	}
	// A spelling the shell rewrites before the program sees it (security review
	// review, 1 Dec 2026): $'...' escapes, a brace list, a glob.
	stripped := pySub("floor_config._ANSI_C_WORD", word, func([]string) string { return "" })
	// any(c in ... for c in ...): a generator frame.
	if r.genexpr(func() bool { return strings.ContainsAny(stripped, " \t\n'\"") }) {
		// A space or a quote mark left in the word, outside a $'...',
		// means it was quoted, and bash expands no brace or glob in quotes.
		return false
	}
	for _, sp := range r.wordSpellings(word) {
		if r.hasGlobPy(sp) {
			if r.globHit(sp, heres, g) {
				return true
			}
		} else if sp != word && r.placedPlain(sp, heres, g, seen) {
			return true
		}
	}
	return false
}

// placedPlain is floor_config._placed_plain.
func (r *runner) placedPlain(word string, heres []*string, g guard, seen map[placeKey]bool) bool {
	defer r.enter()()
	places := heres
	if isabs(r.expanduser(word)) {
		places = []*string{strp("/")}
	}
	for _, here := range places {
		k := placeKey{word: word}
		if here != nil && *here != "" {
			k.here, k.known = *here, true
		}
		hit, ok := seen[k]
		if !ok {
			if k.known {
				hit = r.pathInFloor(word, k.here, g)
			} else {
				hit = r.namesRootPart(word, g) || r.namesRootEntry(word, g)
			}
			seen[k] = hit
		}
		if hit {
			return true
		}
	}
	return false
}

const shellPayloadDepth = 2

var shellCHeads = set("sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh")

// lineRebindsHome is floor_config._line_rebinds_home.
func lineRebindsHome(line shell.Line) bool {
	if !line.OK || line.HasHeredoc {
		return false
	}
	for _, a := range line.Assigns {
		if a.Name == "HOME" && a.Value != nil {
			return true
		}
	}
	for _, cmd := range line.Commands {
		if cmd.Head == nil || !runsItsWords(*cmd.Head) || !allLiteral(cmd) {
			continue
		}
		cenv := shell.EnvChildEnv(cmd)
		if _, ok := cenv["HOME"]; ok {
			if _, okp := payloads(cmd.Argv()); okp {
				return true
			}
		}
	}
	return false
}

func (r *runner) textHitsRoots(text string, g guard, match func(string, string) bool) bool {
	for _, root := range g.roots(r) {
		if match(text, root) {
			return true
		}
	}
	return false
}

func (r *runner) assignHits(val *string, heres []*string, g guard, seen map[placeKey]bool, checkText func(string, string) bool) bool {
	if val == nil || *val == "" {
		return false
	}
	expanded := r.expandHome(*val)
	if checkText != nil && r.textHitsRoots(expanded, g, checkText) {
		return true
	}
	for _, part := range strings.Split(expanded, ":") {
		if part != "" && r.placedHit(part, heres, g, seen) {
			return true
		}
	}
	return false
}

func prefixWordsForPayload(cmd shell.SimpleCommand, inner []string) []string {
	head := ""
	if cmd.Head != nil {
		head = *cmd.Head
	}
	base := basename(head)
	if base == "env" {
		idx := shell.EnvCommandIndex(cmd.Words)
		out := make([]string, 0, idx+1)
		out = append(out, head)
		for _, w := range cmd.Words[:idx] {
			out = append(out, w.Text)
		}
		return out
	}
	if shellCHeads[base] && len(inner) == 1 {
		skipped := false
		out := make([]string, 0, len(cmd.Words)+1)
		out = append(out, head)
		for _, w := range cmd.Words {
			if !skipped && w.Text == inner[0] {
				skipped = true
				continue
			}
			out = append(out, w.Text)
		}
		return out
	}
	return nil
}

func (r *runner) walkLineHit(
	line shell.Line,
	heres []*string,
	passed []*string,
	g guard,
	seen map[placeKey]bool,
	messages *[]string,
	look cdLookup,
	depth int,
	checkText func(string, string) bool,
	recursePayloads bool,
) (bool, []*string) {
	defer r.enter()()
	for _, a := range line.Assigns {
		if r.assignHits(a.Value, heres, g, seen, checkText) {
			return true, heres
		}
	}
	for _, cmd := range line.Commands {
		for _, a := range cmd.Assigns {
			if r.assignHits(a.Value, heres, g, seen, checkText) {
				return true, heres
			}
		}
		raw := cmd.Argv()
		values := gitMessageValues(raw)
		*messages = append(*messages, values...)
		checkedRaw := raw
		var inner []string
		if recursePayloads && cmd.Head != nil && runsItsWords(*cmd.Head) {
			if allLiteral(cmd) && depth < shellPayloadDepth {
				if in, ok := payloads(raw); ok && len(in) > 0 {
					inner = in
					if pref := prefixWordsForPayload(cmd, inner); pref != nil {
						checkedRaw = pref
					}
				}
			}
		}
		skip := append([]string{}, values...)
		for _, orig := range checkedRaw {
			var removed bool
			if skip, removed = removeFirst(skip, orig); removed {
				continue
			}
			word := r.expandHome(orig)
			if strings.HasPrefix(orig, "--message=") {
				continue
			}
			if strings.HasPrefix(word, "-") && strings.Contains(word, "=") {
				_, word, _ = strings.Cut(word, "=")
			} else if strings.Contains(word, "=") && !strings.HasPrefix(word, "=") {
				_, eqVal, _ := strings.Cut(word, "=")
				if r.assignHits(&eqVal, heres, g, seen, checkText) {
					return true, heres
				}
			}
			if checkText != nil && r.textHitsRoots(word, g, checkText) {
				return true, heres
			}
			if r.placedHit(word, heres, g, seen) {
				return true, heres
			}
		}
		if len(inner) > 0 {
			subEnv := shell.EnvChildEnv(cmd)
			for _, subText := range inner {
				subLine := shell.ReadLineEnv(subText, subEnv)
				if !subLine.OK {
					if checkText != nil && r.textHitsRoots(r.expandHome(subText), g, checkText) {
						return true, heres
					}
					continue
				}
				hit, _ := r.walkLineHit(
					subLine,
					append([]*string{}, heres...),
					append([]*string{}, heres...),
					g,
					seen,
					messages,
					look,
					depth+1,
					checkText,
					recursePayloads,
				)
				if hit {
					return true, heres
				}
			}
		}
		tokens := make([]string, len(raw))
		for i, t := range raw {
			tokens[i] = r.expandHome(t)
		}
		heres = r.nextCwds(tokens, heres, !line.AndChain, look)
		for _, h := range heres {
			if !containsCwd(passed, h) {
				if len(passed) >= maxCwds {
					h = nil
				}
				if !containsCwd(passed, h) {
					passed = append(passed, h)
				}
			}
		}
	}
	for _, red := range line.Redirects {
		expanded := r.expandHome(red.Text)
		if checkText != nil && r.textHitsRoots(expanded, g, checkText) {
			return true, heres
		}
		if r.placedHit(expanded, passed, g, seen) {
			return true, heres
		}
	}
	return false, heres
}

// shellHit is floor_config._shell_hit.
func (r *runner) shellHit(command, cwd string, g guard) (bool, []string) {
	return r.shellHitText(command, cwd, g, false, nil)
}

// shellHitPlain is floor_config._shell_hit with its plain_here.
func (r *runner) shellHitPlain(command, cwd string, g guard, plainHere bool) (bool, []string) {
	return r.shellHitText(command, cwd, g, plainHere, nil)
}

func (r *runner) shellHitText(command, cwd string, g guard, plainHere bool, checkText func(string, string) bool) (bool, []string) {
	defer r.enter()()
	saved := r.dotsMatch
	r.dotsMatch = r.dotsMayMatch(command)
	defer func() { r.dotsMatch = saved }()
	d, exc := r.decompose(command)
	if exc != nil {
		// A line the rule cannot split (RecursionError near the limit) is
		// a hit. The oracle's one exception, ImportError for a missing
		// parser, cannot happen here.
		return true, nil
	}
	line := r.readLine(command)
	look := r.lookupCd(command)
	look.plainHere = plainHere
	// Every cwd the shell may be in (O28): a cd can fail and leave it where
	// it was.
	var start *string
	if cwd != "" {
		start = strp(cwd)
	}
	heres := []*string{start}
	// Every cwd the line passes through: a redirect is placed from each.
	passed := append([]*string{}, heres...)
	seen := map[placeKey]bool{}
	var messages []string
	if line.OK {
		recurse := checkText != nil || lineRebindsHome(line)
		hit, _ := r.walkLineHit(line, heres, passed, g, seen, &messages, look, 0, checkText, recurse)
		return hit, messages
	}
	if !d.OK || len(d.Commands) == 0 {
		return false, nil
	}
	chain := line.AndChain
	for _, text := range d.Commands {
		raw, err := verify.ShlexSplit(text)
		if err != nil {
			// The words cannot be placed, so the cwd after them is unknown.
			if !containsCwd(heres, nil) {
				heres = append(heres, nil)
			}
			if !containsCwd(passed, nil) {
				passed = append(passed, nil)
			}
			continue
		}
		values := gitMessageValues(raw)
		messages = append(messages, values...)
		tokens := make([]string, len(raw))
		for i, t := range raw {
			tokens[i] = r.expandHome(t)
		}
		skip := append([]string{}, values...)
		for i, word := range tokens {
			orig := raw[i]
			var removed bool
			if skip, removed = removeFirst(skip, orig); removed {
				continue
			}
			if strings.HasPrefix(word, "-") && strings.Contains(word, "=") {
				_, word, _ = strings.Cut(word, "=")
				if strings.HasPrefix(orig, "--message=") {
					continue
				}
			}
			if r.placedHit(word, heres, g, seen) {
				return true, messages
			}
		}
		heres = r.nextCwds(tokens, heres, !chain, look)
		for _, h := range heres {
			if !containsCwd(passed, h) {
				if len(passed) >= maxCwds {
					h = nil
				}
				if !containsCwd(passed, h) {
					passed = append(passed, h)
				}
			}
		}
	}
	for _, p := range append(append([]string{}, d.Writes...), d.Reads...) {
		if r.placedHit(r.expandHome(p), passed, g, seen) {
			return true, messages
		}
	}
	return false, messages
}

func containsRoot(text, root string) bool { return strings.Contains(text, root) }

// textNamesFloor is floor_config.text_names_floor: a shell line.
func (r *runner) textNamesFloor(text, cwd string, g guard) bool {
	return r.textNamesFloorPlain(text, cwd, g, false)
}

// textNamesFloorPlain is floor_config.text_names_floor with its plain_here.
func (r *runner) textNamesFloorPlain(text, cwd string, g guard, plainHere bool) bool {
	defer r.enter()()
	g = r.fixedGuard(g)
	if lineRebindsHome(r.readLine(text)) {
		for _, root := range g.roots(r) {
			if strings.Contains(text, root) {
				return true
			}
		}
		if cwd != "" && r.pathInFloor(".", cwd, g) {
			return true
		}
		hit, messages := r.shellHitText(text, cwd, g, plainHere, containsRoot)
		if hit {
			return true
		}
		return g.text(withoutMessages(text, messages))
	}
	expanded := r.expandHome(text)
	for _, root := range g.roots(r) {
		if strings.Contains(expanded, root) {
			return true
		}
	}
	if cwd != "" && r.pathInFloor(".", cwd, g) {
		return true
	}
	hit, messages := r.shellHitPlain(text, cwd, g, plainHere)
	if hit {
		return true
	}
	exp := make([]string, len(messages))
	for i, m := range messages {
		exp[i] = r.expandHome(m)
	}
	return g.text(withoutMessages(expanded, exp))
}

// dataNamesFloor is floor_config._data_names_floor: one string of an MCP
// tool's arguments is data, not a shell line. It names a guarded path when
// the whole of it, placed from the call's cwd, is one; when it holds a
// guarded root as typed; or when one of its words is an absolute path, in
// any spelling, that lands on one.
func (r *runner) dataNamesFloor(value, cwd string, g guard) bool {
	defer r.enter()()
	g = r.fixedGuard(g)
	base := cwd
	if base == "" {
		base = "/"
	}
	if r.pathInFloor(value, base, g) {
		return true
	}
	expanded := r.expandHome(value)
	for _, root := range g.roots(r) {
		if strings.Contains(expanded, root) {
			return true
		}
	}
	// any(... for word in ... if word): a generator frame.
	defer r.enter()()
	for _, word := range pySplitRe("floor_config._DATA_BREAKS", expanded) {
		if word == "" {
			continue
		}
		if isabs(r.expanduser(word)) && r.pathInFloor(word, "/", g) {
			return true
		}
	}
	return false
}

// plainCdNames is floor_config._plain_cd_names: each cd or pushd target
// in a shell line that bash may look up in CDPATH: one literal word,
// relative, not an option, and not starting with . or .. (O33). Each once,
// in order.
func (r *runner) plainCdNames(command string) []string {
	defer r.enter()()
	d, exc := r.decompose(command)
	if exc != nil {
		panic(exc)
	}
	if !d.OK {
		return nil
	}
	var out []string
	for _, text := range d.Commands {
		tokens, err := verify.ShlexSplit(text)
		if err != nil {
			continue
		}
		if len(tokens) != 2 || (tokens[0] != "cd" && tokens[0] != "pushd") {
			continue
		}
		t := tokens[1]
		if t == "" || strings.HasPrefix(t, "-") || strings.HasPrefix(t, "~") || strings.HasPrefix(t, "/") ||
			strings.ContainsAny(t, "$`*?[{\\") {
			continue
		}
		first, _, _ := strings.Cut(t, "/")
		if first == "." || first == ".." || slices.Contains(out, t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// plainCdRefusal is floor_config.plain_cd_refusal: refusal, with the fix
// named when a cd to a plain name caused it: the rule passes the line when
// each such cd is read as cd ./name, which bash never looks up in CDPATH
// (board ruling A, 14 Nov). reachesPlain is the rule's own check with
// plain_here set. Any error leaves refusal as it is.
func (r *runner) plainCdRefusal(refusal, cwd string, rec *record, reachesPlain func(command, cwd string) bool) string {
	defer r.enter()()
	if rec == nil || rec.StepType != "shell" {
		return refusal
	}
	hint := ""
	if exc := catch(func() {
		names := r.plainCdNames(rec.Command)
		if len(names) == 0 {
			return
		}
		// A CDPATH the warden reads, or one the line names, is the line's
		// own: the warden may have placed the cd, so the hint would be false.
		if look := r.lookupCd(rec.Command); len(look.cdpath) > 0 || look.unknown {
			return
		}
		if reachesPlain(rec.Command, cwd) {
			return
		}
		cds := make([]string, len(names))
		for i, n := range names {
			cds[i] = "cd ./" + n
		}
		hint = " If you meant the folder here, write " + strings.Join(cds, ", ") +
			": bash may look a plain name up in CDPATH, so the warden cannot place it."
	}); exc != nil {
		return refusal
	}
	return refusal + hint
}

// floorRefusalFor is floor_config.floor_refusal: floorRefusal, with the ./
// fix named when a plain-name cd caused it.
func (r *runner) floorRefusalFor(cwd string, rec *record) string {
	return r.floorRefusalWith(floorRefusal, cwd, rec)
}

// floorRefusalWith is floor_config.floor_refusal with its base: the reason
// a policy rule gives.
func (r *runner) floorRefusalWith(base, cwd string, rec *record) string {
	defer r.enter()()
	return r.plainCdRefusal(base, cwd, rec, func(command, cwd string) bool {
		defer r.enter()()
		return r.textNamesFloorPlain(command, cwd, floorGuard, true)
	})
}

// floorHit is floor_config._hit.
func (r *runner) floorHit(cwd string, rec *record, g guard) (hit bool) {
	// floor_config_hit and opencode_plugin_hit call _hit.
	defer r.enter()()
	defer r.enter()()
	// Any error counts as a hit, so a broken check denies.
	if exc := catch(func() { hit = r.floorBody(cwd, rec, g) }); exc != nil {
		return true
	}
	return hit
}

func (r *runner) floorBody(cwd string, rec *record, g guard) bool {
	if rec == nil {
		return false
	}
	switch rec.StepType {
	case "file_write":
		return r.pathInFloor(rec.Path, cwd, g)
	case "shell":
		return r.textNamesFloor(rec.Command, cwd, g) || r.writesAbove(rec.Command, cwd, g, 0)
	case "mcp":
		if cwd != "" && r.pathInFloor(".", cwd, g) {
			return true
		}
		for _, v := range pyStrings(rec.argumentsValue(), 0) {
			// any(... for v in ...): each test runs in the generator's frame.
			hit := func() bool {
				defer r.enter()()
				return r.dataNamesFloor(v, cwd, g)
			}()
			if hit {
				return true
			}
		}
	}
	return false
}

// pathHome is str(Path.home()).
func (r *runner) pathHome() string { return pathStr(r.home) }

// dataHome is opendaisugi.datahome.data_home() for this run's environment.
func (r *runner) dataHome() string {
	return datahome.Dir(func(k string) string { return r.env[k] }, r.pathHome(), datahome.Exists)
}

// guardedDataDirs is opendaisugi.datahome.guarded_data_dirs(): every
// directory the data home can be, guarded with no exists check.
func (r *runner) guardedDataDirs() []string {
	return datahome.Guarded(func(k string) string { return r.env[k] }, r.pathHome())
}

// guardedUnder is [d / name for d in guarded_data_dirs()].
func (r *runner) guardedUnder(name string) []string {
	var out []string
	for _, d := range r.guardedDataDirs() {
		out = append(out, pathJoin(d, name))
	}
	return out
}

// searchRefuses is pane_rule._search_refuses: true when the search rule
// refuses this line anyway, so its own reason is the one the agent sees.
func (r *runner) searchRefuses(command, cwd string) bool {
	defer r.enter()()
	return r.shellSearchReaches(command, cwd)
}

var _ = pyjson.Repr
