package warden

import (
	"slices"
	"strings"

	"daisugi-verify/internal/shell"
	"daisugi-verify/internal/verify"
)

// rankRefusal is rank_rule.REFUSAL.
const rankRefusal = "only the owner records a ranking vote. Record it yourself."

// wardenChangeRefusal is owner_rule.REFUSAL.
const wardenChangeRefusal = "only the operator changes how the warden enforces. Run it yourself."

// A verb is its command and subcommand words joined by a space.
var (
	rankVerbs = setOf("rank record")
	// pivotVerbs is owner_rule.PIVOT_VERBS: a hit only with --apply.
	pivotVerbs = setOf("rank pivot")
	// treeVerbs is owner_rule.TREE_VERBS: the tree verbs that would widen
	// a node with no proof. treeStartVerbs is TREE_START_VERBS.
	treeVerbs = setOf("warden register", "warden init", "start", "tree root", "tree end", "tree answer",
		"agent-profiles bundle")
	treeStartVerbs = setOf("tree run", "tree spawn")
	wardenVerbs    = setOf("warden disarm", "warden arm", "warden serve", "warden approve", "install", "graft install",
		"graft remove", "recipe apply", "recipe revert")
	labelVerbs = setOf("router label")
	packVerbs  = setOf("pack install", "pack remove", "pack bundle")
)

// labelRefusal is owner_rule.LABEL_REFUSAL.
const labelRefusal = "only the operator labels a task's outcome. Label it yourself."

// packRefusal is owner_rule.PACK_REFUSAL.
const packRefusal = "only the operator installs, removes or bundles a pack. Run it yourself."

func setOf(ws ...string) map[string]bool {
	m := make(map[string]bool, len(ws))
	for _, w := range ws {
		m[w] = true
	}
	return m
}

// ownerWord is owner_rule._WORD: the ASCII characters a word is made of.
func ownerWord(c rune) bool {
	return c < 0x80 && (('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') ||
		strings.ContainsRune("_./:=+@%,-", c))
}

