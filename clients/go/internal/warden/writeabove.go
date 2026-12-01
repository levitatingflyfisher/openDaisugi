package warden

import (
	"strings"
	"unicode"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/shell"
	"daisugi-verify/internal/verify"
)

// A delete or move of a folder above a guarded one (security review item 4, 1 Dec
// 2026): floor_config._writes_above and its helpers, frame for frame.

var (
	passOn       = set("command", "builtin", "exec")
	xargsWriters = set("rm", "mv", "rsync", "find", "unlink", "rmdir", "trash-put", "gio")
)

// unwrapped is floor_config._unwrapped: ok=false when the head is not
// literal.
func (r *runner) unwrapped(c shell.SimpleCommand) (string, []shell.Word, bool) {
	defer r.enter()()
	if c.Head == nil {
		return "", nil, false
	}
	head, words := *c.Head, c.Words
	for passOn[baseName(head)] {
		for len(words) > 0 && words[0].Literal && strings.HasPrefix(words[0].Text, "-") {
			words = words[1:]
		}
		if len(words) == 0 || !words[0].Literal {
			return "", nil, false
		}
		head, words = words[0].Text, words[1:]
	}
	return head, words, true
}

// moreWrites is floor_config._more_writes.
func (r *runner) moreWrites(base string, ws []string) []string {
	defer r.enter()()
	var opnds []string
	for _, w := range ws {
		if !strings.HasPrefix(w, "-") {
			opnds = append(opnds, w)
		}
	}
	short := func(w, letter string) bool {
		return strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w[1:], letter)
	}
	switch base {
	case "rsync":
		// any(w.startswith("--del") for w in ws): a generator frame.
		if r.genexpr(func() bool {
			for _, w := range ws {
				if strings.HasPrefix(w, "--del") {
					return true
				}
			}
			return false
		}) && len(opnds) > 0 {
			return opnds[len(opnds)-1:]
		}
		return nil
	case "gio":
		if len(opnds) > 0 && opnds[0] == "trash" {
			return opnds[1:]
		}
		return nil
	case "trash-put", "trash":
		return opnds
	}
	var out []string
	switch base {
	case "unzip":
		for i, w := range ws {
			if w == "-d" && i+1 < len(ws) {
				out = append(out, ws[i+1])
			} else if strings.HasPrefix(w, "-d") && len(w) > 2 {
				out = append(out, w[2:])
			}
		}
		if len(out) == 0 {
			return []string{"."}
		}
		return out
	case "cpio":
		if r.genexpr(func() bool {
			for _, w := range ws {
				if short(w, "i") || w == "--extract" {
					return true
				}
			}
			return false
		}) {
			return []string{"."}
		}
		return nil
	case "7z", "7za", "7zz":
		if len(opnds) == 0 || (opnds[0] != "x" && opnds[0] != "e") {
			return nil
		}
		for _, w := range ws {
			if strings.HasPrefix(w, "-o") && len(w) > 2 {
				out = append(out, w[2:])
			}
		}
		if len(out) == 0 {
			return []string{"."}
		}
		return out
	case "tar", "bsdtar":
		extract := r.genexpr(func() bool {
			for _, w := range ws {
				if w == "--extract" || w == "--get" || short(w, "x") {
					return true
				}
			}
			return false
		}) || (len(ws) > 0 && !strings.HasPrefix(ws[0], "-") && strings.Contains(ws[0], "x"))
		if !extract {
			return nil
		}
		for i, w := range ws {
			switch {
			case (w == "-C" || w == "--directory") && i+1 < len(ws):
				out = append(out, ws[i+1])
			case strings.HasPrefix(w, "--directory="):
				out = append(out, strings.SplitN(w, "=", 2)[1])
			case strings.HasPrefix(w, "-C") && len(w) > 2:
				out = append(out, w[2:])
			}
		}
		if len(out) == 0 {
			return []string{"."}
		}
		return out
	}
	return out
}

