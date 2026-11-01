package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daisugi-verify/internal/dagcompile"
)

func writeSampleDAGFile(t *testing.T, dir string) string {
	t.Helper()
	d := dagcompile.NewDAG("dag-cli-demo", "cli-demo", "manual")
	d.EnvelopeID = "env-demo"
	d.AddNode(&dagcompile.Node{
		ID:      "extract",
		Label:   "Extract",
		Kind:    dagcompile.KindLLM,
		Tier:    dagcompile.TierCPUARC,
		Outputs: []dagcompile.Port{{Name: "fields", Path: "data/fields.json", Type: "json"}},
		Stats:   dagcompile.NodeStats{Hits: 12, TokensSaved: 14400, SavingsUSD: 0.0432},
	})
	d.AddNode(&dagcompile.Node{
		ID:        "approve",
		Label:     "Approve",
		Kind:      dagcompile.KindHuman,
		Tier:      dagcompile.TierHuman,
		DependsOn: []string{"extract"},
		Inputs:    []dagcompile.Port{{Name: "fields", Path: "data/fields.json", Type: "json"}},
	})
	b, err := d.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "sample.dag.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDAGCLICommands(t *testing.T) {
	home := t.TempDir()
	dagFile := writeSampleDAGFile(t, home)

	// Help outputs cleanly.
	code, out, errs := run(t, home, "", "dag", "--help")
	if code != 0 || !strings.Contains(out, "inspect") || !strings.Contains(out, "compile") || !strings.Contains(out, "export-json") {
		t.Fatalf("dag --help: code=%d out=%q errs=%q", code, out, errs)
	}

	// Inspect human-readable output.
	code, out, errs = run(t, home, "", "dag", "inspect", dagFile)
	if code != 0 || !strings.Contains(out, "L2:CPU-ARC") || !strings.Contains(out, "Human") {
		t.Fatalf("dag inspect: code=%d out=%q errs=%q", code, out, errs)
	}

	// Inspect DOT output.
	code, out, errs = run(t, home, "", "dag", "inspect", "--dot", dagFile)
	if code != 0 || !strings.Contains(out, "digraph") || !strings.Contains(out, "L2:CPU-ARC") {
		t.Fatalf("dag inspect --dot: code=%d out=%q errs=%q", code, out, errs)
	}

	// Export JSON (dag.v1).
	code, out, errs = run(t, home, "", "dag", "export-json", dagFile)
	if code != 0 {
		t.Fatalf("dag export-json: code=%d errs=%q", code, errs)
	}
	var exported map[string]any
	if err := json.Unmarshal([]byte(out), &exported); err != nil || exported["schema_version"] != dagcompile.SchemaVersion {
		t.Fatalf("dag export-json invalid dag.v1: err=%v out=%s", err, out)
	}

	// Compile --dry-run --json.
	code, out, errs = run(t, home, "", "dag", "compile", "--dry-run", "--json", dagFile)
	if code != 0 || !strings.Contains(out, `"report"`) || !strings.Contains(out, `"dag.v1"`) {
		t.Fatalf("dag compile --dry-run --json: code=%d out=%q errs=%q", code, out, errs)
	}
}
