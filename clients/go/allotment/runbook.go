package allotment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The run book (ADR-0035): what each kind of capped job really used, so
// --ram auto claims that and not a guess. A run tells the ledger its peak
// when it releases its memory lease. Only a run that ended by itself sizes
// a grant: a run the floor or the kernel ended stopped early, and counting
// it would shrink the next grant after every kill.

// RunEnd is how a capped run ended.
type RunEnd string

const (
	// EndSelf: the command exited by itself, with any code.
	EndSelf RunEnd = "self"
	// EndCap: the kernel killed it at its memory cap.
	EndCap RunEnd = "cap"
	// EndSignal: a signal stopped it (the operator, the floor, a revoke).
	EndSignal RunEnd = "signal"
)

// ParseRunEnd reads a RunEnd.
func ParseRunEnd(s string) (RunEnd, error) {
	switch e := RunEnd(s); e {
	case EndSelf, EndCap, EndSignal:
		return e, nil
	}
	return "", fmt.Errorf("%q is not a way a run ends (self, cap, signal)", s)
}

// RunReport is what a holder says of its run when it releases: the kind
// of command, the peak of its scope in MB, and how it ended.
type RunReport struct {
	Kind   string
	PeakMB int
	End    RunEnd
}

// RunRecord is one run in the book. CapMB is the lease's grant, the cap
// of the run's scope.
type RunRecord struct {
	PeakMB int       `json:"peak_mb"`
	CapMB  int       `json:"cap_mb"`
	End    RunEnd    `json:"end"`
	At     time.Time `json:"at"`
}

// KindRuns is the book of one kind: its last runs, oldest first.
type KindRuns struct {
	Kind string      `json:"kind"`
	Runs []RunRecord `json:"runs"`
}

const (
	// runBookPerKind is how many runs of a kind the book keeps.
	runBookPerKind = 20
	// runBookAge is how long a run counts.
	runBookAge = 30 * 24 * time.Hour
	// runGrantNatural is how many natural runs a kind needs before its
	// grant is learned.
	runGrantNatural = 3
	// runGrantMinMB is the least grant, and runGrantStepMB its step.
	runGrantMinMB  = 512
	runGrantStepMB = 256
	// runKindMax bounds a kind's length; a longer one is not recorded.
	runKindMax = 64
)

// recordRun keeps the run of a released memory lease. The caller checked
// that the lease was live and on the memory card.
func (st *stepper) recordRun(capMB int, rep *RunReport) {
	if rep == nil || rep.Kind == "" || len(rep.Kind) > runKindMax || rep.PeakMB <= 0 {
		return
	}
	if _, err := ParseRunEnd(string(rep.End)); err != nil {
		return
	}
	rec := RunRecord{PeakMB: rep.PeakMB, CapMB: capMB, End: rep.End, At: st.now}
	i := sort.Search(len(st.s.Runs), func(i int) bool { return st.s.Runs[i].Kind >= rep.Kind })
	if i == len(st.s.Runs) || st.s.Runs[i].Kind != rep.Kind {
		st.s.Runs = append(st.s.Runs, KindRuns{})
		copy(st.s.Runs[i+1:], st.s.Runs[i:])
		st.s.Runs[i] = KindRuns{Kind: rep.Kind}
	}
	var kept []RunRecord
	for _, r := range st.s.Runs[i].Runs {
		if st.now.Sub(r.At) < runBookAge {
			kept = append(kept, r)
		}
	}
	kept = append(kept, rec)
	if len(kept) > runBookPerKind {
		kept = kept[len(kept)-runBookPerKind:]
	}
	st.s.Runs[i].Runs = kept
	st.changed = true
}

// LearnedGrantMB is the memory grant of --ram auto for a kind, and how
// many natural runs it rests on. With fewer than three, it is fallbackMB.
// A kill at the cap sets a floor of twice that cap. The grant is at most
// the memory card's size.
func (s State) LearnedGrantMB(kind string, fallbackMB int) (mb, natural int) {
	var runs []RunRecord
	for _, k := range s.Runs {
		if k.Kind == kind {
			runs = k.Runs
		}
	}
	peak, floor := 0, 0
	for _, r := range runs {
		switch r.End {
		case EndSelf:
			natural++
			peak = max(peak, r.PeakMB)
		case EndCap:
			floor = max(floor, 2*r.CapMB)
		}
	}
	mb = fallbackMB
	if natural >= runGrantNatural {
		mb = peak*5/4 + runGrantStepMB
		mb = (mb + runGrantStepMB - 1) / runGrantStepMB * runGrantStepMB
		mb = max(mb, runGrantMinMB)
	}
	mb = max(mb, floor)
	if c, ok := s.card(RAMCard); ok && c.VRAMTotalMB > 0 {
		mb = min(mb, c.VRAMTotalMB)
	}
	return mb, natural
}

// kindWrappers are programs that run the command after their options.
var kindWrappers = map[string]bool{"env": true, "timeout": true, "nice": true, "ionice": true,
	"time": true, "stdbuf": true, "nohup": true}

// kindSubcommands are programs whose first plain word names what they do.
var kindSubcommands = map[string]bool{"go": true, "cargo": true, "flutter": true, "dart": true,
	"npm": true, "pnpm": true, "yarn": true, "git": true, "docker": true, "podman": true,
	"daisugi": true, "coppice": true, "zig": true}

// kindShells are shells: a script given with -c is not read.
var kindShells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true}

