package server

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/opendaisugi/coppice/internal/proto"
)

// A refused call the warden proposed reaches the owner as a
// card (warden.pending). The owner's ruling (O35): approvals
// come only from the owner's phone tap. The server writes the approval in
// its own process, for its own phone server's connection only; every
// other connection, and `coppice agent allow PANE cmd-...`, is refused,
// and no daisugi command is run.

const testProposalID = "cmd-0123456789abcdef"

// phoneFacts are the kernel facts of the phone server's connection: the
// server's own process.
var phoneFacts = &peerFacts{checked: true, self: true}

// wardenProposalServer is a test server whose warden root holds one live
// command proposal for pane w1:p1, and whose daisugi is a script that logs
// its words, so a test sees that none ran.
func wardenProposalServer(t *testing.T) (*Server, string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "daisugi")
	log := filepath.Join(t.TempDir(), "daisugi.log")
	body := "#!/bin/sh\necho \"$@\" >> " + log + "\nexit 0\n"
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COPPICE_DAISUGI_BIN", bin)
	s := newTestServer(t)
	root := filepath.Join(t.TempDir(), "warden")
	if err := os.MkdirAll(filepath.Join(root, "proposals"), 0o700); err != nil {
		t.Fatal(err)
	}
	exp := float64(time.Now().Add(time.Hour).Unix())
	prop := `{"id": "` + testProposalID + `", "kind": "command", "scope": "once", "toolName": "Bash", ` +
		`"cwd": "/work", "sessionId": "s1", "pane": "w1:p1", "detail": "cat .env", ` +
		`"rule": "this is a secret file.", "createdAt": 1.0, "expiresAt": ` + strconv.FormatFloat(exp, 'f', 1, 64) + `}`
	if err := os.WriteFile(filepath.Join(root, "proposals", testProposalID+".json"), []byte(prop), 0o600); err != nil {
		t.Fatal(err)
	}
	s.cfg.WardenRoot = root
	return s, log
}

func approvalWritten(t *testing.T, s *Server) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(s.cfg.WardenRoot, "approvals", testProposalID+".json"))
	return err == nil
}

func deniedWith(r proto.Response, words string) bool {
	return !r.OK && r.Error != nil && strings.Contains(r.Error.Message, words)
}

func TestWardenPendingShowsTheRefusedCall(t *testing.T) {
	s, _ := wardenProposalServer(t)
	cards := result(t, roundTrip(t, s, `{"id":"l","cmd":"warden.pending"}`)[0])["proposals"].([]any)
	if len(cards) != 1 {
		t.Fatalf("cards: %v", cards)
	}
	c := cards[0].(map[string]any)
	if c["id"] != testProposalID || c["detail"] != "cat .env" || c["pane"] != "w1:p1" || c["rule"] != "this is a secret file." {
		t.Fatalf("card: %v", c)
	}
}

func TestThePhonesTapWritesTheApprovalInTheServer(t *testing.T) {
	s, log := wardenProposalServer(t)
	res := result(t, roundTripFacts(t, s, phoneFacts, `{"id":"a","cmd":"warden.approve","proposal":"`+testProposalID+`"}`)[0])
	if res["approved"] != true {
		t.Fatalf("result: %v", res)
	}
	if !approvalWritten(t, s) {
		t.Fatal("the phone's tap wrote no approval")
	}
	if got, _ := os.ReadFile(log); len(got) != 0 {
		t.Fatalf("a daisugi command ran: %q", got)
	}
}

func TestNoOtherConnectionApproves(t *testing.T) {
	for name, f := range map[string]*peerFacts{
		"a terminal (the operator's coppice)": {checked: true},
		"a pane":                              {checked: true, pane: true, paneID: "w1:p1"},
		"an unknown peer":                     {checked: true, unknown: true},
		"no kernel facts":                     nil,
	} {
		s, _ := wardenProposalServer(t)
		r := roundTripFacts(t, s, f, `{"id":"a","cmd":"warden.approve","proposal":"`+testProposalID+`"}`)[0]
		if !deniedWith(r, "only from the owner's phone") && !deniedWith(r, WardenProposalRefusal) {
			t.Errorf("%s: %+v", name, r)
		}
		if approvalWritten(t, s) {
			t.Errorf("%s wrote an approval", name)
		}
	}
}

func TestAgentAllowRefusesAProposalForEveryCaller(t *testing.T) {
	s, log := wardenProposalServer(t)
	r := roundTripFacts(t, s, &peerFacts{checked: true},
		`{"id":"a","cmd":"agent.allow","pane":"w1:p1","ask":"`+testProposalID+`"}`)[0]
	if !deniedWith(r, "only from the owner's phone") {
		t.Fatalf("agent.allow cmd-: %+v", r)
	}
	if approvalWritten(t, s) {
		t.Fatal("agent.allow wrote an approval")
	}
	if got, _ := os.ReadFile(log); len(got) != 0 {
		t.Fatalf("a daisugi command ran: %q", got)
	}
}

func TestApproveCommandChecksTheProposal(t *testing.T) {
	s, _ := wardenProposalServer(t)
	if err := s.approveCommand("cmd-ffffffffffffffff"); err == nil || !strings.Contains(err.Error(), "no proposal") {
		t.Fatalf("missing: %v", err)
	}
	if err := s.approveCommand(testProposalID); err != nil {
		t.Fatal(err)
	}
	if !approvalWritten(t, s) {
		t.Fatal("no approval")
	}
}

func TestAPaneCannotListOrApproveARefusedCall(t *testing.T) {
	for _, verb := range []string{"warden.pending", "warden.approve"} {
		if operatorVerbs[verb] != WardenProposalRefusal {
			t.Errorf("%s is not an operator verb", verb)
		}
	}
}
