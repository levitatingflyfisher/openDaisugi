package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/opendaisugi/coppice/internal/layout"
	"github.com/opendaisugi/coppice/internal/proto"
)

// The early warning and the order of loss (the brief's part C, and board
// 0083). oomd acts when the user's app.slice has been stalled on memory
// for half of the time, for 20 s; on 10 November 2026 that took the whole
// floor. The server reads the same figure, warns well below oomd's limit,
// and above a second level sheds one thing at a time in the owner's
// order, so one shortage never takes everyone.

// shedPane is one live pane in a scope of its own, as the shedding sees it.
type shedPane struct {
	id, label string
	working   bool
	// curMB is the scope's memory now; highMB its MemoryHigh, 0 for none.
	curMB, highMB int
	cgroup        string
}

// shedJob is one heavy job: a scope that is not a pane's, with a process
// that descends from a pane.
type shedJob struct {
	cgroup  string
	pane    string
	created time.Time
	curMB   int
	// claimed is a job run through `daisugi allotment run`, which holds a
	// memory claim the ledger granted and runs capped at it.
	claimed bool
}

// claimedJobScope reports whether a job scope's unit name is the one
// `daisugi allotment run` gives it: "allotment-<holder>-<pid>.scope".
func claimedJobScope(unit string) bool {
	return strings.HasPrefix(unit, "allotment-") && strings.HasSuffix(unit, ".scope")
}

// shedVictim is what the floor ends next. kind is "job", "over" (a pane
// over its own cap) or "pane".
type shedVictim struct {
	kind, cgroup, pane, label string
	mb                        int
}

// pickVictim is the order of loss, first to last:
//
//  1. a heavy job in its own scope, the newest first, never its pane;
//  2. the pane that is over its own cap, the one furthest over first;
//  3. a whole pane: one whose label is not in order before any that is,
//     then by its place in order; in one place an idle pane before a
//     working one, then the larger first.
//
// It names nothing but a job scope or a pane scope, so the server and
// every other unit of the machine can never be chosen.
func pickVictim(jobs []shedJob, panes []shedPane, order []string) (shedVictim, bool) {
	// The newest job of one kind: claimed or not.
	newest := func(claimed bool) (shedJob, bool) {
		var j shedJob
		found := false
		for _, o := range jobs {
			if o.claimed == claimed && (!found || o.created.After(j.created)) {
				j, found = o, true
			}
		}
		return j, found
	}
	// Jobs nobody claimed for go first: they are cheap to redo and the
	// ledger never counted them.
	if j, ok := newest(false); ok {
		return shedVictim{kind: "job", cgroup: j.cgroup, pane: j.pane, mb: j.curMB}, true
	}
	var over *shedPane
	for i := range panes {
		p := &panes[i]
		if p.highMB > 0 && p.curMB >= p.highMB && (over == nil || p.curMB-p.highMB > over.curMB-over.highMB) {
			over = p
		}
	}
	if over != nil {
		return shedVictim{kind: "over", cgroup: over.cgroup, pane: over.id, label: over.label, mb: over.curMB}, true
	}
	// A claimed job kept to its grant, so it goes after a pane over its
	// own cap, and still before any whole pane.
	if j, ok := newest(true); ok {
		return shedVictim{kind: "job", cgroup: j.cgroup, pane: j.pane, mb: j.curMB}, true
	}
	if len(panes) == 0 {
		return shedVictim{}, false
	}
	place := map[string]int{}
	for i, l := range order {
		if _, ok := place[l]; !ok {
			place[l] = i
		}
	}
	rank := func(p shedPane) int {
		if i, ok := place[p.label]; ok {
			return i
		}
		return -1
	}
	sorted := append([]shedPane(nil), panes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		if a.working != b.working {
			return !a.working
		}
		return a.curMB > b.curMB
	})
	p := sorted[0]
	return shedVictim{kind: "pane", cgroup: p.cgroup, pane: p.id, label: p.label, mb: p.curMB}, true
}

// memWorld is the machine as the pressure watch reads it and acts on it.
// A test gives a fake one.
type memWorld interface {
	// Pressure is the per cent of the last ten seconds in which every
	// task of the user's app.slice was stalled on memory.
	Pressure() (float64, bool)
	// PaneCgroup is the cgroup directory of the pane whose process is
	// pid, when that process is in the scope named unit and nowhere else.
	PaneCgroup(pid int, unit string) (string, bool)
	// MemMB is a cgroup's memory now and its MemoryHigh (0 for none).
	MemMB(cgroup string) (cur, high int)
	// Jobs is the job scopes: each scope that is no pane's and holds a
	// process that descends from one of panePids.
	Jobs(panePids map[int]string, paneCgroups map[string]bool) []shedJob
	// Kill ends every process of a cgroup.
	Kill(cgroup string) error
	// PaneScopes is the cgroup directory of every pane scope whose unit
	// name starts with prefix, by unit name.
	PaneScopes(prefix string) map[string]string
	// AvailableMB is the machine's MemAvailable.
	AvailableMB() (int, bool)
}

