package fence

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The pane's plan file, as `daisugi fence --plan-out` writes it and the
// resident service and `fence --plan-from FILE -- CMD` read it (the
// interface of 15 Nov). Only a 0600 regular file of this uid, version 1,
// is read.

func writePlanFile(t *testing.T, mode os.FileMode, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func goodPlanFile(t *testing.T) string {
	t.Helper()
	pf := PlanFile{V: 1, Input: Input{Harness: "claude", Workspace: "/w", Home: "/home/user"},
		Plan: Output{Rules: []Rule{{Path: "/w", Mode: "rw"}}}, Argv: []string{"claude"},
		Environ: []string{"HOME=/home/user"}, Workspace: "/w"}
	b, _ := json.Marshal(pf)
	return writePlanFile(t, 0o600, string(b))
}

func TestReadPlanFileReadsAGoodOne(t *testing.T) {
	pf, err := ReadPlanFile(goodPlanFile(t))
	if err != nil {
		t.Fatal(err)
	}
	if pf.Workspace != "/w" || len(pf.Plan.Rules) != 1 || pf.Input.Harness != "claude" || pf.Sandbox {
		t.Fatalf("%+v", pf)
	}
}

func TestReadPlanFileRefuses(t *testing.T) {
	good := goodPlanFile(t)
	link := filepath.Join(t.TempDir(), "link.json")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		path, want string
	}{
		"missing":        {filepath.Join(t.TempDir(), "none.json"), "no such file"},
		"group readable": {writePlanFile(t, 0o640, `{"v":1}`), "mode 0640"},
		"too open":       {writePlanFile(t, 0o644, `{"v":1}`), "mode 0644"},
		"unreadable":     {writePlanFile(t, 0o200, `{"v":1}`), "mode 0200"},
		"a symlink":      {link, "not a regular file"},
		"a directory":    {t.TempDir(), "not a regular file"},
		"not json":       {writePlanFile(t, 0o600, `{`), "not a plan file"},
		"version 2":      {writePlanFile(t, 0o600, `{"v":2,"workspace":"/w"}`), "version 2, not 1"},
		"no workspace":   {writePlanFile(t, 0o600, `{"v":1}`), "no workspace"},
		"a refused plan": {writePlanFile(t, 0o600, `{"v":1,"workspace":"/w","plan":{"rules":[],"refusals":["x"]}}`), "refusals"},
		"unknown key":    {writePlanFile(t, 0o600, `{"v":1,"workspace":"/w","extra":1}`), "not a plan file"},
	} {
		_, err := ReadPlanFile(c.path)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
