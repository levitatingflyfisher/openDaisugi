package warden

import (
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

// errUnread is owner_rule._Unread: a use only the word scan reads names
// a verb.
type errUnread struct{}

// commandUses is owner_rule._command_uses.
func (r *runner) commandUses(c shell.SimpleCommand, verbs map[string]bool, depth int, out *[][]string) {
	argv := c.Argv()
	joined := strings.Join(argv, " ")
	literal := allLiteral(c)
	if c.Head == nil {
		if scanWords(joined, verbs) {
			panic(errUnread{})
		}
		return
	}
	for i, tok := range argv {
		if ownerHead(tok) {
			if !literal {
				if scanWords(joined, verbs) {
					panic(errUnread{})
				}
				return
			}
			if verbHit(argv[i+1:], verbs) {
				*out = append(*out, append([]string{}, argv[i+1:]...))
			}
		}
	}
	if !runsItsWords(*c.Head) {
		return
	}
	var inner []string
	ok := false
	if literal {
		inner, ok = payloads(argv)
	}
	if !ok || depth >= maxPayloadDepth {
		if scanWords(joined, verbs) {
			panic(errUnread{})
		}
		return
	}
	for _, line := range inner {
		got, readable := r.verbUses(line, verbs, depth+1)
		if !readable {
			panic(errUnread{})
		}
		*out = append(*out, got...)
	}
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
