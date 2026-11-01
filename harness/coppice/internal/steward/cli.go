package steward

import (
	"daisugi-verify/pando"
	"fmt"
	"github.com/opendaisugi/coppice/internal/datahome"
	"io"
	"strconv"
	"strings"
)

// Usage is the help for coppice steward. The command only reads, except import, which writes import.json only; it never
// takes the chat's lock.
var Usage = strings.ReplaceAll(usageText, "{dir}", DirName)

const usageText = `coppice steward: read the steward's Pando R2 log. Only import changes anything.

  coppice steward log [--day YYYY-MM-DD] [--json]   the messages, one per line
  coppice steward view                              the view of the store
  coppice steward zoom ID+N [--offset B] [--size B] open a node; N=1 is the message;
                                                    a long node comes in pages
  coppice steward date ID                           when message ID was logged
  coppice steward import [--from claude|codex|all] [--since DATE] [--tools]
                         [--dry-run | --pause | --resume | --status [--json]]
                                                    bring old Claude Code and Codex chats
                                                    into the steward, only if you ask;
                                                    --dry-run counts them and changes nothing;
                                                    it queues them, and daisugi pando follow
                                                    logs the queue

  --data-dir DIR   the steward dir itself. Without it, coppice --data-dir X
                   reads X/{dir} (for coppice's default data dir, the
                   steward dir beside it, as below); with neither, $OPENDAISUGI_HOME/{dir},
                   else $XDG_DATA_HOME/opendaisugi/{dir} when it is set
                   (an old ~/.opendaisugi/coppice that holds data keeps
                   ~/.opendaisugi/{dir}), else ~/.opendaisugi/{dir}.`

// Main runs coppice steward with the words after "steward". coppiceDataDir
// is coppice's own --data-dir, or "". It returns the exit code: 0 done, 1 a
// user error.
func Main(argv []string, coppiceDataDir string, out, errw io.Writer) int {
	dir, day, asJSON, store := "", "", false, pando.DefaultStore
	imp := pando.ImportFlags{From: "all"}
	var offset int64
	size := 0
	var words []string
	for k := 0; k < len(argv); k++ {
		switch a := argv[k]; a {
		case "--offset", "--size":
			if k+1 >= len(argv) {
				fmt.Fprintf(errw, "%s needs a value\n", a)
				return 1
			}
			v, err := strconv.ParseInt(argv[k+1], 10, 64)
			if err != nil || v < 0 {
				fmt.Fprintf(errw, "%s needs a number of bytes, not %q\n", a, argv[k+1])
				return 1
			}
			if a == "--offset" {
				offset = v
			} else {
				size = int(v)
			}
			k++
		case "--store":
			if k+1 >= len(argv) {
				fmt.Fprintf(errw, "%s needs a value\n", a)
				return 1
			}
			store = argv[k+1]
			k++
		case "--data-dir", "--day":
			if k+1 >= len(argv) {
				fmt.Fprintf(errw, "%s needs a value\n", a)
				return 1
			}
			if a == "--data-dir" {
				dir = argv[k+1]
			} else {
				day = argv[k+1]
			}
			k++
		case "--json":
			asJSON = true
		case "--from", "--since":
			if k+1 >= len(argv) {
				fmt.Fprintf(errw, "%s needs a value\n", a)
				return 1
			}
			if a == "--from" {
				imp.From = argv[k+1]
			} else {
				imp.Since = argv[k+1]
			}
			k++
		case "--dry-run", "--pause", "--resume", "--status", "--tools":
			imp.Set(a)
		case "--help", "-h":
			fmt.Fprintln(out, Usage)
			return 0
		default:
			if strings.HasPrefix(a, "--") {
				fmt.Fprintf(errw, "unknown option %q\n%s\n", a, Usage)
				return 1
			}
			words = append(words, a)
		}
	}
	if len(words) == 0 {
		fmt.Fprintln(errw, Usage)
		return 1
	}
	// --data-dir names one dir for the chair's files and the chat, as it
	// always did. Without it the chat is in the store pando/<store> and the
	// chair's files are in the steward dir beside it (ADR-0023).
	sdir := dir
	if dir == "" && coppiceDataDir != "" {
		dir = LogDir(coppiceDataDir)
	}
	if dir == "" {
		d, err := DefaultDir()
		if err != nil {
			fmt.Fprintf(errw, "cannot find the steward dir: %v\n", err)
			return 1
		}
		dir = d
	}
	verb, args := words[0], words[1:]
	if sdir == "" {
		root := StoreRoot(coppiceDataDir)
		if coppiceDataDir == "" {
			root = datahome.Default()
		}
		d, err := pando.StoreDir(root, store)
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		sdir = d
	}
	want := map[string]int{"log": 0, "view": 0, "zoom": 1, "date": 1, "import": 0}
	n, ok := want[verb]
	if !ok {
		fmt.Fprintf(errw, "unknown steward command %q\n%s\n", verb, Usage)
		return 1
	}
	if len(args) != n {
		fmt.Fprintf(errw, "steward %s takes %d argument(s)\n%s\n", verb, n, Usage)
		return 1
	}
	if verb == "import" {
		return pando.RunImport(sdir, []string{coppiceDataDir, LogDir(coppiceDataDir)}, imp, asJSON, out, errw)
	}
	c, err := pando.OpenReadOnly(sdir)
	if err != nil {
		fmt.Fprintf(errw, "no steward chat at %s: %v\n", sdir, err)
		return 1
	}
	if n := c.Notice(); n != "" {
		fmt.Fprintln(errw, "note: "+n)
	}
	switch verb {
	case "log":
		var msgs []pando.Message
		if day != "" {
			if msgs, err = c.Day(day); err != nil {
				fmt.Fprintln(errw, err)
				return 1
			}
		} else {
			for i := int64(0); i < c.Count(); i++ {
				m, err := c.Message(i)
				if err != nil {
					fmt.Fprintln(errw, err)
					return 1
				}
				msgs = append(msgs, m)
			}
		}
		for _, m := range msgs {
			if asJSON {
				line, err := pando.EncodeLine(m)
				if err != nil {
					fmt.Fprintln(errw, err)
					return 1
				}
				out.Write(line)
				continue
			}
			fmt.Fprintf(out, "%d %s %s|%s\n", m.I, m.Date, m.Kind, pando.Flat(m.Text))
		}
	case "view":
		fmt.Fprint(out, c.Render())
	case "zoom":
		node, err := parseZoom(args[0])
		if err != nil {
			fmt.Fprintf(errw, "%v.%s\n", err, c.RootHint())
			return 1
		}
		text, err := c.ZoomPage(node.First(), node.Count(), offset, size)
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		fmt.Fprint(out, text)
		if !strings.HasSuffix(text, "\n") {
			fmt.Fprintln(out)
		}
	case "date":
		i, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil {
			fmt.Fprintf(errw, "date needs a message id, not %q\n", args[0])
			return 1
		}
		d, err := c.Date(i)
		if err != nil {
			fmt.Fprintln(errw, err)
			return 1
		}
		fmt.Fprintln(out, d)
	}
	return 0
}

// parseZoom reads "id+n", or a bare id for the message itself.
func parseZoom(s string) (pando.NodeID, error) {
	if !strings.Contains(s, "+") {
		s += "+1"
	}
	return pando.ParseName(s)
}