var (
	// readersOnly is floor_config._READERS.
	readersOnly = set("ls", "cat", "stat", "du", "tree", "test", "[", "echo", "printf", "cd", "pushd",
		"popd", "grep", "egrep", "fgrep", "rg", "which", "type", "file", "wc", "head",
		"tail", "realpath", "readlink", "basename", "dirname", "pwd", "df", "find")
	searchers = set("rg", "ag", "ack", "rgrep", "ugrep", "ug", "zgrep")
	gitReads  = set("grep", "log", "status", "show", "diff", "blame", "ls-files", "rev-parse", "branch", "describe", "cat-file", "ls-tree")
	findRuns  = set("-exec", "-execdir")
	findAsks  = set("-ok", "-okdir")
	// runsAProgram is floor_config._RUNS_A_PROGRAM.
	runsAProgram = map[string][]string{
		"rg":  {"--pre", "--pre-glob"},
		"git": {"-c", "--config-env", "--exec-path"},
	}
	shellHeads    = set("sh", "bash", "zsh", "dash", "ksh", "mksh", "fish")
	wrappers      = set("env", "timeout", "nice", "nohup", "setsid", "stdbuf", "ionice", "time")
	wrapperValues = set("-u", "--unset", "-C", "--chdir", "-S", "--split-string", "-s", "--signal",
		"-k", "--kill-after", "-n", "-c", "-p", "-i", "-o", "-e")
)

const aboveDepth = 2

// effective is floor_config._effective.
func (r *runner) effective(base string, ws []string) (string, []string) {
	defer r.enter()()
	for wrappers[base] {
		i := 0
		for i < len(ws) && (strings.HasPrefix(ws[i], "-") || (base == "env" && strings.Contains(ws[i], "="))) {
			if wrapperValues[ws[i]] {
				i += 2
			} else {
				i++
			}
		}
		if base == "timeout" && i < len(ws) {
			i++
		}
		if i >= len(ws) {
			return base, nil
		}
		base, ws = baseName(ws[i]), ws[i+1:]
	}
	return base, ws
}

const pieceDepth = 3

// splitLine is floor_config._split_line.
func (r *runner) splitLine(text string) []string {
	defer r.enter()()
	ws, err := verify.ShlexSplit(text)
	if err != nil {
		return ownerWords(text)
	}
	return ws
}

// linePieces is floor_config._line_pieces.
func (r *runner) linePieces(text string, depth int) []string {
	defer r.enter()()
	var out []string
	for _, raw := range r.splitLine(text) {
		piece := strings.TrimRight(raw, ";&|)")
		value := ""
		if _, v, ok := strings.Cut(piece, "="); ok {
			value = v
		}
		for _, p := range []string{piece, value} {
			if p == "" {
				continue
			}
			if !strings.HasPrefix(p, "-") {
				out = append(out, p)
			}
			if depth < pieceDepth && strings.IndexFunc(p, unicode.IsSpace) >= 0 {
				out = append(out, r.linePieces(p, depth+1)...)
			}
		}
	}
	return out
}

// readersTrusted is floor_config._readers_trusted.
func (r *runner) readersTrusted(text string) bool {
	defer r.enter()()
	return !r.genexpr(func() bool {
		for _, w := range ownerWords(text) {
			if w == "hash" || w == "enable" || strings.HasPrefix(w, "PATH=") {
				return true
			}
		}
		return false
	})
}

// readsOnly is floor_config._reads_only.
func (r *runner) readsOnly(base string, ws []string, text string) bool {
	defer r.enter()()
	base, ws = r.effective(base, ws)
	for _, opt := range runsAProgram[base] {
		for _, w := range ws {
			if w == opt || strings.HasPrefix(w, opt+"=") {
				return false
			}
		}
	}
	if base == "git" && pySearch("floor_config._GIT_ENV", text) {
		return false
	}
	if base == "rg" && strings.Contains(text, "RIPGREP_CONFIG_PATH=") {
		return false
	}
	if searchers[base] {
		return true
	}
	if base == "git" {
		i := 0
		for i < len(ws) && strings.HasPrefix(ws[i], "-") {
			if ws[i] == "-C" || ws[i] == "-c" || ws[i] == "--git-dir" || ws[i] == "--work-tree" {
				i += 2
			} else {
				i++
			}
		}
		return i < len(ws) && gitReads[ws[i]]
	}
	if !readersOnly[base] {
		return false
	}
	if base == "find" {
		for i, w := range ws {
			if w == "-delete" || findAsks[w] {
				return false
			}
			if findRuns[w] {
				nxt := ""
				if i+1 < len(ws) {
					nxt = baseName(ws[i+1])
				}
				if !readersOnly[nxt] && !searchers[nxt] {
					return false
				}
			}
		}
	}
	return true
}

