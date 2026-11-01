package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"daisugi-verify/allotment"

	"github.com/opendaisugi/coppice/internal/pane"
)

// The card watch makes the last unseen path seen. The door covers every
// call through the model server. A job that uses the graphics card with
// no model server, such as a training script, is in the ledger only when
// it claims. One that forgot is invisible until its neighbour dies for
// want of memory on the card. So the server asks the card which
// processes hold memory on it, and names on the floor each one that no
// lease covers. It ends nothing: the ledger orders access and never
// kills for the card.

// cardProc is one process that holds memory on a graphics card.
type cardProc struct {
	PID, MB int
	Name    string
}

// cardWorld is what the card watch reads of the machine.
type cardWorld interface {
	// Procs is the processes on the card. ok is false when the card
	// could not be read, or this machine has no tool to read it.
	Procs() (procs []cardProc, ok bool)
	// PaneScope is the pane scope the process, or the nearest process it
	// descends from, runs in: the unit's name, or "" for none. A job in a
	// scope of its own descends from its pane's shell.
	PaneScope(pid int) string
	// ModelServer reports whether a process is the model server's.
	ModelServer(pid int) bool
}

// cardWatchEvery is how often the card is read. A card job runs for
// minutes, so this is soon enough, and the read is one short command.
const cardWatchEvery = 15 * time.Second

// cardStray is a process on the card that no lease covers. Pane is the
// pane's id as it stands in its scope's name (pane.CleanID), "" for none.
type cardStray struct {
	cardProc
	Pane string
}

// line is the one line that names a stray, for the floor and for status.
func (s *Server) strayLine(c cardStray) string {
	where := "outside every pane"
	if c.Pane != "" {
		where = "in pane " + c.Pane
		for _, p := range s.tree.Panes() {
			if pane.CleanID(p.ID) == c.Pane {
				where = "in pane " + s.labelOf(p.ID) + " (" + p.ID + ")"
				break
			}
		}
	}
	return fmt.Sprintf("A process on the graphics card holds no lease: %s (pid %d, %d MB) %s. A card job claims with: daisugi allotment run -- COMMAND",
		filepath.Base(c.Name), c.PID, c.MB, where)
}

// covered reports whether a lease on a graphics card covers a process of
// the pane: a lease of that pane, or for a process of no pane, a lease
// whose owner is no pane. clean is the pane's id as pane.CleanID gives it.
func covered(leases []allotment.Lease, clean string) bool {
	for _, l := range leases {
		if l.GPU == allotment.RAMCard {
			continue
		}
		id, isPane := strings.CutPrefix(string(l.Owner), "pane:")
		if (clean != "" && isPane && pane.CleanID(id) == clean) || (clean == "" && !isPane) {
			return true
		}
	}
	return false
}

// cardWatchOnce reads the card, keeps the strays of now for status, and
// writes one note for each stray it has not named before.
func (s *Server) cardWatchOnce() {
	d := s.allot
	d.mu.Lock()
	w := d.cardWorld
	live := d.started && d.arbiter
	leases := append([]allotment.Lease(nil), d.state.Leases...)
	d.mu.Unlock()
	if !live {
		return
	}
	if w == nil {
		w = realCard{}
	}
	tag := s.scopeTag()
	procs, ok := w.Procs()
	if !ok {
		return
	}
	var strays []cardStray
	for _, p := range procs {
		if w.ModelServer(p.PID) {
			continue
		}
		clean, _ := pane.ScopePane(tag, w.PaneScope(p.PID))
		if !covered(leases, clean) {
			strays = append(strays, cardStray{cardProc: p, Pane: clean})
		}
	}
	d.mu.Lock()
	named := d.strayNamed
	d.strayNamed = map[int]bool{}
	d.strays = strays
	var fresh []cardStray
	for _, c := range strays {
		if !named[c.PID] {
			fresh = append(fresh, c)
		}
		d.strayNamed[c.PID] = true
	}
	d.mu.Unlock()
	for _, c := range fresh {
		s.Note(s.strayLine(c), c.Pane)
	}
}

// StartCardWatch runs the card watch for as long as the server runs. On
// a machine with no tool to read the card it reads nothing.
func (s *Server) StartCardWatch() {
	go func() {
		for {
			select {
			case <-s.talkStop:
				return
			case <-time.After(cardWatchEvery):
			}
			s.cardWatchOnce()
		}
	}()
}

// realCard reads the card with nvidia-smi and the processes from /proc.
type realCard struct{}

// parseCardProcs reads the lines "pid, MiB, name" that nvidia-smi prints
// for --query-compute-apps. A line it cannot read is left out.
func parseCardProcs(out string) []cardProc {
	var procs []cardProc
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, ",", 3)
		if len(f) != 3 {
			continue
		}
		pid, err1 := strconv.Atoi(strings.TrimSpace(f[0]))
		mb, err2 := strconv.Atoi(strings.TrimSpace(f[1]))
		if err1 != nil || err2 != nil {
			continue
		}
		procs = append(procs, cardProc{PID: pid, MB: mb, Name: strings.TrimSpace(f[2])})
	}
	return procs
}

func (realCard) Procs() ([]cardProc, bool) {
	bin, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--query-compute-apps=pid,used_memory,process_name",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil, false
	}
	return parseCardProcs(string(out)), true
}

// PaneScope reads the cgroup of the process and of the processes it
// descends from, and answers the first that is a pane scope. It reads no
// environment: a process's environment can hold another agent's tokens.
// A process that cannot be read counts as outside every pane.
func (realCard) PaneScope(pid int) string {
	for i := 0; i < 32 && pid > 1; i++ {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
		if err != nil {
			return ""
		}
		// cgroup v2: one line "0::/path/to/unit.scope".
		line := strings.TrimSpace(string(b))
		unit := line[strings.LastIndexByte(line, '/')+1:]
		if strings.HasPrefix(unit, "coppice-pane-") {
			return unit
		}
		if pid = parentOf(pid); pid == 0 {
			return ""
		}
	}
	return ""
}

// parentOf is a process's parent, 0 when it cannot be read.
func parentOf(pid int) int {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	// The parent is the second field after the last ")".
	f := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(f) < 2 {
		return 0
	}
	ppid, err := strconv.Atoi(string(f[1]))
	if err != nil {
		return 0
	}
	return ppid
}

// ModelServer reports whether the process, or one it descends from, is
// ollama. The model server's runners are its children.
func (realCard) ModelServer(pid int) bool {
	for i := 0; i < 8 && pid > 1; i++ {
		if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil && filepath.Base(exe) == "ollama" {
			return true
		}
		if pid = parentOf(pid); pid == 0 {
			return false
		}
	}
	return false
}