// ownerWords is owner_rule.words: backslashes and quotes dropped, then the
// runs of word characters. Any other character, non-ASCII included, ends
// a word.
func ownerWords(text string) []string {
	text = strings.ReplaceAll(text, "\\\n", "")
	text = strings.NewReplacer("\\", "", "'", "", "\"", "").Replace(text)
	var out []string
	var cur strings.Builder
	for _, c := range text {
		if ownerWord(c) {
			cur.WriteRune(c)
		} else if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// ownerHead is owner_rule.is_head.
func ownerHead(w string) bool {
	last := w[strings.LastIndex(w, "/")+1:]
	return last == "daisugi" || last == "daisugi-py" || last == "opendaisugi" ||
		strings.HasPrefix(last, "opendaisugi.")
}

// scanWords is owner_rule.scan_words: a head word, then each word of a
// verb, in that order.
func scanWords(text string, verbs map[string]bool) bool {
	ws := ownerWords(text)
	for verb := range verbs {
		parts := strings.Split(verb, " ")
		want := 0
		for _, w := range ws {
			if want == 0 {
				if ownerHead(w) {
					want = 1
				}
			} else if w == parts[want-1] {
				want++
				if want > len(parts) {
					return true
				}
			}
		}
	}
	return false
}

// runsItsWordsSet is owner_rule.RUNS_ITS_WORDS: programs that run their
// words as a line on another account, session or machine.
var runsItsWordsSet = setOf("ssh", "su", "tmux", "at", "dtach")

// maxPayloadDepth is owner_rule._MAX_PAYLOAD_DEPTH.
const maxPayloadDepth = 4

func baseName(s string) string { return s[strings.LastIndex(s, "/")+1:] }

// runsItsWords is owner_rule.runs_its_words.
func runsItsWords(head string) bool {
	b := baseName(head)
	return verify.ShellInterpreters[b] || runsItsWordsSet[b]
}

// payloads is owner_rule.payloads: the lines a command runs as payload, or
// ok=false when they cannot be known.
func payloads(argv []string) ([]string, bool) {
	if runsItsWordsSet[baseName(argv[0])] {
		return nil, false
	}
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = verify.ShlexQuote(a)
	}
	p, ok := verify.ParseInterpreter(strings.Join(q, " "))
	if !ok || p == nil || p.Opaque {
		return nil, false
	}
	return append([]string{}, p.InnerCommands...), true
}

func allLiteral(c shell.SimpleCommand) bool {
	if c.Head == nil {
		return false
	}
	for _, w := range c.Words {
		if !w.Literal {
			return false
		}
	}
	return true
}

// showsItsCommand is owner_rule._SHOWS_ITS_COMMAND: each word of the
// command these run is a word of their own, so a reader of every word has
// seen it. env is here but for -S, which holds a line in one word.
var showsItsCommand = setOf("timeout", "nice", "nohup", "time", "stdbuf", "command",
	"setsid", "ionice", "env", "xargs", "find")

// paneHeads is owner_rule._PANE_HEADS: pane run PANE WORDS types the words
// into a shell.
var paneHeads = setOf("coppice", "herdr")

// maxStarts is owner_rule._MAX_STARTS.
const maxStarts = 4

// pythonFlags is owner_rule._PYTHON_FLAGS.
var pythonFlags = setOf("-I", "-u", "-s", "-S", "-E", "-B", "-P", "-O", "-OO", "-q")

// runsOurModule is owner_rule._runs_our_module: python -m opendaisugi at
// argv[i], whose words are all the CLI's own arguments.
func runsOurModule(argv []string, i int) bool {
	switch baseName(argv[i]) {
	case "python", "python2", "python3":
	default:
		return false
	}
	for j := i + 1; j < len(argv)-1; j++ {
		if argv[j] == "-m" {
			return ownerHead(argv[j+1])
		}
		if !pythonFlags[argv[j]] {
			return false
		}
	}
	return false
}

// handed is owner_rule.handed: what a simple command hands on to be run,
// read by position. lines can be read; dark is the words of the part that
// cannot, when isDark.
func handed(c shell.SimpleCommand) (lines []string, dark string, isDark bool) {
	argv := c.Argv()
	if c.Head == nil {
		return nil, strings.Join(argv, " "), true
	}
	known := make([]bool, len(argv))
	known[0] = true
	// lastDark is the last word known only at run time, or -1.
	lastDark := -1
	for i, w := range c.Words {
		known[i+1] = w.Literal
		if !w.Literal {
			lastDark = i + 1
		}
	}
	darkAt := -1
	// shown: a word before this one runs the command after it.
	shells, split, shown := true, false, false
	// last is the word that holds the last line found. The -c before it may
	// have been another program's, so the words are read on from the next
	// one, and a new -c is looked for only from here.
	last := -1
	look := func(i int) {
		if !shells || i < last {
			return
		}
		got, at, ok := shell.ShellCAt(argv, i)
		if !ok {
			shells = false
			return
		}
		last = at
		if known[at] {
			lines = append(lines, got...)
		}
	}
	for i := 0; i < len(argv); i++ {
		if !known[i] {
			if shown && darkAt < 0 {
				darkAt = i
			}
			look(i)
			continue
		}
		if i == last && len(pySplit(argv[i])) > 1 {
			continue // read as a line already
		}
		allKnown := lastDark < i
		base := baseName(argv[i])
		switch {
		case shell.ShellHeads[base]:
			if !allKnown && darkAt < 0 {
				darkAt = i
			}
			look(i)
		case base == "env":
			shown = true
			if split || !holdsSplitString(argv[i+1:]) {
				continue
			}
			split = true
			if allKnown {
				if inner, ok := payloads(argv[i:]); ok {
					lines = append(lines, inner...)
					continue
				}
			}
			if darkAt < 0 {
				darkAt = i
			}
		case showsItsCommand[base]:
			shown = true
		case paneHeads[base] && slices.Contains(argv[i+1:], "pane"):
			at := i + 1 + slices.Index(argv[i+1:], "pane")
			if at+3 < len(argv) && argv[at+1] == "run" {
				if lastDark < at+3 {
					lines = append(lines, strings.Join(argv[at+3:], " "))
				} else if darkAt < 0 {
					darkAt = at + 3
				}
				i = at + 2
			}
		case darkAt < 0 && runsItsWords(argv[i]) && !runsOurModule(argv, i):
			darkAt = i
		}
	}
	if darkAt < 0 {
		return lines, "", false
	}
	return lines, strings.Join(argv[darkAt:], " "), true
}

// holdsSplitString is true when a word may be env's -S or --split-string.
func holdsSplitString(ws []string) bool {
	for _, a := range ws {
		if strings.HasPrefix(a, "--s") ||
			(strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "S")) {
			return true
		}
	}
	return false
}

// wrappedLines is owner_rule.wrapped_lines: the command our own allotment
// run and fence start, as a line.
func wrappedLines(c shell.SimpleCommand) []string {
	if c.Head == nil {
		return nil
	}
	for i, tok := range c.Argv() {
		if !ownerHead(tok) {
			continue
		}
		rest := c.Words[i:]
		switch {
		case len(rest) > 0 && rest[0].Text == "fence":
			rest = rest[1:]
		case len(rest) > 1 && rest[0].Text == "allotment" && rest[1].Text == "run":
			rest = rest[2:]
		default:
			return nil
		}
		starts := []int{}
		if at := slices.IndexFunc(rest, func(w shell.Word) bool { return w.Text == "--" }); at >= 0 {
			starts = append(starts, at+1)
		} else {
			for j, w := range rest {
				if !strings.HasPrefix(w.Text, "-") && len(starts) < maxStarts {
					starts = append(starts, j)
				}
			}
		}
		var out []string
		for _, j := range starts {
			if j >= len(rest) {
				continue
			}
			ws := make([]string, 0, len(rest)-j)
			for _, w := range rest[j:] {
				if w.Literal {
					ws = append(ws, verify.ShlexQuote(w.Text))
				} else {
					ws = append(ws, w.Text)
				}
			}
			out = append(out, strings.Join(ws, " "))
		}
		return out
	}
	return nil
}