// wordTargets is floor_config._word_targets.
func (r *runner) wordTargets(text string) []string {
	defer r.enter()()
	var out []string
	if strings.HasPrefix(text, "-") {
		if strings.Contains(text, "=") {
			out = append(out, strings.SplitN(text, "=", 2)[1])
		} else if !strings.HasPrefix(text, "--") && len(pystr.Runes(text)) > 2 {
			out = append(out, string(pystr.Runes(text)[2:]))
		}
	} else {
		out = append(out, text)
	}
	if strings.IndexFunc(text, unicode.IsSpace) >= 0 {
		inner, err := verify.ShlexSplit(text)
		if err != nil {
			inner = ownerWords(text)
		}
		for _, w := range inner {
			if !strings.HasPrefix(w, "-") {
				out = append(out, w)
			}
		}
	}
	return out
}

// writeSpellings is floor_config._write_spellings: where a write path lands
// from one cwd.
func (r *runner) writeSpellings(word, cwd string) []string {
	defer r.enter()()
	w := r.expanduser(r.expandHome(word))
	var out []string
	switch {
	case isabs(w):
		out = append(out, normpath(w))
	case cwd != "":
		out = append(out, normpath(join(cwd, w)))
	default:
		return out
	}
	base := cwd
	if base == "" {
		base = "/"
	}
	if resolved, ok := r.resolvePath(r.expandHome(word), &base); ok {
		dup := false
		for _, o := range out {
			if o == resolved {
				dup = true
			}
		}
		if !dup {
			out = append(out, resolved)
		}
	}
	return out
}

// aboveRoot is floor_config._above_root.
func (r *runner) aboveRoot(path string, g guard) bool {
	defer r.enter()()
	top := strings.TrimRight(path, "/") + "/"
	return r.genexpr(func() bool {
		for _, root := range g.roots(r) {
			if strings.HasPrefix(normpath(root), top) {
				return true
			}
		}
		return false
	})
}

// namesAbovePart is floor_config._names_above_part.
func (r *runner) namesAbovePart(word string, g guard) bool {
	defer r.enter()()
	rel := normpath(r.expanduser(r.expandHome(word)))
	if isabs(rel) || rel == "." || rel == ".." {
		return false
	}
	mid := "/" + strings.Trim(rel, "/") + "/"
	return r.genexpr(func() bool {
		for _, root := range g.roots(r) {
			if strings.Contains(normpath(root), mid) {
				return true
			}
		}
		return false
	})
}

