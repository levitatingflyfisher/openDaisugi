package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersonaInitNewListAndRoundTripInterop(t *testing.T) {
	home := t.TempDir()
	pdir := filepath.Join(home, ".opendaisugi", "personas")

	// 1. Init software-factory pack
	code, out, errText := run(t, home, "", "persona", "init", "--pack", "software-factory")
	if code != 0 {
		t.Fatalf("persona init failed: code=%d out=%q err=%q", code, out, errText)
	}
	if !strings.Contains(out, "software-factory") {
		t.Fatalf("unexpected init output: %q", out)
	}
	for _, slug := range []string{"planner", "builder", "verifier", "systems-perf", "warden-auditor", "release-ops"} {
		if _, err := os.Stat(filepath.Join(pdir, slug, "SOUL.md")); err != nil {
			t.Errorf("missing SOUL.md for %s: %v", slug, err)
		}
		if _, err := os.Stat(filepath.Join(pdir, slug, "soul.json")); err != nil {
			t.Errorf("missing soul.json for %s: %v", slug, err)
		}
	}

	// 2. Create custom persona with --profile freehand
	code, out, errText = run(t, home, "", "persona", "new", "perf-hound",
		"--name", "Perf Hound",
		"--role", "Roofline Analyst",
		"--avatar", "software-factory/systems-perf",
		"--pando-store", "perf",
		"--willow-handle", "@perf-hound",
		"--profile", "freehand",
	)
	if code != 0 {
		t.Fatalf("persona new failed: code=%d out=%q err=%q", code, out, errText)
	}
	rawSoul, err := os.ReadFile(filepath.Join(pdir, "perf-hound", "soul.json"))
	if err != nil {
		t.Fatal(err)
	}
	var spec personaSpec
	if err := json.Unmarshal(rawSoul, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.SprigProfile != "freehand" || spec.PandoStore != "perf" || spec.WillowHandle != "@perf-hound" {
		t.Fatalf("unexpected soul.json: %+v", spec)
	}

	// 3. List personas as JSON
	code, out, errText = run(t, home, "", "persona", "list", "--json")
	if code != 0 {
		t.Fatalf("persona list failed: code=%d err=%q", code, errText)
	}
	if !strings.Contains(out, `"perf-hound"`) || !strings.Contains(out, `"planner"`) {
		t.Fatalf("persona list missing expected slugs: %q", out)
	}

	// 4. Bidirectional export -> import across all 4 formats: soulspec, hermes, muse, grokbot
	for _, format := range []string{"soulspec", "hermes", "muse", "grokbot"} {
		expDir := filepath.Join(home, "export-"+format)
		code, out, errText = run(t, home, "", "persona", "export", "perf-hound", "--format", format, "--out", expDir)
		if code != 0 {
			t.Fatalf("export %s failed: code=%d out=%q err=%q", format, code, out, errText)
		}

		impSlug := "reimported-" + format
		code, out, errText = run(t, home, "", "persona", "import", expDir, "--format", "auto", "--slug", impSlug)
		if code != 0 {
			t.Fatalf("import %s failed: code=%d out=%q err=%q", format, code, out, errText)
		}
		if _, err := os.Stat(filepath.Join(pdir, impSlug, "SOUL.md")); err != nil {
			t.Errorf("reimported %s missing SOUL.md: %v", format, err)
		}
		if _, err := os.Stat(filepath.Join(pdir, impSlug, "soul.json")); err != nil {
			t.Errorf("reimported %s missing soul.json: %v", format, err)
		}
	}

	// 5. Grok Bot outbound quarantine import check
	grokFile := filepath.Join(home, "watcher.yaml")
	grokYAML := `bot_name: Docket Watcher
title: Local Public Records Analyst
profile_description: |
  Monitor public council agendas and prepare draft summaries.
integrations:
  - public_rss
  - send_email
  - submit_foia
skills:
  - agenda_diff
  - post_comment
approval_rules:
  - Never send external email without human approval.
`
	if err := os.WriteFile(grokFile, []byte(grokYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errText = run(t, home, "", "persona", "import", grokFile, "--format", "auto")
	if code != 0 {
		t.Fatalf("grokbot import failed: code=%d out=%q err=%q", code, out, errText)
	}
	envRaw, err := os.ReadFile(filepath.Join(pdir, "docket-watcher", "warden-envelope.json"))
	if err != nil {
		t.Fatalf("expected warden-envelope.json for grokbot import: %v", err)
	}
	envText := string(envRaw)
	if !strings.Contains(envText, "no_autonomous_outbound_send") || !strings.Contains(envText, "send_email") || !strings.Contains(envText, "submit_foia") {
		t.Fatalf("expected outbound quarantine invariant in warden-envelope.json, got: %s", envText)
	}
}