// otherCommand is owner_rule._other_command: the literal words after a
// daisugi head already name a top-level command no verb starts with.
func otherCommand(after []shell.Word, verbs map[string]bool) bool {
	for _, w := range after {
		if !w.Literal {
			return false
		}
		if _, top := DaisugiVerbs().Commands[w.Text]; top {
			for v := range verbs {
				if first, _, _ := strings.Cut(v, " "); first == w.Text {
					return false
				}
			}
			return true
		}
	}
	return false
}

// errUnread is owner_rule._Unread: a use only the word scan reads names
// a verb.
type errUnread struct{}

// commandUses is owner_rule._command_uses.
func (r *runner) commandUses(c shell.SimpleCommand, verbs map[string]bool, depth int, out *[][]string) {
	if c.Head != nil {
		argv := c.Argv()
		literal := allLiteral(c)
		for i, tok := range argv {
			if !ownerHead(tok) {
				continue
			}
			if !literal {
				if otherCommand(c.Words[i:], verbs) {
					continue
				}
				if scanWords(strings.Join(argv[i:], " "), verbs) {
					panic(errUnread{})
				}
				break
			}
			if verbHit(argv[i+1:], verbs) {
				*out = append(*out, append([]string{}, argv[i+1:]...))
			}
		}
	}
	lines, dark, isDark := handed(c)
	if isDark && scanWords(dark, verbs) {
		panic(errUnread{})
	}
	for _, line := range lines {
		r.textUses(line, verbs, depth, out)
	}
}

// textUses is owner_rule._text_uses: the uses in a line another program
// runs, one level down; past the depth the rule follows, the word scan
// decides.
func (r *runner) textUses(text string, verbs map[string]bool, depth int, out *[][]string) {
	if depth >= maxPayloadDepth {
		if scanWords(text, verbs) {
			panic(errUnread{})
		}
		return
	}
	got, readable := r.verbUses(text, verbs, depth+1)
	if !readable {
		panic(errUnread{})
	}
	*out = append(*out, got...)
}

// verbUses is owner_rule.verb_uses: the argument lists of each use that
// runs one of verbs, and false when a use only the word scan reads names
// one. A line the parser cannot read is the unread rule's.
func (r *runner) verbUses(command string, verbs map[string]bool, depth int) (out [][]string, readable bool) {
	defer r.enter()()
	line := r.readLine(command)
	if !line.OK {
		return nil, true
	}
	defer func() {
		if x := recover(); x != nil {
			if _, ok := x.(errUnread); !ok {
				panic(x)
			}
			out, readable = nil, false
		}
	}()
	for _, c := range line.Commands {
		r.commandUses(c, verbs, depth, &out)
	}
	for _, text := range r.feeds(command) {
		r.textUses(text, verbs, depth, &out)
	}
	return out, true
}

// runsVerb is owner_rule.runs_verb.
func (r *runner) runsVerb(command string, verbs map[string]bool) bool {
	got, readable := r.verbUses(command, verbs, 0)
	return !readable || len(got) > 0
}

// shellVerbHit is owner_rule.shell_hit: a shell call whose command is a
// string that runs one of verbs. Any error is a hit.
func (r *runner) shellVerbHit(rec *record, verbs map[string]bool) (hit bool) {
	defer r.enter()()
	if exc := catch(func() {
		if rec == nil || rec.StepType != "shell" {
			return
		}
		if c, ok := rec.CommandRaw.(string); ok {
			hit = r.runsVerb(c, verbs)
		}
	}); exc != nil {
		return true
	}
	return hit
}

// rankRecordHit is rank_rule.rank_record_hit.
func (r *runner) rankRecordHit(rec *record) bool {
	defer r.enter()()
	if r.shellVerbHit(rec, rankVerbs) {
		return true
	}
	return r.pivotApplyHit(rec)
}

// pivotApplyHit is the second half of rank_rule.names_rank_record: a shell
// line that runs `daisugi rank pivot` and has the word --apply. Any error
// is a hit.
func (r *runner) pivotApplyHit(rec *record) (hit bool) {
	defer r.enter()()
	if exc := catch(func() {
		if rec == nil || rec.StepType != "shell" {
			return
		}
		c, ok := rec.CommandRaw.(string)
		if !ok || !r.runsVerb(c, pivotVerbs) {
			return
		}
		for _, w := range ownerWords(c) {
			if w == "--apply" {
				hit = true
			}
		}
	}); exc != nil {
		return true
	}
	return hit
}

// wardenChangeHit is owner_rule.warden_change_hit.
func (r *runner) wardenChangeHit(rec *record) bool {
	defer r.enter()()
	return r.shellVerbHit(rec, wardenVerbs)
}

// labelHit is owner_rule.label_hit.
func (r *runner) labelHit(rec *record) bool {
	defer r.enter()()
	return r.shellVerbHit(rec, labelVerbs)
}

// packHit is owner_rule.pack_hit.
func (r *runner) packHit(rec *record) bool {
	defer r.enter()()
	return r.shellVerbHit(rec, packVerbs)
}
