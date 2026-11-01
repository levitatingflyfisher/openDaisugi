package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const callsUsage = `usage: daisugi calls [--since DURATION] [--json]

calls reads the call record that the allotment doors write
(DATA_HOME/calls/YYYY-MM.jsonl) and prints, for the calls since DURATION
ago (default 7d; 90m, 24h and 30d are the forms), how many each caller
made with each model and prompt template, how many failed (status 400 and
above, or no answer) and their seconds. It prints counts and hashes only,
never the text of a prompt or an answer. Month files moved aside by the
nightly tend are not read.
`

// callsNow is the clock of `daisugi calls`; a test sets it.
var callsNow = time.Now

// callGroup is one row of `daisugi calls`.
type callGroup struct {
	Caller   string  `json:"caller"`
	Model    string  `json:"model"`
	Template string  `json:"template"`
	Calls    int     `json:"calls"`
	Failed   int     `json:"failed"`
	Seconds  float64 `json:"seconds"`
}

// callsReport is what `daisugi calls --json` prints.
type callsReport struct {
	Since      string      `json:"since"`
	Calls      int         `json:"calls"`
	Failed     int         `json:"failed"`
	Unreadable int         `json:"unreadable"`
	Groups     []callGroup `json:"groups"`
}

// parseSince reads 90m, 24h or 30d.
func parseSince(s string) (time.Duration, error) {
	bad := fmt.Errorf("--since takes a time above zero such as 90m, 24h or 7d, not %q", s)
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days <= 0 {
			return 0, bad
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, bad
	}
	return d, nil
}

func (e *Env) callsCmd(args []string) error {
	window, asJSON := 7*24*time.Hour, false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--since":
			if i+1 == len(args) {
				return e.callsUsage("--since needs a value")
			}
			d, err := parseSince(args[i+1])
			if err != nil {
				return e.callsUsage(err.Error())
			}
			window = d
			i++
		case "-h", "--help":
			e.out("%s", callsUsage)
			return nil
		default:
			return e.callsUsage("no such option: " + args[i])
		}
	}
	since := callsNow().UTC().Add(-window)
	rep, err := readCalls(filepath.Join(e.dataHome(), "calls"), since)
	if err != nil {
		e.errf("daisugi calls: %v\n", err)
		return exit(1)
	}
	if asJSON {
		b, _ := json.Marshal(rep)
		e.out("%s\n", b)
		return nil
	}
	if rep.Calls == 0 && rep.Unreadable == 0 {
		e.out("no calls recorded since %s\n", rep.Since)
		return nil
	}
	head := fmt.Sprintf("calls since %s: %d, %d failed", rep.Since, rep.Calls, rep.Failed)
	if rep.Unreadable > 0 {
		head += fmt.Sprintf(", %d line%s unreadable", rep.Unreadable, map[bool]string{true: "", false: "s"}[rep.Unreadable == 1])
	}
	e.out("%s\n", head)
	// The numbers right-aligned, the names left.
	rows := [][]string{{"CALLS", "FAILED", "SECONDS", "CALLER", "MODEL", "TEMPLATE"}}
	for _, g := range rep.Groups {
		rows = append(rows, []string{strconv.Itoa(g.Calls), strconv.Itoa(g.Failed), strconv.FormatFloat(g.Seconds, 'f', 1, 64),
			g.Caller, g.Model, g.Template})
	}
	e.printTable(rows, 3)
	return nil
}

func (e *Env) callsUsage(msg string) error {
	e.errf("daisugi calls: %s\n%s", msg, callsUsage)
	return exit(2)
}

// printTable prints rows in columns two spaces apart, the first right
// columns aligned right.
func (e *Env) printTable(rows [][]string, right int) {
	width := make([]int, len(rows[0]))
	for _, r := range rows {
		for i, c := range r {
			width[i] = max(width[i], len(c))
		}
	}
	for _, r := range rows {
		var b strings.Builder
		for i, c := range r {
			if i > 0 {
				b.WriteString("  ")
			}
			pad := strings.Repeat(" ", width[i]-len(c))
			if i < right {
				b.WriteString(pad + c)
			} else if i < len(r)-1 {
				b.WriteString(c + pad)
			} else {
				b.WriteString(c)
			}
		}
		e.out("%s\n", b.String())
	}
}

// readCalls counts the record's calls since a time, from the month files
// that can hold them.
func readCalls(dir string, since time.Time) (callsReport, error) {
	rep := callsReport{Since: since.Format(time.RFC3339), Groups: []callGroup{}}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return rep, err
	}
	first := since.Format("2006-01")
	groups := map[[3]string]*callGroup{}
	for _, f := range files {
		month := strings.TrimSuffix(filepath.Base(f), ".jsonl")
		if _, err := time.Parse("2006-01", month); err != nil || month < first {
			continue
		}
		if err := countFile(f, since, &rep, groups); err != nil {
			return rep, err
		}
	}
	for _, g := range groups {
		g.Seconds = math.Round(g.Seconds*1000) / 1000
		rep.Groups = append(rep.Groups, *g)
	}
	sort.Slice(rep.Groups, func(i, j int) bool {
		a, b := rep.Groups[i], rep.Groups[j]
		if a.Calls != b.Calls {
			return a.Calls > b.Calls
		}
		if a.Caller != b.Caller {
			return a.Caller < b.Caller
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Template < b.Template
	})
	return rep, nil
}

func countFile(path string, since time.Time, rep *callsReport, groups map[[3]string]*callGroup) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	for {
		line, err := rd.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var c struct {
				Time     string  `json:"time"`
				Caller   string  `json:"caller"`
				Model    string  `json:"model"`
				Template string  `json:"template"`
				Status   int     `json:"status"`
				Seconds  float64 `json:"seconds"`
			}
			t, terr := time.Time{}, error(nil)
			if jerr := json.Unmarshal(line, &c); jerr != nil {
				rep.Unreadable++
			} else if t, terr = time.Parse(time.RFC3339Nano, c.Time); terr != nil {
				rep.Unreadable++
			} else if !t.Before(since) {
				k := [3]string{c.Caller, c.Model, c.Template}
				g := groups[k]
				if g == nil {
					g = &callGroup{Caller: c.Caller, Model: c.Model, Template: c.Template}
					groups[k] = g
				}
				failed := c.Status >= 400 || c.Status == 0
				g.Calls++
				g.Seconds += c.Seconds
				rep.Calls++
				if failed {
					g.Failed++
					rep.Failed++
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
