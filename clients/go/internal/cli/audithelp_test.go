package cli

import (
	"strings"
	"testing"
)

// Audit mode is not observation only. The standing rules
// (the warden's own files, the floor's config, secrets, the pane rule)
// deny in both modes, by design (docs/how-to/warden.md), so the help
// says so.
func TestAuditHelpSaysTheStandingRulesDenyInBothModes(t *testing.T) {
	code, out, _ := run(t, t.TempDir(), "", "warden", "check", "--help")
	flat := strings.Join(strings.Fields(out), " ")
	if code != 0 || !strings.Contains(flat, "audit logs what the envelope would deny and allows it") ||
		!strings.Contains(flat, "deny in both modes") || strings.Contains(flat, "observes and logs") {
		t.Fatalf("warden check --help: exit %d\n%s", code, out)
	}
	_, out, _ = run(t, t.TempDir(), "", "warden", "settings", "--help")
	if strings.Contains(out, "observation only") || !strings.Contains(strings.Join(strings.Fields(out), " "), "the standing rules still deny") {
		t.Fatalf("warden settings --help:\n%s", out)
	}
}

// The typed approve is gone: every id, good or bad,
// gets the one refusal and exit 1 (ownerapprove_test.go pins that a live
// proposal is refused too and nothing is written).
func TestWardenApproveAnswersEveryIdWithTheOneRefusal(t *testing.T) {
	home := t.TempDir()
	for _, id := range []string{"nope", "cmd-0123456789abcdef"} {
		code, _, errs := run(t, home, "", "warden", "approve", id, "--root", home+"/w")
		if code != 1 || !strings.Contains(errs, "only from the owner's phone") {
			t.Fatalf("approve %s: %d %q", id, code, errs)
		}
	}
}
