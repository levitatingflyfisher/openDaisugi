package warden

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"

	"daisugi-verify/internal/pyjson"
	"daisugi-verify/internal/pystr"
	"daisugi-verify/internal/statefile"
)

// A refused command, proposed to the owner: ask.py's
// command_id, propose_command, take_approval and approve_command, and
// warden._standing_once. A standing rule's refusal writes
// proposals/<id>.json; the owner's approval writes approvals/<id>.json; the
// warden honors it once, for the same tool, cwd, session and text.

const (
	approvalsDir   = "approvals"
	commandKind    = "command"
	commandTTLSecs = 86400.0
)

var commandIDRe = regexp.MustCompile(`^cmd-[0-9a-f]{16}$`)

// CommandID is ask.command_id: the proposal id of one call, or "" when the
// call has no text to approve or a part is not text. kind is "shell" for
// every command tool (Bash, Monitor, any tool that carries a command) and
// the tool's name otherwise; the place is CommandPlace(cwd, detail). So an
// approval matches what the owner saw, whatever tool or starting folder
// runs the line again (the steward's ruling).
func CommandID(kind, cwd, sessionID, detail any) string {
	parts := make([]string, 4)
	for i, v := range []any{kind, cwd, sessionID, detail} {
		if v == nil {
			v = ""
		}
		s, ok := v.(string)
		if !ok {
			return ""
		}
		parts[i] = s
	}
	if parts[3] == "" {
		return ""
	}
	parts[1] = CommandPlace(parts[1], parts[3])
	raw, err := pystr.EncodeUTF8(strings.Join(parts, "\x00"))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "cmd-" + hex.EncodeToString(sum[:])[:16]
}

// standingOnce is warden._standing_once: a standing rule refused this call.
func (r *runner) standingOnce(p *pyjson.Object, d *decision, env *envelope, cwd string) *decision {
	// payload.get("cwd") or "", payload.get("session_id") or "".
	cwdV, sessV := p.Value("cwd"), p.Value("session_id")
	if !pyjson.Truthy(cwdV) {
		cwdV = ""
	}
	if !pyjson.Truthy(sessV) {
		sessV = ""
	}
	kind := d.ToolName
	if d.StepType == "shell" {
		kind = "shell"
	}
	pid := CommandID(kind, cwdV, sessV, d.Detail)
	c, okC := cwdV.(string)
	s, okS := sessV.(string)
	tn, _ := d.ToolName.(string)
	if pid == "" || !okC || !okS {
		return d
	}
	out := d
	if exc := catch(func() {
		if r.takeApproval(pid, tn, c, s, d.Detail) {
			r.approved = true
			defer func() { r.approved = false }()
			again := r.evaluateCall(p, env, cwd)
			again.Reason = "approved once by the owner (" + pid + "): " + again.Reason
			out = again
			return
		}
		r.proposeCommand(pid, tn, c, s, d.Detail, d.Reason)
		cp := *d
		// Approvals come only from the owner's phone tap.
		cp.Reason = d.Reason + " The owner can allow this one call with a tap on the phone: " + pid
		out = &cp
	}); exc != nil {
		return d
	}
	return out
}

// proposeCommand is ask.propose_command. A refused proposals/ takes none.
func (r *runner) proposeCommand(pid, tool, cwd, session, detail, rule string) {
	now := pyTime(time.Now())
	var pane any
	if v := r.env["COPPICE_PANE"]; v != "" {
		pane = v
	}
	body := pyjson.NewObject().
		Set("id", pid).
		Set("kind", commandKind).
		Set("scope", "once").
		Set("toolName", tool).
		Set("cwd", cwd).
		Set("sessionId", session).
		Set("pane", pane).
		Set("detail", detail).
		Set("rule", rule).
		Set("createdAt", pyjson.Float(now)).
		Set("expiresAt", pyjson.Float(now+commandTTLSecs))
	if err := r.askWrite("proposals", pid+".json", body); err != nil && writeRefusedErr(err) == nil {
		panic(osError(err, pathJoin(pathJoin(r.root, "proposals"), pid+".json")))
	}
}

// takeApproval is ask.take_approval: the approval is removed as it is read.
func (r *runner) takeApproval(pid, tool, cwd, session, detail string) bool {
	body, _, _ := r.askRead([]string{approvalsDir}, pid+".json")
	if body == nil {
		return false
	}
	r.askDrop(approvalsDir, pid+".json")
	return approvalMatches(body, pid, tool, cwd, session, detail, pyTime(time.Now()))
}

