package allotment

import (
	"strings"
	"testing"
)

func policyWith(owners map[string]OwnerRule) Policy {
	p := DefaultPolicy()
	p.Owners = owners
	return p
}

func mustAdmit(t *testing.T, p Policy, c Claim) (Claim, []string) {
	t.Helper()
	got, notes, refuse := admit(p, c)
	if refuse != nil {
		t.Fatalf("admit refused: %s: %s", refuse.Code, refuse.Message)
	}
	return got, notes
}

func TestCeilingIsTheOwnersEntryThenItsKindThenLead(t *testing.T) {
	p := policyWith(map[string]OwnerRule{
		"local:phone": {Share: 1, Ceiling: Interactive, HasCeiling: true},
		"pane":        {Share: 1, Ceiling: Scavenger, HasCeiling: true},
	})
	for owner, want := range map[Owner]Band{
		"local:phone":  Interactive, // its own entry
		"pane:w1:p3":   Scavenger,   // the entry of its kind
		"local:router": Lead,        // the default
		"plugin:notes": Lead,
	} {
		got, _ := mustAdmit(t, p, Claim{Owner: owner, Band: Interactive})
		if got.Band != want {
			t.Errorf("%s asked interactive and got %v, want %v", owner, got.Band, want)
		}
	}
}

// Hole H1 of the board's review: a label must give nothing.
func TestAHolderNameGivesNoCeiling(t *testing.T) {
	p := policyWith(map[string]OwnerRule{
		"local:phone": {Share: 1, Ceiling: Interactive, HasCeiling: true},
	})
	real, _ := mustAdmit(t, p, Claim{Owner: "local:phone", Holder: "phone", Band: Interactive})
	fake, _ := mustAdmit(t, p, Claim{Owner: "pane:w1:p9", Holder: "local:phone", Band: Interactive})
	if real.Band != Interactive {
		t.Errorf("the named owner got %v", real.Band)
	}
	if fake.Band != Lead {
		t.Errorf("a pane that used the owner's name as its label got %v, want lead", fake.Band)
	}
}

func TestATokenOwnerIsNeverAboveRemoteCeiling(t *testing.T) {
	p := policyWith(map[string]OwnerRule{
		"token:laptop": {Share: 1, Ceiling: Interactive, HasCeiling: true},
	})
	for _, c := range []struct {
		remote Band
		owner  Owner
		want   Band
	}{
		{Scavenger, "token:laptop", Scavenger}, // even with its own entry
		{Scavenger, "token:other", Scavenger},
		{Lead, "token:other", Lead},
		{Interactive, "token:laptop", Interactive},
		{Interactive, "token:other", Lead}, // no entry: the default still caps it
	} {
		p.RemoteCeiling = c.remote
		got, _ := mustAdmit(t, p, Claim{Owner: c.owner, Band: Interactive})
		if got.Band != c.want {
			t.Errorf("remote ceiling %v, %s: got %v, want %v", c.remote, c.owner, got.Band, c.want)
		}
	}
}

func TestOperatorClaimReachesInteractiveOnlyOnALocalOwner(t *testing.T) {
	p := DefaultPolicy()
	p.RemoteCeiling = Lead
	for owner, want := range map[Owner]Band{
		"local":        Interactive,
		"local:cli":    Interactive,
		"pane:w1:p3":   Lead,
		"plugin:notes": Lead,
		"token:laptop": Lead,
	} {
		got, _ := mustAdmit(t, p, Claim{Owner: owner, Band: Interactive, Operator: true})
		if got.Band != want {
			t.Errorf("%s with operator set got %v, want %v", owner, got.Band, want)
		}
	}
}