// pressureFields is the pressure watch's state on the Server.
type pressureFields struct {
	// world is the machine. Nil means the real one.
	world memWorld
	// memHeld is true from a warning until the pressure has stayed low:
	// no heavy job is granted while it is set.
	memHeld atomic.Bool
}

// MemoryHeld reports whether memory pressure is over the warning level.
// The allotment grants no memory while it is.
func (s *Server) MemoryHeld() bool { return s.memHeld.Load() }

func (s *Server) memWorldOr() memWorld {
	if s.world != nil {
		return s.world
	}
	return procWorld{}
}

// shedPanes is every live pane that has a scope of its own.
func (s *Server) shedPanes(w memWorld) (panes []shedPane, pids map[int]string, cgroups map[string]bool) {
	pids, cgroups = map[int]string{}, map[string]bool{}
	s.liveMu.RLock()
	live := make([]*LivePane, 0, len(s.live))
	for _, lp := range s.live {
		live = append(live, lp)
	}
	s.liveMu.RUnlock()
	for _, lp := range live {
		if lp.scope == "" || lp.PTY == nil || lp.ptyGone() {
			continue
		}
		pid := lp.PTY.Pid()
		cg, ok := w.PaneCgroup(pid, lp.scope)
		if !ok {
			continue
		}
		id := lp.Info.ID
		cur, high := w.MemMB(cg)
		ev, _ := s.states.Current(id)
		panes = append(panes, shedPane{id: id, label: cleanLabel(s.labelOf(id)),
			working: ev.State == proto.StateWorking, curMB: cur, highMB: high, cgroup: cg})
		pids[pid] = id
		cgroups[cg] = true
	}
	sort.Slice(panes, func(i, j int) bool { return paneNumber(panes[i].id) < paneNumber(panes[j].id) })
	return panes, pids, cgroups
}

// StartPressureWatch runs the early warning until the server closes. It
// does nothing when the warning level is zero.
func (s *Server) StartPressureWatch() {
	m := s.cfg.Memory
	if m.WarnPressure <= 0 {
		return
	}
	go func() {
		var lowSince, lastShed, highSince time.Time
		for {
			select {
			case <-s.talkStop:
				return
			case <-time.After(s.waits.pressPollOr()):
			}
			w := s.memWorldOr()
			full, ok := w.Pressure()
			if !ok {
				continue
			}
			now := time.Now()
			if full >= float64(m.WarnPressure) {
				lowSince = time.Time{}
				if !s.memHeld.Swap(true) {
					s.Note(s.warnLine(w, full), "")
				}
			} else if s.memHeld.Load() {
				if lowSince.IsZero() {
					lowSince = now
				}
				if now.Sub(lowSince) >= s.waits.clearOr() {
					s.memHeld.Store(false)
					s.Note(fmt.Sprintf("Memory pressure is back to %.0f %%. Heavy jobs are granted again.", full), "")
				}
			}
			// Shedding ends work, so it waits for a real shortage: the
			// pressure held at the shed level for shedHold, and memory
			// truly short. On 11 November one ten-second reading shed a
			// test suite three times with 28 GB free.
			if m.ShedPressure <= 0 || full < float64(m.ShedPressure) {
				highSince = time.Time{}
				continue
			}
			if highSince.IsZero() {
				highSince = now
			}
			if now.Sub(highSince) < s.waits.shedHoldOr() || now.Sub(lastShed) < s.waits.shedEveryOr() {
				continue
			}
			if avail, ok := w.AvailableMB(); ok && m.ShedBelowMB > 0 && avail >= m.ShedBelowMB {
				continue
			}
			if s.shedOne(w, full) {
				lastShed = now
			}
		}
	}()
}

// warnLine is the one line of a warning. It names the largest pane.
func (s *Server) warnLine(w memWorld, full float64) string {
	panes, _, _ := s.shedPanes(w)
	line := fmt.Sprintf("Memory pressure is %.0f %% (oomd acts at 50). No heavy job is granted until it falls.", full)
	var top *shedPane
	for i := range panes {
		if top == nil || panes[i].curMB > top.curMB {
			top = &panes[i]
		}
	}
	if top != nil {
		line += fmt.Sprintf(" The largest pane is %s with %d MB.", top.label, top.curMB)
	}
	return line
}