func approvalMatches(body *pyjson.Object, pid, tool, cwd, session, detail string, now float64) bool {
	str := func(k string) (string, bool) {
		s, ok := body.Value(k).(string)
		return s, ok
	}
	// The id holds the kind and the place; the card's tool and folder are
	// what the first call had.
	for k, want := range map[string]string{"id": pid, "kind": commandKind,
		"sessionId": session, "detail": detail} {
		if got, ok := str(k); !ok || got != want {
			return false
		}
	}
	exp, ok := pyFloatOf(body.Value("expiresAt"))
	if _, isBool := body.Value("expiresAt").(bool); isBool {
		return false
	}
	return ok && exp > now
}

// ApproveCommand is ask.approve_command: "" once the approval is written,
// else the sentence that says why not.
func ApproveCommand(root, pid, by string) (string, error) {
	if !commandIDRe.MatchString(pid) {
		return pyjson.Repr(pid) + " is not a command proposal id (cmd- and 16 hex digits)", nil
	}
	root = pathStr(root)
	fd, why := statefile.Probe(root, []string{"proposals"}, pid+".json", -1)
	if fd < 0 {
		if why != "" {
			return "the warden refuses its proposals folder", nil
		}
		return "no proposal " + pid + ". Run: daisugi warden proposals", nil
	}
	body, _ := askLoad(fd)
	now := pyTime(time.Now())
	if body == nil {
		return "no proposal " + pid + ". Run: daisugi warden proposals", nil
	}
	if k, _ := body.Value("kind").(string); k != commandKind {
		return pid + " is not a command proposal", nil
	}
	if id, _ := body.Value("id").(string); id != pid {
		return pid + " is not a command proposal", nil
	}
	exp, ok := pyFloatOf(body.Value("expiresAt"))
	if _, isBool := body.Value("expiresAt").(bool); isBool || !ok || exp <= now {
		return "proposal " + pid + " has expired. Run the command again to propose it again.", nil
	}
	out := pyjson.NewObject()
	for _, k := range body.Keys() {
		out.Set(k, body.Value(k))
	}
	out.Set("approvedAt", pyjson.Float(now)).Set("approvedBy", by)
	if _, err := statefile.WriteFile(root, []string{approvalsDir}, pid+".json", pyjson.Dumps(out, true), true); err != nil {
		return "", err
	}
	if _, err := statefile.UnlinkFile(root, []string{"proposals"}, pid+".json"); err != nil && writeRefusedErr(err) == nil {
		return "", err
	}
	return "", nil
}

// CommandPlace is ask.command_place: the folder a line runs in, for its
// id. A line whose first step is cd to an absolute path, then &&, runs
// there whatever folder it starts from. Any other line, or a path with
// anything the shell would expand, keeps cwd.
func CommandPlace(cwd, line string) string {
	rest := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(rest, "cd") || len(rest) < 3 || (rest[2] != ' ' && rest[2] != '\t') {
		return cwd
	}
	rest = strings.TrimLeft(rest[2:], " \t")
	var path string
	switch {
	case strings.HasPrefix(rest, "'"):
		end := strings.IndexByte(rest[1:], '\'')
		if end < 0 {
			return cwd
		}
		path, rest = rest[1:1+end], rest[2+end:]
	case strings.HasPrefix(rest, "\""):
		end := strings.IndexByte(rest[1:], '"')
		if end < 0 {
			return cwd
		}
		path, rest = rest[1:1+end], rest[2+end:]
		if strings.ContainsAny(path, "$`\\!") {
			return cwd
		}
	default:
		end := strings.IndexAny(rest, " \t;&|<>()")
		if end < 0 {
			return cwd
		}
		path, rest = rest[:end], rest[end:]
		if strings.ContainsAny(path, "$`\\'\"*?[]{}~!") {
			return cwd
		}
	}
	if !strings.HasPrefix(path, "/") {
		return cwd
	}
	rest = strings.TrimLeft(rest, " \t")
	if !strings.HasPrefix(rest, "&&") || strings.HasPrefix(rest, "&&&") {
		return cwd
	}
	return path
}