// writeAbove is floor_config._write_above.
func (r *runner) writeAbove(word string, heres []*string, g guard) bool {
	defer r.enter()()
	for _, here := range heres {
		if here == nil {
			if r.namesAbovePart(word, g) {
				return true
			}
			continue
		}
		spellings := r.writeSpellings(word, *here)
		if r.genexpr(func() bool {
			for _, p := range spellings {
				if r.aboveRoot(p, g) {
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

// globAbove is floor_config._glob_above.
func (r *runner) globAbove(pat, cwd string, g guard) bool {
	defer r.enter()()
	word := r.expanduser(r.expandHome(pat))
	if !isabs(word) {
		if cwd == "" {
			return false
		}
		word = join(cwd, word)
	}
	parts := strings.Split(normpath(word), "/")[1:]
	for _, root := range g.roots(r) {
		rparts := strings.Split(normpath(root), "/")[1:]
		if len(parts) >= len(rparts) {
			continue
		}
		if r.genexpr(func() bool {
			for i := range parts {
				if !r.globPartHits(rparts[i], parts[i]) {
					return false
				}
			}
			return true
		}) {
			return true
		}
	}
	return false
}

// writesAbove is floor_config._writes_above.
func (r *runner) writesAbove(command, cwd string, g guard, depth int) bool {
	defer r.enter()()
	text := shell.Dataless(command)
	line := r.readLine(text)
	if !line.OK {
		return false
	}
	var start *string
	if cwd != "" {
		start = strp(cwd)
	}
	heres := []*string{start}
	passed := append([]*string{}, heres...)
	look := r.lookupCd(text)
	for _, c := range line.Commands {
		argv := c.Argv()
		tokens := make([]string, len(argv))
		for i, t := range argv {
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
	xargsWrites := false
	for _, c := range line.Commands {
		head, words, ok := r.unwrapped(c)
		if !ok {
			continue
		}
		base := baseName(head)
		typed := []string{head}
		for _, w := range words {
			if w.Literal {
				typed = append(typed, verify.ShlexQuote(w.Text))
			} else {
				typed = append(typed, w.Text)
			}
		}
		ctext := r.expandHome(strings.Join(typed, " "))
		step := pyjson.NewObject().Set("type", "shell").Set("command", ctext)
		writes, _ := r.stepWritePaths(step, r.depth+1)
		for _, w := range writes {
			if r.writeAbove(w, passed, g) {
				return true
			}
		}
		plain := make([]string, len(words))
		for i, w := range words {
			plain[i] = r.expandHome(w.Text)
		}
		for _, w := range r.moreWrites(base, plain) {
			if r.writeAbove(w, passed, g) {
				return true
			}
		}
		if base == "xargs" {
			for _, w := range plain {
				if xargsWriters[baseName(w)] {
					xargsWrites = true
				}
			}
		}
	}
	// xargs takes a writer's operands from its input, which an earlier
	// command of the line may name: any word above a guarded root is a hit.
	if xargsWrites {
		for _, c := range line.Commands {
			for _, w := range c.Words {
				word := r.expandHome(w.Text)
				if word != "" && !strings.HasPrefix(word, "-") && r.writeAbove(word, passed, g) {
					return true
				}
			}
		}
	}
	saved := r.dotsMatch
	r.dotsMatch = r.dotsMayMatch(text)
	defer func() { r.dotsMatch = saved }()
	trusted := r.readersTrusted(text)
	for _, c := range line.Commands {
		head, words, ok := r.unwrapped(c)
		if !ok {
			words = c.Words
		} else {
			texts := make([]string, len(words))
			literal := true
			for i, w := range words {
				texts[i] = w.Text
				if !w.Literal {
					literal = false
				}
			}
			if trusted && r.readsOnly(baseName(head), texts, text) {
				continue
			}
			// A shell's payload is a line of its own, read the same way.
			// Under find, xargs and the like the operands stay with the
			// command, so its words are read whole.
			shellBase, rest := r.effective(baseName(head), texts)
			if depth < aboveDepth && shellHeads[shellBase] && literal {
				if inner, got := payloads(append([]string{shellBase}, rest...)); got {
					if r.genexpr(func() bool {
						for _, sub := range inner {
							if r.writesAbove(sub, cwd, g, depth+1) {
								return true
							}
						}
						return false
					}) {
						return true
					}
					continue
				}
			}
		}
		skip := gitMessageValues(c.Argv())
		for _, w := range words {
			if containsWord(skip, w.Text) {
				continue
			}
			for _, t := range r.wordTargets(w.Text) {
				for _, sp := range r.wordSpellings(t) {
					e := r.expandHome(sp)
					if r.hasGlobPy(e) {
						if r.genexpr(func() bool {
							for _, h := range passed {
								hs := ""
								if h != nil {
									hs = *h
								}
								if r.globAbove(e, hs, g) {
									return true
								}
							}
							return false
						}) {
							return true
						}
					} else if r.writeAbove(e, passed, g) {
						return true
					}
				}
			}
		}
	}
	// git runs what a GIT_ variable on the line configures, and the path
	// sits in the variable's value: on a line that sets one and runs git,
	// every piece of the line is read.
	if pySearch("floor_config._GIT_ENV", text) && r.genexpr(func() bool {
		for _, c := range line.Commands {
			if c.Head == nil {
				continue
			}
			texts := make([]string, len(c.Words))
			for i, w := range c.Words {
				texts[i] = w.Text
			}
			if eb, _ := r.effective(baseName(*c.Head), texts); eb == "git" {
				return true
			}
		}
		return false
	}) {
		for _, piece := range r.linePieces(text, 0) {
			if r.writeAbove(r.expandHome(piece), passed, g) {
				return true
			}
		}
	}
	return false
}

func containsWord(ws []string, w string) bool {
	for _, x := range ws {
		if x == w {
			return true
		}
	}
	return false
}