var (
	kindAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	kindWord   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	kindScript = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.(py|sh|js|mjs|ts|rb|pl)$`)
)

// KindOf names the kind of a command for the run book: the program's
// base name, for a program with subcommands its first plain word, and a
// short hash of its target words. It reads through wrappers (env,
// timeout, nice), assignments, `uv run`, and `python -m`; a script is its
// base name.
//
// The target words are the words after the kind that are not options, by
// base name, in order. So `go test ./...` and `go test ./internal/x` are
// two kinds (the openDaisugi lead's review: three small runs of one package must not
// teach the grant of the whole module), and one test file run from two
// clones is one kind. repo is the name of the repository the command runs
// in, "" outside one: `pytest tests` in a big repo and in a small one are
// two kinds, while every clone and worktree of one repo share its name.
// Only the hash is kept, never a path, a name or a value of the command.
func KindOf(argv []string, repo string) string {
	name, rest := kindParts(argv)
	if name == "" {
		return ""
	}
	var targets []string
	if repo != "" {
		targets = append(targets, "repo="+repo)
	}
	for _, w := range rest {
		if w == "" || strings.HasPrefix(w, "-") {
			continue
		}
		targets = append(targets, filepath.Base(w))
	}
	if len(targets) == 0 {
		return name
	}
	sum := sha256.Sum256([]byte(strings.Join(targets, "\x00")))
	return name + " #" + hex.EncodeToString(sum[:])[:6]
}

// kindParts is the kind's name and the words after it.
func kindParts(argv []string) (string, []string) {
	i := 0
	for i < len(argv) {
		w := argv[i]
		base := filepath.Base(w)
		switch {
		case kindAssign.MatchString(w):
			i++
		case kindWrappers[base]:
			i = skipWrapperOptions(argv, i+1, base)
		case base == "uv" || base == "uvx":
			j := i + 1
			if base == "uv" {
				if j >= len(argv) || argv[j] != "run" {
					return kindName("uv", argv, j)
				}
				j++
			}
			i = skipOptions(argv, j, map[string]bool{"--with": true, "--python": true, "--project": true,
				"--directory": true, "--extra": true, "--group": true, "--env-file": true})
		case strings.HasPrefix(base, "python"):
			j := i + 1
			for j < len(argv) && strings.HasPrefix(argv[j], "-") && argv[j] != "-m" && argv[j] != "-c" {
				j++
			}
			if j < len(argv) && argv[j] == "-m" && j+1 < len(argv) {
				return filepath.Base(argv[j+1]), argv[j+2:]
			}
			if j < len(argv) && kindScript.MatchString(filepath.Base(argv[j])) {
				return filepath.Base(argv[j]), argv[j+1:]
			}
			return "python", argv[j:]
		default:
			if kindScript.MatchString(base) {
				return base, argv[i+1:]
			}
			return kindName(base, argv, i+1)
		}
	}
	return "", nil
}

// kindName is base, with its first plain word when base has subcommands,
// and the words after them.
func kindName(base string, argv []string, from int) (string, []string) {
	if kindShells[base] || !kindSubcommands[base] {
		return base, argv[from:]
	}
	for j := from; j < len(argv); j++ {
		w := argv[j]
		if strings.HasPrefix(w, "-") {
			continue
		}
		if kindWord.MatchString(w) {
			return base + " " + w, append(append([]string(nil), argv[from:j]...), argv[j+1:]...)
		}
		break
	}
	return base, argv[from:]
}

// skipWrapperOptions passes a wrapper's options, and timeout's duration.
func skipWrapperOptions(argv []string, i int, base string) int {
	takes := map[string]map[string]bool{
		"env":     {"-u": true, "--unset": true, "-C": true, "--chdir": true, "-S": true},
		"timeout": {"-s": true, "--signal": true, "-k": true, "--kill-after": true},
		"nice":    {"-n": true, "--adjustment": true},
		"ionice":  {"-c": true, "-n": true, "-p": true, "-P": true, "-u": true},
		"stdbuf":  {"-i": true, "-o": true, "-e": true},
	}[base]
	i = skipOptions(argv, i, takes)
	if base == "timeout" && i < len(argv) {
		i++ // the duration
	}
	return i
}

// skipOptions passes words that start with "-", and the value after any
// option in takes.
func skipOptions(argv []string, i int, takes map[string]bool) int {
	for i < len(argv) && strings.HasPrefix(argv[i], "-") && argv[i] != "-" {
		if argv[i] == "--" {
			return i + 1
		}
		if takes[argv[i]] {
			i++
		}
		i++
	}
	return i
}

// KindGrants is the run book for `daisugi allotment grants`, kind by
// kind, with each kind's grant over the table's 5G fallback.
func (s State) KindGrants() []KindGrant {
	out := []KindGrant{}
	for _, k := range s.Runs {
		g := KindGrant{Kind: k.Kind, Runs: len(k.Runs)}
		for _, r := range k.Runs {
			switch r.End {
			case EndSelf:
				g.Natural++
				g.PeakMB = max(g.PeakMB, r.PeakMB)
			case EndCap:
				g.Killed++
			}
		}
		g.GrantMB, _ = s.LearnedGrantMB(k.Kind, FallbackGrantMB)
		out = append(out, g)
	}
	return out
}

// Grant asks the arbiter the memory grant of --ram auto for kind
// (ADR-0035). With no arbiter, or one that does not know the verb, it is
// fallbackMB and no runs, and err says why.
func (c *Client) Grant(ctx context.Context, kind string, fallbackMB int) (mb, runs int, err error) {
	var reply GrantReply
	if err := c.Call(ctx, "allotment.grant", GrantRequest{Kind: kind, FallbackMB: fallbackMB}, &reply); err != nil {
		return fallbackMB, 0, err
	}
	if reply.Refused != nil {
		return fallbackMB, 0, fmt.Errorf("%s", reply.Refused.Message)
	}
	if reply.MB <= 0 {
		return fallbackMB, 0, fmt.Errorf("the arbiter gave no grant for %q", kind)
	}
	return reply.MB, reply.Runs, nil
}