// shedOne ends the next thing in the order of loss and says so in one
// line. It is false when there was nothing to end.
func (s *Server) shedOne(w memWorld, full float64) bool {
	panes, pids, cgroups := s.shedPanes(w)
	v, ok := pickVictim(w.Jobs(pids, cgroups), panes, s.cfg.Memory.ShedOrder)
	if !ok {
		return false
	}
	// What the floor read, for the log and the pane: the notes live only
	// in memory, so without this line a shed cannot be checked afterwards.
	avail := "MemAvailable unknown"
	if mb, ok := w.AvailableMB(); ok {
		avail = fmt.Sprintf("MemAvailable %d MB", mb)
	}
	read := fmt.Sprintf("pressure %.0f %%, %s", full, avail)
	switch v.kind {
	case "job":
		s.Note(fmt.Sprintf("Memory pressure is %.0f %%. The floor ended a heavy job of %s (%d MB, %s). Its pane lives.",
			full, s.labelOf(v.pane), v.mb, filepath.Base(v.cgroup)), v.pane)
		log.Printf("memory guard: ended a heavy job of %s (%d MB, %s): %s",
			s.labelOf(v.pane), v.mb, filepath.Base(v.cgroup), read)
		freeText := "free memory was unknown"
		if mb, ok := w.AvailableMB(); ok {
			freeText = fmt.Sprintf("%d MB was free", mb)
		}
		// The pane hears it too, through its queue.
		_, _ = s.submitPrompt(v.pane, fmt.Sprintf(
			"coppice: the box was short of memory (memory pressure was %.0f %% and %s), so the floor ended your heavy job %s (%d MB). Nothing else of yours was touched. Start it again when the pressure is down, in its own capped scope.",
			full, freeText, filepath.Base(v.cgroup), v.mb), "coppice", nil)
	case "over":
		// It is over its own cap: the kill counts against it, as a kill
		// by the kernel would.
		s.Note(fmt.Sprintf("Memory pressure is %.0f %%. %s is over its own cap with %d MB, so the floor ended it.", full, v.label, v.mb), v.pane)
		log.Printf("memory guard: ended %s, over its own cap (%d MB): %s", v.label, v.mb, read)
	default:
		if lp, ok := s.Live(v.pane); ok {
			lp.shed.Store(true)
		}
		s.Note(fmt.Sprintf("Memory pressure is %.0f %%. The floor ended %s (%d MB), the next pane in the order of loss.", full, v.label, v.mb), v.pane)
		log.Printf("memory guard: ended %s (%d MB), the next pane in the order of loss: %s", v.label, v.mb, read)
	}
	if err := w.Kill(v.cgroup); err != nil {
		s.Note(fmt.Sprintf("The floor could not end %s: %v", filepath.Base(v.cgroup), err), v.pane)
		return false
	}
	return true
}

// shedEnded brings back a pane the floor ended to free memory. The kill
// is not counted against the pane: it was next in the order, not at
// fault. It comes back once the pressure has fallen.
func (s *Server) shedEnded(id string) {
	rec, ok := s.tree.Pane(id)
	if !ok || !rec.Closed || rec.EndedBy != layout.EndedByShed {
		return
	}
	label := s.labelOf(id)
	if !s.cfg.Recover.Auto {
		s.Note(fmt.Sprintf("%s was ended to free memory. Bring it back with: coppice pane resume %s", label, id), id)
		return
	}
	at := s.clock()
	go func() {
		select {
		case <-s.talkStop:
			return
		case <-time.After(s.waits.delayOr()):
		}
		for s.MemoryHeld() {
			select {
			case <-s.talkStop:
				return
			case <-time.After(s.waits.pollOr()):
			}
		}
		if !s.waitForMemory(1) {
			return
		}
		s.bringBack(id, fmt.Sprintf(
			"coppice: the box was short of memory at %s and the floor ended this pane, the next in the owner's order of loss. It came back by itself. Your start-up text is a replay: do not act on it. Run git status first, then go on from your last real task.",
			at.Format("15:04")))
	}()
}

// procWorld is the real machine: the kernel's pressure and cgroup files.
type procWorld struct{}

const cgroupRoot = "/sys/fs/cgroup"

// cgroupOf is the cgroup path of pid, from the root of the hierarchy.
func cgroupOf(pid int) (string, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "0::"); ok && rest != "" {
			return rest, true
		}
	}
	return "", false
}

// appRoot is the cgroup directory of the user's app.slice, when there is
// one on this machine.
func appRoot() (string, bool) {
	own, _ := cgroupOf(os.Getpid())
	root := appRootFor(own, os.Getuid())
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return "", false
	}
	return root, true
}

