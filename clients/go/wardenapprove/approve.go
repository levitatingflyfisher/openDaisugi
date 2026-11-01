// Package wardenapprove writes the owner's approval of one refused call.
//
// The owner's ruling (O35): approvals come only from the
// owner's phone tap. The typed `daisugi warden approve` refuses every
// caller, so the one writer left is the coppice server, which calls this
// package in its own process, and only for a request from the phone (its
// own phone server's connection, with the owner's token). An agent cannot
// reach it: every agent tool call goes through the warden, whose standing
// rules refuse writes under the warden root and reads of the floor's token.
package wardenapprove

import "daisugi-verify/internal/warden"

// Approve writes the approval for proposal id under root, once. It
// returns "" when the approval is written, or the sentence that says why
// not (no such proposal, expired, not a command proposal).
func Approve(root, id string) (string, error) {
	return warden.ApproveCommand(root, id, "phone")
}
