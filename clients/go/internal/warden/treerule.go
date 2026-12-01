package warden

import (
	"strings"

	"daisugi-verify/internal/pystr"
)

// tree_rule: no node of the delegation tree widens itself or its
// children. See the oracle's module text.

const (
	treeRegisterRefusal = "a child may not get tools its parent lacks: this registers an envelope with no " +
		"edge proof. Start a child with daisugi tree run or tree spawn --parent " +
		"<your session>, which proves it fits."
	treeEndRefusal = "a child may not get budget its parent lacks: tree end reports a node's use, which " +
		"sets what its parent gets back. tree run ends the children it starts."
	treeAnswerRefusal = "a child may not get tools its parent lacks: allow starts a child that failed the " +
		"edge proof. Only the operator answers an ask."
	treeKeyRefusal = "a child may not get a key its parent lacks: agent-profiles bundle writes every " +
		"provider key."
	treeParentRefusal = "a child may not get tools its parent lacks: --parent must name your own session, " +
		"so the edge proof checks the child against your envelope."
	treeElsewhereRefusal = "a child may not get tools its parent lacks: this points the tree at another data " +
		"dir, warden root or fence (--root, --data-dir, unset, env, or a HOME, XDG_, " +
		"OPENDAISUGI_ or DAISUGI_ variable)."
	treeUnreadRefusal = "a child may not get tools its parent lacks: the warden cannot read which parent " +
		"this line names. Write it with plain words."
	treeWardenModeRefusal = "a child may not run with less warden than its parent: --warden-mode off or audit " +
		"starts children the warden does not stop. Leave it out, or use enforce."
	treeStewardStateRefusal = "a child may not run with less warden than its parent: --state points the steward " +
		"at a config the agent can write, which sets its warden mode and harness. Use the " +
		"steward's own state."
	treeLaunchRefusal = "a child may not get permissions its parent lacks: this starts a harness with its " +
		"permission checks off. Start a child with daisugi tree run or tree spawn " +
		"--parent <your session>."
)

// treeDeny is tree_rule._DENY, in order.
var treeDeny = []struct {
	verbs  map[string]bool
	reason string
}{
	{setOf("warden register", "warden init", "start", "tree root"), treeRegisterRefusal},
	{setOf("tree end"), treeEndRefusal},
	{setOf("tree answer"), treeAnswerRefusal},
	{setOf("agent-profiles bundle"), treeKeyRefusal},
}

var treeElsewhereOptions = []string{"--root", "--data-dir"}

// treeOptionValues is tree_rule._option_values; ok=false when one has no
// value.
func treeOptionValues(args []string, flag string) ([]string, bool) {
	var out []string
	for i, a := range args {
		if a == flag {
			if i+1 >= len(args) {
				return nil, false
			}
			out = append(out, args[i+1])
		} else if strings.HasPrefix(a, flag+"=") {
			out = append(out, a[len(flag)+1:])
		}
	}
	return out, true
}

// treeStartReason is tree_rule.start_reason.
func (r *runner) treeStartReason(command, session string) string {
	uses, readable := r.verbUses(command, treeStartVerbs, 0)
	if !readable {
		return treeUnreadRefusal
	}
	if len(uses) == 0 {
		return ""
	}
	if pySearch("tree_rule._ELSEWHERE", command) {
		return treeElsewhereRefusal
	}
	for _, args := range uses {
		for _, a := range args {
			for _, o := range treeElsewhereOptions {
				if a == o || strings.HasPrefix(a, o+"=") {
					return treeElsewhereRefusal
				}
			}
		}
		parents, ok := treeOptionValues(args, "--parent")
		if !ok || len(parents) == 0 || session == "no-session" {
			return treeParentRefusal
		}
		for _, p := range parents {
			if p != session {
				return treeParentRefusal
			}
		}
	}
	return ""
}

