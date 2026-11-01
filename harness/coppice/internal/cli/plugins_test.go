package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opendaisugi/coppice/internal/plugins"
)

func TestLoadPluginsPrintsEachProblemAndKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "coppice"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coppice", "coppice.toml"), []byte(`plugins = ["tree", "ghost"]`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	c := &CLI{Err: &errOut}
	ps := c.loadPlugins()
	if len(ps) != 1 || ps[0].ID != "tree" {
		t.Fatalf("%+v", ps)
	}
	if !strings.Contains(errOut.String(), "plugin ghost") {
		t.Fatalf("%q", errOut.String())
	}
}

func TestLoadPluginsRunsNoneWhenTheConfigDoesNotParse(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	_ = os.MkdirAll(filepath.Join(dir, "coppice"), 0o700)
	_ = os.WriteFile(filepath.Join(dir, "coppice", "coppice.toml"), []byte("plugins = [\n"), 0o600)
	var errOut bytes.Buffer
	c := &CLI{Err: &errOut}
	if ps := c.loadPlugins(); len(ps) != 0 {
		t.Fatalf("%+v", ps)
	}
	if !strings.Contains(errOut.String(), "No plugin runs.") {
		t.Fatalf("%q", errOut.String())
	}
}

func TestPolicySpecsHoldOnlyPolicies(t *testing.T) {
	ps := []plugins.Plugin{
		{Manifest: plugins.Manifest{ID: "tree", Kind: plugins.KindView}},
		{Manifest: plugins.Manifest{ID: "turns", Kind: plugins.KindPolicy, Needs: []string{"floor.note"}, Listens: []string{"state"}}},
	}
	got := policySpecs(ps, nil)
	if len(got) != 1 || got["turns"].Needs[0] != "floor.note" || got["turns"].Listens[0] != "state" {
		t.Fatalf("%+v", got)
	}
}

// The panes whose reports a policy gets come from the operator's table
// and never from the manifest's own config.
func TestPolicySpecsTakeReportPanesFromTheOperatorsTableOnly(t *testing.T) {
	ps := []plugins.Plugin{
		{Manifest: plugins.Manifest{ID: "door", Kind: plugins.KindPolicy, Listens: []string{"report"},
			Config: map[string]any{"report_panes": []any{"Yew"}}}},
		{Manifest: plugins.Manifest{ID: "bare", Kind: plugins.KindPolicy, Listens: []string{"report"}}},
	}
	got := policySpecs(ps, map[string]map[string]any{
		"door": {"report_panes": []any{"Sumac", "", 7, "Vine"}},
		"bare": {"report_panes": "Sumac"},
	})
	if r := got["door"].Reports; len(r) != 2 || r[0] != "Sumac" || r[1] != "Vine" {
		t.Fatalf("door reports %v", r)
	}
	if r := got["bare"].Reports; len(r) != 0 {
		t.Fatalf("bare reports %v", r)
	}
	if r := policySpecs(ps, nil)["door"].Reports; len(r) != 0 {
		t.Fatalf("the manifest set report panes: %v", r)
	}
}