func TestALoweredBandIsANoteNotARefusal(t *testing.T) {
	got, notes := mustAdmit(t, DefaultPolicy(), Claim{Owner: "pane:w1:p3", Band: Interactive})
	if got.Band != Lead {
		t.Fatalf("band = %v", got.Band)
	}
	if len(notes) != 1 || notes[0] != "band lowered to lead" {
		t.Fatalf("notes = %q", notes)
	}
	// A claim at or under its ceiling gets no note.
	if _, notes := mustAdmit(t, DefaultPolicy(), Claim{Owner: "pane:w1:p3", Band: Idle}); len(notes) != 0 {
		t.Fatalf("notes for a claim under its ceiling = %q", notes)
	}
}

func TestEstimateIsCappedWithANote(t *testing.T) {
	got, notes := mustAdmit(t, DefaultPolicy(), Claim{Owner: "local", EstimateS: 90000})
	if got.EstimateS != 7200 {
		t.Fatalf("estimate = %d, want 7200", got.EstimateS)
	}
	if len(notes) != 1 || notes[0] != "estimate lowered to 7200" {
		t.Fatalf("notes = %q", notes)
	}
}

func TestHoldWithNoEstimateGetsMaxHold(t *testing.T) {
	got, _ := mustAdmit(t, DefaultPolicy(), Claim{Owner: "local", Yield: YieldHold})
	if got.EstimateS != 1800 || got.Yield != YieldHold {
		t.Fatalf("estimate %d, yield %q; want 1800, hold", got.EstimateS, got.Yield)
	}
}

func TestUnknownYieldIsRefused(t *testing.T) {
	_, _, refuse := admit(DefaultPolicy(), Claim{Owner: "local", Yield: "never"})
	if refuse == nil || refuse.Code != CodeBadClaim || !strings.Contains(refuse.Message, "never") {
		t.Fatalf("refuse = %+v", refuse)
	}
	got, _ := mustAdmit(t, DefaultPolicy(), Claim{Owner: "local"})
	if got.Yield != YieldInterruptible {
		t.Fatalf("an empty yield became %q, want interruptible", got.Yield)
	}
}

func TestEmptyBandIsLead(t *testing.T) {
	got, notes := mustAdmit(t, DefaultPolicy(), Claim{Owner: "local"})
	if got.Band != Lead || len(notes) != 0 {
		t.Fatalf("band %v, notes %q", got.Band, notes)
	}
	// An owner whose ceiling is below lead gets its ceiling, with no note:
	// it asked for nothing.
	p := policyWith(map[string]OwnerRule{"local:pando": {Share: 1, Ceiling: Scavenger, HasCeiling: true}})
	got, notes = mustAdmit(t, p, Claim{Owner: "local:pando"})
	if got.Band != Scavenger || len(notes) != 0 {
		t.Fatalf("band %v, notes %q", got.Band, notes)
	}
}

func TestAnInvalidOwnerIsRefused(t *testing.T) {
	for _, owner := range []Owner{"", "pane", "root:x", "token:"} {
		_, _, refuse := admit(DefaultPolicy(), Claim{Owner: owner})
		if refuse == nil || refuse.Code != CodeBadClaim {
			t.Errorf("owner %q: refuse = %+v", owner, refuse)
		}
	}
}

func TestANegativeNumberIsRefused(t *testing.T) {
	for _, c := range []Claim{
		{Owner: "local", VRAMMB: -1},
		{Owner: "local", EstimateS: -1},
		{Owner: "local", DueIn: -1},
	} {
		if _, _, refuse := admit(DefaultPolicy(), c); refuse == nil || refuse.Code != CodeBadClaim {
			t.Errorf("%+v: refuse = %+v", c, refuse)
		}
	}
}

func TestShareIsTheOwnersEntryThenItsKindThenOne(t *testing.T) {
	p := policyWith(map[string]OwnerRule{
		"local:pando": {Share: 3},
		"pane":        {Share: 2},
	})
	for owner, want := range map[Owner]float64{"local:pando": 3, "pane:w1:p3": 2, "local": 1} {
		if share, _ := p.rule(owner); share != want {
			t.Errorf("share of %s = %v, want %v", owner, share, want)
		}
	}
}