// appRootFor is the cgroup directory of the app.slice of user uid's
// systemd manager. That is where systemd-run --user puts every scope,
// whatever cgroup the caller is in: a server started by its unit is under
// app.slice itself, and one started from a login shell is in a session
// scope outside the user manager. own is the caller's cgroup path; when
// it names a user manager, that manager is used.
//
// The first rule looked for app.slice inside own. In the proof runs of
// 10 November 2026 the server ran from a login shell, found no app.slice,
// and so swept nothing: the panes of a killed server ran on.
func appRootFor(own string, uid int) string {
	const service = ".service"
	if i := strings.Index(own, "/user@"); i >= 0 {
		if j := strings.Index(own[i:], service); j >= 0 {
			return filepath.Join(cgroupRoot, own[:i+j+len(service)], "app.slice")
		}
	}
	u := strconv.Itoa(uid)
	return filepath.Join(cgroupRoot, "user.slice", "user-"+u+".slice", "user@"+u+".service", "app.slice")
}

// parsePressureFull reads the "full avg10" of a pressure file.
func parsePressureFull(text string) (float64, bool) {
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "full" {
			continue
		}
		v, ok := strings.CutPrefix(f[1], "avg10=")
		if !ok {
			return 0, false
		}
		n, err := strconv.ParseFloat(v, 64)
		return n, err == nil
	}
	return 0, false
}

func (procWorld) Pressure() (float64, bool) {
	path := "/proc/pressure/memory"
	if root, ok := appRoot(); ok {
		path = filepath.Join(root, "memory.pressure")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	return parsePressureFull(string(b))
}

func (procWorld) AvailableMB() (int, bool) { return procMemAvailableMB() }

func (procWorld) PaneCgroup(pid int, unit string) (string, bool) {
	cg, ok := cgroupOf(pid)
	if !ok || filepath.Base(cg) != unit {
		return "", false
	}
	return filepath.Join(cgroupRoot, cg), true
}

// readMB reads one number of bytes from a cgroup file, in MB. "max" and
// an unreadable file are 0.
func readMB(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return int(n >> 20)
}

func (procWorld) MemMB(cgroup string) (cur, high int) {
	return readMB(filepath.Join(cgroup, "memory.current")), readMB(filepath.Join(cgroup, "memory.high"))
}

// parentPid is the parent of pid, from /proc/<pid>/stat.
func parentPid(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	// The command name is in brackets and may hold spaces.
	i := strings.LastIndexByte(string(b), ')')
	f := strings.Fields(string(b[i+1:]))
	if i < 0 || len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}

func (procWorld) Jobs(panePids map[int]string, paneCgroups map[string]bool) []shedJob {
	root, ok := appRoot()
	if !ok {
		return nil
	}
	own, _ := cgroupOf(os.Getpid())
	ownDir := filepath.Join(cgroupRoot, own)
	var jobs []shedJob
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if strings.HasSuffix(e.Name(), ".slice") && depth < 4 {
				walk(path, depth+1)
				continue
			}
			if !strings.HasSuffix(e.Name(), ".scope") || paneCgroups[path] || path == ownDir {
				continue
			}
			b, err := os.ReadFile(filepath.Join(path, "cgroup.procs"))
			if err != nil {
				continue
			}
			owner := ""
			for _, f := range strings.Fields(string(b)) {
				pid, _ := strconv.Atoi(f)
				for hop := 0; pid > 1 && hop < 32 && owner == ""; hop++ {
					if id, ok := panePids[pid]; ok {
						owner = id
					}
					pid = parentPid(pid)
				}
				if owner != "" {
					break
				}
			}
			if owner == "" {
				continue
			}
			j := shedJob{cgroup: path, pane: owner, curMB: readMB(filepath.Join(path, "memory.current")),
				claimed: claimedJobScope(e.Name())}
			if fi, err := e.Info(); err == nil {
				j.created = fi.ModTime()
			}
			jobs = append(jobs, j)
		}
	}
	walk(root, 0)
	return jobs
}

func (procWorld) PaneScopes(prefix string) map[string]string {
	out := map[string]string{}
	root, ok := appRoot()
	if !ok || prefix == "" {
		return out
	}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			switch {
			case strings.HasSuffix(name, ".slice") && depth < 4:
				walk(filepath.Join(dir, name), depth+1)
			case strings.HasSuffix(name, ".scope") && strings.HasPrefix(name, prefix):
				out[name] = filepath.Join(dir, name)
			}
		}
	}
	walk(root, 0)
	return out
}

func (procWorld) Kill(cgroup string) error {
	if !strings.HasSuffix(cgroup, ".scope") {
		return fmt.Errorf("%s is not a scope. The floor ends only a job scope or a pane scope.", cgroup)
	}
	return os.WriteFile(filepath.Join(cgroup, "cgroup.kill"), []byte("1"), 0o200)
}
