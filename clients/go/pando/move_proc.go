package pando

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"daisugi-verify/internal/datahome"
)

// procDir is where pandoWriters looks for processes. Tests point it at a
// dir of fake ones.
var procDir = "/proc"

// pandoWriters lists the running processes that write store under dataDir
// in the background: `daisugi pando follow`, `daisugi pando tend` (not a
// dry run, a trial or --show-profile) and `daisugi hook auto-tend` (the
// night's tend of work). Each holds the store's lock only for a write, so
// the lock alone cannot tell that one runs, and a tend that asked the model
// for node 12+4 before a move would write its line at 12+4 after it. A
// process whose data home cannot be read counts. Where there is no /proc,
// the list is empty and only the lock guards.
func pandoWriters(dataDir, store string) []string {
	ents, err := os.ReadDir(procDir)
	if err != nil {
		return nil
	}
	self := os.Getpid()
	want := sameDir(dataDir)
	var out []string
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(procDir, e.Name(), "cmdline"))
		if err != nil || len(raw) == 0 {
			continue
		}
		argv := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		verb, dd, st, ok := writerArgs(argv)
		if !ok || st != store {
			continue
		}
		if dd == "" {
			dd = procDataHome(e.Name())
		}
		if dd != "" && sameDir(dd) != want {
			continue
		}
		out = append(out, fmt.Sprintf("PID %d: daisugi %s", pid, verb))
	}
	return out
}

// writerArgs reads a command line. ok is true for a background writer; verb
// names it, dd is its --data-dir and st its store.
func writerArgs(argv []string) (verb, dd, st string, ok bool) {
	if len(argv) < 2 || !strings.HasPrefix(filepath.Base(argv[0]), "daisugi") {
		return "", "", "", false
	}
	st = DefaultStore
	words := map[string]bool{}
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--data-dir" && i+1 < len(argv):
			i++
			dd = argv[i]
		case strings.HasPrefix(a, "--data-dir="):
			dd = strings.TrimPrefix(a, "--data-dir=")
		case a == "--store" && i+1 < len(argv):
			i++
			st = argv[i]
		case strings.HasPrefix(a, "--store="):
			st = strings.TrimPrefix(a, "--store=")
		default:
			words[a] = true
		}
	}
	for _, ro := range []string{"--dry-run", "--trial", "--trial-stratified", "--show-profile", "--help", "-h"} {
		if words[ro] {
			return "", "", "", false
		}
	}
	switch {
	case words["pando"] && words["follow"]:
		return "pando follow", dd, st, true
	case words["pando"] && words["tend"]:
		return "pando tend", dd, st, true
	case words["hook"] && words["auto-tend"]:
		return "hook auto-tend", dd, DefaultStore, true
	}
	return "", "", "", false
}

// procDataHome is the data home of process pid by the daisugi rule, from its
// environment, or "" when that cannot be read.
func procDataHome(pid string) string {
	raw, err := os.ReadFile(filepath.Join(procDir, pid, "environ"))
	if err != nil {
		return ""
	}
	env := map[string]string{}
	for _, kv := range bytes.Split(raw, []byte{0}) {
		if k, v, ok := strings.Cut(string(kv), "="); ok {
			env[k] = v
		}
	}
	home := env["HOME"]
	if home == "" && env["OPENDAISUGI_HOME"] == "" {
		return ""
	}
	return datahome.Dir(func(k string) string { return env[k] }, home, func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	})
}

// sameDir is dir made absolute, clean and with links resolved, for a
// compare.
func sameDir(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return filepath.Clean(dir)
}