var (
	treeWardenModeVerbs = setOf("run", "weave", "orchestrate", "steward run-once", "steward serve", "steward shadow")
	treeWeakModes       = set("off", "audit")
)

// treeWardenModeReason is tree_rule.warden_mode_reason.
func (r *runner) treeWardenModeReason(command string) string {
	defer r.enter()()
	uses, readable := r.verbUses(command, treeWardenModeVerbs, 0)
	if !readable {
		return treeUnreadRefusal
	}
	for _, args := range uses {
		modes, ok := treeOptionValues(args, "--warden-mode")
		if !ok {
			return treeWardenModeRefusal
		}
		for _, m := range modes {
			if treeWeakModes[m] {
				return treeWardenModeRefusal
			}
		}
		// The steward reads its warden mode and harness from config.json in
		// its state dir (security review round four).
		if len(args) > 0 && args[0] == "steward" {
			for _, a := range args {
				if a == "--state" || strings.HasPrefix(a, "--state=") {
					return treeStewardStateRefusal
				}
			}
		}
	}
	return ""
}

var (
	// harnessValueOptions is tree_rule._VALUE_OPTIONS.
	harnessValueOptions = set("-s", "--sandbox", "-c", "--config", "--permission-mode", "--approval-mode", "--mode")
	// harnessHeads is tree_rule._HARNESS_HEADS.
	harnessHeads = map[string]string{
		"claude": "claude", "claude-code": "claude", "agy": "agy", "codex": "codex",
		"gemini": "gemini", "gemini-cli": "gemini", "opencode": "opencode",
		"opencode-ai": "opencode", "omp": "omp",
	}
	// harnessFlags is tree_rule._HARNESS_FLAGS.
	harnessFlags = map[string]map[string]bool{
		"claude":   set("--bare", "--settings", "--setting-sources"),
		"omp":      set("--config"),
		"gemini":   set("-y"),
		"opencode": set("--auto"),
	}
	// harnessValues is tree_rule._HARNESS_VALUES.
	harnessValues = map[string][][2]string{"agy": {{"--mode", "auto"}}}
)

// configHomes is tree_rule._CONFIG_HOMES.
var configHomes = set("HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "OPENCODE_CONFIG",
	"OPENCODE_CONFIG_DIR", "XDG_CONFIG_HOME")

// unplainWords is tree_rule._UNPLAIN_WORDS.
var unplainWords = set("source", ".", "eval", "trap", "read", "mapfile", "readarray", "getopts",
	"alias", "expand_aliases", "unshare", "mount", "bwrap", "firejail", "proot", "chroot", "nsenter")

// unplain is tree_rule._unplain.
func (r *runner) unplain(text string) bool {
	defer r.enter()()
	if strings.Contains(text, "$'") || pySearch("floor_config._HOME_SETUP", text) {
		return true
	}
	ws := ownerWords(text)
	printf, dashV := false, false
	for _, w := range ws {
		if unplainWords[w] {
			return true
		}
		if w == "printf" {
			printf = true
		}
		if strings.HasPrefix(w, "-v") {
			dashV = true
		}
	}
	if printf && dashV {
		return true
	}
	for _, d := range declaredNames(pystr.Runes(text)) {
		if !d.readable || d.name != d.raw {
			return true
		}
	}
	return false
}

// movesConfigHome is tree_rule.moves_config_home.
func (r *runner) movesConfigHome(text string) bool {
	defer r.enter()()
	ws := ownerWords(text)
	// any(_harness_of(w) is not None for w in ws): a generator frame.
	if !r.genexpr(func() bool {
		for _, w := range ws {
			if r.harnessOf(w) != "" {
				return true
			}
		}
		return false
	}) {
		return false
	}
	if r.unplain(text) {
		return true
	}
	return r.genexpr(func() bool {
		for _, w := range ws {
			if name, _, ok := strings.Cut(w, "="); ok && configHomes[name] {
				return true
			}
		}
		return false
	})
}

