package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"daisugi-verify/wardenapprove"

	"github.com/opendaisugi/coppice/internal/proto"
	"github.com/opendaisugi/coppice/internal/wardenfs"
)

// A standing rule of the warden refuses a call in every mode, and writes
// the call as a proposal under the warden root:
// proposals/cmd-<16 hex>.json holds the exact command, the tool, the cwd,
// the session, the pane and the rule. The owner allows that one call once.
//
// The owner's ruling (O35): approvals come only from the
// owner's phone tap. The phone's card sends warden.approve through the
// phone server, which runs in this process: the kernel names the peer of
// that connection as this process (facts.self), and the web layer took the
// owner's bearer token before it (web/api.go). Only then does the server
// write the approval, in its own process (daisugi-verify/wardenapprove),
// the one way the warden reads it. Every other connection is refused, and
// so is `coppice agent allow PANE cmd-...`; the typed `daisugi warden
// approve` refuses every caller too.

// PhoneOnlyApproval is what every other route to an approval answers.
const PhoneOnlyApproval = "a refused call is allowed only from the owner's phone: tap Allow on its card. No command on the box approves."

// WardenProposalRefusal is the message a pane or a plugin gets for listing
// or approving a refused call.
const WardenProposalRefusal = "only the owner allows a refused call. A pane's refusal is its proposal."

var commandProposalID = regexp.MustCompile(`^cmd-[0-9a-f]{16}$`)

// commandProposal is one refused call waiting for the owner.
type commandProposal struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	ToolName  string  `json:"toolName"`
	Cwd       string  `json:"cwd"`
	SessionID string  `json:"sessionId"`
	Pane      *string `json:"pane"`
	Detail    string  `json:"detail"`
	Rule      string  `json:"rule"`
	ExpiresAt float64 `json:"expiresAt"`
}

// readCommandProposal reads one proposal through the warden's checked open.
func readCommandProposal(root, id string) (commandProposal, bool) {
	var p commandProposal
	if !commandProposalID.MatchString(id) {
		return p, false
	}
	raw, ok, _ := wardenfs.Read(root, []string{"proposals"}, id+".json", 64<<10)
	if !ok || json.Unmarshal(raw, &p) != nil || p.Kind != "command" || p.ID != id {
		return commandProposal{}, false
	}
	return p, true
}

// commandProposals lists the live command proposals, oldest name first.
func commandProposals(root string, now float64) []commandProposal {
	ents, err := os.ReadDir(filepath.Join(root, "proposals"))
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if n := strings.TrimSuffix(e.Name(), ".json"); n != e.Name() && commandProposalID.MatchString(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var out []commandProposal
	for _, n := range names {
		if p, ok := readCommandProposal(root, n); ok && p.ExpiresAt > now {
			out = append(out, p)
		}
	}
	return out
}

// approveCommand writes the owner's approval of proposal id, in this
// process. Only handleWardenApprove calls it, for the phone's connection.
func (s *Server) approveCommand(id string) error {
	if _, ok := readCommandProposal(s.cfg.WardenRoot, id); !ok {
		return fmt.Errorf("no proposal %s", id)
	}
	why, err := wardenapprove.Approve(s.cfg.WardenRoot, id)
	if err != nil {
		return err
	}
	if why != "" {
		return fmt.Errorf("%s", why)
	}
	return nil
}

// RegisterWardenProposalCommands wires up warden.pending and warden.approve.
func (s *Server) RegisterWardenProposalCommands() {
	_ = s.Handle("warden.pending", s.handleWardenPending)
	_ = s.Handle("warden.approve", s.handleWardenApprove)
}

func (s *Server) handleWardenPending(c *Client, r *proto.Request) proto.Response {
	if c.tokenNamed() {
		return proto.ErrResp(r.ID, proto.ErrUnauthorized, WardenProposalRefusal)
	}
	cards := []map[string]any{}
	for _, p := range commandProposals(s.cfg.WardenRoot, nowSeconds()) {
		pane := ""
		if p.Pane != nil {
			pane = *p.Pane
		}
		cards = append(cards, map[string]any{"id": p.ID, "tool": p.ToolName, "cwd": p.Cwd,
			"session": p.SessionID, "pane": pane, "detail": p.Detail, "rule": p.Rule,
			"expires_at": p.ExpiresAt})
	}
	return proto.OKResp(r.ID, map[string]any{"proposals": cards})
}

func (s *Server) handleWardenApprove(c *Client, r *proto.Request) proto.Response {
	if c.tokenNamed() {
		return proto.ErrResp(r.ID, proto.ErrUnauthorized, WardenProposalRefusal)
	}
	// Only the phone server's connection: the kernel names its peer as
	// this process. A terminal's coppice, a pane, a plugin, or a peer the
	// kernel could not place is refused.
	c.mu.Lock()
	phone := c.facts.checked && c.facts.self && !c.facts.pane && !c.facts.unknown && c.facts.plugin == ""
	c.mu.Unlock()
	if !phone {
		return proto.ErrResp(r.ID, proto.ErrUnauthorized, PhoneOnlyApproval)
	}
	id, _ := r.Str("proposal")
	if !commandProposalID.MatchString(id) {
		return proto.ErrResp(r.ID, proto.ErrBadRequest, "warden.approve needs proposal: the cmd- id on the card.")
	}
	if err := s.approveCommand(id); err != nil {
		return proto.ErrResp(r.ID, proto.ErrBadRequest, err.Error())
	}
	return proto.OKResp(r.ID, map[string]any{"proposal": id, "approved": true})
}
