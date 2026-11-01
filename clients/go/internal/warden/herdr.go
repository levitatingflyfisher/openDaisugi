package warden

import (
	"bufio"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"daisugi-verify/internal/datahome"
	"daisugi-verify/internal/lazyre"
	"daisugi-verify/internal/pyjson"
)

var herdrPaneID = lazyre.New(`^[A-Za-z0-9._:-]{1,128}$`)

var herdrState = map[string]string{"working": "working", "blocked": "blocked", "idle": "idle", "done": "idle"}

// sendHerdrReport is _state_report._send_herdr_report: the herdr CLI,
// started with the warden's environment and killed at the deadline.
func (r *runner) sendHerdrReport(pane string, ev *pyjson.Object, deadline time.Time) {
	if strings.HasPrefix(pane, "-") || !herdrPaneID().MatchString(pane) {
		return
	}
	state, _ := ev.Value("state").(string)
	mapped, ok := herdrState[state]
	if !ok {
		return
	}
	bin := r.which("herdr")
	if bin == "" {
		return
	}
	// The pane id first and no "--": herdr 0.9.1 refuses "--" (exit 2).
	// A pane id that starts with "-" was refused above.
	cmd := exec.Command(bin, "pane", "report-agent", pane, "--source", "daisugi", "--agent", pyStrOr(ev.Value("harness")),
		"--state", mapped)
	cmd.Env = r.environ()
	cmd.Stdin = os.Stdin
	inGroup(cmd)
	if cmd.Start() != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	remaining := time.Until(deadline)
	if remaining < time.Millisecond {
		remaining = time.Millisecond
	}
	select {
	case <-done:
	case <-time.After(remaining):
		_ = killGroup(cmd)
		select {
		case <-done:
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// which is shutil.which(name, path=PATH of the warden's environment).
func (r *runner) which(name string) string {
	path, ok := r.env["PATH"]
	if !ok {
		// os.confstr("CS_PATH") on glibc.
		path = "/bin:/usr/bin"
	}
	if path == "" {
		return ""
	}
	seen := map[string]bool{}
	for _, dir := range strings.Split(path, ":") {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		// os.path.join(dir, name).
		p := dir + "/" + name
		switch {
		case dir == "":
			p = name
		case strings.HasSuffix(dir, "/"):
			p = dir + name
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		if syscall.Access(p, 1) == nil {
			return p
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// A fenced hook's herdr report, through the resident warden
// ---------------------------------------------------------------------------
//
// Inside `daisugi fence` the Landlock ruleset keeps herdr's socket out of
// reach, so a fenced hook cannot run the herdr CLI itself. It asks the
// resident warden, which runs outside the fence, with one narrow request:
// {"v": 1, "herdr_report": {"pane": P, "agent": A, "state": S}}. No argv and
// no command text: the warden runs only `herdr pane report-agent P --source
// daisugi --agent A --state S`, and only when P is the herdr pane the
// caller's fence run started in (fenceruns.BoundHerdrPane).

// HerdrReportKey names a herdr report request.
const HerdrReportKey = "herdr_report"

// herdrReportAgents are the agents a herdr report may name: the harness
// names the warden reports (harnessByFmt).
var herdrReportAgents = set("claude-code", "codex", "hermes", "openclaw", "pi")

// herdrReportStates are the states herdr's CLI takes.
var herdrReportStates = set("working", "blocked", "idle")

// The refusals, word for word as _state_report.py has them.
const (
	HerdrReportBad = "the resident warden takes a herdr report only as {pane, agent, state}, with a plain " +
		"pane id, a known agent and a state of working, blocked or idle, so it refuses this one"
	HerdrReportUnbound = "the resident warden sends a herdr report only to the herdr pane the caller's fence " +
		"run started in, so it refuses this one"
)

// fencedReportBudget is how long a fenced hook waits for the resident
// warden's reply: the round trip and the warden's own herdr call (0.2 s).
const fencedReportBudget = time.Second

// HerdrReportRequest is the request line decoded, when it is a JSON object
// that names herdr_report; nil for any other line, which goes to the
// warden's own request path.
func HerdrReportRequest(line []byte) *pyjson.Object {
	text, ok := requestText(line)
	if !ok {
		return nil
	}
	v, err := pyjson.LoadsPy(text, requestDepth)
	if err != nil {
		return nil
	}
	o, isObj := v.(*pyjson.Object)
	if !isObj {
		return nil
	}
	if _, has := o.Get(HerdrReportKey); !has {
		return nil
	}
	return o
}

// herdrReportFields is _herdr_report_fields: pane, agent and state when
// body is exactly a herdr report request.
func herdrReportFields(body *pyjson.Object) (pane, agent, state string, ok bool) {
	keys := body.Keys()
	if len(keys) != 2 {
		return "", "", "", false
	}
	if _, has := body.Get("v"); !has {
		return "", "", "", false
	}
	if n, isInt := body.Value("v").(pyjson.Int); !isInt || n.Text != "1" {
		return "", "", "", false
	}
	inner, isObj := body.Value(HerdrReportKey).(*pyjson.Object)
	if !isObj || len(inner.Keys()) != 3 {
		return "", "", "", false
	}
	pane, ok1 := inner.Value("pane").(string)
	agent, ok2 := inner.Value("agent").(string)
	state, ok3 := inner.Value("state").(string)
	if !ok1 || !ok2 || !ok3 {
		return "", "", "", false
	}
	if strings.HasPrefix(pane, "-") || !herdrPaneID().MatchString(pane) ||
		!herdrReportAgents[agent] || !herdrReportStates[state] {
		return "", "", "", false
	}
	return pane, agent, state, true
}

// ResidentHerdrReport is resident_herdr_report: the resident warden's
// answer to a herdr report request. boundPane is the herdr pane of the
// caller's fence run, never a value from the request; environ is the
// server's pane-free environment (PATH for herdr).
func ResidentHerdrReport(body *pyjson.Object, boundPane string, environ []string) (stdout, stderr string, exit int) {
	pane, agent, state, ok := herdrReportFields(body)
	if !ok {
		return "", "daisugi herdr report: " + HerdrReportBad, 1
	}
	if boundPane == "" || pane != boundPane {
		return "", "daisugi herdr report: " + HerdrReportUnbound, 1
	}
	env := map[string]string{}
	for _, kv := range PaneFreeEnviron(environ) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	r := &runner{env: env}
	r.sendHerdrReport(pane, pyjson.NewObject().Set("harness", agent).Set("state", state),
		time.Now().Add(200*time.Millisecond))
	return "", "", 0
}

// sendHerdrViaResident is _send_herdr_via_resident: a fenced hook's herdr
// report, as a request to the resident warden on <data dir>/warden/
// warden.sock. Never herdr itself: its socket is outside the fence.
func (r *runner) sendHerdrViaResident(pane string, ev *pyjson.Object) {
	state, _ := ev.Value("state").(string)
	mapped, ok := herdrState[state]
	agent, _ := ev.Value("harness").(string)
	if !ok || !herdrReportAgents[agent] || strings.HasPrefix(pane, "-") || !herdrPaneID().MatchString(pane) {
		return
	}
	home := r.env["HOME"]
	root := datahome.Dir(func(k string) string { return r.env[k] }, home, datahome.Exists) + "/warden"
	sock := root + "/warden.sock"
	if !residentSocketOK(sock) {
		return
	}
	inner := pyjson.NewObject().Set("pane", pane).Set("agent", agent).Set("state", mapped)
	line := pyjson.Dumps(pyjson.NewObject().Set("v", 1).Set(HerdrReportKey, inner), true) + "\n"
	c, err := net.DialTimeout("unix", sock, fencedReportBudget)
	if err != nil {
		return
	}
	defer c.Close()
	if !PeerIsRecorded(c, root) {
		return
	}
	_ = c.SetDeadline(time.Now().Add(fencedReportBudget))
	if _, err := c.Write([]byte(line)); err != nil {
		return
	}
	// The reply says the warden took it; it changes nothing here.
	_, _ = bufio.NewReader(c).ReadString('\n')
}