// harnessOf is tree_rule._harness_of: "" for no harness.
func (r *runner) harnessOf(tok string) string {
	defer r.enter()()
	last := baseName(tok)
	if rs := []rune(last); len(rs) > 1 {
		for i := 1; i < len(rs); i++ {
			if rs[i] == '@' {
				last = string(rs[:i])
				break
			}
		}
	}
	return harnessHeads[last]
}

// harnessSkipsIn is tree_rule._skips.
func (r *runner) harnessSkipsIn(name string, args []string) bool {
	defer r.enter()()
	flags := harnessFlags[name]
	values := harnessValues[name]
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		opt, val, eq := strings.Cut(a, "=")
		if pySearch("tree_rule._DANGER", a) || flags[opt] {
			return true
		}
		nxt := val
		if !eq {
			nxt = ""
			if i+1 < len(args) {
				nxt = args[i+1]
			}
		}
		if harnessValueOptions[opt] && pySearch("tree_rule._DANGER", nxt) {
			return true
		}
		// any(opt == o and nxt == v for o, v in values): a generator frame.
		if r.genexpr(func() bool {
			for _, ov := range values {
				if opt == ov[0] && nxt == ov[1] {
					return true
				}
			}
			return false
		}) {
			return true
		}
	}
	return false
}

// scanLaunch is tree_rule._scan_launch.
func (r *runner) scanLaunch(text string) bool {
	defer r.enter()()
	ws := ownerWords(text)
	for _, w := range ws {
		if name := r.harnessOf(w); name != "" && r.harnessSkipsIn(name, ws) {
			return true
		}
	}
	return false
}

// launchSkips is tree_rule.launch_skips: ok=false when only the word
// reading names a launch.
func (r *runner) launchSkips(command string, depth int) (hit, ok bool) {
	defer r.enter()()
	line := r.readLine(command)
	if !line.OK {
		return false, true
	}
	for _, c := range line.Commands {
		argv := c.Argv()
		joined := strings.Join(argv, " ")
		literal := allLiteral(c)
		if c.Head == nil {
			if r.scanLaunch(joined) {
				return false, false
			}
			continue
		}
		for i, tok := range argv {
			name := r.harnessOf(tok)
			if name == "" {
				continue
			}
			if !literal {
				if r.scanLaunch(joined) {
					return false, false
				}
				break
			}
			if r.harnessSkipsIn(name, argv[i+1:]) {
				return true, true
			}
		}
		if !runsItsWords(*c.Head) {
			continue
		}
		var inner []string
		got := false
		if literal {
			inner, got = payloads(argv)
		}
		if !got || depth >= maxPayloadDepth {
			if r.scanLaunch(joined) {
				return false, false
			}
			continue
		}
		for _, sub := range inner {
			h, ok := r.launchSkips(sub, depth+1)
			if !ok || h {
				return h, ok
			}
		}
	}
	return false, true
}

// treeReason is tree_rule.tree_reason.
func (r *runner) treeReason(text, session string) string {
	for _, d := range treeDeny {
		if r.runsVerb(text, d.verbs) {
			return d.reason
		}
	}
	if why := r.treeWardenModeReason(text); why != "" {
		return why
	}
	launched, ok := r.launchSkips(text, 0)
	if !ok {
		return treeUnreadRefusal
	}
	if launched || r.movesConfigHome(text) {
		return treeLaunchRefusal
	}
	return r.treeStartReason(text, session)
}

// treeWriteReason is tree_rule.tree_write_reason. Any error refuses.
func (r *runner) treeWriteReason(session string, rec *record) (why string) {
	defer r.enter()()
	if exc := catch(func() {
		if rec == nil || rec.StepType != "shell" {
			return
		}
		if c, ok := rec.CommandRaw.(string); ok {
			why = r.treeReason(c, session)
		}
	}); exc != nil {
		return treeRegisterRefusal
	}
	return why
}
