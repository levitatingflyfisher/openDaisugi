package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectAgyAndSprigByDirAndPath(t *testing.T) {
	home := t.TempDir()
	emptyPath := LookPath(map[string]string{"PATH": filepath.Join(home, "no-bin")})
	if got := Detect(home, emptyPath); len(got) != 0 {
		t.Fatalf("empty home and PATH detected %v", got)
	}

	// agy detected by ~/.gemini/antigravity-cli dir.
	if err := os.MkdirAll(filepath.Join(home, ".gemini/antigravity-cli"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := Detect(home, emptyPath)
	if len(got) != 1 || got[0].Key != "agy" {
		t.Fatalf("expected agy by dir, got %v", got)
	}

	// Both agy and sprig detected on PATH in a brand-new home.
	home2 := t.TempDir()
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agy", "sprig"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got2 := Detect(home2, LookPath(map[string]string{"PATH": binDir}))
	if len(got2) != 2 || got2[0].Key != "agy" || got2[1].Key != "sprig" {
		t.Fatalf("expected [agy sprig] from PATH, got %v", got2)
	}
}

func TestSelectAgyAndSprig(t *testing.T) {
	rts, err := Select([]string{"agy", "sprig"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rts) != 2 || rts[0].Key != "agy" || rts[1].Key != "sprig" {
		t.Fatalf("Select = %v", rts)
	}
}

func TestAgyInstallAndReverseRoundTrip(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".gemini/antigravity-cli"), 0o700); err != nil {
		t.Fatal(err)
	}
	agy := Runtime{Key: "agy", Name: "agy"}
	ch, err := PlanInstall(agy, home, "/opt/bin/daisugi", filepath.Join(home, "w"), Opts{})
	if err != nil || ch.Failed {
		t.Fatalf("plan: %v %+v", err, ch)
	}
	if _, err := ApplyChange(ch); err != nil {
		t.Fatal(err)
	}
	mcp, err := os.ReadFile(filepath.Join(home, ".gemini/config/mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mcp), `"opendaisugi"`) || !strings.Contains(string(mcp), `"pando"`) {
		t.Fatalf("mcp_config.json missing servers: %s", mcp)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini/config/skills", SkillName, "SKILL.md")); err != nil {
		t.Fatalf("agy skill missing: %v", err)
	}
	agentsMD, err := os.ReadFile(filepath.Join(home, ".gemini/config/AGENTS.md"))
	if err != nil || !strings.Contains(string(agentsMD), mdMarker) {
		t.Fatalf("agy AGENTS.md missing marker: %v %s", err, agentsMD)
	}
	progs := WrittenPrograms(agy, home)
	if len(progs) != 1 || progs[0] != "/opt/bin/daisugi" {
		t.Fatalf("WrittenPrograms = %v", progs)
	}

	rv, err := PlanReverseAll(agy, home, map[string]bool{}, nil)
	if err != nil || rv.Failed {
		t.Fatalf("reverse: %v %+v", err, rv)
	}
	if _, err := ApplyChange(rv); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini/config/skills", SkillName)); err == nil {
		t.Fatal("agy skill remained after uninstall")
	}
	if b, err := os.ReadFile(filepath.Join(home, ".gemini/config/mcp_config.json")); err == nil {
		if strings.Contains(string(b), "opendaisugi") || strings.Contains(string(b), "pando") {
			t.Fatalf("mcp_config.json kept entries after uninstall: %s", b)
		}
	}
}

func TestSprigInstallIsNoOpWithHonestGapNotes(t *testing.T) {
	home := t.TempDir()
	sprig := Runtime{Key: "sprig", Name: "sprig"}
	steps := PlanAllSteps(sprig, home, Opts{})
	if len(steps) == 0 {
		t.Fatal("expected honest gap steps for sprig")
	}
	for _, s := range steps {
		if s.Supported {
			t.Fatalf("sprig should not claim dotdir writes: %+v", s)
		}
	}
	ch, err := PlanInstall(sprig, home, "/opt/bin/daisugi", filepath.Join(home, "w"), Opts{})
	if err != nil || ch.Failed || len(ch.Edits) != 0 {
		t.Fatalf("sprig PlanInstall = %v %+v", err, ch)
	}
}

func TestPandoUnitIncludesOptionalEnvFile(t *testing.T) {
	unit := pandoUnit("/opt/bin/daisugi")
	if !strings.Contains(unit, "EnvironmentFile=-%h/.config/opendaisugi/env\n") {
		t.Fatalf("pandoUnit missing EnvironmentFile: %s", unit)
	}
}
