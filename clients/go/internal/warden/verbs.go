package warden

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

// daisugi_verbs: the daisugi command table, which uses of daisugi's own
// verbs only read. See the oracle's module text.

// shippedVerbs is install_assets/warden/daisugi-verbs.json. Python is the
// source; tests/test_daisugi_verbs.py holds the two equal.
//
//go:embed assets/daisugi-verbs.json
var shippedVerbs []byte

// VerbEntry is one command's or subcommand's mark.
type VerbEntry struct {
	Mark         string               `json:"mark"`
	ReadsWith    []string             `json:"reads_with"`
	WritesWith   []string             `json:"writes_with"`
	ReadWhenBare bool                 `json:"read_when_bare"`
	Files        []string             `json:"files"`
	Subs         map[string]VerbEntry `json:"subs"`
}

// VerbTable is the whole table.
type VerbTable struct {
	Version  int                  `json:"version"`
	Help     []string             `json:"help"`
	Commands map[string]VerbEntry `json:"commands"`
}

var (
	verbTableOnce sync.Once
	verbTable     VerbTable
)

// DaisugiVerbs is the command table, read once.
func DaisugiVerbs() *VerbTable {
	verbTableOnce.Do(func() {
		if err := json.Unmarshal(shippedVerbs, &verbTable); err != nil {
			panic("daisugi-verbs.json: " + err.Error())
		}
	})
	return &verbTable
}

// verbStands is daisugi_verbs._stands.
func verbStands(args []string, flag string) bool {
	for i, a := range args {
		if a == flag && (i == 0 || !strings.HasPrefix(args[i-1], "-")) {
			return true
		}
	}
	return false
}

// verbPresent is daisugi_verbs._present.
func verbPresent(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

// verbValues is daisugi_verbs._values.
func verbValues(args []string, flag string) []string {
	var out []string
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			out = append(out, args[i+1])
		} else if strings.HasPrefix(a, flag+"=") {
			out = append(out, a[len(flag)+1:])
		}
	}
	return out
}

// osPathJoin is os.path.join(a, b) for two parts.
func osPathJoin(a, b string) string {
	if isabs(b) {
		return b
	}
	if a == "" || strings.HasSuffix(a, "/") {
		return a + b
	}
	return a + "/" + b
}

// verbPlaced is daisugi_verbs._placed.
func verbPlaced(path, cwd string) string {
	if isabs(path) {
		return normpath(path)
	}
	if cwd == "" {
		cwd = "/"
	}
	return normpath(osPathJoin(cwd, path))
}

// verbUnder is daisugi_verbs._under.
func verbUnder(path string, dirs []string) bool {
	for _, d := range dirs {
		if path == d || strings.HasPrefix(path, strings.TrimRight(d, "/")+"/") {
			return true
		}
	}
	return false
}

// entryReads is daisugi_verbs._entry_reads. dataDirs nil means unknown.
func entryReads(e VerbEntry, rest []string, dataDirs []string, known bool, cwd string, args []string) bool {
	reads := e.Mark == "read"
	if !reads {
		for _, f := range e.ReadsWith {
			if verbStands(rest, f) {
				reads = true
			}
		}
	}
	if !reads && e.ReadWhenBare {
		reads = true
		for _, w := range rest {
			if !strings.HasPrefix(w, "-") {
				reads = false
			}
		}
	}
	if reads {
		for _, f := range e.WritesWith {
			if verbPresent(rest, f) {
				reads = false
			}
		}
	}
	var files []string
	for _, f := range e.Files {
		files = append(files, verbValues(rest, f)...)
	}
	if reads && len(files) > 0 {
		if !known {
			return false
		}
		var dirs []string
		for _, d := range append(append([]string{}, dataDirs...), verbValues(args, "--data-dir")...) {
			dirs = append(dirs, verbPlaced(d, cwd))
		}
		for _, v := range files {
			if verbUnder(verbPlaced(v, cwd), dirs) {
				return false
			}
		}
	}
	return reads
}

// verbCommand is daisugi_verbs._command: the index and name of the command,
// or -1.
func verbCommand(args []string) (int, string) {
	cmds := DaisugiVerbs().Commands
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			if _, ok := cmds[a]; ok {
				return i, a
			}
		}
	}
	return -1, ""
}

// verbCandidates is daisugi_verbs.candidates, each path joined by a space.
func verbCandidates(args []string) []string {
	i, cmd := verbCommand(args)
	if i < 0 {
		return nil
	}
	subs := DaisugiVerbs().Commands[cmd].Subs
	if subs == nil {
		return []string{cmd}
	}
	var found []string
	for _, w := range args[i+1:] {
		if _, ok := subs[w]; ok && !strings.HasPrefix(w, "-") {
			found = append(found, cmd+" "+w)
		}
	}
	if len(found) == 0 {
		return []string{cmd}
	}
	return found
}

// verbIsRead is daisugi_verbs.is_read. known=false is data_dirs=None.
func verbIsRead(args []string, dataDirs []string, known bool, cwd string) bool {
	for _, f := range DaisugiVerbs().Help {
		if verbStands(args, f) {
			return true
		}
	}
	i, cmd := verbCommand(args)
	if i < 0 {
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				return false
			}
		}
		return true
	}
	entry := DaisugiVerbs().Commands[cmd]
	if entry.Subs == nil {
		return entryReads(entry, args[i+1:], dataDirs, known, cwd, args)
	}
	later, found := 0, 0
	for j := i + 1; j < len(args); j++ {
		w := args[j]
		if strings.HasPrefix(w, "-") {
			continue
		}
		later++
		sub, ok := entry.Subs[w]
		if !ok {
			continue
		}
		found++
		if !entryReads(sub, args[j+1:], dataDirs, known, cwd, args) {
			return false
		}
	}
	if found == 0 {
		return later == 0
	}
	return true
}

// verbHit is owner_rule.verb_hit.
func verbHit(args []string, verbs map[string]bool) bool {
	hit := false
	for _, p := range verbCandidates(args) {
		if verbs[p] {
			hit = true
		}
	}
	return hit && !verbIsRead(args, nil, false, "")
}
