package tui

import (
	"strings"
	"testing"
)

// trustDetail is the detail the server puts on a pane that shows Claude's
// folder trust screen.
const trustDetail = "asks to trust this folder (rule=coppice_first_run_trust region=whole_recent)"

func TestATrustRowSaysItAsksToTrustTheFolder(t *testing.T) {
	rows := RowsFrom([]map[string]any{{
		"id": "w1:p1", "label": "claude-new", "state": "blocked", "source": "manifest", "detail": trustDetail,
	}}, 0)
	if !rows[0].Trust || rows[0].Line != TrustLine {
		t.Fatalf("row = %+v, want Trust and the trust line", rows[0])
	}
}

func trustFloor(t *testing.T, sock *answerSocket) *floor {
	t.Helper()
	m := &Model{
		Rows:    []Row{{ID: "w1:p1", Label: "claude-new", State: "blocked", Trust: true, Line: TrustLine}},
		NeedYou: 1,
	}
	m.SelectConversation("w1:p1")
	f := testFloor(m, 100)
	f.o.Socket = sock.path
	return f
}

func TestInlineTrustCardAllowsWithCtrlYAndDeniesWithCtrlN(t *testing.T) {
	sock := newAnswerSocket(t, never)
	f := trustFloor(t, sock)
	lines := stripSGR(strings.Join(Render(f.m, 100, 16), "\n"))
	if !strings.Contains(lines, "TRUST WORKSPACE") {
		t.Fatalf("inline trust card missing:\n%s", lines)
	}
	// ctrl-y trusts the folder.
	press(t, f, "\x19")
	reqs := sock.requests()
	if len(reqs) < 1 || reqs[0]["cmd"] != "pane.trust" || reqs[0]["pane"] != "w1:p1" || reqs[0]["trust"] != true {
		t.Fatalf("requests = %v, want pane.trust true", reqs)
	}

	// ctrl-n declines.
	sock2 := newAnswerSocket(t, never)
	f2 := trustFloor(t, sock2)
	press(t, f2, "\x0e")
	reqs2 := sock2.requests()
	if len(reqs2) < 1 || reqs2[0]["cmd"] != "pane.trust" || reqs2[0]["trust"] != false {
		t.Fatalf("requests = %v, want pane.trust false", reqs2)
	}
}
