package allotment

import (
	"testing"
	"time"
)

func TestParseBandKnowsFourNames(t *testing.T) {
	for name, want := range map[string]Band{
		"idle": Idle, "scavenger": Scavenger, "lead": Lead, "interactive": Interactive,
	} {
		got, err := ParseBand(name)
		if err != nil || got != want {
			t.Errorf("ParseBand(%q) = %v, %v; want %v", name, got, err, want)
		}
		if got.String() != name {
			t.Errorf("%v.String() = %q, want %q", want, got.String(), name)
		}
	}
}

func TestParseBandRefusesAnyOtherName(t *testing.T) {
	for _, name := range []string{"", "Lead", "batch", "interactive ", "unset"} {
		if b, err := ParseBand(name); err == nil {
			t.Errorf("ParseBand(%q) = %v, want an error", name, b)
		}
	}
}

func TestBandOrder(t *testing.T) {
	if !(Idle < Scavenger && Scavenger < Lead && Lead < Interactive) {
		t.Fatal("the order must be idle < scavenger < lead < interactive")
	}
	if BandUnset >= Idle {
		t.Fatal("an unset band must sort below every band")
	}
}

// TestMayPreempt is the whole table of spec section 6: a band preempts
// only the bands below it, so idle preempts nobody and nobody preempts
// interactive.
func TestMayPreempt(t *testing.T) {
	bands := []Band{Idle, Scavenger, Lead, Interactive}
	want := map[Band][]Band{
		Idle:        {},
		Scavenger:   {Idle},
		Lead:        {Idle, Scavenger},
		Interactive: {Idle, Scavenger, Lead},
	}
	for _, by := range bands {
		for _, victim := range bands {
			exp := false
			for _, v := range want[by] {
				exp = exp || v == victim
			}
			if got := by.MayPreempt(victim); got != exp {
				t.Errorf("%v.MayPreempt(%v) = %v, want %v", by, victim, got, exp)
			}
		}
	}
}

func TestBandIsTextInJSON(t *testing.T) {
	b, err := Lead.MarshalText()
	if err != nil || string(b) != "lead" {
		t.Fatalf("MarshalText = %q, %v", b, err)
	}
	var got Band
	if err := got.UnmarshalText([]byte("scavenger")); err != nil || got != Scavenger {
		t.Fatalf("UnmarshalText = %v, %v", got, err)
	}
	if err := got.UnmarshalText([]byte("boss")); err == nil {
		t.Fatal("UnmarshalText took a name outside the four")
	}
}

// TestDefaultPolicyMatchesTheSpec holds every default of spec sections
// 7, 8, 9 and 11.
func TestDefaultPolicyMatchesTheSpec(t *testing.T) {
	p := DefaultPolicy()
	s := time.Second
	for _, c := range []struct {
		name      string
		got, want time.Duration
	}{
		{"ttl_s", p.TTL, 60 * s},
		{"notice_s", p.Notice, 5 * s},
		{"grace_lead_s", p.GraceLead, 60 * s},
		{"grace_scavenger_s", p.GraceScavenger, 30 * s},
		{"grace_idle_s", p.GraceIdle, 30 * s},
		{"min_run_s", p.MinRun, 30 * s},
		{"age_full_s", p.AgeFull, 600 * s},
		{"usage_half_life_s", p.UsageHalfLife, 14400 * s},
		{"switch_cost_s", p.SwitchCost, 60 * s},
		{"max_hold_s", p.MaxHold, 1800 * s},
		{"max_declared_hold_s", p.MaxDeclaredHold, 7200 * s},
		{"scavenger_floor_s", p.ScavengerFloor, 7200 * s},
		{"scavenger_floor_window_s", p.ScavengerFloorWindow, 600 * s},
	} {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	if p.WeightFairshare != 1 || p.WeightAge != 1 {
		t.Errorf("weights = %v, %v; want 1, 1", p.WeightFairshare, p.WeightAge)
	}
	if !p.Offered || p.RemoteCeiling != Scavenger || p.MinRAMFreeMB != 4096 {
		t.Errorf("offered %v, remote ceiling %v, min RAM %d; want true, scavenger, 4096",
			p.Offered, p.RemoteCeiling, p.MinRAMFreeMB)
	}
	if got := p.Grace(Lead); got != 60*s {
		t.Errorf("Grace(lead) = %v", got)
	}
	if got := p.Grace(Scavenger); got != 30*s {
		t.Errorf("Grace(scavenger) = %v", got)
	}
	if got := p.Grace(Idle); got != 30*s {
		t.Errorf("Grace(idle) = %v", got)
	}
}
